// Package export stores portable ledger snapshots as JSON files. Amounts are
// decimal strings; dates are YYYY-MM-DD and timestamps are UTC RFC 3339.
package export

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rprecigapuentes/luka/internal/ledger"
	"github.com/rprecigapuentes/luka/internal/money"
	"github.com/rprecigapuentes/luka/internal/store"
)

// Manifest describes an export. Format is independent of the database schema;
// an omitted format denotes the original format 1.
type Manifest struct {
	Format        int                  `json:"format,omitempty"`
	SchemaVersion int                  `json:"schema_version"`
	ExportedAt    string               `json:"exported_at"`
	Revision      int64                `json:"revision,omitempty"`
	Baseline      int64                `json:"baseline,omitempty"`
	Tables        map[string]TableInfo `json:"tables"`
}

// TableInfo names a table file and its expected row count.
type TableInfo struct {
	File string `json:"file"`
	Rows int    `json:"rows"`
}

var tableNames = []string{"accounts", "categories", "transactions", "entries", "allowance_rules", "import_batches", "balance_assertions", "changes"}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0600)
}

func amountColumn(table string) string {
	if table == "accounts" {
		return "opening"
	}
	if table == "entries" || table == "allowance_rules" || table == "balance_assertions" {
		return "amount"
	}
	return ""
}
func currencies(data store.Snapshot) map[string]money.Currency {
	out := map[string]money.Currency{}
	for _, a := range data.Tables["accounts"] {
		id, _ := a["id"].(string)
		cur, _ := a["currency"].(string)
		out[id] = money.Currency(cur)
	}
	return out
}
func rowCurrency(table string, row map[string]any, accounts map[string]money.Currency) money.Currency {
	if table == "balance_assertions" {
		id, _ := row["account_id"].(string)
		return accounts[id]
	}
	cur, _ := row["currency"].(string)
	return money.Currency(cur)
}

// Export writes a consistent format-2 snapshot and its manifest. Only ledger
// tables in the explicit allowlist are included.
func Export(ctx context.Context, db *store.Store, dir string, now time.Time) error {
	data, err := db.Snapshot(ctx)
	if err != nil {
		return err
	}
	version, err := db.SchemaVersion(ctx)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	m := Manifest{Format: 2, SchemaVersion: version, ExportedAt: now.UTC().Format(time.RFC3339), Revision: data.Revision, Baseline: data.Baseline, Tables: map[string]TableInfo{}}
	accounts := currencies(data)
	for _, name := range tableNames {
		rows := data.Tables[name]
		if col := amountColumn(name); col != "" {
			for _, row := range rows {
				minor, ok := row[col].(int64)
				if !ok {
					return fmt.Errorf("export: invalid %s.%s", name, col)
				}
				row[col] = money.FromMinor(minor, rowCurrency(name, row, accounts)).String()
			}
		}
		file := name + ".json"
		if err := writeJSON(filepath.Join(dir, file), rows); err != nil {
			return err
		}
		m.Tables[name] = TableInfo{File: file, Rows: len(rows)}
	}
	return writeJSON(filepath.Join(dir, "manifest.json"), m)
}
func decode(b []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return errors.New("export: trailing JSON")
	}
	return nil
}
func readTable(dir string, m Manifest, name string) ([]map[string]any, error) {
	info, ok := m.Tables[name]
	if !ok {
		return nil, fmt.Errorf("export: manifest has no table %q", name)
	}
	b, err := os.ReadFile(filepath.Join(dir, filepath.Base(info.File)))
	if err != nil {
		return nil, err
	}
	var rows []map[string]any
	if err := decode(b, &rows); err != nil {
		return nil, fmt.Errorf("export: %s: %w", name, err)
	}
	if len(rows) != info.Rows {
		return nil, fmt.Errorf("export: %s row count differs", name)
	}
	return rows, nil
}

// Import reads format 1 or 2 into an empty ledger in one SQL transaction.
func Import(ctx context.Context, db *store.Store, dir string) error {
	b, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return err
	}
	var m Manifest
	if err := decode(b, &m); err != nil {
		return err
	}
	v, err := db.SchemaVersion(ctx)
	if err != nil {
		return err
	}
	if m.SchemaVersion < 1 || m.SchemaVersion > v {
		return fmt.Errorf("export: unsupported schema version %d", m.SchemaVersion)
	}
	if m.Format != 0 && m.Format != 1 && m.Format != 2 {
		return fmt.Errorf("export: unsupported format %d", m.Format)
	}
	legacy := m.Format != 2
	data := store.Snapshot{Revision: m.Revision, Baseline: m.Baseline, Tables: map[string][]map[string]any{}}
	if legacy {
		data.Revision = 1
		data.Baseline = 1
	}
	for i, name := range tableNames {
		if legacy && i >= 5 {
			data.Tables[name] = []map[string]any{}
			continue
		}
		rows, err := readTable(dir, m, name)
		if err != nil {
			return err
		}
		data.Tables[name] = rows
	}
	if legacy {
		if err := upgradeLegacy(&data, m.ExportedAt); err != nil {
			return err
		}
	}
	accounts := currencies(data)
	for _, name := range tableNames {
		for _, row := range data.Tables[name] {
			// JSON numbers are accepted only as exact signed integers.
			for col, val := range row {
				if n, ok := val.(json.Number); ok {
					i, err := n.Int64()
					if err != nil {
						return fmt.Errorf("export: %s.%s: %w", name, col, err)
					}
					row[col] = i
				}
			}
			if col := amountColumn(name); col != "" {
				text, ok := row[col].(string)
				if !ok {
					return fmt.Errorf("export: %s.%s must be decimal text", name, col)
				}
				cur, err := money.ParseCurrency(string(rowCurrency(name, row, accounts)))
				if err != nil {
					return err
				}
				amt, err := money.Parse(text, cur)
				if err != nil {
					return err
				}
				row[col] = amt.Minor()
			}
			if err := validateFormats(name, row); err != nil {
				return err
			}
		}
	}
	if err := validateDomain(data); err != nil {
		return err
	}
	return db.RestoreSnapshot(ctx, data)
}

func upgradeLegacy(data *store.Snapshot, exportedAt string) error {
	stamp, err := time.Parse(time.RFC3339Nano, exportedAt)
	if err != nil {
		return fmt.Errorf("export: exported_at: %w", err)
	}
	updated := stamp.UTC().Format(time.RFC3339Nano)
	cats := map[string]any{}
	kinds := map[string]string{}
	for _, name := range tableNames[:5] {
		for i, row := range data.Tables[name] {
			row["rev"] = int64(1)
			switch name {
			case "accounts":
				row["updated_at"] = updated
			case "categories":
				if b, ok := row["in_allowance"].(bool); ok {
					row["in_allowance"] = int64(0)
					if b {
						row["in_allowance"] = int64(1)
					}
				}
			case "transactions":
				row["seq"] = int64(i + 1)
				row["status"] = "posted"
				row["updated_at"] = updated
				id, _ := row["id"].(string)
				cats[id] = row["category_id"]
				kinds[id], _ = row["kind"].(string)
			case "entries":
				row["id"] = int64(i + 1)
				id, _ := row["transaction_id"].(string)
				if kinds[id] != "transfer" {
					row["category_id"] = cats[id]
				}
			case "allowance_rules":
				row["id"] = int64(i + 1)
				row["updated_at"] = updated
				day, ok := row["week_start_day"].(string)
				if !ok {
					return errors.New("export: invalid legacy week_start_day")
				}
				found := false
				for d := time.Sunday; d <= time.Saturday; d++ {
					if d.String() == day {
						row["week_start_day"] = int64(d)
						found = true
					}
				}
				if !found {
					return fmt.Errorf("export: invalid weekday %q", day)
				}
			}
		}
	}
	return nil
}

func validateFormats(table string, row map[string]any) error {
	for _, col := range []string{"date", "opening_date", "starts_on", "on_date", "created_at", "updated_at", "at"} {
		if value, ok := row[col]; ok && (value == nil || value == "") {
			return fmt.Errorf("export: empty %s.%s", table, col)
		}
	}
	for _, col := range []string{"date", "opening_date", "starts_on", "ends_on", "on_date"} {
		if value, ok := row[col]; ok && value != nil && value != "" {
			text, ok := value.(string)
			if !ok {
				return fmt.Errorf("export: invalid %s.%s", table, col)
			}
			if _, err := ledger.ParseDate(text); err != nil {
				return err
			}
		}
	}
	for _, col := range []string{"created_at", "updated_at", "archived_at", "voided_at", "reconciled_at", "at"} {
		if value, ok := row[col]; ok && value != nil && value != "" {
			text, ok := value.(string)
			if !ok {
				return fmt.Errorf("export: invalid %s.%s", table, col)
			}
			stamp, err := time.Parse(time.RFC3339Nano, text)
			if err != nil {
				return err
			}
			if !strings.HasSuffix(text, "Z") {
				row[col] = stamp.UTC().Format(time.RFC3339Nano)
			}
		}
	}
	return nil
}

func text(row map[string]any, col string) string {
	v, _ := row[col].(string)
	return v
}

func minor(row map[string]any, col string) int64 {
	v, _ := row[col].(int64)
	return v
}

// validateDomain applies the ledger's own rules to every row, as the importer
// did before the schema grew: required names, known kinds and currencies,
// shapes of transactions, positive allowances.
func validateDomain(data store.Snapshot) error {
	for _, r := range data.Tables["accounts"] {
		cur, err := money.ParseCurrency(text(r, "currency"))
		if err != nil {
			return fmt.Errorf("export: account %s: %w", text(r, "id"), err)
		}
		date, err := ledger.ParseDate(text(r, "opening_date"))
		if err != nil {
			return fmt.Errorf("export: account %s: %w", text(r, "id"), err)
		}
		if _, err := ledger.NewAccount(text(r, "id"), text(r, "name"), ledger.AccountKind(text(r, "kind")),
			money.FromMinor(minor(r, "opening"), cur), date); err != nil {
			return fmt.Errorf("export: account %s: %w", text(r, "id"), err)
		}
	}
	for _, r := range data.Tables["categories"] {
		if text(r, "id") == "" || text(r, "name") == "" {
			return errors.New("export: category id and name are required")
		}
	}
	legs := map[string]int{}
	for _, r := range data.Tables["entries"] {
		legs[text(r, "transaction_id")]++
	}
	for _, r := range data.Tables["transactions"] {
		id := text(r, "id")
		n := legs[id]
		switch ledger.Kind(text(r, "kind")) {
		case ledger.Transfer:
			if n != 2 {
				return fmt.Errorf("export: transaction %s: %d entries do not fit a transfer", id, n)
			}
		case ledger.Expense, ledger.Income:
			if n < 1 {
				return fmt.Errorf("export: transaction %s: no entries", id)
			}
		default:
			return fmt.Errorf("export: transaction %s: kind %q", id, text(r, "kind"))
		}
		if text(r, "voided_at") != "" && text(r, "void_reason") == "" {
			return fmt.Errorf("export: transaction %s: voided without a reason", id)
		}
	}
	for _, r := range data.Tables["allowance_rules"] {
		cur, err := money.ParseCurrency(text(r, "currency"))
		if err != nil {
			return fmt.Errorf("export: allowance rule: %w", err)
		}
		starts, err := ledger.ParseDate(text(r, "starts_on"))
		if err != nil {
			return fmt.Errorf("export: allowance rule: %w", err)
		}
		if _, err := ledger.NewAllowanceRule(money.FromMinor(minor(r, "amount"), cur), time.Weekday(minor(r, "week_start_day")), starts); err != nil {
			return fmt.Errorf("export: allowance rule: %w", err)
		}
	}
	return nil
}
