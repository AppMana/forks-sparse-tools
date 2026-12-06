package sparse

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
)

// RemoveName removes a file name, also while the file is open, and like
// os.RemoveAll treats a missing name as removed. Every handle must grant
// FILE_SHARE_DELETE, as sparse-tools handles do. ReFS ignores POSIX delete
// semantics, so a deleted open file keeps its name until the last handle
// closes; renaming it to a tombstone in the same directory first frees the
// name on every filesystem. The tombstone name holds no part of the original
// name, so replica recovery never mistakes it for an image.
func RemoveName(name string) error {
	if _, err := os.Lstat(name); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		return err
	}
	tombstone := filepath.Join(filepath.Dir(name), ".removed-"+hex.EncodeToString(suffix))
	if err := os.Rename(name, tombstone); err != nil {
		return fmt.Errorf("failed to move %v out of the way before removing it: %w", name, err)
	}
	return os.Remove(tombstone)
}
