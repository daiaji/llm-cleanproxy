package openai

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/daiaji/llm-cleanproxy/internal/sanitize"
)

func defaultTestConfig(t *testing.T) sanitize.Config {
	t.Helper()
	cfg, err := sanitize.BuildConfig("strip", sanitize.DefaultTagsCSV, "reasoning_content", true, true, true)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func mustMarshal(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func TestSanitizeJSONBody(t *testing.T) {
	cfg := defaultTestConfig(t)
	body := []byte(`{"id":"x","object":"chat.completion","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"</thinking>\nhello < b & c <bash>ls</bash>","reasoning_content":"<summary>\nThe pipeline"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1}}`)
	out, stripped, routed, err := SanitizeJSONBody(body, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if stripped != 4 || routed != 0 {
		t.Fatalf("stripped=%d routed=%d, want 4/0", stripped, routed)
	}
	var root struct {
		ID      string `json:"id"`
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
			} `json:"message"`
		} `json:"choices"`
		Usage map[string]any `json:"usage"`
	}
	if err := json.Unmarshal(out, &root); err != nil {
		t.Fatal(err)
	}
	if root.ID != "x" || root.Model != "m" || root.Usage == nil {
		t.Fatalf("metadata lost: %s", out)
	}
	if root.Choices[0].Message.Content != "hello < b & c ls" {
		t.Fatalf("content = %q", root.Choices[0].Message.Content)
	}
	if root.Choices[0].Message.ReasoningContent != "The pipeline" {
		t.Fatalf("reasoning = %q", root.Choices[0].Message.ReasoningContent)
	}
	if !strings.Contains(string(out), "hello < b & c") {
		t.Fatalf("HTML was escaped in output: %s", out)
	}
	for _, keep := range []string{
		`{"choices":[{"message":{"content":null,"reasoning_content":null}}]}`,
		`{"data":[{"id":"m1"}]}`,
	} {
		got, stripped, routed, err := SanitizeJSONBody([]byte(keep), cfg)
		if err != nil || stripped != 0 || routed != 0 || string(got) != keep {
			t.Fatalf("passthrough changed: got=%s stripped=%d routed=%d err=%v", got, stripped, routed, err)
		}
	}
	for _, tc := range []struct {
		in, want string
		removed  int
	}{
		{`{"choices":[{"message":{"content":"<analysis>a</analysis><summary>b</summary><out>c</out>"}}]}`,
			`{"choices":[{"message":{"content":"ab<out>c</out>"}}]}`, 4},
		{`{"choices":[{"message":{"content":"<summary>paired</summary>"}}]}`,
			`{"choices":[{"message":{"content":"paired"}}]}`, 2},
	} {
		got, stripped, routed, err := SanitizeJSONBody([]byte(tc.in), cfg)
		if err != nil || stripped != tc.removed || routed != 0 || string(got) != tc.want {
			t.Fatalf("wrapper cleanup: got=%s stripped=%d routed=%d err=%v", got, stripped, routed, err)
		}
	}
}

func TestSanitizeJSONBodyPreservesUnknownFieldsAndOrder(t *testing.T) {
	cfg := defaultTestConfig(t)
	body := []byte(`{"id":"x","choices":[{"index":0,"message":{"role":"assistant","unknown":{"n":1.20},"content":"</thinking>\nanswer","keep":"raw<&"}}],"extra":[1,2]}`)
	out, stripped, _, err := SanitizeJSONBody(body, cfg)
	if err != nil || stripped != 1 {
		t.Fatalf("stripped=%d err=%v", stripped, err)
	}
	if !bytes.Contains(out, []byte(`"unknown":{"n":1.20}`)) || !bytes.Contains(out, []byte(`"keep":"raw<&"`)) || !bytes.Contains(out, []byte(`"extra":[1,2]`)) {
		t.Fatalf("unknown/raw fields changed: %s", out)
	}
	if !bytes.HasPrefix(out, []byte(`{"id":"x","choices":`)) {
		t.Fatalf("top-level order changed: %s", out)
	}
}

func TestSanitizeJSONBodyRouteMode(t *testing.T) {
	cfg, err := sanitize.BuildConfig("route", sanitize.DefaultTagsCSV, "reasoning_content", true, true, true)
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"choices":[{"message":{"role":"assistant","content":"<think>\n步骤1\n</think>\n\n最终答案"}}]}`)
	out, _, _, err := SanitizeJSONBody(body, cfg)
	if err != nil {
		t.Fatal(err)
	}
	var root struct {
		Choices []struct {
			Message struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(out, &root); err != nil {
		t.Fatal(err)
	}
	if root.Choices[0].Message.Content != "最终答案" || root.Choices[0].Message.ReasoningContent != "步骤1\n" {
		t.Fatalf("route message = %+v", root.Choices[0].Message)
	}
}

func TestStreamSanitizerChunkBehaviors(t *testing.T) {
	cfg := defaultTestConfig(t)
	ss := newStreamSanitizer(cfg)
	raw := []byte(`{"choices":[{"index":0,"delta":{"content":"plain token"}}]}`)
	out, err := ss.sanitizeChunk(raw)
	if err != nil || !bytes.Equal(out, raw) || &out[0] != &raw[0] {
		t.Fatalf("fast path changed: out=%s err=%v", out, err)
	}
	ssNull := newStreamSanitizer(cfg)
	rawNull := []byte(`{"choices":[{"index":0,"delta":{"content":null},"finish_reason":null}]}`)
	out, err = ssNull.sanitizeChunk(rawNull)
	if err != nil || !bytes.Equal(out, rawNull) {
		t.Fatalf("null content changed: out=%s err=%v", out, err)
	}
	rawDeltaNull := []byte(`{"choices":[{"index":0,"delta":null,"finish_reason":null}]}`)
	out, err = ssNull.sanitizeChunk(rawDeltaNull)
	if err != nil || !bytes.Equal(out, rawDeltaNull) {
		t.Fatalf("null delta changed: out=%s err=%v", out, err)
	}
	if len(ssNull.choices) != 0 {
		t.Fatalf("null fields created parser state: %v", ssNull.choices)
	}
	ssEmptyFin := newStreamSanitizer(cfg)
	_, err = ssEmptyFin.sanitizeChunk([]byte(`{"choices":[{"index":0,"delta":{"content":"<thi"},"finish_reason":""}]}`))
	if err != nil {
		t.Fatal(err)
	}
	out, err = ssEmptyFin.sanitizeChunk([]byte(`{"choices":[{"index":0,"delta":{"content":"nking>ok</thinking>"},"finish_reason":"stop"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	var ch struct {
		Choices []struct {
			Delta struct {
				Content string `json:"content"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(out, &ch); err != nil {
		t.Fatal(err)
	}
	if got := ch.Choices[0].Delta.Content; got != "ok" {
		t.Fatalf("finish empty chunk leaked content=%q, want ok", got)
	}
	ssSum := newStreamSanitizer(cfg)
	var sumContent strings.Builder
	for _, chunk := range []string{
		`{"choices":[{"index":0,"delta":{"reasoning_content":"<sum"}}]}`,
		`{"choices":[{"index":0,"delta":{"reasoning_content":"mary>\nThe pipeline"}}]}`,
		`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
	} {
		rawChunk := []byte(chunk)
		res, err := ssSum.sanitizeChunk(rawChunk)
		if err != nil {
			t.Fatal(err)
		}
		var rc struct {
			Choices []struct {
				Delta struct {
					ReasoningContent string `json:"reasoning_content"`
					Content          string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal(res, &rc); err != nil {
			t.Fatalf("bad SSE json %q: %v", res, err)
		}
		sumContent.WriteString(rc.Choices[0].Delta.ReasoningContent)
		sumContent.WriteString(rc.Choices[0].Delta.Content)
	}
	if got := sumContent.String(); got != "The pipeline" {
		t.Fatalf("lone summary streamed = %q, want %q", got, "The pipeline")
	}
	if removed, _ := ssSum.stats(); removed != 1 {
		t.Fatalf("removed=%d, want 1", removed)
	}
	ssPaired := newStreamSanitizer(cfg)
	rawPaired := []byte(`{"choices":[{"index":0,"delta":{"content":"<summary>ok</sum"}}]}`)
	out, err = ssPaired.sanitizeChunk(rawPaired)
	if err != nil {
		t.Fatal(err)
	}
	out, err = ssPaired.sanitizeChunk([]byte(`{"choices":[{"index":0,"delta":{"content":"mary>"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"content":"ok"`) || strings.Contains(string(out), "<summary>") {
		t.Fatalf("paired summary not stripped: %s", out)
	}
	if removed, _ := ssPaired.stats(); removed != 2 {
		t.Fatalf("paired summary removed=%d, want 2", removed)
	}
}

func TestStreamSanitizerRouteAndDrop(t *testing.T) {
	route, err := sanitize.BuildConfig("route", sanitize.DefaultTagsCSV, "reasoning_content", true, true, true)
	if err != nil {
		t.Fatal(err)
	}
	ss := newStreamSanitizer(route)
	raw := []byte(`{"choices":[{"index":0,"delta":{"content":"<think>\n步骤1\n</think>\n\n最终答案"}}]}`)
	out, err := ss.sanitizeChunk(raw)
	if err != nil {
		t.Fatal(err)
	}
	var ch struct {
		Choices []struct {
			Delta struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(out, &ch); err != nil {
		t.Fatal(err)
	}
	if ch.Choices[0].Delta.Content != "最终答案" || ch.Choices[0].Delta.ReasoningContent != "步骤1\n" {
		t.Fatalf("route delta = %+v", ch.Choices[0].Delta)
	}
	ss2 := newStreamSanitizer(route)
	out, err = ss2.sanitizeChunk([]byte(`{"choices":[{"index":0,"delta":{"content":"<think>未闭合"},"finish_reason":"length"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	var chFin struct {
		Choices []struct {
			Delta struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(out, &chFin); err != nil {
		t.Fatal(err)
	}
	if chFin.Choices[0].Delta.ReasoningContent != "未闭合" || chFin.Choices[0].Delta.Content != "" {
		t.Fatalf("truncated route flush = %+v", chFin.Choices[0].Delta)
	}
	drop, err := sanitize.BuildConfig("drop", sanitize.DefaultTagsCSV, "reasoning_content", true, true, true)
	if err != nil {
		t.Fatal(err)
	}
	ss3 := newStreamSanitizer(drop)
	out, err = ss3.sanitizeChunk([]byte(`{"choices":[{"index":0,"delta":{"content":"<think>内部推理</think>\n\n答案"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	var dropCh struct {
		Choices []struct {
			Delta struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(out, &dropCh); err != nil {
		t.Fatal(err)
	}
	if dropCh.Choices[0].Delta.Content != "答案" || dropCh.Choices[0].Delta.ReasoningContent != "" {
		t.Fatalf("drop delta = %+v", dropCh.Choices[0].Delta)
	}
}

func TestStreamSanitizerVisibleCJKTailAfterTagOnlyContent(t *testing.T) {
	cfg := defaultTestConfig(t)
	cjk := "先查清旧的功能单元依赖哪些 ipset/链，避免删了把别的功能带坏。"
	chunk := func(extra map[string]any, finish any) []byte {
		ch := map[string]any{"index": 0, "delta": extra}
		if finish != nil {
			ch["finish_reason"] = finish
		}
		return mustMarshal(map[string]any{"choices": []any{ch}})
	}
	ss := newStreamSanitizer(cfg)
	if _, err := ss.sanitizeChunk(chunk(map[string]any{
		"content":           "</thinking>\n\n",
		"reasoning_content": cjk,
	}, nil)); err != nil {
		t.Fatal(err)
	}
	if !ss.anomalies().ReasoningVisibleTail {
		t.Fatal("tag-only content should still flag ReasoningVisibleTail")
	}
	dropCfg, err := sanitize.BuildConfig("drop", sanitize.DefaultTagsCSV, "reasoning_content", true, true, true)
	if err != nil {
		t.Fatal(err)
	}
	ssDrop := newStreamSanitizer(dropCfg)
	if _, err := ssDrop.sanitizeChunk(chunk(map[string]any{
		"content":           "<think>内部</think>",
		"reasoning_content": cjk,
	}, nil)); err != nil {
		t.Fatal(err)
	}
	if !ssDrop.anomalies().ReasoningVisibleTail {
		t.Fatal("dropped content should still flag ReasoningVisibleTail")
	}
	ss3 := newStreamSanitizer(cfg)
	if _, err := ss3.sanitizeChunk(chunk(map[string]any{"reasoning_content": cjk}, nil)); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"<sum", "mary>可见回复</sum"} {
		if _, err := ss3.sanitizeChunk(chunk(map[string]any{"content": part}, nil)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ss3.sanitizeChunk(chunk(map[string]any{"content": "mary>"}, "stop")); err != nil {
		t.Fatal(err)
	}
	if r := ss3.anomalies(); r.ReasoningVisibleTail {
		t.Fatalf("finish-released summary content should clear tail flag: %+v", r)
	}
}

func TestStreamSanitizerStatsIncludeDSML(t *testing.T) {
	cfg := defaultTestConfig(t)
	in := "<｜\u200bDSML｜>abc"
	body := mustMarshal(map[string]any{
		"choices": []any{map[string]any{
			"message": map[string]any{"role": "assistant", "reasoning_content": in},
		}},
	})
	_, removedJSON, _, report, err := SanitizeJSONBodyReport(body, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if removedJSON != 1 || report.ReasoningDSMLRemoved != 1 {
		t.Fatalf("json removed=%d report=%+v", removedJSON, report)
	}
	ss := newStreamSanitizer(cfg)
	chunk := mustMarshal(map[string]any{
		"choices": []any{map[string]any{
			"index":         0,
			"delta":         map[string]any{"reasoning_content": in},
			"finish_reason": "stop",
		}},
	})
	if _, err := ss.sanitizeChunk(chunk); err != nil {
		t.Fatal(err)
	}
	removedStream, _ := ss.stats()
	if removedStream != removedJSON {
		t.Fatalf("stream removed=%d json removed=%d", removedStream, removedJSON)
	}
	if got := ss.anomalies().ReasoningDSMLRemoved; got != 1 {
		t.Fatalf("stream dsml removed=%d", got)
	}
}

func TestSanitizeJSONBodyDSMLReasoningOnly(t *testing.T) {
	cfg := defaultTestConfig(t)
	content := "保留 <｜\u200bDSML｜tool_calls> 原样"
	body, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{
			"message": map[string]any{
				"role":              "assistant",
				"reasoning_content": "<｜\u200bDSML｜>\n内部 <｜\u200bDSML｜ invoke name=\"bash\">命令</｜｜\u200bDSML｜｜tool_calls>",
				"content":           content,
			},
		}},
	})
	out, _, _, report, err := SanitizeJSONBodyReport(body, cfg)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				ReasoningContent string `json:"reasoning_content"`
				Content          string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatal(err)
	}
	gotReasoning := parsed.Choices[0].Message.ReasoningContent
	if strings.Contains(strings.ToUpper(gotReasoning), "DSML") {
		t.Fatalf("reasoning still has DSML: %q", gotReasoning)
	}
	if gotReasoning != "\n内部 命令" {
		t.Fatalf("reasoning=%q", gotReasoning)
	}
	if parsed.Choices[0].Message.Content != content {
		t.Fatalf("content was modified: %q", parsed.Choices[0].Message.Content)
	}
	if report.ReasoningDSMLRemoved != 3 {
		t.Fatalf("ReasoningDSMLRemoved=%d, want 3", report.ReasoningDSMLRemoved)
	}
	if report.ContentDSMLMarkers != 1 {
		t.Fatalf("ContentDSMLMarkers=%d, want 1", report.ContentDSMLMarkers)
	}
}

func TestSanitizeJSONBodyReportVisibleCJKTail(t *testing.T) {
	cfg := defaultTestConfig(t)
	body, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{
			"message": map[string]any{
				"role":              "assistant",
				"reasoning_content": "Let me run the greps.\n先查清旧的功能单元依赖哪些 ipset/链，避免删了把别的功能带坏：我会检查 zone_wan_iface 和 _ruijie_chain 的使用者。",
				"content":           "",
			},
		}},
	})
	_, _, _, report, err := SanitizeJSONBodyReport(body, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !report.ReasoningVisibleTail {
		t.Fatal("expected ReasoningVisibleTail anomaly")
	}
}

func TestStreamSanitizerDSMLAndAnomalies(t *testing.T) {
	cfg := defaultTestConfig(t)
	ss := newStreamSanitizer(cfg)
	makeChunk := func(params map[string]any, finishing bool) []byte {
		choice := map[string]any{"index": 0, "delta": params}
		if finishing {
			choice["finish_reason"] = "stop"
		} else {
			choice["finish_reason"] = nil
		}
		return mustMarshal(map[string]any{"id": "x", "choices": []any{choice}})
	}
	raw1, err := ss.sanitizeChunk(makeChunk(map[string]any{"reasoning_content": "前<｜\u200bDS"}, false))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw1), "DS") && strings.Contains(string(raw1), "<｜") {
		t.Fatalf("partial DSML leaked: %s", raw1)
	}
	var c1 struct {
		Choices []struct {
			Delta struct {
				Reasoning string `json:"reasoning_content"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw1, &c1); err != nil {
		t.Fatal(err)
	}
	if got := c1.Choices[0].Delta.Reasoning; got != "前" {
		t.Fatalf("first reasoning=%q", got)
	}
	raw2, err := ss.sanitizeChunk(makeChunk(map[string]any{"reasoning_content": "ML｜>\n思"}, false))
	if err != nil {
		t.Fatal(err)
	}
	var c2 struct {
		Choices []struct {
			Delta struct {
				Reasoning string `json:"reasoning_content"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw2, &c2); err != nil {
		t.Fatal(err)
	}
	if got := c2.Choices[0].Delta.Reasoning; got != "\n思" {
		t.Fatalf("second reasoning=%q", got)
	}
	contentDSML := "保留<｜\u200bDSML｜tool_calls>"
	raw3, err := ss.sanitizeChunk(makeChunk(map[string]any{"content": contentDSML}, false))
	if err != nil {
		t.Fatal(err)
	}
	var c3 struct {
		Choices []struct {
			Delta struct {
				Content string `json:"content"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw3, &c3); err != nil {
		t.Fatal(err)
	}
	if c3.Choices[0].Delta.Content != contentDSML {
		t.Fatalf("content changed: %q", c3.Choices[0].Delta.Content)
	}
	report := ss.anomalies()
	if report.ReasoningDSMLRemoved != 1 || report.ContentDSMLMarkers != 1 || report.ReasoningVisibleTail {
		t.Fatalf("unexpected report: %+v", report)
	}
	ss2 := newStreamSanitizer(cfg)
	if _, err := ss2.sanitizeChunk(makeChunk(map[string]any{
		"reasoning_content": "Let me check.\n先查清旧的功能单元依赖哪些 ipset/链，避免删了把别的功能带坏。",
	}, false)); err != nil {
		t.Fatal(err)
	}
	if r := ss2.anomalies(); !r.ReasoningVisibleTail {
		t.Fatalf("expected ReasoningVisibleTail, got %+v", r)
	}
	if _, err := ss2.sanitizeChunk(makeChunk(map[string]any{"content": "可见回复"}, false)); err != nil {
		t.Fatal(err)
	}
	if r := ss2.anomalies(); r.ReasoningVisibleTail {
		t.Fatalf("ReasoningVisibleTail should clear once content arrives: %+v", r)
	}
}

func TestStreamFlushAllPreservesMetadataAndBufferedPrefix(t *testing.T) {
	cfg := defaultTestConfig(t)
	ss := NewStreamSanitizer(cfg)
	raw := []byte(`{"id":"c9","object":"chat.completion.chunk","created":123,"model":"m9","choices":[{"index":0,"delta":{"content":"ok<thin"}}]}`)
	if _, err := ss.SanitizeChunk(raw); err != nil {
		t.Fatal(err)
	}
	extra := ss.FlushAll()
	if len(extra) == 0 {
		t.Fatal("expected flush chunk")
	}
	var parsed struct {
		ID      string `json:"id"`
		Object  string `json:"object"`
		Created int    `json:"created"`
		Model   string `json:"model"`
		Choices []struct {
			Index int            `json:"index"`
			Delta map[string]any `json:"delta"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(extra, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.ID != "c9" || parsed.Object != "chat.completion.chunk" || parsed.Created != 123 || parsed.Model != "m9" {
		t.Fatalf("metadata not preserved: %+v extra=%s", parsed, extra)
	}
	if len(parsed.Choices) != 1 || parsed.Choices[0].Delta["content"] != "<thin" {
		t.Fatalf("flush choices=%+v", parsed.Choices)
	}
	if again := ss.FlushAll(); len(again) != 0 {
		t.Fatalf("second flush not empty: %s", again)
	}
}

func TestStreamMultipleChoicesIsolated(t *testing.T) {
	cfg := defaultTestConfig(t)
	ss := newStreamSanitizer(cfg)
	raw := []byte(`{"choices":[{"index":0,"delta":{"content":"<think>a"}},{"index":1,"delta":{"content":"<think>b</think>ok"}}]}`)
	out, err := ss.sanitizeChunk(raw)
	if err != nil {
		t.Fatal(err)
	}
	out2, err := ss.sanitizeChunk([]byte(`{"choices":[{"index":0,"delta":{"content":"</think>done"},"finish_reason":"stop"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Choices []struct {
			Index int `json:"index"`
			Delta struct {
				Content string `json:"content"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Choices[1].Delta.Content != "bok" {
		t.Fatalf("choice 1 first chunk = %+v", parsed.Choices)
	}
	first0 := parsed.Choices[0].Delta.Content
	if err := json.Unmarshal(out2, &parsed); err != nil {
		t.Fatal(err)
	}
	if first0+parsed.Choices[0].Delta.Content != "adone" {
		t.Fatalf("choice 0 across chunks = %q + %+v", first0, parsed.Choices)
	}
}
