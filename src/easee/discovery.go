package easee

import (
	"context"
	"fmt"
)

// Charger is what the bridge needs to know about one charger of the account.
type Charger struct {
	ID   string
	Name string
	// SiteID and CircuitID address the charger inside the account's
	// installation. They come from the site endpoint, which has its own tight
	// rate limit, so they are looked up once at start and then remembered.
	SiteID    int
	CircuitID int
	// MaxChargerCurrentA is the ceiling the charger itself enforces. Every
	// setpoint is clamped to it; asking for more than the hardware allows only
	// produces a rejected command.
	MaxChargerCurrentA float64
}

// chargerListEntry is the subset of GET /api/chargers this bridge reads.
type chargerListEntry struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// siteResponse is the subset of GET /api/chargers/{id}/site. A site holds
// circuits, and a circuit holds the chargers wired to it.
type siteResponse struct {
	ID       int `json:"id"`
	Circuits []struct {
		ID       int `json:"id"`
		Chargers []struct {
			ID string `json:"id"`
		} `json:"chargers"`
	} `json:"circuits"`
}

// chargerConfigResponse is the subset of GET /api/chargers/{id}/config.
type chargerConfigResponse struct {
	MaxChargerCurrent float64 `json:"maxChargerCurrent"`
}

// ListChargers returns the chargers the account owns.
func (c *Client) ListChargers(ctx context.Context) ([]Charger, error) {
	var entries []chargerListEntry
	if err := c.get(ctx, "/api/chargers", &entries); err != nil {
		return nil, fmt.Errorf("list chargers: %w", err)
	}

	chargers := make([]Charger, 0, len(entries))
	for _, entry := range entries {
		if entry.ID == "" {
			continue
		}
		chargers = append(chargers, Charger{ID: entry.ID, Name: entry.Name})
	}
	return chargers, nil
}

// Describe fills in the details of one charger: its site and circuit, and the
// current ceiling of the hardware.
//
// The site lookup goes through the strict site budget; the config lookup does
// not, it is an ordinary charger endpoint.
func (c *Client) Describe(ctx context.Context, charger *Charger) error {
	sitePath, err := chargerPath(charger.ID, "site")
	if err != nil {
		return fmt.Errorf("describe charger: %w", err)
	}

	var site siteResponse
	if err := c.getSite(ctx, sitePath, &site); err != nil {
		return fmt.Errorf("describe charger %s: site: %w", charger.ID, err)
	}
	charger.SiteID = site.ID
	charger.CircuitID = circuitOf(site, charger.ID)
	if charger.CircuitID == 0 {
		// Not fatal: nothing this bridge does addresses a circuit, the id is
		// carried for the log and for diagnosing a miswired installation.
		c.log.Warn("charger is not listed on any circuit of its site",
			"charger", charger.ID, "site", site.ID)
	}

	configPath, err := chargerPath(charger.ID, "config")
	if err != nil {
		return fmt.Errorf("describe charger: %w", err)
	}
	var config chargerConfigResponse
	if err := c.get(ctx, configPath, &config); err != nil {
		return fmt.Errorf("describe charger %s: config: %w", charger.ID, err)
	}
	charger.MaxChargerCurrentA = config.MaxChargerCurrent

	return nil
}

// circuitOf finds the circuit a charger is wired to, 0 when the site does not
// list it.
func circuitOf(site siteResponse, chargerID string) int {
	for _, circuit := range site.Circuits {
		for _, charger := range circuit.Chargers {
			if charger.ID == chargerID {
				return circuit.ID
			}
		}
	}
	return 0
}
