package easee

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/philippseith/signalr"

	"github.com/jsoika/easee2mqtt/src/bridge"
)

const (
	// streamURL is the SignalR hub that carries the observations of every
	// charger on the account.
	streamURL        = "https://streams.easee.com/hubs/chargers"
	negotiateTimeout = 30 * time.Second
	// subscribeTimeout bounds one SubscribeWithCurrentState call.
	subscribeTimeout = 30 * time.Second
)

// stream is the live connection to the Easee cloud.
//
// Reconnecting is the library's job, but the policy around it is ours: how long
// to wait between attempts, when to refresh the token, and — the part that is
// easy to miss — that every subscription has to be sent again after a reconnect.
// Easee does not remember them, so a stream that reconnects without
// re-subscribing simply goes quiet
// (nordicopen/pyeasee, easee.py: _sr_open_cb).
type stream struct {
	backend *Backend
	log     *slog.Logger

	mu sync.Mutex
	// failures counts the consecutive failed connection attempts and feeds
	// bridge.StreamBackoff. A successful connect resets it.
	failures int
	// connected is what the health endpoint and the staleness check read.
	connected bool
	// lastMessage is when the stream last carried anything; silence here is the
	// fast signal that the state has gone stale.
	lastMessage time.Time
}

func newStream(b *Backend) *stream {
	return &stream{backend: b, log: b.log.With("component", "easee-stream")}
}

// run keeps the stream connected until the context ends.
func (s *stream) run(ctx context.Context) error {
	client, err := signalr.NewClient(ctx,
		signalr.WithReceiver(&receiver{stream: s}),
		signalr.WithConnector(func() (signalr.Connection, error) {
			return s.connect(ctx)
		}),
	)
	if err != nil {
		return fmt.Errorf("stream: build client: %w", err)
	}

	states := make(chan signalr.ClientState, 1)
	cancelObserve := client.ObserveStateChanged(states)
	defer cancelObserve()

	client.Start()
	defer client.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case state, ok := <-states:
			if !ok {
				return fmt.Errorf("stream: the client stopped observing its own state")
			}
			s.onStateChanged(ctx, client, state)
		}
	}
}

// connect builds one connection attempt. The library calls this again for every
// reconnect, which makes it the natural place for both the backoff and the token
// check: a stream that dropped because the token expired must not reconnect with
// the same expired token.
func (s *stream) connect(ctx context.Context) (signalr.Connection, error) {
	s.mu.Lock()
	failures := s.failures
	s.connected = false
	s.mu.Unlock()

	if wait := bridge.StreamBackoff(failures); wait > 0 {
		s.log.Info("waiting before the next stream connection attempt",
			"wait", wait.String(), "consecutive_failures", failures)
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}

	// Asking the session for a token here covers the authentication failure
	// case: an expired token is renewed before the attempt instead of causing
	// another rejected handshake.
	token, err := s.backend.client.auth.accessToken(ctx, s.backend.client)
	if err != nil {
		s.noteFailure()
		return nil, fmt.Errorf("stream: authenticate: %w", err)
	}

	negotiateCtx, cancel := context.WithTimeout(ctx, negotiateTimeout)
	defer cancel()

	connection, err := signalr.NewHTTPConnection(negotiateCtx, streamURL,
		signalr.WithHTTPHeaders(func() http.Header {
			header := http.Header{}
			header.Set("Authorization", "Bearer "+token)
			return header
		}))
	if err != nil {
		s.noteFailure()
		return nil, fmt.Errorf("stream: connect: %w", err)
	}
	return connection, nil
}

// onStateChanged reacts to the client's own view of the connection.
func (s *stream) onStateChanged(ctx context.Context, client signalr.Client, state signalr.ClientState) {
	switch state {
	case signalr.ClientConnected:
		s.mu.Lock()
		s.failures = 0
		s.connected = true
		s.lastMessage = time.Now()
		s.mu.Unlock()

		s.log.Info("stream connected")
		// Subscriptions do not survive a reconnect and the REST state has to
		// catch up on whatever happened while the stream was down.
		go s.afterConnect(ctx, client)

	case signalr.ClientConnecting:
		s.mu.Lock()
		s.connected = false
		s.mu.Unlock()

	case signalr.ClientClosed:
		s.mu.Lock()
		s.connected = false
		s.mu.Unlock()
		s.log.Warn("stream closed", "error", client.Err())
		s.noteFailure()
	}
}

// afterConnect re-subscribes and refreshes the state. It runs in its own
// goroutine because Invoke blocks on the answer of the hub, and the state
// observation must not stall behind it.
func (s *stream) afterConnect(ctx context.Context, client signalr.Client) {
	for _, chargerID := range s.backend.chargerIDs() {
		if err := s.subscribe(ctx, client, chargerID); err != nil {
			s.log.Error("could not subscribe to a charger, its state will stay silent until the next reconnect",
				"charger", chargerID, "error", err)
			continue
		}
		s.log.Info("subscribed to charger stream", "charger", chargerID)
	}

	// The stream only reports changes. Whatever happened while it was down is
	// only in the REST state, so that is fetched once per (re)connect.
	s.backend.refreshAll(ctx)
}

// subscribe asks the hub for the observations of one charger, starting with its
// current state so the topics are filled without waiting for the first change.
func (s *stream) subscribe(ctx context.Context, client signalr.Client, chargerID string) error {
	invokeCtx, cancel := context.WithTimeout(ctx, subscribeTimeout)
	defer cancel()

	select {
	case <-invokeCtx.Done():
		return invokeCtx.Err()
	case result := <-client.Invoke("SubscribeWithCurrentState", chargerID, true):
		return result.Error
	}
}

func (s *stream) noteFailure() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures++
}

// noteMessage records that the stream is alive.
func (s *stream) noteMessage() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastMessage = time.Now()
}

// health reports whether the stream is connected and when it last carried
// something.
func (s *stream) health() (connected bool, lastMessage time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.connected, s.lastMessage
}

// receiver is what the SignalR client calls for the hub events. The library
// matches the exported method names against the hub method names, so these two
// spellings are part of the protocol and not free to rename.
type receiver struct {
	signalr.Receiver
	stream *stream
}

// productUpdate is one observation of one charger.
//
// value is always a string on the wire, whatever the observation really is;
// dataType says what it means. Decoding it is bridge.ConvertStreamValue's job
// (nordicopen/pyeasee, utils.py: convert_stream_data).
type productUpdate struct {
	MID       string    `json:"mid"`
	ID        int       `json:"id"`
	DataType  int       `json:"dataType"`
	Value     string    `json:"value"`
	Timestamp time.Time `json:"timestamp"`
}

// commandResponse is how the hub acknowledges a command. Commands are answered
// here rather than by the REST call, which is why the bridge does not have to
// poll for the result of a setpoint.
type commandResponse struct {
	SerialNumber string    `json:"serialNumber"`
	ID           int       `json:"id"`
	Timestamp    time.Time `json:"timestamp"`
	DeliveredAt  time.Time `json:"deliveredAt"`
	WasAccepted  bool      `json:"wasAccepted"`
	ResultCode   string    `json:"resultCode"`
}

// ProductUpdate is the hub event carrying observations.
func (r *receiver) ProductUpdate(update productUpdate) {
	r.stream.noteMessage()
	r.stream.backend.onProductUpdate(update)
}

// CommandResponse is the hub event acknowledging a command.
func (r *receiver) CommandResponse(response commandResponse) {
	r.stream.noteMessage()
	r.stream.backend.onCommandResponse(response)
}
