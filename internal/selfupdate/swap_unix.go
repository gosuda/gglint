//go:build !windows

package selfupdate

import "os"

func swap(next, exe string) error {
	return os.Rename(next, exe)
}
