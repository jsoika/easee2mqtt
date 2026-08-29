// Package easee is the I/O layer towards the Easee cloud API: REST for
// commands and the initial state, SignalR for the live stream. What the payloads
// mean is decided in internal/bridge.
//
// Why this backend exists at all: Easee's own documentation states that the
// native OCPP stack supports neither smart charging nor dynamic current
// limiting (https://developer.easee.com/docs/limitations), while the cloud API
// has been setting the charging current reliably for years.
//
// Behaviour and constants here are ported from nordicopen/pyeasee and
// nordicopen/easee_hass (both MIT, see THIRD-PARTY.md). Every ported value
// carries a comment naming its source file and symbol.
package easee

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jsoika/easee2mqtt/src/bridge"
)

const (
	apiBaseURL = "https://api.easee.com"
	// requestTimeout bounds a single REST call. The cloud is normally quick;
	// a call that hangs longer than this blocks the control loop behind it.
	requestTimeout = 20 * time.Second
	// maxErrorBodyBytes limits how much of a failed response is read before it
	// is discarded. The body is never logged — the auth endpoints answer with
	// tokens — but it still has to be drained so the connection can be reused.
	maxErrorBodyBytes = 4 << 10
)

// Client talks to the Easee cloud REST API and keeps the session alive.
//
// Credentials and tokens live in this struct and nowhere else: they are never
// written to disk, never put into a log line, and never attached to an error.
type Client struct {
	http    *http.Client
	baseURL string
	log     *slog.Logger

	auth *session

	// general covers the API as a whole, site the far stricter budget of the
	// site endpoints. Two separate budgets on purpose: a controller regulating
	// on solar surplus would otherwise spend the ten site requests per hour
	// within minutes.
	general *budget
	site    *budget
}

// NewClient builds the REST client for one Easee account. No network traffic
// happens here; call Login for that.
func NewClient(username, password string, logger *slog.Logger) (*Client, error) {
	general, err := newBudget("general", bridge.GeneralRequestLimit, bridge.GeneralRequestWindow)
	if err != nil {
		return nil, err
	}
	site, err := newBudget("site", bridge.SiteRequestLimit, bridge.SiteRequestWindow)
	if err != nil {
		return nil, err
	}

	return &Client{
		http:    &http.Client{Timeout: requestTimeout},
		baseURL: apiBaseURL,
		log:     logger.With("component", "easee-api"),
		auth:    newSession(username, password),
		general: general,
		site:    site,
	}, nil
}

func (c *Client) get(ctx context.Context, path string, out any) error {
	return c.call(ctx, http.MethodGet, path, nil, out, c.general, true)
}

// getSite calls a site endpoint, which has its own much smaller budget.
func (c *Client) getSite(ctx context.Context, path string, out any) error {
	return c.call(ctx, http.MethodGet, path, nil, out, c.site, true)
}

// post calls a write endpoint. body and out may be nil.
func (c *Client) post(ctx context.Context, path string, body, out any) error {
	return c.call(ctx, http.MethodPost, path, body, out, c.general, true)
}

// call performs one authenticated, rate limited request.
//
// Authentication is verified before the request goes out rather than after a 401
// comes back: waiting for the rejection costs a round trip and, in the middle of
// a charging session, a control cycle.
// (Pattern from nordicopen/pyeasee, easee.py: _verify_updated_token.)
//
// A 401 despite that is still handled — the cloud may have invalidated the token
// early — by re-authenticating once and repeating the call exactly once.
func (c *Client) call(ctx context.Context, method, path string, body, out any, b *budget, retryOnUnauthorized bool) error {
	if err := b.wait(ctx); err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}

	token, err := c.auth.accessToken(ctx, c)
	if err != nil {
		return err
	}

	err = c.raw(ctx, method, path, body, out, token)

	var apiErr *bridge.APIError
	if !asAPIError(err, &apiErr) {
		return err
	}
	if apiErr.Kind == bridge.APIErrorRateLimited {
		// The server has just told us how long to stay away; not honouring it
		// is what turns a short lockout into a long one.
		b.penalize(apiErr.RetryAfter)
		c.log.Warn("rate limited by the Easee cloud",
			"path", path, "retry_after", apiErr.RetryAfter.String())
		return err
	}
	if retryOnUnauthorized && apiErr.NeedsReauth() {
		c.log.Info("access token was rejected, re-authenticating", "path", path)
		if authErr := c.auth.invalidate(ctx, c); authErr != nil {
			return fmt.Errorf("%s %s: %w", method, path, authErr)
		}
		return c.call(ctx, method, path, body, out, b, false)
	}
	return err
}

// raw performs a single request with the token given, without any retry.
// An empty token sends the request unauthenticated, which is what the login
// endpoint needs.
func (c *Client) raw(ctx context.Context, method, path string, body, out any, token string) error {
	var payload io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("%s %s: encode request: %w", method, path, err)
		}
		payload = bytes.NewReader(encoded)
	}

	request, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, payload)
	if err != nil {
		return fmt.Errorf("%s %s: build request: %w", method, path, err)
	}
	request.Header.Set("Accept", "application/json")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}

	response, err := c.http.Do(request)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer response.Body.Close()

	if response.StatusCode < 200 || response.StatusCode >= 300 {
		// Drained but never inspected: an error body from /api/accounts/login
		// contains the credentials the caller just sent.
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, maxErrorBodyBytes))
		apiErr := bridge.DescribeAPIError(response.StatusCode, response.Header.Get("Retry-After"), time.Now())
		return fmt.Errorf("%s %s: %w", method, path, apiErr)
	}

	if out == nil {
		_, _ = io.Copy(io.Discard, response.Body)
		return nil
	}
	if err := json.NewDecoder(response.Body).Decode(out); err != nil {
		return fmt.Errorf("%s %s: decode response: %w", method, path, err)
	}
	return nil
}

// asAPIError unwraps an *bridge.APIError out of a wrapped error chain.
func asAPIError(err error, target **bridge.APIError) bool {
	for err != nil {
		if api, ok := err.(*bridge.APIError); ok {
			*target = api
			return true
		}
		unwrapper, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = unwrapper.Unwrap()
	}
	return false
}

// chargerPath builds an endpoint below /api/chargers/{id}. Ids come from the
// account itself, but they end up in a URL, so anything that could change its
// shape is refused rather than escaped into something unrecognisable.
func chargerPath(chargerID string, segments ...string) (string, error) {
	if strings.TrimSpace(chargerID) == "" {
		return "", fmt.Errorf("charger id must not be empty")
	}
	if strings.ContainsAny(chargerID, "/?#% ") {
		return "", fmt.Errorf("charger id %q contains characters that are not valid in a URL path", chargerID)
	}
	path := "/api/chargers/" + chargerID
	for _, segment := range segments {
		path += "/" + segment
	}
	return path, nil
}
