package sparse

import (
	"os"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

var getDiskFreeSpaceW = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetDiskFreeSpaceW")

// exactAllocationVolume is the test's own oracle for CheckExactAllocation:
// ReFS with 4 KiB clusters reports sparse allocation per 4 KiB block; NTFS
// allocates sparse files in 64 KiB units, and so does ReFS with 64 KiB
// clusters.
func exactAllocationVolume(t *testing.T, dir string) (root string, exact bool, cluster int64, fs string) {
	t.Helper()
	path, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		t.Fatal(err)
	}
	rootBuf := make([]uint16, windows.MAX_PATH)
	if err := windows.GetVolumePathName(path, &rootBuf[0], uint32(len(rootBuf))); err != nil {
		t.Fatal(err)
	}
	fsName := make([]uint16, windows.MAX_PATH)
	if err := windows.GetVolumeInformation(&rootBuf[0], nil, 0, nil, nil, nil, &fsName[0], uint32(len(fsName))); err != nil {
		t.Fatal(err)
	}
	var sectorsPerCluster, bytesPerSector, freeClusters, totalClusters uint32
	if ok, _, err := getDiskFreeSpaceW.Call(
		uintptr(unsafe.Pointer(&rootBuf[0])),
		uintptr(unsafe.Pointer(&sectorsPerCluster)),
		uintptr(unsafe.Pointer(&bytesPerSector)),
		uintptr(unsafe.Pointer(&freeClusters)),
		uintptr(unsafe.Pointer(&totalClusters)),
	); ok == 0 {
		t.Fatal(err)
	}
	root = windows.UTF16ToString(rootBuf)
	fs = windows.UTF16ToString(fsName)
	clusterSize := sectorsPerCluster * bytesPerSector
	t.Logf("%s is %s with %d-byte clusters", root, fs, clusterSize)
	return root, fs == "ReFS" && clusterSize == 4096, int64(clusterSize), fs
}

// AllocationUnit measures the volume's sparse allocation unit: 64 KiB on
// NTFS with 4 KiB clusters (16 clusters) and ReFS uses its cluster size.
func TestAllocationUnit(t *testing.T) {
	dir := t.TempDir()
	root, _, cluster, fs := exactAllocationVolume(t, dir)
	want := cluster
	if fs == "NTFS" {
		want = 16 * cluster
	}
	got, err := AllocationUnit(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("AllocationUnit(%s) on %s = %d, want %d", dir, root, got, want)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("probe left %v in %s", entries, dir)
	}
}
