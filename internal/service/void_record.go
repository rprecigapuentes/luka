package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/rprecigapuentes/luka/internal/debt"
	"github.com/rprecigapuentes/luka/internal/money"
	"github.com/rprecigapuentes/luka/internal/store"
)

type VoidRecordInput struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Reason string `json:"reason"`

	IdempotencyKey string `json:"idempotency_key"`
	Source         string `json:"source"`
}

type VoidRecordResult struct {
	Kind                   string           `json:"kind"`
	ID                     string           `json:"id"`
	DebtID                 string           `json:"debt_id"`
	VoidedAt               string           `json:"voided_at"`
	VoidReason             string           `json:"void_reason"`
	VoidedSource           string           `json:"voided_source"`
	PrincipalTransaction   *TransactionView `json:"principal_transaction,omitempty"`
	CostTransaction        *TransactionView `json:"cost_transaction,omitempty"`
	OriginationTransaction *TransactionView `json:"origination_transaction,omitempty"`
	Progress               *DebtProgress    `json:"progress,omitempty"`
	Replayed               bool             `json:"replayed,omitempty"`
}

const opVoidRecord = "void_record"

func (s *Service) VoidRecord(ctx context.Context, in VoidRecordInput) (*VoidRecordResult, error) {
	if err := checkWrite(in.IdempotencyKey, in.Source); err != nil {
		return nil, err
	}
	if in.Kind != "debt_event" && in.Kind != "debt" {
		return nil, invalid("kind", "must be debt_event or debt; got %q", in.Kind)
	}
	if in.ID == "" {
		return nil, invalid("id", "required")
	}
	if in.Reason == "" {
		return nil, invalid("reason", "required")
	}
	hash, err := requestHash(opVoidRecord, in)
	if err != nil {
		return nil, err
	}
	resp, replayed, err := s.db.WriteObligation(ctx, in.IdempotencyKey, opVoidRecord, hash, s.now(), func(tx *store.ObligationTx) ([]byte, error) {
		res, err := s.voidRecord(tx, in)
		if err != nil {
			return nil, err
		}
		return json.Marshal(res)
	})
	if errors.Is(err, store.ErrIdempotencyMismatch) {
		return nil, fmt.Errorf("%w: key %q", ErrIdempotencyConflict, in.IdempotencyKey)
	}
	if err != nil {
		return nil, err
	}
	var res VoidRecordResult
	if err := json.Unmarshal(resp, &res); err != nil {
		return nil, err
	}
	res.Replayed = replayed
	return &res, nil
}

func (s *Service) voidRecord(tx *store.ObligationTx, in VoidRecordInput) (*VoidRecordResult, error) {
	now := s.now()
	at := now.UTC().Format(time.RFC3339)
	res := &VoidRecordResult{Kind: in.Kind, ID: in.ID, VoidedAt: at, VoidReason: in.Reason, VoidedSource: in.Source}
	voidTx := func(id string) (*TransactionView, error) {
		if id == "" {
			return nil, nil
		}
		if err := tx.VoidTransaction(id, "debt record voided: "+in.Reason, now); err != nil {
			return nil, err
		}
		rec, err := tx.Transaction(id)
		if err != nil {
			return nil, err
		}
		v := view(rec)
		return &v, nil
	}
	if in.Kind == "debt" {
		d, err := tx.DebtRow(in.ID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, invalid("id", "unknown debt %q", in.ID)
		}
		if err != nil {
			return nil, err
		}
		res.DebtID = d.ID
		if d.Voided {
			return nil, fmt.Errorf("%w: debt %s is already voided", ErrPreconditionFailed, d.ID)
		}
		n, err := tx.LiveEvents(d.ID)
		if err != nil {
			return nil, err
		}
		if n > 0 {
			return nil, fmt.Errorf("%w: debt %s has %d payments that are not voided; void them first", ErrPreconditionFailed, d.ID, n)
		}
		if err := tx.VoidDebt(d.ID, at, in.Reason, in.Source); err != nil {
			return nil, err
		}
		if d.Kind == "informal" {
			if res.OriginationTransaction, err = voidTx(d.OriginationTxID); err != nil {
				return nil, err
			}
		}
		return res, nil
	}
	e, err := tx.EventByID(in.ID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, invalid("id", "unknown debt event %q", in.ID)
	}
	if err != nil {
		return nil, err
	}
	res.DebtID = e.DebtID
	if e.Voided {
		return nil, fmt.Errorf("%w: event %s is already voided", ErrPreconditionFailed, e.ID)
	}
	latest, err := tx.LatestLiveEventSeq(e.DebtID)
	if err != nil {
		return nil, err
	}
	if e.Seq != latest {
		return nil, fmt.Errorf("%w: event %s is not the latest of its debt; void the later ones first", ErrPreconditionFailed, e.ID)
	}
	d, err := tx.DebtRow(e.DebtID)
	if err != nil {
		return nil, err
	}
	if err := tx.VoidEvent(e.ID, at, in.Reason, in.Source); err != nil {
		return nil, err
	}
	if res.PrincipalTransaction, err = voidTx(e.PrincipalTx); err != nil {
		return nil, err
	}
	if res.CostTransaction, err = voidTx(e.CostTx); err != nil {
		return nil, err
	}
	closedOn := d.ClosedOn
	if closedOn != "" && e.Principal > 0 {
		if err := tx.ReopenDebt(d.ID); err != nil {
			return nil, err
		}
		closedOn = ""
	}
	informal := d.Kind == "informal"
	cur := money.Currency(d.Currency)
	all, interestPaid, err := tx.DebtEvents(d.ID)
	if err != nil {
		return nil, err
	}
	terms := debt.Terms{Principal: d.Principal, Installments: d.Installments, FirstDue: d.FirstDueDate, DueDay: d.DueDay,
		InsuranceKind: d.InsuranceKind, InsurancePerMille: d.InsurancePerMille, Fee: d.Fee}
	if d.InsuranceFixed != nil {
		terms.InsuranceFixed = *d.InsuranceFixed
	}
	if informal {
		terms.FirstDue, terms.DueDay, terms.Installments = d.OpenedOn, 1, 1
	}
	terms.Rate, err = debt.ParseRate(d.Rate, debt.Convention(d.RateConvention))
	if err != nil {
		return nil, err
	}
	sched, err := debt.Schedule(terms)
	if err != nil {
		return nil, err
	}
	st := debt.Replay(sched, all)
	latestID := ""
	if len(all) > 0 {
		if latestID, err = tx.LatestEventID(d.ID); err != nil {
			return nil, err
		}
	}
	p := DebtProgress{RemainingPrincipal: minorStr(st.RemainingPrincipal, cur), InstallmentsPaid: st.Paid, InstallmentsRemaining: st.Remaining,
		Credit: minorStr(st.Credit, cur), InterestPaid: minorStr(interestPaid, cur), InterestToPay: minorStr(st.InterestToPay, cur),
		FeesToPay: minorStr(st.FeesToPay, cur), ClosedOn: closedOn, LatestEventID: latestID}
	if st.Next != nil && !informal {
		p.NextDueDate, p.NextDueAmount = st.Next.Due, minorStr(st.Next.Total, cur)
	}
	res.Progress = &p
	return res, nil
}
