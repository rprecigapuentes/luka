#!/usr/bin/env python3
"""Independent vector generator for internal/bills (R27).

Expected values come from a day-by-day definition: every day D of the window is
tested on its own ("is D the shifted date of some nominal due date?"). No
iteration of occurrences, no month arithmetic shared with the Go code.
Run: python3 gen.py  -> occurrences.json
"""
import calendar
import datetime as dt
import json
import os

D = dt.date.fromisoformat


def last_day(y, m):
    return calendar.monthrange(y, m)[1]


def go_weekday(d):  # 0=Sunday .. 6=Saturday
    return (d.weekday() + 1) % 7


def shift(d, rule):
    wk = d.weekday()  # Mon=0 .. Sat=5, Sun=6
    if rule == "previous":
        return d - dt.timedelta(days=1 if wk == 5 else 2) if wk >= 5 else d
    if rule == "next":
        return d + dt.timedelta(days=2 if wk == 5 else 1) if wk >= 5 else d
    return d


def is_nominal(n, r):
    s = D(r["starts_on"])
    f = r["frequency"]
    k = r["interval"]
    if f == "monthly":
        months = (n.year - s.year) * 12 + (n.month - s.month)
        return (months >= 0 and months % k == 0
                and n.day == min(r["due_day"], last_day(n.year, n.month)))
    if f == "yearly":
        years = n.year - s.year
        return (years >= 0 and years % k == 0 and n.month == r["due_month"]
                and n.day == min(r["due_day"], last_day(n.year, n.month)))
    if f == "weekly":
        first = s
        while go_weekday(first) != r["due_weekday"]:
            first += dt.timedelta(days=1)
        diff = (n - first).days
        return diff >= 0 and diff % (7 * k) == 0
    raise ValueError(f)


def is_occurrence(day, r):
    if r["one_off"]:
        return day == D(r["due_on"])
    s = D(r["starts_on"])
    if day < s:
        return False
    if r["ends_on"] and day > D(r["ends_on"]):
        return False
    for off in range(-3, 4):  # a shift moves a date by at most 2 days
        n = day + dt.timedelta(days=off)
        if is_nominal(n, r) and shift(n, r["weekend_rule"]) == day:
            return True
    return False


def expected(r, frm, to):
    out = []
    d = D(frm)
    while d <= D(to):
        if is_occurrence(d, r):
            out.append(d.isoformat())
        d += dt.timedelta(days=1)
    return out


def rule(freq, n=1, due_day=0, due_month=0, due_weekday=0, weekend="none",
         starts="2026-01-01", ends="", one_off=False, due_on=""):
    return {"one_off": one_off, "frequency": freq, "interval": n,
            "due_day": due_day, "due_month": due_month,
            "due_weekday": due_weekday, "weekend_rule": weekend,
            "starts_on": starts, "ends_on": ends, "due_on": due_on}


cases = []


def add(name, tests, r, frm, to, exp=None):
    if "TestWindowLimit" not in tests:
        span = (dt.date.fromisoformat(to) - dt.date.fromisoformat(frm)).days
        assert span <= 3660, f"{name}: window of {span} days exceeds the 3660-day limit"
    cases.append({"name": name, "tests": tests, "rule": r, "from": frm,
                  "to": to,
                  "expected": expected(r, frm, to) if exp is None else exp})


# R27.1 monthly
for n in (1, 2, 3, 12, 60):
    add(f"monthly_n{n}_day15", ["TestMonthlyOccurrences"],
        rule("monthly", n, 15, starts="2026-01-01"), "2026-01-01", "2033-12-31")
add("monthly_n1_dec_jan_rollover", ["TestMonthlyOccurrences"],
    rule("monthly", 1, 10, starts="2026-11-01"), "2026-11-01", "2027-03-31")
add("monthly_n2_year_rollover", ["TestMonthlyOccurrences"],
    rule("monthly", 2, 28, starts="2026-11-05"), "2026-11-01", "2028-01-31")
add("monthly_starts_on_occurrence", ["TestMonthlyOccurrences", "TestOccurrenceBounds"],
    rule("monthly", 1, 15, starts="2026-03-15"), "2026-01-01", "2026-08-31")
add("monthly_day1_window_month_start", ["TestMonthlyOccurrences"],
    rule("monthly", 1, 1, starts="2026-01-01"), "2026-03-01", "2026-06-01")
add("monthly_n3_window_inside", ["TestMonthlyOccurrences"],
    rule("monthly", 3, 31, starts="2025-12-01"), "2026-06-01", "2027-06-30")

# R27.2 short month clamp
add("clamp_31_across_2026", ["TestShortMonthClamp"],
    rule("monthly", 1, 31, starts="2026-01-01"), "2026-01-01", "2026-12-31")
add("clamp_31_leap_2028", ["TestShortMonthClamp"],
    rule("monthly", 1, 31, starts="2028-01-01"), "2028-01-01", "2028-04-30")
add("clamp_31_century_2100_common", ["TestShortMonthClamp"],
    rule("monthly", 1, 31, starts="2100-01-01"), "2100-01-01", "2100-03-31")
add("clamp_30_feb", ["TestShortMonthClamp"],
    rule("monthly", 1, 30, starts="2024-01-01"), "2024-01-01", "2025-03-31")
add("clamp_29_feb_leap_and_common", ["TestShortMonthClamp"],
    rule("monthly", 1, 29, starts="2027-12-01"), "2027-12-01", "2028-04-30")
add("clamp_no_drift_n1_day31_2y", ["TestShortMonthClamp"],
    rule("monthly", 1, 31, starts="2026-01-31"), "2026-01-01", "2028-03-31")
add("clamp_n2_day31", ["TestShortMonthClamp"],
    rule("monthly", 2, 31, starts="2026-01-01"), "2026-01-01", "2027-12-31")
add("clamp_n12_day31_starts_feb", ["TestShortMonthClamp"],
    rule("monthly", 12, 31, starts="2023-02-01"), "2023-01-01", "2029-12-31")
add("clamp_month_end_window_edge", ["TestShortMonthClamp"],
    rule("monthly", 1, 31, starts="2026-01-01"), "2026-02-28", "2026-02-28")

# R27.3 / R27.14 yearly
for n in (1, 2, 3, 12):
    add(f"yearly_n{n}_jun15", ["TestYearlyOccurrences"],
        rule("yearly", n, 15, 6, starts="2026-01-01"), "2026-01-01", "2035-12-31")
add("yearly_dec31_rollover", ["TestYearlyOccurrences"],
    rule("yearly", 1, 31, 12, starts="2026-12-31"), "2026-12-31", "2029-01-01")
add("yearly_jan1", ["TestYearlyOccurrences"],
    rule("yearly", 1, 1, 1, starts="2026-06-01"), "2026-01-01", "2029-12-31")
add("yearly_starts_after_this_year_date", ["TestYearlyOccurrences"],
    rule("yearly", 2, 10, 3, starts="2026-05-01"), "2026-01-01", "2032-12-31")
add("yearly_feb29_clamp", ["TestYearlyOccurrences", "TestYearlyClamp"],
    rule("yearly", 1, 29, 2, starts="2024-01-01"), "2024-01-01", "2033-12-31")
add("yearly_feb29_n4_leap_only", ["TestYearlyClamp"],
    rule("yearly", 4, 29, 2, starts="2024-01-01"), "2024-01-01", "2033-12-31")
add("yearly_feb29_n3_mixed", ["TestYearlyClamp"],
    rule("yearly", 3, 29, 2, starts="2025-01-01"), "2025-01-01", "2034-12-31")
add("yearly_feb29_century_2100", ["TestYearlyClamp"],
    rule("yearly", 4, 29, 2, starts="2096-01-01"), "2096-01-01", "2105-12-31")
add("yearly_feb30_clamp", ["TestYearlyClamp"],
    rule("yearly", 1, 30, 2, starts="2027-01-01"), "2027-01-01", "2029-12-31")
add("yearly_apr31_clamp", ["TestYearlyClamp"],
    rule("yearly", 1, 31, 4, starts="2026-01-01"), "2026-01-01", "2028-12-31")
add("yearly_feb28_normal", ["TestYearlyClamp"],
    rule("yearly", 1, 28, 2, starts="2027-01-01"), "2027-01-01", "2029-12-31")

# R27.4 weekly
for n in (1, 2, 4):
    for wd in (0, 3, 6):
        add(f"weekly_n{n}_wd{wd}", ["TestWeeklyOccurrences"],
            rule("weekly", n, due_weekday=wd, starts="2026-12-23"),
            "2026-12-01", "2027-06-30")
add("weekly_starts_on_the_weekday", ["TestWeeklyOccurrences"],
    rule("weekly", 2, due_weekday=3, starts="2026-12-24"), "2026-12-01", "2027-03-31")
add("weekly_starts_day_after_weekday", ["TestWeeklyOccurrences"],
    rule("weekly", 2, due_weekday=3, starts="2026-12-25"), "2026-12-01", "2027-03-31")
add("weekly_n1_year_rollover", ["TestWeeklyOccurrences"],
    rule("weekly", 1, due_weekday=5, starts="2026-12-01"), "2026-12-15", "2027-01-20")
add("weekly_n4_window_before_start", ["TestWeeklyOccurrences", "TestOccurrenceBounds"],
    rule("weekly", 4, due_weekday=1, starts="2027-02-10"), "2026-12-01", "2027-05-31")
add("weekly_leap_feb", ["TestWeeklyOccurrences"],
    rule("weekly", 1, due_weekday=2, starts="2028-02-01"), "2028-02-20", "2028-03-10")

# R27.5 weekend shift
for wr in ("previous", "next"):
    add(f"weekend_{wr}_monthly_2026", ["TestWeekendRule"],
        rule("monthly", 1, 15, weekend=wr, starts="2026-01-01"), "2026-01-01", "2027-12-31")
    add(f"weekend_{wr}_monthly_day31", ["TestWeekendRule", "TestWeekendShiftAcrossMonth"],
        rule("monthly", 1, 31, weekend=wr, starts="2026-01-01"), "2026-01-01", "2027-12-31")
    add(f"weekend_{wr}_monthly_day1", ["TestWeekendRule", "TestWeekendShiftAcrossMonth"],
        rule("monthly", 1, 1, weekend=wr, starts="2026-01-01"), "2026-01-01", "2027-12-31")
    add(f"weekend_{wr}_weekly_sat", ["TestWeekendRule"],
        rule("weekly", 1, due_weekday=6, weekend=wr, starts="2026-12-01"), "2026-12-01", "2027-03-31")
    add(f"weekend_{wr}_weekly_sun", ["TestWeekendRule"],
        rule("weekly", 2, due_weekday=0, weekend=wr, starts="2026-12-01"), "2026-12-01", "2027-03-31")
    add(f"weekend_{wr}_yearly_jan1", ["TestWeekendRule", "TestWeekendShiftAcrossMonth"],
        rule("yearly", 1, 1, 1, weekend=wr, starts="2026-01-01"), "2025-12-01", "2035-11-30")
    add(f"weekend_{wr}_yearly_dec31", ["TestWeekendRule", "TestWeekendShiftAcrossMonth"],
        rule("yearly", 1, 31, 12, weekend=wr, starts="2026-01-01"), "2026-01-01", "2035-12-31")
    add(f"weekend_{wr}_feb29_clamp", ["TestWeekendRule"],
        rule("yearly", 1, 29, 2, weekend=wr, starts="2024-01-01"), "2024-01-01", "2033-12-31")
    add(f"weekend_{wr}_nominal_outside_window", ["TestWeekendShiftAcrossMonth"],
        rule("monthly", 1, 1, weekend=wr, starts="2027-01-01"), "2027-04-30", "2027-04-30")
    add(f"weekend_{wr}_nominal_outside_window_end", ["TestWeekendShiftAcrossMonth"],
        rule("monthly", 1, 1, weekend=wr, starts="2027-01-01"), "2027-05-02", "2027-05-03")

# R27.12 vectors, explicit
add("R27_12_previous_2027_05", ["TestWeekendShiftAcrossMonth"],
    rule("monthly", 1, 1, weekend="previous", starts="2027-01-01"),
    "2027-04-01", "2027-04-30")
add("R27_12_previous_not_in_may", ["TestWeekendShiftAcrossMonth"],
    rule("monthly", 1, 1, weekend="previous", starts="2027-01-01"),
    "2027-05-01", "2027-05-31")
add("R27_12_next_2027_05", ["TestWeekendShiftAcrossMonth"],
    rule("monthly", 1, 1, weekend="next", starts="2027-01-01"),
    "2027-05-01", "2027-05-31")
add("R27_12_next_not_in_april", ["TestWeekendShiftAcrossMonth"],
    rule("monthly", 1, 1, weekend="next", starts="2027-01-01"),
    "2027-04-01", "2027-04-30")
add("R27_12_next_nominal_in_window_but_shifted_out", ["TestWeekendShiftAcrossMonth"],
    rule("monthly", 1, 1, weekend="next", starts="2027-01-01"),
    "2027-04-25", "2027-05-02")

# R27.6 none
add("none_saturday_stays", ["TestWeekendRuleNone"],
    rule("monthly", 1, 1, weekend="none", starts="2027-05-01"), "2027-05-01", "2027-08-31")
add("none_weekly_sat_sun", ["TestWeekendRuleNone"],
    rule("weekly", 1, due_weekday=0, weekend="none", starts="2026-12-01"), "2026-12-01", "2027-01-31")
add("none_yearly_weekend_dates", ["TestWeekendRuleNone"],
    rule("yearly", 1, 1, 1, weekend="none", starts="2026-01-01"), "2026-01-01", "2035-12-31")
add("none_monthly_day31_2026", ["TestWeekendRuleNone"],
    rule("monthly", 1, 31, weekend="none", starts="2026-01-01"), "2026-01-01", "2026-12-31")

# R27.7 bounds
add("bounds_ends_on_occurrence", ["TestOccurrenceBounds"],
    rule("monthly", 1, 15, starts="2026-01-01", ends="2026-06-15"), "2026-01-01", "2026-12-31")
add("bounds_ends_day_before_occurrence", ["TestOccurrenceBounds"],
    rule("monthly", 1, 15, starts="2026-01-01", ends="2026-06-14"), "2026-01-01", "2026-12-31")
add("bounds_ends_day_after_occurrence", ["TestOccurrenceBounds"],
    rule("monthly", 1, 15, starts="2026-01-01", ends="2026-06-16"), "2026-01-01", "2026-12-31")
add("bounds_starts_day_after_occurrence", ["TestOccurrenceBounds"],
    rule("monthly", 1, 15, starts="2026-03-16"), "2026-01-01", "2026-12-31")
add("bounds_starts_day_before_occurrence", ["TestOccurrenceBounds"],
    rule("monthly", 1, 15, starts="2026-03-14"), "2026-01-01", "2026-12-31")
add("bounds_weekly_ends_on_occurrence", ["TestOccurrenceBounds"],
    rule("weekly", 1, due_weekday=3, starts="2026-12-01", ends="2026-12-24"), "2026-12-01", "2027-01-31")
add("bounds_weekly_ends_before_occurrence", ["TestOccurrenceBounds"],
    rule("weekly", 1, due_weekday=3, starts="2026-12-01", ends="2026-12-23"), "2026-12-01", "2027-01-31")
add("bounds_ends_applies_to_shifted_next", ["TestOccurrenceBounds"],
    rule("monthly", 1, 1, weekend="next", starts="2027-01-01", ends="2027-05-02"), "2027-01-01", "2027-12-31")
add("bounds_ends_applies_to_shifted_next_exact", ["TestOccurrenceBounds"],
    rule("monthly", 1, 1, weekend="next", starts="2027-01-01", ends="2027-05-03"), "2027-01-01", "2027-12-31")
add("bounds_starts_applies_to_shifted_previous", ["TestOccurrenceBounds"],
    rule("monthly", 1, 1, weekend="previous", starts="2027-05-01"), "2027-04-01", "2027-07-31")
add("bounds_starts_applies_to_shifted_previous_ok", ["TestOccurrenceBounds"],
    rule("monthly", 1, 1, weekend="previous", starts="2027-04-30"), "2027-04-01", "2027-07-31")
add("bounds_yearly_ends", ["TestOccurrenceBounds"],
    rule("yearly", 1, 10, 10, starts="2026-01-01", ends="2028-10-10"), "2026-01-01", "2032-12-31")
add("bounds_ends_before_starts_region_empty", ["TestOccurrenceBounds"],
    rule("monthly", 1, 15, starts="2026-03-01", ends="2026-03-10"), "2026-01-01", "2026-12-31")
add("bounds_starts_equals_ends_occurrence", ["TestOccurrenceBounds"],
    rule("monthly", 1, 15, starts="2026-03-15", ends="2026-03-15"), "2026-01-01", "2026-12-31")

# R27.8 one-off
add("oneoff_inside", ["TestOneOffOccurrence"],
    rule("", 0, one_off=True, due_on="2027-02-14", starts="2027-02-14"), "2027-01-01", "2027-12-31")
add("oneoff_on_window_start", ["TestOneOffOccurrence"],
    rule("", 0, one_off=True, due_on="2027-02-14", starts="2027-02-14"), "2027-02-14", "2027-03-01")
add("oneoff_on_window_end", ["TestOneOffOccurrence"],
    rule("", 0, one_off=True, due_on="2027-02-14", starts="2027-02-14"), "2027-01-01", "2027-02-14")
add("oneoff_before_window", ["TestOneOffOccurrence"],
    rule("", 0, one_off=True, due_on="2027-02-14", starts="2027-02-14"), "2027-02-15", "2027-03-01")
add("oneoff_after_window", ["TestOneOffOccurrence"],
    rule("", 0, one_off=True, due_on="2027-02-14", starts="2027-02-14"), "2027-01-01", "2027-02-13")
add("oneoff_saturday_not_shifted_even_with_rule", ["TestOneOffOccurrence"],
    rule("", 0, one_off=True, weekend="next", due_on="2027-05-01", starts="2027-05-01"), "2027-04-25", "2027-05-10")
add("oneoff_sunday_previous_not_shifted", ["TestOneOffOccurrence"],
    rule("", 0, one_off=True, weekend="previous", due_on="2027-05-02", starts="2027-05-02"), "2027-04-25", "2027-05-10")
add("oneoff_feb29", ["TestOneOffOccurrence"],
    rule("", 0, one_off=True, due_on="2028-02-29", starts="2028-02-29"), "2028-02-01", "2028-03-31")
add("oneoff_single_day_window", ["TestOneOffOccurrence"],
    rule("", 0, one_off=True, due_on="2026-12-31", starts="2026-12-31"), "2026-12-31", "2026-12-31")

# R27.9 window limit (allowed side; errors are in the Go test)
add("window_3660_days_allowed_monthly", ["TestWindowLimit"],
    rule("monthly", 1, 31, weekend="next", starts="2020-01-01"), "2020-01-01",
    (D("2020-01-01") + dt.timedelta(days=3660)).isoformat())
add("window_3660_days_allowed_weekly", ["TestWindowLimit"],
    rule("weekly", 1, due_weekday=1, starts="2020-01-01"), "2024-02-01",
    (D("2024-02-01") + dt.timedelta(days=3660)).isoformat())
add("window_3659_days_allowed_yearly", ["TestWindowLimit"],
    rule("yearly", 1, 29, 2, starts="2020-01-01"), "2020-01-01",
    (D("2020-01-01") + dt.timedelta(days=3659)).isoformat())

# R27.10 sorted, no duplicates
add("sorted_monthly_long_window", ["TestOccurrencesSortedNoDuplicates"],
    rule("monthly", 1, 31, weekend="previous", starts="2020-01-01"), "2020-01-01", "2029-12-31")
add("sorted_monthly_window_month_start_to_month_end", ["TestOccurrencesSortedNoDuplicates"],
    rule("monthly", 1, 1, weekend="next", starts="2026-01-01"), "2026-03-01", "2026-09-30")
add("sorted_window_starts_on_month_end", ["TestOccurrencesSortedNoDuplicates"],
    rule("monthly", 1, 31, starts="2026-01-01"), "2026-01-31", "2026-07-31")
add("sorted_window_starts_on_month_start_ends_month_start", ["TestOccurrencesSortedNoDuplicates"],
    rule("monthly", 1, 1, weekend="previous", starts="2026-01-01"), "2026-02-01", "2026-08-01")
add("sorted_weekly_long", ["TestOccurrencesSortedNoDuplicates"],
    rule("weekly", 1, due_weekday=6, weekend="previous", starts="2020-01-01"), "2020-01-01", "2029-12-31")
add("sorted_weekly_next_long", ["TestOccurrencesSortedNoDuplicates"],
    rule("weekly", 1, due_weekday=0, weekend="next", starts="2020-01-01"), "2020-01-01", "2029-12-31")
add("sorted_yearly_feb29_weekend", ["TestOccurrencesSortedNoDuplicates"],
    rule("yearly", 1, 29, 2, weekend="previous", starts="2020-01-01"), "2020-01-01", "2029-12-31")

# R27.11 inclusive window ends (today 2026-12-23; days 3; overdue_days 60)
add("window_end_inclusive_dec26", ["TestWindowBoundsInclusive"],
    rule("monthly", 1, 26, starts="2026-01-01"), "2026-10-24", "2026-12-26")
add("window_end_excludes_dec27", ["TestWindowBoundsInclusive"],
    rule("monthly", 1, 27, starts="2026-01-01"), "2026-10-24", "2026-12-26")
add("window_start_inclusive_oct24", ["TestWindowBoundsInclusive"],
    rule("monthly", 1, 24, starts="2026-01-01"), "2026-10-24", "2026-12-26")
add("window_start_excludes_oct23", ["TestWindowBoundsInclusive"],
    rule("monthly", 1, 23, starts="2026-01-01"), "2026-10-24", "2026-12-26")
add("window_daily_ish_weekly_end_dec26_sat", ["TestWindowBoundsInclusive"],
    rule("weekly", 1, due_weekday=6, starts="2026-01-01"), "2026-12-23", "2026-12-26")
add("window_daily_ish_weekly_end_excl_dec27_sun", ["TestWindowBoundsInclusive"],
    rule("weekly", 1, due_weekday=0, starts="2026-01-01"), "2026-12-23", "2026-12-26")
add("window_daily_ish_weekly_start_oct24_sat", ["TestWindowBoundsInclusive"],
    rule("weekly", 1, due_weekday=6, starts="2026-01-01"), "2026-10-24", "2026-10-30")
add("window_daily_ish_weekly_start_excl_oct23_fri", ["TestWindowBoundsInclusive"],
    rule("weekly", 1, due_weekday=5, starts="2026-01-01"), "2026-10-24", "2026-10-30")
add("window_single_day_hit", ["TestWindowBoundsInclusive"],
    rule("weekly", 1, due_weekday=3, starts="2026-01-01"), "2026-12-23", "2026-12-23")
add("window_single_day_miss", ["TestWindowBoundsInclusive"],
    rule("weekly", 1, due_weekday=4, starts="2026-01-01"), "2026-12-23", "2026-12-23")

# R27.13 interval first occurrence
add("R27_13_vector_n3_day15_starts_jan20", ["TestIntervalFirstOccurrence"],
    rule("monthly", 3, 15, starts="2026-01-20"), "2026-01-01", "2027-12-31")
add("first_in_start_month_when_after_start", ["TestIntervalFirstOccurrence"],
    rule("monthly", 3, 25, starts="2026-01-20"), "2026-01-01", "2027-12-31")
add("first_on_start_date", ["TestIntervalFirstOccurrence"],
    rule("monthly", 3, 20, starts="2026-01-20"), "2026-01-01", "2027-12-31")
add("first_n12_day_before_start", ["TestIntervalFirstOccurrence"],
    rule("monthly", 12, 5, starts="2026-06-20"), "2026-01-01", "2030-12-31")
add("first_n2_dec_start_rolls_to_feb", ["TestIntervalFirstOccurrence"],
    rule("monthly", 2, 10, starts="2026-12-20"), "2026-12-01", "2027-12-31")
add("first_n60_day_before_start", ["TestIntervalFirstOccurrence"],
    rule("monthly", 60, 1, starts="2026-03-02"), "2026-01-01", "2035-12-31")
add("first_n3_clamped_day_before_start", ["TestIntervalFirstOccurrence"],
    rule("monthly", 3, 31, starts="2026-02-28"), "2026-01-01", "2027-12-31")
add("first_n3_clamped_day_after_start", ["TestIntervalFirstOccurrence"],
    rule("monthly", 3, 31, starts="2026-02-27"), "2026-01-01", "2027-12-31")
add("first_shift_before_start_next_period", ["TestIntervalFirstOccurrence", "TestOccurrenceBounds"],
    rule("monthly", 2, 1, weekend="previous", starts="2027-05-01"), "2027-01-01", "2028-06-30")
add("first_yearly_n2_date_before_start", ["TestIntervalFirstOccurrence"],
    rule("yearly", 2, 1, 3, starts="2026-05-01"), "2026-01-01", "2034-12-31")

path = os.path.join(os.path.dirname(os.path.abspath(__file__)), "occurrences.json")
with open(path, "w") as f:
    json.dump(cases, f, indent=1)
    f.write("\n")
print(len(cases), "cases")
