# 验证记录

日期：2026-11-05（Asia/Singapore）。原项目仅只读参考；实现与工具链均放在独立目录。

## 实际执行结果

| 项目 | 结果 |
| --- | --- |
| Go 工具链 | 官方 Go 1.25.3 windows/amd64，独立下载到工作目录 |
| `gofmt` | 已格式化全部 Go 文件 |
| `go vet ./...` | 通过 |
| `go test -race -v ./...` | **14 项全部通过，无数据竞争报告**，使用本机临时 HTTP 夹具 |
| Windows 构建 | `CGO_ENABLED=0 go build -trimpath` 通过 |
| Linux amd64 交叉编译 | `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath` 通过 |
| 前端 JavaScript | `node --check web/app.js` 通过 |
| 浏览器实测 | 本机无凭据实例：页面加载、管理密码登录、概览空状态正常；已截图 |
| Docker | PATH 和常见安装路径未发现 Docker，**未执行镜像构建和容器运行** |
| 真实 Trae 账号 | **未登录、未读取宿主凭据、未发起消耗额度请求** |

第一次沙箱执行时，沙箱临时目录替换文件和本机 TCP 连接受到限制。后续使用独立 `work/tmp` 并获准执行本机网络测试，完整测试通过。测试仅访问 `httptest` 的 localhost 服务；生产代码始终使用固定官方域名，测试专用传输层重写不会用于生产。

## 14 项测试

1. `TestEncryptedPersistence`：AES-GCM 加密恢复、无明文凭据、错误密钥和篡改拒绝。
2. `TestAuthSeparationAndCSRF`：API / 管理隔离、Cookie 属性、Origin 拒绝、密钥轮换、X-API-Key。
3. `TestSSEParsing`：CRLF、多行 data、注释与事件分发。
4. `TestNativeProtocolAndSSE`：真实上游请求体与鉴权头、JSON 字符串工具 schema、重复正文增量、reasoning、工具参数拼接、JSON/SSE 完成。
5. `TestPrematureEOFIsFailure`：缺少 done 时 JSON 502、流式错误，不能伪造完成。
6. `TestResponsesPreviousAndLifecycle`：previous_response_id 历史拼接与 Responses SSE 生命周期。
7. `TestCancellationAndConcurrency`：超并发即时拒绝、客户端取消上游、释放槽位。
8. `TestPKCEDeviceSignatureAndCallbackBinding`：S256、SPKI、公私钥配对、ECDSA ASN.1 签名和回调地址绑定。
9. `TestModelCatalogAndMultimodalTools`：模型档案合并、内部/隐藏过滤、Max、思考档位、工具图片顺序与协议标签消毒。
10. `TestStopAcrossUnicodeChunks`：跨片段中文 stop 截断及未命中尾部冲刷。
11. `TestResponseCustomNamespaceTools`：命名空间自定义工具包装和输出恢复。
12. `TestPersonalCallbackExchangeAndLegacyRefresh`：个人授权码交换、官方身份校验、旧刷新路径、禁止授权重放。
13. `TestEnterpriseCallbackTrustedIdentity`：企业刷新、可信主机/trace 校验、企业身份、拒绝保存服务端 Password。
14. `TestCacheUsageAttribution`：按 session 和 Token 总量一致性安全回填缓存用量。

## 无凭据可执行文件 smoke test

构建产物监听独立的 `127.0.0.1:18317`，使用临时测试管理密码和随机主密钥，未关联真实账号。

| 检查 | 实际结果 |
| --- | --- |
| GET `/health` | 200 |
| 未认证 GET `/v1/status` | 401 |
| 未认证 GET `/admin/state` | 401 |
| 管理登录与 GET `/admin/state` | 200，账号和模型均为 0 |
| API Key 轮换 | 成功，返回一次性新 Key |
| 无账号 GET `/v1/models` | 503 |
| 无账号 POST `/v1/chat/completions` | 503 |
| 无账号 POST `/v1/responses` | 503 |
| GET `/` | 200，含 CSP |
| `relay healthcheck` | exit 0 |
| 重启后使用已轮换 API Key GET `/v1/status` | 200，加密数据恢复成功 |

终端测试进程在验证后停止。浏览器截图仅含无凭据管理概览，无上游 token。

![管理界面无凭据实测](docs/management.png)

## 尚未验证

- 官方网页是否在浏览器本机无回调监听器时，仍留下完整可粘贴授权 URL；个人和 SaaS 的实际网页登录。
- 真实账号的设备注册、令牌刷新、当前 IDE 版本头、模型目录权限与实际模型生成。
- 图片、工具、Max、reasoning 和账单用量在当前真实上游的兼容性。
- Docker 镜像拉取/构建、Linux 容器启动和镜像中非 root volume 权限。WSL 原生 Linux 进程的健康检查和 SIGTERM 行为已验证，见下方补充记录。
- HTTPS 反向代理、Secure Cookie 和外网 SSE 传输。

以上边界没有用模拟成功代替，也没有声称已通过线上验证。README 给出部署、远程粘贴回调流程和已知功能差异。

## WSL 补充验证

2026-11-05，按用户要求在已运行的 WSL2 Ubuntu 24.04.5 LTS（x86_64，内核 6.6.87.2）验证。未安装系统包、未使用 sudo、未修改系统配置、用户配置或现有 Go；未启动或停止发行版，未启动 Docker 守护进程。

现有 `/usr/local/go/bin/go` 报告 Go 1.26.4，但编译标准库 runtime 时发生 mallocHeaderSize、heapBitsInSpan 等重复定义，疑似已有工具链混装。该工具链未修复、覆盖或删除。独立测试缓存、临时目录、数据和另行下载的官方 Go 均置于本项目 `work/wsl`，只对测试子进程设置环境变量。

使用项目目录内的官方 **Go 1.25.3 linux/amd64** 完成：

- `go test -race -v ./...`：14 项全部通过，无数据竞争报告。
- `go vet ./...`：通过。
- `CGO_ENABLED=0 go build -trimpath`：WSL 原生构建通过。
- 对该 WSL 原生构建再次执行完整 smoke test：全部通过，验证脚本最终退出码为 0。

原始记录：[WSL 测试日志](docs/wsl-tests.log)、[WSL smoke 结果](docs/wsl-smoke-results.json)。

原先交叉编译的 Linux 二进制已在 WSL 实际运行，下列检查全部通过：

| 检查 | 实际结果 |
| --- | --- |
| 健康检查 | 200，CLI healthcheck exit 0 |
| 未认证 API / 管理访问 | 401 |
| 管理登录、空账号/模型概览、API Key 轮换 | 通过 |
| 无账号模型、Chat、Responses | 均为 503 |
| 内嵌 Web 页面 | 200 |
| SIGTERM 正常退出 | exit 0 |
| 重启后的加密 API Key 恢复 | 200 |
| 状态文件不含明文 API Key / 管理密码 | 通过 |
| 重启实例再次 SIGTERM | exit 0 |

测试只监听临时分配的 `127.0.0.1` 端口，测试进程均已退出。Ubuntu 未发现 Docker / Podman 命令、Docker socket 或 Docker Desktop WSL 挂载；遵照不改变用户环境的要求，没有安装或配置容器运行时，因此仍不能声称 Docker 镜像实测通过。

## 内网部署配置修订验证

后续修订将 Compose 宿主映射改为 `0.0.0.0:8317:8317`，明确配置容器监听 `0.0.0.0:8317`；取消 Compose 变量模板，通过 `.env` 仅要求管理密码和加密主密钥。README 按内网部署重写，原仓库在 README 和管理页注明，新增首次配置生成脚本。

- 使用 WSL 已有 PyYAML 解析 Compose，校验固定宿主映射、容器监听和 `.env` 加载配置，通过；这不是 Docker Compose 实际运行验证。
- `sh -n scripts/init-env.sh` 通过；在项目临时目录执行，确认生成的主密钥解码后为 32 字节、管理密码符合长度要求、配置仅含两项。
- 重复运行脚本返回非零，已有 `.env` 内容保持不变。
- WSL `go test ./...` 的 14 项现有测试及 Linux 原生构建通过。
- 清除测试子进程的 `RELAY_LISTEN`，确认程序默认通配监听；Linux 可能以双栈 socket 表示。通过 WSL 实际非回环 IPv4 地址访问 `/health`，返回 200。
- 内嵌页面包含原仓库链接；测试进程 SIGTERM 退出码为 0，已停止。

测试缓存、配置和数据均位于本项目 `work` 下，没有修改系统配置或使用真实账号。Docker 容器运行的验证边界保持不变。

## 账号诊断、多密钥、余额与 UI 更新

新增 4 项离线测试，当次完整套件为 **18 项**；WSL `go test -race -v ./...` 全部通过、无数据竞争报告，Windows `go vet`、Windows/Linux 原生构建及 JavaScript 语法检查通过。

- `TestMultipleKeysMigrationAndRevocation`：新增密钥与旧密钥并存、独立启停/重命名/撤销、加密重启恢复、列表不返回完整密钥、API 与管理权限隔离。
- `TestPersonalBalanceAndMetadataCheck`：验证官方身份和两类目录，不访问生成接口；个人 `ide_user_ent_usage` 请求和权威积分口径；诊断与余额持久化。
- `TestBalanceParsingAndFailures`：积分字段回退、0 余额、过期权益包过滤、非有限值拒绝、401 和未知账号错误。
- `TestEnterpriseQuotaIsNotRemainingBalance`：官方身份验证、企业套餐额度读取，保持剩余额度未知，不将套餐总额冒充余额。

实际浏览器使用本机无账号临时实例验收了管理登录、新概览和密钥列表，见 [界面](docs/management.png) 与 [密钥管理](docs/keys.png)。账号卡片上的诊断和余额功能使用离线 HTTP 夹具验证，没有使用真实账号或消耗额度。

新数据兼容旧加密状态，原 API Key 保留可用。余额手动查询，不自动产生后台查询；企业金额计费不可用时展示官方控制台入口。真实账号与 Docker 的未验证边界保持不变。

## 管理密码长度要求移除验证

管理页登录密码不再要求最少 16 字符：`newApp` 只拒绝空密码，其他长度均可启动并登录；`scripts/init-env.sh` 仍生成 32 字节随机密码。

- `TestAdminPasswordOnlyRequiresNonEmpty`：单字符密码启动并登录成功，错误密码返回 401，空密码拒绝启动。
- `go vet ./...` 通过；`go test -race ./...` **19 项全部通过，无数据竞争报告**。
- Docker 容器运行与真实 Trae 账号的未验证边界保持不变。

## 上游错误语义与重试补全验证

生成失败不再统一折叠为 `502 upstream_request_failed`：`upstreamFailure` 按上游状态与错误码映射为 401 / 403 / 429 / 400 / 502，响应保留脱敏 `code` 与上游 `message`，并写一行不含凭据的运行日志。流内 `error` 事件 code 1001 与 HTTP 401 一样刷新凭据后重试一次，仅在尚未向客户端发出事件时重试；新增首事件超时（`RELAY_FIRST_EVENT_TIMEOUT_SEC`，默认 120 秒），超时报 `upstream_first_event_timeout`。

新增 4 项离线测试，当次完整套件为 **23 项**，`go test -race ./...` 全部通过且无数据竞争报告；`gofmt -l .` 无输出、`go vet ./...` 通过、原生构建通过。

- `TestUpstreamErrorsKeepStatusAndMessage`：code 4011 → 429 `rate_limit_error`、1005 → 403 `insufficient_quota`、4001 → 400 `invalid_request_error`，非流式与流式请求状态一致，错误帧带上游 message，且不输出 `[DONE]`。
- `TestExpiredTokenMapsTo401`：HTTP 401 且刷新失败时返回 `401 authentication_error`，message 为上游原文。
- `TestStreamAuthErrorRefreshesOnce`：流内 code 1001 触发刷新并重试一次，第二次请求使用新 token 成功，新 token 落盘。
- `TestFirstEventTimeoutIsReported`：上游 100 毫秒内无事件时返回 `502 upstream_first_event_timeout`。

## 多账号池验证（2026-11-05；默认策略已被后文《多账号调度模式》取代）

启用多个账号时不再只用第一个账号：`pick` 按轮询（或 `RELAY_ACCOUNT_SELECT=credits` 时按最近余额降序）选择可用账号，每个账号受 `RELAY_MAX_CONCURRENT` 限制，全部占满或仍在 `RELAY_ACCOUNT_MIN_INTERVAL_MS` 间隔内时最多排队 `RELAY_ACCOUNT_QUEUE_MS`（默认 30 秒），超时返回 `503 account_concurrency_limit`，无启用账号返回 `503 no_enabled_account`。`/v1/models` 合并所有启用账号目录，后台目录刷新也遍历全部启用账号。

新增 3 项离线测试，当次完整套件为 **26 项**，`go test -race ./...` 全部通过且无数据竞争报告；`gofmt -l .` 无输出、`go vet ./...` 与原生构建通过。

- `TestPoolRoundRobinAndQueue`：两个账号轮流选中；都占满时等待约 50 毫秒才报 busy；释放后立即可用；排除名单生效。
- `TestPoolCreditOrderAndMinInterval`：余额 900 / 10 / 未知按降序选中；最小间隔内第二轮换到另一账号。
- `TestModelsMergeAcrossAccounts`：`/v1/models` 同时返回两个账号各自独有的模型。

未验证边界：真实多账号的上游并发与限流表现未实测（本地实例只有一个 Trae 账号），排队与选择逻辑仅由离线夹具覆盖。

## 上游 User-Agent 修复

Go 默认的 `User-Agent: Go-http-client/1.1` 会被上游当作非客户端流量，返回 SSE `event:error {"code":4011,"message":"...exceeded the rate limit..."}`；同一 token、同一请求体、同一组 IDE 头下改成 `Trae/3.4.0` 即可正常生成，`curl/8.5.0`、`Python-urllib/3.11`、`Go-http-client/2.0` 均被同样拒绝。修复为所有上游请求发送 `User-Agent: Trae/<IDE 版本>`。

新增测试 `TestUpstreamRequestIdentifiesDesktopClient` 断言上游收到该 UA，当次完整套件 27 项、`go test -race` 通过。

真机验证：容器重建后 10.45:8317 对 `deepseek-v4.1-flash` 的流式与非流式请求均返回 200 与真实内容（此前稳定 `429 upstream_rate_limited`）。

## 每日签到

个人账号每日签到的请求序列、多键状态判定、稳定设备标识与重试策略均按参考实现迁移：

- 稳定设备标识：`sha256("TraeRelay-checkin-probe:" + userId)` 前 8 字节大端转整数，映射为 `100000000000000 + v % 900000000000000`，只用于签到请求的 `x-device-id`，不改变网页登录的设备身份。
- 状态判定支持 `checked_in` / `did_checked_in` / `already_checked_in` / `checkin_status` 等多种上游写法，`checked_in` 优先，避免 `did_checked_in=false` 覆盖已签到；上游 `code` 深层搜索，`9095` 视为账号级拒绝。
- 领取后用 `pay/ide_user_ent_usage` 的账户总额前后对比确认入账，再刷新积分；claim 失败时先复查 status，确认已签到才记为待确认，不重放 claim。
- 同一天内成功、已签到、账号拒绝、待确认都不再重复领取；失败则 15 分钟后重试；跨天重新执行。

新增 6 项离线测试（稳定标识向量、状态解析、领取并确认、claim 失败不重放、签到使用稳定设备标识、due 规则），完整套件 **33 项**，`go test -race ./...` 通过，`gofmt`/`go vet` 干净。

未验证：真实上游签到成功路径未在本次改动中实测（需要真实账号当日未签到）。

## 模型卡片与计费倍率（2026-11-06）

新增 `TestPricingProfilesAndDiscounts`、`TestPricingUnknownZeroAndMalformed`、`TestPricingDetailOverrideAndMerge` 三项测试，覆盖字符串/对象目录字段、父级/详情覆盖、普通/Max 分离、活动前原价、会员与活动价、闲时窗口、有效 0、未知/负值/非有限值。完整现有测试套件在 WSL `go test -race -v ./...` 下通过，无 race 报告；Linux 构建及前端 JavaScript 语法检查通过。

模型页（`/models`）用卡片展示目录：搜索名称/ID/提供方、按已启用/图片/思考/Max 筛选，卡片内就地编辑别名、思考档位、Max 与启用，保存后才写入设置；切换 Max 时倍率区改用 `max_pricing`，缺失时显示“上游未提供”，不按 0 或普通档位推算。截图见 [模型目录](docs/models.png)。

本机预览实例（127.0.0.1:8321，使用复制出的加密状态，未触动线上容器）的验收记录：

- 目录 18 个模型均返回 `pricing` 与 `max_pricing`，卡片显示基础倍率与活动/会员倍率。
- 搜索 `doubao` 过滤到 4 / 18；清空搜索后该卡片未保存的别名与 Max 勾选仍在。
- 保存后 `/admin/state` 返回 `{"Doubao-Seed-2.1-Pro":{"alias":"doubao-pro","max":true}}`，刷新页面后正确恢复，保存按钮在无改动时禁用。
- 关闭启用开关时卡片变暗并显示“已停用”，恢复后提示消失。
- 窄屏 390 宽下单列卡片，字段与倍率区换行正常。
- 管理页四个页面路径（`/`、`/models`、`/keys`、`/usage` 与别名 `/accounts`、`/access`）均返回同一外壳，直接深链可打开并保持登录态，浏览器前进后退切换页面。

真实上游倍率与账号折扣资格仍未通过真实账号验证。

## 紧凑模型列表（2026-11-06）

在最新四页控制台上保留路由与侧栏，只将模型页改为紧凑横向行，折叠别名、思考档位和 Max 编辑区，名称/能力/倍率/启用与保存常显。独立演示目录加载 18 个模型验收，未使用真实账号。另修正有未保存草稿时重新绘制列表的保存按钮状态。

与远端四页路由改版合并后再次在 `/models` 验收：18 个演示模型默认显示为紧凑行，偏好展开后可编辑别名/Max，折叠后保存按钮保持可用，保存及刷新后 Max 状态正确恢复。截图已更新为四页控制台中的紧凑列表。JavaScript 语法检查通过，验收进程仅使用项目临时数据。

## 下游余额 API（2026-11-06）

新增 `GET /v1/balance`，沿用 Bearer / X-API-Key 鉴权，查询启用账号池；个人积分按同一单位汇总，企业套餐额度单列。结果缓存 60 秒，并发轮询合并等待，每次最多同时查询 4 个账号。未知余额为 null，部分失败标记 complete:false，全部失败返回 502；不向下游返回账号名称、上游身份或凭据。

新增 5 项离线 HTTP 夹具测试：

- `TestBalanceAPIAuthAggregateAndCache`：认证、排除停用账号、合计、有效零余额、缓存命中/过期、隐私字段排除。
- `TestBalanceAPIPartialFailuresAndUnknown`：部分失败和全部失败、过期旧值不冒充成功、不原地修改共享缓存。
- `TestBalanceAPIEnterpriseQuotaIsSeparate`：企业套餐额度单列，未知剩余额度不充作 0 或积分；无启用账号返回 503。
- `TestBalanceAPIConcurrentPollsCoalesce`：8 个并行轮询只产生一次实际查询。
- `TestBalanceAPIKeyRevocationAndCancelledWait`：X-API-Key、停用 Key 拒绝、取消等待正常返回。

完整套件 `go test -race -v ./...`、`go vet ./...` 和 Linux 构建通过，原始记录见 [余额 API 测试](docs/balance-api-tests.log)。全部使用本机离线夹具，不调用真实账号。旧 Compose 检查脚本包含已过时的无变量断言，首次测试后的该断言失败；最终使用独立回归脚本完整运行，退出码为 0，没有更改现有 Compose 配置。

接口是自定义的池余额查询，非 OpenAI 标准美元账单接口；router 接入与字段语义见 [BALANCE_API.md](docs/BALANCE_API.md)。Docker 和真实上游验证边界保持不变。

## Web UI 自动更新（2026-11-06）

新增单一、可取消的前端轮询器：可见且已登录时每 15 秒请求状态，按余额实际查询时间约每 60 秒自动查询启用账号；与下游 API 共用缓存和刷新门。新增管理 Cookie 鉴权的余额刷新入口，不向前端下发 API Key。

- 6 项 Node 内置测试全部通过：缓存实际时间、不可用页面跳过请求、慢请求不重叠、暂停取消不误报、失败重试、超时恢复。
- 新增 Go 管理刷新测试，验证 API Key 不能调用管理端点、管理 Cookie 可复用余额缓存；客户端取消不会覆盖原余额。
- 完整 WSL `go test -race -v ./...`、`go vet ./...` 和 Linux 构建通过。最初取消测试的 HTTP 夹具清理因未读请求体而阻塞，补上读体与显式释放后完整重跑通过；仅停止了项目临时目录内该测试进程，未改动 WSL 服务。
- 实际桌面浏览器通过独立演示传输验收：未点击余额查询按钮即出现演示积分；状态更新时间从 10:28:05 推进到 10:28:35，密钥名称输入框仍保留原文本与焦点。见 [演示截图](docs/auto-refresh.png)。演示传输全部在进程内返回，不连接真实上游。
- 自动重绘只在当前页面数据变化且没有待编辑内容时发生，模型搜索/筛选、草稿与折叠状态保持；登出、隐藏与页面离开停止轮询。截图不代表真实账号余额。

真实上游和 Docker 运行的既有验证边界保持不变。

## 多账号调度模式（2026-11-29）

账号不再只能启用一个：`/admin/account` 的 `enable` 只启用目标账号，不再停用其他账号。账号池新增两种模式，由 `poolMode()` 读取加密状态中的选择，未选择时回落到 `RELAY_ACCOUNT_MODE`（默认 `failover`），可在账号页即时切换：

- **耗尽后切换**（`failover`）：按保存顺序（管理页 `↑` / `↓` 调整的优先级）优先使用第一个可用账号，并发占满或最小间隔内才溢出到下一个；不会在有额度时主动轮换。
- **负载均衡**（`balance`）：按轮询（`RELAY_ACCOUNT_SELECT=credits` 时按最近余额降序）把请求分给全部启用账号。

上游返回 code 1005，或凭据刷新/鉴权失败（HTTP 401、code 1001）时，`chat` 把该账号标记为 `quota_exhausted` / `auth_failed` 并持久化；若此时尚未向客户端发出任何事件，同一请求改投下一个账号，客户端仍拿到正常结果；标记的账号在后续请求中被跳过，余额查询显示积分回补、重新授权或手动「恢复调度」后清除。全部账号都被标记时仍按顺序尝试一次，让客户端拿到账号自身的 403 / 401，而不是新增的池级错误。（限流策略随后改为也切换，见《限流接管与冷却》一节。）

Responses 会话缓存改为按响应 id 保存（不再拼账号 id），多账号模式下 `previous_response_id` 仍可继续对话。

新增 7 项离线测试（`go test -race ./...` 全部通过，无数据竞争报告；`gofmt -l .` 无输出、`go vet ./...` 与原生构建通过），当前完整套件 **56 项**：

- `TestFailoverKeepsOneAccountUntilItFails`：有额度时始终选中队首账号；`moveAccount` 改变优先级；标记耗尽后跳过，清除后恢复。
- `TestFailoverRetriesOnQuotaAndMarksExhausted`：首个账号 code 1005 时同一次请求改投第二个账号并成功，第一个账号被标记 `quota_exhausted`；下一次请求不再使用它；清除标记后重新优先。
- `TestFailoverFallsBackWhenEveryAccountIsExhausted`：全部账号耗尽时仍返回兜底账号，不产生新的池级错误。
- `TestPoolModesSelectDifferentAccounts`：failover 不轮换、balance 轮换，模式选择写入加密状态并在重新打开后保留。
- `TestAccountModePriorityAndRecoveryControls`：`/admin/account-mode` 切换与非法值拒绝、`enable` 不再停用其他账号、`move` 调整优先级并拒绝越界 delta、`recover` 清除标记、`/admin/state` 暴露 `account_mode` 与耗尽原因。
- `TestPositiveBalanceClearsExhaustion`：余额查询返回正数积分后自动清除耗尽标记。
- `TestPoolCreditOrderAndMinInterval` 改为显式使用 `balance` 模式，原有余额排序与最小间隔断言保持。

管理页账号页新增模式切换、优先级徽标与 `↑` / `↓`、耗尽原因与「恢复调度」按钮；`node --check web/app.js` 通过，无头浏览器渲染的 DOM 含两种模式按钮、优先级徽标与耗尽状态，界面预览见 [账号页多账号模式](docs/account-modes.png)（离线演示账号，非真实账号）。真实双账号的切换与上游额度耗尽的真机表现未实测（本地只有单个 Trae 账号），行为由离线夹具覆盖；Docker 运行边界不变。

## 多账号自动接管的容错补全（2026-11-30）

线上反馈「某个账号积分耗尽后没有切到下一个账号」。复核发现切换只识别 SSE `event: error` 顶层 `code: 1005`；真实上游可能把额度错误放在 HTTP 200 的纯 JSON 体、HTTP 403 的 JSON 体、`error` / `data` 嵌套对象或 `done` 事件里，这些形态此前只会返回 502 且不切换。

- `errorCode` / `errorMessage` 递归提取 `code` / `message`，兼容字符串数字和 `error`、`data`、`result`、`Data`、`Result` 包装。
- 非 200 响应解析 JSON 体并保留 status + code + message；HTTP 200 的非 SSE 纯 JSON 体同样按失败处理；`done` 事件携带已知错误码（1001/1005/4001/4008/4011/429）视为失败；内容事件带 `error` 字段也视为失败。
- 切换策略：额度（1005 / 402）与鉴权（401 / 1001）标记账号并改投下一个；未识别的上游拒绝、限流与首事件超时在尚未输出任何内容时也改投下一个账号但不标记；仅请求错误（4001）不切换。
- 每次失败记录时间、HTTP 状态、上游 code 与 message 到内存，账号卡片和 `/admin/state` 的 `last_failure` 暴露该详情；日志新增 `account switch from=… status=… code=… reason=…`。

新增 2 项测试（含 5 个上游形态子用例，`TestFailoverRetriesOnQuotaErrorShapes`、`TestRateLimitDoesNotSwitchAccounts`），完整套件 **58 项**，`go test -race ./...` 通过，`gofmt -l .`、`go vet ./...`、`node --check web/app.js` 通过。

未验证边界：真实账号额度耗尽时的上游报文仍未抓取，形态覆盖依据参考实现与离线夹具；部署后可在账号卡片「上次上游失败」中核对实际 status/code，若仍是未记录形态，该字段即为补判依据。

## 限流接管与冷却（2026-11-30）

按「可用性优先」的要求，限流不再直接返回给客户端：池内先改投下一个账号，成功则客户端无感。

- 触发条件：SSE 错误事件或 HTTP 响应中的 code `429` / `4008` / `4011` 或 HTTP 429。此类失败**不标记耗尽**，只把该账号移出正常轮转 30 秒（`accountCooldown`，仅内存，重启清空）。
- 选择顺序改为三级：健康账号 → 冷却中的账号 → 已标记耗尽的账号。只有全部账号都在冷却或耗尽时才会使用后排账号兜底，避免 429 直接冒泡给客户端。
- 成功请求会清除该账号的冷却；管理页账号卡片在冷却期内显示「限流冷却」徽标（`/admin/state` 的 `cooling_until`），日志打印 `account switch from=… status=… code=… reason=rate_limited`。
- 首事件超时（`upstream_first_event_timeout`）现在也会改投下一个账号，但同样不标记。

新增 `TestCoolingAccountsRemainLastResort`，`TestRateLimitDoesNotSwitchAccounts` 改为 `TestRateLimitSwitchesAccounts`（断言：请求由第二个账号完成、429 账号未被标记耗尽、失败详情保留 4011、下一个请求避开冷却账号、冷却过期后恢复）。完整套件 **59 项**，`go test -race ./...`、`gofmt -l .`、`go vet ./...`、`node --check web/app.js` 均通过。

未验证边界：上游真实限流窗口未知，30 秒冷却取自常见默认值，可能需要按实际 429 频率调整；冷却仅存在内存，多实例部署不共享。

## 控制台交互重构（2026-11-30）

账号页从「一屏卡片 + 一排按钮」改为分区结构，并把操作按使用频率分层：

- **调度面板**：模式开关、当前接管账号、健康 / 冷却 / 耗尽数量、进行中请求数同屏显示；只有一个启用账号、全部冷却或全部耗尽时给出对应说明，避免误以为模式没生效。
- **账号分区**：标题显示总数与启用数；卡片头部只保留名称与状态徽标（耗尽 / 限流冷却 / 启用状态），优先级改为卡片内紧凑的 `↑` / `⇤`（置顶）/ `↓` 控件，不再混在操作按钮里。
- **操作分层**：常用操作（启用/停用、恢复调度、验证连通性、查询余额）常显，低频管理（立即签到、自动签到、重命名、删除）收进「更多操作 ▾」，展开状态在轮询重绘后保持。
- **防误操作**：停用唯一启用账号、余额为 0 时恢复调度都会先确认；删除按钮在有请求进行中时置灰并说明原因；「进行中」在卡片与调度面板同时可见。
- **刷新与定位**：同一页面内的轮询或操作重绘保持滚动位置，切换页面回到顶部；「上次上游失败」只在 30 分钟内、冷却中或已耗尽时显示，时间改为相对描述（「刚刚 / N 分钟前」），减少噪音。

后端配合：启用、停用、重命名只影响后续选择，请求进行中即可生效；删除仍要求池内无进行中请求（`409 requests_in_flight`）。`/admin/state` 新增每账号 `busy` 与顶层 `max_concurrent`；新增 `top` 动作把账号置顶。

新增 `TestAccountRoutingChangesDuringTraffic`（进行中停用生效、删除被拒绝、状态暴露负载、空闲后删除成功），并在优先级测试中补 `top` 断言。完整套件 **60 项**，`go test -race ./...`、`gofmt -l .`、`go vet ./...`、`node --check web/app.js` 均通过；无头浏览器渲染确认调度面板、徽标、优先级控件与折叠操作区正常，无控制台错误。

未验证边界：折叠区与确认弹窗只经过无头 DOM 检查，未在真实触屏/窄屏设备上手动点验；窄屏布局沿用既有媒体查询。

## 模型可用性自检（2026-11-30）

模型页每行新增「测试」：用一条固定的最小提示 `Reply with the single word OK.` 走正常账号池与模型解析发一次真实生成，确认模型能产出内容，而不只是目录里存在。

- 接口 `POST /admin/model/test`（管理 Cookie、JSON、同源），请求 `{"id":"上游模型 ID"}`；始终返回 200，用 `ok` 表示结果，附带 `latency_ms`、`account`、`reply`（截断 80 字节）、`finish`、`usage`；失败返回 `error`/`code`/`status`/`message`。
- 只做诊断：不标记耗尽、不冷却账号、不写入「上次上游失败」，仅在 `attempts` 中逐个列出失败账号与上游 code。提示词不经过客户端 API，不写入使用记录。（初版曾在失败时标记账号，随后修复，见下文。）
- 允许测试已停用的模型（便于先验证再启用）；未知模型返回 `model_not_available`。同时最多 2 个自检（超出返回 `429 probe_busy`），整体 45 秒超时。
- 控制台在行内显示「可用 · N ms」或「不可用 · 上游 code」，悬停显示接管账号与回复片段/上游错误；结果在轮询重绘后保留，退出登录清空。

新增 3 项测试，完整套件 **63 项**，`go test -race ./...`、`gofmt -l .`、`go vet ./...`、`node --check web/app.js` 通过：

- `TestModelProbeGeneratesMinimalReply`：真实上游请求体只含一条用户消息且 `config_name` 为所选模型，返回回复、耗时与接管账号；空 ID 被拒绝。
- `TestModelProbeReportsFailureAndFailsOver`：首个账号额度失败时自检改投第二个账号成功并标记第一个账号；只有失败账号时返回 `ok:false`、`code=upstream_insufficient_quota` 与上游原文。
- `TestModelProbeUnknownModel`：目录中不存在的模型返回 `ok:false`、`error=model_not_available`。

未验证边界：自检仍会消耗真实额度，尚未在真实账号上测量单次消耗；`reply` 与 `usage` 由上游返回，夹具覆盖不代表所有模型的实际首字延迟。

## 自检误标记耗尽修复（2026-11-30）

反馈：点一次模型「测试」，失败后整池账号都被标成额度耗尽。原因是初版自检复用了真实流量的失败处理，逐账号重试时把每个返回 1005 的账号都写入了持久化的耗尽标记；而模型级拒绝（例如该模型对该账号不可用）并不代表账号积分耗尽，一次点击就把池子清空。

- 自检改为纯观察：不再调用 `noteFailure`、`coolDown`、`markExhausted`，失败只落在响应的 `attempts`（账号名 + code + message）里，控制台悬停可见。
- 池内仍会继续尝试下一个账号以判断模型到底可用不可用，但顺序与优先级不受影响。
- 新增 `POST /admin/account` 的 `recover-all` 动作与调度面板「清除 N 个耗尽标记」按钮，一次性撤销误标记（返回 `recovered` 数量，重复调用为 0）。
- 真实流量（chat / responses）仍按额度与鉴权失败标记账号；限流只冷却，不标记。

新增 `TestModelProbeFailureLeavesEveryAccountUsable`（两个账号都返回 1005 时，自检失败但两个账号都未被标记、优先级不变）与 `TestBulkRecoveryClearsEveryMark`（批量恢复数量、标记与时间戳清零、重复调用返回 0），并把 `TestModelProbeReportsFailureAndFailsOver` 的断言改为「失败账号不得被标记或冷却」。完整套件 **65 项**，`go test -race ./...`、`gofmt -l .`、`go vet ./...`、`node --check web/app.js` 通过。

未验证边界：模型级额度拒绝与账号级耗尽的差异仍依赖上游 code，无法从单次响应区分；因此自检保持只读，由人工判断是否恢复或停用账号。

## 生成请求设备身份（2026-12-11）

现象：2026-12-08 起上游对 `/api/agent/v3/llm_utils_chat` 返回 `code 4011`（"We're sorry, your requests have exceeded the rate limit."），登录、凭据刷新与模型目录都正常，但所有模型的「测试」全部显示「不可用 · upstream_rate_limited」。社区对照实验（magpie PR #2354、dsh-our-free-model #1174/#1178）指出：客户端发的是 **15 位数字** `x-device-id` 与 **64 位十六进制** `x-machine-id`，而网页登录保存的是 UUID 与 128 位十六进制，上游对后一种形状回 4011；只把对话请求的 `X-Device-Id` 换成由 userId 派生的 15 位数字即可恢复 200。

- 新增 `deviceID15` / `machineID64`：由 `userId`（缺失时用账号 ID）稳定派生 15 位数字与 64 位十六进制；已经是客户端形状的值原样保留。
- 只在生成请求上覆盖这两个头（`streamOnce`）。登录、凭据刷新与模型目录仍使用注册时的身份：`DeviceProof` 签名绑定 `DeviceInfo`，改登录侧有把登录弄坏的风险，而社区证据显示只改请求头就足够。
- 设备号与签到身份用不同盐值，避免两条流量共用同一设备身份；账号不需要重新登录。
- 新增 `TestDeviceID15Shape`、`TestMachineID64Shape`：形状、稳定性、与签到身份不重合、已合规值保留、无 userId 时仍互不相同。

完整套件 **67 项**，`go test ./...`、`gofmt -l .`、`go vet ./...` 与 Linux 交叉构建通过（Go 1.27.5）。

未验证边界：结论来自社区的单账号对照，尚未在真实账号上复现「改头后返回 200」。若部署后仍为 4011，说明命中的是 `llm_utils_chat` 的端点级配额（与设备形状无关的第二层），只能降量等窗口或改走 Remote 通道。`go test -race` 未在本机运行（缺 cgo 工具链），沿用此前 Linux 下的结论。

## Agent-v3 对话回退（2026-12-24）

现象：部分已验证可用的账号在旧对话端点收到 4011 拒绝，但模型目录等查询仍可正常进行。对照测试发现备用通道可处理部分文本对话。

- 新增备用对话协议及流式响应适配，包括工具调用、用量和结束状态转换；旧通道在尚未输出内容且收到 4011 时可以尝试备用通道。成功后暂时优先使用该通道。
- 新增请求封装、回退、优先路径、工具调用和图片请求分流相关测试。协议加密材料通过部署环境变量提供，不在源码或公开测试日志中保存。
- 原开发记录报告真实部署验证了文本流式响应与工具调用；公开记录仅保留结论，移除真实部署标识和账号相关数据。此记录不代表脱敏后的构建已重新进行真实账号验证。

未验证边界：图片上传尚未移植，仍走旧通道；长时间行为和所有模型未逐一验证。

## Agent-v5 通道（2026-12-27）

现象：2026-12-26 起 Trae CN 对 v3 的两个端点（`llm_utils_chat` 与 `create_agent_task`）都返回 `4011 access_rejected [U002]`，官方 3.4.44 客户端改走 `POST /api/agent/v5/generate`（magpie 仓库 0.2.97 / 0.2.98 的定位与实现）。本机 5 个账号实测同一表现：余额充足、账号未耗尽，`last_failure` 均为 403 / 4011 / `access_rejected [U002]`。

- 新增 `agentv5.go`：用同一把 `TRAE_AGENT_V3_KEY` 封装客户端 3.4.44 的 agent-run 信封（`v5template.json`，`go:embed` 内嵌，Dockerfile 同步 COPY），请求头为 `3.4.44 / 20261222`；把 v5 的 SSE 事件（`output_text_delta`、`reasoning_delta`、`tool_call_delta`、`context_config`、`history`、`token_usage`、`request_completion`、`error`）翻回原有事件。
- 工具：客户端声明的工具作为 `client` MCP 的延迟工具发出；模型先 `ToolSearch`，回以客户端工具 schema，再 `DeferExecuteTool`，回包还原为客户端声明的工具调用；续轮带 `context_id` 与 `history_id_list`。120 秒无进展判失败，最多 10 轮。
- 路由：个人账号（无当前轮图片）先走 v5，成功后该账号一小时内优先 v5；v5 未输出内容即失败时回落到原 v3 链路（`llm_utils_chat` → `create_agent_task`）。带当前轮图片的请求仍只走旧通道。账号池、冷却、探针语义不变。
- 测试：`TestV5RequestAndStream`（请求封装/版本头/文本流/用量/优先）、`TestV5ToolSearchAndDeferExecute`（ToolSearch → DeferExecuteTool 还原工具调用）、`TestV5FailureFallsBackToV3`（v5 失败回落 v3）；测试夹具 `fixture` 默认对 v5 端点回 404，`fixtureWith` 用于 v5 测试。

完整套件 **75 项**，`go test ./...`、`gofmt -l .`、`go vet ./...` 通过（Go 1.27.5）。

未验证边界：v5 协议来自社区逆向（magpie 0.2.98）与客户端抓包模板，没有在本机真实账号上复现成功；`v5template.json` 是脱敏后的客户端信封，字段随时间可能变化；v5 的图片上传未移植；`go test -race` 本机未运行。
## v5 下 chat_v3 模型的工具路由与内置工具（2026-12-28）

现象：v5 上线后，用 `deepseek-v4.1-flash-1214`（`chat_v3` 型）带工具请求时模型自称 Chat Mode（只读），把工具调用直接写成 DeepSeek 的 DSML 文本（`<｜｜DSML｜｜ calls>`），工具完全调不了。

- 原因：v5 只在 `solo_agent` 轮把客户端声明的工具桥成 `ToolSearch` / `DeferExecuteTool`；`chat_v3` 轮是 Trae 的只读 Chat Mode，不认客户端工具。请求里仍带 `mcp_tools`，但该 agent 不使用。
- 改法：`v5AgentFns` 决定本轮问 v5 用的 agent function——**带工具**且模型的 function 不是 `solo_agent` 时先问 `solo_agent`，再问模型原本的 function（被拒绝时逐个回落）；不带工具仍用原本 function。`runV5Turns` 循环发出，错误都无输出时才回落 v3。
- 另：`solo_agent` 轮中模型可能调用 Trae 自己的内置工具（`ExperienceRecall` 等），这类不是客户端声明的工具。`streamAgentV5` 现在用同一 `context_id`/`history_id_list` 回一个“此客户端不可用”的 `tool_result` 并续轮（最多 3 次），而不是把整轮丢成空内容。新增 `v5Continue` 复用 ToolSearch 续轮逻辑。
- 测试：`TestV5ChatV3ToolsAskSoloAgentFirst`、`TestV5SoloAgentRefusedUsesModelFunction`、`TestV5BuiltinToolIsAnsweredAndContinues`。完整套件 **80 项**，`go test ./...`、`gofmt -l .`、`go vet ./...` 通过。
- 真机（DebCostiae，5 个账号）：`deepseek-v4.1-flash-1214` 带 `bash` 工具非流式/流式均返回 `finish_reason: tool_calls`、`bash {"command":"git log --oneline -5"}`；带工具结果的追问正常续答；`doubao-seed-2.2-turbo` 先调 `ExperienceRecall`，被回“不可用”后续轮返回 `bash {"command":"git status -sb"}`；不带工具仍正常文本回答。

未验证边界：`solo_agent` 拒绝 `chat_v3` 专属模型（500 5900000）时的回落只由夹具覆盖，真机两种 `chat_v3` 模型都被 `solo_agent` 接受；v5 偶发 4011（限流文案）仍按原逻辑切换账号；图片轮次仍走 v3。
## v5 长上下文：compaction_required 与工具调用协议（2026-12-28）

现象：Hermes 会话（`deepseek-v4.1-flash-1214`）prompt_tokens 达 231,812，`ToolSearch` 之后续轮出问题；用户反馈“一到工具调用就死”，模型回复纯文本、没有 tool call。

- 实测 232k token 的单条消息：第 1 轮 `ToolSearch` 正常，续轮 `request_completion` 的 `status` 是 **`compaction_required`**（带 `compact_history_ids`），随后流结束。旧代码把它当成 `upstream_closed_without_done`，逐号重试后 502 `upstream_request_failed`。
- 修复 1：`v5FitPrompt`（移植 magpie `fitV5`，CHAR 成本 CJK 0.6 / 其他 0.4，预算 180k token 并扣工具 schema 成本）把扁平化 prompt 压到预算内：保留全部 system 消息与最新若干轮、占位 `[Earlier messages were omitted.]`、单条超大消息保留末尾。232k 的模拟裁剪后变为约 43k，第 1 轮 `ToolSearch`+bash 正常返回 `tool_calls`。
- 修复 2：`v5ToolRule` 在带工具时于 prompt 末尾追加 `[Tool use in this session]`，要求每次工具调用都走 `ToolSearch` → `DeferExecuteTool`。这是 magpie 对“长历史里模型模仿 `[Assistant called tool ...]` 裸名调用、v5 不发 `tool_call_delta` 结束时只剩文字”的修复。
- 修复 3：`request_completion.status != completed` 时返回 `upstream_v5_<status>` 错误与说明，不再伪装成流中断。
- 诊断日志：`chat request model=… stream=… messages=… roles=… tools=… names=…`、`v5 round account=… function=… finish=… parsed=… searches=… real=… names=…`、`v5 request_completion … data=…`、`v5 turn stopped … status=…`。
- 测试：`TestV5PromptBudgetDropsOldTurns`、`TestV5PromptBudgetKeepsTailOfOneHugeMessage`、`TestV5ToolRuleAppended`。完整套件 **83 项**，`go test ./...`、`gofmt -l .`、`go vet ./...` 通过。
- 真机（DebCostiae）：约 36 万估算 token（602 条消息）的长对话裁剪到 100,641 token 后，第 1 轮 `echo hello-step1`、第 2 轮 `echo bye-step2` 均返回 `tool_calls`，第 3 轮模型因历史被裁剪而重复第一步（模型行为，非协议错误）。短对话/正常工具循环不受影响。

未验证边界：没有用户 Hermes 完整会话原文，是否能消除具体那次“纯文本无工具调用”需复测；裁剪会丢失较早轮次的上下文，模型可能忘记或重复此前步骤。