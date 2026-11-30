package main

import (
	"context"
	"errors"
	"math"
	"sort"
	"time"
)

// Two pool strategies share one selection primitive:
//
//   - AccountModeFailover walks the accounts in their saved priority order and
//     keeps sending traffic to the first usable one. When it runs out of credits
//     or its credentials are rejected the request is retried on the next account,
//     and the exhausted one is skipped until it recovers.
//   - AccountModeBalance spreads requests over every enabled account, either in
//     round-robin order or by the last known remaining credits.
const (
	AccountModeFailover = "failover"
	AccountModeBalance  = "balance"
)

// accountCooldown is how long a rate-limited account stays behind healthy ones.
const accountCooldown = 30 * time.Second

var errNoAccount = errors.New("no_enabled_account")
var errPoolBusy = errors.New("account_concurrency_limit")

// poolMode returns the effective strategy: the saved choice, the deployment
// default, or exhaust-then-next when neither is set.
func (a *App) poolMode() string {
	if mode := a.store.accountMode(); mode == AccountModeFailover || mode == AccountModeBalance {
		return mode
	}
	if a.cfg.AccountMode == AccountModeBalance {
		return AccountModeBalance
	}
	return AccountModeFailover
}

// pick reserves one concurrency slot on an enabled account. Saturated accounts
// and accounts still inside their minimum request interval are skipped; when
// none is free the call polls until cfg.QueueTimeout expires, so a brief burst
// waits instead of failing immediately.
func (a *App) pick(ctx context.Context, exclude map[string]bool) (Account, error) {
	deadline := time.Now().Add(a.cfg.QueueTimeout)
	mode := a.poolMode()
	for {
		a.mu.Lock()
		accounts, any := a.store.enabled()
		acc, ok := a.reserveSlot(accounts, exclude, mode)
		a.mu.Unlock()
		if ok {
			return acc, nil
		}
		if !any {
			return Account{}, errNoAccount
		}
		if !time.Now().Before(deadline) {
			return Account{}, errPoolBusy
		}
		wait := min(50*time.Millisecond, time.Until(deadline))
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return Account{}, ctx.Err()
		case <-timer.C:
		}
	}
}

// reserveSlot must be called with a.mu held. It walks the enabled accounts in
// priority or rotation order and books the first one with a free slot. Healthy
// accounts win over exhausted ones; when every candidate is exhausted the pool
// still books one so the client receives that account's own upstream error.
func (a *App) reserveSlot(accounts []Account, exclude map[string]bool, mode string) (Account, bool) {
	if len(accounts) == 0 {
		return Account{}, false
	}
	order := a.accountOrder(accounts, mode)
	now := time.Now()
	for rank := 0; rank < 3; rank++ {
		for _, i := range order {
			acc := accounts[i]
			if exclude[acc.ID] || a.accountRank(acc, now) != rank {
				continue
			}
			if a.busy[acc.ID] >= a.cfg.Concurrency {
				continue
			}
			if a.cfg.MinInterval > 0 {
				if last, ok := a.lastUsed[acc.ID]; ok && now.Sub(last) < a.cfg.MinInterval {
					continue
				}
			}
			a.busy[acc.ID]++
			a.lastUsed[acc.ID] = now
			if mode == AccountModeBalance {
				a.cursor = (i + 1) % len(accounts)
			}
			return acc, true
		}
	}
	return Account{}, false
}

// accountRank orders candidates: healthy accounts first, then accounts cooling
// down after a rate limit, then accounts marked exhausted. Lower ranks keep
// regular traffic away from a fresh 429, while the last rank still lets a fully
// drained or fully throttled pool try one account so the client sees the
// account's own upstream error.
func (a *App) accountRank(acc Account, now time.Time) int {
	if acc.Exhausted {
		return 2
	}
	if until, ok := a.cooling[acc.ID]; ok && now.Before(until) {
		return 1
	}
	return 0
}

// coolDown keeps a rate-limited account out of normal rotation for a short
// window so following requests do not each pay for the same 429.
func (a *App) coolDown(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cooling == nil {
		a.cooling = map[string]time.Time{}
	}
	a.cooling[id] = time.Now().Add(accountCooldown)
}

// clearCooldown returns an account to normal rotation after a success.
func (a *App) clearCooldown(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.cooling, id)
}

// accountOrder lists the enabled accounts in the order the chosen mode tries
// them: saved priority for failover, rotation or credits for balance. Credit
// order puts accounts without a known balance last.
func (a *App) accountOrder(accounts []Account, mode string) []int {
	order := make([]int, 0, len(accounts))
	if mode == AccountModeBalance {
		if a.cfg.SelectByCredits {
			for i := range accounts {
				order = append(order, i)
			}
			sort.SliceStable(order, func(x, y int) bool {
				left, lok := credits(accounts[order[x]])
				right, rok := credits(accounts[order[y]])
				if lok != rok {
					return lok
				}
				return lok && left > right
			})
			return order
		}
		for i := range accounts {
			order = append(order, (a.cursor+i)%len(accounts))
		}
		return order
	}
	for i := range accounts {
		order = append(order, i)
	}
	return order
}

// untried reports whether another enabled account with credits is available to
// this request, which keeps a fully drained pool from walking every account on
// every request after the last one failed.
func (a *App) untried(tried map[string]bool) bool {
	accounts, _ := a.store.enabled()
	for _, acc := range accounts {
		if tried[acc.ID] || acc.Exhausted {
			continue
		}
		return true
	}
	return false
}

// credits reads the last known remaining balance; accounts without one sort last.
func credits(acc Account) (float64, bool) {
	if len(acc.Balance) == 0 {
		return 0, false
	}
	v := number(acc.Balance, "remaining", math.Inf(-1))
	if math.IsInf(v, 0) || math.IsNaN(v) {
		return 0, false
	}
	return v, true
}
