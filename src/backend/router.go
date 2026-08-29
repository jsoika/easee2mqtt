package backend

import (
	"log/slog"
	"sync"

	"github.com/jsoika/easee2mqtt/src/bridge"
)

// Router turns the raw payloads of the command topics into backend calls. It
// sits between internal/mqtt and the backend so neither of them has to know how
// a payload is spelled or which backend is running.
type Router struct {
	backend Backend
	log     *slog.Logger

	mu sync.Mutex
	// limitKnown marks the chargers whose current limit has already been set in
	// this process run, so a retained value cannot overwrite a fresher one.
	limitKnown map[string]bool
}

// NewRouter builds the command router for one backend.
func NewRouter(b Backend, logger *slog.Logger) *Router {
	return &Router{
		backend:    b,
		log:        logger.With("component", "command"),
		limitKnown: make(map[string]bool),
	}
}

// Command executes a command received on the MQTT namespace of one charger.
// Errors are logged rather than returned: the caller is a subscription callback
// with nobody to hand them to.
func (r *Router) Command(chargerID, command, payload string) {
	switch command {
	case bridge.TopicSetEnable:
		on, err := bridge.ParseEnablePayload(payload)
		if err != nil {
			r.log.Error("invalid enable command", "charger", chargerID, "error", err)
			return
		}
		if err := r.backend.SetEnabled(chargerID, on); err != nil {
			r.log.Error("enable command failed", "charger", chargerID, "enabled", on, "error", err)
		}

	case bridge.TopicSetMaxCurrent:
		amps, err := bridge.ParseMaxCurrentPayload(payload)
		if err != nil {
			r.log.Error("invalid maxcurrent command", "charger", chargerID, "error", err)
			return
		}
		r.noteLimitKnown(chargerID)
		if err := r.backend.SetMaxCurrent(chargerID, amps); err != nil {
			r.log.Error("maxcurrent command failed", "charger", chargerID, "amps", amps, "error", err)
		}

	default:
		r.log.Warn("unknown command", "charger", chargerID, "command", command)
	}
}

// Restore takes the current limit back from the retained maxcurrent topic after
// a restart, so a controller that writes a limit once an hour does not leave the
// bridge without one.
//
// It applies only while no limit is known yet. The bridge publishes that topic
// itself, so the subscription also receives the echo of its own writes; a
// controller value that arrived in the meantime must win over it.
func (r *Router) Restore(chargerID, payload string) {
	amps, err := bridge.ParseMaxCurrentPayload(payload)
	if err != nil {
		r.log.Warn("ignoring unusable retained current limit", "charger", chargerID, "error", err)
		return
	}
	if !r.noteLimitKnown(chargerID) {
		return
	}

	r.log.Info("restored current limit from retained topic", "charger", chargerID, "amps", amps)
	if err := r.backend.SetMaxCurrent(chargerID, amps); err != nil {
		r.log.Error("could not apply the restored current limit", "charger", chargerID, "amps", amps, "error", err)
	}
}

// noteLimitKnown records that the limit of a charger is now known and reports
// whether this call is the one that made it known.
func (r *Router) noteLimitKnown(chargerID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	first := !r.limitKnown[chargerID]
	r.limitKnown[chargerID] = true
	return first
}
