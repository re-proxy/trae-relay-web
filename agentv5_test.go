package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func v5Event(event, data string) string {
	return "event: " + event + "\ndata: " + data + "\n\n"
}

func v5Body(t *testing.T, w *httptest.ResponseRecorder) M {
	t.Helper()
	var out M
	if e := json.Unmarshal(w.Body.Bytes(), &out); e != nil {
		t.Fatalf("response is not JSON: %v %s", e, w.Body.String())
	}
	return out
}

func TestV5RequestAndStream(t *testing.T) {
	a := testApp(t)
	addAccount(t, a, "acc", nil, poolModels("test-model"))
	var calls atomic.Int32
	fixtureWith(t, a, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != v5Path {
			t.Errorf("unexpected upstream path %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		calls.Add(1)
		if got := r.Header.Get("x-ide-version"); got != "3.4.44" {
			t.Errorf("x-ide-version = %q", got)
		}
		if got := r.Header.Get("x-ide-version-code"); got != "20261222" {
			t.Errorf("x-ide-version-code = %q", got)
		}
		if r.Header.Get("x-request-pin") == "" || r.Header.Get("x-requested-at") == "" {
			t.Error("seal headers missing")
		}
		raw, _ := io.ReadAll(r.Body)
		body := unsealAgentV3(t, string(raw), r.Header.Get("x-request-pin"), r.Header.Get("x-requested-at"))
		agent := obj(obj(body["run_context"])["agent"])
		if str(agent, "config_name") != "test-model" || str(agent, "agent_type") != "chat_v3" {
			t.Errorf("agent = %v", agent)
		}
		um := obj(obj(body["input"])["user_message"])
		if !strings.Contains(fmt.Sprint(um["messages"]), "hi") {
			t.Errorf("prompt missing user message: %v", um["messages"])
		}
		if got := str(obj(body["options"]), "reasoning_effort_level"); got != "high" {
			t.Errorf("effort = %q", got)
		}
		fmt.Fprint(w, v5Event("context_config", `{"context_id":"ctx1"}`)+
			v5Event("output_text_delta", `{"delta":"Hel"}`)+
			v5Event("output_text_delta", `{"delta":"lo"}`)+
			v5Event("token_usage", `{"prompt_tokens":12,"completion_tokens":3,"total_tokens":15}`)+
			v5Event("request_completion", `{"status":"completed","finish_reason":"stop"}`))
	})
	w := request(a, "POST", "/v1/chat/completions", chatBody(false), a.store.apiKey(), nil)
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	out := v5Body(t, w)
	msg := obj(obj(list(out["choices"])[0])["message"])
	if msg["content"] != "Hello" {
		t.Fatalf("content = %v", msg["content"])
	}
	usage := obj(out["usage"])
	if number(usage, "prompt_tokens", 0) != 12 || number(usage, "completion_tokens", 0) != 3 {
		t.Errorf("usage = %v", usage)
	}
	if calls.Load() != 1 {
		t.Fatalf("v5 calls = %d", calls.Load())
	}
	if !a.v5Preferred("acc") {
		t.Fatal("successful v5 turn was not remembered")
	}
	w = request(a, "POST", "/v1/chat/completions", chatBody(false), a.store.apiKey(), nil)
	if w.Code != 200 || calls.Load() != 2 {
		t.Fatalf("preferred v5 request failed: %d calls=%d", w.Code, calls.Load())
	}
}

func TestV5ToolSearchAndDeferExecute(t *testing.T) {
	a := testApp(t)
	addAccount(t, a, "acc", nil, poolModels("test-model"))
	var calls atomic.Int32
	fixtureWith(t, a, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != v5Path {
			http.NotFound(w, r)
			return
		}
		n := calls.Add(1)
		raw, _ := io.ReadAll(r.Body)
		body := unsealAgentV3(t, string(raw), r.Header.Get("x-request-pin"), r.Header.Get("x-requested-at"))
		if n == 1 {
			caps := obj(obj(body["run_context"])["capabilities"])
			if got := fmt.Sprint(caps["available_tool_list"]); got != "[ToolSearch DeferExecuteTool]" {
				t.Errorf("available_tool_list = %s", got)
			}
			if len(list(caps["mcp_tools"])) != 1 || len(list(obj(caps["mcp_tool_names"])["client"])) != 1 {
				t.Errorf("tools not declared: %v", caps)
			}
			fmt.Fprint(w, v5Event("context_config", `{"context_id":"ctx1"}`)+
				v5Event("history", `{"history":{"history_id":"h1"}}`)+
				v5Event("tool_call_delta", `{"tool_call_id":"s1","tool_name":"ToolSearch","arguments_delta":"{\"tool_names\":[\"lookup\"]}"}`)+
				v5Event("request_completion", `{"status":"completed","finish_reason":"tool_calls"}`))
			return
		}
		if str(body, "context_id") != "ctx1" || !strings.Contains(fmt.Sprint(body["history_id_list"]), "h1") {
			t.Errorf("continuation lost its context: %v %v", body["context_id"], body["history_id_list"])
		}
		tr := obj(obj(body["input"])["tool_results"])
		results := list(tr["results"])
		if len(results) != 1 || !strings.Contains(fmt.Sprint(obj(results[0])["content"]), "## lookup") {
			t.Errorf("ToolSearch result missing the schema: %v", tr)
		}
		fmt.Fprint(w, v5Event("tool_call_delta", `{"tool_call_id":"c1","tool_name":"DeferExecuteTool","arguments_delta":"{\"toolName\":\"lookup\",\"params\":{\"q\":\"ok\"}}"}`)+
			v5Event("request_completion", `{"status":"completed","finish_reason":"tool_calls"}`))
	})
	req := M{"model": "test-model", "messages": []M{{"role": "user", "content": "look it up"}},
		"tools":  []M{{"type": "function", "function": M{"name": "lookup", "description": "Lookup", "parameters": M{"type": "object", "properties": M{"q": M{"type": "string"}}}}}},
		"stream": false}
	w := request(a, "POST", "/v1/chat/completions", req, a.store.apiKey(), nil)
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	out := v5Body(t, w)
	choice := obj(list(out["choices"])[0])
	msg := obj(choice["message"])
	tools := list(msg["tool_calls"])
	if len(tools) != 1 || choice["finish_reason"] != "tool_calls" {
		t.Fatalf("tool call missing: %v %v", msg, choice["finish_reason"])
	}
	fn := obj(obj(tools[0])["function"])
	if fn["name"] != "lookup" || fn["arguments"] != `{"q":"ok"}` {
		t.Fatalf("unwrapped call wrong: %v", fn)
	}
	if calls.Load() != 2 {
		t.Fatalf("v5 calls = %d", calls.Load())
	}
}

func TestV5FailureFallsBackToV3(t *testing.T) {
	a := testApp(t)
	addAccount(t, a, "acc", nil, poolModels("test-model"))
	var v5calls, legacy atomic.Int32
	fixtureWith(t, a, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == v5Path {
			v5calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(500)
			fmt.Fprint(w, `{"code":5900000,"message":"V5 request failed"}`)
			return
		}
		legacy.Add(1)
		fmt.Fprint(w, "event: output\ndata: {\"content\":\"from v3\"}\n\nevent: done\ndata: {}\n\n")
	})
	w := request(a, "POST", "/v1/chat/completions", chatBody(false), a.store.apiKey(), nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "from v3") {
		t.Fatalf("fallback failed: %d %s", w.Code, w.Body.String())
	}
	if v5calls.Load() != 1 || legacy.Load() != 1 {
		t.Fatalf("v5=%d legacy=%d", v5calls.Load(), legacy.Load())
	}
	if a.v5Preferred("acc") {
		t.Fatal("failed v5 must not be remembered")
	}
}

func TestV5ChatV3ToolsAskSoloAgentFirst(t *testing.T) {
	a := testApp(t)
	addAccount(t, a, "acc", nil, poolModels("test-model"))
	var gotFn []string
	fixtureWith(t, a, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != v5Path {
			http.NotFound(w, r)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		body := unsealAgentV3(t, string(raw), r.Header.Get("x-request-pin"), r.Header.Get("x-requested-at"))
		agent := obj(obj(body["run_context"])["agent"])
		gotFn = append(gotFn, str(agent, "agent_type"))
		fmt.Fprint(w, v5Event("tool_call_delta", `{"tool_call_id":"c1","tool_name":"lookup","arguments_delta":"{\"q\":\"x\"}"}`)+
			v5Event("request_completion", `{"status":"completed","finish_reason":"tool_calls"}`))
	})
	req := M{"model": "test-model", "messages": []M{{"role": "user", "content": "look it up"}},
		"tools":  []M{{"type": "function", "function": M{"name": "lookup", "description": "Lookup", "parameters": M{"type": "object", "properties": M{"q": M{"type": "string"}}}}}},
		"stream": false}
	w := request(a, "POST", "/v1/chat/completions", req, a.store.apiKey(), nil)
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	out := v5Body(t, w)
	choice := obj(list(out["choices"])[0])
	tools := list(obj(choice["message"])["tool_calls"])
	if len(tools) != 1 || choice["finish_reason"] != "tool_calls" {
		t.Fatalf("tool call missing: %v %v", choice, out)
	}
	if fn := obj(obj(tools[0])["function"]); fn["name"] != "lookup" || fn["arguments"] != `{"q":"x"}` {
		t.Fatalf("tool call wrong: %v", fn)
	}
	if len(gotFn) == 0 || gotFn[0] != "solo_agent" {
		t.Fatalf("tool turn did not ask solo_agent first: %v", gotFn)
	}
}

func TestV5SoloAgentRefusedUsesModelFunction(t *testing.T) {
	a := testApp(t)
	addAccount(t, a, "acc", nil, poolModels("test-model"))
	var fns []string
	fixtureWith(t, a, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != v5Path {
			http.NotFound(w, r)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		body := unsealAgentV3(t, string(raw), r.Header.Get("x-request-pin"), r.Header.Get("x-requested-at"))
		fn := str(obj(obj(body["run_context"])["agent"]), "agent_type")
		fns = append(fns, fn)
		if fn == "solo_agent" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(500)
			fmt.Fprint(w, `{"code":5900000,"message":"V5 request failed"}`)
			return
		}
		fmt.Fprint(w, v5Event("output_text_delta", `{"delta":"plain answer"}`)+
			v5Event("request_completion", `{"status":"completed","finish_reason":"stop"}`))
	})
	req := M{"model": "test-model", "messages": []M{{"role": "user", "content": "hi"}},
		"tools":  []M{{"type": "function", "function": M{"name": "lookup", "description": "Lookup", "parameters": M{"type": "object", "properties": M{"q": M{"type": "string"}}}}}},
		"stream": false}
	w := request(a, "POST", "/v1/chat/completions", req, a.store.apiKey(), nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "plain answer") {
		t.Fatalf("fallback to the model's own function failed: %d %s", w.Code, w.Body.String())
	}
	if len(fns) != 2 || fns[0] != "solo_agent" || fns[1] != "chat_v3" {
		t.Fatalf("agent functions tried: %v", fns)
	}
}

func TestV5BuiltinToolIsAnsweredAndContinues(t *testing.T) {
	a := testApp(t)
	addAccount(t, a, "acc", nil, poolModels("test-model"))
	var calls atomic.Int32
	fixtureWith(t, a, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != v5Path {
			http.NotFound(w, r)
			return
		}
		n := calls.Add(1)
		raw, _ := io.ReadAll(r.Body)
		body := unsealAgentV3(t, string(raw), r.Header.Get("x-request-pin"), r.Header.Get("x-requested-at"))
		if n == 1 {
			fmt.Fprint(w, v5Event("context_config", `{"context_id":"ctx1"}`)+
				v5Event("tool_call_delta", `{"tool_call_id":"b1","tool_name":"ExperienceRecall","arguments_delta":"{}"}`)+
				v5Event("request_completion", `{"status":"completed","finish_reason":"stop"}`))
			return
		}
		if str(body, "context_id") != "ctx1" {
			t.Errorf("continuation lost context: %v", body["context_id"])
		}
		results := list(obj(obj(body["input"])["tool_results"])["results"])
		if len(results) != 1 || str(obj(results[0]), "tool_name") != "ExperienceRecall" || !strings.Contains(str(obj(results[0]), "content"), "not available") {
			t.Errorf("builtin tool result wrong: %v", results)
		}
		fmt.Fprint(w, v5Event("tool_call_delta", `{"tool_call_id":"c1","tool_name":"lookup","arguments_delta":"{\"q\":\"x\"}"}`)+
			v5Event("request_completion", `{"status":"completed","finish_reason":"tool_calls"}`))
	})
	req := M{"model": "test-model", "messages": []M{{"role": "user", "content": "look it up"}},
		"tools":  []M{{"type": "function", "function": M{"name": "lookup", "description": "Lookup", "parameters": M{"type": "object", "properties": M{"q": M{"type": "string"}}}}}},
		"stream": false}
	w := request(a, "POST", "/v1/chat/completions", req, a.store.apiKey(), nil)
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	out := v5Body(t, w)
	choice := obj(list(out["choices"])[0])
	tools := list(obj(choice["message"])["tool_calls"])
	if len(tools) != 1 || choice["finish_reason"] != "tool_calls" {
		t.Fatalf("tool call missing after builtin round: %v", out)
	}
	if fn := obj(obj(tools[0])["function"]); fn["name"] != "lookup" || fn["arguments"] != `{"q":"x"}` {
		t.Fatalf("tool call wrong: %v", fn)
	}
	if calls.Load() != 2 {
		t.Fatalf("v5 calls = %d", calls.Load())
	}
}

func TestV5PromptBudgetDropsOldTurns(t *testing.T) {
	big := strings.Repeat("x", 500000)
	tools := []v5Tool{{name: "bash", description: "Run a shell command", schema: `{"type":"object","properties":{"command":{"type":"string"}}}`}}
	messages := []M{
		{"role": "system", "content": "system rules stay"},
		{"role": "user", "content": big},
		{"role": "user", "content": "latest question"},
	}
	prompt := v5FitPrompt(messages, tools)
	if !strings.Contains(prompt, "system rules stay") || !strings.Contains(prompt, "latest question") {
		t.Fatalf("kept turns missing: %q", prompt[:200])
	}
	if !strings.Contains(prompt, v5Omitted) {
		t.Fatal("omitted marker missing")
	}
	if strings.Contains(prompt, strings.Repeat("x", 2000)) {
		t.Fatal("old huge turn was not dropped")
	}
	if got := v5TokenCount(prompt); got > v5InputTokens {
		t.Fatalf("prompt still over budget: %d", got)
	}
}

func TestV5PromptBudgetKeepsTailOfOneHugeMessage(t *testing.T) {
	messages := []M{{"role": "user", "content": "HEAD" + strings.Repeat("y", 600000) + "TAIL"}}
	prompt := v5FitPrompt(messages, nil)
	if v5TokenCount(prompt) > v5InputTokens {
		t.Fatalf("prompt over budget: %d", v5TokenCount(prompt))
	}
	if !strings.Contains(prompt, "TAIL") || !strings.Contains(prompt, v5CutStart) {
		t.Fatalf("tail cut wrong: %q", prompt[:120])
	}
}

func TestV5ToolRuleAppended(t *testing.T) {
	tools := []v5Tool{{name: "bash", description: "Run a shell command", schema: `{"type":"object","properties":{"command":{"type":"string"}}}`}}
	rule := v5ToolRule(tools)
	if !strings.Contains(rule, "[Tool use in this session]") || !strings.Contains(rule, `ToolSearch({"tool_names":["bash"]})`) || !strings.Contains(rule, `"toolName":"bash"`) {
		t.Fatalf("tool rule missing its instructions: %q", rule)
	}
	if v5ToolRule(nil) != "" {
		t.Fatal("no tools, no rule")
	}
}
