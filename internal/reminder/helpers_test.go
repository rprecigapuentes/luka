package reminder_test

import (
	"database/sql"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func newRequest(url string) (*http.Request, error) { return http.NewRequest(http.MethodPost, url, nil) }

func rawDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func countRows(t *testing.T, path, table string) int {
	t.Helper()
	var n int
	if err := rawDB(t, path).QueryRow(fmt.Sprintf(`SELECT count(*) FROM %q`, table)).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// dumpExcept returns every row of every table but the named ones.
func dumpExcept(t *testing.T, path string, skip ...string) string {
	t.Helper()
	raw := rawDB(t, path)
	rows, err := raw.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, n)
	}
	_ = rows.Close()
	var b strings.Builder
	for _, tbl := range tables {
		skipped := false
		for _, s := range skip {
			skipped = skipped || s == tbl
		}
		if skipped {
			continue
		}
		rs, err := raw.Query(fmt.Sprintf(`SELECT * FROM %q ORDER BY 1`, tbl))
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rs.Columns()
		fmt.Fprintf(&b, "== %s\n", tbl)
		for rs.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rs.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintln(&b, vals...)
		}
		_ = rs.Close()
	}
	return b.String()
}
