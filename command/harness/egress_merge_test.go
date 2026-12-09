package harness

import (
	"testing"

	leapi "github.com/harness/lite-engine/api"
)

// The sidecar flag is the stage's choice, so the runner must carry it from the
// request through the merge. Dropping it would silently turn the redirect off.
func TestMergeEgressPolicyKeepsTheSidecarFlag(t *testing.T) {
	tests := []struct {
		name     string
		existing *leapi.EgressPolicy
		want     bool
	}{
		{
			name:     "flag on in the request",
			existing: &leapi.EgressPolicy{Username: "acct", Password: "token", SidecarEnabled: true},
			want:     true,
		},
		{
			name:     "flag off in the request",
			existing: &leapi.EgressPolicy{Username: "acct", Password: "token"},
			want:     false,
		},
		{
			name:     "no request policy",
			existing: nil,
			want:     false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mergeEgressPolicy(tt.existing, "http://172.16.0.11:3128", "localhost")
			if got == nil {
				t.Fatal("merge returned nil for a stage with a proxy URL")
			}
			if got.SidecarEnabled != tt.want {
				t.Fatalf("SidecarEnabled = %v, want %v", got.SidecarEnabled, tt.want)
			}
			if got.ProxyURL != "http://172.16.0.11:3128" {
				t.Fatalf("ProxyURL = %q, want the runner-known proxy", got.ProxyURL)
			}
		})
	}
}

// A step without credentials must not get a proxy URL in its env: it would be rejected by
// the fleet proxy and would replace the setup-time proxy env. Credentialed steps keep it.
func TestStepProxyForRequiresCredentials(t *testing.T) {
	const proxy = "http://172.16.0.11:3128"
	tests := []struct {
		name   string
		policy *leapi.EgressPolicy
		want   string
	}{
		{name: "nil policy", policy: nil, want: ""},
		{name: "no credentials", policy: &leapi.EgressPolicy{ProxyURL: proxy}, want: ""},
		{name: "username only", policy: &leapi.EgressPolicy{ProxyURL: proxy, Username: "u"}, want: ""},
		{name: "password only", policy: &leapi.EgressPolicy{ProxyURL: proxy, Password: "p"}, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := stepProxyFor(tt.policy); got != tt.want {
				t.Fatalf("stepProxyFor() = %q, want %q", got, tt.want)
			}
		})
	}

	got := stepProxyFor(&leapi.EgressPolicy{ProxyURL: proxy, Username: "user|a", Password: "pw"})
	if got == "" || got == proxy {
		t.Fatalf("credentialed step should get an authenticated proxy URL, got %q", got)
	}
}
