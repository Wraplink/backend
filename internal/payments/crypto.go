package payments

import (
	"context"
	"errors"
	"math/big"
	"regexp"
	"time"
)

type CryptoPaymentProvider interface {
	Probe(context.Context, CryptoPolicy) error
	Create(context.Context, CryptoOrder) (CryptoQuote, error)
	Inspect(context.Context, CryptoOrder, CryptoQuote) (Evidence, error)
	Authenticate([]byte, string) bool
}
type CryptoPolicy struct {
	Enabled                                bool
	Method, Currency, Min, Max, RateSource string
	Minutes, Confirmations, PollSeconds    int
}
type CryptoOrder struct {
	ID     string
	Minor  int64
	Policy CryptoPolicy
}
type CryptoQuote struct {
	Gateway, Address, Due, Rate string
	Expires                     time.Time
}
type Evidence struct {
	Method, Contract, Address, Paid string
	Transactions                    []string
	Confirmations                   int
	Settled, Late, Reorg, Invalid   bool
}

var invalidCrypto = errors.New("invalid payment evidence")
var decimalPattern = regexp.MustCompile(`^[0-9]{1,30}([.][0-9]{1,30})?$`)

func decimal(s string) *big.Rat {
	if !decimalPattern.MatchString(s) {
		return nil
	}
	n, _ := new(big.Rat).SetString(s)
	return n
}
func (p CryptoPolicy) valid() bool {
	lo, hi := decimal(p.Min), decimal(p.Max)
	return p.Method == "USDT-TRON" && (p.Currency == "USD" || p.Currency == "EUR" || p.Currency == "IRR") && p.RateSource == "BTCPay" && lo != nil && hi != nil && lo.IsInt() && hi.IsInt() && lo.Sign() > 0 && lo.Cmp(hi) <= 0 && hi.Num().IsInt64() && p.Minutes >= 5 && p.Minutes <= 120 && p.Confirmations >= 20 && p.Confirmations <= 1000 && p.PollSeconds >= 15 && p.PollSeconds <= 600
}
func withinLimits(total int64, p CryptoPolicy) bool {
	return p.valid() && total >= decimal(p.Min).Num().Int64() && total <= decimal(p.Max).Num().Int64()
}

const tronToken = "a614f803b6fd780986a42c78ec9c7f77e6ded13c"

var edges = map[string][]string{
	"Pending":       {"Detected", "Expired", "Failed", "Manual Review"},
	"Detected":      {"Underpaid", "Overpaid", "Confirming", "Manual Review"},
	"Underpaid":     {"Confirming", "Overpaid", "Manual Review"},
	"Confirming":    {"Confirmed", "Overpaid", "Manual Review"},
	"Confirmed":     {"Completed", "Manual Review"},
	"Completed":     {"Manual Review", "Refunded"},
	"Overpaid":      {"Manual Review", "Refunded"},
	"Expired":       {"Manual Review"},
	"Failed":        {"Manual Review"},
	"Manual Review": {"Refunded"},
	"Refunded":      {},
}

// One observation may span several transitions. Persist every intermediate state.
func transitions(state string, p CryptoPolicy, q CryptoQuote, e Evidence, now time.Time) []string {
	var path []string
	move := func(next string) {
		if state == next {
			return
		}
		for _, v := range edges[state] {
			if v == next {
				path = append(path, v)
				state = v
				return
			}
		}
	}
	if state == "Refunded" || state == "Manual Review" {
		return nil
	}
	paid, due := decimal(e.Paid), decimal(q.Due)
	if e.Invalid || e.Reorg || paid == nil || due == nil || due.Sign() <= 0 || e.Method != p.Method || e.Contract != tronToken || e.Address != q.Address || q.Address == "" || e.Late {
		move("Manual Review")
		return path
	}
	if paid.Sign() == 0 {
		if state != "Pending" && state != "Expired" && state != "Failed" {
			move("Manual Review")
		} else if !now.Before(q.Expires) {
			move("Expired")
		}
		return path
	}
	if len(e.Transactions) == 0 || state == "Expired" || state == "Failed" {
		move("Manual Review")
		return path
	}
	if state == "Completed" || state == "Confirmed" {
		if !e.Settled || e.Confirmations < p.Confirmations || paid.Cmp(due) != 0 {
			move("Manual Review")
		}
		return path
	}
	if state == "Pending" {
		move("Detected")
	}
	switch paid.Cmp(due) {
	case -1:
		if !now.Before(q.Expires) || state == "Confirming" || state == "Overpaid" {
			move("Manual Review")
		} else {
			move("Underpaid")
		}
	case 1:
		move("Overpaid")
	default:
		if state == "Overpaid" {
			move("Manual Review")
			return path
		}
		move("Confirming")
		if e.Settled && e.Confirmations >= p.Confirmations {
			move("Confirmed")
			move("Completed")
		}
	}
	return path
}
