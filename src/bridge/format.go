package bridge

import "strconv"

// FormatBool renders the payload of the boolean topics (enabled, available).
func FormatBool(value bool) string {
	return strconv.FormatBool(value)
}

// FormatNumber renders the payload of the numeric topics (power, energy).
//
// The shortest round-trippable representation is used so that 15230 Wh become
// "15.23" and not "15.230000", which some MQTT consumers display verbatim.
func FormatNumber(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}
