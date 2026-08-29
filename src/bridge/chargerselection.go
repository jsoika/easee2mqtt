package bridge

import (
	"fmt"
	"sort"
	"strings"
)

// SelectChargers decides which of the chargers an account owns the bridge
// serves.
//
// An empty configuration means all of them, which is the common case: a home
// owner with one wallbox should not have to look its id up. A configured id the
// account does not know is an error rather than a warning — it is a typo, and
// starting anyway would leave a topic namespace that never receives anything
// while the operator waits for values.
//
// The returned order follows the configuration when there is one, and the
// account's order otherwise, so the log and the topic tree stay predictable.
func SelectChargers(configured, available []string) ([]string, error) {
	if len(available) == 0 {
		return nil, fmt.Errorf("the Easee account owns no chargers")
	}

	known := make(map[string]bool, len(available))
	for _, id := range available {
		known[id] = true
	}

	if len(configured) == 0 {
		selected := make([]string, len(available))
		copy(selected, available)
		return selected, nil
	}

	var missing []string
	selected := make([]string, 0, len(configured))
	for _, id := range configured {
		if !known[id] {
			missing = append(missing, id)
			continue
		}
		selected = append(selected, id)
	}

	if len(missing) > 0 {
		found := make([]string, len(available))
		copy(found, available)
		sort.Strings(found)
		return nil, fmt.Errorf("configured charger(s) %s are not on this Easee account; it owns: %s",
			strings.Join(missing, ", "), strings.Join(found, ", "))
	}
	return selected, nil
}
