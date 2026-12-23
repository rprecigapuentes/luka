# 0006. Investment model

Status: accepted with the debts-investments spec (auditor PASS pending); evidence: benchmark section 5.2.

## Context
The owner wants every investment tracked: crypto, stocks and ETFs, bonds, CDTs, savings and funds,
and private ones (a business a friend recommended), with cost basis, returns, valuations and where
each came from. Only Wealthfolio models lots, disposals and manual quotes; nobody records who
recommended an investment.

## Decision
- `assets` with a class, currency, quote source and provenance (`source`, `recommended_by`, `url`,
  `notes`); `instrument_terms` for CDTs, bonds, savings and private loans (rate and convention, term,
  maturity, payment frequency, withholding rate as data).
- `investment_activities` (buy, sell, deposit, withdrawal, dividend, interest, coupon, fee, tax, split,
  transfer_in, transfer_out) with the FX rate on every row; `lots` and `lot_disposals` as first-class rows
  (FIFO default, specific lot on request); `prices` by asset and day with a source, manual
  valuations being prices with source `manual`; `asset_documents` store path, hash and note only.
- Quantities are exact decimals (18 fractional digits) and prices exact decimals (8), both as text and
  `math/big`; a position's value is quantity times price rounded half-even to minor units.
- Returns: XIRR and TWR are **rates, not money**; they are computed in float64 with a deterministic
  solver and reported as decimal strings of 6 digits. No money value is ever derived from a float.
- Investment accounts are ledger accounts of a new kind `investment` whose balance is net money
  contributed; market value comes from `portfolio` and `balances` is unchanged.

## Alternatives
- Position-only tracking without lots (Ghostfolio). Rejected: cannot answer cost of what was sold.
- Automatic price feeds or broker connections. Rejected: keyed or paid services; manual prices first.
- Fold the market value into `balances.net_worth`. Deferred: owner decision, default is a separate figure.

## Consequences
Largest migration so far (0005 rebuilds `accounts` to widen the kind check); new packages
`internal/decimal` and `internal/invest`.
