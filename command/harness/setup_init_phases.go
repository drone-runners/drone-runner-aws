package harness

import (
	"context"
	"fmt"
	"time"

	"github.com/drone/runner-go/logger"
	"github.com/harness/lite-engine/api"
	lehttp "github.com/harness/lite-engine/cli/client"

	"github.com/drone-runners/drone-runner-aws/app/drivers"
	"github.com/drone-runners/drone-runner-aws/app/lehelper"
	"github.com/drone-runners/drone-runner-aws/metric"
	"github.com/drone-runners/drone-runner-aws/types"
)

// tagAndConnectInstance stamps the instance with the current stage, pushes tags to the driver,
// and constructs the lite-engine client - the local/state-preparation work in handleSetup that
// sits between a successful Provision/resume and the health-check phase. All three failures are
// bucketed under InitReasonStateFailed (see setup_init_metrics.go's InitReason doc comment):
// none of them are cloud-VM-creation, health-check, or lite-engine-setup failures.
// When asyncTags is set, the driver tags are pushed in the background and a tag failure is
// only logged (see setInstanceTagsAsync).
func tagAndConnectInstance(
	ctx context.Context,
	poolManager drivers.IManager,
	instance *types.Instance,
	pool, stageRuntimeID, accountID string,
	tags map[string]string,
	asyncTags bool,
	enableMock bool,
	mockTimeout int,
) (lehttp.Client, error) {
	instance.Stage = stageRuntimeID
	instance.Updated = time.Now().Unix()
	if err := poolManager.Update(ctx, instance); err != nil {
		return nil, fmt.Errorf("failed to tag: %w", err)
	}
	instanceTags := withHarnessAccountID(tags, instance, accountID)
	if asyncTags {
		setInstanceTagsAsync(ctx, poolManager, pool, instance, instanceTags)
	} else if err := poolManager.SetInstanceTags(ctx, pool, instance, instanceTags); err != nil {
		return nil, fmt.Errorf("failed to add tags to the instance: %w", err)
	}
	client, err := lehelper.GetClient(instance, poolManager.GetTLSServerName(), instance.Port, enableMock, mockTimeout)
	if err != nil {
		return nil, fmt.Errorf("failed to create LE client: %w", err)
	}
	return client, nil
}

// setInstanceTagsAsync pushes the tags of a claimed hotpool instance in the background, on a
// context detached from the request's cancellation. Tags are best-effort metadata that
// lite-engine does not read, so a failure is logged and does not fail the stage.
func setInstanceTagsAsync(
	ctx context.Context,
	poolManager drivers.IManager,
	pool string,
	instance *types.Instance,
	tags map[string]string,
) {
	if len(tags) == 0 {
		return
	}
	instCopy := *instance
	asyncCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), drivers.ClaimTagWriteTimeout)
	go func() {
		defer cancel()
		defer func() {
			if r := recover(); r != nil {
				logger.FromContext(asyncCtx).WithField("panic", r).Errorln("setup: panic while adding tags to the instance")
			}
		}()
		if err := poolManager.SetInstanceTags(asyncCtx, pool, &instCopy, tags); err != nil {
			logger.FromContext(asyncCtx).WithError(err).
				WithField("instance_id", instCopy.ID).
				WithField("pool", pool).
				Warnln("setup: failed to add tags to the instance; continuing")
		}
	}()
}

const harnessAccountIDMetadataKey = "harnessAccountId"

// withHarnessAccountID adds the real account id to the tags of a GCP instance, where tags are
// stored as case-preserving instance metadata. The input map is not modified.
func withHarnessAccountID(tags map[string]string, instance *types.Instance, accountID string) map[string]string {
	if instance.Provider != types.Google || accountID == "" {
		return tags
	}
	out := make(map[string]string, len(tags)+1)
	for k, v := range tags {
		out[k] = v
	}
	out[harnessAccountIDMetadataKey] = accountID
	return out
}

// runHealthCheckPhase runs the lite-engine health check and instruments
// runner_vm_health_check_attempts_total/_duration_seconds around it, isolated from the
// surrounding provision/tag/setup work in handleSetup.
func runHealthCheckPhase(
	ctx context.Context,
	client lehttp.Client,
	req *api.HealthRequest,
	metrics *metric.Metrics,
	pool, zone, vmType, source string,
) error {
	start := time.Now()
	_, err := client.RetryHealth(ctx, req)
	outcome, reason := classifyPhaseOutcome(ctx, err, InitReasonHealthFailed)
	metrics.RecordVMHealthCheckAttempt(pool, zone, vmType, source, outcome, reason)
	metrics.RecordVMHealthCheckDuration(pool, zone, vmType, source, outcome, time.Since(start))
	return err
}

// runSetupPhase runs the lite-engine setup call and instruments
// runner_vm_setup_attempts_total/_duration_seconds around it, isolated from the health-check
// phase that precedes it in handleSetup.
func runSetupPhase(
	ctx context.Context,
	client lehttp.Client,
	req *api.SetupRequest,
	timeout time.Duration,
	metrics *metric.Metrics,
	pool, zone, vmType, source string,
) error {
	start := time.Now()
	_, err := client.RetrySetup(ctx, req, timeout)
	outcome, reason := classifyPhaseOutcome(ctx, err, InitReasonSetupFailed)
	metrics.RecordVMSetupAttempt(pool, zone, vmType, source, outcome, reason)
	metrics.RecordVMSetupDuration(pool, zone, vmType, source, outcome, time.Since(start))
	return err
}
