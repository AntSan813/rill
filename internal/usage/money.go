package usage

import (
	"encoding/json"
	"math/big"
	"strconv"
	"strings"
)

// MicroUSD keeps allowance arithmetic exact; one dollar is 1,000,000 units.
type MicroUSD int64

const MaxMicroUSD MicroUSD = 9_007_199_254_740_991 // Exact in the browser's JSON integers too.

func decimal(value json.Number) *big.Rat {
	if value == "" {
		value = "0"
	}
	if len(value) > 64 {
		return nil
	}
	if index := strings.IndexAny(string(value), "eE"); index >= 0 {
		exponent, err := strconv.Atoi(string(value)[index+1:])
		if err != nil || exponent < -64 || exponent > 64 {
			return nil
		}
	}
	r, ok := new(big.Rat).SetString(string(value))
	if !ok || r.Sign() < 0 {
		return nil
	}
	return r
}

func roundMicroUSD(value *big.Rat) *MicroUSD {
	if value == nil || value.Sign() < 0 {
		return nil
	}
	whole, remainder := new(big.Int), new(big.Int)
	whole.QuoRem(value.Num(), value.Denom(), remainder)
	if remainder.Sign() != 0 {
		whole.Add(whole, big.NewInt(1))
	}
	if !whole.IsInt64() || whole.Int64() > int64(MaxMicroUSD) {
		return nil
	}
	result := MicroUSD(whole.Int64())
	return &result
}

// CostMicroUSD rounds the combined token cost upward once, never each term.
// USD per million tokens times token count is already in micro-dollars.
func CostMicroUSD(tokens *Tokens, rate *Rate) *MicroUSD {
	if tokens == nil || rate == nil || !rate.Valid() || !validTokens(*tokens) {
		return nil
	}
	cost := new(big.Rat)
	for _, term := range []struct {
		tokens int64
		price  json.Number
	}{{tokens.Input - tokens.CachedInput, rate.InputPerMillion}, {tokens.CachedInput, rate.CachedInputPerMillion}, {tokens.Output, rate.OutputPerMillion}} {
		cost.Add(cost, new(big.Rat).Mul(new(big.Rat).SetInt64(term.tokens), decimal(term.price)))
	}
	return roundMicroUSD(cost)
}

// Historical estimates have no exact charge column. Preserve their recorded
// decimal value during migration; missing costs cannot be backfilled as zero.
func ChargeMicroUSD(event Event) *MicroUSD {
	if event.Admission != nil && event.Admission.ChargedMicroUSD != nil {
		return event.Admission.ChargedMicroUSD
	}
	if event.EstimatedUSD == nil {
		return nil
	}
	value := decimal(json.Number(strconv.FormatFloat(*event.EstimatedUSD, 'f', -1, 64)))
	if value == nil {
		return nil
	}
	return roundMicroUSD(value.Mul(value, big.NewRat(1_000_000, 1)))
}

// Dollars is for the existing display API only. Admission uses MicroUSD.
func (value MicroUSD) Dollars() float64 { return float64(value) / 1_000_000 }
