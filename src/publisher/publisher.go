// Package publisher owns the merged state of every charger and mirrors it onto
// MQTT. It is shared by both backends: a backend reports what it observed, and
// how that reaches the broker — merging, formatting, the republish, the replay
// after an outage — is decided here exactly once.
package publisher

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/jsoika/easee2mqtt/src/bridge"
)

// Client is the broker connection of a single charger, implemented by
// internal/mqtt.
type Client interface {
	Publish(topicSuffix, payload string) error
	Connected() bool
}

// Publisher keeps the last known state per charger and publishes the parts of it
// that change.
type Publisher struct {
	log     *slog.Logger
	clients map[string]Client

	mu       sync.Mutex
	chargers map[string]*chargerState
}

// chargerState is the merged view of one charger plus what has actually reached
// the broker.
type chargerState struct {
	state bridge.State
	// published is the last payload per topic suffix that the broker accepted.
	// It exists so an unchanged value is not written on every observation, and
	// so a failed publish is retried instead of being counted as done.
	published map[string]string
	// failing keeps a broker outage from filling the log: with the periodic
	// republish running, every topic would otherwise report the same failure
	// again on every interval.
	failing bool
}

// New builds the publisher for the configured chargers, one client each.
func New(clients map[string]Client, logger *slog.Logger) *Publisher {
	p := &Publisher{
		log:      logger.With("component", "publisher"),
		clients:  clients,
		chargers: make(map[string]*chargerState, len(clients)),
	}
	for id := range clients {
		p.chargers[id] = &chargerState{published: make(map[string]string)}
	}
	return p
}

// Update merges what a backend observed into the known state and writes the
// topics whose payload changed. It is the StateFunc handed to the backend.
func (p *Publisher) Update(chargerID string, update bridge.State) {
	p.mu.Lock()
	charger, ok := p.chargers[chargerID]
	if !ok {
		p.mu.Unlock()
		p.log.Warn("state update for an unconfigured charger", "charger", chargerID)
		return
	}
	charger.state = bridge.MergeState(charger.state, update)
	changed := make(map[string]string)
	for suffix, payload := range charger.state.Payloads() {
		if previous, sent := charger.published[suffix]; !sent || previous != payload {
			changed[suffix] = payload
		}
	}
	p.mu.Unlock()

	p.write(chargerID, changed)
}

// PublishAll re-sends everything known about a charger, whether it changed or
// not. It runs after every broker (re)connect, because a restarted broker has
// lost the retained messages, and periodically, because consumers such as evcc
// treat a value that has not arrived within their timeout as outdated while a
// charger status can stay unchanged for hours.
func (p *Publisher) PublishAll(chargerID string) {
	p.mu.Lock()
	charger, ok := p.chargers[chargerID]
	if !ok {
		p.mu.Unlock()
		return
	}
	payloads := charger.state.Payloads()
	p.mu.Unlock()

	p.write(chargerID, payloads)
}

// State returns the merged state of a charger, for the health endpoint and the
// staleness checks.
func (p *Publisher) State(chargerID string) (bridge.State, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	charger, ok := p.chargers[chargerID]
	if !ok {
		return bridge.State{}, false
	}
	return charger.state, true
}

// Republish re-sends the state of every charger until the context is cancelled.
// It returns before the caller disconnects from the broker, so no publish races
// with the shutdown.
func (p *Publisher) Republish(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			for id := range p.clients {
				p.PublishAll(id)
			}
		}
	}
}

// write pushes payloads to the broker and records what got through. A failing
// publish is logged and dropped rather than retried here: blocking a backend
// handler on the broker would stall the charger, and the next update or
// republish sends the value again.
func (p *Publisher) write(chargerID string, payloads map[string]string) {
	client, ok := p.clients[chargerID]
	if !ok {
		return
	}

	for suffix, payload := range payloads {
		err := client.Publish(suffix, payload)
		if first := p.notePublishResult(chargerID, suffix, payload, err == nil); err != nil {
			if first {
				p.log.Warn("publish failed, muting further failures until it recovers",
					"charger", chargerID, "topic", suffix, "error", err)
				continue
			}
			p.log.Debug("publish failed", "charger", chargerID, "topic", suffix, "error", err)
			continue
		} else if first {
			p.log.Info("publishing recovered", "charger", chargerID)
		}
	}
}

// notePublishResult records a successful payload and whether publishing works.
// It reports whether this call is the change of state — the first failure of an
// outage, or the first success after one.
func (p *Publisher) notePublishResult(chargerID, suffix, payload string, ok bool) bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	charger, known := p.chargers[chargerID]
	if !known {
		return false
	}
	if ok {
		charger.published[suffix] = payload
	}

	changed := charger.failing == ok
	charger.failing = !ok
	return changed
}
