# llm-cleanproxy

面向 OpenAI 兼容接口的本地代理与会话清理工具：

- **在线网关**：清洗模型回复里的泄漏包装标签、DSML 片段、路由推理内容，支持非流式 JSON 与 SSE 流式响应。
- **离线清理器**（Python）：批量清理 OMP JSONL 会话，与网关共用同一份标签规则。
- **对齐矩阵**：`docs/design/ALIGNMENT-MATRIX.md`，锁定旧实现行为与有意改进。

## 快速开始

需要 Go 1.26+；离线清理器只依赖 Python 3 标准库。

```bash
go build -o llm-cleanproxy ./cmd/llm-cleanproxy
cp config.example.json ~/.config/llm-cleanproxy/config.json  # 填 baseUrl / apiKey
./llm-cleanproxy --check-config
./llm-cleanproxy
```

默认监听 `127.0.0.1:18080`，读取配置：
`~/.config/llm-cleanproxy/config.json`，或显式 `--config /path/config.json`。
旧路径不兼容，必须使用新路径。

常用检查：

```bash
./llm-cleanproxy --check-config
./llm-cleanproxy --print-config
./llm-cleanproxy --version
./llm-cleanproxy --listen 127.0.0.1:18081 --upstream https://example.test/v1
```

## 架构

```text
cmd/llm-cleanproxy/          CLI、参数合并、启动与优雅退出
internal/config/             配置结构、默认值、合并与校验
internal/rules/              共享规则清单 rules.json（go:embed）
internal/sanitize/           标签/DSML 状态机、summary gate、异常统计
internal/protocol/openai/    OpenAI JSON 与 SSE 适配
internal/jsonedit/           字节区间 JSON 解析与最小补丁编辑
internal/sse/                SSE 事件级读写与大小限制
internal/proxy/              HTTP 反向代理、转发、超限、日志、指标
internal/server/             http.Server 生命周期与优雅关闭
internal/obs/                原子计数与 /metrics JSON
tools/                       Python 离线会话清理器与单测
scripts/                     check-matrix-frozen.py：对齐矩阵契约冻结校验
```

数据流：

```text
Client request
  → proxy.ServeHTTP
  → upstream (OpenAI-compatible)
  → protocol/openai
  → sanitize + jsonedit (JSON) / sse + sanitize (SSE)
  → response
```

设计细节和状态机不变量见 `docs/架构设计.md`。

## 请求与响应行为

- **非流式 JSON**：只清洗 2xx、未压缩、`Content-Type` 含 `application/json` 的响应里的 `choices[].message.content`、`reasoning_content`、`reasoning`。未命中字段保留原字节；命中时只补丁改动字段，未知字段、键顺序、数字格式和转义保持不变。
- **SSE 流式**：只清洗 2xx、未压缩、`Content-Type` 含 `text/event-stream` 的响应，按事件读取、逐事件写回；支持多行 `data:`、注释、`event`/`id`/`retry`、CRLF/EOF，保留 `[DONE]`。每个 choice 独立状态，不跨请求共享。
- **标签模式**：
  - `strip`：删除对话包装标签及前缀标签。
  - `route`：将 `content` 中命中的块级内容转到 `reasoningField`（默认 `reasoning_content`）。
  - `drop`：命中后丢弃对应内容/字段。
  - `summary gate` 处理块首 `<summary>` 或 `<analysis>` 包装标签：成对或孤立都去掉包装标签并把内容继续输出；行内提及和代码围栏示例保留；溢出策略 `summary-gate-overflow` 支持 `strip`、`pass`、`drop`。
- **DSML**：默认从推理字段清理 DSML 标签；`content` 只观测计数不修改；代码围栏/行内反引号内容默认保护。
- **不改动**：请求/响应头不做大小写或顺序重写；压缩响应、非 JSON、非 2xx、`HEAD`、`204`、`304` 直接透传；无法解析或超限的响应保持原样并记录指标。
- **内置地址**：`/healthz` 返回 `ok\n`；`/metrics` 返回 JSON 计数器（不包含消息正文和密钥）。
- **资源限制**：请求体、JSON 清洗大小、SSE 单行/单事件大小、并发请求数、上游响应头超时、gate 缓冲上限均可配置；超限按明确状态码或透传处理。
- **错误语义**：请求体超限返回 `413`；上游失败返回 `502`；元数据错误返回 `400`；客户端断开取消上游上下文。

## 配置

默认配置路径：`~/.config/llm-cleanproxy/config.json`。优先级：
**显式 CLI 参数 > 配置文件 > 内置默认值**。负数超时/大小参数会直接报配置错误，不会静默回退。

示例见 `config.example.json`：

```json
{
  "baseUrl": "https://api.example.com/v1",
  "apiKey": "sk-replace-me",
  "port": 18080,
  "mode": "strip",
  "tags": "think,thinking,thought,bash,parameter,seeing,brainstorm,topic,thing",
  "blockTags": "think,thinking,thought",
  "reasoningField": "reasoning_content",
  "stripMalformedLeading": true,
  "respectCodeFences": true,
  "trimLeadingWS": true,
  "stripSummaryGate": true,
  "summaryGateOverflow": "strip",
  "stripDSML": true,
  "maxGateBytes": 65536,
  "maxJSONBytes": 33554432,
  "maxRequestBodyBytes": 67108864,
  "maxSSELineBytes": 1048576,
  "maxSSEEventBytes": 8388608,
  "maxConcurrentRequests": 256,
  "responseHeaderTimeoutSec": 300,
  "shutdownGraceSec": 5,
  "dryRun": false,
  "enableMetrics": true
}
```

主要参数：

| 配置字段 | 参数 | 默认值 | 说明 |
|---|---|---|---|
| `listen` / `port` | `-listen` | 配置 `listen`/`port`，否则 `127.0.0.1:18080` | 监听地址，`port` 范围 1-65535 |
| `baseUrl` | `-upstream` | 必需 | 上游地址，仅允许 `http`/`https`，拒绝 userinfo/fragment |
| `apiKey` | 无 | 空 | 客户端未带 `Authorization` 时补 `Bearer <apiKey>` |
| `mode` | `-mode` | `strip` | `strip` / `route` / `drop` |
| `tags` | `-tags` | 共享规则 `gateway_tags` | 逗号分隔、ASCII 标签名 |
| `blockTags` | `-block-tags` | 共享规则 `block_tags` | 块级推理标签 |
| `reasoningField` | `-reasoning-field` | `reasoning_content` | `route` 的目标字段，不能为 `content` |
| `stripMalformedLeading` | `-strip-malformed-leading` | `true` | 清除前导畸形闭合标签（如 `</think>`、`think>`） |
| `respectCodeFences` | `-respect-code-fences` | `true` | 不处理 Markdown 代码围栏内标签 |
| `trimLeadingWS` | `-trim-leading-ws` | `true` | 去标签后裁剪前导空白 |
| `stripSummaryGate` | `-strip-summary-gate` | `true` | 清除块首 `<summary>`/`<analysis>` 包装标签（含成对） |
| `summaryGateOverflow` | `-summary-gate-overflow` | `strip` | summary gate 溢出策略 |
| `stripDSML` | `-strip-dsml` | `true` | 清理推理字段 DSML |
| `maxGateBytes` | `-max-gate-bytes` | `65536` | summary gate 缓冲上限 |
| `maxJSONBytes` | `-max-json-bytes` | `33554432` | 2xx JSON 清洗上限，超限透传 |
| `maxRequestBodyBytes` | `-max-request-body-bytes` | `67108864` | 请求体上限 |
| `maxSSELineBytes` | `-max-sse-line-bytes` | `1048576` | SSE 单行上限 |
| `maxSSEEventBytes` | `-max-sse-event-bytes` | `8388608` | SSE 单事件上限 |
| `maxConcurrentRequests` | `-max-concurrent-requests` | `256` | 并发代理请求上限 |
| `responseHeaderTimeoutSec` | `-response-header-timeout` | `300s` | 上游响应头超时，`0` 禁用 |
| `dryRun` | `-dry-run` | `false` | 只观测/记日志，不改响应 |
| `enableMetrics` | `-metrics` | `true` | 暴露 `/metrics` |
| `shutdownGraceSec` | `-shutdown-grace` | `5s` | 优雅退出等待时间 |

## 指标与排障

`/metrics` 输出：

- 请求：`requests`、`sanitized`、`removed_tags`、`routed_bytes`
- 规则命中：`dsml_removed`、`content_dsml_markers`、`summary_gate_stripped`、`summary_gate_overflows`、`reasoning_visible_tail`
- 异常：`json_oversize`、`json_parse_errors`、`upstream_errors`、`request_errors`、`sse_errors`、`active_streams`

日志只打印路径、模式、统计和命中类型，不打印消息正文或密钥。`--dry-run` 仍会计数、记日志，但响应保持原样。

## 离线会话清理器

一次性批量清理 OMP JSONL 会话时使用 Python 脚本，便于迭代和测试；规则从
`internal/rules/rules.json` 读取，与网关保持一致：

```bash
python3 tools/clean_thinking_tags.py --verbose          # 默认 dry-run
python3 tools/clean_thinking_tags.py --apply --verbose  # 备份后原子写入
python3 -m unittest discover -s tools -v
```

默认备份目录为 `~/.local/share/llm-cleanproxy/backups/thinking-tags/<时间戳>/`。
脚本修改范围、排除目录、备份和 `--trim-all-text`、`--no-strip-dsml` 等选项见
`docs/标签清理.md`。

## 开发与验证

```bash
make check     # gofmt 检查 + go vet + go test + Python 单测 + 对齐矩阵契约校验
make race      # go test -race ./...
make fuzz      # sanitize fuzz 5s
make build     # 生成 ./llm-cleanproxy
```

等价的手工命令：

```bash
gofmt -l .
go vet ./...
go test ./...
go test -race ./...
go test ./internal/sanitize -run=^$ -fuzz=FuzzContentParserFeedFlush -fuzztime=5s
go build -o llm-cleanproxy ./cmd/llm-cleanproxy
python3 -m unittest discover -s tools -v
python3 scripts/check-matrix-frozen.py --matrix docs/design/ALIGNMENT-MATRIX.md
```

## 文档

- `docs/架构设计.md`：包结构、数据流、状态机与不变量
- `docs/标签清理.md`：离线清理器规则、排除目录、备份、验证
- `docs/design/ALIGNMENT-MATRIX.md`：旧行为到当前实现的对齐矩阵与有意改进
