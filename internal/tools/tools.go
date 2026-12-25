// Package tools is Luka's single registry of capabilities. Each tool is
// defined once, with its name, description, JSON Schema, risk level and
// handler; the MCP server (and later REST and the built-in agent) expose this
// same list, so the interfaces cannot drift apart. Tools return figures
// already computed by the service; no caller ever adds numbers itself.
package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/rprecigapuentes/luka/internal/ledger"
	"github.com/rprecigapuentes/luka/internal/service"
	"github.com/rprecigapuentes/luka/internal/store"
)

// Risk says what a tool can do to the data.
type Risk string

// Risk levels. Writes are reversible: a mistake is fixed with a void.
const (
	Read        Risk = "read"
	Write       Risk = "write"
	Destructive Risk = "destructive"
)

// ErrUnknownTool is returned for a name that is not registered or not enabled.
var ErrUnknownTool = errors.New("tools: unknown tool")

// Tool is one capability. Input is a JSON Schema (type object).
type Tool struct {
	Name        string
	Description string
	Risk        Risk
	Input       json.RawMessage
	// Output is the JSON Schema (type object) of the structured content the
	// tool returns on success (R24.5b); see outputs.go.
	Output  json.RawMessage
	handler func(ctx context.Context, args json.RawMessage, source string) (any, error)
}

// Registry holds the tools enabled for one run.
type Registry struct {
	tools []Tool
}

// New builds the registry. With allowWrite false only read tools exist: they
// are neither listed nor callable.
func New(svc *service.Service, allowWrite bool) *Registry {
	r := &Registry{}
	for _, t := range all(svc) {
		if t.Risk == Read || allowWrite {
			t.Output = outputs[t.Name]
			r.tools = append(r.tools, t)
		}
	}
	return r
}

// List returns the enabled tools in a stable order.
func (r *Registry) List() []Tool { return append([]Tool(nil), r.tools...) }

// Call runs a tool. args is the JSON object the client sent (nil means {}).
// source ("mcp", "cli", ...) is recorded on every write.
func (r *Registry) Call(ctx context.Context, name string, args json.RawMessage, source string) (any, error) {
	for _, t := range r.tools {
		if t.Name == name {
			return t.handler(ctx, args, source)
		}
	}
	return nil, fmt.Errorf("%w: %q", ErrUnknownTool, name)
}

// Error is the structured error every adapter returns for a failed call.
type Error struct {
	Code    string `json:"code"`            // invalid_input, not_found, conflict, precondition_failed, idempotency_conflict, not_configured, internal
	Field   string `json:"field,omitempty"` // the offending input field, for invalid_input
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"` // what to do next; R24.6
}

// Describe turns an error from Call into its structured form.
func Describe(err error) Error {
	var fe *service.FieldError
	switch {
	case errors.Is(err, service.ErrTooLarge) && errors.As(err, &fe):
		return Error{Code: "too_large", Field: fe.Field, Message: fe.Err.Error(),
			Hint: "Shorten the field named in `field` (names 200 characters, notes 2,000) and call again."}
	case errors.As(err, &fe):
		return Error{Code: "invalid_input", Field: fe.Field, Message: fe.Err.Error(),
			Hint: "Fix the field named in `field` and call again; amounts are decimal strings with at most two decimals and dates are YYYY-MM-DD."}
	case errors.Is(err, service.ErrPreconditionFailed):
		return Error{Code: "precondition_failed", Message: err.Error(),
			Hint: "The current state does not allow this; read the record again (for example with pending_confirmations or upcoming_payments), then retry only if it still applies."}
	case errors.Is(err, service.ErrIdempotencyConflict):
		return Error{Code: "idempotency_conflict", Message: err.Error(),
			Hint: "This idempotency_key was already used with different arguments; use a new key for a new operation, or resend the original arguments to get the first result."}
	case errors.Is(err, service.ErrNoAllowance):
		return Error{Code: "not_configured", Message: "no weekly allowance is set",
			Hint: "Call set_allowance with the amount, currency and week_start_day first."}
	case errors.Is(err, store.ErrNotFound):
		return Error{Code: "not_found", Message: err.Error(),
			Hint: "No record has that id; list the records (list_accounts, list_categories, list_transactions, upcoming_payments) to find the right id."}
	case errors.Is(err, store.ErrExists):
		return Error{Code: "conflict", Message: err.Error(),
			Hint: "That id already exists; choose another id, or use the existing record."}
	case errors.Is(err, ErrUnknownTool):
		return Error{Code: "not_found", Message: err.Error(),
			Hint: "There is no tool with that name, or it is disabled while writes are off; use a tool from the list."}
	case errors.Is(err, ledger.ErrInvalid):
		return Error{Code: "invalid_input", Message: err.Error(),
			Hint: "Check the arguments against the tool's input schema and call again."}
	}
	return Error{Code: "internal", Message: err.Error(),
		Hint: "Luka failed on its own; retry once, and if it keeps failing tell the owner."}
}

// decode reads the arguments strictly: unknown fields and wrong types are
// errors that name the field.
func decode[In any](args json.RawMessage) (In, error) {
	var in In
	if len(bytes.TrimSpace(args)) == 0 {
		args = json.RawMessage(`{}`)
	}
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.DisallowUnknownFields()
	err := dec.Decode(&in)
	if err == nil {
		if _, more := dec.Token(); !errors.Is(more, io.EOF) {
			err = errors.New("unexpected data after the arguments object")
		}
	}
	if err == nil {
		return in, nil
	}
	var ute *json.UnmarshalTypeError
	switch {
	case errors.As(err, &ute) && ute.Field != "":
		return in, &service.FieldError{Field: ute.Field, Err: fmt.Errorf("must be a JSON %s (amounts are decimal strings such as \"35000.00\")", ute.Type.Kind())}
	case strings.HasPrefix(err.Error(), "json: unknown field "):
		name := strings.Trim(strings.TrimPrefix(err.Error(), "json: unknown field "), `"`)
		return in, &service.FieldError{Field: name, Err: errors.New("unknown field")}
	}
	return in, &service.FieldError{Field: "arguments", Err: fmt.Errorf("must be a JSON object: %v", err)}
}

func handle[In any](f func(ctx context.Context, in In, source string) (any, error)) func(context.Context, json.RawMessage, string) (any, error) {
	return func(ctx context.Context, args json.RawMessage, source string) (any, error) {
		in, err := decode[In](args)
		if err != nil {
			return nil, err
		}
		return f(ctx, in, source)
	}
}

// handleWrite is handle for the bill write tools, whose service inputs carry
// a `source` field. The adapter sets it from the call; a client may not.
func handleWrite[In any](set func(*In, string), f func(ctx context.Context, in In) (any, error)) func(context.Context, json.RawMessage, string) (any, error) {
	return func(ctx context.Context, args json.RawMessage, source string) (any, error) {
		var keys map[string]json.RawMessage
		if json.Unmarshal(args, &keys) == nil {
			if _, ok := keys["source"]; ok {
				return nil, &service.FieldError{Field: "source", Err: errors.New("unknown field")}
			}
		}
		in, err := decode[In](args)
		if err != nil {
			return nil, err
		}
		set(&in, source)
		return f(ctx, in)
	}
}

type expenseArgs struct {
	Amount         string `json:"amount"`
	Account        string `json:"account"`
	Category       string `json:"category"`
	Description    string `json:"description"`
	Date           string `json:"date"`
	IdempotencyKey string `json:"idempotency_key"`
}

type incomeArgs struct {
	Amount         string `json:"amount"`
	Account        string `json:"account"`
	Description    string `json:"description"`
	Date           string `json:"date"`
	IdempotencyKey string `json:"idempotency_key"`
}

type transferArgs struct {
	Amount         string `json:"amount"`
	From           string `json:"from"`
	To             string `json:"to"`
	Description    string `json:"description"`
	Date           string `json:"date"`
	IdempotencyKey string `json:"idempotency_key"`
}

type listArgs struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Account  string `json:"account"`
	Category string `json:"category"`
	Limit    int    `json:"limit"`
}

type weekArgs struct {
	Date string `json:"date"`
}

type voidArgs struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

type noArgs struct{}

type accountArgs struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Currency    string `json:"currency"`
	Opening     string `json:"opening"`
	OpeningDate string `json:"opening_date"`
}

type categoryArgs struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	InAllowance bool   `json:"in_allowance"`
}

type allowanceArgs struct {
	Amount       string `json:"amount"`
	Currency     string `json:"currency"`
	WeekStartDay string `json:"week_start_day"`
	StartsOn     string `json:"starts_on"`
}

const (
	amountDoc = "Decimal string with at most two decimals, in the account's currency, e.g. \"35000.00\". Never a JSON number."
	dateDoc   = "YYYY-MM-DD in America/Bogota; defaults to today there."
	keyDoc    = "Unique key for this operation; retrying with the same key returns the first result instead of writing twice."
)

func schema(required []string, props string) json.RawMessage {
	// "required" is omitted when empty: MCP clients reject null there.
	req := ""
	if len(required) > 0 {
		b, _ := json.Marshal(required)
		req = fmt.Sprintf(`"required":%s,`, b)
	}
	return json.RawMessage(fmt.Sprintf(`{"type":"object","additionalProperties":false,%s"properties":{%s}}`, req, props))
}

func str(desc string) string {
	d, _ := json.Marshal(desc)
	return fmt.Sprintf(`{"type":"string","description":%s}`, d)
}

func prop(name, desc string) string { return fmt.Sprintf("%q:%s", name, str(desc)) }

func all(svc *service.Service) []Tool {
	return append(append(legacyTools(svc), billTools(svc)...), debtTools(svc)...)
}

func legacyTools(svc *service.Service) []Tool {
	return []Tool{
		{
			Name:        "create_account",
			Description: "Create an account (savings, cash, credit_card or loan) with its currency and opening balance. The opening balance is signed: money owed on a card or loan is negative. It is not income or expense. Fails with a conflict if the id exists.",
			Risk:        Write,
			Input: schema([]string{"id", "name", "kind", "currency", "opening"}, strings.Join([]string{
				prop("id", "Short unique id you choose, e.g. \"nu\"; used in every later call."), prop("name", "Display name."),
				`"kind":{"type":"string","enum":["savings","cash","credit_card","loan"],"description":"What the account is."}`,
				`"currency":{"type":"string","enum":["COP","USD","EUR"],"description":"The account's only currency."}`,
				prop("opening", "Opening balance, signed decimal string such as \"200000.00\" or \"-1500000.00\" for a debt."),
				prop("opening_date", "YYYY-MM-DD; defaults to today in America/Bogota.")}, ",")),
			handler: handle(func(ctx context.Context, in accountArgs, _ string) (any, error) {
				return svc.CreateAccount(ctx, service.AccountInput(in))
			}),
		},
		{
			Name:        "create_category",
			Description: "Create an expense category. Only categories with in_allowance true reduce the weekly allowance; rent, utilities and debt payments should be false. Fails with a conflict if the id exists.",
			Risk:        Write,
			Input: schema([]string{"id", "name"}, strings.Join([]string{
				prop("id", "Short unique id you choose, e.g. \"food\"."), prop("name", "Display name."),
				`"in_allowance":{"type":"boolean","description":"Whether expenses in this category count against the weekly allowance. Default false."}`}, ",")),
			handler: handle(func(ctx context.Context, in categoryArgs, _ string) (any, error) {
				if err := svc.CreateCategory(ctx, service.CategoryInput(in)); err != nil {
					return nil, err
				}
				return service.CategoryView(in), nil
			}),
		},
		{
			Name:        "set_allowance",
			Description: "Set the weekly spending allowance. Weeks start on week_start_day and starts_on must fall on that weekday. A new allowance ends the previous one the day before. Returns the current week.",
			Risk:        Write,
			Input: schema([]string{"amount", "currency", "week_start_day"}, strings.Join([]string{
				prop("amount", amountDoc), `"currency":{"type":"string","enum":["COP","USD","EUR"],"description":"Currency of the allowance."}`,
				`"week_start_day":{"type":"string","enum":["monday","tuesday","wednesday","thursday","friday","saturday","sunday"],"description":"First day of each week."}`,
				prop("starts_on", "First day of the first week, YYYY-MM-DD; defaults to the start of the current week.")}, ",")),
			handler: handle(func(ctx context.Context, in allowanceArgs, _ string) (any, error) {
				return svc.SetAllowance(ctx, service.AllowanceInput(in))
			}),
		},
		{
			Name:        "list_accounts",
			Description: "List every account with its id, kind, currency and opening balance. Call this to learn which account ids exist before recording a transaction. Current balances come from balances.",
			Risk:        Read,
			Input:       schema(nil, ""),
			handler: handle(func(ctx context.Context, _ noArgs, _ string) (any, error) {
				accs, err := svc.ListAccounts(ctx)
				return map[string]any{"accounts": accs}, err
			}),
		},
		{
			Name:        "list_categories",
			Description: "List every category with its id and whether it counts against the weekly allowance. Call this to learn which category ids exist before recording an expense.",
			Risk:        Read,
			Input:       schema(nil, ""),
			handler: handle(func(ctx context.Context, _ noArgs, _ string) (any, error) {
				cats, err := svc.ListCategories(ctx)
				return map[string]any{"categories": cats}, err
			}),
		},
		{
			Name:        "record_expense",
			Description: "Record money spent from an account (on a credit card it raises the debt). Returns the transaction, the account's new balance and what is left of this week's allowance.",
			Risk:        Write,
			Input: schema([]string{"amount", "account", "category", "idempotency_key"}, strings.Join([]string{
				prop("amount", amountDoc), prop("account", "Account id."), prop("category", "Category id."),
				prop("description", "What it was for."), prop("date", dateDoc), prop("idempotency_key", keyDoc)}, ",")),
			handler: handle(func(ctx context.Context, in expenseArgs, src string) (any, error) {
				return svc.RecordExpense(ctx, service.ExpenseInput{Amount: in.Amount, Account: in.Account, Category: in.Category,
					Description: in.Description, Date: in.Date, IdempotencyKey: in.IdempotencyKey, Source: src})
			}),
		},
		{
			Name:        "record_income",
			Description: "Record money received into an account. Returns the transaction and the account's new balance.",
			Risk:        Write,
			Input: schema([]string{"amount", "account", "idempotency_key"}, strings.Join([]string{
				prop("amount", amountDoc), prop("account", "Account id."),
				prop("description", "Where it came from."), prop("date", dateDoc), prop("idempotency_key", keyDoc)}, ",")),
			handler: handle(func(ctx context.Context, in incomeArgs, src string) (any, error) {
				return svc.RecordIncome(ctx, service.IncomeInput{Amount: in.Amount, Account: in.Account,
					Description: in.Description, Date: in.Date, IdempotencyKey: in.IdempotencyKey, Source: src})
			}),
		},
		{
			Name:        "transfer",
			Description: "Move money between two of the owner's own accounts, in the same currency. Paying a credit card is a transfer to the card; it is not an expense. Returns the transaction and both balances.",
			Risk:        Write,
			Input: schema([]string{"amount", "from", "to", "idempotency_key"}, strings.Join([]string{
				prop("amount", amountDoc), prop("from", "Source account id."), prop("to", "Destination account id."),
				prop("description", "Optional note."), prop("date", dateDoc), prop("idempotency_key", keyDoc)}, ",")),
			handler: handle(func(ctx context.Context, in transferArgs, src string) (any, error) {
				return svc.Transfer(ctx, service.TransferInput{Amount: in.Amount, From: in.From, To: in.To,
					Description: in.Description, Date: in.Date, IdempotencyKey: in.IdempotencyKey, Source: src})
			}),
		},
		{
			Name:        "list_transactions",
			Description: "List transactions, oldest first, voided ones marked, with income and expense totals for the whole filter. Transfers and voided rows are not in the totals. With a limit, the newest rows are returned.",
			Risk:        Read,
			Input: schema(nil, strings.Join([]string{
				prop("from", "First day, YYYY-MM-DD."), prop("to", "Last day, YYYY-MM-DD."),
				prop("account", "Only transactions touching this account id."), prop("category", "Only this category id."),
				`"limit":{"type":"integer","minimum":1,"description":"Maximum rows; the newest are kept."}`}, ",")),
			handler: handle(func(ctx context.Context, in listArgs, _ string) (any, error) {
				return svc.ListTransactions(ctx, service.ListFilter{From: in.From, To: in.To, Account: in.Account, Category: in.Category, Limit: in.Limit})
			}),
		},
		{
			Name:        "balances",
			Description: "Every account's balance plus, per currency, total assets, total debt and net worth, already computed. Debts are shown as positive numbers in the debt total.",
			Risk:        Read,
			Input:       schema(nil, ""),
			handler: handle(func(ctx context.Context, _ noArgs, _ string) (any, error) {
				return svc.Balances(ctx)
			}),
		},
		{
			Name:        "week_allowance",
			Description: "The weekly spending allowance for the week containing a date: range, allowance, what carried over from earlier weeks (negative if overspent), spent in allowance categories, and what is left.",
			Risk:        Read,
			Input:       schema(nil, prop("date", "Any day in the week, YYYY-MM-DD; defaults to today in America/Bogota.")),
			handler: handle(func(ctx context.Context, in weekArgs, _ string) (any, error) {
				return svc.WeekAllowance(ctx, in.Date)
			}),
		},
		{
			Name:        "void_transaction",
			Description: "Void a transaction: it stops counting in balances and totals but the row stays with the reason. Nothing is deleted. Returns the voided transaction and the balances it affected.",
			Risk:        Write,
			Input: schema([]string{"id", "reason"}, strings.Join([]string{
				prop("id", "Transaction id."), prop("reason", "Why it is being voided.")}, ",")),
			handler: handle(func(ctx context.Context, in voidArgs, src string) (any, error) {
				return svc.Void(ctx, service.VoidInput{ID: in.ID, Reason: in.Reason, Source: src})
			}),
		},
	}
}
