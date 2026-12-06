package sparse

import (
	"os"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

var getDiskFreeSpaceW = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetDiskFreeSpaceW")

// exactAllocationVolume is the test's own oracle for CheckExactAllocation:
// ReFS with 4 KiB clusters reports sparse allocation per 4 KiB block; NTFS
// allocates sparse files in 64 KiB units, and so does ReFS with 64 KiB
// clusters.
func exactAllocationVolume(t *testing.T, dir string) (root string, exact bool) {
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
	fs := windows.UTF16ToString(fsName)
	cluster := sectorsPerCluster * bytesPerSector
	t.Logf("%s is %s with %d-byte clusters", root, fs, cluster)
	return root, fs == "ReFS" && cluster == 4096
}

// The engine maps every 4 KiB block of a volume to the snapshot layer that
// holds it from the layers' allocated ranges, so a replica directory whose
// filesystem reports coarser allocation would read blocks from the wrong layer.
func TestCheckExactAllocation(t *testing.T) {
	dir := t.TempDir()
	root, exact := exactAllocationVolume(t, dir)
	err := CheckExactAllocation(dir)
	if exact {
		if err != nil {
			t.Fatalf("CheckExactAllocation(%s) refused a volume with exact allocation: %v", dir, err)
		}
	} else {
		if err == nil {
			t.Fatalf("CheckExactAllocation(%s) accepted %s, which does not report exact 4 KiB allocation", dir, root)
		}
		for _, want := range []string{root, "ReFS with 4 KiB clusters"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("refusal %q does not name %q", err, want)
			}
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("probe left %v in %s", entries, dir)
	}
}
