package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func adminCookie(t *testing.T, a *App) *http.Cookie {
	t.Helper()
	w := request(a, "POST", "/admin/login", M{"password": a.cfg.AdminPassword}, "", nil)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	return w.Result().Cookies()[0]
}
func TestMultipleKeysMigrationAndRevocation(t *testing.T) {
	a := testApp(t)
	legacy := a.store.apiKey()
	cookie := adminCookie(t, a)
	w := request(a, "POST", "/admin/key", M{"action": "create", "name": "workstation"}, "", cookie)
	var issued M
	_ = json.Unmarshal(w.Body.Bytes(), &issued)
	key := str(issued, "api_key")
	if w.Code != 200 || key == "" || !a.store.validKey(key) || !a.store.validKey(legacy) {
		t.Fatal("create broke legacy compatibility")
	}
	w = request(a, "GET", "/admin/state", nil, "", cookie)
	if strings.Contains(w.Body.String(), key) || strings.Contains(w.Body.String(), legacy) {
		t.Fatal("state leaked a key")
	}
	var state M
	_ = json.Unmarshal(w.Body.Bytes(), &state)
	keys := list(state["keys"])
	if len(keys) != 2 {
		t.Fatal(state)
	}
	id := str(obj(keys[1]), "id")
	for _, action := range []string{"disable", "enable", "rename"} {
		w = request(a, "POST", "/admin/key", M{"action": action, "id": id, "name": "renamed"}, "", cookie)
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
		if a.store.validKey(key) != (action != "disable") {
			t.Fatal(action)
		}
	}
	reopened, e := openStore(a.cfg.DataDir, a.cfg.MasterKey)
	if e != nil {
		t.Fatal(e)
	}
	if !reopened.validKey(key) || !reopened.validKey(legacy) {
		t.Fatal("migration not persisted")
	}
	w = request(a, "POST", "/admin/key", M{"action": "delete", "id": "legacy"}, "", cookie)
	if w.Code != 200 || a.store.validKey(legacy) || !a.store.validKey(key) {
		t.Fatal("independent revocation failed")
	}
	w = request(a, "GET", "/v1/status", nil, key, nil)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if w = request(a, "GET", "/admin/state", nil, key, nil); w.Code != 401 {
		t.Fatal("API key grants management")
	}
	w = request(a, "POST", "/admin/key", M{"action": "delete", "id": id}, "", cookie)
	if w.Code != 200 || a.store.validKey(key) {
		t.Fatal("revoked key still accepted")
	}
}

func TestModelBenchmarkMappingPersists(t *testing.T) {
	a := testApp(t)
	cookie := adminCookie(t, a)
	setting := ModelSetting{Effort: "high", BenchmarkID: "aa-model-id", TaskAgentName: "terminal-agent", TaskModelName: "terminal-model"}
	w := request(a, "POST", "/admin/model", M{"id": "upstream-model", "setting": setting}, "", cookie)
	if w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body.String())
	}
	reopened, err := openStore(a.cfg.DataDir, a.cfg.MasterKey)
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.state.Models["upstream-model"]; got.BenchmarkID != setting.BenchmarkID || got.TaskAgentName != setting.TaskAgentName || got.TaskModelName != setting.TaskModelName || got.Effort != setting.Effort {
		t.Fatalf("model mapping was not persisted: %+v", got)
	}
}

func TestEfficiencySettingPersists(t *testing.T) {
	a := testApp(t)
	cookie := adminCookie(t, a)
	w := request(a, "GET", "/admin/state", nil, "", cookie)
	var state M
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &state) != nil || state["efficiency_enabled"] != false {
		t.Fatalf("feature should be disabled by default: %d %s", w.Code, w.Body.String())
	}
	w = request(a, "POST", "/admin/efficiency", M{"enabled": true}, "", cookie)
	if w.Code != http.StatusOK {
		t.Fatalf("cannot enable feature: %d %s", w.Code, w.Body.String())
	}
	reopened, err := openStore(a.cfg.DataDir, a.cfg.MasterKey)
	if err != nil {
		t.Fatal(err)
	}
	if !reopened.state.EfficiencyEnabled {
		t.Fatal("feature setting was not persisted")
	}
}

func TestPersonalBalanceAndMetadataCheck(t *testing.T) {
	a := testApp(t)
	seed(t, a)
	cookie := adminCookie(t, a)
	calls := 0
	fixture(t, a, func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body M
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch r.URL.Path {
		case "/cloudide/api/v3/trae/GetUserInfo":
			writeJSON(w, 200, M{"Result": M{"UserID": "uid"}})
		case "/api/ide/v1/get_detail_param":
			writeJSON(w, 200, M{"config_info_list": []M{{"config_name": "m", "model_detail_list": []M{{"model_name": "m__dev"}}}}})
		case "/trae/api/v2/pay/ide_user_ent_usage":
			if body["require_usage"] != true {
				t.Error(body)
			}
			writeJSON(w, 200, M{"usage_summary": M{"total_amount": "100.5", "consumed_amount": "12.25"}, "ide_credits": 999})
		default:
			t.Error("unexpected or billable endpoint", r.URL.Path)
			w.WriteHeader(400)
		}
	})
	w := request(a, "POST", "/admin/account/check", M{"id": "acc"}, "", cookie)
	var result M
	_ = json.Unmarshal(w.Body.Bytes(), &result)
	if w.Code != 200 || result["ok"] != true || result["mode"] != "metadata_only" || number(result, "model_count", 0) != 1 {
		t.Fatal(w.Body.String())
	}
	w = request(a, "POST", "/admin/account/balance", M{"id": "acc"}, "", cookie)
	_ = json.Unmarshal(w.Body.Bytes(), &result)
	if result["ok"] != true || number(result, "remaining", 0) != 88.25 {
		t.Fatal(w.Body.String())
	}
	if calls != 4 {
		t.Fatal(calls)
	}
	reopened, e := openStore(a.cfg.DataDir, a.cfg.MasterKey)
	if e != nil {
		t.Fatal(e)
	}
	acc, _ := reopened.active()
	if acc.Check["ok"] != true || number(acc.Balance, "remaining", 0) != 88.25 {
		t.Fatal("diagnostics not persisted")
	}
}
func TestBalanceParsingAndFailures(t *testing.T) {
	for _, tc := range []struct {
		json string
		want float64
	}{
		{`{"data":{"credits_remain_info":{"available_amount":"2.5"}}}`, 2.5},
		{`{"usage_summary":{"remaining_amount":0},"ide_credits":100}`, 0},
		{`{"user_entitlement_pack_list":[{"expire_time":1,"entitlement_base_info":{"quota":{"credits_limit":999}}},{"entitlement_base_info":{"quota":{"credits_limit":40}},"usage":{"credits_amount":12}}]}`, 28},
	} {
		var m M
		_ = json.Unmarshal([]byte(tc.json), &m)
		got, ok := findBalance(m)
		if !ok || got != tc.want {
			t.Fatal(tc.json, got, ok)
		}
	}
	var invalid M
	_ = json.Unmarshal([]byte(`{"usage_summary":{"remaining_amount":"NaN"}}`), &invalid)
	if _, ok := findBalance(invalid); ok {
		t.Fatal("accepted nonfinite balance")
	}
	a := testApp(t)
	seed(t, a)
	cookie := adminCookie(t, a)
	fixture(t, a, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) })
	w := request(a, "POST", "/admin/account/check", M{"id": "acc"}, "", cookie)
	if !strings.Contains(w.Body.String(), `"ok":false`) || !strings.Contains(w.Body.String(), "upstream_http_401") {
		t.Fatal(w.Body.String())
	}
	w = request(a, "POST", "/admin/account/balance", M{"id": "missing"}, "", cookie)
	if w.Code != 404 {
		t.Fatal(w.Code)
	}
}
func TestEnterpriseQuotaIsNotRemainingBalance(t *testing.T) {
	a := testApp(t)
	fixture(t, a, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cloudide/api/v3/trae/GetUserInfo":
			writeJSON(w, 200, M{"code": 0, "HostInfo": M{"Api": enterpriseHost}, "Data": M{"UserInfo": M{"Scope": "saas", "UserID": "u", "TenantID": "t"}}, "Attributes": M{"currency_pricing": M{"Enable": true}}})
		case "/trae/gtm/tob/api/v1/config/plan_attribute":
			writeJSON(w, 200, M{"code": 0, "Data": M{"Attributes": []M{{"Attribute": "currency_pricing", "Enable": true, "Value": 1000}}}})
		default:
			t.Error(r.URL.Path)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	result, e := a.queryBalance(ctx, Account{Scope: "saas", UserID: "u", TenantID: "t"})
	if e != nil || result["remaining"] != nil || number(result, "plan_quota", 0) != 1000 {
		t.Fatal(result, e)
	}
}

func TestAdminPasswordOnlyRequiresNonEmpty(t *testing.T) {
	cfg := Config{AdminPassword: "a", MasterKey: base64Key(), DataDir: t.TempDir(), Concurrency: 2, Timeout: 5 * time.Second, Version: "3.4.0", VersionCode: "20260919"}
	a, e := newApp(cfg)
	if e != nil {
		t.Fatal(e)
	}
	if w := request(a, "POST", "/admin/login", M{"password": "a"}, "", nil); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := request(a, "POST", "/admin/login", M{"password": "b"}, "", nil); w.Code != 401 {
		t.Fatal(w.Code)
	}
	cfg.AdminPassword = ""
	if _, e := newApp(cfg); e == nil {
		t.Fatal("empty admin password must be rejected")
	}
}

func TestAccountModePriorityAndRecoveryControls(t *testing.T) {
	a := testApp(t)
	addAccount(t, a, "first", nil, poolModels("m1"))
	addAccount(t, a, "second", nil, poolModels("m1"))
	cookie := adminCookie(t, a)
	w := request(a, "GET", "/admin/state", nil, "", cookie)
	var state M
	_ = json.Unmarshal(w.Body.Bytes(), &state)
	if state["account_mode"] != AccountModeFailover || len(list(state["accounts"])) != 2 {
		t.Fatalf("state did not report the pool: %s", w.Body.String())
	}
	w = request(a, "POST", "/admin/account-mode", M{"mode": AccountModeBalance}, "", cookie)
	if w.Code != 200 || a.poolMode() != AccountModeBalance {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if w = request(a, "POST", "/admin/account-mode", M{"mode": "round_robin"}, "", cookie); w.Code != 400 {
		t.Fatalf("accepted invalid mode: %s", w.Body.String())
	}
	// Enabling one account no longer disables the others.
	w = request(a, "POST", "/admin/account", M{"id": "first", "action": "enable"}, "", cookie)
	enabled := 0
	for _, acc := range a.store.all() {
		if acc.Enabled {
			enabled++
		}
	}
	if w.Code != 200 || enabled != 2 {
		t.Fatalf("%d enabled=%d %s", w.Code, enabled, w.Body.String())
	}
	// Priority is the saved account order.
	w = request(a, "POST", "/admin/account", M{"id": "second", "action": "move", "delta": -1}, "", cookie)
	if w.Code != 200 || a.store.all()[0].ID != "second" {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if w = request(a, "POST", "/admin/account", M{"id": "second", "action": "move", "delta": 5}, "", cookie); w.Code != 400 {
		t.Fatalf("accepted invalid delta: %s", w.Body.String())
	}
	w = request(a, "POST", "/admin/account", M{"id": "first", "action": "top"}, "", cookie)
	if w.Code != 200 || a.store.all()[0].ID != "first" {
		t.Fatalf("jump to front failed: %d %s", w.Code, w.Body.String())
	}
	// A marked account can re-enter the pool without waiting for a balance query.
	if ok, e := a.store.markExhausted("second", "quota_exhausted"); e != nil || !ok {
		t.Fatal(e)
	}
	w = request(a, "POST", "/admin/account", M{"id": "second", "action": "recover"}, "", cookie)
	recovered, _ := a.store.find("second")
	if w.Code != 200 || recovered.Exhausted || recovered.ExhaustReason != "" || recovered.ExhaustedAt != 0 {
		t.Fatalf("%d %+v %s", w.Code, recovered, w.Body.String())
	}
	if w = request(a, "POST", "/admin/account", M{"id": "missing", "action": "recover"}, "", cookie); w.Code != 404 {
		t.Fatalf("%s", w.Body.String())
	}
	// The state payload exposes the mark so the console can show it.
	if ok, e := a.store.markExhausted("first", "auth_failed"); e != nil || !ok {
		t.Fatal(e)
	}
	w = request(a, "GET", "/admin/state", nil, "", cookie)
	_ = json.Unmarshal(w.Body.Bytes(), &state)
	marked := false
	for _, raw := range list(state["accounts"]) {
		item := obj(raw)
		if str(item, "id") == "first" && item["exhausted"] == true && str(item, "exhaust_reason") == "auth_failed" {
			marked = true
		}
	}
	if !marked {
		t.Fatalf("state hid the exhaustion: %s", w.Body.String())
	}
}

func TestPositiveBalanceClearsExhaustion(t *testing.T) {
	a := testApp(t)
	seed(t, a)
	cookie := adminCookie(t, a)
	if ok, e := a.store.markExhausted("acc", "quota_exhausted"); e != nil || !ok {
		t.Fatal(e)
	}
	fixture(t, a, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, M{"data": M{"credits_remain_info": M{"available_amount": "5"}}})
	})
	if w := request(a, "POST", "/admin/balance/refresh", M{}, "", cookie); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if acc, _ := a.store.find("acc"); acc.Exhausted || acc.ExhaustReason != "" {
		t.Fatalf("positive balance did not clear the mark: %+v", acc)
	}
}

func TestAccountRoutingChangesDuringTraffic(t *testing.T) {
	a := testApp(t)
	addAccount(t, a, "first", nil, poolModels("m1"))
	addAccount(t, a, "second", nil, poolModels("m1"))
	cookie := adminCookie(t, a)
	a.mu.Lock()
	a.busy["first"] = 1
	a.mu.Unlock()
	// Steering new picks stays available while a request is running.
	w := request(a, "POST", "/admin/account", M{"id": "second", "action": "disable"}, "", cookie)
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if acc, _ := a.store.find("second"); acc.Enabled {
		t.Fatal("disable not applied mid-flight")
	}
	// Deleting credentials a running request still uses is refused.
	if w = request(a, "POST", "/admin/account", M{"id": "first", "action": "delete"}, "", cookie); w.Code != 409 {
		t.Fatalf("delete during traffic: %d %s", w.Code, w.Body.String())
	}
	w = request(a, "GET", "/admin/state", nil, "", cookie)
	var state M
	_ = json.Unmarshal(w.Body.Bytes(), &state)
	busy := 0.0
	for _, raw := range list(state["accounts"]) {
		item := obj(raw)
		if str(item, "id") == "first" {
			busy = number(item, "busy", 0)
		}
	}
	if busy != 1 || number(state, "max_concurrent", 0) != 2 {
		t.Fatalf("state did not expose load: %s", w.Body.String())
	}
	a.mu.Lock()
	delete(a.busy, "first")
	a.mu.Unlock()
	if w = request(a, "POST", "/admin/account", M{"id": "first", "action": "delete"}, "", cookie); w.Code != 200 {
		t.Fatalf("idle delete refused: %d %s", w.Code, w.Body.String())
	}
}

func TestModelProbeGeneratesMinimalReply(t *testing.T) {
	a := testApp(t)
	seed(t, a)
	cookie := adminCookie(t, a)
	var upstream M
	fixture(t, a, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&upstream)
		fmt.Fprint(w, "event: output\ndata: {\"content\":\"OK\"}\n\nevent: done\ndata: {\"finish_reason\":\"stop\"}\n\n")
	})
	w := request(a, "POST", "/admin/model/test", M{"id": "test-model"}, "", cookie)
	var out M
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if w.Code != 200 || out["ok"] != true || !strings.Contains(str(out, "reply"), "OK") || number(out, "latency_ms", -1) < 0 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if str(out, "account") != "Personal" || str(out, "model") != "test-model" {
		t.Fatalf("identity missing: %s", w.Body.String())
	}
	// The probe is a real minimal turn: one user message and the resolved catalog id.
	if str(upstream, "config_name") != "test-model" || len(list(upstream["messages"])) != 1 {
		t.Fatalf("unexpected upstream body: %v", upstream)
	}
	if w = request(a, "POST", "/admin/model/test", M{"id": ""}, "", cookie); w.Code != 400 {
		t.Fatalf("empty id accepted: %d", w.Code)
	}
}

func TestModelProbeReportsFailureAndFailsOver(t *testing.T) {
	a := testAppConfig(t, Config{})
	addAccount(t, a, "primary", nil, poolModels("test-model"))
	addAccount(t, a, "secondary", nil, poolModels("test-model"))
	cookie := adminCookie(t, a)
	fixture(t, a, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Cloud-IDE-JWT TOKEN_primary" {
			fmt.Fprint(w, "event: error\ndata: {\"code\":1005,\"message\":\"no quota left\"}\n\n")
			return
		}
		fmt.Fprint(w, "event: output\ndata: {\"content\":\"OK\"}\n\nevent: done\ndata: {}\n\n")
	})
	w := request(a, "POST", "/admin/model/test", M{"id": "test-model"}, "", cookie)
	var out M
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if out["ok"] != true || str(out, "account") != "secondary" {
		t.Fatalf("probe did not fail over: %s", w.Body.String())
	}
	// Probing is diagnostic only: a failed attempt must not drain or cool an
	// account, otherwise one click could mark the whole pool exhausted.
	if acc, _ := a.store.find("primary"); acc.Exhausted || acc.ExhaustReason != "" {
		t.Fatalf("probe mutated the pool: %+v", acc)
	}
	a.mu.Lock()
	_, cooling := a.cooling["primary"]
	a.mu.Unlock()
	if cooling {
		t.Fatal("probe cooled an account")
	}

	// A pool that only has the drained account reports the upstream reason.
	b := testApp(t)
	seed(t, b)
	cookie = adminCookie(t, b)
	fixture(t, b, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "event: error\ndata: {\"code\":1005,\"message\":\"no quota left\"}\n\n")
	})
	w = request(b, "POST", "/admin/model/test", M{"id": "test-model"}, "", cookie)
	out = M{}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if w.Code != 200 || out["ok"] != false || str(out, "error") != "upstream_insufficient_quota" || !strings.Contains(str(out, "message"), "no quota") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}

func TestModelProbeUnknownModel(t *testing.T) {
	a := testApp(t)
	seed(t, a)
	cookie := adminCookie(t, a)
	w := request(a, "POST", "/admin/model/test", M{"id": "missing-model"}, "", cookie)
	var out M
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if w.Code != 200 || out["ok"] != false || str(out, "error") != "model_not_available" {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}

func TestModelProbeFailureLeavesEveryAccountUsable(t *testing.T) {
	a := testAppConfig(t, Config{})
	addAccount(t, a, "primary", nil, poolModels("test-model"))
	addAccount(t, a, "secondary", nil, poolModels("test-model"))
	cookie := adminCookie(t, a)
	fixture(t, a, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "event: error\ndata: {\"code\":1005,\"message\":\"no quota left\"}\n\n")
	})
	w := request(a, "POST", "/admin/model/test", M{"id": "test-model"}, "", cookie)
	var out M
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if w.Code != 200 || out["ok"] != false || str(out, "error") != "upstream_insufficient_quota" {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	attempts := list(out["attempts"])
	if len(attempts) != 2 {
		t.Fatalf("expected both accounts to be tried: %s", w.Body.String())
	}
	for _, raw := range attempts {
		if str(obj(raw), "code") != "upstream_insufficient_quota" || str(obj(raw), "account") == "" {
			t.Fatalf("missing attempt detail: %s", w.Body.String())
		}
	}
	for _, id := range []string{"primary", "secondary"} {
		if acc, _ := a.store.find(id); acc.Exhausted {
			t.Fatalf("probe marked %s exhausted: %+v", id, acc)
		}
	}
	if next, e := a.pick(context.Background(), nil); e != nil || next.ID != "primary" {
		t.Fatalf("pool lost its priority after a failed probe: %v %v", next.ID, e)
	}
}

func TestBulkRecoveryClearsEveryMark(t *testing.T) {
	a := testApp(t)
	addAccount(t, a, "first", nil, poolModels("m1"))
	addAccount(t, a, "second", nil, poolModels("m1"))
	cookie := adminCookie(t, a)
	for _, id := range []string{"first", "second"} {
		if ok, e := a.store.markExhausted(id, "quota_exhausted"); e != nil || !ok {
			t.Fatal(e)
		}
	}
	w := request(a, "POST", "/admin/account", M{"action": "recover-all"}, "", cookie)
	var out M
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if w.Code != 200 || number(out, "recovered", 0) != 2 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	for _, id := range []string{"first", "second"} {
		acc, _ := a.store.find(id)
		if acc.Exhausted || acc.ExhaustReason != "" || acc.ExhaustedAt != 0 {
			t.Fatalf("mark survived for %s: %+v", id, acc)
		}
	}
	// A second call is a no-op rather than an error.
	w = request(a, "POST", "/admin/account", M{"action": "recover-all"}, "", cookie)
	out = M{}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if w.Code != 200 || number(out, "recovered", -1) != 0 {
		t.Fatalf("repeat recovery: %d %s", w.Code, w.Body.String())
	}
}
