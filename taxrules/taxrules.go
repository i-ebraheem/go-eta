// Package taxrules holds dated VAT codings: which tax type, subtype and rate a
// class of goods or services takes on a given day in Egypt. The application
// decides which class an item belongs to. Only codings that are certain are
// built in; it is not a full account of Egyptian VAT and is not tax advice.
package taxrules

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/i-ebraheem/go-eta"
)

// Class is a kind of supply that is taxed one way.
type Class string

// The classes of Default. Applications may add their own.
const (
	Standard                 Class = "standard"
	Exempt                   Class = "exempt"
	Export                   Class = "export"
	FreeZone                 Class = "free_zone"
	SoapAndDetergents        Class = "soap_detergents"            // for household use
	SupplyInstallContracting Class = "supply_install_contracting" // construction, supply and installation
)

// Codes of the eta.FieldError values returned by this package.
const (
	// CodeNoRule: the table has no rule for the class on that day. Add one
	// with With, or refuse the sale.
	CodeNoRule     = "no_tax_rule"
	CodeRequired   = "required"
	CodeInvalid    = "invalid"
	CodeOutOfRange = "out_of_range"
	CodeOverlap    = "overlapping_rules"
)

// Date is a calendar day in Cairo. The zero Date means no limit.
type Date struct {
	Year  int
	Month time.Month
	Day   int
}

// DateOf is the day in Cairo at the instant.
func DateOf(t time.Time) Date { return dateIn(t, cairo()) }

func dateIn(t time.Time, loc *time.Location) Date {
	var local time.Time
	if loc != nil {
		local = t.In(loc)
	} else {
		local = t.UTC().Add(cairoOffset(t))
	}
	y, m, d := local.Date()
	return Date{y, m, d}
}

// cairo returns the system's zone, or nil when there is none or it is older
// than Egypt's return to summer time in 2023. Windows may have no database.
func cairo() *time.Location {
	loc, err := time.LoadLocation("Africa/Cairo")
	if err != nil {
		return nil
	}
	if _, offset := time.Date(2023, 7, 1, 0, 0, 0, 0, time.UTC).In(loc).Zone(); offset != 3*3600 {
		return nil
	}
	return loc
}

// cairoOffset is the fallback without a zone database, right from 2015: UTC+2,
// and from 2023 UTC+3 from the last Friday of April, 00:00, to the end of the
// last Thursday of October.
func cairoOffset(t time.Time) time.Duration {
	u := t.UTC()
	year := u.Year()
	if year >= 2023 {
		from := lastWeekday(year, time.April, time.Friday).Add(-2 * time.Hour)
		to := lastWeekday(year, time.October, time.Thursday).Add(24*time.Hour - 3*time.Hour)
		if !u.Before(from) && u.Before(to) {
			return 3 * time.Hour
		}
	}
	return 2 * time.Hour
}

// lastWeekday is midnight UTC of the month's last such day.
func lastWeekday(year int, month time.Month, day time.Weekday) time.Time {
	last := time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC)
	return last.AddDate(0, 0, -int((last.Weekday()-day+7)%7))
}

// IsZero says the Date sets no limit.
func (d Date) IsZero() bool { return d == Date{} }

// String is d as yyyy-mm-dd.
func (d Date) String() string { return fmt.Sprintf("%04d-%02d-%02d", d.Year, int(d.Month), d.Day) }

func (d Date) before(o Date) bool {
	if d.Year != o.Year {
		return d.Year < o.Year
	}
	if d.Month != o.Month {
		return d.Month < o.Month
	}
	return d.Day < o.Day
}

func (d Date) valid() bool {
	y, m, day := time.Date(d.Year, d.Month, d.Day, 0, 0, 0, 0, time.UTC).Date()
	return d.IsZero() || d.Year > 0 && y == d.Year && m == d.Month && day == d.Day
}

// Rule is how a class is coded between two days.
type Rule struct {
	Class   Class
	From    Date // first day; zero: no start
	To      Date // last day; zero: no end
	Type    string
	SubType string
	Rate    eta.Amount // percent
	Source  string     // where the rule comes from
}

func (r Rule) covers(d Date) bool {
	return (r.From.IsZero() || !d.before(r.From)) && (r.To.IsZero() || !r.To.before(d))
}

func (r Rule) overlaps(o Rule) bool {
	endsBefore := func(a, b Rule) bool { return !a.To.IsZero() && !b.From.IsZero() && a.To.before(b.From) }
	return r.Class == o.Class && !endsBefore(r, o) && !endsBefore(o, r)
}

// Table is a set of rules in which at most one covers a class on any day. It
// does not change once made and is safe for concurrent use.
type Table struct{ rules []Rule }

// New checks the rules and makes a table. It returns every problem found as
// eta.FieldErrors.
func New(rules []Rule) (*Table, error) {
	var errs eta.FieldErrors
	add := func(i int, field, code, msg string) {
		errs = append(errs, eta.FieldError{Field: fmt.Sprintf("rules[%d].%s", i, field), Code: code, Message: msg})
	}
	for i, r := range rules {
		for _, f := range [][2]string{{"class", string(r.Class)}, {"type", r.Type}, {"subType", r.SubType}} {
			if strings.TrimSpace(f[1]) == "" {
				add(i, f[0], CodeRequired, "required")
			}
		}
		if !r.Rate.Valid() || r.Rate.Sign() < 0 || r.Rate.Cmp(eta.AmountFromInt(100)) > 0 {
			add(i, "rate", CodeOutOfRange, "must be from 0 to 100")
		}
		if !r.From.valid() {
			add(i, "from", CodeInvalid, "not a date")
		}
		if !r.To.valid() {
			add(i, "to", CodeInvalid, "not a date")
		} else if !r.To.IsZero() && r.To.before(r.From) {
			add(i, "to", CodeInvalid, "must not be before from")
		}
		for j, o := range rules[:i] {
			if r.overlaps(o) {
				add(i, "from", CodeOverlap, fmt.Sprintf("overlaps rules[%d] of class %s", j, r.Class))
			}
		}
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return &Table{slices.Clone(rules)}, nil
}

// With is a new table with the rules added. A rule with the class and From of
// an existing one replaces it: that is how to correct or end a built-in rule.
// Rules that would overlap are an error.
func (t *Table) With(rules ...Rule) (*Table, error) {
	kept := slices.DeleteFunc(t.Rules(), func(old Rule) bool {
		return slices.ContainsFunc(rules, func(r Rule) bool { return r.Class == old.Class && r.From == old.From })
	})
	// The given rules come first, so that error paths name their positions.
	return New(append(slices.Clone(rules), kept...))
}

// Rules returns a copy of the rules.
func (t *Table) Rules() []Rule { return slices.Clone(t.rules) }

// At is the rule for the class on the day it is in Cairo at the instant at,
// normally the time of the sale. When there is none the error is an
// eta.FieldError with CodeNoRule.
func (t *Table) At(class Class, at time.Time) (Rule, error) {
	day := DateOf(at)
	for _, r := range t.rules {
		if r.Class == class && r.covers(day) {
			return r, nil
		}
	}
	return Rule{}, eta.FieldError{Field: "taxClass", Code: CodeNoRule,
		Message: fmt.Sprintf("no tax rule for class %s on %s: the application must supply one", class, day)}
}

// Default is the built-in table. Soap and detergents, and supply-and-install
// contracting, have no rule before they moved to the general rate: they bore a
// 5% table tax, and how that was coded is not settled, so the application
// supplies it with With.
func Default() *Table {
	v := func(class Class, from Date, subType string, rate int64, source string) Rule {
		return Rule{Class: class, From: from, Type: "T1", SubType: subType, Rate: eta.AmountFromInt(rate), Source: source}
	}
	codes := "ETA SDK tax subtype list"
	return &Table{[]Rule{
		v(Standard, Date{2017, time.July, 1}, "V009", 14, "Law 67/2016 art. 3: 14% from fiscal year 2017/2018"),
		v(Exempt, Date{}, "V003", 0, codes),
		v(Export, Date{}, "V001", 0, codes),
		v(FreeZone, Date{}, "V002", 0, codes),
		v(SoapAndDetergents, Date{2026, time.July, 29}, "V009", 14,
			"Law 149/2026 art. 4 removes table tax item 10 (household soap and detergents); in force the day after 2026-07-28"),
		v(SupplyInstallContracting, Date{2025, time.July, 18}, "V009", 14,
			"Law 157/2025 art. 6 removes table tax item 9 (supply and installation contracting); in force the day after 2025-07-17"),
	}}
}
