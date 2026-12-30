package drivers

import (
	"encoding/json"
	"testing"
)

func TestMatchLabels(t *testing.T) {
	have := map[string]string{"a": "1", "b": "2"}
	tests := []struct {
		name string
		want map[string]string
		ok   bool
	}{
		{"empty want matches", map[string]string{}, true},
		{"subset matches", map[string]string{"a": "1"}, true},
		{"all match", map[string]string{"a": "1", "b": "2"}, true},
		{"value differs", map[string]string{"a": "2"}, false},
		{"key missing", map[string]string{"c": "1"}, false},
		{"empty value is not missing key", map[string]string{"c": ""}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := MatchLabels(have, tt.want); got != tt.ok {
				t.Fatalf("MatchLabels(%v, %v) = %v, want %v", have, tt.want, got, tt.ok)
			}
		})
	}
	if MatchLabels(nil, map[string]string{"a": "1"}) {
		t.Fatal("nil have must not match a non-empty want")
	}
}

func TestMarshalListLabels(t *testing.T) {
	if got := MarshalListLabels(nil); got != nil {
		t.Fatalf("nil labels: got %s, want nil", got)
	}
	got := MarshalListLabels(map[string]string{"k": "v"})
	var back map[string]string
	if err := json.Unmarshal(got, &back); err != nil || back["k"] != "v" {
		t.Fatalf("round trip failed: %s, %v", got, err)
	}
}
