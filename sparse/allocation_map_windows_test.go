package sparse

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

const testBlock = 4096

// A layer's extents are the 4 KiB blocks written to it and not punched since,
// as FIEMAP reports them on Linux, whatever unit the volume allocates in. NTFS
// and ReFS with 64 KiB clusters allocate 64 KiB units; reporting those would
// make a layer claim blocks that belong to the layers below it.

type testRange struct{ Begin, End int64 }

func testExtents(t *testing.T, f FileIoProcessor) []testRange {
	t.Helper()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	_, exts, errno := f.GetFieMap().FiemapRegion(1024, 0, uint64(info.Size()))
	if errno != 0 {
		t.Fatalf("FiemapRegion: %v", errno)
	}
	got := []testRange{}
	for _, e := range exts {
		r := testRange{int64(e.Logical), int64(e.Logical + e.Length)}
		if n := len(got); n > 0 && got[n-1].End == r.Begin {
			got[n-1].End = r.End
			continue
		}
		got = append(got, r)
	}
	return got
}

func testBlocks(fill byte, n int) []byte {
	b := AllocateAligned(n * testBlock)
	for i := range b {
		b[i] = fill
	}
	return b
}

func newTestLayer(t *testing.T, name string, size int64) *DirectFileIoProcessor {
	t.Helper()
	f, err := NewDirectFileIoProcessor(name, os.O_RDWR, 0666, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	return f
}

func reopenTestLayer(t *testing.T, f FileIoProcessor) *DirectFileIoProcessor {
	t.Helper()
	name := f.Name()
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	g, err := NewDirectFileIoProcessor(name, os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("reopen %s: %v", name, err)
	}
	return g
}

func assertExtents(t *testing.T, what string, f FileIoProcessor, want ...testRange) {
	t.Helper()
	if want == nil {
		want = []testRange{}
	}
	if got := testExtents(t, f); !reflect.DeepEqual(got, want) {
		t.Errorf("%s: extents %v, want %v", what, got, want)
	}
}

func TestExtentsAreWrittenBlocks(t *testing.T) {
	f := newTestLayer(t, filepath.Join(t.TempDir(), "volume-head-000.img"), 1<<20)
	if _, err := f.WriteAt(testBlocks(1, 1), 2*testBlock); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(testBlocks(0, 1), 20*testBlock); err != nil {
		t.Fatal(err)
	}
	want := []testRange{{2 * testBlock, 3 * testBlock}, {20 * testBlock, 21 * testBlock}}
	assertExtents(t, "after writes", f, want...)
	f = reopenTestLayer(t, f)
	defer f.Close()
	assertExtents(t, "after reopen", f, want...)
}

func TestPunchHoleRemovesExactlyThePunchedBlocks(t *testing.T) {
	f := newTestLayer(t, filepath.Join(t.TempDir(), "volume-head-000.img"), 1<<20)
	if _, err := f.WriteAt(testBlocks(1, 16), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := f.UnmapAt(testBlock, 2*testBlock); err != nil {
		t.Fatal(err)
	}
	want := []testRange{{0, 2 * testBlock}, {3 * testBlock, 16 * testBlock}}
	assertExtents(t, "after punch", f, want...)
	got := AllocateAligned(16 * testBlock)
	if _, err := f.ReadAt(got, 0); err != nil {
		t.Fatal(err)
	}
	expected := testBlocks(1, 16)
	copy(expected[2*testBlock:3*testBlock], make([]byte, testBlock))
	if !bytes.Equal(got, expected) {
		t.Error("the punched block does not read zeros or a neighbour changed")
	}
	f = reopenTestLayer(t, f)
	defer f.Close()
	assertExtents(t, "after reopen", f, want...)
}

// FoldFile copies exactly the child's blocks into the parent; PruneFile
// removes exactly the child's blocks from the parent.
func TestFoldAndPruneMoveExactlyTheChildBlocks(t *testing.T) {
	dir := t.TempDir()
	for _, op := range []string{"fold", "prune"} {
		parentName := filepath.Join(dir, op+"-parent.img")
		childName := filepath.Join(dir, op+"-child.img")
		parent := newTestLayer(t, parentName, 1<<20)
		if _, err := parent.WriteAt(testBlocks(1, 16), 0); err != nil {
			t.Fatal(err)
		}
		if err := parent.Close(); err != nil {
			t.Fatal(err)
		}
		child := newTestLayer(t, childName, 1<<20)
		if _, err := child.WriteAt(testBlocks(2, 1), 2*testBlock); err != nil {
			t.Fatal(err)
		}
		if _, err := child.WriteAt(testBlocks(2, 1), 40*testBlock); err != nil {
			t.Fatal(err)
		}
		if err := child.Close(); err != nil {
			t.Fatal(err)
		}
		var want []testRange
		expected := AllocateAligned(64 * testBlock)
		copy(expected, testBlocks(1, 16))
		if op == "fold" {
			if err := FoldFile(childName, parentName, &testOps{}); err != nil {
				t.Fatal(err)
			}
			want = []testRange{{0, 16 * testBlock}, {40 * testBlock, 41 * testBlock}}
			copy(expected[2*testBlock:], testBlocks(2, 1))
			copy(expected[40*testBlock:], testBlocks(2, 1))
		} else {
			if err := PruneFile(parentName, childName, &testOps{}); err != nil {
				t.Fatal(err)
			}
			want = []testRange{{0, 2 * testBlock}, {3 * testBlock, 16 * testBlock}}
			copy(expected[2*testBlock:3*testBlock], make([]byte, testBlock))
		}
		p, err := NewDirectFileIoProcessor(parentName, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		assertExtents(t, op, p, want...)
		got := AllocateAligned(64 * testBlock)
		if _, err := p.ReadAt(got, 0); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, expected) {
			t.Errorf("%s: parent data differs", op)
		}
		if err := p.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

var ntQueryInformationFile = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtQueryInformationFile")

type testOps struct{}

func (*testOps) UpdateFileHandlingProgress(int, bool, error) {}

// Direct files bypass the system cache, as O_DIRECT does on Linux: a write
// returns once the volume has it, not once it is in memory.
func TestDirectFileBypassesTheCache(t *testing.T) {
	f := newTestLayer(t, filepath.Join(t.TempDir(), "volume-head-000.img"), 1<<20)
	defer f.Close()
	const fileModeInformation = 16
	const fileNoIntermediateBuffering = 0x8
	var mode uint32
	var iosb windows.IO_STATUS_BLOCK
	if status, _, _ := ntQueryInformationFile.Call(f.Fd(), uintptr(unsafe.Pointer(&iosb)), uintptr(unsafe.Pointer(&mode)), unsafe.Sizeof(mode), fileModeInformation); status != 0 {
		t.Fatalf("NtQueryInformationFile: NTSTATUS %#x", status)
	}
	if mode&fileNoIntermediateBuffering == 0 {
		t.Errorf("direct file mode %#x lacks FILE_NO_INTERMEDIATE_BUFFERING", mode)
	}
}

// A layer with data but no allocation map cannot say which blocks are its
// own; every operation on it fails, so the replica fails and is rebuilt.
func TestLayerWithDataButNoMapFails(t *testing.T) {
	name := filepath.Join(t.TempDir(), "volume-snap-000.img")
	if err := os.WriteFile(name, testBlocks(1, 4), 0666); err != nil {
		t.Fatal(err)
	}
	f, err := NewDirectFileIoProcessor(name, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, _, errno := f.GetFieMap().FiemapRegion(16, 0, 4*testBlock); errno == 0 {
		t.Error("extents of a layer without a map succeeded")
	}
	if _, err := f.WriteAt(testBlocks(2, 1), 8*testBlock); err == nil {
		t.Error("write to a layer without a map succeeded")
	}
}

// A sparse file the volume has allocated nothing to is an empty layer, map or
// not: a writer that stopped between creating the file and its map left it so.
func TestEmptyLayerWithoutMapIsEmpty(t *testing.T) {
	f := newTestLayer(t, filepath.Join(t.TempDir(), "volume-head-000.img"), 1<<20)
	mapName, err := allocationMapPath(f.File)
	if err != nil {
		t.Fatal(err)
	}
	name := f.Name()
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(mapName); err != nil {
		t.Fatal(err)
	}
	f, err = NewDirectFileIoProcessor(name, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	assertExtents(t, "empty layer", f)
	if _, err := os.Stat(mapName); !os.IsNotExist(err) {
		t.Errorf("a query created the allocation map: %v", err)
	}
}

// A layer created and never written is empty at any size. NTFS keeps the data
// of a small file in its file record and reports all of it allocated, so the
// volume cannot tell an unwritten small layer from a written one.
func TestNewLayerIsEmptyAtAnySize(t *testing.T) {
	for _, size := range []int64{9, testBlock, 3*testBlock + 5, 1 << 20} {
		dir := t.TempDir()
		f := newTestLayer(t, filepath.Join(dir, "volume-head-001.img"), size)
		f = reopenTestLayer(t, f)
		assertExtents(t, fmt.Sprintf("new %d-byte layer", size), f)
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}

		target, err := NewDirectFileIoProcessor(filepath.Join(dir, "volume-snap-000.img"), os.O_RDWR|os.O_CREATE, 0666)
		if err != nil {
			t.Fatal(err)
		}
		if err := target.Truncate(size); err != nil {
			t.Fatal(err)
		}
		target = reopenTestLayer(t, target)
		assertExtents(t, fmt.Sprintf("new %d-byte sync target", size), target)
		if err := target.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// Opening a layer with O_TRUNC empties it: growing it again brings back none of
// its blocks.
func TestOpenTruncateEmptiesTheLayer(t *testing.T) {
	name := filepath.Join(t.TempDir(), "volume-head-002.img")
	f := newTestLayer(t, name, 16*testBlock)
	if _, err := f.WriteAt(testBlocks(1, 2), 4*testBlock); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	g, err := NewDirectFileIoProcessor(name, os.O_RDWR|os.O_TRUNC, 0666, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Truncate(16 * testBlock); err != nil {
		t.Fatal(err)
	}
	assertExtents(t, "truncated layer", g)
	g = reopenTestLayer(t, g)
	defer g.Close()
	assertExtents(t, "reopened truncated layer", g)
	got := AllocateAligned(2 * testBlock)
	if _, err := g.ReadAt(got, 4*testBlock); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, make([]byte, 2*testBlock)) {
		t.Error("the truncated layer still holds its old data")
	}
}

// Shrinking a layer drops the blocks cut off.
func TestShrinkDropsTheBlocksCutOff(t *testing.T) {
	f := newTestLayer(t, filepath.Join(t.TempDir(), "volume-head-003.img"), 8*testBlock)
	if _, err := f.WriteAt(testBlocks(1, 4), 0); err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(2*testBlock + 7); err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(8 * testBlock); err != nil {
		t.Fatal(err)
	}
	assertExtents(t, "shrunk layer", f, testRange{0, 3 * testBlock})
	f = reopenTestLayer(t, f)
	defer f.Close()
	assertExtents(t, "reopened shrunk layer", f, testRange{0, 3 * testBlock})
}

func corruptMapByte(t *testing.T, name string, offset int64) {
	t.Helper()
	f, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	mapName, err := allocationMapPath(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	s, err := os.OpenFile(mapName, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	b := []byte{0}
	if _, err := s.ReadAt(b, offset); err != nil {
		t.Fatal(err)
	}
	b[0] ^= 0xff
	if _, err := s.WriteAt(b, offset); err != nil {
		t.Fatal(err)
	}
}

// A page that fails its check cannot be recovered exactly.
func TestTornMapPageFails(t *testing.T) {
	f := newTestLayer(t, filepath.Join(t.TempDir(), "volume-head-000.img"), 1<<20)
	if _, err := f.WriteAt(testBlocks(1, 1), 0); err != nil {
		t.Fatal(err)
	}
	name := f.Name()
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	corruptMapByte(t, name, mapPageHeader+100)
	g, err := NewDirectFileIoProcessor(name, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	if _, _, errno := g.GetFieMap().FiemapRegion(16, 0, 1<<20); errno == 0 {
		t.Error("extents of a layer with a torn map page succeeded")
	}
}

// A write or punch that stopped between its map updates leaves blocks pending
// and not set. They are not the layer's; the writer's recovery zeroes them,
// which is their upstream content, and leaves the layer's other blocks alone.
func TestPendingBlocksRecoverToHoles(t *testing.T) {
	f := newTestLayer(t, filepath.Join(t.TempDir(), "volume-head-000.img"), 1<<20)
	if _, err := f.WriteAt(testBlocks(1, 8), 0); err != nil {
		t.Fatal(err)
	}
	// A write of block 20 stopped after its data, and a punch of block 3
	// stopped after its first map update.
	m := f.GetFieMap().alloc
	m.mu.Lock()
	if err := m.update(20, 20, func(p *mapPage, i int64) { setBit(&p.pend, i, true) }); err != nil {
		t.Fatal(err)
	}
	if err := m.update(3, 3, func(p *mapPage, i int64) { setBit(&p.set, i, false); setBit(&p.pend, i, true) }); err != nil {
		t.Fatal(err)
	}
	m.mu.Unlock()
	through, err := m.throughHandle()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := through.WriteAt(testBlocks(9, 1), 20*testBlock); err != nil {
		t.Fatal(err)
	}
	name := f.Name()
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	g, err := NewDirectFileIoProcessor(name, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	want := []testRange{{0, 3 * testBlock}, {4 * testBlock, 8 * testBlock}}
	assertExtents(t, "before recovery", g, want...)
	if err := g.GetFieMap().RecoverAllocation(); err != nil {
		t.Fatal(err)
	}
	assertExtents(t, "after recovery", g, want...)
	got := AllocateAligned(32 * testBlock)
	if _, err := g.ReadAt(got, 0); err != nil {
		t.Fatal(err)
	}
	expected := AllocateAligned(32 * testBlock)
	copy(expected, testBlocks(1, 8))
	copy(expected[3*testBlock:4*testBlock], make([]byte, testBlock))
	if !bytes.Equal(got, expected) {
		t.Error("recovery did not zero exactly the pending blocks")
	}
	p, err := g.GetFieMap().alloc.readPageFrom(g.GetFieMap().alloc.store, 0)
	if err != nil {
		t.Fatal(err)
	}
	if p.pend != [mapBitmapBytes]byte{} {
		t.Error("recovery left blocks pending")
	}
}

// A restore writes whole backup blocks, data or zeros, into a new sparse
// file; adopting its allocation records exactly those blocks.
func TestAdoptAllocationRecordsWholeBlocks(t *testing.T) {
	const block = 2 << 20
	name := filepath.Join(t.TempDir(), "volume-snap-restore.img")
	f, err := CreateSparseFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(8 * block); err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte{3}, block)
	if _, err := f.WriteAt(data, block); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(make([]byte, block), 6*block); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := AdoptAllocation(name, block); err != nil {
		t.Fatal(err)
	}
	g, err := NewDirectFileIoProcessor(name, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	assertExtents(t, "adopted", g, testRange{block, 2 * block}, testRange{6 * block, 7 * block})

	partial := filepath.Join(t.TempDir(), "partial.img")
	p, err := CreateSparseFile(partial)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Truncate(8 * block); err != nil {
		t.Fatal(err)
	}
	if _, err := p.WriteAt(testBlocks(1, 1), 0); err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if err := AdoptAllocation(partial, block); err == nil {
		t.Error("adopted a file with a write that is not a whole block")
	}
}

// A restore that starts over re-creates its target, which is adopted again.
func TestRecreatedRestoreTargetIsAdopted(t *testing.T) {
	const block = 2 << 20
	name := filepath.Join(t.TempDir(), "volume-snap-restore.img")
	for i, at := range []int64{block, 5 * block} {
		f, err := CreateSparseFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(8 * block); err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteAt(bytes.Repeat([]byte{byte(i + 1)}, block), at); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		if err := AdoptAllocation(name, block); err != nil {
			t.Fatalf("adopting restore %d: %v", i, err)
		}
	}
	g, err := NewDirectFileIoProcessor(name, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	assertExtents(t, "re-created restore target", g, testRange{5 * block, 6 * block})
}

// The map of a 4 TiB layer reaches about 257 MiB into its stream; the stream
// must hold it on every volume.
func TestLargeLayerMapsItsLastBlock(t *testing.T) {
	const size = 4 << 40
	f := newTestLayer(t, filepath.Join(t.TempDir(), "volume-head-000.img"), size)
	if _, err := f.WriteAt(testBlocks(5, 1), size-testBlock); err != nil {
		t.Fatal(err)
	}
	f = reopenTestLayer(t, f)
	defer f.Close()
	assertExtents(t, "last block", f, testRange{size - testBlock, size})
}

// The map follows its layer through hard links and renames, and goes when
// RemoveName removes the layer's last name.
func TestMapFollowsLinksRenamesAndRemoval(t *testing.T) {
	dir := t.TempDir()
	head := filepath.Join(dir, "volume-head-000.img")
	f := newTestLayer(t, head, 1<<20)
	if _, err := f.WriteAt(testBlocks(1, 1), 5*testBlock); err != nil {
		t.Fatal(err)
	}
	mapName, err := allocationMapPath(f.File)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	snap := filepath.Join(dir, "volume-snap-000.img")
	renamed := filepath.Join(dir, "volume-snap-001.img")
	if err := os.Link(head, snap); err != nil {
		t.Fatal(err)
	}
	if err := RemoveName(head); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mapName); err != nil {
		t.Fatalf("removing one of two names removed the map: %v", err)
	}
	if err := os.Rename(snap, renamed); err != nil {
		t.Fatal(err)
	}
	g, err := NewDirectFileIoProcessor(renamed, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	assertExtents(t, "after link and rename", g, testRange{5 * testBlock, 6 * testBlock})
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
	if err := RemoveName(renamed); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mapName); !os.IsNotExist(err) {
		t.Errorf("the map outlived its layer: %v", err)
	}
}

// Replacing a layer by renaming another over it removes the replaced layer's
// map and keeps the moved layer's.
func TestReplaceNameDropsTheReplacedMap(t *testing.T) {
	dir := t.TempDir()
	maps := map[string]string{}
	for _, n := range []string{"volume-snap-000.img", "volume-snap-000.img.tmp"} {
		f := newTestLayer(t, filepath.Join(dir, n), 1<<20)
		if _, err := f.WriteAt(testBlocks(1, 1), 0); err != nil {
			t.Fatal(err)
		}
		m, err := allocationMapPath(f.File)
		if err != nil {
			t.Fatal(err)
		}
		maps[n] = m
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := ReplaceName(filepath.Join(dir, "volume-snap-000.img.tmp"), filepath.Join(dir, "volume-snap-000.img")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(maps["volume-snap-000.img"]); !os.IsNotExist(err) {
		t.Errorf("the replaced layer's map remains: %v", err)
	}
	if _, err := os.Stat(maps["volume-snap-000.img.tmp"]); err != nil {
		t.Errorf("the moved layer's map is gone: %v", err)
	}
}

// A file that is not a layer, such as a replica's .img.meta, has no
// allocation map; opened as the buffered file a rebuild sends it from, its
// extents are the data the volume holds for it, so a Windows replica can be
// a rebuild source.
func TestBufferedFileWithoutMapReportsItsData(t *testing.T) {
	name := filepath.Join(t.TempDir(), "volume-head-003.img.meta")
	meta := []byte(`{"Parent":"volume-snap-1.img","Removed":false,"UserCreated":false,"Created":"2026-12-07T16:04:47Z","Labels":null}`)
	if err := os.WriteFile(name, meta, 0666); err != nil {
		t.Fatal(err)
	}
	f, err := NewBufferedFileIoProcessor(name, os.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, exts, errno := f.GetFieMap().FiemapRegion(16, 0, uint64(len(meta)))
	if err := f.Close(); err != nil {
		t.Errorf("close %s: %v", filepath.Base(name), err)
	}
	// The replica renames and removes a sent .img.meta; the sender's handle
	// must not hold it.
	if err := os.Remove(name); err != nil {
		t.Errorf("remove %s after the sender closed it: %v", filepath.Base(name), err)
	}
	if errno != 0 {
		t.Fatalf("extents of %s: %v", filepath.Base(name), errno)
	}
	var covered int64
	for _, e := range exts {
		if int64(e.Logical) != covered {
			t.Fatalf("extents %+v leave a gap at %d", exts, covered)
		}
		covered += int64(e.Length)
	}
	if covered < int64(len(meta)) {
		t.Fatalf("extents %+v cover %d of %d bytes", exts, covered, len(meta))
	}
	if exts[len(exts)-1].Flags&FIEMAP_EXTENT_LAST == 0 {
		t.Errorf("last extent %+v lacks FIEMAP_EXTENT_LAST", exts[len(exts)-1])
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(name), allocationMapDir)); !os.IsNotExist(err) {
		t.Errorf("reading %s created an allocation map: %v", filepath.Base(name), err)
	}
}

func TestBufferedFilePunchesSparseHolesWithoutAllocationMap(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "backing.tmp")
	f, err := NewBufferedFileIoProcessor(name, os.O_RDWR, 0666, true)
	if err != nil {
		t.Fatal(err)
	}
	const size = 256 * 1024
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	chunk := bytes.Repeat([]byte{0x5a}, 64*1024)
	if _, err := f.WriteAt(chunk, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(chunk, 192*1024); err != nil {
		t.Fatal(err)
	}
	if _, err := f.UnmapAt(128*1024, 64*1024); err != nil {
		t.Fatalf("UnmapAt on buffered plain file failed: %v", err)
	}
	got := make([]byte, 64*1024)
	if _, err := f.ReadAt(got, 64*1024); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, make([]byte, 64*1024)) {
		t.Fatalf("punched hole was not zeroed")
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, allocationMapDir)); !os.IsNotExist(err) {
		t.Fatalf("buffered file hole punch created an allocation map directory: %v", err)
	}
}

func TestConcurrentAllocatedOverwritesAndPunchHole(t *testing.T) {
	const workers = 16
	const rounds = 8
	f := newTestLayer(t, filepath.Join(t.TempDir(), "volume-head-000.img"), workers*testBlock)
	defer f.Close()

	if _, err := f.WriteAt(testBlocks(0x11, workers), 0); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	errCh := make(chan error, workers*rounds)
	for w := 0; w < workers; w++ {
		w := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			for r := 0; r < rounds; r++ {
				buf := testBlocks(byte(0x20+w), 1)
				if _, err := f.WriteAt(buf, int64(w)*testBlock); err != nil {
					errCh <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	assertExtents(t, "after concurrent overwrites", f, testRange{0, workers * testBlock})
	for w := 0; w < workers; w++ {
		got := AllocateAligned(testBlock)
		if _, err := f.ReadAt(got, int64(w)*testBlock); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, testBlocks(byte(0x20+w), 1)) {
			t.Fatalf("block %d mismatch after concurrent overwrites", w)
		}
	}
}
