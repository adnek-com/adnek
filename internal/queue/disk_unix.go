//go:build unix

package queue

import "golang.org/x/sys/unix"

// freeBytes is the disk space at dir available to this process.
func freeBytes(dir string) (int64, error) {
	var fs unix.Statfs_t
	if err := unix.Statfs(dir, &fs); err != nil {
		return 0, err
	}
	return int64(fs.Bavail) * int64(fs.Bsize), nil //nolint:gosec,unconvert // field types differ per OS
}
