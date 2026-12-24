package export

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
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

// hashWriter hashes and counts exactly the bytes the underlying writer accepted.
type hashWriter struct {
	w io.Writer
	h hash.Hash
	n int64
}

func (hw *hashWriter) Write(p []byte) (int, error) {
	n, err := hw.w.Write(p)
	hw.h.Write(p[:n])
	hw.n += int64(n)
	return n, err
}

// WriteArchive writes the files Export writes (manifest.json, checksums.json
// and one file per table) as a plain tar to w, built from one snapshot whose
// transaction ends before the first byte reaches w.
func WriteArchive(ctx context.Context, db *store.Store, w io.Writer, now time.Time) (ArchiveInfo, error) {
	// buildFiles returns only after Snapshot's transaction has ended; the files
	// are held in memory.
	files, err := buildFiles(ctx, db, now)
	if err != nil {
		return ArchiveInfo{}, err
	}
	if err := ctx.Err(); err != nil {
		return ArchiveInfo{}, err
	}
	hw := &hashWriter{w: w, h: sha256.New()}
	tw := tar.NewWriter(hw)
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return ArchiveInfo{}, err
		}
		h := &tar.Header{Typeflag: tar.TypeReg, Name: f.name, Size: int64(len(f.data)), Mode: 0600, ModTime: now.UTC(), Format: tar.FormatPAX}
		if err := tw.WriteHeader(h); err != nil {
			return ArchiveInfo{}, err
		}
		if _, err := tw.Write(f.data); err != nil {
			return ArchiveInfo{}, err
		}
	}
	if err := tw.Close(); err != nil {
		return ArchiveInfo{}, err
	}
	return ArchiveInfo{SHA256: hex.EncodeToString(hw.h.Sum(nil)), Bytes: hw.n}, nil
}

const maxManifestBytes = 16 << 20

// maxEntryBytes caps one extracted table file; the client also caps the whole
// download (256 MiB), so a header that claims more is refused.
const maxEntryBytes = 256 << 20

// ReadArchive extracts a tar made by WriteArchive into the existing directory
// dir. It accepts only regular files named manifest.json, checksums.json or a
// table file the manifest names, and rejects anything else. manifest.json must
// be the first entry. On error the files already extracted are removed.
func ReadArchive(r io.Reader, dir string) (err error) {
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("export: %s is not a directory", dir)
	}
	var written []string
	defer func() {
		if err != nil {
			for _, p := range written {
				_ = os.Remove(p)
			}
		}
	}()
	tr := tar.NewReader(r)
	allowed := map[string]bool{}
	seen := map[string]bool{}
	for first := true; ; first = false {
		h, nerr := tr.Next()
		if nerr == io.EOF {
			break
		}
		if nerr != nil {
			return fmt.Errorf("export: archive: %w", nerr)
		}
		if h.Typeflag != tar.TypeReg {
			return fmt.Errorf("export: archive entry %q is not a regular file", h.Name)
		}
		name := h.Name
		if name == "" || name == "." || name == ".." || name != filepath.Base(name) || filepath.IsAbs(name) || filepath.ToSlash(name) != name {
			return fmt.Errorf("export: archive entry %q is not a plain file name", name)
		}
		if first && name != "manifest.json" {
			return errors.New("export: archive: manifest.json must be the first entry")
		}
		if seen[name] {
			return fmt.Errorf("export: archive entry %q is repeated", name)
		}
		if !first && !allowed[name] {
			return fmt.Errorf("export: archive entry %q is not allowed", name)
		}
		seen[name] = true
		if first {
			if h.Size > maxManifestBytes {
				return errors.New("export: manifest.json is too large")
			}
			b, rerr := io.ReadAll(io.LimitReader(tr, h.Size))
			if rerr != nil {
				return fmt.Errorf("export: archive: %w", rerr)
			}
			if int64(len(b)) != h.Size {
				return io.ErrUnexpectedEOF
			}
			var m Manifest
			if derr := decode(b, &m); derr != nil {
				return fmt.Errorf("export: manifest.json: %w", derr)
			}
			allowed["checksums.json"] = true
			for table, ti := range m.Tables {
				f := ti.File
				if f == "" || f == "." || f == ".." || f != filepath.Base(f) || filepath.ToSlash(f) != f || f == "manifest.json" || f == "checksums.json" {
					return fmt.Errorf("export: manifest table %q names an invalid file %q", table, f)
				}
				allowed[f] = true
			}
			path := filepath.Join(dir, name)
			if werr := os.WriteFile(path, b, 0600); werr != nil {
				return werr
			}
			written = append(written, path)
			continue
		}
		path := filepath.Join(dir, name)
		f, oerr := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if oerr != nil {
			return oerr
		}
		written = append(written, path)
		if h.Size > maxEntryBytes {
			_ = f.Close()
			return fmt.Errorf("export: archive: entry %q is larger than %d bytes", name, maxEntryBytes)
		}
		n, cerr := io.Copy(f, io.LimitReader(tr, h.Size))
		if clerr := f.Close(); cerr == nil {
			cerr = clerr
		}
		if cerr != nil {
			return fmt.Errorf("export: archive: %w", cerr)
		}
		if n != h.Size {
			return io.ErrUnexpectedEOF
		}
	}
	if !seen["manifest.json"] {
		return errors.New("export: archive has no manifest.json")
	}
	return nil
}
