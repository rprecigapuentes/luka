#!/usr/bin/env python3
"""Independent reference vectors for internal/debt (synthetic data only).

Uses Python's decimal at 60 digits; the Go tests never compute expected values.
Run: python3 gen.py  (rewrites rates.json and french.json next to this file).
"""
import calendar
import json
import os
from decimal import ROUND_FLOOR, ROUND_HALF_EVEN, Decimal, getcontext

getcontext().prec = 60
HERE = os.path.dirname(os.path.abspath(__file__))
Q12 = Decimal("1e-12")


def r12(x):
    return x.quantize(Q12, rounding=ROUND_HALF_EVEN)


def monthly(rate, conv):
    r = Decimal(rate) / 100
    if conv == "ea":
        return r12((1 + r) ** (Decimal(1) / 12) - 1)
    if conv == "nmv":
        return r12(r / 12)
    return r12(r)


def nmv_of(rate, conv):
    """Nominal annual rate compounded monthly, as a fraction, 12 decimals."""
    return r12(monthly(rate, conv) * 12)


def rnd(x):
    return int(x.quantize(Decimal(1), rounding=ROUND_HALF_EVEN))


def due_date(first, due_day, k):
    y, m, _ = (int(p) for p in first.split("-"))
    m0 = (m - 1) + k
    y, m = y + m0 // 12, m0 % 12 + 1
    d = min(due_day, calendar.monthrange(y, m)[1])
    return "%04d-%02d-%02d" % (y, m, d)


def schedule(c):
    P, n = c["principal"], c["installments"]
    i = monthly(c["rate"], c["convention"])
    if i == 0:
        base = P // n
        if base <= 0:
            return None
    else:
        A = rnd(P * i / (1 - (1 + i) ** (-n)))
    bal, out = P, []
    for k in range(1, n + 1):
        if i == 0:
            interest = 0
            principal = bal if k == n else base
        else:
            interest = rnd(Decimal(bal) * i)
            principal = bal if k == n else A - interest
        if principal <= 0 or principal > bal:
            return None
        ins = 0
        if c["insurance_kind"] == "fixed":
            ins = c["insurance_fixed"]
        elif c["insurance_kind"] == "per_mille_balance":
            ins = rnd(Decimal(bal) * Decimal(c["insurance_per_mille"]) / 1000)
        fee = c["fee"]
        out.append({
            "n": k, "due": due_date(c["first_due"], c["due_day"], k - 1),
            "principal": principal, "interest": interest, "insurance": ins,
            "fee": fee, "total": principal + interest + ins + fee,
            "balance": bal - principal,
        })
        bal -= principal
    return out


def case(name, principal, rate, conv, n, first="2026-01-31", day=31,
         ins_kind="none", ins_fixed=0, ins_pm="", fee=0):
    c = dict(name=name, principal=principal, rate=rate, convention=conv,
             installments=n, first_due=first, due_day=day,
             insurance_kind=ins_kind, insurance_fixed=ins_fixed,
             insurance_per_mille=ins_pm, fee=fee)
    s = schedule(c)
    if s is None:
        c["rejected"] = True
        c["schedule"] = []
    else:
        c["rejected"] = False
        c["schedule"] = s
    return c


rates = []
for rate, conv in [("28.5", "ea"), ("0", "ea"), ("12", "ea"), ("30", "ea"),
                   ("24", "nmv"), ("18.75", "nmv"), ("2", "em"), ("1.5", "em"),
                   ("0.00000001", "em"), ("500", "ea"), ("0", "em")]:
    rates.append({"rate": rate, "convention": conv,
                  "monthly": format(monthly(rate, conv), "f"),
                  "nmv": format(nmv_of(rate, conv), "f")})

french = [
    case("zero rate 100 over 3", 10000, "0", "em", 3),
    case("zero rate 1000 over 10", 100000, "0", "ea", 10),
    case("em 1 percent 100000 over 10", 10000000, "1", "em", 10),
    case("ea 28.5 percent 12 months", 5000000, "28.5", "ea", 12, "2026-01-15", 15),
    case("nmv 24 percent 24 months", 12000000, "24", "nmv", 24, "2026-03-31", 31),
    case("clamp february", 3000000, "12", "ea", 6, "2026-01-31", 31),
    case("fixed insurance and fee", 2000000, "2", "em", 6, "2026-01-10", 10,
         "fixed", 1500, "", 500),
    case("per mille insurance", 2000000, "2", "em", 6, "2026-01-10", 10,
         "per_mille_balance", 0, "1.2500"),
    case("rejected: principal 2 over 3 at zero rate", 2, "0", "em", 3),
    case("rejected: principal 3 over 5 at zero rate", 3, "0", "em", 5),
    case("long 600 installments", 100000000, "1", "em", 600, "2026-01-01", 1),
]

with open(os.path.join(HERE, "rates.json"), "w") as f:
    json.dump(rates, f, indent=1)
with open(os.path.join(HERE, "french.json"), "w") as f:
    json.dump(french, f, indent=1)
print("rates:", len(rates), "french:", len(french))
