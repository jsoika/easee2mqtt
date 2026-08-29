package easee

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/jsoika/easee2mqtt/src/bridge"
)

const (
	loginPath   = "/api/accounts/login"
	refreshPath = "/api/accounts/refresh_token"

	// refreshMargin is how long before the stated expiry the token is renewed.
	// Renewing early is free; a token that expires mid-command costs a control
	// cycle and a confusing 401 in the log.
	refreshMargin = 5 * time.Minute
	// minTokenLifetime guards against a cloud answer whose expiresIn is so short
	// that the margin above would put the refresh into the past.
	minTokenLifetime = 2 * refreshMargin

	// Backoff after a failed re-login. Without it a cloud outage turns into a
	// login storm against an account that Easee then rate limits — the one thing
	// that makes the outage last longer than it has to.
	loginBackoffStart = 15 * time.Second
	loginBackoffStep  = 30 * time.Second
	loginBackoffMax   = 5 * time.Minute
)

// session owns the credentials and the tokens of one Easee account.
//
// Nothing in here is ever logged or attached to an error. The struct is the only
// place the password exists after configuration, and the tokens never leave it
// except as the Authorization header of an outgoing request.
type session struct {
	username string
	password string

	// mu is held across the network round trip of a login or refresh on
	// purpose: concurrent callers then queue behind the one attempt in flight
	// instead of each starting their own.
	mu        sync.Mutex
	access    string
	refresh   string
	expiresAt time.Time
	// nextAttempt and failures implement the backoff after a failed login.
	nextAttempt time.Time
	failures    int
}

func newSession(username, password string) *session {
	return &session{username: username, password: password}
}

// loginRequest and tokenResponse mirror the payloads of the account endpoints.
// The token fields are read into memory and never marshalled anywhere else.
type loginRequest struct {
	UserName string `json:"userName"`
	Password string `json:"password"`
}

type refreshRequest struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
}

type tokenResponse struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
	// ExpiresIn is the lifetime of the access token in seconds.
	ExpiresIn int `json:"expiresIn"`
}

// Login authenticates against the Easee cloud. It runs once at start, so wrong
// credentials stop the bridge with a clear message instead of surfacing as a
// mysterious 401 hours later.
func (c *Client) Login(ctx context.Context) error {
	c.auth.mu.Lock()
	defer c.auth.mu.Unlock()
	return c.auth.loginLocked(ctx, c)
}

// Authenticated reports whether a usable access token is currently held. The
// health endpoint asks this: a bridge that cannot authenticate can neither read
// state nor send commands, however healthy the rest of it looks.
func (c *Client) Authenticated() bool {
	c.auth.mu.Lock()
	defer c.auth.mu.Unlock()
	return c.auth.access != "" && time.Now().Before(c.auth.expiresAt)
}

// accessToken returns a token that is valid now, renewing it first if it is
// about to expire.
func (s *session) accessToken(ctx context.Context, c *Client) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.access != "" && time.Now().Before(s.expiresAt.Add(-refreshMargin)) {
		return s.access, nil
	}
	if err := s.renewLocked(ctx, c); err != nil {
		return "", err
	}
	return s.access, nil
}

// invalidate drops the current token and gets a new one. It runs when the cloud
// rejected a token the bridge still believed in.
func (s *session) invalidate(ctx context.Context, c *Client) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.access = ""
	s.expiresAt = time.Time{}
	return s.renewLocked(ctx, c)
}

// renewLocked refreshes the session, falling back to a full login.
//
// The fallback is not optional: when the refresh token is rejected as well —
// which happens after a password change or a long outage — refreshing again
// would produce a permanent 401 loop.
// (Pattern from nordicopen/pyeasee, easee.py: _refresh_token.)
func (s *session) renewLocked(ctx context.Context, c *Client) error {
	if s.refresh != "" {
		err := s.refreshLocked(ctx, c)
		if err == nil {
			return nil
		}

		var apiErr *bridge.APIError
		if asAPIError(err, &apiErr) && (apiErr.Kind == bridge.APIErrorUnauthorized || apiErr.Kind == bridge.APIErrorBadRequest) {
			c.log.Info("token refresh was refused, falling back to a full login", "status", apiErr.StatusCode)
		} else {
			return fmt.Errorf("token refresh: %w", err)
		}
	}
	return s.loginLocked(ctx, c)
}

func (s *session) refreshLocked(ctx context.Context, c *Client) error {
	var response tokenResponse
	body := refreshRequest{AccessToken: s.access, RefreshToken: s.refresh}
	if err := c.raw(ctx, "POST", refreshPath, body, &response, ""); err != nil {
		return err
	}
	return s.storeLocked(response, "refresh")
}

func (s *session) loginLocked(ctx context.Context, c *Client) error {
	if wait := time.Until(s.nextAttempt); wait > 0 {
		return fmt.Errorf("login: waiting %s before the next attempt after %d failed one(s)",
			wait.Truncate(time.Second), s.failures)
	}

	var response tokenResponse
	body := loginRequest{UserName: s.username, Password: s.password}
	if err := c.raw(ctx, "POST", loginPath, body, &response, ""); err != nil {
		s.noteLoginFailureLocked()

		var apiErr *bridge.APIError
		if asAPIError(err, &apiErr) && (apiErr.Kind == bridge.APIErrorUnauthorized || apiErr.Kind == bridge.APIErrorBadRequest) {
			return fmt.Errorf("login rejected: check EASEE_USERNAME and EASEE_PASSWORD (HTTP %d)", apiErr.StatusCode)
		}
		return fmt.Errorf("login: %w", err)
	}

	if err := s.storeLocked(response, "login"); err != nil {
		s.noteLoginFailureLocked()
		return err
	}
	s.failures = 0
	s.nextAttempt = time.Time{}
	c.log.Info("authenticated against the Easee cloud", "expires_in", time.Until(s.expiresAt).Truncate(time.Second).String())
	return nil
}

// storeLocked takes over a token pair. The tokens themselves never appear in the
// error, only what was missing.
func (s *session) storeLocked(response tokenResponse, what string) error {
	if response.AccessToken == "" {
		return fmt.Errorf("%s: the cloud returned no access token", what)
	}
	lifetime := time.Duration(response.ExpiresIn) * time.Second
	if lifetime < minTokenLifetime {
		return fmt.Errorf("%s: the cloud returned a token lifetime of %s, which is shorter than the %s refresh margin",
			what, lifetime, refreshMargin)
	}

	s.access = response.AccessToken
	if response.RefreshToken != "" {
		s.refresh = response.RefreshToken
	}
	s.expiresAt = time.Now().Add(lifetime)
	return nil
}

// noteLoginFailureLocked advances the backoff. It grows linearly rather than
// exponentially so a short cloud hiccup does not push the next attempt minutes
// out, which is the same trade-off pyeasee makes for its stream reconnect.
func (s *session) noteLoginFailureLocked() {
	s.failures++
	wait := loginBackoffStart + time.Duration(s.failures-1)*loginBackoffStep
	if wait > loginBackoffMax {
		wait = loginBackoffMax
	}
	s.nextAttempt = time.Now().Add(wait)
}
