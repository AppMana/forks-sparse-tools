package sparse

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// Replica disk images stay open while the engine removes, hard links and
// replaces their names (snapshot, revert, coalesce). Linux allows that on open
// files; Windows only allows it when every open handle grants FILE_SHARE_DELETE,
// and ReFS frees a removed name only through RemoveName.
func TestDirectFileAllowsNameChangesWhileOpen(t *testing.T) {
	dir := t.TempDir()
	head := filepath.Join(dir, "volume-head-000.img")
	snap := filepath.Join(dir, "volume-snap-000.img")

	f, err := NewDirectFileIoProcessor(head, os.O_RDWR, 0666, true)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteAt(testBlocks(1, 1), 0); err != nil {
		t.Fatal(err)
	}

	if err := os.Link(head, snap); err != nil {
		t.Fatalf("hard link of open image: %v", err)
	}
	if err := RemoveName(head); err != nil {
		t.Fatalf("remove of open image name: %v", err)
	}
	if _, err := os.Stat(head); !os.IsNotExist(err) {
		t.Fatalf("removed name still present: %v", err)
	}

	target := filepath.Join(dir, "volume-snap-001.img")
	if err := os.WriteFile(target, []byte("old"), 0666); err != nil {
		t.Fatal(err)
	}
	g, err := NewDirectFileIoProcessor(target, os.O_RDWR, 0666)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	if err := RemoveName(target); err != nil {
		t.Fatalf("remove of open replaced image: %v", err)
	}
	if err := os.Link(snap, target); err != nil {
		t.Fatalf("hard link onto a removed open name: %v", err)
	}

	buf := AllocateAligned(testBlock)
	if _, err := f.ReadAt(buf, 0); err != nil || !bytes.Equal(buf, testBlocks(1, 1)) {
		t.Fatalf("open handle after name changes read %q, %v", buf[:4], err)
	}
	if _, err := os.Stat(head); !os.IsNotExist(err) {
		t.Fatalf("creating a file with a removed open name must be possible: %v", err)
	}
	h, err := NewDirectFileIoProcessor(head, os.O_RDWR, 0666, true)
	if err != nil {
		t.Fatalf("recreate removed open name: %v", err)
	}
	h.Close()
}

func TestDirectFileOpenFlags(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "missing.img")
	if _, err := NewDirectFileIoProcessor(name, os.O_RDWR, 0666); !os.IsNotExist(err) {
		t.Fatalf("open of a missing file without create = %v, want not exist", err)
	}
	f, err := NewDirectFileIoProcessor(name, os.O_RDWR, 0666, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(testBlocks('a', 1), 0); err != nil {
		t.Fatal(err)
	}
	f.Close()

	r, err := NewDirectFileIoProcessor(name, os.O_RDONLY, 0666)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.WriteAt(testBlocks('x', 1), 0); err == nil {
		t.Fatal("write through a read-only handle succeeded")
	}
	buf := AllocateAligned(testBlock)
	if _, err := r.ReadAt(buf, 0); err != nil || !bytes.Equal(buf, testBlocks('a', 1)) {
		t.Fatalf("read-only handle read %q, %v", buf[:8], err)
	}
}
