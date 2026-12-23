package nomad

import (
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/drone-runners/drone-runner-aws/app/lehelper"
	cf "github.com/drone-runners/drone-runner-aws/command/config"
	"github.com/drone-runners/drone-runner-aws/types"
)

const macGuestSSH = `
mac_guest_ssh() {
    VM_SSH_PASSWORD="$VM_PASSWORD" expect -f - "$@" <<'EXPECT'
set timeout [lindex $argv 0]
spawn -noecho ssh -o StrictHostKeyChecking=no {*}[lrange $argv 1 end]
expect {
    "*yes/no*" {
        send -- "yes\r"
        exp_continue -continue_timer
    }
    -nocase -re {password:[[:space:]]*$} {
        send -- "$env(VM_SSH_PASSWORD)\r"
        exp_continue -continue_timer
    }
    timeout {
        puts stderr "Timed out waiting for guest SSH"
        catch {close}
        exit 124
    }
    eof {
        set result [wait]
        if {[llength $result] != 4 || [lindex $result 2] != 0} {
            puts stderr "Guest SSH process did not exit normally"
            exit 1
        }
        exit [lindex $result 3]
    }
}
EXPECT
}
`

func quoteShellArg(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

const lockFunction = `
LOCK_DIR="/tmp/mydir.lock"
MAX_RETRIES=10
RETRY_DELAY=1
counter=0

while ! mkdir "$LOCK_DIR" 2>/dev/null; do
  counter=$((counter + 1))
  if [ "$counter" -ge "$MAX_RETRIES" ]; then
    echo "Maximum retries reached. Continuing..."
	rm -rf "$LOCK_DIR"
    break
  fi
  echo "Lock already exists. Retrying in $RETRY_DELAY seconds..."
  sleep $RETRY_DELAY
done`

const UnlockFunction = `
if [ "$counter" -lt "$MAX_RETRIES" ]; then
  # Release lock
  rm -rf "$LOCK_DIR"
  echo "Lock released."
fi`

type MacVirtualizer struct {
	nomadConfig *types.NomadConfig
}

func NewMacVirtualizer(nomadConfig *types.NomadConfig) *MacVirtualizer {
	return &MacVirtualizer{
		nomadConfig: nomadConfig,
	}
}

func (mv *MacVirtualizer) GetInitJob(vm, nodeID, userData, machinePassword, defaultVMImage string, vmImageConfig types.VMImageConfig, port int, resource cf.NomadResource, opts *types.InstanceCreateOpts, timeout int64) (job *api.Job, id, group string, err error) { //nolint
	uData, err := mv.generateUserData(userData, opts)
	if err != nil {
		return nil, "", "", err
	}
	encodedUserData := base64.StdEncoding.EncodeToString([]byte(uData))
	startupScript := base64.StdEncoding.EncodeToString([]byte(mv.generateStartupScript(vm, machinePassword, vmImageConfig, resource, port, opts.EphemeralDelegate)))
	vmStartupScriptPath := fmt.Sprintf("/tmp/%s.sh", vm)
	cloudInitScriptPath := fmt.Sprintf("/tmp/cloud_init_%s.sh", vm)
	id = "tart_job_" + vm
	group = fmt.Sprintf("init_task_group_%s", vm)
	entrypoint := mv.GetEntryPoint()

	tartJob := &api.Job{
		ID:          stringToPtr(id),
		Name:        stringToPtr(id),
		Type:        stringToPtr("batch"),
		Datacenters: []string{"dc1"},
		Constraints: []*api.Constraint{
			{
				LTarget: "${node.unique.id}",
				RTarget: nodeID,
				Operand: "=",
			},
		},
		Reschedule: &api.ReschedulePolicy{
			Attempts:  intToPtr(0),
			Unlimited: boolToPtr(false),
		},
		TaskGroups: []*api.TaskGroup{
			{
				StopAfterClientDisconnect: &mv.nomadConfig.ClientDisconnectTimeout,
				RestartPolicy: &api.RestartPolicy{
					Attempts: intToPtr(0),
				},
				Name:  stringToPtr(group),
				Count: intToPtr(1),
				Tasks: []*api.Task{
					{
						Name:      "create_and_start_vm_prepare_script",
						Driver:    "raw_exec",
						Resources: minNomadResources(mv.nomadConfig.MinNomadCPUMhz, mv.nomadConfig.MinNomadMemoryMb),
						Config: map[string]interface{}{
							"command": entrypoint,
							"args":    []string{"-c", fmt.Sprintf("echo %s >> %s; echo %s | base64 --decode >> %s; cat %s | base64 --decode | bash", startupScript, vmStartupScriptPath, encodedUserData, cloudInitScriptPath, vmStartupScriptPath)}, //nolint
						},
						Lifecycle: &api.TaskLifecycle{
							Sidecar: false,
							Hook:    "prestart",
						},
					},
					{
						Name:      "run_cmd",
						Driver:    "raw_exec",
						Resources: minNomadResources(mv.nomadConfig.MinNomadCPUMhz, mv.nomadConfig.MinNomadMemoryMb),
						Config: map[string]interface{}{
							"command": entrypoint,
							"args":    []string{"-c", mv.getStartCloudInitScript(vm, vmImageConfig.Username, vmImageConfig.Password)},
						},
					},
					{
						Name:      "cleanup_vm_script",
						Driver:    "raw_exec",
						Resources: minNomadResources(mv.nomadConfig.MinNomadCPUMhz, mv.nomadConfig.MinNomadMemoryMb),
						Config: map[string]interface{}{
							"command": entrypoint,
							"args":    []string{"-c", mv.getPostStartUpScript(vmStartupScriptPath, cloudInitScriptPath, vm, opts.EphemeralDelegate)},
						},
						Lifecycle: &api.TaskLifecycle{
							Sidecar: false,
							Hook:    "poststop",
						},
					},
				},
			},
		},
	}
	return tartJob, id, group, err
}

func (mv *MacVirtualizer) generateUserData(userData string, opts *types.InstanceCreateOpts) (string, error) {
	return lehelper.GenerateUserdata(userData, opts)
}

func (mv *MacVirtualizer) generateStartupScript(vmID, machinePassword string, vmImageConfig types.VMImageConfig, resource cf.NomadResource, port int, ephemeral bool) string { //nolint:gocritic
	// can ignore the error since it was already checked
	memGB, _ := strconv.Atoi(resource.MemoryGB)
	return fmt.Sprintf(`
#!/usr/bin/env bash
set -eo pipefail

VM_IMAGE="%s"
VM_ID="%s"

VM_USER=%s
VM_PASSWORD=%s

REGISTRY="%s"
REGISTRY_USERNAME="%s"
REGISTRY_PASSWORD="%s"
MACHINE_PASSWORD="%s"

tart_list=$(/opt/homebrew/bin/tart list | awk 'NR>1 {print $2}')

# Function to check if an image name is fully qualified
is_fully_qualified_image() {
  local image_name="$1"
  if [[ "$image_name" != *"/"* ]]; then
    return 1
  fi
  local registry_part="${image_name%%%%/*}"
  if [[ "$registry_part" == *"."* || "$registry_part" == *":"* ]]; then
    return 0
  fi
  return 1
}

# Normalize a fully qualified image with no :tag and no @digest to :latest,
# matching how tart stores it in 'tart list' output. This ensures the cache
# presence check below works for inputs like "registry/foo" (no tag).
if is_fully_qualified_image "$VM_IMAGE"; then
  vm_image_last_segment="${VM_IMAGE##*/}"
  if [[ "$vm_image_last_segment" != *":"* && "$VM_IMAGE" != *"@"* ]]; then
    VM_IMAGE="${VM_IMAGE}:latest"
  fi
fi

# For fully qualified images: ensure the image is pulled and clean up other
# fully qualified images to free disk space. Non-fully-qualified images are
# left untouched and used as-is.
#
# Note on the two-refs case: a single 'tart pull foo:tag' creates both
# 'foo:tag' and 'foo@sha256:...' in the cache. When the same image is
# requested again, the presence check below skips the entire cleanup+pull
# block, so both refs survive. When a different image is requested, both old
# refs are deleted by the loop (each is != VM_IMAGE).
if is_fully_qualified_image "$VM_IMAGE"; then
  if echo "$tart_list" | grep -qxF "$VM_IMAGE"; then
    echo "Image '$VM_IMAGE' is already present. Skipping pull."
  else
    echo "Image '$VM_IMAGE' not found. Cleaning up other fully qualified images..."
    while IFS= read -r image; do
      [ -z "$image" ] && continue
      if is_fully_qualified_image "$image" && [[ "$image" != "$VM_IMAGE" ]]; then
        echo "Deleting old image '$image'..."
        /opt/homebrew/bin/tart delete "$image" || true
      fi
    done <<< "$tart_list"

    if [ -n "$REGISTRY" ]; then
      echo "Pulling image $VM_IMAGE from registry $REGISTRY..."
      # tart only applies the supplied credentials when TART_REGISTRY_HOSTNAME
      # exactly matches the registry host of the image being pulled. The
      # connector URL in $REGISTRY (e.g. https://index.docker.io/v1/) does not
      # match the image host (e.g. registry-1.docker.io), which makes tart fall
      # back to an anonymous pull and fail with 401 for private images. Derive
      # the host from the image reference itself so it always matches.
      export TART_REGISTRY_HOSTNAME="${VM_IMAGE%%%%/*}"
      if [ -n "$REGISTRY_USERNAME" ]; then
        export TART_REGISTRY_USERNAME="$REGISTRY_USERNAME"
      fi
      if [ -n "$REGISTRY_PASSWORD" ]; then
        export TART_REGISTRY_PASSWORD="$REGISTRY_PASSWORD"
      fi

      /opt/homebrew/bin/tart pull "$VM_IMAGE"

      unset TART_REGISTRY_HOSTNAME TART_REGISTRY_USERNAME TART_REGISTRY_PASSWORD
      echo "Pulled image $VM_IMAGE."
    else
      echo "No registry provided, skipping pull."
    fi
  fi
fi

echo "Cloning tart VM with id $VM_ID"
# Install the VM
/opt/homebrew/bin/tart clone "$VM_IMAGE" "$VM_ID"

echo "Setting tart VM config with id $VM_ID"
# Update VM configuration
/opt/homebrew/bin/tart set "$VM_ID" --cpu %s --memory %d --disk-size %s

echo "Starting tart VM with id $VM_ID"
# Run the VM in background
/opt/homebrew/sbin/daemonize /opt/homebrew/bin/tart run --no-graphics --dir=tmp:/tmp "$VM_ID"

# Wait for VM to get IP
echo "Waiting for VM to get IP"
VM_IP=$(/opt/homebrew/bin/tart ip "$VM_ID" --wait 30 || true)

if [ -n "$VM_IP" ]; then
    echo "VM got IP: $VM_IP"
else
    echo 'Waited 30 seconds for VM to start, exiting...'
    exit "1"
fi

%s
# Remove known_hosts file to avoid too many authentication errors
if [ -f ~/.ssh/known_hosts ]; then
    rm ~/.ssh/known_hosts
fi

# Wait for ssh to become available
%s
MAX_RETRIES=15  # Set the maximum number of retries
RETRY_COUNT=0

while true
	do
		if mac_guest_ssh 10 -o ConnectTimeout=10 "$VM_USER@$VM_IP" exit; then
			echo "Successfully connected to the VM."
			break
		fi

		if [ $RETRY_COUNT -ge $MAX_RETRIES ]; then
			echo "Failed to connect to VM after $RETRY_COUNT attempts."
			exit 1
		fi

		RETRY_COUNT=$((RETRY_COUNT + 1))
		echo "Waiting for VM to come up (attempt $RETRY_COUNT/$MAX_RETRIES)"
		sleep 1
	done
echo "Tart VM Started"
`, vmImageConfig.ImageName, vmID, quoteShellArg(vmImageConfig.Username), quoteShellArg(vmImageConfig.Password),
		vmImageConfig.VMImageAuth.Registry, vmImageConfig.VMImageAuth.Username, vmImageConfig.VMImageAuth.Password,
		machinePassword, resource.Cpus, convertGigsToMegs(memGB), resource.DiskSize,
		macPortForwardBlock(ephemeral, vmID, port, lockFunction, UnlockFunction), macGuestSSH)
}

func (mv *MacVirtualizer) GetMachineFrequency() int {
	return mv.nomadConfig.MacMachineFrequencyMhz
}

func (mv *MacVirtualizer) GetGlobalAccountID() string {
	return mv.nomadConfig.GlobalAccountMac
}

func (mv *MacVirtualizer) GetEntryPoint() string {
	return "/bin/sh"
}

func (mv *MacVirtualizer) GetHealthCheckupGenerator() func(time.Duration, string, string) string {
	return func(sleep time.Duration, vm, port string) string {
		sleepSecs := sleep.Seconds()
		return fmt.Sprintf(`
#!/usr/bin/bash
sleep %f
echo "done sleeping, port is: %s, tart ip is $(/opt/homebrew/bin/tart ip %s)"
cntr=0
while true
	do
		nc -zv $(/opt/homebrew/bin/tart ip %s) %s
		if [ $? -eq 1 ]; then
		    echo "port check failed, incrementing counter:"
			echo "cntr: "$cntr
			((cntr++))
			if [ $cntr -eq 3 ]; then
				echo "port check failed three times, exiting..."
				exit 1
			fi
		else
			cntr=0
			echo "Port check passed..."
		fi
		sleep 20
	done`, sleepSecs, port, vm, vm, port)
	}
}

func (mv *MacVirtualizer) GetDestroyScriptGenerator() func(string, string) string {
	return func(vm, machinePassword string) string {
		command := fmt.Sprintf(`
#!/usr/bin/env bash
		
VM_ID="%s"
echo "$VM_ID"
VM_IP=$(/opt/homebrew/bin/tart ip "$VM_ID")
MACHINE_PASSWORD="%s"
#LOCK
%s

echo "$VM_IP"
ANCHOR_FILE="/etc/pf.anchors/tart"
echo "$MACHINE_PASSWORD" | sudo -S sed -i '' "/$VM_IP/d" "$ANCHOR_FILE"
/opt/homebrew/bin/tart stop "$VM_ID"; /opt/homebrew/bin/tart delete "$VM_ID"
if [ $? -ne 0 ]; then
  tart_pid=$(ps -A | grep -m1 "tart run "$VM_ID"" | awk '{print $1}')
  if [ -n "$tart_pid" ]; then
	kill $tart_pid || true
  fi
fi

%s
	`, vm, machinePassword, lockFunction, UnlockFunction)
		return command
	}
}

// This will be responsible to run the cloud-init script from the mounted shared directory
func (mv *MacVirtualizer) getStartCloudInitScript(vmID, username, password string) string {
	// Keep the password on stdin for custom cloud-init scripts that read it.
	cloudInitPath := "/Volumes/My Shared Files/tmp/cloud_init_" + vmID + ".sh"
	cloudInitCommand := fmt.Sprintf("printf '%%s\\n' %s | sh %s", quoteShellArg(password), quoteShellArg(cloudInitPath))
	return fmt.Sprintf(`
set -eu
VM_USER=%s
VM_PASSWORD=%s

# Get VM IP
VM_IP=$(/opt/homebrew/bin/tart ip %s)
if [ -z "$VM_IP" ]; then
    echo "Cannot run guest cloud-init: Tart returned an empty IP address" >&2
    exit 1
fi

%s
mac_guest_ssh 90 -o ConnectTimeout=5 "$VM_USER@$VM_IP" %s
`, quoteShellArg(username), quoteShellArg(password), quoteShellArg(vmID), macGuestSSH, quoteShellArg(cloudInitCommand))
}

// This will be responsible to port forward the traffic from host to VM
func macPortForwardBlock(ephemeral bool, vmID string, port int, lockFunction, unlockFunction string) string {
	if ephemeral {
		return `echo "ephemeral delegate: not publishing the lite-engine port"`
	}
	return fmt.Sprintf(`attempt=1
max_attempts=3
sleep_duration=5

# Stop VM to apply port forwarding otherwise VMs lose internet connectivity
echo "Stopping tart VM with id $VM_ID"
while [ "$attempt" -le "$max_attempts" ]; do
  if /opt/homebrew/bin/tart stop "$VM_ID"; then
    echo "VM stopped successfully."
    break  # Exit the loop if successful
  else
    echo "Attempt $attempt failed. Retrying in $sleep_duration seconds..."
    attempt=$((attempt + 1))
    sleep "$sleep_duration"
  fi
done

# If VM stop failed after all attempts, exit the script
if [ "$attempt" -gt "$max_attempts" ]; then
  echo "Failed to stop VM after $max_attempts attempts. Exiting."
  exit 1
fi

# LOCK
%s

VM_IP=$(/opt/homebrew/bin/tart ip %s)
ANCHOR_FILE="/etc/pf.anchors/tart"
ANCHOR_CONTENT="rdr pass log (all) on en0 inet proto tcp from any to any port %d -> $VM_IP port 9079"

# Remove any existing entry with same IP if present
echo "$MACHINE_PASSWORD" | sudo -S sed -i '' "/$VM_IP/d" "$ANCHOR_FILE"
echo "$MACHINE_PASSWORD" | sudo -S sh -c "echo '$ANCHOR_CONTENT' | tee -a '$ANCHOR_FILE'"
echo "$MACHINE_PASSWORD" | sudo -S pfctl -a tart -f "$ANCHOR_FILE"

#UNLOCK
%s

# Sleep of 5s so that internet connectivity is not affected in VM after packer filter reload
sleep 5

echo "Re-starting tart VM with id $VM_ID"
# Run the VM in background
/opt/homebrew/sbin/daemonize /opt/homebrew/bin/tart run --no-graphics --dir=tmp:/tmp "$VM_ID"
`, lockFunction, vmID, port, unlockFunction)
}

func (mv *MacVirtualizer) getPostStartUpScript(vmStartupScriptPath, cloudInitScriptPath, vmID string, ephemeral bool) string {
	if ephemeral {
		return fmt.Sprintf(`
echo "Cleaning up vm startup and cloudinit script"
rm %s %s
`, vmStartupScriptPath, cloudInitScriptPath)
	}
	return fmt.Sprintf(`
echo "Cleaning up vm startup and cloudinit script"
rm %s %s

echo "Doing lite-engine healthcheck"
MAX_RETRIES=5
RETRY_COUNT=0
while [ $RETRY_COUNT -lt $MAX_RETRIES ]; do
    VM_IP=$(/opt/homebrew/bin/tart ip %s --wait 10 2>/dev/null || true)
    if [ -n "$VM_IP" ]; then
        if nc -zv "$VM_IP" 9079 2>&1; then
            echo "Lite-engine health check passed on $VM_IP"
            break
        fi
    fi
    RETRY_COUNT=$((RETRY_COUNT + 1))
    echo "Health check attempt $RETRY_COUNT/$MAX_RETRIES failed, retrying in 5s..."
    sleep 5
done

if [ $RETRY_COUNT -eq $MAX_RETRIES ]; then
    echo "Lite-engine health check failed after $MAX_RETRIES attempts"
    exit 1
fi
`, vmStartupScriptPath, cloudInitScriptPath, vmID)
}

func (mv *MacVirtualizer) GetHealthCheckPort(portLabel string) string {
	return fmt.Sprint(lehelper.LiteEnginePort)
}

func (mv *MacVirtualizer) GetInitJobTimeout(vmImageConfig types.VMImageConfig) time.Duration { //nolint
	imageName := vmImageConfig.ImageName
	if isFullyQualifiedImage(imageName) {
		return mv.nomadConfig.ByoiInitTimeout // remote image from registry
	}
	return mv.nomadConfig.InitTimeout // local or shorthand image
}
