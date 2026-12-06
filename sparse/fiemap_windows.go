package sparse

import (
	"errors"
	"os"
	"syscall"
)

const (
	FIEMAP_MAX_OFFSET  = ^uint64(0)
	FIEMAP_EXTENT_LAST = 0x0001

	fsctlQueryAllocatedRanges = 0x000940cf
	fsctlSetZeroData          = 0x000980c8
)

type Extent struct {
	Logical    uint64
	Physical   uint64
	Length     uint64
	Reserved64 [2]uint64
	Flags      uint32
	Reserved   [3]uint32
}

type FiemapFile struct {
	*os.File
	alloc *allocationMap
}

type fileAllocatedRangeBuffer struct {
	FileOffset int64
	Length     int64
}

func NewFiemapFile(file *os.File) *FiemapFile {
	return &FiemapFile{File: file, alloc: newAllocationMap(file)}
}

func (f FiemapFile) Fiemap(size uint32) (uint32, []Extent, syscall.Errno) {
	info, err := f.Stat()
	if err != nil {
		return 0, nil, windowsErrno(err)
	}
	return f.FiemapRegion(size, 0, uint64(info.Size()))
}

// FiemapRegion returns the layer's blocks in the region from its allocation
// map, never the volume's allocation units.
func (f FiemapFile) FiemapRegion(numExtents uint32, start uint64, length uint64) (uint32, []Extent, syscall.Errno) {
	if numExtents == 0 {
		numExtents = 1024
	}
	extents, more, err := f.alloc.extents(int64(start), int64(length), int(numExtents))
	if err != nil {
		return 0, nil, windowsErrno(err)
	}
	if len(extents) > 0 && !more {
		extents[len(extents)-1].Flags = FIEMAP_EXTENT_LAST
	}
	return uint32(len(extents)), extents, 0
}

func (f FiemapFile) Fallocate(offset int64, length int64) error {
	end := offset + length
	if end > 0 {
		if info, err := f.Stat(); err == nil && info.Size() < end {
			return f.Truncate(end)
		}
	}
	return nil
}

func (f FiemapFile) PunchHole(offset int64, length int64) error {
	return f.alloc.punchHole(offset, length)
}

func (f *FiemapFile) writeAt(data []byte, offset int64) (int, error) {
	return f.alloc.writeAt(data, offset, f.File.WriteAt)
}

// Truncate drops blocks a shrink cuts off from the allocation map.
func (f *FiemapFile) Truncate(size int64) error {
	return f.alloc.truncate(size, f.File.Truncate)
}

// RecoverAllocation finishes or undoes the changes a stopped writer left in
// the layer. Only the layer's writer may call it.
func (f *FiemapFile) RecoverAllocation() error {
	f.alloc.mu.Lock()
	defer f.alloc.mu.Unlock()
	return f.alloc.recover()
}

func (f *FiemapFile) closeFile() error {
	return errors.Join(f.alloc.close(), f.File.Close())
}

func windowsErrno(err error) syscall.Errno {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno
	}
	return syscall.EINVAL
}

// Close closes the file and what the FiemapFile holds open for it.
func (f *FiemapFile) Close() error {
	return f.closeFile()
}
