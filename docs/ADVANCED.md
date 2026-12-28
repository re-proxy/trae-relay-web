# 高级配置与 API 兼容说明

日常部署见 [README](../README.md)。本页按需查阅，默认部署只需管理密码和加密主密钥。


## API

| 方法 | 路径 | 行为 |
| --- | --- | --- |
| GET | `/health` | 无认证健康检查 |
| GET | `/v1/status` | API 认证后的服务状态与并发 |
| GET | `/v1/balance` | 启用账号池的积分汇总与余额查询状态，见 [余额 API](BALANCE_API.md) |
| GET | `/v1/models` | 当前账号真实模型目录，应用启用和别名配置 |
| POST | `/v1/chat/completions` | JSON / SSE，文本、图片、函数工具、多轮、reasoning |
| POST | `/v1/responses` | JSON / SSE，文本、图片、函数/自定义/namespace 工具、reasoning summary、previous_response_id |

支持 `Authorization: Bearer <API Key>` 和 `X-API-Key: <API Key>`。API Key 无法管理账号；管理 Cookie 也不能调用模型接口。浏览器同源使用，不开放任意来源 CORS。

```sh
curl http://127.0.0.1:8317/v1/models \
  -H "Authorization: Bearer YOUR_API_KEY"

curl http://127.0.0.1:8317/v1/chat/completions \
  -H "Authorization: Bearer YOUR_API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"model":"从模型列表复制真实 id","messages":[{"role":"user","content":"你好"}],"stream":true}'

curl http://127.0.0.1:8317/v1/responses \
  -H "Authorization: Bearer YOUR_API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"model":"从模型列表复制真实 id","input":"你好","stream":true}'
```

上面两个生成请求会调用真实上游并可能消耗额度，只在你准备好时运行。无账号时 `/v1/models` 和生成接口返回 `503 no_enabled_account`，不会模拟成功或提供虚构模型。

### 协议与兼容边界

- 上游为 `/api/agent/v3/llm_utils_chat`，使用 `Cloud-IDE-JWT` / IDE 请求头，并以 `User-Agent: Trae/<IDE 版本>` 标识桌面客户端；上游对 `Go-http-client`、`curl`、`Python-urllib` 这类库默认 UA 会返回伪造的 `4011 请求过于频繁`，所以该头不可省略。模型从 `/api/ide/v1/get_detail_param` 的 `chat_v3` 和 `solo_agent` 目录合并，过滤隐藏、自定义和内部模型，正常每小时刷新，失败每五分钟重试；管理页或请求可即时触发拉取。
- `tools[].function.parameters` 从对象序列化为上游 JSON 字符串；工具历史改写为上游 `function_call`；按 index 拼接增量/快照参数，done 后输出完整调用。工具图片结果延迟补为标注来源的用户图片消息，保留连续工具结果的配对。
- 正文和 reasoning 均为增量，不会误删重复片段。只在真正收到 `done` / `[DONE]` 后成功；提前断流发出错误，不输出虚假的完成事件。HTTP 401 握手失败或流内 error 事件 code 1001 都只刷新凭据重试一次，且仅当还没有任何事件发给客户端；刷新失败按 401 返回。
- 上游失败保留语义：HTTP 401 / code 1001 → `401 authentication_error`，code 1005 → `403 insufficient_quota`，code 429 / 4008 / 4011 / HTTP 429 → `429 rate_limit_error`，code 4001 → `400 invalid_request_error`，其余 → `502 api_error`。响应同时给出脱敏 `code`（如 `upstream_rate_limited`）和上游原始 `message`，便于区分限流、额度与鉴权问题；已经发出事件后才失败时，改用错误帧 / `response.failed` 结束。
- `reasoning_effort` / Responses `reasoning.effort` 仅取目录支持的值。管理页可设置模型别名、启用、默认思考档位和 Max；`is_max_mode`（数字或布尔）可按请求覆盖，使用目录的 `__max` 名称及最大上下文。
- `tool_choice: none` 移除工具；命名 choice 筛选声明；`required` 和命名 choice 最终仍为上游 `auto`，与参考实现相同，**不保证强制调用**。自定义工具包装为 `{input: string}` 函数工具，不执行 grammar 约束。
- `stop` 最多四条、每条 1024 字节，本地处理跨片段与 UTF-8 边界，仅截断正文，上游仍读到完成以获取用量，可能继续消耗额度。
- Responses 会话缓存按响应 id 保存（不分账号，便于多账号模式下继续对话），最近 64 条，单条历史上限 4 MiB，**只在内存保留**，重启或淘汰后返回 `previous_response_not_found`。`store:false` 不缓存。此版本没有原 Windows 可选的会话持久化，也没有 GET / DELETE / cancel Responses 接口。
- 用量只使用上游报告的 Token；个人缓存用量为 0 时，有限重试查询 `get_session_usage`，仅在 session 和输入/输出总量完全匹配时回填缓存。查询失败不影响生成结果。使用记录不保存消息正文。
- 每日签到仅适用于个人账号（企业 SaaS 不参与），默认自动开启：服务端本地时间达到 `RELAY_CHECKIN_HOUR:RELAY_CHECKIN_MINUTE` 后，为每个当天尚未完成的账号依次执行一次。流程与参考实现一致：先查 `checkin_credits/status`，未签到才调用 `checkin_credits/claim`，再用 `pay/ide_user_ent_usage` 的账户总额对比确认入账，最后刷新积分；签到请求的 `x-device-id` 使用由用户 ID 派生的稳定值（`sha256("TraeRelay-checkin-probe:"+userId)` 前 8 字节映射为 15 位数字），不使用网页登录的设备标识。领取失败后 15 分钟重试；已入账、今日已签到、账号拒绝（含上游 9095）和「已提交待确认」当天不再重复领取，避免重复调用 claim。claim 失败时会先复查 status，只有在确认已签到时才视为待确认，不盲目重放。
- 多个启用账号组成账号池，有两种调度模式，可在账号页切换（保存在加密状态中，`RELAY_ACCOUNT_MODE` 只作为未切换过的部署默认值）：
  - **耗尽后切换**（`failover`，默认）：按账号保存顺序（即管理页的优先级）优先使用第一个账号；并发占满或仍在最小间隔内时才会用到下一个。上游返回 code 1005 或凭据刷新/鉴权失败时，把这一个账号标记为「积分耗尽 / 凭据失效」；如果此时还没向客户端发出任何事件，同一请求自动改投下一个账号，客户端仍然拿到正常结果。标记会持久化，后续请求跳过该账号，直到余额查询显示有积分、重新授权或手动「恢复调度」。若所有账号都被标记，池仍会按顺序尝试一次，让客户端看到账号自身的 403 / 401，而不是笼统的池错误。
  - **负载均衡**（`balance`）：每次请求在全部启用账号间轮流分配；`RELAY_ACCOUNT_SELECT=credits` 时改为按最近一次余额查询的剩余积分降序。适合把并发摊到多个账号上。
  - 两种模式都受 `RELAY_MAX_CONCURRENT` 限制，都满（或在最小间隔内）时最多排队 `RELAY_ACCOUNT_QUEUE_MS`，超时才返回 `503 account_concurrency_limit`。没有启用账号返回 `503 no_enabled_account`。已经标记耗尽的账号不参与轮换，只有全部标记时才作为兜底。
  - 额度/凭据错误按上游实际形态识别：SSE `event: error`（code 可为字符串，也可嵌在 `error` / `data` / `result` 里）、非 200 的 JSON 体、HTTP 200 的纯 JSON 体、`done` 事件携带已知错误码（1001/1005/4001/4008/4011/429），以及内容事件里的 `error` 字段。未识别的上游拒绝、限流（429/4008/4011）与首事件超时在尚未向客户端发出内容时也会改投下一个账号，但**不标记**账号；只有请求错误（4001）不切换，避免把同一份无效请求复制到每个账号。
  - 失败详情（时间、HTTP 状态、上游 code、message）保留在内存中，账号卡片显示「上次上游失败」，并出现在 `/admin/state` 的 `last_failure`；日志打印 `account switch from=… status=… code=… reason=…`，便于确认接管原因。
- 限流（code 429 / 4008 / 4011）以可用性优先：改投下一个账号，但**不标记耗尽**。被限流的账号冷却 30 秒（内存计时，重启清空），冷却期内排在健康账号之后；只有全部账号都在冷却或耗尽时才把它作为兜底使用。冷却中的账号在管理页显示「限流冷却」徽标。
- `/v1/models` 合并所有启用账号的目录（按 id 去重），单个账号目录拉取失败不影响其他账号；生成请求使用所选账号自己的目录解析模型。
- 不实现严格 JSON Schema、采样参数、seed、n、max_tokens / max_output_tokens 控制，以及 hosted web/file search、code interpreter、Files/PDF、音频、Embeddings、Images、Realtime、Batch。`background:true` 和不支持的内容/工具类型会被拒绝；其余部分未知参数会被忽略。需要严格 OpenAI 语义的客户端请先验证。
- 不支持国际版、企业 VPC / 私有部署。此版本支持手动个人积分查询和企业套餐额度查询，尚未移植自动签到、费率及实际消费金额统计；企业消费请在官方控制台查看。没有 Windows 自动发现、DPAPI、托盘和自启动。

## 可选环境变量

调整并发、Cookie 或 IDE 版本时，直接在 `.env` 中增加对应变量，再执行 `docker compose up -d --force-recreate`。Compose 内部监听固定为 `0.0.0.0:8317`，通过其 `environment` 明确设置；`RELAY_LISTEN`、`PORT` 和 `RELAY_DATA_DIR` 通常只在本地直接运行时调整。Docker 部署请保留容器端口 8317 和 `/data`，改变宿主端口只需编辑 `compose.yaml` 的 `ports`，例如 `"0.0.0.0:9000:8317"`。

HTTPS 反向代理部署时，添加 `RELAY_SECURE_COOKIE=true`，代理保留 Host / Origin，关闭 SSE 缓冲，读取超时至少 200 秒。直接通过内网 HTTP 访问时，保持默认 false。服务不自动信任 `X-Forwarded-*`。

| 环境变量 | 默认 / 要求 |
| --- | --- |
| `RELAY_MASTER_KEY` | 必填，32 随机字节的标准 Base64 |
| `RELAY_ADMIN_PASSWORD` | 必填，不能为空，建议随机 32 字节 |
| `RELAY_MAX_CONCURRENT` | 2，允许 1–8，每个账号同时进行的生成请求上限 |
| `RELAY_ACCOUNT_QUEUE_MS` | 30000，允许 0–300000；所有账号都占满时最多排队这么久，超时返回 `503 account_concurrency_limit` |
| `RELAY_ACCOUNT_MIN_INTERVAL_MS` | 0，允许 0–60000；同一账号两次请求的最小间隔，用于避让上游限流 |
| `RELAY_ACCOUNT_MODE` | `failover`（默认，耗尽后切换）或 `balance`（负载均衡）；仅作为部署默认值，账号页切换后以保存的选择为准 |
| `RELAY_ACCOUNT_SELECT` | `round_robin`（默认）或 `credits`；只影响 `balance` 模式的排序，后者优先使用最近一次余额查询剩余积分更高的账号 |
| `RELAY_CHECKIN_ENABLED` | `true`；是否开启个人账号每日自动签到 |
| `RELAY_CHECKIN_HOUR` | 10，允许 0–23；服务端本地时间几点之后执行当天签到 |
| `RELAY_CHECKIN_MINUTE` | 0，允许 0–59；与 `RELAY_CHECKIN_HOUR` 组成触发时刻 |
| `RELAY_FIRST_EVENT_TIMEOUT_SEC` | 120，允许 1–3600；上游接受请求后迟迟不发首个事件时按 `upstream_first_event_timeout` 失败 |
| `RELAY_SECURE_COOKIE` | false，HTTPS 反向代理部署设 true |
| `RELAY_DATA_DIR` | 本地 `data`，镜像 `/data` |
| `RELAY_LISTEN` | `0.0.0.0:8317`，本地直接运行可设 `127.0.0.1:8317` |
| `PORT` | 8317，服务与镜像健康检查使用 |
| `TRAE_IDE_VERSION` | 3.4.0，来自参考登录实现默认值，可覆盖 |
| `TRAE_IDE_VERSION_CODE` | 20260919，协议参考值，可覆盖；应与实际可用 IDE 构建对应 |

上游错误码并不可靠：同一个 `4011` 既用于真实限流，也用于拒绝库默认 UA 的请求，遇到「积分充足、账号刚注册却全部 4011」时先核对 `User-Agent` 是否被改成库默认值。

生成请求的设备身份同样被上游核对：客户端发的是 **15 位数字** `x-device-id` 与 **64 位十六进制** `x-machine-id`，而网页登录保存的 device id 是 UUID、machine id 是 128 位十六进制，上游对这两种形状回 `4011`（与限流同一码、同一文案）。因此 `streamOnce` 发送聊天请求时改用由 `userId` 稳定派生的 15 位数字与 64 位十六进制，登录、刷新与模型目录仍沿用注册时的身份；账号不需要重新登录。

`llm_utils_chat` 仍可能被端点级拒绝（HTTP 403 或流内 4011，`access_rejected [U002]`）。此时个人账号会在尚未输出内容前，用同一账号回退到官方桌面端的主对话端点 `POST /api/agent/v3/create_agent_task`：请求体按客户端格式 AES-256-GCM 加密，工具走 `mcp_tool_list` / `mcp_tool_name`，返回的 `run_mcp` 还原为客户端声明的工具调用。成功后该账号一小时内优先走 agent-v3。带当前轮图片的请求不切换通道（agent-v3 的图片上传尚未移植）。 此备用通道需要部署环境提供 `TRAE_AGENT_V3_KEY`（32 字节十六进制）；不要将真实值写入仓库。未配置或值无效时，不会发送备用通道请求，旧通道仍照常工作。Docker Compose 可通过本地 `.env` 提供该变量。

自 2026-12-26 起，Trae CN 对 `llm_utils_chat` 与 `create_agent_task` 两个 v3 端点都回 `4011 access_rejected [U002]`，官方 3.4.44 客户端改用 `POST /api/agent/v5/generate`。个人账号（无当前轮图片）因此**先走 agent-v5**：请求体沿用同一把 `TRAE_AGENT_V3_KEY` 做 AES-256-GCM 封装，模板来自客户端 3.4.44 的 agent-run 信封（`v5template.json`，随二进制内嵌），版本头为 `3.4.44 / 20261222`。v5 的流式事件（`output_text_delta`、`reasoning_delta`、`tool_call_delta`、`context_config`、`history`、`token_usage`、`request_completion`）在 `agentv5.go` 里翻译成原有事件；客户端声明的工具作为 `client` MCP 服务器的延迟工具随请求发出，模型先 `ToolSearch` 拿 schema、再 `DeferExecuteTool` 调用，回包里的 `run_mcp`/`DeferExecuteTool` 还原为客户端声明的工具调用，续轮带上 `context_id` 与 `history_id_list`。一轮没有进展超过 120 秒按失败处理，最多跟 10 轮。v5 成功后该账号一小时内优先 v5；v5 未输出任何内容就失败时，回落到原来的 v3 链路（`llm_utils_chat` → `create_agent_task`）。带当前轮图片的请求仍只走旧通道（v5 的图片上传未移植）。Trae CN 的 v5 只在 `solo_agent` 这一轮把客户端声明的工具桥成 `ToolSearch` / `DeferExecuteTool`；`chat_v3` 那一轮是它的只读 Chat Mode，不认客户端工具（模型会自称 Chat Mode，甚至把工具调用写成 <DSML> 文本）。因此**带工具的轮次**先按 `solo_agent` 问 v5，被上游拒绝（如 500 5900000）再按模型原本的 function 问；不带工具的轮次仍用模型原本的 function。`solo_agent` 轮里模型若调用 Trae 自己的内置工具（如 `ExperienceRecall`），v5 桥会回一个“此客户端不可用”的 tool_result 并沿用同一 `context_id` 续轮，让模型改用客户端声明的工具（最多 3 次）。实测（2026-12-27/28）：`deepseek-v4.1-flash-1214`、`doubao-seed-2.2-turbo` 带工具均返回 `finish_reason: tool_calls`（流式与非流式、工具结果回传的追问也正常）；`solo_agent` 的模型（`deepseek-v4.1-flash`、`kimi-k3.2-flash` 等）不受影响；`glm-5.4` 在 v5 上返回 `code 1005`（模型级额度/套餐限制），会回落到 v3 并报 `upstream_rate_limited`。

**v5 的长对话有两个坑，均已按 magpie 的做法处理**：(1) 扁平化后的 prompt 超过约 19 万 token 时，v5 会在 ToolSearch 回合之后返回 `request_completion: {"status":"compaction_required",...}`（因为我们总是 `history_id_list: []`，服务端没有可压缩的历史）。`v5FitPrompt` 用粗估 token（CJK 0.6/字符、其余 0.4/字符，另减工具 schema）把 prompt 压到 18 万 token 以内：保留全部 system 消息与最新若干轮，放不下时用 `[Earlier messages were omitted.]` 占位，单条消息超预算时保留其末尾并在开头标 `[The start of this message was omitted.]`。(2) 长历史里有很多 `[Assistant called tool ...]` 记录时，模型会模仿这种形式、直接以裸工具名发起调用；v5 对裸名调用不发送 `tool_call_delta`（只在下一轮历史里回一条 `Tool's name X is not available in given tool list` 并结束本轮，`finish_reason: tool_calls` 但没有工具调用），客户端只看到一段文字。因此有工具时会在 prompt 末尾追加一段 `[Tool use in this session]` 规则，明确要求每次工具调用都必须 `ToolSearch({"tool_names":[...]})` → `DeferExecuteTool({"toolName":...,"params":{...}})`，不能写成纯文本。另外 `request_completion.status` 不是 `completed` 时（如 `compaction_required`）现在返回带状态的错误 `upstream_v5_compaction_required`，不再误报 `upstream_closed_without_done`。

IDE 版本头属于上游非公开兼容协议，本项目不自动探测或声称固定值永远有效。遇到模型目录异常时，先检查参考客户端当前版本与构建日期，再更新环境变量。

`state.enc` 包含账号凭据、API Key、模型设置和最近 500 条使用记录，整体采用 AES-256-GCM 加密；每次写入使用新随机 nonce，带版本 AAD，临时文件 fsync 后替换。主密钥来自部署环境，**不要与 volume 备份存放在同一位置**。备份和恢复必须同时保留原主密钥；密钥丢失无法恢复，加密文件损坏或密钥错误会拒绝启动。此版本不提供在线主密钥轮换。

管理页不回传 token / refresh token / 私钥；上游身份查询返回的 Password 不保存。运行日志只记录启动、本地存储错误和生成失败的状态、脱敏错误码与上游错误 message，不记录请求体、回调或账号 token。生成失败的具体类别通过 HTTP 状态、脱敏错误码及使用记录呈现。

控制台按任务分为四个页面，各有独立 URL：`/`（账号，`/accounts` 等价）、`/models`、`/keys`（`/access` 等价）、`/usage`。这些路径与 `/v1/*`、`/admin/*` 一样由服务端直接返回同一个内嵌外壳，页面切换走 History API，登录态由 `relay_admin` Cookie 承担，所以任意地址在未登录时都会先显示登录框。

控制台不保存任何服务地址配置：`BASE URL` 与页脚服务地址都取自浏览器的当前访问地址（`location.origin` + `/v1`），换 IP、加域名或改反向代理端口后无需改服务端配置，客户端把该地址填进 `base_url` 即可。反向代理需保持路径前缀为 `/`（`/v1/*`、`/admin/*`、`/app.js`、`/style.css` 及上述四个页面路径均为绝对路径）。

管理会话 12 小时，HttpOnly + SameSite=Strict；重启和退出后需重新登录。所有管理写操作要求 JSON，同源 Origin 检查。管理登录限流，最多 64 个会话、8 个待授权流程。服务最多 64 个活跃 API/管理请求；请求体 16 MiB、头部 32 KiB、上游单 SSE 事件 2 MiB、累计事件 48 MiB、文本输出 32 MiB、128 个工具调用。单请求 180 秒，连接与响应头独立超时，首事件超时默认 120 秒，下游写入超时 30 秒。客户端断开会取消上游；收到 SIGTERM / Ctrl+C 后取消在途请求并优雅退出。

账号变更会在有生成请求时返回 `409 requests_in_flight`。元数据请求与凭据刷新串行协调，避免删除账号后被刷新写回。单 volume 仅允许一个进程写入。

## 本地构建与验证

Go 1.25+，只依赖标准库：

```sh
go test ./...
go vet ./...
go build -trimpath -o relay .
./relay keygen  # 仅生成随机主密钥后退出
export RELAY_MASTER_KEY='上面的值'
export RELAY_ADMIN_PASSWORD='独立的随机管理密码'
export RELAY_LISTEN=0.0.0.0:8317
./relay
```

Windows 使用 `$env:RELAY_MASTER_KEY=...` 等环境变量和 `relay.exe`。Linux 交叉编译：

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o relay-linux-amd64 .
```

测试通过本机临时 HTTP 服务替代传输层，生产主机地址仍固定为官方域名。测试覆盖加密防篡改与恢复、权限隔离、CSRF、密钥轮换、原生聊天协议、SSE/断流、工具/图片/思考、Responses 生命周期与多轮、PKCE/P-256、个人授权/旧刷新/企业刷新与身份验证、可信主机限制、用量归属、取消及并发。它们验证移植逻辑，不能替代官方真实兼容性测试。

完整验证记录见 [VALIDATION.md](../VALIDATION.md)。

## 管理接口补充

这些接口需要管理 Cookie，同样要求 JSON 请求和同源 Origin；API Key 不具备管理权限。

| POST 路径 | 请求示例 | 说明 |
| --- | --- | --- |
| `/admin/account/check` | `{"id":"账号 ID"}` | 身份 + 实时目录检查，不发送生成请求 |
| `/admin/account/balance` | `{"id":"账号 ID"}` | 查询个人积分 / 企业套餐额度 |
| `/admin/model/test` | `{"id":"上游模型 ID"}` | 发一条最小生成请求验证模型可用；返回 ok、耗时、接管账号、回复片段与上游 code |
| `/admin/account-mode` | `{"mode":"failover"}` | 切换账号池策略；`balance` 为负载均衡 |
| `/admin/account` | `{"id":"账号 ID","action":"move","delta":-1}` | 调整优先级；`top` 置顶，`recover` 清除单个耗尽标记，`recover-all` 清除全部；`enable` / `disable` / `rename` / `delete` 管理账号 |
| `/admin/key` | `{"action":"create","name":"工作站"}` | 创建独立 Key，响应仅此时带完整密钥 |
| `/admin/key` | `{"action":"disable","id":"密钥 ID"}` | 另支持 enable、delete；rename 还需 name |

诊断接口以 `ok` 字段标识查询是否成功，并附检查时间。HTTP 200 本身不表示账号验证成功。余额与诊断结果保存在加密状态中。模型自检走正常账号池与模型解析，提示词固定为 `Reply with the single word OK.`，因此会消耗少量积分；但它只做诊断，**不会标记耗尽、不会冷却账号、也不写入「上次上游失败」**，失败时在 `attempts` 中逐个列出账号与上游 code。同一时刻最多 2 个自检，整体 45 秒超时，失败返回 `ok:false` 与 `error`/`code`/`message`。

账号的启用/停用/重命名只影响后续选择，因此在有请求进行中时也立即生效；删除会移除凭据，所以池内仍有进行中请求时返回 `409 requests_in_flight`，管理页对应按钮置灰并说明原因。`/admin/state` 额外返回 `account_mode`、每账号 `busy`、`cooling_until`、`exhausted` 与 `last_failure`，供控制台展示调度状态与失败原因。个人余额移植自原项目 `ide_user_ent_usage`：优先 usage_summary，其次积分事件，最后有效权益包；企业只显示官方 plan_attribute 套餐额度，不推算剩余金额。未使用真实账号实测。

## Web UI 定时刷新

管理会话下的 `POST /admin/balance/refresh` 复用 `/v1/balance` 的缓存、刷新门和并发限制；仍需管理 Cookie、JSON 请求和同源 Origin，普通 API Key 不具备管理权限。用于可见页面的余额自动查询，响应语义与池余额 API 相同。

前端单一轮询循环：状态间隔 15 秒，余额约 60 秒，慢请求顺延且不重叠；单轮超时 45 秒。重绘只在当前页面数据变化且没有待编辑内容时发生，并保持滚动位置；切换页面才回到顶部。隐藏页面/退出登录取消请求，恢复可见或网络恢复后立即刷新。取消的余额查询不会用失败结果覆盖此前状态。生产部署无 Node 依赖；开发时可用 `node --test scripts/auto-refresh.test.cjs` 检查轮询调度。
