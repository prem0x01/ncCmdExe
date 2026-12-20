//go:build !windows

package core

import "golang.org/x/sys/unix"

// freeDiskSpace returns the bytes available to an unprivileged user on dir's volume.
func freeDiskSpace(dir string) (uint64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil //nolint:unconvert // field types differ per OS
}
