package main

import (
	"bufio"
	"context"
	"crypto/aes"
	"crypto/cipher"
	cryptorand "crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// The desktop client's main chat now goes through the agent task endpoint.
// Trae CN started refusing llm_utils_chat with code 4011 while the very same
// account, token and device still answer create_agent_task. This file carries
// the same request the client sends there: the payload is AES-256-GCM sealed
// and the device identity has the 15 digit / 64 hex shape used by chat.
const (
	agentV3Path        = "/api/agent/v3/create_agent_task"
	agentV3Version     = "3.4.38"
	agentV3VersionCode = "20261124"
	agentV3AppID       = "6eefa01c-1036-4c7e-9ca5-d891f63bfcd8"
	agentV3PreferFor   = time.Hour
)

// Load the protocol encryption material from the deployment environment.
// Leaving it unset disables this optional fallback without affecting legacy requests.
func agentV3Key() ([]byte, error) {
	key, err := hex.DecodeString(strings.TrimSpace(os.Getenv("TRAE_AGENT_V3_KEY")))
	if err != nil || len(key) != 32 {
		return nil, errors.New("TRAE_AGENT_V3_KEY must contain 32 bytes of hexadecimal key material")
	}
	return key, nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, e := cryptorand.Read(b); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b)
}

// mapList adapts the in-memory []M bodies (built by upstreamBody) and decoded
// []any JSON to the same list of objects.
func mapList(v any) []M {
	switch x := v.(type) {
	case []M:
		return x
	case []any:
		out := make([]M, 0, len(x))
		for _, raw := range x {
			out = append(out, obj(raw))
		}
		return out
	}
	return nil
}

// agentV3Seal builds the encrypted body and the request pin/time sent beside it.
func agentV3Seal(plain []byte) (body, pin, at string, e error) {
	salt := make([]byte, 8)
	nonce := make([]byte, 12)
	if _, e = cryptorand.Read(salt); e != nil {
		return "", "", "", e
	}
	if _, e = cryptorand.Read(nonce); e != nil {
		return "", "", "", e
	}
	key, e := agentV3Key()
	if e != nil {
		return "", "", "", e
	}
	for i := 0; i < len(salt); i++ {
		key[i] ^= salt[i]
	}
	block, e := aes.NewCipher(key)
	if e != nil {
		return "", "", "", e
	}
	aead, e := cipher.NewGCM(block)
	if e != nil {
		return "", "", "", e
	}
	at = strconv.FormatInt(time.Now().Unix(), 10)
	ct := aead.Seal(nil, nonce, plain, []byte(at))
	out := make([]byte, 0, len(nonce)+len(ct))
	out = append(out, nonce...)
	out = append(out, ct...)
	return base64.StdEncoding.EncodeToString(out), hex.EncodeToString(salt), at, nil
}

func (a *App) agentV3Headers(req *http.Request, acc Account, pin, at string) {
	h := req.Header
	token := acc.Token
	trace, span := randomHex(16), randomHex(8)
	h.Set("Content-Type", "application/json")
	h.Set("Accept", "text/event-stream")
	h.Set("User-Agent", "TraeClient/TTNet")
	h.Set("Authorization", "Cloud-IDE-JWT "+token)
	h.Set("X-Cloudide-Token", token)
	h.Set("X-Ide-Token", token)
	h.Set("X-Uid", acc.UserID)
	h.Set("X-App-Id", agentV3AppID)
	h.Set("App-Version", agentV3Version)
	h.Set("X-App-Version", agentV3Version)
	h.Set("X-Ide-Version", agentV3Version)
	h.Set("X-Ide-Version-Code", agentV3VersionCode)
	h.Set("X-App-Version-Code", agentV3VersionCode)
	h.Set("X-Ide-Version-Type", "stable")
	h.Set("X-Plugin-Channel", "stable_cn")
	h.Set("Package-Type", "stable_cn")
	h.Set("X-Device-Id", deviceID15(acc))
	h.Set("X-Machine-Id", machineID64(acc))
	h.Set("X-Device-Type", "windows")
	h.Set("X-Device-Cpu", "Intel")
	h.Set("X-OS-Version", "Windows 11 Pro")
	h.Set("X-Device-Brand", "All%20Series")
	h.Set("Request-Traffic-Type", "prod")
	h.Set("X-User-Region", "CN")
	h.Set("X-Harness", "1")
	h.Set("X-Bridge-Transport", "aha")
	h.Set("X-Agent-Host-Type", "0")
	h.Set("X-Lgw-Req-Sdk-Type", "3")
	h.Set("X-Custom-Trace-Id", trace)
	h.Set("Traceparent", "00-"+trace+"-"+span+"-01")
	h.Set("X-Flow-Traceparent", "04-"+trace+"-"+span+"-01")
	h.Set("X-Request-Id", "req_"+randomID())
	h.Set("X-Trae-Request-Id", randomID())
	h.Set("X-Request-Pin", pin)
	h.Set("X-Requested-At", at)
	h.Set("X-Requested-At-Ms", strconv.FormatInt(time.Now().UnixMilli(), 10))
}

// agentV3PartText returns a content part's text and whether it carries an image.
func agentV3Content(content any) (text string, image bool) {
	switch c := content.(type) {
	case string:
		return c, false
	case []M:
		parts := make([]string, 0, len(c))
		for _, p := range c {
			switch str(p, "type") {
			case "text", "input_text", "output_text":
				if t := str(p, "text"); t != "" {
					parts = append(parts, t)
				}
			case "image_url", "image", "input_image":
				image = true
				parts = append(parts, "[image]")
			}
		}
		return strings.Join(parts, "\n"), image
	case []any:
		parts := make([]string, 0, len(c))
		for _, raw := range c {
			p := obj(raw)
			switch str(p, "type") {
			case "text", "input_text", "output_text":
				if t := str(p, "text"); t != "" {
					parts = append(parts, t)
				}
			case "image_url", "image", "input_image":
				image = true
				parts = append(parts, "[image]")
			}
		}
		return strings.Join(parts, "\n"), image
	}
	return "", false
}

// agentV3HasCurrentImage reports an image in the trailing user turn. The agent
// task needs an uploaded image id for those; until that upload is ported the
// request stays on the old endpoint.
func agentV3HasCurrentImage(chat M) bool {
	messages := mapList(chat["messages"])
	turn := len(messages)
	for turn > 0 && str(messages[turn-1], "role") == "user" {
		turn--
	}
	for i := turn; i < len(messages); i++ {
		if _, image := agentV3Content(messages[i]["content"]); image {
			return true
		}
	}
	return false
}

func agentV3ToolNote(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return "Available tools: " + strings.Join(names, ", ") + ".\n" +
		"Only these can be run in this conversation. Call one through run_mcp, with server_name \"client\" and tool_name exactly as written here. A call to any other name fails, even if an earlier turn made one."
}

// agentV3Flatten turns the chat's messages into the single prompt the task
// takes, keeping system instructions as an always-applied rule.
func agentV3Flatten(messages []M) (prompt, system string) {
	names := map[string]string{}
	for _, m := range messages {
		for _, raw := range mapList(m["tool_calls"]) {
			t := obj(raw)
			f := obj(t["function"])
			if len(f) == 0 {
				f = obj(t["function_call"])
			}
			if id, n := str(t, "id"), str(f, "name"); id != "" && n != "" {
				names[id] = n
			}
		}
	}
	blocks, systems := []string{}, []string{}
	for _, m := range messages {
		role := strings.ToLower(str(m, "role"))
		if role == "developer" {
			role = "system"
		}
		text, _ := agentV3Content(m["content"])
		switch role {
		case "system":
			if text != "" {
				systems = append(systems, text)
			}
		case "user":
			blocks = append(blocks, "User: "+text)
		case "assistant":
			out := "Assistant:"
			if text != "" {
				out = "Assistant: " + text
			}
			for _, raw := range mapList(m["tool_calls"]) {
				t := obj(raw)
				f := obj(t["function"])
				if len(f) == 0 {
					f = obj(t["function_call"])
				}
				out += "\n[Assistant called tool " + str(f, "name") + " (call_id=" + str(t, "id") +
					") with arguments: " + str(f, "arguments") + "]"
			}
			blocks = append(blocks, out)
		case "tool", "function":
			id := str(m, "tool_call_id")
			name := str(m, "name")
			if name == "" {
				name = names[id]
			}
			label := "Tool result (call_id=" + id
			if name != "" {
				label += ", name=" + name
			}
			blocks = append(blocks, label+"):\n"+text)
		default:
			blocks = append(blocks, role+": "+text)
		}
	}
	return strings.Join(blocks, "\n\n"), strings.Join(systems, "\n\n")
}

// agentV3Tools builds the client MCP server declaration and its name map.
func agentV3Tools(tools []M) (servers []M, names M, declared []string) {
	declaredSet := map[string]bool{}
	items := []M{}
	for _, t := range tools {
		f := obj(t["function"])
		name := strings.TrimSpace(str(f, "name"))
		if name == "" || declaredSet[name] {
			continue
		}
		declaredSet[name] = true
		declared = append(declared, name)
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
		items = append(items, M{"name": name, "full_label": "client_" + name, "description": str(f, "description"), "input_schema": schemaText})
	}
	sort.Strings(declared)
	servers = []M{}
	names = M{}
	if len(items) > 0 {
		servers = append(servers, M{"server_name": "client", "defer_loading_server_name": "client", "tools": items})
		names["client"] = declared
	}
	return servers, names, declared
}

func agentV3Variables(uid, device, model, prompt, system string, now time.Time) M {
	bj := now.In(time.FixedZone("CST", 8*3600))
	date := bj.Format("2006-01-02")
	stamp := bj.Format("20060102") + " 00:00:00, " + bj.Format("Monday")
	return M{
		"agent_name": "Agent", "agent_type": "solo_agent", "is_solo_mode": true, "is_in_chat_mode": false, "is_in_plan_v2": true,
		"finish_tool_name": "finish", "response_can_be_text": true, "native_function_call": true, "is_auto_mode": false,
		"powered_by": model, "date": date, "current_time": stamp, "user_timezone": "Asia/Shanghai",
		"workspace_folder": "", "workspace_folders": "", "workspace_rule": "", "global_rule": "", "left_turns": nil,
		"enable_multi_agent_reader": false, "sub_agents": nil, "parent_agent_instruction": nil, "user_auto_run_prompt": nil,
		"custom_agent_prompt": nil, "system_type": "Windows", "locale": "zh-cn", "language_settings": "zh-cn",
		"environment_context": "", "os_version": "Windows 11 Pro", "available_commands": nil, "actived_environments": "",
		"supported_environments": "", "init_env_enabled": "true", "has_terminal_info": true, "max_terminals_count": 5,
		"available_terminals_count": 0,
		"available_terminals":       "<available_terminal>\nNo available terminals. Running command will automatically create a new terminal.\n</available_terminal>",
		"terminal_shell_type":       "powershell7+", "memory_info": nil, "project_chat_memory_folder": "", "chat_memory_folder": "",
		"project_id_for_chat_memory": "", "enable_chat_memory_with_history": false, "enable_todo_list": true, "empty_todo_list": true,
		"current_filename": "", "brand": "Trae", "hash_workspace": false, "hash_code": 0, "hash_file": 0, "hash_folder": 0,
		"is_command": false, "identifier": "", "is_inline_chat": false, "badge_clickable": true, "workspace_path": "", "file_path": nil,
		"is_workspace_folder_changed": false, "is_worktree": false, "home_dir": "", "unique_user_id": device,
		"workspace_id": "", "user_data_dir": "", "skills_dir": nil, "vm_session_base_dir": nil, "work_dir": nil, "upload_dir": nil,
		"design_libraries_dir": nil, "enable_terminal_tool": nil, "enable_plan_mode": nil, "language": "", "raw_input": prompt,
		"input": prompt, "doc_type": "", "sandbox_mode_enabled": "true", "sandbox_filesystem_config": "", "sandbox_network_config": nil,
		"ralph_loop_context": nil, "is_scheduled_task": nil,
	}
}

type agentV3Prepared struct {
	body     M
	declared map[string]bool
	session  string
}

func (a *App) agentV3Prepare(acc Account, chat M) (*agentV3Prepared, error) {
	messages := mapList(chat["messages"])
	prompt, system := agentV3Flatten(messages)
	if strings.TrimSpace(prompt) == "" {
		return nil, errors.New("agent_v3_empty_prompt")
	}
	servers, names, declaredList := agentV3Tools(mapList(chat["tools"]))
	if note := agentV3ToolNote(declaredList); note != "" {
		prompt += "\n\n" + note
	}
	declared := map[string]bool{}
	for _, n := range declaredList {
		declared[n] = true
	}
	session := randomHex(12)
	conversation := randomID()
	model := str(chat, "config_name")
	query := string(mustJSON([]any{M{"type": "text", "data": M{"content": prompt}}}))
	uid, device := acc.UserID, deviceID15(acc)
	body := M{
		"agent_id": nil, "tunnel_id": nil, "is_custom_model": false, "provider": "",
		"conversation_id": conversation, "session_id": session, "user_id": uid, "device_id": device,
		"ide_version": agentV3Version, "plugin_channel": "stable_cn",
		"agent_type": "solo_agent", "function": "solo_agent", "config_name": model, "model_name": model, "config_source": 1,
		"agent_version": "v3", "mode_type": 2, "is_solo_mode": true, "session_type": "side_chat", "permission_profile_id": "auto_approval",
		"extra":           M{"auth_token": acc.Token, "user_scope": "marscode"},
		"query":           query,
		"user_input":      M{"id": session, "messages": []M{{"type": "text", "text_content": prompt}}, "query": query},
		"history_id_list": []any{}, "missing_history": nil, "available_tool_list": []any{},
		"mcp_tool_list": servers, "mcp_tool_name": names,
		"render_context": M{"variables": string(mustJSON(agentV3Variables(uid, device, model, prompt, system, time.Now()))), "references": M{}},
		"request_seq":    1, "queue_id": nil, "custom_agent_list": []any{}, "custom_subagent_info": M{},
		"extra_config": M{
			"disable_parallel_agent": true, "enable_todo_list": true, "enable_core_memory": false,
			"enable_ask_user_question_tool_user_config": true, "enable_init_command_user_config": false,
			"enable_chat_memory_user_config": false, "enable_cloud_memory_client_config": false,
			"disable_exit_plan_mode_tool": true, "visible_session_ids": nil, "hooks_configured": false,
		},
		"skill_list": []any{}, "skill_list_changed": false, "access_type": 0, "is_remote_req": false, "mcp_folder_base_path": "",
		"enable_decouple_model_extra_config": true, "history_message_limit": 600,
		"raw_rules": []M{},
	}
	if system != "" {
		body["raw_rules"] = []M{{"file_path": "SYSTEM_INSTRUCTIONS.md", "content": system, "rule_type": "always_apply"}}
	}
	if effort := str(chat, "reasoning_effort"); effort != "" {
		body["reasoning_effort_level"] = effort
	}
	return &agentV3Prepared{body: body, declared: declared, session: session}, nil
}

func mustJSON(v any) []byte {
	b, e := json.Marshal(v)
	if e != nil {
		panic(e)
	}
	return b
}

// mergeAgentV3Args combines the task's argument pieces: strings are cumulative
// snapshots or appended deltas, other values take the last complete value.
func mergeAgentV3Args(fragments []any) M {
	type slot struct {
		s     string
		raw   any
		isStr bool
	}
	acc := map[string]*slot{}
	order := []string{}
	for _, fragment := range fragments {
		var o M
		switch x := fragment.(type) {
		case M:
			o = x
		case string:
			if json.Unmarshal([]byte(x), &o) != nil {
				continue
			}
		default:
			continue
		}
		for k, v := range o {
			s := acc[k]
			if s == nil {
				s = &slot{}
				acc[k] = s
				order = append(order, k)
			}
			if text, ok := v.(string); ok {
				if text == "" {
					continue
				}
				s.isStr = true
				if s.s != "" && strings.HasPrefix(text, s.s) {
					s.s = text
				} else {
					s.s += text
				}
			} else {
				s.raw = v
			}
		}
	}
	out := M{}
	for _, k := range order {
		s := acc[k]
		if s.isStr {
			out[k] = s.s
		} else if s.raw != nil {
			out[k] = s.raw
		}
	}
	return out
}

func agentV3Normalize(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// agentV3UnwrapCall maps run_mcp's own call back to the declared client tool.
func agentV3UnwrapCall(name string, args M, declared map[string]bool) (string, M) {
	if name == "run_mcp" {
		inner := str(args, "tool_name")
		if inner == "" {
			inner = str(args, "name")
		}
		if inner != "" {
			inner = strings.TrimSpace(inner)
			if !declared[inner] && strings.HasPrefix(inner, "client_") && declared[strings.TrimPrefix(inner, "client_")] {
				inner = strings.TrimPrefix(inner, "client_")
			}
			raw := args["args"]
			if raw == nil {
				raw = args["arguments"]
			}
			innerArgs := M{}
			switch x := raw.(type) {
			case M:
				innerArgs = x
			case string:
				_ = json.Unmarshal([]byte(x), &innerArgs)
			}
			if innerArgs == nil {
				innerArgs = M{}
			}
			return inner, innerArgs
		}
	}
	if !declared[name] {
		norm := agentV3Normalize(name)
		matches := []string{}
		for n := range declared {
			if agentV3Normalize(n) == norm {
				matches = append(matches, n)
			}
		}
		if len(matches) == 1 {
			name = matches[0]
		}
	}
	return name, args
}

func agentV3Usage(m M) M {
	src := m
	if u := obj(m["usage"]); len(u) > 0 {
		src = u
	}
	pt, ct := number(src, "prompt_tokens", 0), number(src, "completion_tokens", 0)
	if pt == 0 && ct == 0 {
		pt = number(src, "input_tokens", 0)
		ct = number(src, "output_tokens", 0)
	}
	if pt == 0 && ct == 0 {
		return nil
	}
	cached := number(src, "cache_read_input_tokens", 0)
	creation := number(src, "cache_creation_input_tokens", 0)
	reasoning := number(src, "reasoning_tokens", 0)
	if d := obj(src["prompt_tokens_details"]); len(d) > 0 {
		if n := number(d, "cached_tokens", 0); n > 0 {
			cached = n
		}
		if n := number(d, "cache_creation_input_tokens", 0); n > 0 {
			creation = n
		}
	}
	if d := obj(src["completion_tokens_details"]); len(d) > 0 {
		if n := number(d, "reasoning_tokens", 0); n > 0 {
			reasoning = n
		}
	}
	return M{
		"prompt_tokens": pt, "completion_tokens": ct, "total_tokens": pt + ct,
		"prompt_tokens_details":     M{"cached_tokens": cached, "cache_creation_input_tokens": creation},
		"completion_tokens_details": M{"reasoning_tokens": reasoning},
	}
}

// agentV3TurnUsage sums the completions of every model call in one turn while
// keeping the first call's prompt/cache counts (the later calls are the same
// prompt plus what the turn has already written).
func agentV3TurnUsage(all []M) M {
	if len(all) == 0 {
		return M{}
	}
	each := make([]M, 0, len(all))
	for i, u := range all {
		if i+1 < len(all) && number(all[i+1], "prompt_tokens", 0) == number(u, "prompt_tokens", 0) {
			continue
		}
		each = append(each, u)
	}
	if len(each) == 1 {
		return each[0]
	}
	out := M{}
	for k, v := range each[0] {
		out[k] = v
	}
	written, thought := 0.0, 0.0
	for _, u := range each {
		written += number(u, "completion_tokens", 0)
		thought += number(obj(u["completion_tokens_details"]), "reasoning_tokens", 0)
	}
	out["completion_tokens"] = written
	out["total_tokens"] = number(each[0], "prompt_tokens", 0) + written
	if thought > 0 {
		out["completion_tokens_details"] = M{"reasoning_tokens": thought}
	}
	return out
}

type agentV3ToolSlot struct {
	id, name string
	frags    []any
}

// streamAgentV3 sends one agent task request and translates its SSE events into
// the relay's existing Event stream. It reports whether any event was emitted.
func (a *App) streamAgentV3(ctx context.Context, acc Account, chat M, sink func(Event) error) (Result, bool, error) {
	result := Result{Finish: "stop", Usage: M{}}
	prep, e := a.agentV3Prepare(acc, chat)
	if e != nil {
		return result, false, e
	}
	plain, e := json.Marshal(prep.body)
	if e != nil {
		return result, false, e
	}
	sealed, pin, at, e := agentV3Seal(plain)
	if e != nil {
		return result, false, e
	}
	stream, cancel := context.WithCancel(ctx)
	defer cancel()
	req, e := http.NewRequestWithContext(stream, "POST", soloHost+agentV3Path, strings.NewReader(sealed))
	if e != nil {
		return result, false, e
	}
	a.agentV3Headers(req, acc, pin, at)
	resp, e := a.client.Do(req)
	if e != nil {
		return result, false, errors.New("upstream_connection_failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return result, false, upstreamResponseError(resp)
	}

	emitted := false
	var timedOut atomic.Bool
	timer := time.AfterFunc(a.cfg.FirstEvent, func() {
		timedOut.Store(true)
		cancel()
	})
	defer timer.Stop()
	reader := bufio.NewReader(resp.Body)
	if head, err := reader.Peek(1); err == nil && head[0] == '{' {
		raw, _ := io.ReadAll(io.LimitReader(reader, 4096))
		var body M
		if json.Unmarshal(raw, &body) == nil {
			if code := errorCode(body); code != 0 {
				return result, false, &UpstreamError{Status: 200, Code: code, Message: errorMessage(body)}
			}
		}
		return result, false, errors.New("upstream_closed_without_done")
	}

	var slots []*agentV3ToolSlot
	slotByKey := map[string]*agentV3ToolSlot{}
	usages := []M{}
	done, hasText, taskCompletion := false, false, true
	total := 0
	e = parseSSE(reader, func(event, data string) error {
		timer.Stop()
		var m M
		if json.Unmarshal([]byte(data), &m) != nil {
			if event == "error" {
				return &UpstreamError{Status: 200, Message: strings.TrimSpace(data)}
			}
			return nil
		}
		switch strings.ToLower(event) {
		case "error":
			return &UpstreamError{Status: 200, Code: errorCode(m), Message: errorMessage(m)}
		case "thought", "output", "message":
			if r := str(m, "reasoning_content"); r != "" {
				total += len(r)
				if total > 32<<20 {
					return errors.New("upstream_output_limit")
				}
				result.Reason += r
				emitted = true
				if sink != nil {
					if e := sink(Event{Kind: "reason", Text: r}); e != nil {
						return e
					}
				}
			}
			t := str(m, "thought")
			if event != "thought" {
				t = str(m, "response")
				if t == "" {
					t = str(m, "content")
				}
			}
			if t != "" {
				total += len(t)
				if total > 32<<20 {
					return errors.New("upstream_output_limit")
				}
				hasText = true
				result.Text += t
				emitted = true
				if sink != nil {
					if e := sink(Event{Kind: "text", Text: t}); e != nil {
						return e
					}
				}
			}
		case "tool_call":
			id := str(m, "toolcall_id")
			if id == "" {
				id = str(m, "tool_call_id")
			}
			if id == "" {
				id = str(m, "toolCallId")
			}
			name := str(m, "tool_name")
			if name == "" {
				name = str(m, "name")
			}
			if id == "" && name == "" {
				return nil
			}
			key := id
			if key == "" {
				key = "name:" + name
			}
			s := slotByKey[key]
			if s == nil {
				s = &agentV3ToolSlot{id: id, name: name}
				slotByKey[key] = s
				slots = append(slots, s)
			}
			if name != "" {
				s.name = name
			}
			if args, ok := m["arguments"]; ok && args != nil && args != "" {
				s.frags = append(s.frags, args)
			} else if args, ok := m["args"]; ok && args != nil {
				s.frags = append(s.frags, args)
			}
		case "token_usage":
			if u := agentV3Usage(m); u != nil {
				usages = append(usages, u)
			}
		case "turn_completion", "done", "chat_done":
			done = true
			if _, ok := m["task_completion"]; ok {
				taskCompletion = boolean(m, "task_completion", true)
			}
			reason := strings.ToLower(str(m, "finish_reason"))
			if reason == "" {
				reason = strings.ToLower(str(m, "stop_reason"))
			}
			switch reason {
			case "end_turn", "stop":
				result.Finish = "stop"
			case "tool_use", "tool_calls":
				result.Finish = "tool_calls"
			case "max_tokens", "length":
				result.Finish = "length"
			case "content_filter":
				result.Finish = "content_filter"
			}
		}
		return nil
	})
	if e != nil && !errors.Is(e, errStreamDone) {
		if timedOut.Load() {
			return result, emitted, &UpstreamError{Cause: "upstream_first_event_timeout"}
		}
		return result, emitted, e
	}
	if !done {
		return result, emitted, errors.New("upstream_closed_without_done")
	}
	if len(slots) == 0 && !hasText {
		if !taskCompletion {
			return result, emitted, errors.New("upstream_closed_without_done")
		}
		return result, emitted, errors.New("upstream_empty_response")
	}
	for _, s := range slots {
		name, args := agentV3UnwrapCall(s.name, mergeAgentV3Args(s.frags), prep.declared)
		if name == "" {
			continue
		}
		tc := ToolCall{ID: s.id, Name: name, Args: string(mustJSON(args)), Index: len(result.Tools)}
		if tc.ID == "" {
			tc.ID = "call_" + randomID()
		}
		if tc.Args == "" || tc.Args == "null" {
			tc.Args = "{}"
		}
		result.Tools = append(result.Tools, tc)
		emitted = true
		if sink != nil {
			if e := sink(Event{Kind: "tool", Tool: tc}); e != nil {
				return result, true, e
			}
		}
	}
	if len(result.Tools) > 0 {
		result.Finish = "tool_calls"
	}
	if result.Finish == "" {
		result.Finish = "stop"
	}
	result.Usage = agentV3TurnUsage(usages)
	return result, emitted, nil
}

func (a *App) agentV3Preferred(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	until, ok := a.agentV3[id]
	if !ok {
		return false
	}
	if time.Now().Before(until) {
		return true
	}
	delete(a.agentV3, id)
	return false
}

func (a *App) rememberAgentV3(id string) {
	a.mu.Lock()
	if a.agentV3 == nil {
		a.agentV3 = map[string]time.Time{}
	}
	a.agentV3[id] = time.Now().Add(agentV3PreferFor)
	a.mu.Unlock()
}

func (a *App) forgetAgentV3(id string) {
	a.mu.Lock()
	delete(a.agentV3, id)
	a.mu.Unlock()
}

// agentV3Attempt refreshes an expired credential once and retries the task.
func (a *App) agentV3Attempt(ctx context.Context, acc Account, chat M, sink func(Event) error) (Result, bool, error) {
	result, emitted, e := a.streamAgentV3(ctx, acc, chat, sink)
	if e == nil || emitted {
		return result, emitted, e
	}
	var u *UpstreamError
	if errors.As(e, &u) && (u.Status == 401 || u.Code == 1001) {
		if next, err := a.fresh(ctx, acc, true); err == nil {
			return a.streamAgentV3(ctx, next, chat, sink)
		}
	}
	return result, emitted, e
}
