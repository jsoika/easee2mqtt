// Package bridge holds the complete translation and decision logic between the
// Easee cloud API and the MQTT topic schema. Everything in here is a pure
// function: values in, values out, no network, no MQTT client, no logging side
// effects. The I/O layer (internal/easee) only calls into this package.
package bridge

// ChargerStatus is the single letter evcc expects on the status topic of a
// custom MQTT charger.
//
// evcc's api.ChargeStatus only defines "A", "B" and "C" (github.com/evcc-io/evcc,
// api package) — there is no fourth letter for "cannot charge", so StatusError
// resolves to one of the three real letters; see below.
type ChargerStatus string

const (
	// StatusNotConnected: no vehicle plugged in.
	StatusNotConnected ChargerStatus = "A"
	// StatusConnected: vehicle plugged in, not charging.
	StatusConnected ChargerStatus = "B"
	// StatusCharging: vehicle plugged in and drawing power.
	StatusCharging ChargerStatus = "C"
	// StatusError: charger cannot charge right now. Wire-identical to
	// StatusConnected — "B" is the closest true statement evcc's three letter
	// vocabulary has for "something is wrong, no energy is flowing". The
	// distinct Go name is kept for the intent at the call sites, not because
	// the wire value differs.
	StatusError ChargerStatus = "B"
)
