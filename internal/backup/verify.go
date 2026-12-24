package backup

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"

	"github.com/rprecigapuentes/luka/internal/export"
)

const maxManifestBytes = 16 << 20

func readManifest(dir string) (export.Manifest, error) {
	b, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return export.Manifest{}, err
	}
	var m export.Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return export.Manifest{}, fmt.Errorf("manifest.json: %w", err)
	}
	return m, nil
}

// verifyChecksums requires checksums.json, which must list manifest.json and
// every table file of the manifest, and checks every listed file against its
// sha256 and size (R35.3). It returns the manifest.
func verifyChecksums(dir string) (export.Manifest, error) {
	m, err := readManifest(dir)
	if err != nil {
		return m, fmt.Errorf("backup: %w", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "checksums.json"))
	if err != nil {
		return m, errors.New("backup: the archive has no checksums.json")
	}
	var sums map[string]struct {
		SHA256 string `json:"sha256"`
		Bytes  *int64 `json:"bytes"`
	}
	if err := json.Unmarshal(raw, &sums); err != nil {
		return m, fmt.Errorf("backup: checksums.json: %w", err)
	}
	need := []string{"manifest.json"}
	for _, ti := range m.Tables {
		need = append(need, ti.File)
	}
	for _, n := range need {
		if _, ok := sums[n]; !ok {
			return m, fmt.Errorf("backup: checksums.json does not list %s", n)
		}
	}
	for name, e := range sums {
		if name == "" || name != filepath.Base(name) || name == "." || name == ".." || name == "checksums.json" || e.Bytes == nil {
			return m, fmt.Errorf("backup: checksums.json: invalid entry %q", name)
		}
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return m, fmt.Errorf("backup: checksums.json lists %s: %w", name, err)
		}
		h := sha256.Sum256(b)
		if hex.EncodeToString(h[:]) != e.SHA256 || int64(len(b)) != *e.Bytes {
			return m, fmt.Errorf("backup: %s does not match checksums.json", name)
		}
	}
	return m, nil
}

// readRows returns a table file as canonical JSON, one string per row, in file order.
func readRows(dir, file string) ([]string, error) {
	b, err := os.ReadFile(filepath.Join(dir, filepath.Base(file)))
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var rows []map[string]any
	if err := dec.Decode(&rows); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	out := make([]string, len(rows))
	for i, r := range rows {
		c, err := json.Marshal(r) // map keys are sorted: canonical
		if err != nil {
			return nil, err
		}
		out[i] = string(c)
	}
	return out, nil
}

// compareExports compares the extracted archive with the export of the
// throwaway database, table by table and row by row (R35.4).
func compareExports(orig, again string) error {
	a, err := readManifest(orig)
	if err != nil {
		return err
	}
	b, err := readManifest(again)
	if err != nil {
		return fmt.Errorf("re-export: %w", err)
	}
	if a.Revision != b.Revision || a.Baseline != b.Baseline {
		return fmt.Errorf("the round trip changed the revision (%d, %d) to (%d, %d)", a.Revision, a.Baseline, b.Revision, b.Baseline)
	}
	seen := map[string]bool{}
	var tables []string
	for _, m := range []export.Manifest{a, b} {
		for t := range m.Tables {
			if !seen[t] {
				seen[t] = true
				tables = append(tables, t)
			}
		}
	}
	sort.Strings(tables)
	for _, t := range tables {
		var ra, rb []string
		if ti, ok := a.Tables[t]; ok {
			if ra, err = readRows(orig, ti.File); err != nil {
				return err
			}
		}
		if ti, ok := b.Tables[t]; ok {
			if rb, err = readRows(again, ti.File); err != nil {
				return fmt.Errorf("re-export: %w", err)
			}
		}
		if len(ra) != len(rb) {
			return fmt.Errorf("the round trip changed table %s: %d rows became %d", t, len(ra), len(rb))
		}
		for i := range ra {
			if ra[i] != rb[i] {
				return fmt.Errorf("the round trip changed row %d of table %s", i+1, t)
			}
		}
	}
	return nil
}

// copyRevision reads the revision from the manifest, the first entry of a kept copy.
func copyRevision(path string) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	tr := tar.NewReader(f)
	h, err := tr.Next()
	if err != nil {
		return 0, err
	}
	if h.Name != "manifest.json" || h.Size > maxManifestBytes {
		return 0, errors.New("manifest.json is not the first entry")
	}
	b, err := io.ReadAll(io.LimitReader(tr, maxManifestBytes))
	if err != nil {
		return 0, err
	}
	var m export.Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return 0, err
	}
	return m.Revision, nil
}
