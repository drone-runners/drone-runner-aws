package azure

import (
	"fmt"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v9"
)

// osDisk holds the OS disk settings of the pool. The zero value keeps the
// historical behaviour: a Standard_LRS managed disk, ReadWrite caching and the
// size of the image.
type osDisk struct {
	storageType string // Standard_LRS (default), StandardSSD_LRS, Premium_LRS, ...
	sizeGB      int32  // 0 keeps the image size
	ephemeral   bool   // place the OS disk on the host's local storage
	placement   string // CacheDisk, ResourceDisk or NvmeDisk; only with ephemeral
}

func (d osDisk) validate() error {
	if d.storageType != "" && !isOneOf(d.storageType, armcompute.PossibleStorageAccountTypesValues()) {
		return fmt.Errorf("azure: invalid disk type %q, expected one of %v", d.storageType, armcompute.PossibleStorageAccountTypesValues())
	}
	if d.sizeGB < 0 {
		return fmt.Errorf("azure: invalid disk size %d", d.sizeGB)
	}
	if d.placement != "" && !d.ephemeral {
		return fmt.Errorf("azure: disk placement %q requires ephemeral: true", d.placement)
	}
	if d.placement != "" && !isOneOf(d.placement, armcompute.PossibleDiffDiskPlacementValues()) {
		return fmt.Errorf("azure: invalid ephemeral disk placement %q, expected one of %v", d.placement, armcompute.PossibleDiffDiskPlacementValues())
	}
	return nil
}

// build returns the OSDisk section of the VM create request.
func (d osDisk) build(name string) *armcompute.OSDisk {
	storageType := armcompute.StorageAccountTypesStandardLRS
	if d.storageType != "" {
		storageType = armcompute.StorageAccountTypes(d.storageType)
	}
	disk := &armcompute.OSDisk{
		Name:         to.Ptr(name),
		CreateOption: to.Ptr(armcompute.DiskCreateOptionTypesFromImage),
		Caching:      to.Ptr(armcompute.CachingTypesReadWrite),
		ManagedDisk: &armcompute.ManagedDiskParameters{
			StorageAccountType: to.Ptr(storageType),
		},
	}
	if d.sizeGB > 0 {
		disk.DiskSizeGB = to.Ptr(d.sizeGB)
	}
	if d.ephemeral {
		// Ephemeral OS disks only support ReadOnly caching. Without a placement,
		// Azure picks its default (CacheDisk).
		disk.Caching = to.Ptr(armcompute.CachingTypesReadOnly)
		disk.DiffDiskSettings = &armcompute.DiffDiskSettings{
			Option: to.Ptr(armcompute.DiffDiskOptionsLocal),
		}
		if d.placement != "" {
			disk.DiffDiskSettings.Placement = to.Ptr(armcompute.DiffDiskPlacement(d.placement))
		}
	}
	return disk
}

func isOneOf[T ~string](v string, values []T) bool {
	for _, x := range values {
		if string(x) == v {
			return true
		}
	}
	return false
}
