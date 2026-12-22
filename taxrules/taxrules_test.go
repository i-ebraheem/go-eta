package taxrules_test

import (
	"errors"
	"testing"
	"time"

	"github.com/i-ebraheem/go-eta"
	"github.com/i-ebraheem/go-eta/taxrules"
)

func noRule(err error) bool {
	var fe eta.FieldError
	return errors.As(err, &fe) && fe.Code == taxrules.CodeNoRule
}

// Each change takes effect at midnight in Cairo, which is summer time (UTC+3)
// on both dates in July 2025 and 2026, and UTC+2 in July 2017.
func TestChangeDatesAroundMidnight(t *testing.T) {
	table := taxrules.Default()
	for _, c := range []struct {
		class    taxrules.Class
		midnight time.Time
	}{
		{taxrules.Standard, time.Date(2017, 6, 30, 22, 0, 0, 0, time.UTC)},
		{taxrules.SupplyInstallContracting, time.Date(2025, 7, 17, 21, 0, 0, 0, time.UTC)},
		{taxrules.SoapAndDetergents, time.Date(2026, 7, 28, 21, 0, 0, 0, time.UTC)},
	} {
		if _, err := table.At(c.class, c.midnight.Add(-time.Second)); !noRule(err) {
			t.Errorf("%s before midnight: %v", c.class, err)
		}
		r, err := table.At(c.class, c.midnight)
		if err != nil || r.Type != "T1" || r.SubType != "V009" || r.Rate != eta.AmountFromInt(14) || r.Source == "" {
			t.Errorf("%s at midnight: %+v %v", c.class, r, err)
		}
		// The instant decides, not the zone it is written in.
		if _, err := table.At(c.class, c.midnight.In(time.FixedZone("", -10*3600))); err != nil {
			t.Errorf("%s: %v", c.class, err)
		}
	}
}

func TestDefaults(t *testing.T) {
	table := taxrules.Default()
	for class, subType := range map[taxrules.Class]string{taxrules.Exempt: "V003", taxrules.Export: "V001", taxrules.FreeZone: "V002"} {
		r, err := table.At(class, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
		if err != nil || r.SubType != subType || !r.Rate.IsZero() {
			t.Errorf("%s: %+v %v", class, r, err)
		}
	}
	if _, err := taxrules.New(table.Rules()); err != nil {
		t.Error(err)
	}
}

func TestWith(t *testing.T) {
	base := taxrules.Default()
	at := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	old := taxrules.Rule{Class: taxrules.SoapAndDetergents, To: taxrules.Date{Year: 2026, Month: 7, Day: 28},
		Type: "T1", SubType: "V010", Rate: eta.AmountFromInt(5)}
	table, err := base.With(old)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := table.At(taxrules.SoapAndDetergents, at); err != nil || r.SubType != "V010" {
		t.Errorf("%+v %v", r, err)
	}
	if _, err := base.At(taxrules.SoapAndDetergents, at); !noRule(err) {
		t.Error("With changed the original")
	}
	// Same class and From replaces.
	std := taxrules.Rule{Class: taxrules.Standard, From: taxrules.Date{Year: 2017, Month: 7, Day: 1},
		To: taxrules.Date{Year: 2026, Month: 12, Day: 31}, Type: "T1", SubType: "V009", Rate: eta.AmountFromInt(14)}
	next := std
	next.From, next.To, next.Rate = taxrules.Date{Year: 2027, Month: 1, Day: 1}, taxrules.Date{}, eta.AmountFromInt(15)
	table, err = base.With(std, next)
	if err != nil || len(table.Rules()) != len(base.Rules())+1 {
		t.Fatal(err)
	}
	if r, _ := table.At(taxrules.Standard, time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)); r.Rate != eta.AmountFromInt(15) {
		t.Errorf("%+v", r)
	}
	if _, err := base.With(next); err == nil {
		t.Error("an overlap was accepted")
	}
	// A copy of the rules cannot change the table.
	base.Rules()[0].SubType = "x"
	if r, _ := base.At(taxrules.Standard, at); r.SubType != "V009" {
		t.Error("the table changed")
	}
}

func TestNewValidates(t *testing.T) {
	ok := taxrules.Rule{Class: "c", Type: "T1", SubType: "V009", From: taxrules.Date{Year: 2020, Month: 1, Day: 1},
		To: taxrules.Date{Year: 2020, Month: 12, Day: 31}}
	for name, c := range map[string]struct {
		change func(*taxrules.Rule)
		code   string
	}{
		"same last day": {func(r *taxrules.Rule) { r.From, r.To = ok.To, taxrules.Date{} }, taxrules.CodeOverlap},
		"open start":    {func(r *taxrules.Rule) { r.From = taxrules.Date{} }, taxrules.CodeOverlap},
		"no class":      {func(r *taxrules.Rule) { r.Class = "" }, taxrules.CodeRequired},
		"rate":          {func(r *taxrules.Rule) { r.Class, r.Rate = "d", eta.AmountFromInt(101) }, taxrules.CodeOutOfRange},
		"no such day":   {func(r *taxrules.Rule) { r.Class, r.From = "d", taxrules.Date{Year: 2020, Month: 2, Day: 30} }, taxrules.CodeInvalid},
		"reversed":      {func(r *taxrules.Rule) { r.Class, r.From, r.To = "d", ok.To, ok.From }, taxrules.CodeInvalid},
	} {
		second := ok
		c.change(&second)
		_, err := taxrules.New([]taxrules.Rule{ok, second})
		var errs eta.FieldErrors
		if !errors.As(err, &errs) || errs[0].Code != c.code {
			t.Errorf("%s: %v", name, err)
		}
	}
	next := ok
	next.From, next.To = taxrules.Date{Year: 2021, Month: 1, Day: 1}, taxrules.Date{}
	if _, err := taxrules.New([]taxrules.Rule{ok, next}); err != nil {
		t.Error(err)
	}
}
