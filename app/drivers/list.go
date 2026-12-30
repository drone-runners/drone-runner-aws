package drivers

import (
	"encoding/json"
	"errors"
)

// ErrListFilterRequired is returned by Driver.List when no label filter is given.
// An empty filter would match every instance the driver can see.
var ErrListFilterRequired = errors.New("list: at least one label filter is required")

// MatchLabels reports whether have contains every key/value pair in want.
func MatchLabels(have, want map[string]string) bool {
	for k, v := range want {
		got, ok := have[k]
		if !ok || got != v {
			return false
		}
	}
	return true
}

// MarshalListLabels encodes provider-side labels for Instance.Labels.
func MarshalListLabels(labels map[string]string) []byte {
	if len(labels) == 0 {
		return nil
	}
	b, err := json.Marshal(labels)
	if err != nil {
		return nil
	}
	return b
}
