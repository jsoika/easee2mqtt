// Package backend defines what a way of talking to a wallbox has to provide, so
// that the MQTT layer above it does not know the details of internal/easee, the
// one implementation that reaches it, through the Easee cloud API.
package backend

import (
	"context"

	"github.com/jsoika/easee2mqtt/src/bridge"
)

// StateFunc receives what a backend has learned about one charger.
//
// The update is partial: only the fields the backend actually observed are set,
// everything else stays nil and keeps its previous value (see bridge.MergeState).
// The cloud backend delivers one observation per message, so anything else would
// erase the rest of the state on every update.
//
// Implementations must be safe for concurrent use: the backend reports from
// several goroutines.
type StateFunc func(chargerID string, update bridge.State)

// Backend is one way of reaching the configured chargers.
type Backend interface {
	// Chargers reports the ids this backend serves, once, before Run. Needed
	// up front because each charger gets its own broker connection, and MQTT
	// allows only one last will per connection.
	Chargers(ctx context.Context) ([]string, error)

	// Run serves the backend until the context is cancelled. It blocks and
	// returns an error only when the backend could not keep running; ordinary
	// disruptions (a charger going offline, a lost cloud connection) are handled
	// internally and reported through the state instead.
	Run(ctx context.Context) error

	// SetEnabled starts or stops a charging session.
	SetEnabled(chargerID string, on bool) error

	// SetMaxCurrent applies the charging current limit in amperes. The value a
	// charger actually confirms is reported back through the StateFunc, which is
	// not necessarily the value passed in — the backend clamps.
	SetMaxCurrent(chargerID string, amps float64) error

	// Healthy reports whether the backend can currently do its job at all, for
	// the /healthz endpoint. A single charger that is offline is not an unhealthy
	// backend: that is normal operation and shows up in the charger's state.
	Healthy() error
}
