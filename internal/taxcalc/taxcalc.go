// Package taxcalc computes the taxes of one invoice or receipt line. ETA's
// bases are compound: table and fee taxes enter the base of T2 and T1.
package taxcalc

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/i-ebraheem/go-eta"
)

// Codes of the problems reported.
const (
	CodeRequired       = "required"
	CodeInvalid        = "invalid"
	CodeNegative       = "negative"
	CodeOutOfRange     = "out_of_range"
	CodeOverflow       = "overflow"
	CodeUnsupported    = "unsupported"
	CodeBookedMismatch = "booked_mismatch"
	CodeNotAllowed     = "not_allowed"
	CodeDuplicate      = "duplicate"
)

// Tolerance is how far a booked value may be from the computed one.
var tolerance = eta.MustAmount("0.01")

// Tax is one tax of a line, with amounts already in EGP.
type Tax struct {
	Type, SubType string
	Rate          eta.Amount
	// Fixed is the declared amount of T3 and of the fees T5 to T20.
	Fixed eta.Amount
	// Booked, when set, wins over the computed or declared amount.
	Booked *eta.Amount
}

// Line is what the taxes of a line depend on.
type Line struct {
	Net             eta.Amount // net total (invoice) or net sale (receipt)
	ValueDifference eta.Amount
	ItemsDiscount   eta.Amount
	Taxes           []Tax
	// T2IncludesT3 follows the official invoice sample. ETA's receipt
	// calculations leave T3 out of the T2 base.
	T2IncludesT3 bool
	Foreign      bool // booked values are refused
}

// Result holds the computed amounts.
type Result struct {
	Amounts []eta.Amount // parallel to Line.Taxes
	Fees    eta.Amount   // T5 to T12, the total taxable fees
	Total   eta.Amount   // the line total
}

// number is n for "Tn" with 1 <= n <= 20, else 0.
func number(t string) int {
	// Atoi takes a sign, so the first digit is checked here.
	if len(t) < 2 || t[0] != 'T' || t[1] < '1' || t[1] > '9' {
		return 0
	}
	n, err := strconv.Atoi(t[1:])
	if err != nil || n < 1 || n > 20 {
		return 0
	}
	return n
}

// Booked returns the booked value when there is one, reporting it when it is
// not usable or differs from computed by more than 0.01.
func Booked(booked *eta.Amount, computed eta.Amount, foreign bool, report func(code, msg string)) eta.Amount {
	switch {
	case booked == nil:
		return computed
	case foreign:
		report(CodeNotAllowed, "booked values are only for EGP documents")
		return computed
	case !booked.Valid():
		report(CodeOverflow, "the number is out of range")
		return computed
	case booked.Sign() < 0:
		report(CodeNegative, "must not be negative")
		return computed
	}
	if d := booked.Sub(computed); computed.Valid() && (d.Cmp(tolerance) > 0 || d.Cmp(tolerance.Neg()) < 0) {
		report(CodeBookedMismatch, fmt.Sprintf("booked %s differs from the computed %s", *booked, computed))
	}
	return *booked
}

// Compute returns the line's tax amounts and total. Problems are reported with
// fields under path, such as "lines[0]".
func Compute(path string, l Line, report func(field, code, msg string)) Result {
	res := Result{Amounts: make([]eta.Amount, len(l.Taxes))}
	field := func(i int, name string) string { return fmt.Sprintf("%s.taxes[%d].%s", path, i, name) }
	// sum adds the amounts of the taxes numbered from lo to hi.
	nums := make([]int, len(l.Taxes))
	sum := func(lo, hi int) (s eta.Amount) {
		for i, n := range nums {
			if n >= lo && n <= hi {
				s = s.Add(res.Amounts[i])
			}
		}
		return s
	}
	seen := map[string]bool{}
	for i, t := range l.Taxes {
		nums[i] = number(t.Type)
		switch {
		case t.Type == "":
			report(field(i, "type"), CodeRequired, "required")
		case nums[i] == 0:
			report(field(i, "type"), CodeInvalid, "must be T1 to T20")
		case seen[t.Type]:
			report(field(i, "type"), CodeDuplicate, "a line has each tax type once")
		}
		seen[t.Type] = true
		if t.SubType == "" {
			report(field(i, "subType"), CodeRequired, "required")
		}
		switch {
		case !t.Rate.Valid():
			report(field(i, "rate"), CodeOverflow, "the number is out of range")
		case t.Rate.Sign() < 0:
			report(field(i, "rate"), CodeNegative, "must not be negative")
		case t.Rate.Cmp(eta.AmountFromInt(999)) > 0:
			report(field(i, "rate"), CodeOutOfRange, "must be at most 999")
		}
		if !t.Fixed.Valid() || t.Fixed.Sign() < 0 {
			report(field(i, "fixed"), CodeNegative, "must be zero or more")
		}
		if slices.Contains([]int{1, 2, 4}, nums[i]) && !t.Fixed.IsZero() {
			report(field(i, "fixed"), CodeNotAllowed, "this tax is computed from its rate")
		}
	}
	amount := func(i int, computed eta.Amount) {
		res.Amounts[i] = Booked(l.Taxes[i].Booked, computed, l.Foreign, func(code, msg string) { report(field(i, "amount"), code, msg) })
		if res.Amounts[i].Valid() && res.Amounts[i].Sign() < 0 {
			report(field(i, "amount"), CodeNegative, "the tax would be negative")
		}
	}
	// Declared amounts first: they are part of the other bases.
	for i, t := range l.Taxes {
		n := nums[i]
		if n != 3 && n < 5 {
			continue
		}
		declared := t.Fixed
		if declared.IsZero() && t.Booked != nil && !l.Foreign {
			declared = *t.Booked
		}
		switch {
		case n == 3 && !t.Rate.IsZero():
			report(field(i, "rate"), CodeNotAllowed, "T3 is a fixed amount; its rate is zero")
		case n >= 5 && t.Rate.Sign() > 0 && t.Fixed.IsZero() && t.Booked == nil:
			report(field(i, "fixed"), CodeUnsupported, "give the fee's amount: ETA states no formula for it")
		}
		amount(i, declared)
	}
	res.Fees = sum(5, 12)
	base := l.Net.Add(res.Fees).Add(l.ValueDifference)
	of := func(n int, b eta.Amount) {
		for i := range l.Taxes {
			if nums[i] == n {
				amount(i, b.Percent(l.Taxes[i].Rate))
			}
		}
	}
	t2Base := base
	if l.T2IncludesT3 {
		t2Base = t2Base.Add(sum(3, 3))
	}
	of(2, t2Base)
	of(1, base.Add(sum(3, 3)).Add(sum(2, 2)))
	of(4, l.Net.Sub(l.ItemsDiscount))
	res.Total = l.Net.Add(sum(1, 3)).Add(res.Fees).Add(sum(13, 20)).Sub(sum(4, 4)).Sub(l.ItemsDiscount)
	if res.Total.Valid() && res.Total.Sign() < 0 {
		report(path+".total", CodeNegative, "the line total would be negative")
	}
	return res
}
