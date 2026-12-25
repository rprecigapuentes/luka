// Package ledger is Luka's pure domain: accounts, transactions, balances and
// totals. It knows nothing about storage, HTTP, MCP or models.
//
// Balances follow the owner's point of view: money held is positive, money
// owed (credit cards, loans) is negative. An expense lowers its account's
// balance, income raises it, and a transfer moves money between two own
// accounts without counting as income or expense. Paying a card is a transfer
// from a savings account to the card.
package ledger

import (
	"errors"
	"fmt"
	"time"

	"github.com/rprecigapuentes/luka/internal/money"
)

// Errors returned by this package, matched with errors.Is.
var (
	ErrInvalid       = errors.New("ledger: invalid input")
	ErrSameAccount   = errors.New("ledger: transfer needs two different accounts")
	ErrAlreadyVoided = errors.New("ledger: transaction already voided")
)

// Date is a calendar day without time or zone.
type Date struct{ t time.Time }

// ParseDate reads "YYYY-MM-DD".
func ParseDate(s string) (Date, error) {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return Date{}, fmt.Errorf("%w: date %q", ErrInvalid, s)
	}
	return Date{t}, nil
}

// DateOf returns the calendar day of t in t's own location.
func DateOf(t time.Time) Date {
	return Date{time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)}
}

func (d Date) String() string        { return d.t.Format(time.DateOnly) }
func (d Date) Before(o Date) bool    { return d.t.Before(o.t) }
func (d Date) After(o Date) bool     { return d.t.After(o.t) }
func (d Date) IsZero() bool          { return d.t.IsZero() }
func (d Date) AddDays(n int) Date    { return Date{d.t.AddDate(0, 0, n)} }
func (d Date) Weekday() time.Weekday { return d.t.Weekday() }

// AccountKind says what an account is.
type AccountKind string

// Account kinds of the MVP.
const (
	Savings    AccountKind = "savings"
	Cash       AccountKind = "cash"
	CreditCard AccountKind = "credit_card"
	Loan       AccountKind = "loan"

	// Receivable and Payable are system-managed kinds for informal debts.
	// Stub for the DB-T3 tests: valid() does not accept them yet.
	Receivable AccountKind = "receivable"
	Payable    AccountKind = "payable"
)

func (k AccountKind) valid() bool {
	return k == Savings || k == Cash || k == CreditCard || k == Loan || k == Receivable || k == Payable
}

// Account holds money or debt in one currency.
type Account struct {
	ID          string
	Name        string
	Kind        AccountKind
	Opening     money.Amount // signed; debts are negative
	OpeningDate Date
}

// Currency is the account's currency, taken from its opening balance.
func (a Account) Currency() money.Currency { return a.Opening.Currency() }

// NewAccount validates and builds an account. The opening balance is not
// income or expense (R1.8).
func NewAccount(id, name string, kind AccountKind, opening money.Amount, openingDate Date) (Account, error) {
	if id == "" || name == "" {
		return Account{}, fmt.Errorf("%w: account id and name are required", ErrInvalid)
	}
	if !kind.valid() {
		return Account{}, fmt.Errorf("%w: account kind %q", ErrInvalid, kind)
	}
	if _, err := money.ParseCurrency(string(opening.Currency())); err != nil {
		return Account{}, err
	}
	if openingDate.IsZero() {
		return Account{}, fmt.Errorf("%w: opening date is required", ErrInvalid)
	}
	return Account{ID: id, Name: name, Kind: kind, Opening: opening, OpeningDate: openingDate}, nil
}

// Kind of transaction.
type Kind string

// Transaction kinds.
const (
	Expense  Kind = "expense"
	Income   Kind = "income"
	Transfer Kind = "transfer"
)

// Entry is one signed movement on one account.
type Entry struct {
	AccountID string
	Amount    money.Amount
}

// Transaction is an immutable record. Corrections are voids, never deletes.
type Transaction struct {
	ID          string
	Date        Date
	Kind        Kind
	Category    string // expenses only
	Description string
	Entries     []Entry
	VoidedAt    time.Time
	VoidReason  string
}

// Voided reports whether the transaction was voided.
func (t Transaction) Voided() bool { return !t.VoidedAt.IsZero() }

// Amount is the transaction's positive size.
func (t Transaction) Amount() money.Amount {
	a := t.Entries[0].Amount
	if a.IsNegative() {
		return a.Neg()
	}
	return a
}

// Void returns a copy marked as voided; the original value is unchanged.
func (t Transaction) Void(reason string, at time.Time) (Transaction, error) {
	if t.Voided() {
		return Transaction{}, fmt.Errorf("%w: %s", ErrAlreadyVoided, t.ID)
	}
	if reason == "" || at.IsZero() {
		return Transaction{}, fmt.Errorf("%w: void needs a reason and a time", ErrInvalid)
	}
	v := t
	v.Entries = append([]Entry(nil), t.Entries...)
	v.VoidedAt, v.VoidReason = at, reason
	return v, nil
}

func check(id string, date Date, acc Account, amount money.Amount) error {
	if id == "" || date.IsZero() {
		return fmt.Errorf("%w: transaction id and date are required", ErrInvalid)
	}
	if amount.Currency() != acc.Currency() {
		return fmt.Errorf("%w: amount in %s, account %s in %s", money.ErrCurrencyMismatch, amount.Currency(), acc.ID, acc.Currency())
	}
	if !amount.IsPositive() {
		return fmt.Errorf("%w: %s", money.ErrNotPositive, amount)
	}
	return nil
}

// NewExpense records money spent from acc. On a credit card it increases the debt.
func NewExpense(id string, date Date, acc Account, amount money.Amount, category, description string) (Transaction, error) {
	if err := check(id, date, acc, amount); err != nil {
		return Transaction{}, err
	}
	if category == "" {
		return Transaction{}, fmt.Errorf("%w: expense category is required", ErrInvalid)
	}
	return Transaction{ID: id, Date: date, Kind: Expense, Category: category, Description: description,
		Entries: []Entry{{AccountID: acc.ID, Amount: amount.Neg()}}}, nil
}

// NewIncome records money received into acc.
func NewIncome(id string, date Date, acc Account, amount money.Amount, description string) (Transaction, error) {
	if err := check(id, date, acc, amount); err != nil {
		return Transaction{}, err
	}
	return Transaction{ID: id, Date: date, Kind: Income, Description: description,
		Entries: []Entry{{AccountID: acc.ID, Amount: amount}}}, nil
}

// NewTransfer moves money between two own accounts in the same currency.
func NewTransfer(id string, date Date, from, to Account, amount money.Amount, description string) (Transaction, error) {
	if from.ID == to.ID {
		return Transaction{}, ErrSameAccount
	}
	if err := check(id, date, from, amount); err != nil {
		return Transaction{}, err
	}
	if err := check(id, date, to, amount); err != nil {
		return Transaction{}, err
	}
	return Transaction{ID: id, Date: date, Kind: Transfer, Description: description,
		Entries: []Entry{{AccountID: from.ID, Amount: amount.Neg()}, {AccountID: to.ID, Amount: amount}}}, nil
}

// Balance is the opening balance plus every non-voided entry on acc.
func Balance(acc Account, txs []Transaction) (money.Amount, error) {
	b := acc.Opening
	for _, t := range txs {
		if t.Voided() {
			continue
		}
		for _, e := range t.Entries {
			if e.AccountID != acc.ID {
				continue
			}
			var err error
			if b, err = b.Add(e.Amount); err != nil {
				return money.Amount{}, fmt.Errorf("account %s, transaction %s: %w", acc.ID, t.ID, err)
			}
		}
	}
	return b, nil
}

// Total is income and expense in one currency.
type Total struct {
	Income  money.Amount
	Expense money.Amount
}

// Totals sums income and expenses dated from..to inclusive, by currency.
// Transfers and voided transactions do not count. Currencies with no income or
// expense are absent.
func Totals(txs []Transaction, from, to Date) (map[money.Currency]Total, error) {
	out := map[money.Currency]Total{}
	for _, t := range txs {
		if t.Voided() || t.Kind == Transfer || t.Date.Before(from) || t.Date.After(to) {
			continue
		}
		a := t.Amount()
		c := a.Currency()
		tot, ok := out[c]
		if !ok {
			tot = Total{Income: money.Zero(c), Expense: money.Zero(c)}
		}
		var err error
		switch t.Kind {
		case Income:
			tot.Income, err = tot.Income.Add(a)
		case Expense:
			tot.Expense, err = tot.Expense.Add(a)
		}
		if err != nil {
			return nil, fmt.Errorf("transaction %s: %w", t.ID, err)
		}
		out[c] = tot
	}
	return out, nil
}

// Summary is assets, debt and net worth in one currency.
type Summary struct {
	Assets   money.Amount // sum of positive balances
	Debt     money.Amount // sum of negative balances, as a positive number
	NetWorth money.Amount // Assets - Debt
}

// NetWorth summarizes every account by currency.
func NetWorth(accounts []Account, txs []Transaction) (map[money.Currency]Summary, error) {
	out := map[money.Currency]Summary{}
	for _, a := range accounts {
		b, err := Balance(a, txs)
		if err != nil {
			return nil, err
		}
		c := a.Currency()
		s, ok := out[c]
		if !ok {
			s = Summary{Assets: money.Zero(c), Debt: money.Zero(c), NetWorth: money.Zero(c)}
		}
		if b.IsNegative() {
			if s.Debt, err = s.Debt.Add(b.Neg()); err != nil {
				return nil, err
			}
		} else if s.Assets, err = s.Assets.Add(b); err != nil {
			return nil, err
		}
		if s.NetWorth, err = s.NetWorth.Add(b); err != nil {
			return nil, err
		}
		out[c] = s
	}
	return out, nil
}
