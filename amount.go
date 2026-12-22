package eta

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"math/bits"
	"strconv"
	"strings"
)

// Amount is a fixed-point decimal with 5 fractional digits (the ETA precision)
// held in an int64, so its range is about ±92 trillion. The zero value is 0,
// and Amounts are comparable with ==.
//
// Arithmetic never wraps. An overflow, a division by zero or an invalid
// operand gives an invalid Amount, and invalidity is sticky: every further
// operation stays invalid. MarshalJSON and the document builders reject it.
// Check Valid before acting on the result of Cmp, Sign or IsZero.
//
// All rounding is half away from zero.
type Amount struct{ v int64 }

const (
	amountPlaces = 5
	amountScale  = 100000
	// invalidAmount is the one int64 without a positive counterpart, so valid
	// values are symmetric and Neg cannot overflow.
	invalidAmount = math.MinInt64

	maxAmountText     = 100
	maxAmountExponent = 100
)

// ErrAmount reports text or a number that is not a representable Amount.
var ErrAmount = errors.New("invalid amount")

func invalid() Amount { return Amount{invalidAmount} }

// ParseAmount reads a decimal number such as "-12.5" or "1.2e3". Digits past
// the fifth decimal are rounded.
func ParseAmount(s string) (Amount, error) {
	bad := func() (Amount, error) {
		t := s
		if len(t) > 40 {
			t = t[:40] + "..."
		}
		return Amount{}, fmt.Errorf("%w: %q", ErrAmount, t)
	}
	if len(s) > maxAmountText {
		return bad()
	}
	rest, neg := s, false
	if rest != "" && (rest[0] == '-' || rest[0] == '+') {
		neg, rest = rest[0] == '-', rest[1:]
	}
	exp := 0
	if i := strings.IndexAny(rest, "eE"); i >= 0 {
		e, err := strconv.Atoi(rest[i+1:])
		if err != nil || e > maxAmountExponent || e < -maxAmountExponent {
			return bad()
		}
		exp, rest = e, rest[:i]
	}
	intPart, frac, dot := strings.Cut(rest, ".")
	if !allDigits(intPart) || (dot && !allDigits(frac)) {
		return bad()
	}
	n, ok := new(big.Int).SetString(intPart+frac, 10)
	if !ok {
		return bad()
	}
	switch shift := exp - len(frac) + amountPlaces; {
	case shift >= 0:
		n.Mul(n, pow10(shift))
	default:
		d := pow10(-shift)
		r := new(big.Int)
		n.QuoRem(n, d, r)
		if r.Lsh(r, 1).Cmp(d) >= 0 {
			n.Add(n, big.NewInt(1))
		}
	}
	if !n.IsInt64() {
		return bad()
	}
	v := n.Int64()
	if neg {
		v = -v
	}
	return Amount{v}, nil
}

func pow10(n int) *big.Int { return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil) }

func allDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}

// MustAmount is ParseAmount for constants; it panics on bad input.
func MustAmount(s string) Amount {
	a, err := ParseAmount(s)
	if err != nil {
		panic(err)
	}
	return a
}

// AmountFromFloat converts the shortest decimal form of f (the digits Go
// prints for it) and rounds that to 5 decimals. NaN, infinities and values out
// of range are errors.
func AmountFromFloat(f float64) (Amount, error) {
	if math.IsNaN(f) || math.IsInf(f, 0) || math.Abs(f) > 1e15 {
		return Amount{}, fmt.Errorf("%w: %v", ErrAmount, f)
	}
	return ParseAmount(strconv.FormatFloat(f, 'f', -1, 64))
}

// AmountFromInt returns i as an Amount, invalid when out of range.
func AmountFromInt(i int64) Amount {
	if i > math.MaxInt64/amountScale || i < -(math.MaxInt64/amountScale) {
		return invalid()
	}
	return Amount{i * amountScale}
}

// Valid reports whether a holds a number.
func (a Amount) Valid() bool { return a.v != invalidAmount }

// IsZero reports whether a is 0.
func (a Amount) IsZero() bool { return a.v == 0 }

// Sign returns -1, 0 or 1. An invalid Amount gives -1.
func (a Amount) Sign() int { return a.Cmp(Amount{}) }

// Cmp returns -1, 0 or 1. An invalid Amount sorts below every number.
func (a Amount) Cmp(b Amount) int {
	switch {
	case a.v < b.v:
		return -1
	case a.v > b.v:
		return 1
	}
	return 0
}

// Neg returns -a.
func (a Amount) Neg() Amount {
	if !a.Valid() {
		return a
	}
	return Amount{-a.v}
}

// Add returns a+b.
func (a Amount) Add(b Amount) Amount {
	if !a.Valid() || !b.Valid() {
		return invalid()
	}
	s := a.v + b.v
	if (b.v > 0 && s < a.v) || (b.v < 0 && s > a.v) {
		return invalid()
	}
	return Amount{s} // a sum of exactly MinInt64 is the invalid value
}

// Sub returns a-b.
func (a Amount) Sub(b Amount) Amount { return a.Add(b.Neg()) }

// Mul returns a*b rounded to 5 decimals.
func (a Amount) Mul(b Amount) Amount { return mulDiv(a, b.v, amountScale, b.Valid()) }

// Div returns a/b rounded to 5 decimals; dividing by zero is invalid.
func (a Amount) Div(b Amount) Amount { return mulDiv(a, amountScale, b.v, b.Valid()) }

// Percent returns rate percent of a, rounded once to 5 decimals.
func (a Amount) Percent(rate Amount) Amount {
	return mulDiv(a, rate.v, 100*amountScale, rate.Valid())
}

// mulDiv returns a.v*m/d with a 128-bit intermediate.
func mulDiv(a Amount, m, d int64, ok bool) Amount {
	if !ok || !a.Valid() || d == 0 {
		return invalid()
	}
	neg := (a.v < 0) != (m < 0) != (d < 0)
	ud := abs(d)
	hi, lo := bits.Mul64(abs(a.v), abs(m))
	if hi >= ud {
		return invalid()
	}
	q, r := bits.Div64(hi, lo, ud)
	if q > math.MaxInt64 {
		return invalid()
	}
	if r >= ud-r {
		q++
	}
	if q > math.MaxInt64 {
		return invalid()
	}
	if neg {
		return Amount{-int64(q)}
	}
	return Amount{int64(q)}
}

func abs(v int64) uint64 {
	if v < 0 {
		return uint64(-v)
	}
	return uint64(v)
}

// Round returns a rounded to the given number of decimals (0 to 5).
func (a Amount) Round(places int) Amount {
	if !a.Valid() || places >= amountPlaces {
		return a
	}
	step := int64(1)
	for range amountPlaces - max(places, 0) {
		step *= 10
	}
	q := mulDiv(a, 1, step, true)
	return mulDiv(q, step, 1, true)
}

// String formats a without trailing zeros ("0", "-1.5"), or "invalid".
func (a Amount) String() string {
	if !a.Valid() {
		return "invalid"
	}
	u := abs(a.v)
	s := strconv.FormatUint(u/amountScale, 10)
	if f := u % amountScale; f != 0 {
		s += "." + strings.TrimRight(fmt.Sprintf("%05d", f), "0")
	}
	if a.v < 0 {
		s = "-" + s
	}
	return s
}

// Float64 returns the nearest float64, or NaN when invalid.
func (a Amount) Float64() float64 {
	if !a.Valid() {
		return math.NaN()
	}
	f, _ := strconv.ParseFloat(a.String(), 64)
	return f
}

// MarshalJSON writes a JSON number; an invalid Amount is an error.
func (a Amount) MarshalJSON() ([]byte, error) {
	if !a.Valid() {
		return nil, ErrAmount
	}
	return []byte(a.String()), nil
}

// UnmarshalJSON reads a JSON number or string. null leaves a unchanged.
func (a *Amount) UnmarshalJSON(b []byte) error {
	s := string(b)
	if s == "null" {
		return nil
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = s[1 : len(s)-1]
	}
	v, err := ParseAmount(s)
	if err != nil {
		return err
	}
	*a = v
	return nil
}
