# llm-cleanproxy 对齐矩阵（旧实现 → 当前实现）

> 原实现来源：迁移前旧版本 `main.go`, `proxy.go`, `sanitizer.go`, `parser.go`, `dsml.go`, `clean_thinking_tags.py`（历史对照用，旧 Go 源码不在本仓库）。
> 目标：`llm-cleanproxy`（`cmd/llm-cleanproxy`、`internal/...`、`tools/clean_thinking_tags.py`）。
> 迁移类型：同语言重写 + 项目重命名；离线清理器保留 Python 实现（I-010）。
> 已定决策：默认 upstream 必须显式配置；旧配置路径不再兼容；负数参数报错；summary overflow 默认 `strip`；Python 清理器保留。

<!-- CONTRACT-FROZEN sha256=5955b60be43d077e2442d1bb2621428c3e4231db46d9a27139f12bbc3371f7ec at 2026-12-30 11:26 -->

## 0. 规则

1. 只有一份账本，不另写进度文档。
2. 只认一个原实现来源；Mock 和旧总结不算规范。
3. 一行一个可观察行为。
4. 原行为列评审后冻结；目标/测试/状态/证据可改。
5. Errata 只追加，不偷改。
6. 行为、发现、豁免编号不混。
7. `ALIGNED` 要有能独立失败的测试。

## 1. 状态词

| 状态 | 意思 |
|---|---|
| `TODO` | 原行为已写，目标未判 |
| `ALIGNED` | 原行为、目标、独立测试三方一致 |
| `DRIFT` | 目标不符合冻结的原行为 |
| `WEAK_TEST` | 测试自证或漏失败路径 |
| `ERR_GAP` | 错误被吞、语义被压扁、没回滚 |
| `SMELL` | 并发或结构隐患 |
| `INTENTIONAL` | 经确认的偏差，引用豁免编号 |
| `ENV_ONLY` | 需硬件/系统/网络，写补测计划 |

## 2. 行为账本

| ID | 可观察行为 | 原行为（冻结） | 目标位置 | 测试 | 状态 | 证据 |
|---|---|---|---|---|---|---|
| `M-CFG-001` | 配置文件读取 | `main.go:58-73`：显式路径缺失/坏 JSON 报错；非显式缺失返回空配置；baseUrl/apiKey TrimSpace | `internal/config/config.go:67-127` | `TestLoadConfigTrimsAndErrors` | `ALIGNED` | `go test ./internal/config` |
| `M-CFG-002` | 配置优先级 | `main.go:120-158`：命令行显式值 > 配置文件 > 默认值；布尔用 *bool 区分 false 与缺省；flag.Visit 判定显式 | `internal/config/config.go:165-360` | `TestResolvePrecedenceAndDefaults` | `ALIGNED` | `go test ./internal/config` |
| `M-CFG-003` | 默认值与旧校验 | `main.go:161-271`：port=0 默认 18080，port 非 0/1-65535 报错；tags 非空且纯 ASCII；mode strip/route/drop；route 的 reasoning-field 非空；maxJSONBytes<=0 回退默认 33554432；maxGateBytes<=0 回退 65536；responseHeaderTimeout 负数回退 0 | `internal/config/config.go:205-360`；`internal/sanitize/config.go:211-360` | `TestResolvePrecedenceAndDefaults,TestBuildParserConfig` | `INTENTIONAL` | `I-001`：0 保留默认/禁用语义，负数改为配置错误 |
| `M-CFG-004` | 上游 URL 校验 | `main.go:203-209`：url.Parse 后 scheme 与 host 非空；未限制 scheme 仅 http/https | `internal/config/config.go:210-229` | `TestResolveValidationErrors` | `INTENTIONAL` | `I-002`：限制 http/https，拒绝 userinfo/fragment |
| `M-CFG-005` | block-tags 推导 | `parser.go:217-271`：显式 block-tags 自动并入 tags；未指定时默认 think/thinking/thought；若都不存在则全部 tags 作为块标签 | `internal/sanitize/config.go:258-310` | `TestBlockTagDerivation` | `ALIGNED` | `go test ./internal/sanitize` |
| `M-P-001` | 跨 chunk 完整标签剥离 | `parser.go:486-760`；`main_test.go:66-101`：`<thi` + `nking>Hel` + `lo</thin` + `king>!` 输出 `Hello!`，移除 2 个标签 | `internal/sanitize/parser.go:130-547`；`internal/sanitize/engine.go:107-148` | `TestContentParserStripSplitAndObservedTags,TestChunkBoundaryInvariant` | `ALIGNED` | `go test ./internal/sanitize` |
| `M-P-002` | 标签词表与大小写 | `parser.go:40`，`main_test.go:66-101`：默认标签含 think/thinking/thought/bash/parameter/seeing/brainstorm/topic/thing，ASCII 大小写不敏感；非标签 `<out>` 和比较运算符原样 | `internal/sanitize/config.go:149-196`；`internal/rules/rules.json` | `TestContentParserStripSplitAndObservedTags,TestDefaultRulesLoad` | `ALIGNED` | `go test ./internal/sanitize ./internal/rules` |
| `M-P-003` | 前导残留闭合标签 | `parser.go:682-695`，`main_test.go:103-117`：无非空白内容前，`</think>`、`/think>`、`think>` 等 malformed leading 被移除，后续空白按 trimLeadingWS 处理 | `internal/sanitize/parser.go:223-493` | `TestContentParserMalformedLeadingAndIndent` | `ALIGNED` | `go test ./internal/sanitize` |
| `M-P-004` | 剥离后的前导空白 | `parser.go:486-560`，`main_test.go:103-117`：标签后紧随的 ASCII 空白（含换行）在 trimLeadingWS=true 时丢弃；普通缩进保留 | `internal/sanitize/parser.go:223-493` | `TestContentParserMalformedLeadingAndIndent` | `ALIGNED` | `go test ./internal/sanitize` |
| `M-P-005` | route 模式 | `parser.go:486-760`，`main_test.go:157-180`：块标签内容路由到 reasoning 字段，可见 content 保留其余文本；未闭合块在结束 flush 时也路由 | `internal/sanitize/parser.go:223-493`；`internal/protocol/openai/openai.go:145-222` | `TestContentParserRouteAndDrop,TestSanitizeJSONBodyRouteMode` | `ALIGNED` | `go test ./internal/sanitize ./internal/protocol/openai` |
| `M-P-006` | drop 模式 | `parser.go:486-760`，`main_test.go:157-180`：块标签内部内容丢弃，后续可见内容保留 | `internal/sanitize/parser.go:223-493`；`internal/protocol/openai/openai.go:284-438` | `TestContentParserRouteAndDrop,TestStreamSanitizerRouteAndDrop` | `ALIGNED` | `go test ./internal/sanitize ./internal/protocol/openai` |
| `M-P-007` | think 内杂散标签 | `parser.go:503-545`，`main_test.go:780-802`：reasoning 块内 `<bash>...</bash>` 标签移除；重复 `<think>` 开标签移除且不退出当前块 | `internal/sanitize/parser.go:223-493` | `TestContentParserRouteStrayTagsInsideThink` | `ALIGNED` | `go test ./internal/sanitize` |
| `M-P-008` | Markdown 代码围栏保护 | `parser.go:575-680`，`main_test.go:119-126,883-899`：content 中 3+ 反引号或 `~` 围栏内标签不处理；长度不足的围栏不关闭；info string 不误判关闭 | `internal/sanitize/parser.go:293-416` | `TestContentParserCodeFencesPreserved,TestContentParserCodeFenceLengths` | `ALIGNED` | `go test ./internal/sanitize` |
| `M-P-009` | 行首孤立 summary | `parser.go:420-485`，`main_test.go:128-155`：字段开头（前导仅空白）的 `<summary>` 若同块无 `</summary>` 则移除开头标签；成对 summary、行内 summary、纯标签、部分 EOF 行为保持 | `internal/sanitize/parser.go:140-193,495-570` | `TestLeadingSummaryHandling` | `INTENTIONAL` | `I-011`：块首成对/孤立 `<summary>` 和 `<analysis>` 包装标签都剥除，行内提及保留 |
| `M-P-010` | summary gate 缓冲上限 | `parser.go:420-485,804-828`，`main_test.go:804-827`：超过 maxGateBytes 时旧行为移除已识别 `<summary>` 并继续处理剩余文本，记录 gate overflow 与 stripped 计数 | `internal/sanitize/parser.go:194-240` | `TestSummaryGateOverflow,TestSummaryGateOverflowModes` | `INTENTIONAL` | 默认仍为 strip，另增 pass/drop；`I-011` 同时剥除后续闭合包装标签 |
| `M-P-011` | 增量 flush | `parser.go:760-816`，`main_test.go:734-755`：流结束时仍缓冲的半截标签/leadWS 按 flush 规则输出或丢弃，不丢失普通文本 | `internal/sanitize/parser.go:495-570`；`internal/protocol/openai/openai.go:439-512` | `TestGatewaySSEFlushesTrailingPartialPrefix,TestStreamFlushAllPreservesMetadataAndBufferedPrefix` | `ALIGNED` | `go test ./internal/sanitize ./internal/protocol/openai ./internal/proxy` |
| `M-D-001` | DSML 仅推理字段 | `dsml.go:11-110`，`sanitizer.go:107-185`，`main_test.go:1125-1183,1205-1298`：reasoning_content/reasoning 或 content 路由出的推理文本剥离含 DSML 的标签；content 只统计 DSML marker 标识，不修改正文 | `internal/sanitize/dsml.go:53-118`；`internal/sanitize/engine.go:64-148` | `TestSanitizeJSONBodyDSMLReasoningOnly,TestStreamSanitizerDSMLAndAnomalies` | `ALIGNED` | `go test ./internal/sanitize ./internal/protocol/openai` |
| `M-D-002` | DSML 跨 chunk 与前缀判断 | `dsml.go:16-110`，`main_test.go:757-778,1125-1138`：普通比较符 `< 5` 不被吞；`<｜DS` + `ML｜>` 跨 chunk 删除；不把前面的 `<` 一并吞掉 | `internal/sanitize/dsml.go:16-112` | `TestDSMLFilterDoesNotSwallowPrecedingLT,TestDSMLFilterPartialAndFull` | `ALIGNED` | `go test ./internal/sanitize` |
| `M-D-003` | 异常统计与可见尾巴 | `dsml.go:112-159`，`sanitizer.go:189-251`，`main_test.go:829-881,1185-1203`：统计 removed tags、DSML、gate strip/overflow；content 无可见内容且 reasoning 尾部非空行含 ≥10 个汉字时标记 ReasoningVisibleTail；content 到达后清除 | `internal/sanitize/dsml.go:112-159`；`internal/sanitize/engine.go:150-201`；`internal/obs/metrics.go` | `TestStreamSanitizerVisibleCJKTailAfterTagOnlyContent,TestSanitizeJSONBodyReportVisibleCJKTail,TestMetricsRecordReportAndSnapshot` | `ALIGNED` | `go test ./internal/sanitize ./internal/protocol/openai ./internal/obs` |
| `M-J-001` | 非流式 JSON 清理 | `sanitizer.go:461-525`，`main_test.go:182-231`：2xx chat completion 的 choices[].message 中的 reasoning_content/reasoning/content 清理；metadata、usage、未知字段保留；未修改时原样返回 | `internal/protocol/openai/openai.go:145-234`；`internal/jsonedit/jsonedit.go:89-500` | `TestSanitizeJSONBody` | `ALIGNED` | `go test ./internal/protocol/openai ./internal/jsonedit` |
| `M-J-002` | 非流式保留结构 | `sanitizer.go:461-525`，`main_test.go:182-231`：null 字段、成对 `<analysis>/<summary>/<out>`、无 choices 的对象原样；输出 HTML 字符不被额外转义 | `internal/protocol/openai/openai.go:174-234`；`internal/jsonedit/jsonedit.go:286-500` | `TestSanitizeJSONBody,TestSanitizeJSONBodyPreservesUnknownFieldsAndOrder` | `INTENTIONAL` | `I-011`：块首 `<analysis>`/`<summary>` 包装剥除；`<out>`、null、无 choices 仍原样 |
| `M-J-003` | 非流式 route 追加字段 | `sanitizer.go:32-42,461-525`，`main_test.go:233-257`：route 模式把路由文本追加到 reasoning 字段，已有字段非空且无换行时插入换行（非流式 newlineSep=true） | `internal/protocol/openai/openai.go:113-234` | `TestSanitizeJSONBodyRouteMode` | `ALIGNED` | `go test ./internal/protocol/openai` |
| `M-S-001` | 流式 chunk 无变化快路径 | `sanitizer.go:295-401`，`main_test.go:259-358`：未修改 chunk 返回原始字节切片；content:null/delta:null 不创建 parser 状态；finish_reason:"" 不视为结束 | `internal/protocol/openai/openai.go:280-438` | `TestStreamSanitizerChunkBehaviors` | `ALIGNED` | `go test ./internal/protocol/openai` |
| `M-S-002` | 流式 finish flush | `sanitizer.go:295-401`，`main_test.go:259-358,360-447`：仅 finish_reason 非空字符串触发 flush；末尾半截标签、leadWS、route 未闭合内容在 finish 时输出 | `internal/protocol/openai/openai.go:280-512` | `TestStreamSanitizerChunkBehaviors,TestStreamSanitizerRouteAndDrop` | `ALIGNED` | `go test ./internal/protocol/openai` |
| `M-S-003` | 流式按 choice 隔离 | `sanitizer.go:253-294`，`main_test.go:259-358,1205-1298`：状态按 choices[].index 分桶，多 choice 不共享 parser/DSML/异常状态 | `internal/protocol/openai/openai.go:236-278` | `TestStreamMultipleChoicesIsolated,TestStreamSanitizerChunkBehaviors` | `ALIGNED` | `go test ./internal/protocol/openai` |
| `M-S-004` | 流式 summary 与 paired | `sanitizer.go:295-401`，`main_test.go:259-358`：跨 chunk 的 lone `<summary>` 延迟到 finish 输出；成对 summary 原样流式输出 | `internal/protocol/openai/openai.go:284-438` | `TestStreamSanitizerChunkBehaviors` | `INTENTIONAL` | `I-011`：跨 chunk 的块首 summary/analysis 包装都剥除，行内提及保留 |
| `M-S-005` | 流式末尾补发 | `sanitizer.go:403-454`：flushAll 生成续发的 chat.completion.chunk，带已见 id/object/created/model 元数据或默认值 | `internal/protocol/openai/openai.go:439-512` | `TestStreamFlushAllPreservesMetadataAndBufferedPrefix` | `ALIGNED` | `go test ./internal/protocol/openai` |
| `M-H-001` | 健康检查 | `proxy.go:178-184`：GET /healthz 返回 200，`text/plain`，body `ok\n` | `internal/proxy/proxy.go:264-282` | `TestGatewayHealthzMetricsDryRunAndBodyLimit` | `ALIGNED` | `go test ./internal/proxy` |
| `M-H-002` | 上游路径与查询转发 | `proxy.go:123-176`，`main_test.go:518-561,563-582`：保留请求 path/query；upstream 以 /v1 结尾且请求以 /v1 开头时不重复 /v1 | `internal/proxy/proxy.go:198-251` | `TestGatewayUpstreamBaseWithV1,TestTargetURLWithRawPath` | `ALIGNED` | `go test ./internal/proxy` |
| `M-H-003` | Authorization 优先级 | `proxy.go:19-24,196-199`，`main_test.go:476-516`：客户端 Authorization 原样转发；客户端没有时使用配置 apiKey 并补 Bearer 前缀 | `internal/proxy/proxy.go:135-139,294-300` | `TestGatewayAPIKeyFallback` | `ALIGNED` | `go test ./internal/proxy` |
| `M-H-004` | Hop-by-hop 过滤 | `proxy.go:67-121`，`main_test.go:606-674`：过滤标准 hop-by-hop 及 Connection 动态声明的 header；请求/响应分开过滤；普通 Content-Length 保留 | `internal/proxy/proxy.go:153-195` | `TestConnectionHeaderFiltering` | `ALIGNED` | `go test ./internal/proxy` |
| `M-H-005` | 压缩与非 JSON 透传 | `proxy.go:223-271`，`main_test.go:584-604,937-1033`：Content-Encoding 非空原样透传；非 JSON 原样透传并保留 Content-Length；5xx JSON 也原样 | `internal/proxy/proxy.go:304-417` | `TestGatewayCompressedJSONPassThrough,TestGatewayPassThroughAndBoundaries` | `ALIGNED` | `go test ./internal/proxy` |
| `M-H-006` | 非流式 JSON 响应处理 | `proxy.go:225-270`，`main_test.go:518-561`：2xx application/json 读取后清洗；未变更保留 Content-Length；变更后删除 Content-Length；超过 maxJSONBytes 透传 | `internal/proxy/proxy.go:318-417` | `TestGatewayNonStreamJSON,TestGatewayPassThroughAndBoundaries` | `ALIGNED` | `go test ./internal/proxy` |
| `M-H-007` | SSE 响应处理 | `proxy.go:277-374`，`main_test.go:676-755`：text/event-stream 逐事件转发；保留 [DONE]；流式清洗 data JSON；结束 flush 半截标签；失败时记录错误 | `internal/proxy/proxy.go:443-500`；`internal/sse/sse.go:58-161` | `TestGatewaySSEStream,TestGatewaySSEFlushesTrailingPartialPrefix,TestGatewaySSEPreservesEventsAndMultiLineData` | `ALIGNED` | `go test ./internal/proxy ./internal/sse` |
| `M-H-008` | 上游错误与连接生命周期 | `proxy.go:200-207`，`main.go:250-268`：上游请求失败返回 502；HTTP server 响应信号优雅退出；退出 Shutdown 超时 5s；旧代码忽略 Shutdown 错误 | `internal/proxy/proxy.go:303-335`；`internal/server/server.go:13-54` | `TestGatewayUpstreamErrorReturns502,TestRunStartsAndShutsDownGracefully` | `INTENTIONAL` | `I-003`：记录 Shutdown 错误、超时可配置、退出关闭空闲连接 |
| `M-C-001` | 清理器默认 dry-run 与备份 | `clean_thinking_tags.py:626-731,534-610`：默认 dry-run；--apply 先备份并原子替换；默认跳过打开中的 jsonl；报告和 verbose 统计可用 | `tools/clean_thinking_tags.py:547-731` | `test_cli_apply_backup_report_and_idempotence` | `ALIGNED` | `python3 -m unittest discover -s tools -v` |
| `M-C-002` | 清理器修改边界 | `clean_thinking_tags.py:280-487`：只改 assistant message thinking/text 块、compaction summary/snapcompact、custom shake-delta-v1 replacement；其它记录原样字节保留 | `tools/clean_thinking_tags.py:293-500` | `test_message_blocks_trim_and_drop_and_preserve_other_records,test_compaction_and_shake_cleaning_preserve_prefix_suffix` | `ALIGNED` | `python3 -m unittest discover -s tools -v` |
| `M-C-003` | 清理器标签与 DSML 规则 | `clean_thinking_tags.py:57-247`：清除完整 wrapper tags、未配对 wrapper 闭合标签、行首孤立 summary 开标签、thinking 内 DSML（代码围栏/行内反引号保护）；保留成对压缩标签和正文里的标签示例 | `tools/clean_thinking_tags.py:57-340,382-476`；`internal/rules/rules.json` | `test_tool_and_reasoning_wrapper_tags_cleanup,test_unmatched_summary_open_removed,test_leading_analysis_summary_wrappers_clean_and_inline_preserved,test_dsml_tags_cleaned_in_thinking_only_and_code_preserved` | `INTENTIONAL` | `I-011`：块首 `<analysis>`/`<summary>` 包装块全部剥除标签，代码/行内提及保留 |
| `M-C-004` | 清理器文本块处理 | `clean_thinking_tags.py:280-414`：text 块开头 `<thinking>`/`<thinkingXxx` 可拆分 thinking/text；空块丢弃；trim 边空白；--trim-all-text 去尾部空白；字面 `\n` 不误改 | `tools/clean_thinking_tags.py:293-426` | `test_start_anchored_proper_split_and_prose_mention_not_split,test_default_excludes_and_trim_all_text,test_clean_tags_preserves_literal_backslash_n` | `ALIGNED` | `python3 -m unittest discover -s tools -v` |
| `M-C-005` | 清理器过滤与排除 | `clean_thinking_tags.py:87-98,508-583,626-731`：默认排除提示词/测试目录；--include-excluded / --no-default-excludes 覆盖；递归扫描 jsonl；坏 JSON 行保留并计数 | `tools/clean_thinking_tags.py:106-108,508-545,639-731`；`internal/rules/rules.json` | `test_default_excludes_and_trim_all_text,test_cli_apply_backup_report_and_idempotence` | `ALIGNED` | `python3 -m unittest discover -s tools -v` |

## 3. Errata（只追加）

| 日期 | 行 | 原行为 | 更正 | 证据 |
|---|---|---|---|---|
| | | | | |

## 4. 批次与闸门

| 批次 | 范围 | 依赖 | 闸门 |
|---|---|---|---|
| W0 | 盘点旧行为与测试 | — | 本矩阵 |
| W1 | 建表、评审、冻结 | W0 | 哈希冻结 |
| W2 | config / sse / jsonedit / sanitize / protocol / proxy | W1 | 单包测试 + 对照旧测试 |
| W3 | 保留 Python 离线清理器 + 共享规则文件 | W2 | Python 单测 + 规则共享 |
| W4 | 全量 fuzz/race/构建/重启/文档 | W2,W3 | `go test -race ./...` + smoke |

闸门命令：

```bash
go test ./...
go vet ./...
go test -race ./...
python3 scripts/check-matrix-frozen.py --matrix docs/design/ALIGNMENT-MATRIX.md
```

## 5. 恢复点

| 项 | 值 |
|---|---|
| 冻结哈希 | `sha256=5955b60be43d077e2442d1bb2621428c3e4231db46d9a27139f12bbc3371f7ec` |
| 当前批次 | W4 已完成 |
| 下一条 | 无；后续新行为追加 Errata / 新矩阵行 |
| 决策 | 已定：默认 upstream 必须显式配置；旧配置路径不兼容；负数参数报错；overflow 默认 `strip`；Python 清理器保留 |
| 最后一次全绿 | `go test ./...`、`go test -race ./...`、fuzz 3s、Python 11 tests、`--check-config`、18080 smoke |

## 6. 有意改进 / 豁免

| 编号 | 改动 | 理由 | 证据 |
|---|---|---|---|
| `I-001` | 负数 timeout/buffer 改为配置错误；0 保持默认或禁用语义 | 避免静默变成另一种行为 | `TestResolveValidationErrors` 对应用例 |
| `I-002` | 上游 URL 限制 http/https，拒绝 userinfo/fragment | 透明 HTTP 代理边界 | `TestResolveValidationErrors` |
| `I-003` | Shutdown 错误记日志、宽限期可配置、退出关闭空闲连接 | 长 SSE 与连接泄漏风险 | `TestRunStartsAndShutsDownGracefully`，proxy `Close` |
| `I-004` | 项目改名 `llm-cleanproxy`；默认配置路径改为 `~/.config/llm-cleanproxy/config.json`，不再兼容旧 `~/.config/wanai8-gateway/config.json` | 通用化并按用户确认移除旧兼容 | `TestResolvePath`、`--check-config` |
| `I-005` | 去掉厂商默认 upstream，必须显式 `-upstream` 或 config `baseUrl` | 项目目标通用，不绑定单一服务商 | `TestResolveValidationErrors` missing upstream |
| `I-006` | 非流式 JSON 用字节区间补丁而非整棵 map 重建 | 保留未知字段/键顺序/原始数字与转义 | `TestSanitizeJSONBodyPreservesUnknownFieldsAndOrder`、jsonedit tests |
| `I-007` | SSE 事件层独立：多行 data、注释/事件字段、CRLF/EOF、行/事件上限 | 协议兼容与内存边界 | `internal/sse` 测试、proxy SSE tests |
| `I-008` | 规则统一到 `internal/rules/rules.json`，Go 嵌入、Python 读取 | 防止网关和清理器标签漂移 | `TestDefaultRulesLoad`、Python 11 tests |
| `I-009` | 新增 dry-run、`/metrics`、请求体/JSON/SSE/并发限制、并发信号量 | 可观测性和资源保护 | proxy tests、obs test |
| `I-010` | 放弃 Go 离线清理器，保留 Python 脚本 | 批处理迭代和测试效率更高，不引入第二套实现 | 本次用户决策 + Python tests |
| `I-011` | 块首 `<analysis>`/`<summary>` 包装块从网关输出和会话中剥除标签（含成对）；非块首行内提及、代码围栏/反引号示例保留 | 修复 WANAI8 泄漏压缩摘要污染会话和可见输出 | `TestLeadingSummaryHandling,TestLeadingAnalysisSummaryWrapperTags,TestSanitizeJSONBody,TestStreamSanitizerChunkBehaviors,test_leading_analysis_summary_wrappers_clean_and_inline_preserved` |
