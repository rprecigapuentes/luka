// Package export writes the whole database as JSON, one file per table plus a
// manifest, and reads such an export back into an empty database. The owner's
// data is a plain set of files they can keep in their own repository.
//
// Amounts are decimal strings; dates are YYYY-MM-DD; times are RFC 3339 UTC.
package export

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/rprecigapuentes/luka/internal/ledger"
	"github.com/rprecigapuentes/luka/internal/money"
	"github.com/rprecigapuentes/luka/internal/store"
)

// Manifest describes an export.
type Manifest struct {
	SchemaVersion int                  `json:"schema_version"`
	ExportedAt    string               `json:"exported_at"`
	Tables        map[string]TableInfo `json:"tables"`
}

// TableInfo is one table's file and row count.
type TableInfo struct {
	File string `json:"file"`
	Rows int    `json:"rows"`
}

type accountRow struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Currency    string `json:"currency"`
	Opening     string `json:"opening"`
	OpeningDate string `json:"opening_date"`
}

type categoryRow struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	InAllowance bool   `json:"in_allowance"`
}

type transactionRow struct {
	ID             string `json:"id"`
	Date           string `json:"date"`
	Kind           string `json:"kind"`
	Description    string `json:"description"`
	CategoryID     string `json:"category_id,omitempty"`
	IdempotencyKey string `json:"idempotency_key"`
	Source         string `json:"source"`
	VoidedAt       string `json:"voided_at,omitempty"`
	VoidReason     string `json:"void_reason,omitempty"`
	CreatedAt      string `json:"created_at"`
}

type entryRow struct {
	TransactionID string `json:"transaction_id"`
	AccountID     string `json:"account_id"`
	Amount        string `json:"amount"`
	Currency      string `json:"currency"`
}

type ruleRow struct {
	Amount       string `json:"amount"`
	Currency     string `json:"currency"`
	WeekStartDay string `json:"week_start_day"`
	StartsOn     string `json:"starts_on"`
	EndsOn       string `json:"ends_on,omitempty"`
}

const timeFmt = time.RFC3339Nano

// tables in the order they are written and read back (parents first).
var tableNames = []string{"accounts", "categories", "transactions", "entries", "allowance_rules"}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o600)
}

// Export writes dir/<table>.json for every table and dir/manifest.json.
func Export(ctx context.Context, db *store.Store, dir string, now time.Time) error {
	version, err := db.SchemaVersion(ctx)
	if err != nil {
		return err
	}
	accs, err := db.Accounts(ctx)
	if err != nil {
		return err
	}
	cats, err := db.Categories(ctx)
	if err != nil {
		return err
	}
	recs, err := db.Transactions(ctx)
	if err != nil {
		return err
	}
	rules, err := db.AllowanceRules(ctx)
	if err != nil {
		return err
	}

	data := map[string]any{}
	accountRows := make([]accountRow, 0, len(accs))
	for _, a := range accs {
		accountRows = append(accountRows, accountRow{ID: a.ID, Name: a.Name, Kind: string(a.Kind),
			Currency: string(a.Currency()), Opening: a.Opening.String(), OpeningDate: a.OpeningDate.String()})
	}
	data["accounts"] = accountRows
	categoryRows := make([]categoryRow, 0, len(cats))
	for _, c := range cats {
		categoryRows = append(categoryRows, categoryRow(c))
	}
	data["categories"] = categoryRows
	txRows := make([]transactionRow, 0, len(recs))
	entryRows := []entryRow{}
	for _, r := range recs {
		row := transactionRow{ID: r.ID, Date: r.Date.String(), Kind: string(r.Kind), Description: r.Description,
			CategoryID: r.Category, IdempotencyKey: r.Key, Source: r.Source, CreatedAt: r.CreatedAt.UTC().Format(timeFmt)}
		if r.Voided() {
			row.VoidedAt, row.VoidReason = r.VoidedAt.UTC().Format(timeFmt), r.VoidReason
		}
		txRows = append(txRows, row)
		for _, e := range r.Entries {
			entryRows = append(entryRows, entryRow{TransactionID: r.ID, AccountID: e.AccountID,
				Amount: e.Amount.String(), Currency: string(e.Amount.Currency())})
		}
	}
	data["transactions"] = txRows
	data["entries"] = entryRows
	ruleRows := make([]ruleRow, 0, len(rules))
	for _, r := range rules {
		row := ruleRow{Amount: r.Amount.String(), Currency: string(r.Amount.Currency()),
			WeekStartDay: r.WeekStart.String(), StartsOn: r.StartsOn.String()}
		if !r.EndsOn.IsZero() {
			row.EndsOn = r.EndsOn.String()
		}
		ruleRows = append(ruleRows, row)
	}
	data["allowance_rules"] = ruleRows

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	m := Manifest{SchemaVersion: version, ExportedAt: now.UTC().Format(time.RFC3339), Tables: map[string]TableInfo{}}
	counts := map[string]int{"accounts": len(accountRows), "categories": len(categoryRows), "transactions": len(txRows),
		"entries": len(entryRows), "allowance_rules": len(ruleRows)}
	for _, name := range tableNames {
		file := name + ".json"
		if err := writeJSON(filepath.Join(dir, file), data[name]); err != nil {
			return err
		}
		m.Tables[name] = TableInfo{File: file, Rows: counts[name]}
	}
	return writeJSON(filepath.Join(dir, "manifest.json"), m)
}

func readTable[T any](dir string, m Manifest, name string) ([]T, error) {
	info, ok := m.Tables[name]
	if !ok {
		return nil, fmt.Errorf("export: manifest has no table %q", name)
	}
	b, err := os.ReadFile(filepath.Join(dir, filepath.Base(info.File)))
	if err != nil {
		return nil, fmt.Errorf("export: table %s: %w", name, err)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var rows []T
	if err := dec.Decode(&rows); err != nil {
		return nil, fmt.Errorf("export: table %s: %w", name, err)
	}
	if len(rows) != info.Rows {
		return nil, fmt.Errorf("export: table %s has %d rows, manifest says %d", name, len(rows), info.Rows)
	}
	return rows, nil
}

// Import reads an export from dir into db, which must hold no data yet. The
// whole export is read and checked before anything is written, so a malformed
// export leaves db untouched.
func Import(ctx context.Context, db *store.Store, dir string) error {
	b, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return fmt.Errorf("export: %w", err)
	}
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return fmt.Errorf("export: manifest: %w", err)
	}
	version, err := db.SchemaVersion(ctx)
	if err != nil {
		return err
	}
	// Older exports stay readable: later migrations only add tables the export does not carry.
	if m.SchemaVersion > version || m.SchemaVersion < 1 {
		return fmt.Errorf("export: schema version %d, this luka reads up to %d", m.SchemaVersion, version)
	}
	if empty, err := db.IsEmpty(ctx); err != nil {
		return err
	} else if !empty {
		return errors.New("export: the database already has data; import needs an empty one")
	}

	accRows, err := readTable[accountRow](dir, m, "accounts")
	if err != nil {
		return err
	}
	catRows, err := readTable[categoryRow](dir, m, "categories")
	if err != nil {
		return err
	}
	txRows, err := readTable[transactionRow](dir, m, "transactions")
	if err != nil {
		return err
	}
	entRows, err := readTable[entryRow](dir, m, "entries")
	if err != nil {
		return err
	}
	ruleRows, err := readTable[ruleRow](dir, m, "allowance_rules")
	if err != nil {
		return err
	}

	// Parse everything first.
	accounts := make([]ledger.Account, 0, len(accRows))
	for _, r := range accRows {
		cur, err := money.ParseCurrency(r.Currency)
		if err != nil {
			return fmt.Errorf("export: account %s: %w", r.ID, err)
		}
		opening, err := money.Parse(r.Opening, cur)
		if err != nil {
			return fmt.Errorf("export: account %s: %w", r.ID, err)
		}
		date, err := ledger.ParseDate(r.OpeningDate)
		if err != nil {
			return fmt.Errorf("export: account %s: %w", r.ID, err)
		}
		a, err := ledger.NewAccount(r.ID, r.Name, ledger.AccountKind(r.Kind), opening, date)
		if err != nil {
			return fmt.Errorf("export: account %s: %w", r.ID, err)
		}
		accounts = append(accounts, a)
	}
	entries := map[string][]ledger.Entry{}
	for _, r := range entRows {
		cur, err := money.ParseCurrency(r.Currency)
		if err != nil {
			return fmt.Errorf("export: entry of %s: %w", r.TransactionID, err)
		}
		amt, err := money.Parse(r.Amount, cur)
		if err != nil {
			return fmt.Errorf("export: entry of %s: %w", r.TransactionID, err)
		}
		entries[r.TransactionID] = append(entries[r.TransactionID], ledger.Entry{AccountID: r.AccountID, Amount: amt})
	}
	type parsedTx struct {
		tx        ledger.Transaction
		row       transactionRow
		createdAt time.Time
		voidedAt  time.Time
	}
	txs := make([]parsedTx, 0, len(txRows))
	for _, r := range txRows {
		date, err := ledger.ParseDate(r.Date)
		if err != nil {
			return fmt.Errorf("export: transaction %s: %w", r.ID, err)
		}
		kind := ledger.Kind(r.Kind)
		es := entries[r.ID]
		want := 1
		if kind == ledger.Transfer {
			want = 2
		}
		if (kind != ledger.Expense && kind != ledger.Income && kind != ledger.Transfer) || len(es) != want {
			return fmt.Errorf("export: transaction %s: %d entries do not fit a %q", r.ID, len(es), r.Kind)
		}
		created, err := time.Parse(timeFmt, r.CreatedAt)
		if err != nil {
			return fmt.Errorf("export: transaction %s: created_at: %w", r.ID, err)
		}
		p := parsedTx{row: r, createdAt: created, tx: ledger.Transaction{ID: r.ID, Date: date, Kind: kind,
			Category: r.CategoryID, Description: r.Description, Entries: es}}
		if r.VoidedAt != "" {
			if p.voidedAt, err = time.Parse(timeFmt, r.VoidedAt); err != nil {
				return fmt.Errorf("export: transaction %s: voided_at: %w", r.ID, err)
			}
			if r.VoidReason == "" {
				return fmt.Errorf("export: transaction %s: voided without a reason", r.ID)
			}
		}
		txs = append(txs, p)
	}
	weekdays := map[string]time.Weekday{}
	for d := time.Sunday; d <= time.Saturday; d++ {
		weekdays[d.String()] = d
	}
	rules := make([]ledger.AllowanceRule, 0, len(ruleRows))
	for _, r := range ruleRows {
		cur, err := money.ParseCurrency(r.Currency)
		if err != nil {
			return fmt.Errorf("export: allowance rule: %w", err)
		}
		amt, err := money.Parse(r.Amount, cur)
		if err != nil {
			return fmt.Errorf("export: allowance rule: %w", err)
		}
		wd, ok := weekdays[r.WeekStartDay]
		if !ok {
			return fmt.Errorf("export: allowance rule: week_start_day %q", r.WeekStartDay)
		}
		starts, err := ledger.ParseDate(r.StartsOn)
		if err != nil {
			return fmt.Errorf("export: allowance rule: %w", err)
		}
		rule, err := ledger.NewAllowanceRule(amt, wd, starts)
		if err != nil {
			return fmt.Errorf("export: allowance rule: %w", err)
		}
		rules = append(rules, rule)
	}

	for _, a := range accounts {
		if err := db.AddAccount(ctx, a); err != nil {
			return err
		}
	}
	for _, c := range catRows {
		if err := db.AddCategory(ctx, store.Category(c)); err != nil {
			return err
		}
	}
	for _, p := range txs {
		if err := db.AddTransaction(ctx, p.tx, p.row.IdempotencyKey, p.row.Source, p.createdAt); err != nil {
			return err
		}
		if !p.voidedAt.IsZero() {
			if err := db.VoidTransaction(ctx, p.tx.ID, p.row.VoidReason, p.voidedAt); err != nil {
				return err
			}
		}
	}
	for _, r := range rules {
		if err := db.AddAllowanceRule(ctx, r); err != nil {
			return err
		}
	}
	return nil
}
