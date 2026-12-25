// Package service holds Luka's use cases. It validates input, enforces
// idempotency, records the source of every write and is the only caller of
// storage. All money is computed by the ledger and money packages, never here.
package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
	_ "time/tzdata" // America/Bogota must resolve on machines without zoneinfo

	"github.com/rprecigapuentes/luka/internal/bills"
	"github.com/rprecigapuentes/luka/internal/ledger"
	"github.com/rprecigapuentes/luka/internal/money"
	"github.com/rprecigapuentes/luka/internal/store"
)

// Location is the zone that decides what "today" and "this week" are (R1.10).
const Location = "America/Bogota"

// FieldError reports invalid input and names the offending field.
type FieldError struct {
	Field string
	Err   error
}

func (e *FieldError) Error() string { return fmt.Sprintf("%s: %v", e.Field, e.Err) }
func (e *FieldError) Unwrap() error { return e.Err }

func invalid(field, format string, args ...any) error {
	return &FieldError{Field: field, Err: fmt.Errorf(format, args...)}
}

func field(name string, err error) error { return &FieldError{Field: name, Err: err} }

var sources = map[string]bool{"mcp": true, "cli": true, "import": true, "rest": true, "agent": true}

// Service is the application layer.
type Service struct {
	db    *store.Store
	now   func() time.Time
	newID func() string
	loc   *time.Location

	srcMu   sync.RWMutex
	sources []bills.DueSource
}

// Option configures New.
type Option func(*Service)

// WithClock replaces the clock (tests).
func WithClock(now func() time.Time) Option { return func(s *Service) { s.now = now } }

// WithIDs replaces the id generator (tests).
func WithIDs(f func() string) Option { return func(s *Service) { s.newID = f } }

// New builds a service over db.
func New(db *store.Store, opts ...Option) *Service {
	loc, err := time.LoadLocation(Location)
	if err != nil {
		panic(err) // unreachable: time/tzdata is embedded
	}
	s := &Service{db: db, now: time.Now, newID: randomID, loc: loc}
	for _, o := range opts {
		o(s)
	}
	s.RegisterDueSource(&debtsSource{svc: s})
	return s
}

func randomID() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// Today is the calendar day in Bogotá.
func (s *Service) Today() ledger.Date { return ledger.DateOf(s.now().In(s.loc)) }

// Views returned to adapters: every amount is a decimal string.

// AccountView is an account as adapters see it.
type AccountView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Currency    string `json:"currency"`
	Opening     string `json:"opening"`
	OpeningDate string `json:"opening_date"`
}

// EntryView is one movement of a transaction.
type EntryView struct {
	Account string `json:"account"`
	Amount  string `json:"amount"`
}

// TransactionView is a stored transaction as adapters see it.
type TransactionView struct {
	ID          string      `json:"id"`
	Date        string      `json:"date"`
	Kind        string      `json:"kind"`
	Amount      string      `json:"amount"`
	Currency    string      `json:"currency"`
	Category    string      `json:"category,omitempty"`
	Description string      `json:"description,omitempty"`
	Entries     []EntryView `json:"entries"`
	Source      string      `json:"source"`
	VoidedAt    string      `json:"voided_at,omitempty"`
	VoidReason  string      `json:"void_reason,omitempty"`
}

func view(r store.Record) TransactionView {
	v := TransactionView{
		ID: r.ID, Date: r.Date.String(), Kind: string(r.Kind),
		Amount: r.Amount().String(), Currency: string(r.Amount().Currency()),
		Category: r.Category, Description: r.Description, Source: r.Source,
		VoidReason: r.VoidReason,
	}
	if r.Voided() {
		v.VoidedAt = r.VoidedAt.UTC().Format(time.RFC3339)
	}
	for _, e := range r.Entries {
		v.Entries = append(v.Entries, EntryView{Account: e.AccountID, Amount: e.Amount.String()})
	}
	return v
}

// WriteResult is what every write returns.
type WriteResult struct {
	Transaction TransactionView   `json:"transaction"`
	Balances    map[string]string `json:"balances"` // account id -> balance after the write
	Replayed    bool              `json:"replayed,omitempty"`
	// AllowanceLeft is what remains of the week's allowance, when one is set.
	AllowanceLeft string `json:"allowance_left,omitempty"`
}

func (s *Service) account(ctx context.Context, fieldName, id string) (ledger.Account, error) {
	if id == "" {
		return ledger.Account{}, invalid(fieldName, "required")
	}
	a, err := s.db.Account(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return ledger.Account{}, invalid(fieldName, "unknown account %q", id)
	}
	if err == nil && (a.Kind == ledger.Receivable || a.Kind == ledger.Payable) {
		return ledger.Account{}, invalid(fieldName, "account %q is system-managed; informal debts move its money", id)
	}
	return a, err
}

func checkWrite(key, source string) error {
	if key == "" {
		return invalid("idempotency_key", "required")
	}
	return checkSource(source)
}

func checkSource(source string) error {
	if !sources[source] {
		return invalid("source", "must be one of mcp, cli, import, rest, agent; got %q", source)
	}
	return nil
}

func (s *Service) date(fieldName, v string) (ledger.Date, error) {
	if v == "" {
		return s.Today(), nil
	}
	d, err := ledger.ParseDate(v)
	if err != nil {
		return ledger.Date{}, invalid(fieldName, "want YYYY-MM-DD, got %q", v)
	}
	return d, nil
}

func amount(fieldName, v string, c money.Currency) (money.Amount, error) {
	a, err := money.ParsePositive(v, c)
	if err != nil {
		return money.Amount{}, field(fieldName, err)
	}
	return a, nil
}

// replay returns the transaction already stored under key, if any.
func (s *Service) replay(ctx context.Context, key string) (*WriteResult, error) {
	rec, err := s.db.TransactionByKey(ctx, key)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	res, err := s.result(ctx, rec)
	if err != nil {
		return nil, err
	}
	res.Replayed = true
	return res, nil
}

func (s *Service) result(ctx context.Context, rec store.Record) (*WriteResult, error) {
	bal, err := s.balancesOf(ctx, rec.Entries)
	if err != nil {
		return nil, err
	}
	res := &WriteResult{Transaction: view(rec), Balances: bal}
	if rec.Kind == ledger.Expense {
		w, err := s.weekAt(ctx, rec.Date)
		switch {
		case err == nil:
			res.AllowanceLeft = w.Left
		case errors.Is(err, ErrNoAllowance), isField(err):
			// no allowance covers this date: nothing to report
		default:
			return nil, err
		}
	}
	return res, nil
}

func isField(err error) bool {
	var fe *FieldError
	return errors.As(err, &fe)
}

func (s *Service) balancesOf(ctx context.Context, entries []ledger.Entry) (map[string]string, error) {
	txs, err := s.ledgerTxs(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, e := range entries {
		a, err := s.db.Account(ctx, e.AccountID)
		if err != nil {
			return nil, err
		}
		b, err := ledger.Balance(a, txs)
		if err != nil {
			return nil, err
		}
		out[a.ID] = b.String()
	}
	return out, nil
}

func (s *Service) ledgerTxs(ctx context.Context) ([]ledger.Transaction, error) {
	recs, err := s.db.Transactions(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ledger.Transaction, len(recs))
	for i, r := range recs {
		out[i] = r.Transaction
	}
	return out, nil
}

// commit stores tx unless its key was already used, in which case it returns the stored one.
func (s *Service) commit(ctx context.Context, tx ledger.Transaction, key, source string) (*WriteResult, error) {
	err := s.db.AddTransaction(ctx, tx, key, source, s.now())
	if errors.Is(err, store.ErrExists) {
		if res, rerr := s.replay(ctx, key); rerr == nil && res != nil {
			return res, nil // lost a race with the same key
		}
		return nil, err
	}
	if err != nil {
		return nil, err
	}
	rec, err := s.db.Transaction(ctx, tx.ID)
	if err != nil {
		return nil, err
	}
	return s.result(ctx, rec)
}

// AccountInput creates an account. Opening is signed: debts are negative.
type AccountInput struct {
	ID, Name, Kind, Currency, Opening, OpeningDate string
}

// CreateAccount validates and stores an account.
func (s *Service) CreateAccount(ctx context.Context, in AccountInput) (AccountView, error) {
	if in.ID == "" {
		return AccountView{}, invalid("id", "required")
	}
	if in.Name == "" {
		return AccountView{}, invalid("name", "required")
	}
	cur, err := money.ParseCurrency(in.Currency)
	if err != nil {
		return AccountView{}, field("currency", err)
	}
	opening, err := money.Parse(in.Opening, cur)
	if err != nil {
		return AccountView{}, field("opening", err)
	}
	date, err := s.date("opening_date", in.OpeningDate)
	if err != nil {
		return AccountView{}, err
	}
	if k := ledger.AccountKind(in.Kind); k == ledger.Receivable || k == ledger.Payable {
		return AccountView{}, invalid("kind", "%q is a system-managed kind", in.Kind)
	}
	acc, err := ledger.NewAccount(in.ID, in.Name, ledger.AccountKind(in.Kind), opening, date)
	if err != nil {
		return AccountView{}, field("kind", err)
	}
	if err := s.db.AddAccount(ctx, acc); err != nil {
		return AccountView{}, err
	}
	return AccountView{ID: acc.ID, Name: acc.Name, Kind: in.Kind, Currency: in.Currency,
		Opening: opening.String(), OpeningDate: date.String()}, nil
}

// CategoryInput creates a category.
type CategoryInput struct {
	ID, Name    string
	InAllowance bool
}

// CreateCategory stores a category.
func (s *Service) CreateCategory(ctx context.Context, in CategoryInput) error {
	if in.ID == "" {
		return invalid("id", "required")
	}
	if in.Name == "" {
		return invalid("name", "required")
	}
	return s.db.AddCategory(ctx, store.Category{ID: in.ID, Name: in.Name, InAllowance: in.InAllowance})
}

// ExpenseInput records money spent.
type ExpenseInput struct {
	Amount, Account, Category, Description, Date, IdempotencyKey, Source string
}

// RecordExpense validates and stores an expense.
func (s *Service) RecordExpense(ctx context.Context, in ExpenseInput) (*WriteResult, error) {
	if err := checkWrite(in.IdempotencyKey, in.Source); err != nil {
		return nil, err
	}
	acc, err := s.account(ctx, "account", in.Account)
	if err != nil {
		return nil, err
	}
	amt, err := amount("amount", in.Amount, acc.Currency())
	if err != nil {
		return nil, err
	}
	if in.Category == "" {
		return nil, invalid("category", "required")
	}
	cats, err := s.db.Categories(ctx)
	if err != nil {
		return nil, err
	}
	if !hasCategory(cats, in.Category) {
		return nil, invalid("category", "unknown category %q", in.Category)
	}
	date, err := s.date("date", in.Date)
	if err != nil {
		return nil, err
	}
	if res, err := s.replay(ctx, in.IdempotencyKey); res != nil || err != nil {
		return res, err
	}
	tx, err := ledger.NewExpense(s.newID(), date, acc, amt, in.Category, in.Description)
	if err != nil {
		return nil, err
	}
	return s.commit(ctx, tx, in.IdempotencyKey, in.Source)
}

func hasCategory(cats []store.Category, id string) bool {
	for _, c := range cats {
		if c.ID == id {
			return true
		}
	}
	return false
}

// IncomeInput records money received.
type IncomeInput struct {
	Amount, Account, Description, Date, IdempotencyKey, Source string
}

// RecordIncome validates and stores income.
func (s *Service) RecordIncome(ctx context.Context, in IncomeInput) (*WriteResult, error) {
	if err := checkWrite(in.IdempotencyKey, in.Source); err != nil {
		return nil, err
	}
	acc, err := s.account(ctx, "account", in.Account)
	if err != nil {
		return nil, err
	}
	amt, err := amount("amount", in.Amount, acc.Currency())
	if err != nil {
		return nil, err
	}
	date, err := s.date("date", in.Date)
	if err != nil {
		return nil, err
	}
	if res, err := s.replay(ctx, in.IdempotencyKey); res != nil || err != nil {
		return res, err
	}
	tx, err := ledger.NewIncome(s.newID(), date, acc, amt, in.Description)
	if err != nil {
		return nil, err
	}
	return s.commit(ctx, tx, in.IdempotencyKey, in.Source)
}

// TransferInput moves money between two own accounts (paying a card included).
type TransferInput struct {
	Amount, From, To, Description, Date, IdempotencyKey, Source string
}

// Transfer validates and stores a transfer.
func (s *Service) Transfer(ctx context.Context, in TransferInput) (*WriteResult, error) {
	if err := checkWrite(in.IdempotencyKey, in.Source); err != nil {
		return nil, err
	}
	from, err := s.account(ctx, "from", in.From)
	if err != nil {
		return nil, err
	}
	to, err := s.account(ctx, "to", in.To)
	if err != nil {
		return nil, err
	}
	if from.ID == to.ID {
		return nil, field("to", ledger.ErrSameAccount)
	}
	if from.Currency() != to.Currency() {
		return nil, invalid("to", "account %s is in %s, source account in %s", to.ID, to.Currency(), from.Currency())
	}
	amt, err := amount("amount", in.Amount, from.Currency())
	if err != nil {
		return nil, err
	}
	date, err := s.date("date", in.Date)
	if err != nil {
		return nil, err
	}
	if res, err := s.replay(ctx, in.IdempotencyKey); res != nil || err != nil {
		return res, err
	}
	tx, err := ledger.NewTransfer(s.newID(), date, from, to, amt, in.Description)
	if err != nil {
		return nil, err
	}
	return s.commit(ctx, tx, in.IdempotencyKey, in.Source)
}

// VoidInput voids a transaction.
type VoidInput struct{ ID, Reason, Source string }

// Void marks a transaction voided; it stops counting but the row stays.
func (s *Service) Void(ctx context.Context, in VoidInput) (*WriteResult, error) {
	if err := checkSource(in.Source); err != nil {
		return nil, err
	}
	if in.ID == "" {
		return nil, invalid("id", "required")
	}
	if in.Reason == "" {
		return nil, invalid("reason", "required")
	}
	err := s.db.VoidTransaction(ctx, in.ID, in.Reason, s.now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, invalid("id", "unknown transaction %q", in.ID)
	case errors.Is(err, ledger.ErrAlreadyVoided):
		return nil, field("id", err)
	case errors.Is(err, store.ErrLinkedToPayment):
		return nil, fmt.Errorf("%w: transaction %s is linked to a payment of an obligation; use void_obligation_payment to void the payment first",
			ErrPreconditionFailed, in.ID)
	case errors.Is(err, store.ErrLinkedToDebtEvent):
		return nil, fmt.Errorf("%w: transaction %s belongs to a debt payment; use void_record (kind debt_event) to void the payment", ErrPreconditionFailed, in.ID)
	case errors.Is(err, store.ErrLinkedToDebtOrigin):
		return nil, fmt.Errorf("%w: transaction %s is the origination transfer of an informal debt; use void_record (kind debt) to void the debt", ErrPreconditionFailed, in.ID)
	case errors.Is(err, store.ErrLinkedToPlanPurchase):
		return nil, fmt.Errorf("%w: transaction %s is the purchase of a card plan; void the plan first with void_record (kind debt)", ErrPreconditionFailed, in.ID)
	case err != nil:
		return nil, err
	}
	rec, err := s.db.Transaction(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	return s.result(ctx, rec)
}

// ListFilter narrows ListTransactions. Dates are YYYY-MM-DD, inclusive.
type ListFilter struct {
	From, To, Account, Category string
	Limit                       int
}

// TotalView is income and expense in one currency.
type TotalView struct {
	Income  string `json:"income"`
	Expense string `json:"expense"`
}

// ListResult is a page of transactions with totals over the whole filter.
type ListResult struct {
	Transactions []TransactionView    `json:"transactions"`
	Totals       map[string]TotalView `json:"totals"`
}

var (
	minDate = mustDate("0001-01-01")
	maxDate = mustDate("9999-12-31")
)

func mustDate(s string) ledger.Date {
	d, err := ledger.ParseDate(s)
	if err != nil {
		panic(err)
	}
	return d
}

// ListTransactions returns matching transactions oldest first (voided ones
// included, marked) and totals for the full filter. With a limit it keeps the
// newest rows.
func (s *Service) ListTransactions(ctx context.Context, f ListFilter) (*ListResult, error) {
	from, to := minDate, maxDate
	var err error
	if f.From != "" {
		if from, err = ledger.ParseDate(f.From); err != nil {
			return nil, invalid("from", "want YYYY-MM-DD, got %q", f.From)
		}
	}
	if f.To != "" {
		if to, err = ledger.ParseDate(f.To); err != nil {
			return nil, invalid("to", "want YYYY-MM-DD, got %q", f.To)
		}
	}
	if f.Limit < 0 {
		return nil, invalid("limit", "must not be negative")
	}
	recs, err := s.db.Transactions(ctx)
	if err != nil {
		return nil, err
	}
	var kept []store.Record
	var txs []ledger.Transaction
	for _, r := range recs {
		if r.Date.Before(from) || r.Date.After(to) {
			continue
		}
		if f.Category != "" && r.Category != f.Category {
			continue
		}
		if f.Account != "" && !touches(r, f.Account) {
			continue
		}
		kept = append(kept, r)
		txs = append(txs, r.Transaction)
	}
	tot, err := ledger.Totals(txs, from, to)
	if err != nil {
		return nil, err
	}
	if f.Limit > 0 && len(kept) > f.Limit {
		kept = kept[len(kept)-f.Limit:]
	}
	res := &ListResult{Transactions: []TransactionView{}, Totals: map[string]TotalView{}}
	for _, r := range kept {
		res.Transactions = append(res.Transactions, view(r))
	}
	for c, t := range tot {
		res.Totals[string(c)] = TotalView{Income: t.Income.String(), Expense: t.Expense.String()}
	}
	return res, nil
}

func touches(r store.Record, account string) bool {
	for _, e := range r.Entries {
		if e.AccountID == account {
			return true
		}
	}
	return false
}

// AccountBalance is one account with its computed balance.
type AccountBalance struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Currency string `json:"currency"`
	Balance  string `json:"balance"`
}

// SummaryView is assets, debt and net worth in one currency.
type SummaryView struct {
	Assets   string `json:"assets"`
	Debt     string `json:"debt"`
	NetWorth string `json:"net_worth"`
}

// BalancesResult is every balance plus totals, already computed.
type BalancesResult struct {
	Accounts []AccountBalance       `json:"accounts"`
	Totals   map[string]SummaryView `json:"totals"`
}

// Balances computes each account's balance, total debt and net worth by currency.
func (s *Service) Balances(ctx context.Context) (*BalancesResult, error) {
	accs, err := s.db.Accounts(ctx)
	if err != nil {
		return nil, err
	}
	txs, err := s.ledgerTxs(ctx)
	if err != nil {
		return nil, err
	}
	res := &BalancesResult{Accounts: []AccountBalance{}, Totals: map[string]SummaryView{}}
	for _, a := range accs {
		b, err := ledger.Balance(a, txs)
		if err != nil {
			return nil, err
		}
		res.Accounts = append(res.Accounts, AccountBalance{ID: a.ID, Name: a.Name, Kind: string(a.Kind),
			Currency: string(a.Currency()), Balance: b.String()})
	}
	sum, err := ledger.NetWorth(accs, txs)
	if err != nil {
		return nil, err
	}
	curs := make([]string, 0, len(sum))
	for c := range sum {
		curs = append(curs, string(c))
	}
	sort.Strings(curs)
	for _, c := range curs {
		x := sum[money.Currency(c)]
		res.Totals[c] = SummaryView{Assets: x.Assets.String(), Debt: x.Debt.String(), NetWorth: x.NetWorth.String()}
	}
	return res, nil
}

// CategoryView is a category as adapters see it.
type CategoryView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	InAllowance bool   `json:"in_allowance"`
}

// ListAccounts returns every account in creation order, so a caller knows
// which ids exist before it records anything.
func (s *Service) ListAccounts(ctx context.Context) ([]AccountView, error) {
	accs, err := s.db.Accounts(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]AccountView, 0, len(accs))
	for _, a := range accs {
		out = append(out, AccountView{ID: a.ID, Name: a.Name, Kind: string(a.Kind), Currency: string(a.Currency()),
			Opening: a.Opening.String(), OpeningDate: a.OpeningDate.String()})
	}
	return out, nil
}

// ListCategories returns every category in creation order.
func (s *Service) ListCategories(ctx context.Context) ([]CategoryView, error) {
	cats, err := s.db.Categories(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]CategoryView, 0, len(cats))
	for _, c := range cats {
		out = append(out, CategoryView(c))
	}
	return out, nil
}
