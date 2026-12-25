// Package export stores portable ledger snapshots as JSON files. Amounts are
// decimal strings; dates are YYYY-MM-DD and timestamps are UTC RFC 3339.
package export

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rprecigapuentes/luka/internal/debt"
	"github.com/rprecigapuentes/luka/internal/decimal"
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

var tableNames = []string{"accounts", "categories", "transactions", "entries", "allowance_rules", "import_batches", "balance_assertions", "changes", "obligations", "obligation_payments", "counterparties", "debts", "debt_events"}

// amountColumns lists the integer minor-unit columns a table exports as
// decimal text. Nullable ones keep null as null.
func amountColumns(table string) []string {
	switch table {
	case "accounts":
		return []string{"opening"}
	case "entries", "allowance_rules", "balance_assertions":
		return []string{"amount"}
	case "obligations":
		return []string{"amount", "amount_min", "amount_max", "late_fee"}
	case "obligation_payments":
		return []string{"expected_amount"}
	case "debts":
		return []string{"principal", "fee_per_installment", "insurance_fixed"}
	case "debt_events":
		return []string{"principal", "interest", "insurance", "fees"}
	}
	return nil
}

func nullableAmount(table, col string) bool {
	return (table == "obligations" && col != "amount") || (table == "debts" && col == "insurance_fixed")
}

// debtCurrencies maps a debt id to its currency.
func debtCurrencies(data store.Snapshot) map[string]money.Currency {
	out := map[string]money.Currency{}
	for _, d := range data.Tables["debts"] {
		id, _ := d["id"].(string)
		cur, _ := d["currency"].(string)
		out[id] = money.Currency(cur)
	}
	return out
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

// obligationCurrencies maps an obligation id to its currency.
func obligationCurrencies(data store.Snapshot) map[string]money.Currency {
	out := map[string]money.Currency{}
	for _, o := range data.Tables["obligations"] {
		id, _ := o["id"].(string)
		cur, _ := o["currency"].(string)
		out[id] = money.Currency(cur)
	}
	return out
}

func rowCurrency(table string, row map[string]any, accounts, obligations, debts map[string]money.Currency) money.Currency {
	switch table {
	case "balance_assertions":
		id, _ := row["account_id"].(string)
		return accounts[id]
	case "obligation_payments":
		id, _ := row["obligation_id"].(string)
		return obligations[id]
	case "debt_events":
		id, _ := row["debt_id"].(string)
		return debts[id]
	}
	cur, _ := row["currency"].(string)
	return money.Currency(cur)
}

// builtFile is one file of an export, in the order they are written.
type builtFile struct {
	name string
	data []byte
}

func marshalJSON(v any) ([]byte, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// checksumEntry is one value of checksums.json.
type checksumEntry struct {
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

// buildFiles takes one snapshot and renders every file of an export:
// manifest.json first, then checksums.json, then one file per table. Export
// and WriteArchive both use it, so they are byte-identical for the same now.
func buildFiles(ctx context.Context, db *store.Store, now time.Time) ([]builtFile, error) {
	data, err := db.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	version, err := db.SchemaVersion(ctx)
	if err != nil {
		return nil, err
	}
	m := Manifest{Format: 4, SchemaVersion: version, ExportedAt: now.UTC().Format(time.RFC3339), Revision: data.Revision, Baseline: data.Baseline, Tables: map[string]TableInfo{}}
	accounts := currencies(data)
	obligations := obligationCurrencies(data)
	debts := debtCurrencies(data)
	var tables []builtFile
	for _, name := range tableNames {
		rows := data.Tables[name]
		for _, col := range amountColumns(name) {
			for _, row := range rows {
				if row[col] == nil && nullableAmount(name, col) {
					continue
				}
				minor, ok := row[col].(int64)
				if !ok {
					return nil, fmt.Errorf("export: invalid %s.%s", name, col)
				}
				row[col] = money.FromMinor(minor, rowCurrency(name, row, accounts, obligations, debts)).String()
			}
		}
		file := name + ".json"
		b, err := marshalJSON(rows)
		if err != nil {
			return nil, err
		}
		tables = append(tables, builtFile{file, b})
		m.Tables[name] = TableInfo{File: file, Rows: len(rows)}
	}
	manifest, err := marshalJSON(m)
	if err != nil {
		return nil, err
	}
	sums := map[string]checksumEntry{}
	for _, f := range append([]builtFile{{"manifest.json", manifest}}, tables...) {
		h := sha256.Sum256(f.data)
		sums[f.name] = checksumEntry{SHA256: hex.EncodeToString(h[:]), Bytes: int64(len(f.data))}
	}
	checksums, err := marshalJSON(sums)
	if err != nil {
		return nil, err
	}
	out := []builtFile{{"manifest.json", manifest}, {"checksums.json", checksums}}
	return append(out, tables...), nil
}

// Export writes a consistent format-4 snapshot, its manifest and checksums.json.
// Only ledger tables in the explicit allowlist are included.
func Export(ctx context.Context, db *store.Store, dir string, now time.Time) error {
	files, err := buildFiles(ctx, db, now)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	// The table files go first, then manifest.json, then checksums.json: an
	// interrupted export has no manifest, or a manifest without checksums, which
	// imports unverified (fail-safe: every table file is already complete).
	for _, f := range append(files[2:], files[0], files[1]) {
		if err := os.WriteFile(filepath.Join(dir, f.name), f.data, 0600); err != nil {
			return err
		}
	}
	return nil
}

// loadChecksums reads dir/checksums.json when present and returns the bytes of
// every file it lists, each verified against its sha256 and size. A nil map
// means there is no checksums.json.
func loadChecksums(dir string) (map[string][]byte, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "checksums.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var sums map[string]struct {
		SHA256 *string `json:"sha256"`
		Bytes  *int64  `json:"bytes"`
	}
	if err := decode(raw, &sums); err != nil {
		return nil, fmt.Errorf("export: checksums.json: %w", err)
	}
	verified := map[string][]byte{}
	for name, e := range sums {
		if name == "" || name != filepath.Base(name) || name == "." || name == ".." || name == "checksums.json" {
			return nil, fmt.Errorf("export: checksums.json: invalid file name %q", name)
		}
		if e.SHA256 == nil || e.Bytes == nil || !validSHA256(*e.SHA256) {
			return nil, fmt.Errorf("export: checksums.json: invalid entry for %s", name)
		}
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, fmt.Errorf("export: checksums.json lists %s: %w", name, err)
		}
		h := sha256.Sum256(b)
		if hex.EncodeToString(h[:]) != *e.SHA256 || int64(len(b)) != *e.Bytes {
			return nil, fmt.Errorf("export: %s does not match checksums.json", name)
		}
		verified[name] = b
	}
	return verified, nil
}

func validSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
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

// readFile returns a file of the export: the verified bytes when checksums.json
// listed it, an error when checksums.json exists but does not list it.
func readFile(dir string, verified map[string][]byte, name string) ([]byte, error) {
	if verified == nil {
		return os.ReadFile(filepath.Join(dir, name))
	}
	b, ok := verified[name]
	if !ok {
		return nil, fmt.Errorf("export: %s is not listed in checksums.json", name)
	}
	return b, nil
}

func readTable(dir string, verified map[string][]byte, m Manifest, name string) ([]map[string]any, error) {
	info, ok := m.Tables[name]
	if !ok {
		return nil, fmt.Errorf("export: manifest has no table %q", name)
	}
	b, err := readFile(dir, verified, filepath.Base(info.File))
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

// Import reads format 1, 2, 3 or 4 into an empty ledger in one SQL transaction.
func Import(ctx context.Context, db *store.Store, dir string) error {
	verified, err := loadChecksums(dir)
	if err != nil {
		return err
	}
	b, err := readFile(dir, verified, "manifest.json")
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
	if m.Format != 0 && m.Format != 1 && m.Format != 2 && m.Format != 3 && m.Format != 4 {
		return fmt.Errorf("export: unsupported format %d", m.Format)
	}
	legacy := m.Format < 2
	hasBills := m.Format >= 3
	hasDebts := m.Format >= 4
	data := store.Snapshot{Revision: m.Revision, Baseline: m.Baseline, Tables: map[string][]map[string]any{}}
	if legacy {
		data.Revision = 1
		data.Baseline = 1
	}
	for i, name := range tableNames {
		if (legacy && i >= 5) || (!hasBills && i >= 8) || (!hasDebts && i >= 10) {
			data.Tables[name] = []map[string]any{}
			continue
		}
		rows, err := readTable(dir, verified, m, name)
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
	obligations := obligationCurrencies(data)
	debts := debtCurrencies(data)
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
			for _, col := range amountColumns(name) {
				if row[col] == nil && nullableAmount(name, col) {
					continue
				}
				text, ok := row[col].(string)
				if !ok {
					return fmt.Errorf("export: %s.%s must be decimal text", name, col)
				}
				cur, err := money.ParseCurrency(string(rowCurrency(name, row, accounts, obligations, debts)))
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
	for _, col := range []string{"date", "opening_date", "starts_on", "on_date", "due_date", "created_at", "updated_at", "at"} {
		if value, ok := row[col]; ok && (value == nil || value == "") {
			return fmt.Errorf("export: empty %s.%s", table, col)
		}
	}
	if table == "debts" {
		for _, col := range []string{"first_due_date", "opened_on", "closed_on"} {
			if value, ok := row[col]; ok && value == "" {
				return fmt.Errorf("export: empty %s.%s", table, col)
			}
		}
	}
	for _, col := range []string{"date", "opening_date", "starts_on", "ends_on", "on_date", "due_on", "due_date", "paid_on", "first_due_date", "opened_on", "closed_on"} {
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

// validateBills applies the service's rules to the imported obligations and
// payments: valid dates, and a live payment links a non-voided expense (income
// for an inflow obligation) whose entries are all in the obligation's currency.
// A voided payment may link a voided transaction. Shape and uniqueness rules
// are the database's CHECKs and unique indexes, which fail the restore.
func validateBills(data store.Snapshot) error {
	for _, r := range data.Tables["obligations"] {
		id := text(r, "id")
		if _, err := money.ParseCurrency(text(r, "currency")); err != nil {
			return fmt.Errorf("export: obligation %s: %w", id, err)
		}
		for _, col := range []string{"starts_on", "ends_on", "due_on"} {
			if v, ok := r[col]; ok && v != nil {
				if _, err := ledger.ParseDate(text(r, col)); err != nil {
					return fmt.Errorf("export: obligation %s.%s: %w", id, col, err)
				}
			}
		}
	}
	obligations := map[string]map[string]any{}
	for _, o := range data.Tables["obligations"] {
		obligations[text(o, "id")] = o
	}
	txs := map[string]map[string]any{}
	for _, t := range data.Tables["transactions"] {
		txs[text(t, "id")] = t
	}
	entryCurrencies := map[string]map[string]bool{}
	for _, e := range data.Tables["entries"] {
		id := text(e, "transaction_id")
		if entryCurrencies[id] == nil {
			entryCurrencies[id] = map[string]bool{}
		}
		entryCurrencies[id][text(e, "currency")] = true
	}
	for _, p := range data.Tables["obligation_payments"] {
		id := text(p, "id")
		for _, col := range []string{"due_date", "paid_on"} {
			if v, ok := p[col]; ok && v != nil {
				if _, err := ledger.ParseDate(text(p, col)); err != nil {
					return fmt.Errorf("export: payment %s.%s: %w", id, col, err)
				}
			}
		}
		ob, ok := obligations[text(p, "obligation_id")]
		if !ok {
			return fmt.Errorf("export: payment %s: unknown obligation", id)
		}
		txID := text(p, "transaction_id")
		if p["transaction_id"] == nil || p["voided_at"] != nil {
			continue
		}
		tx, ok := txs[txID]
		if !ok {
			return fmt.Errorf("export: payment %s: unknown transaction", id)
		}
		want := ledger.Expense
		if text(ob, "direction") == "inflow" {
			want = ledger.Income
		}
		if ledger.Kind(text(tx, "kind")) != want {
			return fmt.Errorf("export: payment %s: transaction %s is not %s", id, txID, want)
		}
		if tx["voided_at"] != nil {
			return fmt.Errorf("export: payment %s: transaction %s is voided", id, txID)
		}
		for cur := range entryCurrencies[txID] {
			if cur != text(ob, "currency") {
				return fmt.Errorf("export: payment %s: transaction %s is not in %s", id, txID, text(ob, "currency"))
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
	if err := validateBills(data); err != nil {
		return err
	}
	return validateDebts(data)
}

// validateDebts applies the debt rules to imported rows: kinds and
// conventions, rate and insurance scales, non-negative amounts and the
// columns each kind of debt may or may not carry. Amounts arrive in minor
// units. Uniqueness, references and the remaining CHECKs are the database's.
func validateDebts(data store.Snapshot) error {
	for _, r := range data.Tables["counterparties"] {
		if text(r, "id") == "" || text(r, "name") == "" {
			return errors.New("export: counterparty id and name are required")
		}
	}
	voidIncomplete := func(r map[string]any) bool {
		return (r["voided_at"] == nil) != (r["void_reason"] == nil) || (r["voided_at"] == nil) != (r["voided_source"] == nil) ||
			(r["void_reason"] != nil && text(r, "void_reason") == "")
	}
	for _, r := range data.Tables["debts"] {
		id := text(r, "id")
		fail := func(format string, args ...any) error {
			return fmt.Errorf("export: debt %s: %s", id, fmt.Sprintf(format, args...))
		}
		kind := text(r, "kind")
		switch kind {
		case "loan", "card_plan", "informal":
		default:
			return fail("kind %q", kind)
		}
		if _, err := money.ParseCurrency(text(r, "currency")); err != nil {
			return fail("%v", err)
		}
		if _, err := debt.ParseRate(text(r, "rate"), debt.Convention(text(r, "rate_convention"))); err != nil {
			return fail("rate %q with convention %q: %v", text(r, "rate"), text(r, "rate_convention"), err)
		}
		switch text(r, "schedule_kind") {
		case "french", "constant_principal":
		default:
			return fail("schedule kind %q", text(r, "schedule_kind"))
		}
		if minor(r, "principal") <= 0 {
			return fail("principal must be positive")
		}
		if minor(r, "fee_per_installment") < 0 {
			return fail("negative fee")
		}
		if n := minor(r, "installments"); n < 1 || n > 600 {
			return fail("installments %d", n)
		}
		switch text(r, "insurance_kind") {
		case "none":
			if r["insurance_fixed"] != nil || r["insurance_per_mille"] != nil {
				return fail("insurance value under kind none")
			}
		case "fixed":
			if r["insurance_per_mille"] != nil {
				return fail("per mille value under fixed insurance")
			}
			if r["insurance_fixed"] != nil && minor(r, "insurance_fixed") < 0 {
				return fail("negative insurance")
			}
		case "per_mille_balance":
			if r["insurance_fixed"] != nil {
				return fail("fixed value under per mille insurance")
			}
			if r["insurance_per_mille"] != nil {
				v, err := decimal.Parse(text(r, "insurance_per_mille"), 4)
				if err != nil || v.Sign() < 0 {
					return fail("insurance_per_mille %q", text(r, "insurance_per_mille"))
				}
			}
		default:
			return fail("insurance kind %q", text(r, "insurance_kind"))
		}
		informalOnly := []string{"counterparty_id", "direction", "opened_on", "origination_tx_id"}
		if kind == "informal" {
			for _, c := range informalOnly {
				if r[c] == nil {
					return fail("informal debt without %s", c)
				}
			}
			if d := text(r, "direction"); d != "i_owe" && d != "owed_to_me" {
				return fail("direction %q", d)
			}
			for _, c := range []string{"first_due_date", "due_day", "purchase_transaction_id"} {
				if r[c] != nil {
					return fail("informal debt with %s", c)
				}
			}
		} else {
			for _, c := range informalOnly {
				if r[c] != nil {
					return fail("%s debt with %s", kind, c)
				}
			}
			if r["first_due_date"] == nil || r["due_day"] == nil {
				return fail("%s debt needs first_due_date and due_day", kind)
			}
			if d := minor(r, "due_day"); d < 1 || d > 31 {
				return fail("due_day %d", d)
			}
			if kind == "card_plan" && r["purchase_transaction_id"] == nil {
				return fail("card plan without a purchase")
			}
			if kind == "loan" && r["purchase_transaction_id"] != nil {
				return fail("loan with a purchase")
			}
		}
		if voidIncomplete(r) {
			return fail("incomplete void")
		}
	}
	for _, r := range data.Tables["debt_events"] {
		id := text(r, "id")
		switch text(r, "kind") {
		case "payment", "settlement":
		case "prepayment":
			if r["effect"] == nil {
				return fmt.Errorf("export: debt event %s: prepayment without effect", id)
			}
		default:
			return fmt.Errorf("export: debt event %s: kind %q", id, text(r, "kind"))
		}
		if r["effect"] != nil {
			if e := text(r, "effect"); e != "reduce_term" && e != "reduce_installment" {
				return fmt.Errorf("export: debt event %s: effect %q", id, e)
			}
		}
		for _, c := range []string{"principal", "interest", "insurance", "fees"} {
			if minor(r, c) < 0 {
				return fmt.Errorf("export: debt event %s: negative %s", id, c)
			}
		}
		if voidIncomplete(r) {
			return fmt.Errorf("export: debt event %s: incomplete void", id)
		}
	}
	return nil
}
