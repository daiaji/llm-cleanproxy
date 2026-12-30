package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadConfigTrimsAndErrors(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"baseUrl":" https://example.test/v1 ","apiKey":" sk-test ","port":18123}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path, true)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BaseURL != "https://example.test/v1" || cfg.APIKey != "sk-test" || cfg.Port != 18123 {
		t.Fatalf("config = %+v", cfg)
	}
	if cfg, err := Load(filepath.Join(dir, "missing.json"), false); err != nil || cfg.BaseURL != "" || cfg.APIKey != "" || cfg.Port != 0 {
		t.Fatalf("optional config: cfg=%+v err=%v", cfg, err)
	}
	if _, err := Load(filepath.Join(dir, "missing.json"), true); err == nil {
		t.Fatal("expected error for missing explicit config")
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path, true); err == nil {
		t.Fatal("expected error for malformed config")
	}
}

func TestResolvePrecedenceAndDefaults(t *testing.T) {
	mode := "route"
	tags := "think,alpha"
	block := "alpha"
	rf := "reasoning"
	falseVal := false
	gate := 1234
	jsonBytes := int64(4567)
	timeoutSec := 12
	overflow := "pass"
	fc := FileConfig{
		BaseURL: "https://cfg.test/v1", Port: 18123,
		Mode: &mode, Tags: &tags, BlockTags: &block, ReasoningField: &rf,
		StripMalformedLeading: &falseVal, RespectCodeFences: &falseVal,
		TrimLeadingWS: &falseVal, StripSummaryGate: &falseVal, StripDSML: &falseVal,
		MaxGateBytes: &gate, MaxJSONBytes: &jsonBytes, ResponseHeaderTimeoutSec: &timeoutSec,
		SummaryGateOverflow: &overflow,
	}
	cfg, err := Resolve(fc, Flags{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ListenAddr != "127.0.0.1:18123" || cfg.BaseURL.String() != "https://cfg.test/v1" {
		t.Fatalf("resolved = %+v", cfg)
	}
	if cfg.Parser.ModeString() != "route" || cfg.ParserOptions.TagsCSV != "think,alpha" ||
		cfg.ParserOptions.ReasoningField != "reasoning" || cfg.ParserOptions.StripDSML ||
		cfg.ParserOptions.StripMalformedLeading || cfg.ParserOptions.RespectCodeFences ||
		cfg.ParserOptions.TrimLeadingWS || cfg.ParserOptions.StripSummaryGate ||
		cfg.Parser.MaxGateBytes() != 1234 || cfg.MaxJSONBytes != 4567 ||
		cfg.ResponseHeaderTimeout != 12*time.Second {
		t.Fatalf("resolved parser = %+v", cfg)
	}
	if cfg.ParserOptions.SummaryGateOverflow != "pass" {
		t.Fatalf("summary overflow = %q", cfg.ParserOptions.SummaryGateOverflow)
	}

	// Explicit flags override config; unspecified values keep config.
	set := map[string]bool{"mode": true, "strip-dsml": true, "max-json-bytes": true, "response-header-timeout": true}
	fv := Flags{
		Mode: "drop", StripDSML: true, MaxJSONBytes: 999, ResponseHeaderTimeout: 3 * time.Second, Set: set,
	}
	cfg2, err := Resolve(fc, fv)
	if err != nil {
		t.Fatal(err)
	}
	if cfg2.Parser.ModeString() != "drop" || !cfg2.ParserOptions.StripDSML ||
		cfg2.Parser.MaxGateBytes() != 1234 || cfg2.MaxJSONBytes != 999 || cfg2.ResponseHeaderTimeout != 3*time.Second {
		t.Fatalf("flag override = %+v", cfg2)
	}
	// Explicit zero duration disables response header timeout.
	setZero := map[string]bool{"response-header-timeout": true}
	cfg3, err := Resolve(fc, Flags{ResponseHeaderTimeout: 0, Set: setZero})
	if err != nil || cfg3.ResponseHeaderTimeout != 0 {
		t.Fatalf("zero timeout cfg=%+v err=%v", cfg3, err)
	}
}

func TestResolveValidationErrors(t *testing.T) {
	base := FileConfig{BaseURL: "https://example.test/v1"}
	cases := []struct {
		name  string
		fc    FileConfig
		flags Flags
	}{
		{"missing upstream", FileConfig{}, Flags{}},
		{"bad scheme", FileConfig{BaseURL: "ftp://example.test"}, Flags{}},
		{"userinfo", FileConfig{BaseURL: "https://u:p@example.test"}, Flags{}},
		{"fragment", FileConfig{BaseURL: "https://example.test/#x"}, Flags{}},
		{"negative max json", base, Flags{MaxJSONBytes: -1, Set: map[string]bool{"max-json-bytes": true}}},
		{"negative body", base, Flags{MaxRequestBodyBytes: -1, Set: map[string]bool{"max-request-body-bytes": true}}},
		{"negative gate", base, Flags{MaxGateBytes: -1, Set: map[string]bool{"max-gate-bytes": true}}},
		{"negative timeout", base, Flags{ResponseHeaderTimeout: -time.Second, Set: map[string]bool{"response-header-timeout": true}}},
		{"negative sse line", base, Flags{MaxSSELineBytes: -1, Set: map[string]bool{"max-sse-line-bytes": true}}},
		{"negative sse event", base, Flags{MaxSSEEventBytes: -1, Set: map[string]bool{"max-sse-event-bytes": true}}},
		{"negative concurrency", base, Flags{MaxConcurrentRequests: -1, Set: map[string]bool{"max-concurrent-requests": true}}},
		{"bad overflow", base, Flags{SummaryGateOverflow: "bogus", Set: map[string]bool{"summary-gate-overflow": true}}},
		{"bad port", FileConfig{BaseURL: "https://example.test", Port: 70000}, Flags{}},
		{"route conflict", base, Flags{Mode: "route", ReasoningField: "content", Set: map[string]bool{"mode": true, "reasoning-field": true}}},
	}
	for _, tc := range cases {
		if _, err := Resolve(tc.fc, tc.flags); err == nil {
			t.Errorf("%s: expected error", tc.name)
		}
	}
}

func TestResolvePath(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", t.TempDir())
	newPath := filepath.Join(dir, "llm-cleanproxy", "config.json")
	if got := ResolvePath(""); got != newPath {
		t.Fatalf("default path=%q", got)
	}
	if got := ResolvePath("/tmp/custom.json"); got != "/tmp/custom.json" {
		t.Fatalf("explicit path=%q", got)
	}
}
