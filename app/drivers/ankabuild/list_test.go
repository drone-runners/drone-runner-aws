package ankabuild

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/drone-runners/drone-runner-aws/app/drivers"
	"github.com/drone-runners/drone-runner-aws/types"
)

// stubClient is a minimal Client for tests; only the funcs a test sets are expected to be called.
type stubClient struct {
	VMCreateFunc func(ctx context.Context, params *createVMParams) (*createVMResponse, error)
	ListVMFunc   func(ctx context.Context) (*listResponse, error)
}

func (s *stubClient) VMCreate(ctx context.Context, params *createVMParams) (*createVMResponse, error) {
	return s.VMCreateFunc(ctx, params)
}
func (s *stubClient) VMDelete(context.Context, string) error { return nil }
func (s *stubClient) VMFind(context.Context, string) (*vmResponse, error) {
	return &vmResponse{}, nil
}
func (s *stubClient) Status(context.Context) (*statusResponse, error) { return &statusResponse{}, nil }
func (s *stubClient) ListVM(ctx context.Context) (*listResponse, error) {
	return s.ListVMFunc(ctx)
}

func TestList_RequiresFilter(t *testing.T) {
	c := &config{ankaClient: &stubClient{ListVMFunc: func(context.Context) (*listResponse, error) {
		t.Fatal("ListVM must not be called without a filter")
		return nil, nil
	}}}
	_, err := c.List(context.Background(), map[string]string{})
	assert.ErrorIs(t, err, drivers.ErrListFilterRequired)
}

func TestCreate_StoresVMLabelsInExternalID(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var got *createVMParams
	c := &config{userData: "#!/bin/sh", ankaClient: &stubClient{
		VMCreateFunc: func(_ context.Context, params *createVMParams) (*createVMResponse, error) {
			got = params
			// Stop Create right after the request is captured instead of polling FindVM.
			cancel()
			return &createVMResponse{Body: []string{"id-1"}}, nil
		},
	}}
	opts := &types.InstanceCreateOpts{
		RunnerName: "runner", PoolName: "pool",
		VMLabels: map[string]string{"harness-stage-execution-id": "stage-1"},
	}

	_, err := c.Create(ctx, opts)
	require.ErrorIs(t, err, context.Canceled)
	require.NotNil(t, got)
	assert.Equal(t, map[string]string{"harness-stage-execution-id": "stage-1"}, labelsFromExternalID(got.ExternalID))
}

func TestList_FiltersAndMaps(t *testing.T) {
	created := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	match := `{"harness-stage-execution-id":"stage-1","pool_id":"p1"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/api/v1/vm", r.URL.Path)
		vm := func(state string) map[string]any {
			return map[string]any{"instance_state": state, "cr_time": created.Format(time.RFC3339)}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "OK", "body": []map[string]any{
			{"instance_id": "i-match", "name": "runner-pool-a", "external_id": match, "vm": vm("Started")},
			{"instance_id": "i-terminating", "name": "b", "external_id": match, "vm": vm("Terminating")},
			{"instance_id": "i-terminated", "name": "c", "external_id": match, "vm": vm("Terminated")},
			{"instance_id": "i-other", "name": "d", "external_id": `{"harness-stage-execution-id":"stage-2"}`, "vm": vm("Started")},
			{"instance_id": "i-foreign", "name": "e", "external_id": "not-json", "vm": vm("Started")},
			{"instance_id": "i-none", "name": "f", "external_id": nil, "vm": vm("Started")},
		}})
	}))
	defer srv.Close()

	c := &config{ankaClient: NewClient(srv.URL, "tok")}
	got, err := c.List(context.Background(), map[string]string{"harness-stage-execution-id": "stage-1"})
	require.NoError(t, err)
	require.Len(t, got, 1)

	inst := got[0]
	assert.Equal(t, "i-match", inst.ID)
	assert.Equal(t, "runner-pool-a", inst.Name)
	assert.Equal(t, types.AnkaBuild, inst.Provider)
	assert.Equal(t, created.Unix(), inst.Started)
	assert.JSONEq(t, match, string(inst.Labels))
}

func TestList_PropagatesAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	c := &config{ankaClient: NewClient(srv.URL, "tok")}
	_, err := c.List(context.Background(), map[string]string{"k": "v"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "client error 401")
}

func TestExternalIDRoundTrip(t *testing.T) {
	assert.Equal(t, "", externalIDFromLabels(nil))
	labels := map[string]string{"a": "1", "b": "2"}
	assert.Equal(t, labels, labelsFromExternalID(externalIDFromLabels(labels)))
	assert.Nil(t, labelsFromExternalID(42.0))
	assert.Nil(t, labelsFromExternalID(""))
}
