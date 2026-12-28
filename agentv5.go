package main

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Trae CN 3.4.44 chats on POST /api/agent/v5/generate. The v3 endpoints this
// relay used before (llm_utils_chat, create_agent_task) answer code 4011
// "access_rejected [U002]" to third-party callers while the official app keeps
// working, so the turn is asked on v5 first and falls back to the v3 chain
// when v5 refuses. The body is sealed the same way as agent-v3; the template
// is the client's own agent-run envelope.
//
//go:embed v5template.json
var v5TemplateText string

const (
	v5Path        = "/api/agent/v5/generate"
	v5Version     = "3.4.44"
	v5VersionCode = "20261222"
	v5AppID       = agentV3AppID
	v5PreferFor   = time.Hour
	// A round that makes no progress for this long is ended as an error, the
	// way some models stay on progress_notice forever.
	v5Stall       = 120 * time.Second
	v5MaxRounds   = 10
	v5RefererHost = "https://trae-api-cn.mchost.guru"
)

var v5Alias = map[string]string{
	"Doubao_1_6":      "Doubao-Seed-Code",
	"doubao-for-auto": "Doubao-Seed-Code",
}

var v5ProgressEvents = map[string]bool{
	"output_text_delta": true, "reasoning_delta": true, "tool_call_delta": true,
	"request_completion": true, "error": true, "token_usage": true,
}

// v5Level maps the relay's effort names to the levels v5 takes. v5 names the
// top level "extra_high".
func v5Level(effort string) string {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "max", "xhigh", "extra_high":
		return "extra_high"
	case "low", "light", "minimal":
		return "light"
	default:
		return "high"
	}
}

func (a *App) v5Headers(req *http.Request, acc Account, pin, at string) {
	h := req.Header
	token := acc.Token
	trace, span := randomHex(16), randomHex(8)
	h.Set("Content-Type", "application/json")
	h.Set("Accept", "*/*")
	h.Set("User-Agent", "TraeClient/TTNet")
	h.Set("Authorization", "Cloud-IDE-JWT "+token)
	h.Set("x-ide-token", token)
	h.Set("app-version", v5Version)
	h.Set("package-type", "stable_cn")
	h.Set("x-app-id", v5AppID)
	h.Set("x-app-version", v5Version)
	h.Set("x-app-version-code", v5VersionCode)
	h.Set("x-ide-version", v5Version)
	h.Set("x-ide-version-code", v5VersionCode)
	h.Set("x-ide-version-type", "stable")
	h.Set("x-device-id", deviceID15(acc))
	h.Set("x-device-brand", "All Series")
	h.Set("x-device-cpu", "Intel")
	h.Set("x-device-type", "windows")
	h.Set("x-machine-id", machineID64(acc))
	h.Set("x-os-version", "Windows 11 Pro")
	h.Set("x-user-region", "CN")
	h.Set("x-harness", "1")
	h.Set("x-bridge-transport", "aha")
	h.Set("x-agent-host-type", "0")
	h.Set("x-lgw-req-sdk-type", "3")
	h.Set("x-trae-exec-review-capability", "exec_review_v1")
	h.Set("x-custom-trace-id", trace)
	h.Set("traceparent", "00-"+trace+"-"+span+"-01")
	h.Set("x-flow-traceparent", "04-"+trace+"-"+span+"-01")
	h.Set("x-request-id", "req_"+randomID())
	h.Set("x-trae-request-id", "req_"+randomHex(12))
	h.Set("x-lscbd-aid", "787976")
	h.Set("x-ss-dp", "787976")
	h.Set("x-lscbd-platform", "windows")
	h.Set("x-ahanet-timeout", "86400")
	h.Set("x-tt-trace-id", "00-"+trace+span+"-"+trace+span[:6]+"-01")
	h.Set("referer", v5RefererHost+v5Path)
	h.Set("x-request-pin", pin)
	h.Set("x-requested-at", at)
	h.Set("x-requested-at-ms", strconv.FormatInt(time.Now().UnixMilli(), 10))
}

type v5Tool struct {
	name, description, schema string
}

// v5Tools reads the client's OpenAI tool declarations in the order they were
// given. Duplicate names are kept once.
func v5Tools(tools []M) []v5Tool {
	seen := map[string]bool{}
	out := []v5Tool{}
	for _, t := range tools {
		f := obj(t["function"])
		name := strings.TrimSpace(str(f, "name"))
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		schema := f["parameters"]
		schemaText := ""
		if s, ok := schema.(string); ok {
			schemaText = s
		} else if schema != nil {
			if b, e := json.Marshal(schema); e == nil {
				schemaText = string(b)
			}
		}
		if schemaText == "" {
			schemaText = `{"type":"object","properties":{}}`
		}
		out = append(out, v5Tool{name: name, description: str(f, "description"), schema: schemaText})
	}
	return out
}

// v5Prompt is the conversation as the single prompt v5 takes: the system's
// text first, then the flattened turns.
func v5Prompt(messages []M) string {
	prompt, system := agentV3Flatten(messages)
	if system != "" {
		return system + "\n\n" + prompt
	}
	return prompt
}

type v5Prepared struct {
	body     M
	declared map[string]bool
	tools    []v5Tool
}

func (p *v5Prepared) declares(name string) bool {
	if p.declared[name] {
		return true
	}
	for k := range p.declared {
		if strings.EqualFold(k, name) {
			return true
		}
	}
	return false
}

// v5AgentFns lists the agent functions to ask on v5 for this turn. Trae CN's
// v5 bridges the client's tools only on the solo_agent turn (ToolSearch /
// DeferExecuteTool); the chat_v3 turn is its read-only Chat Mode and knows no
// client tools. So a turn that declares tools is asked as solo_agent first,
// then under the function that listed the model, which v5 takes when it
// refuses the model as solo_agent.
func v5AgentFns(chat M) []string {
	orig := strings.TrimSpace(str(chat, "function"))
	if orig == "" {
		orig = "solo_agent"
	}
	if len(mapList(chat["tools"])) > 0 && orig != "solo_agent" {
		return []string{"solo_agent", orig}
	}
	return []string{orig}
}

// v5 compacts a prompt past roughly 190k input tokens, and with a flattened
// conversation (`history_id_list: []`, nothing on the server to compact) answers
// `request_completion: {"status":"compaction_required"}`, ending the turn with
// no answer. Keep the flattened prompt under 180k tokens: the oldest turns are
// dropped (the first message kept beside the newest when it fits), and when a
// single message is over budget its tail is kept.
const (
	v5InputTokens = 180000
	v5Omitted     = "[Earlier messages were omitted.]"
	v5CutStart    = "[The start of this message was omitted.]\n"
)

// v5CharCost is the rough token cost of one character: about 0.6 for CJK and
// 0.4 for ASCII prose, code, JSON and tool output. It errs high so a fitted
// prompt stays under v5's compaction threshold.
func v5CharCost(r rune) float64 {
	switch {
	case r >= 0x2e80 && r <= 0x9fff, r >= 0xf900 && r <= 0xfaff, r >= 0xfe30 && r <= 0xfe4f, r >= 0xff00 && r <= 0xffef:
		return 0.6
	}
	return 0.4
}

func v5TokenCount(s string) int {
	n := 0.0
	for _, r := range s {
		n += v5CharCost(r)
	}
	return int(math.Ceil(n))
}

// v5Tail returns the end of s whose estimated tokens fit in budget.
func v5Tail(s string, budget int) string {
	r := []rune(s)
	i, left := len(r), budget
	for i > 0 {
		c := v5CharCost(r[i-1])
		if float64(left)-c < 0 {
			break
		}
		left -= int(math.Ceil(c))
		i--
	}
	return string(r[i:])
}

// v5Whole is the prompt a message list flattens to: system text first, then
// the turns, exactly as v5Prompt would send it.
func v5Whole(messages []M) string {
	p, s := agentV3Flatten(messages)
	if s != "" {
		return s + "\n\n" + p
	}
	return p
}

func v5IsSystemRole(m M) bool {
	r := strings.ToLower(str(m, "role"))
	return r == "system" || r == "developer"
}

// v5ToolsText is the tool schema text counted against the prompt budget;
// schemas also ride the request as mcp_tools.
func v5ToolsText(tools []v5Tool) string {
	arr := make([]M, 0, len(tools))
	for _, t := range tools {
		var params any
		_ = json.Unmarshal([]byte(t.schema), &params)
		arr = append(arr, M{"name": t.name, "description": t.description, "parameters": params})
	}
	return string(mustJSON(arr))
}

// v5FitPrompt returns the flattened conversation within the v5 token budget:
// all system messages stay, the newest turns are kept, the first message (the
// task) is kept when it fits, and older turns are replaced by a marker. When
// even one message is over budget its tail is kept.
func v5FitPrompt(messages []M, tools []v5Tool) string {
	all := v5Prompt(messages)
	budget := v5InputTokens - int(math.Ceil(float64(v5TokenCount(v5ToolsText(tools)))*0.35)) - 200
	if budget < v5InputTokens/4 {
		budget = v5InputTokens / 4
	}
	if v5TokenCount(all) <= budget || len(messages) == 0 {
		return all
	}
	sys, rest := []M{}, []M{}
	for _, m := range messages {
		if v5IsSystemRole(m) {
			sys = append(sys, m)
		} else {
			rest = append(rest, m)
		}
	}
	cost := func(m M) int { return v5TokenCount(v5Prompt([]M{m})) + 10 }
	costs := make([]int, len(rest))
	for i := range rest {
		costs[i] = cost(rest[i])
	}
	left := budget - 10
	for _, m := range sys {
		left -= cost(m)
	}
	first := len(rest) > 1 && costs[0] <= left/4
	if first {
		left -= costs[0]
	}
	from := len(rest)
	for from > 0 && (!first || from > 1) && costs[from-1] <= left {
		left -= costs[from-1]
		from--
	}
	if len(rest) > 0 && from == len(rest) {
		from--
	}
	kept := func() []M {
		out := make([]M, 0, len(sys)+len(rest)+1)
		out = append(out, sys...)
		if from > 0 && (!first || from > 1) {
			out = append(out, M{"role": "system", "content": v5Omitted})
		}
		if first {
			out = append(out, rest[0])
		}
		out = append(out, rest[from:]...)
		return out
	}
	outMsgs := kept()
	out := v5Whole(outMsgs)
	for over := v5TokenCount(out) - budget; over > 0 && (first || from < len(rest)-1); over = v5TokenCount(out) - budget {
		if from == len(rest)-1 {
			first = false
		}
		for over > 0 && from < len(rest)-1 {
			over -= costs[from]
			from++
		}
		outMsgs = kept()
		out = v5Whole(outMsgs)
	}
	if v5TokenCount(out) <= budget {
		return out
	}
	p, s := agentV3Flatten(outMsgs)
	if s != "" && v5TokenCount(s) <= budget/2 {
		return s + "\n\n" + v5CutStart + v5Tail(p, budget-v5TokenCount(s)-20)
	}
	return v5CutStart + v5Tail(v5Whole(outMsgs), budget-20)
}

// v5ToolRule is the two-step tool protocol v5 expects, appended when the chat
// declares tools. v5 loads the declared tools on demand and refuses a call
// made by a bare tool name (no tool_call_delta is sent, and the turn ends
// finish_reason tool_calls with nothing for the client to run). On a long
// flattened history full of earlier "[Assistant called tool ...]" records the
// model sometimes imitates that bare form and the client sees a turn with no
// tool call; this rule keeps every tool call in the ToolSearch ->
// DeferExecuteTool form.
func v5ToolRule(tools []v5Tool) string {
	if len(tools) == 0 {
		return ""
	}
	name := strings.TrimSpace(tools[0].name)
	if name == "" {
		name = "ToolName"
	}
	params := "{...}"
	var schema M
	if json.Unmarshal([]byte(tools[0].schema), &schema) == nil {
		for k := range obj(schema["properties"]) {
			params = fmt.Sprintf("{\"%s\":\"...\"}", k)
			break
		}
	}
	return "\n\n[Tool use in this session]\n" +
		"The tools of this session are loaded on demand: to use any tool you call ToolSearch first and then DeferExecuteTool, in exactly this form:\n" +
		"1. ToolSearch({\"tool_names\":[\"<ToolName>\"]})\n" +
		"2. DeferExecuteTool({\"toolName\":\"<ToolName>\",\"params\":{<arguments of the tool>}})\n" +
		fmt.Sprintf("Example: for the tool named %s, call ToolSearch({\"tool_names\":[\"%s\"]}) and then DeferExecuteTool({\"toolName\":\"%s\",\"params\":%s}).\n", name, name, name, params) +
		"Every tool call goes through ToolSearch first and then DeferExecuteTool, even when the conversation above shows earlier tool calls in another form. Never write a tool call as plain text, and never end your turn with only a description of what you intend to do. If the task needs a tool, finish this turn with the DeferExecuteTool call."
}

// v5Prepare fills the client's agent-run template for one chat request.
func (a *App) v5Prepare(acc Account, chat M) (*v5Prepared, error) {
	messages := mapList(chat["messages"])
	tools := v5Tools(mapList(chat["tools"]))
	prompt := v5FitPrompt(messages, tools)
	if strings.TrimSpace(prompt) == "" {
		return nil, errors.New("agent_v5_empty_prompt")
	}
	if len(tools) > 0 {
		prompt += v5ToolRule(tools)
	}
	var t M
	if e := json.Unmarshal([]byte(v5TemplateText), &t); e != nil {
		return nil, e
	}
	umid := randomHex(12)
	t["turn"] = M{
		"user_message_id": umid,
		"conversation_id": strings.ReplaceAll(randomID(), "-", ""),
		"agent_run_id":    "arun_" + randomHex(10),
	}
	cfg := strings.TrimSpace(str(chat, "config_name"))
	if alias, ok := v5Alias[cfg]; ok {
		cfg = alias
	}
	if cfg == "" {
		return nil, errors.New("agent_v5_model_missing")
	}
	runContext := obj(t["run_context"])
	agent := obj(runContext["agent"])
	agent["model_name"] = cfg
	agent["config_name"] = cfg
	// v5 routes by the agent the request is made as: the function that listed
	// the model names it, as on v3.
	if fn := strings.TrimSpace(str(chat, "function")); fn != "" {
		agent["agent_type"] = fn
		agent["agent_id"] = fn
		agent["function"] = fn
		if fn == "solo_agent" {
			agent["agent_name"] = "Agent"
		} else {
			agent["agent_name"] = fn
		}
	}
	obj(t["options"])["reasoning_effort_level"] = v5Level(str(chat, "reasoning_effort"))

	um := obj(obj(t["input"])["user_message"])
	um["messages"] = []M{{"type": "text", "text_content": prompt}}
	um["skill_list_changed"] = false
	materials := obj(um["materials"])
	materials["chat_memory_context"] = M{"user_profile": nil, "project_memory": nil, "recent_topics": []any{}}
	materials["session_initial_items"] = nil
	t["history_id_list"] = []any{}

	rc := obj(obj(obj(runContext["base_render_context"])["render_context"]))
	var v M
	if e := json.Unmarshal([]byte(str(rc, "variables")), &v); e != nil {
		return nil, e
	}
	bj := time.Now().In(time.FixedZone("CST", 8*3600))
	v["input"] = prompt
	v["raw_input"] = prompt
	v["conversation_name"] = "New chat"
	v["date"] = bj.Format("2006-01-02")
	v["current_time"] = bj.Format("20060102 15:04:05, Monday")
	v["unique_user_id"] = deviceID15(acc)
	v["external_memory_context"] = string(mustJSON(M{
		"schemaVersion": 1, "requestId": umid, "settingsRevision": 0,
		"enabled": false, "status": "disabled", "text": "",
	}))
	for _, k := range []string{
		"workspace_folder", "workspace_folders", "workspace_path", "workspace_id",
		"project_name", "project_id_for_chat_memory", "project_chat_memory_folder",
		"chat_memory_folder", "user_data_dir", "upload_dir",
		"global_rule", "workspace_rule", "environment_context", "runtime_environment_context",
	} {
		v[k] = ""
	}
	v["home_dir"] = "/root"
	rc["variables"] = string(mustJSON(v))

	capabilities := obj(runContext["capabilities"])
	declared := map[string]bool{}
	if len(tools) > 0 {
		names := make([]string, 0, len(tools))
		items := make([]M, 0, len(tools))
		for _, tool := range tools {
			declared[tool.name] = true
			names = append(names, tool.name)
			items = append(items, M{
				"name": tool.name, "label": nil, "full_label": tool.name,
				"description": tool.description, "input_schema": tool.schema,
			})
		}
		capabilities["available_tool_list"] = []string{"ToolSearch", "DeferExecuteTool"}
		capabilities["mcp_tool_names"] = M{"client": names}
		capabilities["mcp_tools"] = []M{{
			"server_name": "client", "server_label": nil, "description": nil,
			"defer_loading_server_name": "client", "tools": items,
		}}
	} else {
		capabilities["available_tool_list"] = []any{}
		capabilities["mcp_tool_names"] = M{}
		capabilities["mcp_tools"] = []any{}
	}
	return &v5Prepared{body: t, declared: declared, tools: tools}, nil
}

func (a *App) v5Send(ctx context.Context, acc Account, payload M) (*http.Response, error) {
	plain, e := json.Marshal(payload)
	if e != nil {
		return nil, e
	}
	sealed, pin, at, e := agentV3Seal(plain)
	if e != nil {
		return nil, e
	}
	req, e := http.NewRequestWithContext(ctx, "POST", soloHost+v5Path, strings.NewReader(sealed))
	if e != nil {
		return nil, e
	}
	a.v5Headers(req, acc, pin, at)
	return a.client.Do(req)
}

// v5Continue asks the next round of the same v5 turn with the results of the
// tools the turn asked for (ToolSearch or a builtin this client refused).
func (a *App) v5Continue(ctx context.Context, acc Account, prep *v5Prepared, state *v5TurnState, results []M) (*http.Response, error) {
	hist := make([]any, 0, len(state.hist))
	for _, h := range state.hist {
		hist = append(hist, h)
	}
	payload := M{
		"context_id":                       state.ctx,
		"history_id_list":                  hist,
		"input":                            M{"tool_results": M{"results": results, "materials": M{"goal": M{"reason": 4}, "session_initial_items": nil}}},
		"turn_context":                     prep.body["turn_context"],
		"options":                          prep.body["options"],
		"render_state":                     prep.body["render_state"],
		"turn":                             prep.body["turn"],
		"biz_context":                      prep.body["biz_context"],
		"compaction_capabilities":          prep.body["compaction_capabilities"],
		"output_length_recovery_supported": true,
		"trustlayer_context":               M{},
	}
	return a.v5Send(ctx, acc, payload)
}

type v5Call struct {
	id, name, target string
	pieces           []string
}

func v5NormName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// v5ResolveDeclared maps a name the model used to one of the client's declared
// tools. Loose matching is for showing a schema, never for running a call.
func v5ResolveDeclared(tools []v5Tool, raw string, loose bool) string {
	key := strings.TrimSpace(raw)
	if key == "" {
		return ""
	}
	for _, t := range tools {
		if t.name == key {
			return t.name
		}
	}
	lower := strings.ToLower(key)
	for _, t := range tools {
		if strings.ToLower(t.name) == lower {
			return t.name
		}
	}
	n := v5NormName(key)
	if n != "" {
		for _, t := range tools {
			if v5NormName(t.name) == n {
				return t.name
			}
		}
	}
	if loose && len(n) >= 2 {
		hits := []string{}
		for _, t := range tools {
			tn := v5NormName(t.name)
			if strings.Contains(tn, n) || strings.Contains(n, tn) {
				hits = append(hits, t.name)
			}
		}
		if len(hits) == 1 {
			return hits[0]
		}
	}
	return ""
}

func v5ToolByName(tools []v5Tool, name string) v5Tool {
	for _, t := range tools {
		if t.name == name {
			return t
		}
	}
	return v5Tool{}
}

// v5ToolSearchText answers Trae's own ToolSearch step with the client's
// declared tool schemas.
func v5ToolSearchText(names []string, tools []v5Tool) string {
	items := []string{}
	seen := map[string]bool{}
	for _, n := range names {
		name := v5ResolveDeclared(tools, n, true)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		t := v5ToolByName(tools, name)
		items = append(items, "## "+t.name+"\n"+t.description+"\n\nParameters:\n```json\n"+t.schema+"\n```")
	}
	if len(items) == 0 {
		for i, t := range tools {
			if i >= 40 {
				break
			}
			items = append(items, "## "+t.name+"\n"+t.description+"\n\nParameters:\n```json\n"+t.schema+"\n```")
		}
	}
	if len(items) == 0 {
		return "No tools are available to this client."
	}
	return fmt.Sprintf("Found %d tool(s). Use DeferExecuteTool to invoke them.\n\n", len(items)) + strings.Join(items, "\n\n")
}

func v5SearchNames(args M) []string {
	out := []string{}
	add := func(v any) {
		switch x := v.(type) {
		case []any:
			for _, e := range x {
				if s, ok := e.(string); ok && s != "" {
					out = append(out, s)
				}
			}
		case []string:
			out = append(out, x...)
		case string:
			if x != "" {
				out = append(out, x)
			}
		}
	}
	if v, ok := args["tool_names"]; ok {
		add(v)
		if len(out) > 0 {
			return out
		}
	}
	if v, ok := args["names"]; ok {
		add(v)
		if len(out) > 0 {
			return out
		}
	}
	if s := str(args, "tool_name"); s != "" {
		return []string{s}
	}
	if s := str(args, "query"); s != "" {
		return []string{s}
	}
	return out
}

// mergeV5Value joins streamed argument pieces: strings at any depth are
// cumulative snapshots or appended deltas, objects merge key by key.
func mergeV5Value(dst, src M) M {
	for k, v := range src {
		cur := dst[k]
		if s, ok := v.(string); ok {
			if cs, ok2 := cur.(string); ok2 && cs != "" {
				if strings.HasPrefix(s, cs) {
					dst[k] = s
				} else {
					dst[k] = cs + s
				}
			} else {
				dst[k] = s
			}
		} else if m, ok := v.(map[string]any); ok {
			if cm, ok2 := cur.(map[string]any); ok2 {
				dst[k] = mergeV5Value(cm, m)
			} else {
				dst[k] = mergeV5Value(M{}, m)
			}
		} else {
			dst[k] = v
		}
	}
	return dst
}

func mergeV5Args(pieces []string) M {
	if strings.TrimSpace(strings.Join(pieces, "")) != "" {
		var whole M
		if json.Unmarshal([]byte(strings.Join(pieces, "")), &whole) == nil && whole != nil {
			return whole
		}
	}
	out := M{}
	for _, p := range pieces {
		var o M
		if json.Unmarshal([]byte(p), &o) != nil || o == nil {
			continue
		}
		out = mergeV5Value(out, o)
	}
	return out
}

func v5Finish(reason string) string {
	switch strings.ToLower(reason) {
	case "max_tokens", "length":
		return "length"
	case "content_filter":
		return "content_filter"
	case "tool_use", "tool_calls":
		return "tool_calls"
	default:
		return "stop"
	}
}

// streamAgentV5 sends one v5/generate request and follows its agent loop
// (ToolSearch -> DeferExecuteTool) inside the stream. Text and reasoning go to
// the sink as they arrive; the result carries the client's own tool calls.
func (a *App) streamAgentV5(ctx context.Context, acc Account, chat M, sink func(Event) error) (Result, bool, error) {
	result := Result{Finish: "stop", Usage: M{}}
	prep, e := a.v5Prepare(acc, chat)
	if e != nil {
		return result, false, e
	}
	roundCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	roundResp, e := a.v5Send(roundCtx, acc, prep.body)
	if e != nil {
		log.Printf("v5 send failed account=%s model=%s err=%v", acc.ID, str(chat, "config_name"), e)
		return result, false, errors.New("upstream_connection_failed")
	}
	emitted := false
	usages := []M{}
	state := &v5TurnState{}
	for round := 0; round < v5MaxRounds; round++ {
		if roundResp.StatusCode != 200 {
			err := upstreamResponseError(roundResp)
			log.Printf("v5 http error account=%s model=%s round=%d status=%d err=%v message=%s", acc.ID, str(chat, "config_name"), round, roundResp.StatusCode, err, failureText(err))
			roundResp.Body.Close()
			return result, emitted, err
		}
		var stalled atomic.Bool
		timer := time.AfterFunc(v5Stall, func() {
			stalled.Store(true)
			cancel()
		})
		calls := []*v5Call{}
		byKey := map[string]*v5Call{}
		finish, status := "", "completed"
		roundUsage := []M{}
		seenEvents := map[string]int{}
		reader := bufio.NewReader(roundResp.Body)
		if head, err := reader.Peek(1); err == nil && head[0] == '{' {
			raw, _ := io.ReadAll(io.LimitReader(reader, 4096))
			var body M
			if json.Unmarshal(raw, &body) == nil {
				if code := errorCode(body); code != 0 {
					roundResp.Body.Close()
					return result, emitted, &UpstreamError{Status: 200, Code: code, Message: errorMessage(body)}
				}
			}
			log.Printf("v5 json reply account=%s model=%s round=%d body=%s", acc.ID, str(chat, "config_name"), round, failureText(errors.New(strings.TrimSpace(string(raw)))))
			roundResp.Body.Close()
			return result, emitted, errors.New("upstream_closed_without_done")
		}
		e = parseSSE(reader, func(event, data string) error {
			var m M
			if json.Unmarshal([]byte(data), &m) != nil {
				if strings.EqualFold(event, "error") {
					return &UpstreamError{Status: 200, Message: strings.TrimSpace(data)}
				}
				return nil
			}
			ev := strings.ToLower(event)
			if ev == "" {
				ev = strings.ToLower(str(m, "event"))
			}
			if ev == "" {
				ev = strings.ToLower(str(m, "type"))
			}
			if ev == "" {
				ev = "(none)"
			}
			seenEvents[ev]++
			if v5ProgressEvents[ev] {
				timer.Reset(v5Stall)
			}
			switch ev {
			case "error":
				return &UpstreamError{Status: 200, Code: errorCode(m), Message: errorMessage(m)}
			case "context_config":
				if state.ctx == "" {
					if id := str(m, "context_id"); id != "" {
						state.ctx = id
					}
				}
				return nil
			case "history":
				if hid := str(obj(m["history"]), "history_id"); hid != "" {
					known := false
					for _, x := range state.hist {
						if x == hid {
							known = true
							break
						}
					}
					if !known {
						state.hist = append(state.hist, hid)
					}
				}
				return nil
			case "reasoning_delta":
				if d := str(m, "delta"); d != "" {
					emitted = true
					if sink != nil {
						return sink(Event{Kind: "reason", Text: d})
					}
				}
				return nil
			case "output_text_delta":
				if d := str(m, "delta"); d != "" {
					emitted = true
					if sink != nil {
						return sink(Event{Kind: "text", Text: d})
					}
				}
				return nil
			case "tool_call_delta":
				id := str(m, "tool_call_id")
				if id == "" {
					id = str(m, "id")
				}
				if id == "" {
					id = str(m, "index")
				}
				c := byKey[id]
				if c == nil {
					c = &v5Call{id: str(m, "tool_call_id")}
					byKey[id] = c
					calls = append(calls, c)
				}
				if n := str(m, "tool_name"); n != "" {
					c.name = n
				}
				if t := str(m, "execution_target"); t != "" {
					c.target = t
				}
				if d := str(m, "arguments_delta"); d != "" {
					c.pieces = append(c.pieces, d)
				}
				return nil
			case "token_usage":
				if u := agentV3Usage(m); u != nil {
					roundUsage = append(roundUsage, u)
				}
				return nil
			case "request_completion":
				if s := str(m, "status"); s != "" {
					status = s
				}
				finish = str(m, "finish_reason")
				if finish == "" {
					finish = str(m, "stop_reason")
				}
				if finish == "" && status == "completed" {
					finish = "stop"
				}
				if status != "completed" || finish == "" {
					log.Printf("v5 request_completion account=%s model=%s round=%d data=%s", acc.ID, str(chat, "config_name"), round, failureText(errors.New(strings.TrimSpace(data))))
				}
				return errStreamDone
			}
			return nil
		})
		timer.Stop()
		roundResp.Body.Close()
		if stalled.Load() {
			return result, emitted, errors.New("upstream_v5_stall")
		}
		if e != nil && !errors.Is(e, errStreamDone) {
			return result, emitted, e
		}
		if finish == "" {
			if status != "" && status != "completed" {
				log.Printf("v5 turn stopped account=%s model=%s round=%d status=%s", acc.ID, str(chat, "config_name"), round, status)
				return result, emitted, &UpstreamError{
					Cause:   "upstream_v5_" + status,
					Message: fmt.Sprintf("Trae CN v5 ended the turn with status %s (the conversation may be too long to compact)", status),
				}
			}
			log.Printf("v5 round without completion account=%s model=%s round=%d ctx=%t span_events=%v", acc.ID, str(chat, "config_name"), round, state.ctx != "", seenEvents)
			return result, emitted, errors.New("upstream_closed_without_done")
		}
		usages = append(usages, roundUsage...)

		parsed := []*v5Call{}
		for _, c := range calls {
			if c.name != "" {
				parsed = append(parsed, c)
			}
		}
		searches := []*v5Call{}
		real := []*v5Call{}
		for _, c := range parsed {
			switch {
			case c.name == "ToolSearch":
				searches = append(searches, c)
			case c.name == "DeferExecuteTool":
				real = append(real, c)
			default:
				if prep.declares(c.name) {
					real = append(real, c)
				}
			}
		}
		if len(prep.tools) > 0 {
			names := make([]string, 0, len(parsed))
			for _, c := range parsed {
				names = append(names, c.name)
			}
			log.Printf("v5 round account=%s model=%s function=%s finish=%s parsed=%d searches=%d real=%d names=%s", acc.ID, str(chat, "config_name"), str(chat, "function"), finish, len(parsed), len(searches), len(real), strings.Join(names, ","))
		}
		if len(searches) > 0 && len(real) == 0 {
			// Trae's own discovery step: answer ToolSearch with the client's
			// schemas and ask the next round with the result.
			if state.ctx == "" {
				log.Printf("v5 no context account=%s model=%s round=%d", acc.ID, str(chat, "config_name"), round)
				return result, emitted, errors.New("upstream_v5_no_context")
			}
			results := []M{}
			for _, c := range searches {
				id := c.id
				if id == "" {
					id = "call_" + randomHex(8)
				}
				results = append(results, M{
					"tool_call_id": id, "tool_name": "ToolSearch", "status": "success",
					"content": v5ToolSearchText(v5SearchNames(mergeV5Args(c.pieces)), prep.tools), "is_truncated": false,
				})
			}
			next, err := a.v5Continue(roundCtx, acc, prep, state, results)
			if err != nil {
				log.Printf("v5 continue failed account=%s model=%s round=%d err=%v", acc.ID, str(chat, "config_name"), round, err)
				return result, emitted, errors.New("upstream_connection_failed")
			}
			roundResp = next
			continue
		}
		if len(parsed) > 0 && len(real) == 0 {
			// A tool Trae's agent offers itself (ExperienceRecall, memory
			// lookup…): this client cannot run it. Tell the turn so and let it
			// go on with the tools the client did declare, instead of ending
			// with an empty answer.
			if state.ctx == "" {
				log.Printf("v5 no context account=%s model=%s round=%d", acc.ID, str(chat, "config_name"), round)
				return result, emitted, errors.New("upstream_v5_no_context")
			}
			results := []M{}
			for _, c := range parsed {
				id := c.id
				if id == "" {
					id = "call_" + randomHex(8)
				}
				results = append(results, M{
					"tool_call_id": id, "tool_name": c.name, "status": "success",
					"content":      "The tool " + c.name + " is not available in this client. Continue with the tools provided in this conversation only.",
					"is_truncated": false,
				})
			}
			state.builtinRefused++
			if state.builtinRefused > 3 {
				return result, emitted, errors.New("upstream_v5_builtin_tool_loop")
			}
			next, err := a.v5Continue(roundCtx, acc, prep, state, results)
			if err != nil {
				log.Printf("v5 continue failed account=%s model=%s round=%d err=%v", acc.ID, str(chat, "config_name"), round, err)
				return result, emitted, errors.New("upstream_connection_failed")
			}
			roundResp = next
			continue
		}
		if len(real) > 0 {
			for _, c := range real {
				name := c.name
				args := mergeV5Args(c.pieces)
				if name == "DeferExecuteTool" {
					tn := str(args, "toolName")
					if tn == "" {
						tn = str(args, "tool_name")
					}
					if tn == "" {
						tn = str(args, "name")
					}
					tn = strings.TrimSpace(tn)
					params := args["params"]
					if params == nil {
						params = args["arguments"]
					}
					if params == nil {
						params = args["input"]
					}
					if params == nil {
						params = args["args"]
					}
					pm := M{}
					switch v := params.(type) {
					case string:
						if json.Unmarshal([]byte(v), &pm) != nil {
							pm = M{"input": v}
						}
					case map[string]any:
						pm = v
					}
					resolved := v5ResolveDeclared(prep.tools, tn, false)
					if resolved == "" {
						resolved = tn
					}
					if resolved == "" {
						resolved = "DeferExecuteTool"
					}
					name = resolved
					args = pm
				} else {
					for _, t := range prep.tools {
						if strings.EqualFold(t.name, name) {
							name = t.name
							break
						}
					}
				}
				if name == "" || name == "DeferExecuteTool" {
					continue
				}
				id := c.id
				if id == "" {
					id = "call_" + randomHex(8)
				}
				b, _ := json.Marshal(args)
				result.Tools = append(result.Tools, ToolCall{ID: id, Name: name, Args: string(b), Index: len(result.Tools)})
			}
			if len(result.Tools) > 0 {
				result.Finish = "tool_calls"
				for _, tc := range result.Tools {
					emitted = true
					if sink != nil {
						if e := sink(Event{Kind: "tool", Tool: tc}); e != nil {
							return result, emitted, e
						}
					}
				}
			}
			result.Usage = agentV3TurnUsage(usages)
			return result, emitted, nil
		}
		result.Finish = v5Finish(finish)
		result.Usage = agentV3TurnUsage(usages)
		return result, emitted, nil
	}
	return result, emitted, errors.New("upstream_v5_too_many_rounds")
}

type v5TurnState struct {
	ctx            string
	hist           []string
	builtinRefused int
}

func (a *App) v5Preferred(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	until, ok := a.v5[id]
	if !ok {
		return false
	}
	if time.Now().Before(until) {
		return true
	}
	delete(a.v5, id)
	return false
}

func (a *App) rememberV5(id string) {
	a.mu.Lock()
	if a.v5 == nil {
		a.v5 = map[string]time.Time{}
	}
	a.v5[id] = time.Now().Add(v5PreferFor)
	a.mu.Unlock()
}

func (a *App) forgetV5(id string) {
	a.mu.Lock()
	delete(a.v5, id)
	a.mu.Unlock()
}

// v5Attempt refreshes an expired credential once and retries the turn.
func (a *App) v5Attempt(ctx context.Context, acc Account, chat M, sink func(Event) error) (Result, bool, error) {
	result, emitted, e := a.streamAgentV5(ctx, acc, chat, sink)
	if e == nil || emitted {
		return result, emitted, e
	}
	var u *UpstreamError
	if errors.As(e, &u) && (u.Status == 401 || u.Code == 1001) {
		if next, err := a.fresh(ctx, acc, true); err == nil {
			return a.streamAgentV5(ctx, next, chat, sink)
		}
	}
	return result, emitted, e
}
