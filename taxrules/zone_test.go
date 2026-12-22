package taxrules

import (
	"testing"
	"time"
	_ "time/tzdata" // tests only: the package must not need a zone database
)

// The fallback for machines without a zone database agrees with the database
// every hour from 2015.
func TestFallbackOffset(t *testing.T) {
	loc, err := time.LoadLocation("Africa/Cairo")
	if err != nil {
		t.Fatal(err)
	}
	if cairo() == nil {
		t.Fatal("the zone database is not used")
	}
	for u := time.Date(2015, 1, 1, 0, 0, 0, 0, time.UTC); u.Year() < 2036; u = u.Add(time.Hour) {
		_, want := u.In(loc).Zone()
		if got := cairoOffset(u); got != time.Duration(want)*time.Second {
			t.Fatalf("%s: %s, database %ds", u, got, want)
		}
	}
}

func TestFallbackDates(t *testing.T) {
	// Summer midnight in Cairo is 21:00 UTC, winter midnight 22:00.
	for _, c := range []struct {
		at   time.Time
		want Date
	}{
		{time.Date(2026, 7, 28, 20, 59, 59, 0, time.UTC), Date{2026, 7, 28}},
		{time.Date(2026, 7, 28, 21, 0, 0, 0, time.UTC), Date{2026, 7, 29}},
		{time.Date(2026, 1, 28, 21, 59, 59, 0, time.UTC), Date{2026, 1, 28}},
		{time.Date(2026, 1, 28, 22, 0, 0, 0, time.UTC), Date{2026, 1, 29}},
	} {
		if got := dateIn(c.at, nil); got != c.want {
			t.Errorf("%s: %s", c.at, got)
		}
	}
}
