package main

import (
	"context"
	"errors"
	"log"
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
	var lastErr error = errors.New("model_not_available")
	for {
		acc, e := a.pick(ctx, tried)
		if e != nil {
			if len(tried) == 0 {
				return probeUnavailable(e, started)
			}
			break
		}
		tried[acc.ID] = true
		prep, clientFacing, prepErr := a.prepareModel(ctx, acc, M{"model": id}, []M{{"role": "user", "content": probePrompt}}, nil, "", true)
		if prepErr != nil {
			a.release(acc.ID)
			lastErr = prepErr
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
			return M{"ok": true, "model": prep.model.ID, "account": prep.acc.Name, "latency_ms": time.Since(started).Milliseconds(), "reply": text, "finish": result.Finish, "usage": result.Usage}
		}
		// A probe behaves like real traffic: it marks exhausted accounts and
		// cools throttled ones so the console reflects what it just learned.
		a.noteFailure(prep.acc.ID, runErr)
		reason := exhaustionReason(runErr)
		if failureLabel(runErr) == "rate_limited" {
			a.coolDown(prep.acc.ID)
		}
		if reason != "" {
			if _, err := a.store.markExhausted(prep.acc.ID, reason); err != nil {
				log.Printf("storage error: %v", err)
			}
		}
		lastErr = runErr
		if !a.untried(tried) || (reason == "" && !retryableFailure(runErr)) {
			break
		}
	}
	return probeUnavailable(lastErr, started)
}

func probeUnavailable(e error, started time.Time) M {
	if errors.Is(e, errNoAccount) {
		return probeFailure("no_enabled_account", "没有启用的账号", started)
	}
	if errors.Is(e, errPoolBusy) || errors.Is(e, context.DeadlineExceeded) || errors.Is(e, context.Canceled) {
		return probeFailure("probe_timeout", "没有可用账号在限定时间内完成测试", started)
	}
	status, kind, code, message := upstreamFailure(e)
	return M{"ok": false, "error": code, "status": status, "kind": kind, "message": message, "latency_ms": time.Since(started).Milliseconds()}
}

func probeFailure(code, message string, started time.Time) M {
	return M{"ok": false, "error": code, "status": 0, "kind": "probe_error", "message": message, "latency_ms": time.Since(started).Milliseconds()}
}
