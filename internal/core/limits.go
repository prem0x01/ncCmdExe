package core

import (
	"fmt"
	"path/filepath"
	"sync/atomic"
)

// DefaultMaxFileSize is the largest incoming file accepted unless changed with
// SetMaxFileSize (1 GiB).
const DefaultMaxFileSize uint64 = 1 << 30

// diskReserve is kept free on the destination volume in addition to the file.
const diskReserve uint64 = 1 << 20

var maxFileSize atomic.Uint64

func init() { maxFileSize.Store(DefaultMaxFileSize) }

// SetMaxFileSize sets the largest file a peer may send us; 0 means no limit.
func SetMaxFileSize(n uint64) { maxFileSize.Store(n) }

// admitFile decides whether a peer-declared file of size bytes may be written
// into dir: it must be within the size limit and fit on the volume.
func admitFile(dir string, size uint64) error {
	if limit := maxFileSize.Load(); limit != 0 && size > limit {
		return fmt.Errorf("declared size %d exceeds the limit of %d bytes (--max-file-size)", size, limit)
	}
	if size == 0 {
		return nil
	}
	free, err := freeDiskSpace(dir)
	if err != nil {
		return nil // cannot tell; the write itself will fail if the disk fills
	}
	if size+diskReserve > free {
		return fmt.Errorf("not enough free disk space: need %d bytes, %d available", size, free)
	}
	return nil
}

// incomingPath combines safeDestPath with admitFile for a peer-sent file.
func incomingPath(dir, name string, size uint64) (string, error) {
	p, err := safeDestPath(dir, name)
	if err != nil {
		return "", err
	}
	if err := admitFile(filepath.Dir(p), size); err != nil {
		return "", err
	}
	return p, nil
}
