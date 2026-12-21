package config

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"
	utf8 "unicode/utf8"

	"github.com/drone-runners/drone-runner-aws/types"

	"github.com/joho/godotenv"
	"github.com/kelseyhightower/envconfig"
)

type (
	PoolFile struct {
		Version   string     `json:"version" yaml:"version"`
		Instances []Instance `json:"instances" yaml:"instances"`
	}

	Instance struct {
		Name      string              `json:"name"`
		Default   bool                `json:"default"`
		Type      string              `json:"type"`
		Pool      int                 `json:"pool"`
		Limit     int                 `json:"limit"`
		Platform  types.Platform      `json:"platform,omitempty" yaml:"platform,omitempty"`
		Spec      interface{}         `json:"spec,omitempty"`
		VariantID string              `json:"variant_id,omitempty" yaml:"variant_id,omitempty" default:"default"`
		Variants  []types.PoolVariant `json:"variants,omitempty" yaml:"variants,omitempty"`
		// Tier is the customer tier the pool serves: "paid" (default) or "free".
		Tier string `json:"tier,omitempty" yaml:"tier,omitempty"`
		// Tenants enables multi-tenant configuration for a single pool. Each entry is a
		// per-account override that is deep-merged over the pool's top-level Spec (which acts
		// as the default tenant). When empty, the pool is single-tenant and the flat Spec above
		// is used unchanged (backward compatible).
		Tenants []Tenant `json:"tenants,omitempty" yaml:"tenants,omitempty"`
	}

	// Tenant represents a per-account override inside a multi-tenant pool. The pool's top-level
	// Spec is the base (default) config; each Tenant's (partial) Spec is deep-merged over it and
	// applied to the customer account IDs listed in IDs. There is no separate default tenant: the
	// base pool spec is the default.
	Tenant struct {
		// GroupID optionally names this tenant group. When set, it is the tenant's stable
		// identity (stored on instances as tenant_id) instead of IDs[0]. Decoupling identity
		// from membership means accounts can be added/removed or the ids list reordered
		// without invalidating live instances' tenant_id. To adopt group_id without a DB
		// migration, set it to the current ids[0] and rename it later.
		GroupID string `json:"group_id,omitempty" yaml:"group_id,omitempty"`
		// IDs is the non-empty list of customer account IDs that resolve to this tenant. When
		// GroupID is unset, the first entry doubles as the tenant's id (legacy behavior).
		IDs []string `json:"ids,omitempty" yaml:"ids,omitempty"`
		// Pool/Limit optionally override the instance-level warm-pool sizing for this tenant.
		// They are pointers so that an explicit 0 (e.g. "no warm pool for this tenant") is
		// distinguishable from an omitted value (which inherits the instance-level sizing).
		Pool  *int `json:"pool,omitempty" yaml:"pool,omitempty"`
		Limit *int `json:"limit,omitempty" yaml:"limit,omitempty"`
		// Spec is the provider-specific override spec: a subset that is deep-merged over the base.
		Spec interface{} `json:"spec,omitempty" yaml:"spec,omitempty"`
		// Variants optionally override the instance-level variants for this tenant. Entries are
		// matched by variant_id: a matching id fully replaces that base variant, new ids are
		// appended, and base variants with no override are kept. Omit the list to inherit all
		// instance-level variants unchanged.
		Variants []types.PoolVariant `json:"variants,omitempty" yaml:"variants,omitempty"`
	}

	// Amazon specifies the configuration for an AWS instance.
	Amazon struct {
		Account       AmazonAccount     `json:"account,omitempty"`
		Name          string            `json:"name,omitempty" yaml:"name,omitempty"`
		Size          string            `json:"size,omitempty"`
		SizeAlt       string            `json:"size_alt,omitempty" yaml:"size_alt,omitempty"`
		AMI           string            `json:"ami,omitempty"`
		VPC           string            `json:"vpc,omitempty" yaml:"vpc,omitempty"`
		Tags          map[string]string `json:"tags,omitempty" yaml:"tags,omitempty"`
		Type          string            `json:"type,omitempty" yaml:"type,omitempty"`
		UserData      string            `json:"user_data,omitempty" yaml:"user_data,omitempty"`
		UserDataPath  string            `json:"user_data_Path,omitempty" yaml:"user_data_Path,omitempty"`
		Disk          disk              `json:"disk,omitempty" yaml:"disk,omitempty"`
		Network       AmazonNetwork     `json:"network,omitempty" yaml:"network,omitempty"`
		DeviceName    string            `json:"device_name,omitempty" yaml:"device_name,omitempty"`
		IamProfileArn string            `json:"iam_profile_arn,omitempty" yaml:"iam_profile_arn,omitempty"`
		MarketType    string            `json:"market_type,omitempty" yaml:"market_type,omitempty"`
		RootDirectory string            `json:"root_directory,omitempty" yaml:"root_directory,omitempty"`
		Hibernate     bool              `json:"hibernate,omitempty"`
		User          string            `json:"user,omitempty" yaml:"user,omitempty"`
		ZoneDetails   []ZoneInfo        `json:"zone_details,omitempty" yaml:"zone_details,omitempty"` // Deprecated
		EnableC4D     bool              `json:"enable_c4d,omitempty" yaml:"enable_c4d,omitempty"`
	}

	ZoneInfo struct {
		AvailabilityZone string `json:"availability_zone,omitempty" yaml:"availability_zone,omitempty"`
		SubnetID         string `json:"subnet_id,omitempty" yaml:"subnet_id,omitempty"`
	}

	AmazonAccount struct {
		AccessKeyID      string `json:"access_key_id,omitempty"  yaml:"access_key_id"`
		AccessKeySecret  string `json:"access_key_secret,omitempty" yaml:"access_key_secret"`
		SessionToken     string `json:"aws_session_token,omitempty" yaml:"aws_session_token"`
		Region           string `json:"region,omitempty"`
		Retries          int    `json:"retries,omitempty" yaml:"retries,omitempty"`
		AvailabilityZone string `json:"availability_zone,omitempty" yaml:"availability_zone,omitempty"` // Deprecated
		KeyPairName      string `json:"key_pair_name,omitempty" yaml:"key_pair_name,omitempty"`
	}

	// AmazonNetwork provides AmazonNetwork settings.
	AmazonNetwork struct {
		VPCSecurityGroups []string   `json:"vpc_security_group_ids,omitempty" yaml:"vpc_security_groups"`
		SecurityGroups    []string   `json:"security_groups,omitempty" yaml:"security_groups"`
		SubnetID          string     `json:"subnet_id,omitempty" yaml:"subnet_id"` // Deprecated
		PrivateIP         bool       `json:"private_ip,omitempty" yaml:"private_ip"`
		ZoneDetails       []ZoneInfo `json:"zone_details,omitempty" yaml:"zone_details,omitempty"`
	}

	// Anka specifies the configuration for an Anka instance.
	Anka struct {
		Account struct {
			Username string `json:"username,omitempty"  yaml:"username"`
			Password string `json:"password,omitempty"  yaml:"password"`
		}
		VMID          string `json:"vm_id,omitempty" yaml:"vm_id"`
		RootDirectory string `json:"root_directory,omitempty" yaml:"root_directory"`
		UserData      string `json:"user_data,omitempty" yaml:"user_data"`
		UserDataPath  string `json:"user_data_Path,omitempty" yaml:"user_data_Path,omitempty"`
	}

	// AnkaBuild specifies the configuration for an Anka instance.
	AnkaBuild struct {
		Account struct {
			Username string `json:"username,omitempty"  yaml:"username"`
			Password string `json:"password,omitempty"  yaml:"password"`
		}
		VMID          string `json:"vm_id,omitempty" yaml:"vm_id"`
		RootDirectory string `json:"root_directory,omitempty" yaml:"root_directory"`
		UserData      string `json:"user_data,omitempty" yaml:"user_data"`
		UserDataPath  string `json:"user_data_Path,omitempty" yaml:"user_data_Path,omitempty"`
		RegistryURL   string `json:"registry_url,omitempty" yaml:"registry_url"`
		NodeID        string `json:"node_id,omitempty" yaml:"node_id"`
		Tag           string `json:"tag,omitempty" yaml:"tag"`
		AuthToken     string `json:"auth_token,omitempty" yaml:"auth_token"`
		GroupID       string `json:"group_id,omitempty" yaml:"group_id"`
		Disk          string `json:"disk_size,omitempty" yaml:"disk_size"`
	}

	Nomad struct {
		Server NomadServer `json:"server" yaml:"server"`
		VM     NomadVM     `json:"vm" yaml:"vm"`
	}

	// Orka specifies the configuration for a MacStadium Orka instance.
	Orka struct {
		ControllerURL  string            `json:"controller_url,omitempty" yaml:"controller_url"`
		Namespace      string            `json:"namespace,omitempty" yaml:"namespace"`
		Token          string            `json:"token,omitempty" yaml:"token"`             // optional; falls back to passwords.OrkaToken (ORKA_TOKEN env/.env) if empty, same pattern as AnkaToken
		VMUsername     string            `json:"vm_username,omitempty" yaml:"vm_username"` // login user to run lite-engine as instead of root
		VMConfig       string            `json:"vm_config,omitempty" yaml:"vm_config"`
		Image          string            `json:"image,omitempty" yaml:"image"`
		CPU            int               `json:"cpu,omitempty" yaml:"cpu"`
		Memory         float64           `json:"memory,omitempty" yaml:"memory"`
		VNC            bool              `json:"vnc,omitempty" yaml:"vnc"`
		Tag            string            `json:"tag,omitempty" yaml:"tag"`
		TagRequired    bool              `json:"tag_required,omitempty" yaml:"tag_required"`
		Node           string            `json:"node,omitempty" yaml:"node"`
		Scheduler      string            `json:"scheduler,omitempty" yaml:"scheduler"`
		DisplayWidth   int               `json:"display_width,omitempty" yaml:"display_width"`
		DisplayHeight  int               `json:"display_height,omitempty" yaml:"display_height"`
		DisplayDPI     int               `json:"display_dpi,omitempty" yaml:"display_dpi"`
		Timeout        int               `json:"timeout,omitempty" yaml:"timeout"`
		CustomMetadata map[string]string `json:"custom_metadata,omitempty" yaml:"custom_metadata"`
		RootDirectory  string            `json:"root_directory,omitempty" yaml:"root_directory"`
		UserData       string            `json:"user_data,omitempty" yaml:"user_data"`
		UserDataPath   string            `json:"user_data_path,omitempty" yaml:"user_data_path,omitempty"`
	}

	NomadServer struct {
		Address        string `json:"address" yaml:"address"`
		Insecure       bool   `json:"insecure,omitempty" yaml:"insecure" default:"false"`
		CaCertPath     string `json:"ca_cert_path,omitempty" yaml:"ca_cert_path"`
		ClientKeyPath  string `json:"client_key_path,omitempty" yaml:"client_key_path"`
		ClientCertPath string `json:"client_cert_path,omitempty" yaml:"client_cert_path"`
	}

	NomadVM struct {
		Image         string                   `json:"image" yaml:"image"`
		MemoryGB      string                   `json:"mem_gb" yaml:"mem_gb"`
		Cpus          string                   `json:"cpus" yaml:"cpus"`
		DiskSize      string                   `json:"disk_size" yaml:"disk_size"`
		EnablePinning map[string]string        `json:"enablePinning" yaml:"enablePinning"`
		Noop          bool                     `json:"noop" yaml:"noop"`
		Resource      map[string]NomadResource `json:"resource" yaml:"resource"`
		Account       struct {
			Username        string `json:"username,omitempty"  yaml:"username"`
			Password        string `json:"password,omitempty"  yaml:"password"`
			MachinePassword string `json:"machine_password,omitempty"  yaml:"password"`
		} `json:"account" yaml:"account"`
		UserData     string `json:"user_data,omitempty" yaml:"user_data"`
		UserDataPath string `json:"user_data_Path,omitempty" yaml:"user_data_Path,omitempty"`
	}

	NomadResource struct {
		MemoryGB string `json:"mem_gb" yaml:"mem_gb"`
		Cpus     string `json:"cpus" yaml:"cpus"`
		DiskSize string `json:"disk_size" yaml:"disk_size"`
	}

	// Azure specifies the configuration for an Azure instance.
	Azure struct {
		Account           AzureAccount      `json:"account,omitempty"`
		ResourceGroup     string            `json:"resource_group,omitempty" yaml:"resource_group,omitempty"`
		Location          string            `json:"location,omitempty" yaml:"location"`
		VMID              string            `json:"vm_id,omitempty" yaml:"vm_id"`
		RootDirectory     string            `json:"root_directory,omitempty" yaml:"root_directory"`
		UserData          string            `json:"user_data,omitempty" yaml:"user_data"`
		UserDataKey       string            `json:"user_data_key,omitempty" yaml:"user_data_key,omitempty"`
		UserDataPath      string            `json:"user_data_path,omitempty" yaml:"user_data_path,omitempty"`
		Image             AzureImage        `json:"image,omitempty" yaml:"image,omitempty"`
		Size              string            `json:"size,omitempty"  yaml:"size,omitempty"`
		Zones             []string          `json:"zones,omitempty" yaml:"zones,omitempty"`
		Tags              map[string]string `json:"tags,omitempty" yaml:"tags,omitempty"`
		SecurityGroupName string            `json:"security_group_name,omitempty" yaml:"security_group_name,omitempty"`
		SecurityType      string            `json:"security_type,omitempty" yaml:"security_type,omitempty"`
		Network           AzureNetwork      `json:"network,omitempty" yaml:"network,omitempty"`
		Disk              AzureDisk         `json:"disk,omitempty" yaml:"disk,omitempty"`
	}

	// AzureDisk provides OS disk settings for Azure instances.
	AzureDisk struct {
		Type      string `json:"type,omitempty" yaml:"type,omitempty"`           // Storage account type, default Standard_LRS
		Size      int32  `json:"size,omitempty" yaml:"size,omitempty"`           // Size in GB, default: image size
		Ephemeral bool   `json:"ephemeral,omitempty" yaml:"ephemeral,omitempty"` // Ephemeral OS disk on the host's local storage
		Placement string `json:"placement,omitempty" yaml:"placement,omitempty"` // Ephemeral placement: CacheDisk, ResourceDisk or NvmeDisk
	}

	// AzureNetwork provides network settings for Azure instances.
	AzureNetwork struct {
		VNetName   string `json:"vnet_name,omitempty" yaml:"vnet_name,omitempty"`     // Existing VNet name (optional)
		SubnetName string `json:"subnet_name,omitempty" yaml:"subnet_name,omitempty"` // Existing subnet name (optional)
		PrivateIP  bool   `json:"private_ip,omitempty" yaml:"private_ip,omitempty"`   // Use private IP only (no public IP)
	}

	AzureAccount struct {
		SubscriptionID string `json:"subscription_id,omitempty"  yaml:"subscription_id,omitempty"`
		ClientID       string `json:"client_id,omitempty"  yaml:"client_id,omitempty"`
		ClientSecret   string `json:"client_secret,omitempty"  yaml:"client_secret,omitempty"`
		TenantID       string `json:"tenant_id,omitempty"  yaml:"tenant_id,omitempty"`
	}

	AzureImage struct {
		Publisher string `json:"publisher,omitempty"  yaml:"publisher,omitempty"`
		Offer     string `json:"offer,omitempty"  yaml:"offer,omitempty"`
		SKU       string `json:"sku,omitempty"  yaml:"sku,omitempty"`
		Version   string `json:"version,omitempty"  yaml:"version,omitempty"`
		Username  string `json:"username,omitempty"  yaml:"username,omitempty"`
		Password  string `json:"password,omitempty"  yaml:"password,omitempty"`
		ID        string `json:"id,omitempty"  yaml:"id,omitempty"`
	}

	// DigitalOcean specifies the configuration for a DigitalOcean instance.
	DigitalOcean struct {
		Account       DigitalOceanAccount `json:"account,omitempty"`
		Image         string              `json:"image,omitempty" yaml:"image,omitempty"`
		Size          string              `json:"size,omitempty" yaml:"size,omitempty"`
		FirewallID    string              `json:"firewall_id,omitempty" yaml:"firewall_id,omitempty" default:""`
		SSHKeys       []string            `json:"ssh_keys,omitempty" yaml:"ssh_keys,omitempty"`
		Tags          []string            `json:"tags,omitempty" yaml:"tags,omitempty"`
		RootDirectory string              `json:"root_directory,omitempty" yaml:"root_directory"`
		UserData      string              `json:"user_data,omitempty" yaml:"user_data,omitempty"`
		UserDataPath  string              `json:"user_data_Path,omitempty" yaml:"user_data_Path,omitempty"`
	}

	DigitalOceanAccount struct {
		PAT    string `json:"pat,omitempty" yaml:"pat"`
		Region string `json:"region,omitempty" yaml:"region,omitempty"`
	}

	// GoogleNetwork specifies a network/subnetwork/tags/zone combination for a GCP instance.
	// Multiple entries can be defined and will be used in round-robin fashion.
	// Prefer networks[] over the deprecated top-level network/subnetwork/tags fields.
	GoogleNetwork struct {
		Network    string   `json:"network,omitempty" yaml:"network,omitempty"`
		Subnetwork string   `json:"subnetwork,omitempty" yaml:"subnetwork,omitempty"`
		Tags       []string `json:"tags,omitempty" yaml:"tags,omitempty"`
		Zones      []string `json:"zones,omitempty" yaml:"zones,omitempty"`
		// ProxyURL is the forward-proxy for this network when egress_control is
		// enabled. It is the only proxy source — there is no runner-global fallback.
		ProxyURL string `json:"proxy_url,omitempty" yaml:"proxy_url,omitempty"`
	}

	// Google specifies the configuration for a GCP instance.
	Google struct {
		Account                    GoogleAccount               `json:"account,omitempty"  yaml:"account"`
		Image                      string                      `json:"image,omitempty" yaml:"image,omitempty"`
		Name                       string                      `json:"name,omitempty" yaml:"name,omitempty"`
		Tags                       []string                    `json:"tags,omitempty" yaml:"tags,omitempty"` // Deprecated: use networks[].tags
		Size                       string                      `json:"size,omitempty" yaml:"size,omitempty"`
		MachineType                string                      `json:"machine_type,omitempty" yaml:"machine_type,omitempty"`
		MachineTypeFallbacks       []types.MachineTypeFallback `json:"machine_type_fallbacks,omitempty" yaml:"machine_type_fallbacks,omitempty"`
		UserData                   string                      `json:"user_data,omitempty" yaml:"user_data,omitempty"`
		UserDataPath               string                      `json:"user_data_path,omitempty" yaml:"user_data_path,omitempty"`
		UserDataKey                string                      `json:"user_data_key,omitempty" yaml:"user_data_key,omitempty"`
		Disk                       disk                        `json:"disk,omitempty" yaml:"disk,omitempty"`
		Network                    string                      `json:"network,omitempty" yaml:"network,omitempty"`       // Deprecated: use networks[]
		Subnetwork                 string                      `json:"subnetwork,omitempty" yaml:"subnetwork,omitempty"` // Deprecated: use networks[]
		Networks                   []GoogleNetwork             `json:"networks,omitempty" yaml:"networks,omitempty"`
		PrivateIP                  bool                        `json:"private_ip,omitempty" yaml:"private_ip,omitempty"`
		Zone                       []string                    `json:"zone,omitempty" yaml:"zone,omitempty"`
		Labels                     map[string]string           `json:"labels,omitempty" yaml:"labels,omitempty"`
		Scopes                     []string                    `json:"scopes,omitempty" yaml:"scopes,omitempty"`
		Hibernate                  bool                        `json:"hibernate,omitempty"`
		EnableNestedVirtualization bool                        `json:"enable_nested_virtualization,omitempty" yaml:"enable_nested_virtualization,omitempty"`
		EnableC4D                  bool                        `json:"enable_c4d,omitempty" yaml:"enable_c4d,omitempty"`
		GPU                        bool                        `json:"gpu,omitempty" yaml:"gpu,omitempty"`
		EgressControl              bool                        `json:"egress_control,omitempty" yaml:"egress_control,omitempty"`
	}

	GoogleAccount struct {
		ProjectID           string   `json:"project_id,omitempty"  yaml:"project_id"`
		JSONPath            string   `json:"json_path,omitempty"  yaml:"json_path"`
		Scopes              []string `json:"scopes,omitempty"  yaml:"scopes,omitempty"`
		ServiceAccountEmail string   `json:"service_account_email,omitempty"  yaml:"service_account_email,omitempty"`
		NoServiceAccount    bool     `json:"no_service_account,omitempty"  yaml:"no_service_account,omitempty"`
	}

	// VMFusion specifies the configuration for a VMWare instance.
	VMFusion struct {
		Account struct {
			Username string `json:"username,omitempty"  yaml:"username"`
			Password string `json:"password,omitempty"  yaml:"password"`
		}
		ISO           string `json:"iso,omitempty"`
		Name          string `json:"name,omitempty" yaml:"name"`
		Memory        int64  `json:"memory,omitempty" yaml:"memory"`
		CPU           int64  `json:"cpu,omitempty" yaml:"cpu"`
		VDiskPath     string `json:"v_disk_path,omitempty" yaml:"v_disk_path"`
		UserData      string `json:"user_data,omitempty"`
		UserDataPath  string `json:"user_data_Path,omitempty" yaml:"user_data_Path,omitempty"`
		StorePath     string `json:"store_path,omitempty" yaml:"store_path"`
		RootDirectory string `json:"root_directory,omitempty" yaml:"root_directory"`
	}

	// Noop specifies the configuration for a Noop instance.
	Noop struct {
		Hibernate bool `json:"hibernate,omitempty" yaml:"hibernate,omitempty"`
	}

	// disk provides disk size and type.
	disk struct {
		Tags     map[string]string `json:"tags,omitempty" yaml:"tags,omitempty"`
		Size     int64             `json:"size,omitempty" yaml:"size,omitempty"`
		Type     string            `json:"type,omitempty" yaml:"type,omitempty"`
		Iops     int64             `json:"iops,omitempty" yaml:"iops,omitempty"`
		KmsKeyID string            `json:"kms_key_id,omitempty" yaml:"kms_key_id,omitempty"`
	}
)

// EgressProxy holds runner-global forward-proxy settings. Enablement comes from
// pool egress_control, and the proxy URL itself comes from the pool's
// per-network proxy_url. NoProxy and CACert stay global (same for all
// regions/networks).
type EgressProxy struct {
	NoProxy string `json:"no_proxy" yaml:"no_proxy" envconfig:"DRONE_EGRESS_NO_PROXY" default:"localhost,127.0.0.1,169.254.169.254,172.16.0.0/12,10.0.0.0/8,.svc.cluster.local,.harness.io,harness.io"`
	// CACert is the PEM-encoded Harness Egress CA that signs the leaf certs the
	// fleet proxy presents. Baked into the build VM so TLS interception is trusted.
	CACert string `json:"ca_cert" yaml:"ca_cert" envconfig:"DRONE_EGRESS_PROXY_CA_CERT"`
	// CABundleEnvVars lists env vars that replace a tool's default trust store
	// (Go/OpenSSL, Python requests, curl, git). Steps in egress pools get these
	// pointed at the merged CA bundle so public roots keep working alongside
	// the Harness egress CA. A step-provided value always wins.
	CABundleEnvVars []string `json:"ca_bundle_env_vars" yaml:"ca_bundle_env_vars" envconfig:"DRONE_EGRESS_CA_BUNDLE_ENV_VARS" default:"SSL_CERT_FILE,REQUESTS_CA_BUNDLE,CURL_CA_BUNDLE,GIT_SSL_CAINFO,CLOUDSDK_CORE_CUSTOM_CA_CERTS_FILE,HTTPLIB2_CA_CERTS"` //nolint:lll
	// CAExtraEnvVars lists env vars that add to a tool's built-in trust store
	// (Node's NODE_EXTRA_CA_CERTS). These get the Harness-only CA, since the
	// tool already carries public roots. A step-provided value always wins.
	CAExtraEnvVars []string `json:"ca_extra_env_vars" yaml:"ca_extra_env_vars" envconfig:"DRONE_EGRESS_CA_EXTRA_ENV_VARS" default:"NODE_EXTRA_CA_CERTS"`
}

type EnvConfig struct {
	Debug bool `envconfig:"DRONE_DEBUG"`
	Trace bool `envconfig:"DRONE_TRACE"`

	Anka struct {
		VMName string `envconfig:"ANKA_VM_NAME"`
	}

	AnkaBuild struct {
		VMName string `envconfig:"ANKA_BUILD_VM_NAME"`
		URL    string `envconfig:"ANKA_BUILD_URL"`
		Token  string `envconfig:"ANKA_BUILD_TOKEN"`
	}

	Orka struct {
		Namespace string `envconfig:"ORKA_NAMESPACE"`
		URL       string `envconfig:"ORKA_URL"`
		Token     string `envconfig:"ORKA_TOKEN"`
	}

	TartBuild struct {
		Password        string `envconfig:"TART_VM_PASSWORD"`
		MachinePassword string `envconfig:"TART_MACHINE_PASSWORD"`
	}

	AWS struct {
		AccessKeyID     string `envconfig:"AWS_ACCESS_KEY_ID"`
		AccessKeySecret string `envconfig:"AWS_ACCESS_KEY_SECRET"`
		Region          string `envconfig:"AWS_DEFAULT_REGION" default:"us-east-2"`
	}

	Azure struct {
		ClientID       string `envconfig:"AZURE_CLIENT_ID"`
		ClientSecret   string `envconfig:"AZURE_CLIENT_SECRET"`
		SubscriptionID string `envconfig:"AZURE_SUBSCRIPTION_ID"`
		TenantID       string `envconfig:"AZURE_TENANT_ID"`
	}

	Client struct {
		Address    string `ignored:"true"`
		Proto      string `envconfig:"DRONE_RPC_PROTO" default:"http"`
		Host       string `envconfig:"DRONE_RPC_HOST"`
		Secret     string `envconfig:"DRONE_RPC_SECRET"`
		SkipVerify bool   `envconfig:"DRONE_RPC_SKIP_VERIFY"`
		Dump       bool   `envconfig:"DRONE_RPC_DUMP_HTTP"`
		DumpBody   bool   `envconfig:"DRONE_RPC_DUMP_HTTP_BODY"`
	}

	Dashboard struct {
		Disabled bool   `envconfig:"DRONE_UI_DISABLE"`
		Username string `envconfig:"DRONE_UI_USERNAME"`
		Password string `envconfig:"DRONE_UI_PASSWORD"`
		Realm    string `envconfig:"DRONE_UI_REALM" default:"MyRealm"`
	}

	DigitalOcean struct {
		PAT string `envconfig:"DIGITAL_OCEAN_PAT"`
	}

	Google struct {
		ProjectID string `envconfig:"GOOGLE_PROJECT_ID"`
		JSONPath  string `envconfig:"GOOGLE_JSON_PATH" default:"~/.config/gcloud/application_default_credentials.json"`
		Zone      string `envconfig:"GOOGLE_ZONE" default:"northamerica-northeast1-a"`
	}

	Amazon struct {
		AccessKeyID     string `envconfig:"AMAZON_ACCESS_KEY_ID"`
		AccessKeySecret string `envconfig:"AMAZON_ACCESS_KEY_SECRET"`
		SessionToken    string `envconfig:"AMAZON_SESSION_TOKEN"`
	}

	Limit struct {
		Repos   []string `envconfig:"DRONE_LIMIT_REPOS"`
		Events  []string `envconfig:"DRONE_LIMIT_EVENTS"`
		Trusted bool     `envconfig:"DRONE_LIMIT_TRUSTED"`
	}

	Runner struct {
		Name        string            `envconfig:"DRONE_RUNNER_NAME"`
		Capacity    int               `envconfig:"DRONE_RUNNER_CAPACITY" default:"6"`
		Procs       int64             `envconfig:"DRONE_RUNNER_MAX_PROCS"`
		Environ     map[string]string `envconfig:"DRONE_RUNNER_ENVIRON"`
		EnvFile     string            `envconfig:"DRONE_RUNNER_ENV_FILE"`
		Secrets     map[string]string `envconfig:"DRONE_RUNNER_SECRETS"`
		Labels      map[string]string `envconfig:"DRONE_RUNNER_LABELS"`
		NetworkOpts map[string]string `envconfig:"DRONE_RUNNER_NETWORK_OPTS"`
		Volumes     []string          `envconfig:"DRONE_RUNNER_VOLUMES"`
	}

	RunnerConfig struct {
		HealthCheckHotpoolTimeout       time.Duration `envconfig:"HEALTH_CHECK_HOTPOOL_TIMEOUT" default:"10s"`
		HealthCheckHibernatedTimeout    time.Duration `envconfig:"HEALTH_CHECK_HIBERNATED_TIMEOUT" default:"2m"`
		HealthCheckColdstartTimeout     time.Duration `envconfig:"HEALTH_CHECK_COLDSTART_TIMEOUT" default:"3m"`
		HealthCheckWindowsTimeout       time.Duration `envconfig:"HEALTH_CHECK_WINDOWS_TIMEOUT" default:"5m"`
		HealthCheckConnectivityDuration time.Duration `envconfig:"HEALTH_CHECK_CONNECTIVITY_DURATION" default:"3s"`
		SetupTimeout                    time.Duration `envconfig:"SETUP_TIMEOUT" default:"30s"`
		ProvisionTimeout                time.Duration `envconfig:"PROVISION_TIMEOUT" default:"120s"`
		StartStepTimeout                time.Duration `envconfig:"START_STEP_TIMEOUT" default:"30s"`
		HA                              bool          `envconfig:"DRONE_RUNNER_HA" default:"false"`
	}

	Nomad struct {
		NomadToken              string        `envconfig:"NOMAD_TOKEN"`
		ClientDisconnectTimeout time.Duration `envconfig:"NOMAD_CLIENT_DISCONNECT_TIMEOUT" default:"4m"`
		ResourceJobTimeout      time.Duration `envconfig:"NOMAD_RESOURCE_JOB_TIMEOUT" default:"15s"`
		BYOIInitTimeout         time.Duration `envconfig:"NOMAD_BYOI_INIT_TIMEOUT" default:"30m"`
		InitTimeout             time.Duration `envconfig:"NOMAD_INIT_TIMEOUT" default:"1m"`
		DestroyTimeout          time.Duration `envconfig:"NOMAD_DESTROY_TIMEOUT" default:"1m"`
		GlobalAccount           string        `envconfig:"NOMAD_GLOBAL_ACCOUNT" default:"PAID_POOL"`
		DestroyRetryAttempts    int           `envconfig:"NOMAD_DESTROY_RETRY_ATTEMPTS" default:"1"`
		MinNomadCPUMhz          int           `envconfig:"NOMAD_MIN_CPU_MHZ" default:"40"`
		MinNomadMemoryMb        int           `envconfig:"NOMAD_MIN_MEMORY_MB" default:"20"`
		MachineFrequencyMhz     int           `envconfig:"NOMAD_MACHINE_FREQUENCY_MHZ" default:"3500"`
		LargeBaremetalClass     string        `envconfig:"NOMAD_LARGE_BAREMETAL_CLASS" default:"largebaremetal"`
		GlobalAccountMac        string        `envconfig:"NOMAD_GLOBAL_ACCOUNT_MAC" default:"GLOBAL_ACCOUNT_ID_MAC"`
		MacMachineFrequencyMhz  int           `envconfig:"NOMAD_MAC_MACHINE_FREQUENCY_MHZ" default:"3200"`
	}

	Dlite struct {
		AccountID               string              `envconfig:"DLITE_ACCOUNT_ID"`
		AccountSecret           string              `envconfig:"DLITE_ACCOUNT_SECRET"`
		ManagerEndpoint         string              `envconfig:"DLITE_MANAGER_ENDPOINT"`
		InternalManagerEndpoint string              `envconfig:"DLITE_INTERNAL_MANAGER_ENDPOINT"`
		Name                    string              `envconfig:"DLITE_NAME"`
		ParallelWorkers         int                 `envconfig:"DLITE_PARALLEL_WORKERS" default:"100"`
		PollIntervalMilliSecs   int                 `envconfig:"DLITE_POLL_INTERVAL_MILLISECS" default:"3000"`
		PoolMapByAccount        PoolMapperByAccount `envconfig:"DLITE_POOL_MAP_BY_ACCOUNT_ID"`
	}

	OutboxProcessor struct {
		PollIntervalSecs  int `envconfig:"DLITE_OUTBOXER_POLL_INTERVAL_SECS" default:"30"`
		RetryIntervalSecs int `envconfig:"DLITE_OUTBOXER_RETRY_INTERVAL_SECS" default:"180"`
		MaxRetries        int `envconfig:"DLITE_OUTBOXER_MAX_RETRIES" default:"3"`
		BatchSize         int `envconfig:"DLITE_OUTBOXER_BATCH_SIZE" default:"30"`
	}

	Scheduler struct {
		UtilizationTracker struct {
			IntervalSecs int `envconfig:"DLITE_SCHEDULER_UTILIZATION_TRACKER_INTERVAL_SECS" default:"30"`
		}
		HistoryCleanup struct {
			IntervalHours int `envconfig:"DLITE_SCHEDULER_HISTORY_CLEANUP_INTERVAL_HOURS" default:"24"`
			RetentionDays int `envconfig:"DLITE_SCHEDULER_HISTORY_CLEANUP_RETENTION_DAYS" default:"60"`
		}
		Scaler struct {
			Enabled                 bool     `envconfig:"DLITE_SCHEDULER_SCALER_ENABLED" default:"false"`
			WindowDurationMins      int      `envconfig:"DLITE_SCHEDULER_SCALER_WINDOW_DURATION_MINS" default:"30"`
			LeadTimeMins            int      `envconfig:"DLITE_SCHEDULER_SCALER_LEAD_TIME_MINS" default:"10"`
			DryRun                  bool     `envconfig:"DLITE_SCHEDULER_SCALER_DRY_RUN" default:"false"`
			DisabledPools           []string `envconfig:"DLITE_SCHEDULER_SCALER_DISABLED_POOLS"`
			ActiveImageLookbackDays int      `envconfig:"DLITE_SCHEDULER_SCALER_ACTIVE_IMAGE_LOOKBACK_DAYS" default:"2"`
			RecentUsageLookbackDays int      `envconfig:"DLITE_SCHEDULER_SCALER_RECENT_USAGE_LOOKBACK_DAYS" default:"7"`
			RecentUsageMinInstances int      `envconfig:"DLITE_SCHEDULER_SCALER_RECENT_USAGE_MIN_INSTANCES" default:"0"`
			ScalePercent            float64  `envconfig:"DLITE_SCHEDULER_SCALER_SCALE_PERCENT" default:"100"`
		}
		Predictor struct {
			EMAPeriod       int     `envconfig:"DLITE_PREDICTOR_EMA_PERIOD" default:"3"`
			EMAWeight       float64 `envconfig:"DLITE_PREDICTOR_EMA_WEIGHT" default:"0.85"`
			MinInstances    int     `envconfig:"DLITE_PREDICTOR_MIN_INSTANCES" default:"0"`
			MaxLookbackDays int     `envconfig:"DLITE_PREDICTOR_MAX_LOOKBACK_DAYS" default:"4"`
			TargetWeekdays  int     `envconfig:"DLITE_PREDICTOR_TARGET_WEEKDAYS" default:"2"`
		}
		// Algorithm selects pool (current) or capability scheduling for prediction, scaling and hot-pool claims.
		Algorithm string `envconfig:"DLITE_SCHEDULER_ALGORITHM" default:"pool"`
		// PredictionDrivers lists the pool drivers this runner records capability history for, predicts and scales.
		PredictionDrivers []string `envconfig:"DLITE_SCHEDULER_PREDICTION_DRIVERS" default:"google,amazon"`
		// CapabilityBackfill copies existing pool utilization history into the capability history table on startup.
		CapabilityBackfill bool `envconfig:"DLITE_SCHEDULER_CAPABILITY_BACKFILL" default:"false"`
	}

	Settings struct {
		Env                          string   `envconfig:"ENV"`
		ReusePool                    bool     `envconfig:"DRONE_REUSE_POOL" default:"false"`
		BusyMaxAge                   int64    `envconfig:"DRONE_SETTINGS_BUSY_MAX_AGE" default:"24"`
		FreeMaxAge                   int64    `envconfig:"DRONE_SETTINGS_FREE_MAX_AGE" default:"72"`
		FreeCapacityMaxAgeMinutes    int64    `envconfig:"DRONE_SETTINGS_FREE_CAPACITY_MAX_AGE" default:"10"`
		MinPoolSize                  int      `envconfig:"DRONE_MIN_POOL_SIZE" default:"1"`
		MaxPoolSize                  int      `envconfig:"DRONE_MAX_POOL_SIZE" default:"2"`
		EnableAutoPool               bool     `envconfig:"DRONE_ENABLE_AUTO_POOL" default:"false"`
		EnableLEDiagnostics          bool     `envconfig:"DRONE_ENABLE_LE_DIAGNOSTICS" default:"false"`
		HarnessTestBinaryURI         string   `envconfig:"DRONE_HARNESS_TEST_BINARY_URI"`
		PluginBinaryURI              string   `envconfig:"DRONE_PLUGIN_BINARY_URI" default:"https://github.com/drone/plugin/releases/download/v3.9.8"`
		PluginBinaryFallbackURI      string   `envconfig:"DRONE_PLUGIN_BINARY_FALLBACK_URI" default:"https://app.harness.io/storage/harness-download/harness-ti/harness-plugin/v3.9.7"`
		PurgerTime                   int64    `envconfig:"DRONE_PURGER_TIME_MINUTES" default:"15"`
		AutoInjectionBinaryURI       string   `envconfig:"DRONE_HARNESS_AUTO_INJECTION_BINARY_URI" default:"https://app.harness.io/storage/harness-download/harness-ti/auto-injection/1.0.27"`
		AnnotationsBinaryURI         string   `envconfig:"DRONE_ANNOTATIONS_CLI_URI" default:"https://storage.googleapis.com/harness-ti/hcli/v0.30/"`
		AnnotationsBinaryFallbackURI string   `envconfig:"DRONE_ANNOTATIONS_CLI_FALLBACK_URI" default:"https://app.harness.io/storage/harness-download/harness-ti/hcli/v0.30/"`
		HarnessCLIBinaryURI          string   `envconfig:"DRONE_HARNESS_CLI_URI" default:"https://storage.googleapis.com/harness-ti/harness-cli-unified/v1.0.4/"`
		HarnessCLIBinaryFallbackURI  string   `envconfig:"DRONE_HARNESS_CLI_FALLBACK_URI" default:"https://app.harness.io/storage/harness-download/harness-ti/harness-cli-unified/v1.0.4/"`
		EnvmanBinaryURI              string   `envconfig:"DRONE_ENVMAN_BINARY_URI" default:"https://github.com/bitrise-io/envman/releases/download/v2.5.6/"`
		EnvmanBinaryFallbackURI      string   `envconfig:"DRONE_ENVMAN_BINARY_FALLBACK_URI" default:"https://app.harness.io/storage/harness-download/harness-ti/harness-envman/v2.5.6/"`
		TmateBinaryURI               string   `envconfig:"DRONE_TMATE_BINARY_URI" default:"https://github.com/harness/tmate/releases/download/1.0/"`
		TmateBinaryFallbackURI       string   `envconfig:"DRONE_TMATE_BINARY_FALLBACK_URI" default:"https://app.harness.io/storage/harness-download/harness-ti/harness-tmate/1.0/"`
		FallbackPoolIDs              []string `envconfig:"DRONE_FALLBACK_POOL_IDS"`
	}

	Egress struct {
		Proxy EgressProxy `json:"proxy" yaml:"proxy"`
	}

	LiteEngine struct {
		Path                string `envconfig:"DRONE_LITE_ENGINE_PATH" default:"https://github.com/harness/lite-engine/releases/download/v0.5.228/"`
		FallbackPath        string `envconfig:"DRONE_LITE_ENGINE_FALLBACK_PATH" default:"https://app.harness.io/storage/harness-download/harness-ti/harness-lite-engine/v0.5.228/"`
		EnableMock          bool   `envconfig:"DRONE_LITE_ENGINE_ENABLE_MOCK"`
		MockStepTimeoutSecs int    `envconfig:"DRONE_LITE_ENGINE_MOCK_STEP_TIMEOUT_SECS" default:"120"`

		// Telemetry lets lite-engine push its own health telemetry (OTLP) to a
		// collector. It is only sent for hosted pools and is off by default.
		// The settings travel to the VM in the setup request, not its environment.
		TelemetryEnabled     bool   `envconfig:"DRONE_LITE_ENGINE_TELEMETRY_ENABLED"`
		TelemetryEndpoint    string `envconfig:"DRONE_LITE_ENGINE_TELEMETRY_ENDPOINT"`
		TelemetryMetricsVMID bool   `envconfig:"DRONE_LITE_ENGINE_TELEMETRY_METRICS_VM_ID"`
	}

	// Delegate is the ephemeral in-VM delegate binary. There is no default:
	// ephemeral create fails when Path is empty. Lite-engine pools ignore it.
	Delegate struct {
		Path         string `envconfig:"DRONE_DELEGATE_PATH"`
		FallbackPath string `envconfig:"DRONE_DELEGATE_FALLBACK_PATH"`
	}

	Server struct {
		Port  string `envconfig:"DRONE_HTTP_BIND" default:":3000"`
		Proto string `envconfig:"DRONE_HTTP_PROTO"`
		Host  string `envconfig:"DRONE_HTTP_HOST"`
		Acme  bool   `envconfig:"DRONE_HTTP_ACME"`
	}

	Environ struct {
		Endpoint   string `envconfig:"DRONE_ENV_PLUGIN_ENDPOINT"`
		Token      string `envconfig:"DRONE_ENV_PLUGIN_TOKEN"`
		SkipVerify bool   `envconfig:"DRONE_ENV_PLUGIN_SKIP_VERIFY"`
	}

	Secret struct {
		Endpoint   string `envconfig:"DRONE_SECRET_PLUGIN_ENDPOINT"`
		Token      string `envconfig:"DRONE_SECRET_PLUGIN_TOKEN"`
		SkipVerify bool   `envconfig:"DRONE_SECRET_PLUGIN_SKIP_VERIFY"`
	}

	Docker struct {
		Config string `envconfig:"DRONE_DOCKER_CONFIG"`
		Stream bool   `envconfig:"DRONE_DOCKER_STREAM_PULL" default:"true"` // TODO: Currently unused
	}

	Registry struct {
		Endpoint   string `envconfig:"DRONE_REGISTRY_PLUGIN_ENDPOINT"`
		Token      string `envconfig:"DRONE_REGISTRY_PLUGIN_TOKEN"`
		SkipVerify bool   `envconfig:"DRONE_REGISTRY_PLUGIN_SKIP_VERIFY"`
	}

	Database struct {
		Driver          string `envconfig:"DRONE_DATABASE_DRIVER" default:"sqlite3"`
		Datasource      string `envconfig:"DRONE_DATABASE_DATASOURCE" default:"database.sqlite3"`
		DistributedMode bool   `envconfig:"DRONE_DELEGATE_DISTRIBUTED_MODE" default:"false"`
	}

	DistributedMode struct {
		Driver     string `default:"postgres"`
		Datasource string `envconfig:"DRONE_DISTRIBUTED_DATASOURCE" default:"port=5431 user=admin password=password dbname=dlite sslmode=disable"`
		IAMAuth    bool   `envconfig:"DRONE_DISTRIBUTED_DB_IAM_AUTH" default:"false"`
		Region     string `envconfig:"DRONE_DISTRIBUTED_DB_REGION" default:"us-east-1"`
	}

	Tmate struct {
		Enabled bool   `envconfig:"DRONE_TMATE_ENABLED" default:"true"`
		Image   string `envconfig:"DRONE_TMATE_IMAGE"   default:"drone/drone-runner-docker:1"`
		Server  string `envconfig:"DRONE_TMATE_HOST"`
		Port    string `envconfig:"DRONE_TMATE_PORT"`
		RSA     string `envconfig:"DRONE_TMATE_FINGERPRINT_RSA"`
		ED25519 string `envconfig:"DRONE_TMATE_FINGERPRINT_ED25519"`
	}
}

//nolint:gocritic
func (c EnvConfig) Passwords() types.Passwords {
	return types.Passwords{
		AnkaToken:          c.AnkaBuild.Token,
		Tart:               c.TartBuild.Password,
		TartMachine:        c.TartBuild.MachinePassword,
		NomadToken:         c.Nomad.NomadToken,
		AWSAccessKeyID:     c.Amazon.AccessKeyID,
		AWSAccessKeySecret: c.Amazon.AccessKeySecret,
		AWSSessionToken:    c.Amazon.SessionToken,
		OrkaToken:          c.Orka.Token,
	}
}

// PredictorConfig returns a predictor.PredictorConfig with values from the environment configuration
func (c *EnvConfig) PredictorConfig() [3]float64 {
	return [3]float64{
		0.85,
		0.10,
		0.05,
	}
}

// NomadConfig returns a types.NomadConfig with values from the environment configuration
func (c *EnvConfig) NomadConfig() *types.NomadConfig {
	return &types.NomadConfig{
		ClientDisconnectTimeout: c.Nomad.ClientDisconnectTimeout,
		ResourceJobTimeout:      c.Nomad.ResourceJobTimeout,
		InitTimeout:             c.Nomad.InitTimeout,
		ByoiInitTimeout:         c.Nomad.BYOIInitTimeout,
		DestroyTimeout:          c.Nomad.DestroyTimeout,
		GlobalAccount:           c.Nomad.GlobalAccount,
		DestroyRetryAttempts:    c.Nomad.DestroyRetryAttempts,
		MinNomadCPUMhz:          c.Nomad.MinNomadCPUMhz,
		MinNomadMemoryMb:        c.Nomad.MinNomadMemoryMb,
		MachineFrequencyMhz:     c.Nomad.MachineFrequencyMhz,
		LargeBaremetalClass:     c.Nomad.LargeBaremetalClass,
		GlobalAccountMac:        c.Nomad.GlobalAccountMac,
		MacMachineFrequencyMhz:  c.Nomad.MacMachineFrequencyMhz,
	}
}

// legacy environment variables. the key is the legacy
// variable name, and the value is the new variable name.
var legacy = map[string]string{
	// "DRONE_VARIABLE_OLD": "DRONE_VARIABLE_NEW"
}

func FromEnviron() (EnvConfig, error) {
	// loop through legacy environment variable and, if set
	// rewrite to the new variable name.
	for k, v := range legacy {
		if s, ok := os.LookupEnv(k); ok {
			os.Setenv(v, s)
		}
	}

	var config EnvConfig
	err := envconfig.Process("", &config)
	if err != nil {
		return config, err
	}
	if config.Runner.Environ == nil {
		config.Runner.Environ = map[string]string{}
	}
	if config.Runner.Name == "" {
		hostname, _ := os.Hostname()
		// check if first character in hostname is lowercase
		hostname = strings.ToLower(hostname)
		r, size := utf8.DecodeRuneInString(hostname)
		if !(size > 0 && unicode.IsLower(r)) {
			config.Runner.Name = fmt.Sprintf("runner-%s", hostname)
		} else {
			config.Runner.Name = hostname
		}
	}
	if config.Dashboard.Password == "" {
		config.Dashboard.Disabled = true
	}
	config.Client.Address = fmt.Sprintf(
		"%s://%s",
		config.Client.Proto,
		config.Client.Host,
	)

	// environment variables can be sourced from a separate
	// file. These variables are loaded and appended to the
	// environment list.
	if file := config.Runner.EnvFile; file != "" {
		envs, err := godotenv.Read(file)
		if err != nil {
			return config, err
		}
		for k, v := range envs {
			config.Runner.Environ[k] = v
		}
	}

	return config, nil
}

// newSpec returns a new, empty provider-specific spec pointer based on the instance Type.
func (s *Instance) newSpec() (interface{}, error) {
	switch s.Type {
	case string(types.Amazon), "aws":
		return new(Amazon), nil
	case string(types.Anka):
		return new(Anka), nil
	case string(types.AnkaBuild):
		return new(AnkaBuild), nil
	case string(types.Azure):
		return new(Azure), nil
	case string(types.DigitalOcean):
		return new(DigitalOcean), nil
	case string(types.Google), "gcp":
		return new(Google), nil
	case string(types.VMFusion):
		return new(VMFusion), nil
	case string(types.Noop):
		return new(Noop), nil
	case string(types.Nomad):
		return new(Nomad), nil
	case string(types.Orka):
		return new(Orka), nil
	default:
		return nil, fmt.Errorf("unknown instance type %s", s.Type)
	}
}

// GetTier returns the pool tier, defaulting to paid when unset.
func (s *Instance) GetTier() string {
	if s.Tier == "" {
		return types.TierPaid
	}
	return s.Tier
}

// Populates the Spec field of the Instance struct based on the Type field.
func (s *Instance) populateSpec() error {
	spec, err := s.newSpec()
	if err != nil {
		return err
	}
	s.Spec = spec
	return nil
}

// UnmarshalJSON implement the json.Unmarshaler interface.
func (s *Instance) UnmarshalJSON(data []byte) error {
	type S Instance
	// tenantRaw mirrors Tenant but keeps the spec as raw JSON so it can be unmarshalled into
	// the typed provider spec after the instance Type is known.
	type tenantRaw struct {
		GroupID  string              `json:"group_id,omitempty"`
		IDs      []string            `json:"ids,omitempty"`
		Pool     *int                `json:"pool,omitempty"`
		Limit    *int                `json:"limit,omitempty"`
		Spec     json.RawMessage     `json:"spec,omitempty"`
		Variants []types.PoolVariant `json:"variants,omitempty"`
	}
	type T struct {
		*S
		Spec    json.RawMessage `json:"spec"`
		Tenants []tenantRaw     `json:"tenants,omitempty"`
	}
	obj := &T{S: (*S)(s)}
	if err := json.Unmarshal(data, obj); err != nil {
		return err
	}

	tier, err := types.ParseTier(s.Tier)
	if err != nil {
		return fmt.Errorf("pool %q: %w", s.Name, err)
	}
	s.Tier = tier

	if err := s.populateSpec(); err != nil {
		return err
	}

	// The top-level spec is the base (default tenant). It is required whenever tenants are
	// defined, since each tenant is a partial override that is merged over it.
	if len(obj.Tenants) > 0 && len(obj.Spec) == 0 {
		return fmt.Errorf("pool %q: multi-tenant config requires a top-level spec (the default tenant)", s.Name)
	}
	if err := json.Unmarshal(obj.Spec, s.Spec); err != nil {
		return err
	}

	if len(obj.Tenants) > 0 {
		s.Tenants = make([]Tenant, 0, len(obj.Tenants))
		for i := range obj.Tenants {
			tr := &obj.Tenants[i]
			t := Tenant{
				GroupID:  tr.GroupID,
				IDs:      tr.IDs,
				Pool:     tr.Pool,
				Limit:    tr.Limit,
				Variants: tr.Variants,
			}
			if len(tr.Spec) > 0 {
				spec, err := s.newSpec()
				if err != nil {
					return err
				}
				if err := json.Unmarshal(tr.Spec, spec); err != nil {
					return err
				}
				t.Spec = spec
			}
			s.Tenants = append(s.Tenants, t)
		}
	}

	return nil
}
