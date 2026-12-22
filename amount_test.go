package eta_test

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/i-ebraheem/go-eta"
)

func amt(s string) eta.Amount { return eta.MustAmount(s) }

const maxText = "92233720368547.75807"

func TestAmountParseAndRounding(t *testing.T) {
	for in, want := range map[string]string{
		"0": "0", "-0": "0", "007.50": "7.5", "+1": "1", "45.5": "45.5", "1234.567": "1234.567",
		// ties round half away from zero, for both signs
		"0.000005": "0.00001", "-0.000005": "-0.00001", "1.000015": "1.00002", "-1.000015": "-1.00002",
		"0.0000049999": "0", "-0.000004": "0", "2.5e-5": "0.00003", "1.2E3": "1200", "1e-99": "0",
		maxText: maxText, "-" + maxText: "-" + maxText,
	} {
		a, err := eta.ParseAmount(in)
		if err != nil || a.String() != want {
			t.Errorf("ParseAmount(%q) = %s, %v; want %s", in, a, err, want)
		}
	}
	for _, in := range []string{"", "-", ".5", "5.", "1,5", " 1", "1 ", "abc", "NaN", "Inf", "0x10", "1/3", "1_000",
		"1e", "1e1000000000", "1e101", "92233720368547.75808", "-92233720368547.75808", "92233720368547.758075", "1e30"} {
		if a, err := eta.ParseAmount(in); err == nil {
			t.Errorf("ParseAmount(%q) accepted as %s", in, a)
		}
	}
}

func TestAmountFromFloatAndInt(t *testing.T) {
	for f, want := range map[float64]string{0: "0", 0.1: "0.1", 1.000005: "1.00001", -1.000005: "-1.00001", 2.675: "2.675", 1e-7: "0"} {
		a, err := eta.AmountFromFloat(f)
		if err != nil || a.String() != want {
			t.Errorf("AmountFromFloat(%v) = %s, %v; want %s", f, a, err, want)
		}
	}
	for _, f := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), 1e20, -1e20} {
		if _, err := eta.AmountFromFloat(f); err == nil {
			t.Errorf("AmountFromFloat(%v) accepted", f)
		}
	}
	if eta.AmountFromInt(-3).String() != "-3" || eta.AmountFromInt(math.MaxInt64).Valid() || eta.AmountFromInt(math.MinInt64).Valid() {
		t.Error("AmountFromInt")
	}
	if f := amt("-12.5").Float64(); f != -12.5 {
		t.Errorf("Float64 = %v", f)
	}
}

func TestAmountArithmetic(t *testing.T) {
	var zero eta.Amount
	if !zero.IsZero() || zero != amt("0.000") || zero.String() != "0" {
		t.Error("zero value")
	}
	check := func(name string, got eta.Amount, want string) {
		t.Helper()
		if got.String() != want {
			t.Errorf("%s = %s, want %s", name, got, want)
		}
	}
	check("add", amt("1.5").Add(amt("-2")), "-0.5")
	check("sub", amt("1").Sub(amt("0.00001")), "0.99999")
	check("neg", amt("3").Neg(), "-3")
	check("mul", amt("1234.567").Mul(amt("45.5")), "56172.7985")
	check("mul tie", amt("0.00001").Mul(amt("0.5")), "0.00001")
	check("mul negative tie", amt("-0.00001").Mul(amt("0.5")), "-0.00001")
	check("mul below tie", amt("0.00001").Mul(amt("0.49999")), "0")
	check("div", amt("1").Div(amt("3")), "0.33333")
	check("div tie", amt("0.00001").Div(amt("2")), "0.00001")
	check("div negative", amt("-2").Div(amt("3")), "-0.66667")
	check("percent", amt("56172.7985").Percent(amt("2.5")), "1404.31996")
	check("percent rounds once", amt("0.00005").Percent(amt("10")), "0.00001")
	// 128-bit intermediates: the product overflows int64, the result does not.
	check("large mul", amt("9000000000000").Mul(amt("10")), "90000000000000")
	check("large percent", amt(maxText).Percent(amt("100")), maxText)

	limit := amt(maxText)
	for name, bad := range map[string]eta.Amount{
		"add":          limit.Add(amt("0.00001")),
		"add negative": limit.Neg().Sub(amt("0.00001")),
		"add far":      limit.Neg().Sub(limit),
		"mul":          limit.Mul(amt("1.00001")),
		"mul huge":     limit.Mul(limit),
		"div by zero":  amt("1").Div(zero),
		"div":          limit.Div(amt("0.5")),
		"percent":      limit.Percent(amt("200")),
	} {
		if bad.Valid() {
			t.Errorf("%s did not overflow: %s", name, bad)
		}
		// invalidity is sticky and cannot be marshalled
		for _, next := range []eta.Amount{bad.Add(zero), zero.Sub(bad), bad.Neg(), bad.Mul(zero), zero.Div(bad), zero.Percent(bad)} {
			if next.Valid() {
				t.Errorf("%s: invalidity lost", name)
			}
		}
		if _, err := json.Marshal(bad); err == nil {
			t.Errorf("%s marshalled", name)
		}
		if !math.IsNaN(bad.Float64()) || bad.String() != "invalid" {
			t.Errorf("%s formats as %s", name, bad)
		}
	}
	if amt("1").Cmp(amt("2")) != -1 || amt("-1").Sign() != -1 || zero.Sign() != 0 {
		t.Error("cmp/sign")
	}
}

func TestAmountJSON(t *testing.T) {
	var v struct{ A, B, C eta.Amount }
	v.C = amt("7")
	if err := json.Unmarshal([]byte(`{"A":1.234565,"B":"-2.50","C":null}`), &v); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(v)
	if err != nil || string(b) != `{"A":1.23457,"B":-2.5,"C":7}` {
		t.Fatalf("%s %v", b, err)
	}
	for _, in := range []string{`""`, `"x"`, `true`, `{}`, `1e300`} {
		var a eta.Amount
		if json.Unmarshal([]byte(in), &a) == nil {
			t.Errorf("%s accepted", in)
		}
	}
}
