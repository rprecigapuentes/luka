package export

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/rprecigapuentes/luka/internal/store"
)

// ArchiveInfo describes the exact bytes WriteArchive wrote.
type ArchiveInfo struct {
	// SHA256 is the lowercase hex digest of the whole tar stream.
	SHA256 string
	// Bytes is the length of the tar stream.
	Bytes int64
}

// WriteArchive writes the files Export writes (manifest.json, checksums.json
// and one file per table) as a plain tar to w, built from one snapshot whose
// transaction ends before the first byte reaches w.
func WriteArchive(ctx context.Context, db *store.Store, w io.Writer, now time.Time) (ArchiveInfo, error) {
	return ArchiveInfo{}, errors.New("not implemented")
}

// ReadArchive extracts a tar made by WriteArchive into the existing directory
// dir. It accepts only regular files named manifest.json, checksums.json or a
// table file the manifest names, and rejects anything else.
func ReadArchive(r io.Reader, dir string) error {
	return errors.New("not implemented")
}
