package sanitize

import (
	"strings"
	"testing"
)

func defaultTestConfig(t *testing.T) Config {
	t.Helper()
	cfg, err := BuildConfig("strip", DefaultTagsCSV, "reasoning_content", true, true, true)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func feedParser(cfg Config, field string, chunks ...string) (string, string, int) {
	if field != "content" {
		cfg = cfg.forReasoningField()
	}
	p := newContentParser(cfg)
	var c, r strings.Builder
	for _, ch := range chunks {
		co, ro := p.feed(ch)
		c.WriteString(co)
		r.WriteString(ro)
	}
	co, ro := p.flush()
	c.WriteString(co)
	r.WriteString(ro)
	return c.String(), r.String(), p.removed
}

func TestBuildParserConfig(t *testing.T) {
	cfg, err := BuildConfig("strip", "think,THINK,thinking,bash", "reasoning_content", true, true, true)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.mode != modeStrip || len(cfg.openTags) != 3 {
		t.Fatalf("cfg = %+v", cfg)
	}
	if _, err := BuildConfig("bogus", "think", "", true, true, true); err == nil {
		t.Fatal("expected invalid mode error")
	}
	if _, err := BuildConfig("strip", " , ", "", true, true, true); err == nil {
		t.Fatal("expected empty tags error")
	}
	if _, err := BuildConfig("strip", "思", "", true, true, true); err == nil {
		t.Fatal("expected non-ASCII tag error")
	}
	if _, err := BuildConfig("route", "think", "", true, true, true); err == nil {
		t.Fatal("expected empty reasoning field error in route mode")
	}
	if _, err := BuildConfigWithOptions(Options{
		Mode: "route", TagsCSV: "think", ReasoningField: "content",
	}); err == nil {
		t.Fatal("expected reasoning-field/content conflict error")
	}
	if _, err := BuildConfigWithOptions(Options{
		Mode: "strip", TagsCSV: "think", MaxGateBytes: -1,
	}); err == nil {
		t.Fatal("expected negative max gate bytes error")
	}
}

func TestBlockTagDerivation(t *testing.T) {
	cfg, err := BuildConfigWithOptions(Options{Mode: "strip", TagsCSV: "alpha,beta", BlockTagsCSV: "alpha", ReasoningField: "reasoning_content"})
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.blockOpenTags) != 1 || cfg.blockOpenTags[0] != "<alpha>" || len(cfg.strayOpenTags) != 1 || cfg.strayOpenTags[0] != "<beta>" {
		t.Fatalf("explicit block tags: block=%v stray=%v", cfg.blockOpenTags, cfg.strayOpenTags)
	}
	cfg2, err := BuildConfigWithOptions(Options{Mode: "strip", TagsCSV: "bash,seeing", ReasoningField: "reasoning_content"})
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg2.blockOpenTags) != 2 || len(cfg2.strayOpenTags) != 0 {
		t.Fatalf("fallback block tags: block=%v stray=%v", cfg2.blockOpenTags, cfg2.strayOpenTags)
	}
}

func TestContentParserStripSplitAndObservedTags(t *testing.T) {
	cfg := defaultTestConfig(t)
	gotC, gotR, removed := feedParser(cfg, "content", "<thi", "nking>Hel", "lo</thin", "king>!")
	if gotC != "Hello!" || gotR != "" || removed != 2 {
		t.Fatalf("split strip = (%q,%q,%d), want (Hello!, ,2)", gotC, gotR, removed)
	}
	gotC, _, removed = feedParser(cfg, "content", "<bash>ls</bash></thought>end</parameter>")
	if gotC != "lsend" || removed != 4 {
		t.Fatalf("observed tags = (%q,%d), want (lsend,4)", gotC, removed)
	}
	for _, tc := range []struct {
		in      string
		want    string
		removed int
	}{
		{"", "", 0},
		{"</thinking>\n\n", "", 1},
		{"</thinking></thinking>\n\n", "", 2},
		{"<thinking>abc</thinking>", "abc", 2},
		{"a <thinking>b<think>c</thinking>", "a bc", 3},
		{"no tags here <out>x</out>", "no tags here <out>x</out>", 0},
		{"a < b && c > d", "a < b && c > d", 0},
		{"<THINKING>x</Thinking>y", "xy", 2},
		{"end</seeing>", "end", 1},
		{"end</brainstorm>", "end", 1},
		{"x</topic>y</thing>", "xy", 2},
	} {
		gotC, _, removed = feedParser(cfg, "content", tc.in)
		if gotC != tc.want || removed != tc.removed {
			t.Errorf("strip(%q) = (%q,%d), want (%q,%d)", tc.in, gotC, removed, tc.want, tc.removed)
		}
	}
}

func TestContentParserMalformedLeadingAndIndent(t *testing.T) {
	cfg := defaultTestConfig(t)
	for _, tc := range []struct{ in, want string }{
		{"\n\nthink>\n你好", "你好"},
		{"  /think>\n你好", "你好"},
		{"</think>\n\n你好", "你好"},
		{"  indented", "  indented"},
		{"I think>10 and </think>?", "I think>10 and ?"},
	} {
		gotC, _, _ := feedParser(cfg, "content", tc.in)
		if gotC != tc.want {
			t.Errorf("leading(%q) = %q, want %q", tc.in, gotC, tc.want)
		}
	}
}

func TestContentParserCodeFencesPreserved(t *testing.T) {
	cfg := defaultTestConfig(t)
	in := "\n\n```xml\n<think>demo</think>\n```\nDone"
	gotC, _, removed := feedParser(cfg, "content", in)
	if gotC != in || removed != 0 {
		t.Fatalf("fenced content changed: got=%q removed=%d", gotC, removed)
	}
}

func TestLeadingSummaryHandling(t *testing.T) {
	cfg := defaultTestConfig(t)
	cases := []struct {
		name       string
		chunks     []string
		want       string
		wantRemove int
	}{
		{"lone", []string{"<summary>\nThe pipeline"}, "The pipeline", 1},
		{"lone_with_leading_ws", []string{"  \n<summary>\nThe pipeline"}, "The pipeline", 1},
		{"lone_split", []string{"<sum", "mary>\nThe", " pipeline"}, "The pipeline", 1},
		{"paired", []string{"<summary>ok</summary>"}, "ok", 2},
		{"paired_split", []string{"<sum", "mary>ok</sum", "mary>"}, "ok", 2},
		{"inline", []string{"inline <summary> mention"}, "inline <summary> mention", 0},
		{"only_tag", []string{"<summary>"}, "", 1},
		{"partial_eof", []string{"<sum"}, "<sum", 0},
	}
	for _, tc := range cases {
		gotC, gotR, removed := feedParser(cfg, "content", tc.chunks...)
		if gotC != tc.want || gotR != "" || removed != tc.wantRemove {
			t.Errorf("%s: got=(%q,%q,%d), want=(%q,,%d)", tc.name, gotC, gotR, removed, tc.want, tc.wantRemove)
		}
		gotC, _, removed = feedParser(cfg, "reasoning_content", tc.chunks...)
		if gotC != tc.want || removed != tc.wantRemove {
			t.Errorf("%s reasoning: got=(%q,%d), want=(%q,%d)", tc.name, gotC, removed, tc.want, tc.wantRemove)
		}
	}
}

func TestContentParserRouteAndDrop(t *testing.T) {
	route, err := BuildConfig("route", DefaultTagsCSV, "reasoning_content", true, true, true)
	if err != nil {
		t.Fatal(err)
	}
	gotC, gotR, removed := feedParser(route, "content", "<think>\n步骤1\n</think>\n\n最终答案")
	if gotC != "最终答案" || gotR != "步骤1\n" || removed != 2 {
		t.Fatalf("route = (%q,%q,%d)", gotC, gotR, removed)
	}
	gotC, gotR, removed = feedParser(route, "content", "<think>未闭合")
	if gotC != "" || gotR != "未闭合" || removed != 1 {
		t.Fatalf("route truncated = (%q,%q,%d)", gotC, gotR, removed)
	}
	drop, err := BuildConfig("drop", DefaultTagsCSV, "reasoning_content", true, true, true)
	if err != nil {
		t.Fatal(err)
	}
	gotC, gotR, removed = feedParser(drop, "content", "<think>内部推理</think>\n\n答案")
	if gotC != "答案" || gotR != "" || removed != 2 {
		t.Fatalf("drop = (%q,%q,%d)", gotC, gotR, removed)
	}
}

func TestDSMLFilterDoesNotSwallowPrecedingLT(t *testing.T) {
	got, removed := stripDSMLTags("if x < 5 && y <｜\u200bDSML｜>ok")
	if got != "if x < 5 && y ok" || removed != 1 {
		t.Fatalf("stripDSMLTags = (%q,%d)", got, removed)
	}
	f := &dsmlFilter{}
	out, n := f.feed("if x < 5")
	if out != "if x < 5" || n != 0 {
		t.Fatalf("stream comparison was buffered: out=%q removed=%d", out, n)
	}
	f2 := &dsmlFilter{}
	a, na := f2.feed("if x < 5 && <｜\u200bDS")
	b, nb := f2.feed("ML｜>ok")
	if a != "if x < 5 && " || b != "ok" || na != 0 || nb != 1 {
		t.Fatalf("cross-chunk = (%q,%d)+(%q,%d)", a, na, b, nb)
	}
	if rest := f2.flush(); rest != "" {
		t.Fatalf("unexpected leftover %q", rest)
	}
}

func TestContentParserRouteStrayTagsInsideThink(t *testing.T) {
	route, err := BuildConfig("route", DefaultTagsCSV, "reasoning_content", true, true, true)
	if err != nil {
		t.Fatal(err)
	}
	gotC, gotR, _ := feedParser(route, "content", "<think>先执行 <bash>ls</bash> 看看</think>\n\n最终答案")
	if gotC != "最终答案" || gotR != "先执行 ls 看看" {
		t.Fatalf("route with stray = (%q,%q)", gotC, gotR)
	}
	gotC, gotR, _ = feedParser(route, "content", "<think><think>dup</think>ans")
	if gotC != "ans" || gotR != "dup" {
		t.Fatalf("repeated open = (%q,%q)", gotC, gotR)
	}
	drop, err := BuildConfig("drop", DefaultTagsCSV, "reasoning_content", true, true, true)
	if err != nil {
		t.Fatal(err)
	}
	gotC, gotR, _ = feedParser(drop, "content", "<think>先执行 <bash>ls</bash> 看看</think>\n\n最终答案")
	if gotC != "最终答案" || gotR != "" {
		t.Fatalf("drop with stray = (%q,%q)", gotC, gotR)
	}
}

func TestSummaryGateOverflow(t *testing.T) {
	cfg := defaultTestConfig(t)
	cfg.maxGateBytes = 32
	p := newContentParser(cfg)
	c1, r1 := p.feed("<summary>\n")
	if c1 != "" || r1 != "" {
		t.Fatalf("initial feed = (%q,%q)", c1, r1)
	}
	text := strings.Repeat("x", 64)
	c2, r2 := p.feed(text)
	if c2 != text || r2 != "" {
		t.Fatalf("overflow feed = (%q,%q)", c2, r2)
	}
	if p.removed != 1 || p.gateOverflows() != 1 {
		t.Fatalf("removed=%d overflows=%d", p.removed, p.gateOverflows())
	}
	cfg2 := defaultTestConfig(t)
	cfg2.maxGateBytes = 64
	got, _, removed := feedParser(cfg2, "content", "<summary>short</summary>")
	if got != "short" || removed != 2 {
		t.Fatalf("paired within limit changed: got=%q removed=%d", got, removed)
	}
}

func TestLeadingAnalysisSummaryWrapperTags(t *testing.T) {
	cfg := defaultTestConfig(t)
	cases := []struct {
		name       string
		chunks     []string
		want       string
		wantRemove int
	}{
		{"analysis_paired", []string{"<analysis>a</analysis><summary>b</summary>"}, "ab", 4},
		{"analysis_split", []string{"<analysis>a</ana", "lysis><summary>b</sum", "mary>"}, "ab", 4},
		{"analysis_lone", []string{"<analysis>no close"}, "no close", 1},
		{"inline", []string{"inline <analysis> mention and <summary> mention"}, "inline <analysis> mention and <summary> mention", 0},
		{"fenced", []string{"<analysis>code:\n```xml\n<summary>example</summary>\n```\n</analysis>end"}, "code:\n```xml\n<summary>example</summary>\n```\nend", 2},
	}
	for _, tc := range cases {
		got, _, removed := feedParser(cfg, "content", tc.chunks...)
		if got != tc.want || removed != tc.wantRemove {
			t.Errorf("%s: got=(%q,%d), want=(%q,%d)", tc.name, got, removed, tc.want, tc.wantRemove)
		}
	}
}

func TestSummaryGateOverflowModes(t *testing.T) {
	base := defaultTestConfig(t)
	base.maxGateBytes = 32
	text := strings.Repeat("x", 64)

	pass := base
	pass.gateOverflow = gateOverflowPass
	p := newContentParser(pass)
	_, _ = p.feed("<summary>\n")
	c, _ := p.feed(text)
	if !strings.Contains(c, "<summary>") || !strings.Contains(c, text) || p.removed != 0 || p.gateOverflows() != 1 {
		t.Fatalf("pass overflow = (%q, removed=%d, overflows=%d)", c, p.removed, p.gateOverflows())
	}

	drop := base
	drop.gateOverflow = gateOverflowDrop
	p2 := newContentParser(drop)
	_, _ = p2.feed("<summary>\n")
	c2, _ := p2.feed(text)
	c3, _ := p2.flush()
	if c2 != "" || c3 != "" || p2.gateOverflows() != 1 {
		t.Fatalf("drop overflow = (%q,%q, overflows=%d)", c2, c3, p2.gateOverflows())
	}
}

func TestContentParserCodeFenceLengths(t *testing.T) {
	cfg := defaultTestConfig(t)
	for _, tc := range []struct {
		name   string
		chunks []string
	}{
		{"four_backticks", []string{"````md\n```\n<think>x</think>\n```xml\n````\nDone"}},
		{"info_string_not_close", []string{"```\n```xml\n<think>x</think>\n```\nDone"}},
		{"split_open_fence", []string{"``", "``md\n```\n<think>x</think>\n````\nDone"}},
	} {
		want := strings.Join(tc.chunks, "")
		got, _, removed := feedParser(cfg, "content", tc.chunks...)
		if got != want || removed != 0 {
			t.Errorf("%s: got=%q removed=%d want=%q", tc.name, got, removed, want)
		}
	}
}

func TestDSMLFilterPartialAndFull(t *testing.T) {
	f := &dsmlFilter{}
	out1, n1 := f.feed("前<｜\u200bDS")
	if out1 != "前" || n1 != 0 {
		t.Fatalf("first feed out=%q removed=%d", out1, n1)
	}
	out2, n2 := f.feed("ML｜>\n思")
	if out2 != "\n思" || n2 != 1 {
		t.Fatalf("second feed out=%q removed=%d", out2, n2)
	}
	if got := out1 + out2 + f.flush(); got != "前\n思" {
		t.Fatalf("combined=%q", got)
	}
}

func TestChunkBoundaryInvariant(t *testing.T) {
	inputs := []struct {
		mode string
		text string
	}{
		{"strip", "前言<think>内部 <bash>x</bash></think>后文<summary>lone"},
		{"route", "<think>\n步骤1 <bash>ls</bash></think>\n\n答案"},
		{"drop", "<think>秘密</think>答案````md\n```\n<think>keep</think>\n```\n````"},
		{"strip", "````md\n```\n<think>x</think>\n```xml\n````\nDone"},
		{"strip", "a < b && c > d <thinking>ok</thinking> tail"},
	}
	for _, tc := range inputs {
		cfg, err := BuildConfig(tc.mode, DefaultTagsCSV, "reasoning_content", true, true, true)
		if err != nil {
			t.Fatal(err)
		}
		wantC, wantR, wantRemoved := feedParser(cfg, "content", tc.text)
		for i := 0; i <= len(tc.text); i++ {
			gotC, gotR, gotRemoved := feedParser(cfg, "content", tc.text[:i], tc.text[i:])
			if gotC != wantC || gotR != wantR || gotRemoved != wantRemoved {
				t.Fatalf("split=%d mode=%s: got=(%q,%q,%d) want=(%q,%q,%d)", i, tc.mode, gotC, gotR, gotRemoved, wantC, wantR, wantRemoved)
			}
		}
	}
}

func FuzzContentParserFeedFlush(f *testing.F) {
	for _, s := range []string{"<think>x</think>", "a < b", "<summary>\nThe", "```\n<think>x</think>\n```", "<｜\u200bDSML｜>"} {
		f.Add(s)
	}
	cfg, _ := BuildConfig("strip", DefaultTagsCSV, "reasoning_content", true, true, true)
	f.Fuzz(func(t *testing.T, s string) {
		p := newContentParser(cfg)
		mid := len(s) / 2
		_, _ = p.feed(s[:mid])
		_, _ = p.feed(s[mid:])
		_, _ = p.flush()
		_, _ = p.flush()
	})
}
