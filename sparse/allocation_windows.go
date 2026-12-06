package sparse

import (
	"bytes"
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

const (
	allocationProbeSize   = 1 << 20
	allocationProbeOffset = 8192
	allocationProbeLength = 4096
)

// CheckExactAllocation returns an error unless sparse files in dir report
// their allocated ranges at 4 KiB granularity. The replica maps every 4 KiB
// block of a volume to the snapshot layer holding it from the layers'
// allocated ranges, so coarser reporting makes a layer claim blocks it never
// wrote and reads return the wrong data. NTFS allocates sparse files in 64 KiB
// units, as does ReFS formatted with 64 KiB clusters; ReFS with 4 KiB clusters
// is exact. The check writes one 4 KiB block into a sparse probe file and
// requires FSCTL_QUERY_ALLOCATED_RANGES to return exactly that block.
func CheckExactAllocation(dir string) error {
	probe, err := os.CreateTemp(dir, ".longhorn-allocation-probe-*")
	if err != nil {
		return fmt.Errorf("failed to create the allocation probe in %v: %w", dir, err)
	}
	name := probe.Name()
	if err := probe.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	defer os.Remove(name)

	ranges, err := probeAllocatedRanges(name)
	if err != nil {
		return fmt.Errorf("failed to probe sparse allocation in %v: %w", dir, err)
	}
	if len(ranges) == 1 && ranges[0].Logical == allocationProbeOffset && ranges[0].Length == allocationProbeLength {
		return nil
	}
	described := make([]string, 0, len(ranges))
	for _, r := range ranges {
		described = append(described, fmt.Sprintf("[%d, %d)", r.Logical, r.Logical+r.Length))
	}
	return fmt.Errorf("volume %v (%v) does not report exact sparse allocation: a %d-byte write at offset %d is reported allocated as %v; "+
		"Longhorn replica disks on Windows need ReFS with 4 KiB clusters",
		volumeRoot(dir), dir, allocationProbeLength, allocationProbeOffset, strings.Join(described, " "))
}

func probeAllocatedRanges(name string) ([]Extent, error) {
	file, err := openDirectFile(name, os.O_RDWR, 0600, false)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if err := file.Truncate(allocationProbeSize); err != nil {
		return nil, err
	}
	if _, err := file.WriteAt(bytes.Repeat([]byte{0xa5}, allocationProbeLength), allocationProbeOffset); err != nil {
		return nil, err
	}
	if err := file.Sync(); err != nil {
		return nil, err
	}
	_, extents, errno := NewFiemapFile(file).FiemapRegion(16, 0, allocationProbeSize)
	if errno != 0 {
		return nil, errno
	}
	return extents, nil
}

func volumeRoot(dir string) string {
	path, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return dir
	}
	root := make([]uint16, windows.MAX_PATH)
	if err := windows.GetVolumePathName(path, &root[0], uint32(len(root))); err != nil {
		return dir
	}
	return windows.UTF16ToString(root)
}
