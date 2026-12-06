//go:build !windows

package sparse

// CheckExactAllocation is a Windows check; FIEMAP reports allocation per
// filesystem block.
func CheckExactAllocation(dir string) error {
	return nil
}
