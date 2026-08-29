package easee

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/jsoika/easee2mqtt/src/backend"
	"github.com/jsoika/easee2mqtt/src/bridge"
	"github.com/jsoika/easee2mqtt/src/config"
)

// Backend drives the chargers of one Easee account through the cloud API.
type Backend struct {
	cfg    config.Config
	log    *slog.Logger
	client *Client
	emit   backend.StateFunc

	stream *stream

	mu sync.Mutex
	// chargers is what discovery found, keyed by charger id.
	chargers map[string]*Charger
	// order keeps the charger ids in the order they were selected, so logs and
	// the topic tree stay predictable.
	order []string
	// runtimes is the volatile per charger state, see chargerRuntime.
	runtimes map[string]*chargerRuntime
	// runCtx is the context of Run, so a command arriving through MQTT is bound
	// to the lifetime of the bridge rather than running past its shutdown.
	runCtx context.Context
}

// freshnessInterval is how often the two staleness signals are evaluated. It is
// well below both thresholds, so the delay it adds to noticing is negligible
// while it costs no API requests at all — both signals are read from state the
// bridge already holds.
const freshnessInterval = 30 * time.Second

var _ backend.Backend = (*Backend)(nil)

// New builds the cloud backend. Nothing talks to the network until Chargers.
func New(cfg config.Config, logger *slog.Logger, emit backend.StateFunc) (*Backend, error) {
	client, err := NewClient(cfg.EaseeUsername, cfg.EaseePassword, logger)
	if err != nil {
		return nil, err
	}

	b := &Backend{
		cfg:      cfg,
		log:      logger.With("component", "easee"),
		client:   client,
		emit:     emit,
		chargers: make(map[string]*Charger),
		runtimes: make(map[string]*chargerRuntime),
		runCtx:   context.Background(),
	}
	b.stream = newStream(b)
	return b, nil
}

// Run keeps the stream connected and the state fresh until the context ends.
func (b *Backend) Run(ctx context.Context) error {
	b.mu.Lock()
	b.runCtx = ctx
	b.mu.Unlock()

	// The stream only reports changes, so the topics would stay empty until the
	// charger next changes something — for a car plugged in overnight, hours.
	// One REST read per charger fills them within seconds of the start.
	b.refreshAll(ctx)

	var workers sync.WaitGroup
	workers.Add(1)
	go func() {
		defer workers.Done()
		b.watchFreshness(ctx)
	}()

	if interval := renewInterval(b.cfg.EaseeCurrentTTL); interval > 0 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			b.renewLoop(ctx, interval)
		}()
		b.log.Info("current setpoints expire and are renewed",
			"time_to_live", b.cfg.EaseeCurrentTTL.String(), "renew_every", interval.String())
	} else {
		b.log.Warn("current setpoints are sent without an expiry; a setpoint stays in force if this bridge dies",
			"variable", "EASEE_CURRENT_TTL")
	}

	// The REST refresh otherwise only runs at start and after a stream
	// reconnect, so a charger's own pulse never advances on a stream that stays
	// up for longer than EaseeOfflineDelay — the slow offline signal would fire
	// once and never clear again. Refreshing well within that window keeps it
	// honest independently of the stream's health.
	refreshInterval := b.cfg.EaseeOfflineDelay / 2
	workers.Add(1)
	go func() {
		defer workers.Done()
		b.refreshLoop(ctx, refreshInterval)
	}()

	err := b.stream.run(ctx)
	workers.Wait()
	return err
}

// watchFreshness publishes the offline state when either staleness signal fires.
func (b *Backend) watchFreshness(ctx context.Context) {
	ticker := time.NewTicker(freshnessInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			b.checkFreshness()
		}
	}
}

// checkFreshness evaluates both signals for every charger.
func (b *Backend) checkFreshness() {
	connected, lastMessage := b.stream.health()
	now := time.Now()

	for _, chargerID := range b.chargerIDs() {
		runtime := b.runtime(chargerID)
		runtime.mu.Lock()
		pulse := runtime.latestPulse
		wasOffline := runtime.offline
		runtime.mu.Unlock()

		verdict := bridge.AssessFreshness(bridge.FreshnessRequest{
			Now:               now,
			StreamConnected:   connected,
			LastStreamMessage: lastMessage,
			StaleAfter:        b.cfg.EaseeStaleAfter,
			LatestPulse:       pulse,
			OfflineDelay:      b.cfg.EaseeOfflineDelay,
		})

		runtime.mu.Lock()
		runtime.offline = verdict.Stale()
		runtime.mu.Unlock()

		if !verdict.Stale() {
			if wasOffline {
				b.log.Info("charger state is fresh again", "charger", chargerID)
			}
			continue
		}
		if !wasOffline {
			b.log.Warn("publishing the offline state, the charger state is not trustworthy",
				"charger", chargerID, "reason", verdict.Reason)
		}
		// Republished on every tick, not only on the transition: the periodic
		// republish would otherwise re-assert whatever was last observed.
		b.publish(chargerID, verdict.Update)
	}
}

// renewLoop rewrites the setpoints before their time to live expires.
func (b *Backend) renewLoop(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			b.renewSetpoints()
		}
	}
}

// context is the lifetime a command runs under.
func (b *Backend) context() context.Context {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.runCtx
}

// Chargers authenticates and discovers what the account owns.
//
// This is where a wrong password or a mistyped charger id stops the bridge, with
// a message naming what the account actually has — the alternative is a topic
// tree that stays empty while the operator waits for values.
func (b *Backend) Chargers(ctx context.Context) ([]string, error) {
	if err := b.client.Login(ctx); err != nil {
		return nil, err
	}

	discovered, err := b.client.ListChargers(ctx)
	if err != nil {
		return nil, err
	}

	available := make([]string, 0, len(discovered))
	byID := make(map[string]Charger, len(discovered))
	for _, charger := range discovered {
		available = append(available, charger.ID)
		byID[charger.ID] = charger
	}
	sort.Strings(available)

	selected, err := bridge.SelectChargers(b.cfg.EaseeChargerIDs, available)
	if err != nil {
		return nil, err
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	b.order = selected
	for _, id := range selected {
		charger := byID[id]
		// The site endpoint has a budget of ten requests per hour, so this runs
		// once per start and the result is kept for the process lifetime.
		if err := b.client.Describe(ctx, &charger); err != nil {
			return nil, err
		}
		b.chargers[id] = &charger

		b.log.Info("discovered charger",
			"charger", id,
			"name", charger.Name,
			"site", charger.SiteID,
			"circuit", charger.CircuitID,
			"max_charger_current", charger.MaxChargerCurrentA)
	}

	return selected, nil
}

// Healthy reports whether the backend can currently do its job.
//
// Both halves have to hold: without a valid token nothing can be commanded, and
// without the stream nothing is observed, so a bridge missing either is serving
// values nobody should regulate on. A single charger that has gone offline is
// explicitly not part of this — that is normal operation and shows up in that
// charger's own state.
func (b *Backend) Healthy() error {
	if !b.client.Authenticated() {
		return fmt.Errorf("not authenticated against the Easee cloud")
	}
	if connected, _ := b.stream.health(); !connected {
		return fmt.Errorf("not connected to the Easee cloud stream")
	}
	return nil
}

// charger returns the discovered charger, or an error naming the ids that exist.
func (b *Backend) charger(chargerID string) (*Charger, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	charger, ok := b.chargers[chargerID]
	if !ok {
		return nil, fmt.Errorf("%q is not one of the discovered chargers %v", chargerID, b.order)
	}
	return charger, nil
}

func (b *Backend) report(chargerID string, update bridge.State) {
	b.emit(chargerID, update)
}

// chargerIDs is the discovered list, safe to iterate outside the lock.
func (b *Backend) chargerIDs() []string {
	b.mu.Lock()
	defer b.mu.Unlock()

	ids := make([]string, len(b.order))
	copy(ids, b.order)
	return ids
}
