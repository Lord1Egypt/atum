// Package ledger is ATUM's persistent fictional brokerage: virtual accounts,
// an append-only ledger and immutable fills, stored in SQLite with exact
// fixed-point amounts.
package ledger

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
)

// Scale is the number of decimal places held by Units.
const Scale = 8

const unit = 100_000_000 // 10^Scale

// Units is a fixed-point amount with Scale decimal places (1 = 0.00000001).
// Cash, quantities and prices all use it; products are computed exactly with
// big integers and rounded by an explicit rule.
type Units int64

var ErrPrecision = errors.New("ledger: value out of range or not finite")

// ParseUnits parses a decimal string such as "1234.5" exactly. More than
// Scale fractional digits is an error rather than a silent rounding.
func ParseUnits(s string) (Units, error) {
	s = strings.TrimSpace(s)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(strings.TrimPrefix(s, "-"), "+")
	whole, frac, _ := strings.Cut(s, ".")
	if whole == "" && frac == "" || len(frac) > Scale || strings.ContainsAny(whole+frac, "+-eE ") {
		return 0, fmt.Errorf("ledger: invalid decimal %q", s)
	}
	frac += strings.Repeat("0", Scale-len(frac))
	if whole == "" {
		whole = "0"
	}
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("ledger: invalid decimal %q", s)
	}
	f, err := strconv.ParseInt(frac, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("ledger: invalid decimal %q", s)
	}
	if w > (math.MaxInt64-f)/unit {
		return 0, ErrPrecision
	}
	v := Units(w*unit + f)
	if neg {
		v = -v
	}
	return v, nil
}

// FromFloat converts a float64 (for example from a JSON tool call) to the
// nearest value at Scale decimals.
func FromFloat(f float64) (Units, error) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, ErrPrecision
	}
	return ParseUnits(strconv.FormatFloat(f, 'f', Scale, 64))
}

// Float returns an approximate float64 for display and analytics only.
func (u Units) Float() float64 { return float64(u) / unit }

// String formats the exact decimal value with trailing zeros removed.
func (u Units) String() string {
	neg := u < 0
	v := uint64(u)
	if neg {
		v = uint64(-u)
	}
	s := fmt.Sprintf("%d.%08d", v/unit, v%unit)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	if neg {
		s = "-" + s
	}
	return s
}

// Rounding selects the direction for inexact products.
type Rounding int

const (
	RoundDown Rounding = iota // toward negative infinity
	RoundUp                   // toward positive infinity
)

// Mul returns a*b at Scale, rounded as requested. Debits are rounded up and
// credits down, so rounding never creates fictional money.
func Mul(a, b Units, r Rounding) (Units, error) {
	p := new(big.Int).Mul(big.NewInt(int64(a)), big.NewInt(int64(b)))
	q, m := new(big.Int).DivMod(p, big.NewInt(unit), new(big.Int))
	if r == RoundUp && m.Sign() != 0 {
		q.Add(q, big.NewInt(1))
	}
	if !q.IsInt64() {
		return 0, ErrPrecision
	}
	return Units(q.Int64()), nil
}

// Add returns a+b or an error on overflow.
func Add(a, b Units) (Units, error) {
	s := a + b
	if (b > 0 && s < a) || (b < 0 && s > a) {
		return 0, ErrPrecision
	}
	return s, nil
}
