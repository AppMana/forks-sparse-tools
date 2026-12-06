package sparse

import (
	"os"

	"golang.org/x/sys/windows"
)

const fsctlSetSparse = 0x000900c4

func openDirectFile(name string, flag int, perm os.FileMode, create bool) (*os.File, error) {
	file, err := openShareDelete(name, flag, perm)
	if err != nil && create {
		file, err = openShareDelete(name, os.O_CREATE|flag, perm)
	}
	if err != nil {
		return nil, err
	}

	// Windows has no O_DIRECT equivalent in os.OpenFile. Preserve the common
	// replica I/O path with buffered handles, but mark every writable layer
	// sparse so FSCTL_SET_ZERO_DATA can deallocate unmapped ranges on NTFS/ReFS.
	if flag&(os.O_WRONLY|os.O_RDWR) != 0 {
		var returned uint32
		if err := windows.DeviceIoControl(
			windows.Handle(file.Fd()), fsctlSetSparse, nil, 0, nil, 0, &returned, nil,
		); err != nil {
			_ = file.Close()
			return nil, err
		}
	}
	return file, nil
}

// openShareDelete opens like os.OpenFile but also grants FILE_SHARE_DELETE.
// Replica disk images stay open while their names are removed, hard linked
// and replaced; os.OpenFile handles make Windows refuse those operations.
func openShareDelete(name string, flag int, perm os.FileMode) (*os.File, error) {
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: name, Err: err}
	}

	var access uint32
	switch flag & (os.O_RDONLY | os.O_WRONLY | os.O_RDWR) {
	case os.O_RDONLY:
		access = windows.GENERIC_READ
	case os.O_WRONLY:
		access = windows.GENERIC_WRITE
	case os.O_RDWR:
		access = windows.GENERIC_READ | windows.GENERIC_WRITE
	}

	var disposition uint32
	switch {
	case flag&(os.O_CREATE|os.O_EXCL) == os.O_CREATE|os.O_EXCL:
		disposition = windows.CREATE_NEW
	case flag&(os.O_CREATE|os.O_TRUNC) == os.O_CREATE|os.O_TRUNC:
		disposition = windows.CREATE_ALWAYS
	case flag&os.O_CREATE == os.O_CREATE:
		disposition = windows.OPEN_ALWAYS
	case flag&os.O_TRUNC == os.O_TRUNC:
		disposition = windows.TRUNCATE_EXISTING
	default:
		disposition = windows.OPEN_EXISTING
	}

	attrs := uint32(windows.FILE_ATTRIBUTE_NORMAL)
	if flag&os.O_CREATE != 0 && perm&0200 == 0 {
		attrs = windows.FILE_ATTRIBUTE_READONLY
	}

	handle, err := windows.CreateFile(path, access,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, disposition, attrs, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: name, Err: err}
	}
	return os.NewFile(uintptr(handle), name), nil
}
