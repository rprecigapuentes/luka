package bills

import "context"

// Item is one payment or expected receipt that falls due, as an external due
// source (for example the debts phase) reports it. Dates are YYYY-MM-DD and
// Amount is in minor units of Currency. A source reports every item due in
// the requested window, paid or not (R30.6, R30.6f).
type Item struct {
	// ID identifies the item inside its source; it is the tie-break after name and source.
	ID    string
	Name  string
	Payee string
	// Due is the due date, YYYY-MM-DD.
	Due string
	// Amount is the expected amount in minor units, above zero.
	Amount   int64
	Currency string
	// Direction is "outflow" (what debts report) or "inflow".
	Direction string
	// Source names the source ("debts"); the views show it as the item's source.
	Source string
	// LateFee is the fee for paying late in minor units, nil when none.
	LateFee *int64
	// AutoDebit is false unless the source knows the bank charges the item by itself.
	AutoDebit bool
	// Paid marks an item already settled; upcoming_payments and
	// pending_confirmations drop it, commitments_summary counts it.
	Paid bool
	// ConfirmWith names the tool that records this item (for example
	// "record_debt_payment"); pending_confirmations returns it as confirm_with.
	ConfirmWith string
	// Question is the plain question to ask the owner about this item.
	Question string
}

// DueSource returns every item due in [from, to] inclusive, each marked paid
// or unpaid, including paid items of closed, non-voided debts and excluding
// items of voided ones (R30.6, R30.6f). It must not be asked to copy its data
// into the obligation tables (R30.6e).
type DueSource interface {
	Due(ctx context.Context, from, to string) ([]Item, error)
}

// Named is an optional interface of a DueSource: the name a warning uses when
// the source fails (R30.6b). Without it the views fall back to the Go type name.
type Named interface {
	SourceName() string
}
