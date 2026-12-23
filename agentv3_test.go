package main

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

func TestMain(m *testing.M) {
	// Synthetic fixture only; no real deployment key is needed for unit tests.
	if err := os.Setenv("TRAE_AGENT_V3_KEY", strings.Repeat("a5", 32)); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

func TestAgentV3KeyValidation(t *testing.T) {
	for _, value := range []string{"", "zz", strings.Repeat("ab", 31), strings.Repeat("ab", 32) + "zz"} {
		t.Setenv("TRAE_AGENT_V3_KEY", value)
		if _, _, _, err := agentV3Seal([]byte("{}")); err == nil {
			t.Fatal("expected invalid agent-v3 key to be rejected")
		}
	}
}

func unsealAgentV3(t *testing.T, sealed, pin, at string) M {
	t.Helper()
	salt, e := hex.DecodeString(pin)
	if e != nil || len(salt) != 8 {
		t.Fatalf("bad pin %q: %v", pin, e)
	}
	key, e := agentV3Key()
	if e != nil {
		t.Fatal(e)
	}
	for i := range salt {
		key[i] ^= salt[i]
	}
	block, e := aes.NewCipher(key)
	if e != nil {
		t.Fatal(e)
	}
	aead, e := cipher.NewGCM(block)
	if e != nil {
		t.Fatal(e)
	}
	raw, e := base64.StdEncoding.DecodeString(sealed)
	if e != nil || len(raw) < 13 {
		t.Fatalf("bad sealed body: %v", e)
	}
	plain, e := aead.Open(nil, raw[:12], raw[12:], []byte(at))
	if e != nil {
		t.Fatalf("unseal: %v", e)
	}
	var body M
	if e = json.Unmarshal(plain, &body); e != nil {
		t.Fatal(e)
	}
	return body
}

func TestAgentV3SealRoundTrip(t *testing.T) {
	plain := []byte(`{"hello":"world"}`)
	sealed, pin, at, e := agentV3Seal(plain)
	if e != nil {
		t.Fatal(e)
	}
	if len(pin) != 16 {
		t.Fatalf("pin %q is not 8 bytes of hex", pin)
	}
	if body := unsealAgentV3(t, sealed, pin, at); body["hello"] != "world" {
		t.Fatalf("round trip mismatch: %v", body)
	}
	sealed2, pin2, at2, e := agentV3Seal(plain)
	if e != nil {
		t.Fatal(e)
	}
	if sealed2 == sealed || pin2 == pin || at2 != at {
		t.Fatalf("seal is not randomised: %s %s %s", sealed2, pin2, at2)
	}
}

func agentV3SSE(text string) string {
	return "id:1\nevent: agent_identity\ndata: {\"agent_id\":\"solo_agent\"}\n\n" +
		"id:2\nevent: thought\ndata: {\"thought\":" + strconvQuote(text) + "}\n\n" +
		"id:3\nevent: token_usage\ndata: {\"prompt_tokens\":12,\"completion_tokens\":2,\"total_tokens\":14,\"cache_read_input_tokens\":3}\n\n" +
		"id:4\nevent: turn_completion\ndata: {\"task_completion\":true}\n\n"
}

func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestAgentV3FallbackAndPreference(t *testing.T) {
	a := testApp(t)
	addAccount(t, a, "acc", nil, poolModels("test-model"))
	var legacy, agent atomic.Int32
	fixture(t, a, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == agentV3Path {
			agent.Add(1)
			acc, _ := a.store.find("acc")
			if got, want := r.Header.Get("X-Device-Id"), deviceID15(acc); got != want {
				t.Errorf("device id %q, want %q", got, want)
			}
			if got, want := r.Header.Get("X-Machine-Id"), machineID64(acc); got != want {
				t.Errorf("machine id %q, want %q", got, want)
			}
			if r.Header.Get("User-Agent") != "TraeClient/TTNet" || r.Header.Get("X-Harness") != "1" {
				t.Errorf("agent headers missing: ua=%q harness=%q", r.Header.Get("User-Agent"), r.Header.Get("X-Harness"))
			}
			raw, _ := io.ReadAll(r.Body)
			body := unsealAgentV3(t, string(raw), r.Header.Get("X-Request-Pin"), r.Header.Get("X-Requested-At"))
			if str(body, "agent_type") != "solo_agent" || str(body, "function") != "solo_agent" || str(body, "agent_version") != "v3" {
				t.Errorf("agent body wrong: %v", body)
			}
			if str(body, "config_name") != "test-model" || str(body, "model_name") != "test-model" {
				t.Errorf("agent model key wrong: %v %v", body["config_name"], body["model_name"])
			}
			if !strings.Contains(fmt.Sprint(body["user_input"]), "User: hi") {
				t.Errorf("prompt lost the user message: %v", body["user_input"])
			}
			if str(obj(body["extra"]), "auth_token") != "TOKEN_acc" {
				t.Errorf("agent request did not carry the account token")
			}
			fmt.Fprint(w, agentV3SSE("OK"))
			return
		}
		legacy.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(403)
		fmt.Fprint(w, `{"code":4011,"message":"access_rejected [U002]"}`)
	})
	w := request(a, "POST", "/v1/chat/completions", chatBody(false), a.store.apiKey(), nil)
	if w.Code != 200 {
		t.Fatalf("fallback chat status %d: %s", w.Code, w.Body.String())
	}
	var response M
	if e := json.Unmarshal(w.Body.Bytes(), &response); e != nil {
		t.Fatal(e)
	}
	choice := obj(list(response["choices"])[0])
	msg := obj(choice["message"])
	if msg["content"] != "OK" || choice["finish_reason"] != "stop" {
		t.Fatalf("fallback content wrong: %v %v", msg, choice["finish_reason"])
	}
	usage := obj(response["usage"])
	if number(usage, "prompt_tokens", 0) != 12 || number(usage, "completion_tokens", 0) != 2 {
		t.Fatalf("fallback usage wrong: %v", usage)
	}
	if legacy.Load() != 1 || agent.Load() != 1 {
		t.Fatalf("first request paths: legacy=%d agent=%d", legacy.Load(), agent.Load())
	}
	if !a.agentV3Preferred("acc") {
		t.Fatal("successful agent task was not remembered")
	}
	w = request(a, "POST", "/v1/chat/completions", chatBody(false), a.store.apiKey(), nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "OK") {
		t.Fatalf("preferred agent chat failed: %d %s", w.Code, w.Body.String())
	}
	if legacy.Load() != 1 || agent.Load() != 2 {
		t.Fatalf("preferred request paths: legacy=%d agent=%d", legacy.Load(), agent.Load())
	}
}

func TestAgentV3ToolCallFallback(t *testing.T) {
	a := testApp(t)
	addAccount(t, a, "acc", nil, poolModels("test-model"))
	fixture(t, a, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != agentV3Path {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(403)
			fmt.Fprint(w, `{"code":4011,"message":"access_rejected [U002]"}`)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		body := unsealAgentV3(t, string(raw), r.Header.Get("X-Request-Pin"), r.Header.Get("X-Requested-At"))
		names := obj(body["mcp_tool_name"])
		servers := list(body["mcp_tool_list"])
		if len(servers) != 1 || len(list(names["client"])) != 1 || fmt.Sprint(list(names["client"])[0]) != "lookup" {
			t.Errorf("tools not declared: names=%v servers=%v", names, servers)
		}
		if !strings.Contains(fmt.Sprint(body["user_input"]), "Available tools: lookup.") {
			t.Errorf("tool note missing: %v", body["user_input"])
		}
		fmt.Fprint(w,
			"event: thought\ndata: {\"reasoning_content\":\"thinking\"}\n\n"+
				"event: thought\ndata: {\"thought\":\"Let me call it.\"}\n\n"+
				"event: tool_call\ndata: {\"toolcall_id\":\"call_1\",\"tool_name\":\"run_mcp\",\"arguments\":\"{\\\"args\\\":{\\\"q\\\":\\\"ok\\\"},\\\"server_name\\\":\\\"client\\\",\\\"tool_name\\\":\\\"lookup\\\"}\"}\n\n"+
				"event: token_usage\ndata: {\"prompt_tokens\":20,\"completion_tokens\":5,\"total_tokens\":25}\n\n"+
				"event: token_usage\ndata: {\"prompt_tokens\":25,\"completion_tokens\":3,\"total_tokens\":28}\n\n"+
				"event: turn_completion\ndata: {\"task_completion\":false}\n\n")
	})
	req := M{"model": "test-model", "messages": []M{{"role": "user", "content": "look it up"}},
		"tools":  []M{{"type": "function", "function": M{"name": "lookup", "description": "Lookup", "parameters": M{"type": "object", "properties": M{"q": M{"type": "string"}}}}}},
		"stream": false}
	w := request(a, "POST", "/v1/chat/completions", req, a.store.apiKey(), nil)
	if w.Code != 200 {
		t.Fatalf("tool fallback status %d: %s", w.Code, w.Body.String())
	}
	var response M
	if e := json.Unmarshal(w.Body.Bytes(), &response); e != nil {
		t.Fatal(e)
	}
	choice := obj(list(response["choices"])[0])
	msg := obj(choice["message"])
	tool := obj(list(msg["tool_calls"])[0])
	tfn := obj(tool["function"])
	if choice["finish_reason"] != "tool_calls" || tfn["name"] != "lookup" || tfn["arguments"] != `{"q":"ok"}` {
		t.Fatalf("unwrapped tool call wrong: %v %v", msg, choice["finish_reason"])
	}
	if msg["reasoning_content"] != "thinking" || msg["content"] != "Let me call it." {
		t.Fatalf("reasoning/content wrong: %v", msg)
	}
	if u := obj(response["usage"]); number(u, "completion_tokens", 0) != 8 || number(u, "prompt_tokens", 0) != 20 {
		t.Fatalf("turn usage wrong: %v", u)
	}
}

func TestAgentV3SkipsImageTurns(t *testing.T) {
	a := testApp(t)
	addAccount(t, a, "acc", nil, poolModels("test-model"))
	a.models["acc"].Models[0].Vision = true
	var agent atomic.Int32
	fixture(t, a, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == agentV3Path {
			agent.Add(1)
			fmt.Fprint(w, "event: thought\ndata: {\"thought\":\"unexpected\"}\n\nevent: turn_completion\ndata: {}\n\n")
			return
		}
		fmt.Fprint(w, "event: output\ndata: {\"content\":\"legacy\"}\n\nevent: done\ndata: {}\n\n")
	})
	req := M{"model": "test-model", "messages": []M{{"role": "user", "content": []M{{"type": "text", "text": "look"}, {"type": "image_url", "image_url": M{"url": "data:image/png;base64,AA=="}}}}}, "stream": false}
	w := request(a, "POST", "/v1/chat/completions", req, a.store.apiKey(), nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "legacy") || agent.Load() != 0 {
		t.Fatalf("image turn did not stay on the legacy endpoint: %d %s agent=%d", w.Code, w.Body.String(), agent.Load())
	}
}
