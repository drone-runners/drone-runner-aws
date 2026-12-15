package orka

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/drone-runners/drone-runner-aws/app/lehelper"
	"github.com/drone-runners/drone-runner-aws/types"
)

func newTestEphemeralOpts() *types.InstanceCreateOpts {
	return &types.InstanceCreateOpts{
		EphemeralDelegate:       true,
		RunnerName:              "test-runner",
		PoolName:                "test-pool",
		Platform:                types.Platform{OS: "darwin", Arch: "arm64"},
		DelegatePath:            "https://dl.example.com/delegates/3.9.0",
		DelegateFallbackPath:    "https://fallback.example.com/delegates/3.9.0",
		DelegateToken:           "tok",
		AccountID:               "acct1",
		DelegateManagerEndpoint: "https://app.harness.io",
		DelegateName:            "vm-delegate",
		DelegateTransactionID:   "txn1",
	}
}

func TestGenerateUserData_Ephemeral_RendersDelegateBootstrap(t *testing.T) {
	c := newTestConfig(&mockClient{})
	opts := newTestEphemeralOpts()

	got, err := c.generateUserData(opts)

	require.NoError(t, err)
	assert.Contains(t, got, "com.harness.delegate", "must install the delegate as its own LaunchDaemon")
	assert.Contains(t, got, "https://dl.example.com/delegates/3.9.0/delegate-darwin-arm64")
	assert.Contains(t, got, "https://fallback.example.com/delegates/3.9.0/delegate-darwin-arm64")
	assert.NotContains(t, got, "docker", "Orka's ephemeral delegate must not depend on Docker")
	assert.NotContains(t, got, "/usr/local/bin/wget", "Orka's ephemeral delegate must use curl, not wget")

	wantConfigEnv := base64.StdEncoding.EncodeToString([]byte(lehelper.DelegateConfigEnv(opts)))
	assert.Contains(t, got, wantConfigEnv, "rendered script must embed the delegate's config.env")
}

func TestGenerateUserData_Ephemeral_HonorsVMUsername(t *testing.T) {
	c := newTestConfig(&mockClient{})
	opts := newTestEphemeralOpts()
	opts.VMUsername = "ci"

	got, err := c.generateUserData(opts)

	require.NoError(t, err)
	assert.Contains(t, got, `<string>ci</string>`, "LaunchDaemon UserName must be set")
	assert.Contains(t, got, `HOME="/Users/ci"`)
	assert.NotContains(t, got, `HOME="/var/root"`)
}

func TestGenerateUserData_Ephemeral_NoVMUsernameRunsAsRoot(t *testing.T) {
	c := newTestConfig(&mockClient{})
	opts := newTestEphemeralOpts()
	opts.VMUsername = ""

	got, err := c.generateUserData(opts)

	require.NoError(t, err)
	assert.NotContains(t, got, "<key>UserName</key>")
	assert.Contains(t, got, `HOME="/var/root"`)
}

func TestGenerateUserData_Ephemeral_MissingDelegatePath(t *testing.T) {
	c := newTestConfig(&mockClient{})
	opts := newTestEphemeralOpts()
	opts.DelegatePath = ""

	_, err := c.generateUserData(opts)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "delegate download path is required")
}

// TestGenerateUserData_NonEphemeral_Unchanged pins the existing 3.x lite-engine flow: it must
// render byte-for-byte the same output as calling lehelper.GenerateUserdata directly, regardless
// of the new ephemeral branch added to generateUserData.
func TestGenerateUserData_NonEphemeral_Unchanged(t *testing.T) {
	c := newTestConfig(&mockClient{})
	opts := newTestOpts()

	got, err := c.generateUserData(opts)
	require.NoError(t, err)

	want, err := lehelper.GenerateUserdata(c.userData, opts)
	require.NoError(t, err)

	assert.Equal(t, want, got)
}

// TestCreate_Ephemeral_DeliversScriptViaCustomMetadata confirms the rendered ephemeral script
// reaches Orka through the same customMetadata.startup_script channel the 3.x lite-engine flow
// already uses (the only delivery channel this clone supports).
func TestCreate_Ephemeral_DeliversScriptViaCustomMetadata(t *testing.T) {
	var gotMetadata map[string]string
	mock := &mockClient{
		DeployVMFunc: func(ctx context.Context, namespace string, req *deployVMRequest) (*deployVMResponse, error) {
			gotMetadata = req.CustomMetadata
			return &deployVMResponse{IP: "10.0.0.9", Status: vmStatusRunning}, nil
		},
	}
	c := newTestConfig(mock)

	_, err := c.Create(context.Background(), newTestEphemeralOpts())
	require.NoError(t, err)

	encoded, ok := gotMetadata[startupScriptKey]
	require.True(t, ok, "ephemeral script must be delivered under the startup_script key")
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	require.NoError(t, err)
	assert.Contains(t, string(decoded), "com.harness.delegate")
	assert.False(t, strings.Contains(string(decoded), "com.harness.lite-engine"),
		"ephemeral VMs must not get the lite-engine bootstrap script")
}
