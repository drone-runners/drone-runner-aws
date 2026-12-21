package azure

import (
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v9"
)

func TestOSDiskDefault(t *testing.T) {
	d := osDisk{}.build("vm-disk")
	if *d.Name != "vm-disk" {
		t.Fatalf("name = %s", *d.Name)
	}
	if *d.ManagedDisk.StorageAccountType != armcompute.StorageAccountTypesStandardLRS {
		t.Fatalf("storage type = %s, want Standard_LRS", *d.ManagedDisk.StorageAccountType)
	}
	if *d.Caching != armcompute.CachingTypesReadWrite {
		t.Fatalf("caching = %s, want ReadWrite", *d.Caching)
	}
	if d.DiskSizeGB != nil || d.DiffDiskSettings != nil {
		t.Fatal("default disk must not set a size or diff disk settings")
	}
}

func TestOSDiskManaged(t *testing.T) {
	d := osDisk{storageType: "Premium_LRS", sizeGB: 128}.build("vm-disk")
	if *d.ManagedDisk.StorageAccountType != armcompute.StorageAccountTypesPremiumLRS {
		t.Fatalf("storage type = %s, want Premium_LRS", *d.ManagedDisk.StorageAccountType)
	}
	if d.DiskSizeGB == nil || *d.DiskSizeGB != 128 {
		t.Fatal("size not set to 128")
	}
	if d.DiffDiskSettings != nil {
		t.Fatal("managed disk must not set diff disk settings")
	}
}

func TestOSDiskEphemeral(t *testing.T) {
	tests := []struct {
		name      string
		placement string
	}{
		{name: "azure default placement", placement: ""},
		{name: "nvme", placement: "NvmeDisk"},
		{name: "resource disk", placement: "ResourceDisk"},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			d := osDisk{ephemeral: true, placement: tc.placement}.build("vm-disk")
			if *d.Caching != armcompute.CachingTypesReadOnly {
				t.Fatalf("caching = %s, want ReadOnly", *d.Caching)
			}
			if d.DiffDiskSettings == nil || *d.DiffDiskSettings.Option != armcompute.DiffDiskOptionsLocal {
				t.Fatal("diff disk option must be Local")
			}
			switch {
			case tc.placement == "" && d.DiffDiskSettings.Placement != nil:
				t.Fatal("placement must be left to Azure when empty")
			case tc.placement != "" && (d.DiffDiskSettings.Placement == nil || string(*d.DiffDiskSettings.Placement) != tc.placement):
				t.Fatalf("placement not set to %s", tc.placement)
			}
		})
	}
}

func TestOSDiskValidate(t *testing.T) {
	tests := []struct {
		name    string
		disk    osDisk
		wantErr bool
	}{
		{name: "zero value", disk: osDisk{}},
		{name: "premium", disk: osDisk{storageType: "Premium_LRS"}},
		{name: "ephemeral nvme", disk: osDisk{ephemeral: true, placement: "NvmeDisk"}},
		{name: "unknown type", disk: osDisk{storageType: "Fast_LRS"}, wantErr: true},
		{name: "negative size", disk: osDisk{sizeGB: -1}, wantErr: true},
		{name: "placement without ephemeral", disk: osDisk{placement: "NvmeDisk"}, wantErr: true},
		{name: "unknown placement", disk: osDisk{ephemeral: true, placement: "RamDisk"}, wantErr: true},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.disk.validate(); (err != nil) != tc.wantErr {
				t.Fatalf("validate() error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestWithOSDisk(t *testing.T) {
	c := &config{}
	WithOSDisk("Premium_LRS", 64, true, "NvmeDisk")(c)
	want := osDisk{storageType: "Premium_LRS", sizeGB: 64, ephemeral: true, placement: "NvmeDisk"}
	if c.disk != want {
		t.Fatalf("disk = %+v, want %+v", c.disk, want)
	}
}

func TestNewRejectsInvalidDisk(t *testing.T) {
	_, err := New(
		WithTenantID("t"), WithClientID("c"), WithClientSecret("s"), WithSubscriptionID("sub"),
		WithOSDisk("", 0, false, "NvmeDisk"),
	)
	if err == nil {
		t.Fatal("New() must reject a placement without ephemeral")
	}
}
