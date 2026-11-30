package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
)

// A probe is the smallest real generation the console can send: one short prompt
// resolved through the same account pool as normal traffic, so it proves a model
// actually generates instead of only existing in the catalog.
const (
	probePrompt  = "Reply with the single word OK."
	probeTimeout = 45 * time.Second
)

func (a *App) probeModelAPI(w http.ResponseWriter, r *http.Request) {
	var b struct {
		ID string `json:"id"`
	}
	if decode(w, r, &b) != nil || b.ID == "" || len(b.ID) > 200 {
		fail(w, 400, "invalid_model_id")
		return
	}
	// Two concurrent probes are plenty and keep a stray click from spending a
	// burst of credits.
	select {
	case a.probeGate <- struct{}{}:
		defer func() { <-a.probeGate }()
	default:
		fail(w, 429, "probe_busy")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), probeTimeout)
	defer cancel()
	writeJSON(w, 200, a.probeModel(ctx, b.ID))
}

func (a *App) probeModel(ctx context.Context, id string) M {
	started := time.Now()
	tried := map[string]bool{}
	attempts := []M{}
	var lastErr error = errors.New("model_not_available")
	for {
		acc, e := a.pick(ctx, tried)
		if e != nil {
			if len(tried) == 0 {
				return probeUnavailable(e, started, attempts)
			}
			break
		}
		tried[acc.ID] = true
		prep, clientFacing, prepErr := a.prepareModel(ctx, acc, M{"model": id}, []M{{"role": "user", "content": probePrompt}}, nil, "", true)
		if prepErr != nil {
			a.release(acc.ID)
			lastErr = prepErr
			attempts = append(attempts, probeAttempt(acc, prepErr))
			if clientFacing || !a.untried(tried) {
				break
			}
			continue
		}
		var reply strings.Builder
		result, runErr := a.runUpstream(ctx, prep.acc, prep.body, func(ev Event) error {
			if ev.Kind == "text" {
				reply.WriteString(ev.Text)
			}
			return nil
		})
		a.release(prep.acc.ID)
		if runErr == nil {
			text := strings.TrimSpace(reply.String())
			if len(text) > 80 {
				text = text[:80]
			}
			return M{"ok": true, "model": prep.model.ID, "account": prep.acc.Name, "latency_ms": time.Since(started).Milliseconds(), "reply": text, "finish": result.Finish, "usage": result.Usage, "attempts": attempts}
		}
		// A probe only observes. Marking exhausted accounts or cooling throttled
		// ones here would let one click drain the whole pool over a model-specific
		// rejection, so the probe reports the failures instead of acting on them.
		lastErr = runErr
		attempts = append(attempts, probeAttempt(prep.acc, runErr))
		if !a.untried(tried) || !retryableFailure(runErr) {
			break
		}
	}
	return probeUnavailable(lastErr, started, attempts)
}

// probeAttempt describes one account's rejection for the console.
func probeAttempt(acc Account, e error) M {
	status, kind, code, message := upstreamFailure(e)
	return M{"account": acc.Name, "status": status, "kind": kind, "code": code, "message": message}
}

func probeUnavailable(e error, started time.Time, attempts []M) M {
	if errors.Is(e, errNoAccount) {
		return probeFailure("no_enabled_account", "没有启用的账号", started, attempts)
	}
	if errors.Is(e, errPoolBusy) || errors.Is(e, context.DeadlineExceeded) || errors.Is(e, context.Canceled) {
		return probeFailure("probe_timeout", "没有可用账号在限定时间内完成测试", started, attempts)
	}
	status, kind, code, message := upstreamFailure(e)
	return M{"ok": false, "error": code, "status": status, "kind": kind, "message": message, "latency_ms": time.Since(started).Milliseconds(), "attempts": attempts}
}

func probeFailure(code, message string, started time.Time, attempts []M) M {
	return M{"ok": false, "error": code, "status": 0, "kind": "probe_error", "message": message, "latency_ms": time.Since(started).Milliseconds(), "attempts": attempts}
}
