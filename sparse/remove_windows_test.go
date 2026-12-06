package sparse

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A replica removes and reuses names of images it still holds open. ReFS
// ignores POSIX delete semantics, so a deleted open file keeps its name until
// the last handle closes; RemoveName must free the name on every filesystem.
func TestRemoveNameFreesTheNameOfAnOpenFile(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "volume-head-000.img")
	other := filepath.Join(dir, "volume-snap-000.img")
	f, err := NewDirectFileIoProcessor(name, os.O_RDWR, 0666, true)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteAt(testBlocks(1, 1), 0); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("link"), 0666); err != nil {
		t.Fatal(err)
	}

	if err := RemoveName(name); err != nil {
		t.Fatalf("RemoveName(%s) with the file open: %v", name, err)
	}
	if _, err := os.Stat(name); !os.IsNotExist(err) {
		t.Fatalf("name of the removed open file is still present: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), "volume-head") {
			t.Fatalf("directory still lists %s, which replica recovery would take for a volume head", e.Name())
		}
	}
	if err := os.Link(other, name); err != nil {
		t.Fatalf("hard link onto the freed name: %v", err)
	}
	if data, err := os.ReadFile(name); err != nil || string(data) != "link" {
		t.Fatalf("%s = %q, %v; want the linked file", name, data, err)
	}
	buf := AllocateAligned(testBlock)
	if _, err := f.ReadAt(buf, 0); err != nil || !bytes.Equal(buf, testBlocks(1, 1)) {
		t.Fatalf("open handle after RemoveName read %q, %v", buf[:4], err)
	}
}

func TestRemoveNameOfAMissingFile(t *testing.T) {
	if err := RemoveName(filepath.Join(t.TempDir(), "missing.img")); err != nil {
		t.Fatalf("RemoveName of a missing file = %v, want nil like os.RemoveAll", err)
	}
}

func TestRemoveNameOfAClosedFileLeavesNothing(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "volume-snap-001.img")
	if err := os.WriteFile(name, []byte("x"), 0666); err != nil {
		t.Fatal(err)
	}
	if err := RemoveName(name); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("RemoveName of a closed file left %v", entries)
	}
}
