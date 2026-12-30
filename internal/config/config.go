package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/daiaji/llm-cleanproxy/internal/sanitize"
	"github.com/daiaji/llm-cleanproxy/internal/sse"
)

const (
	DefaultPort            = 18080
	DefaultMaxJSONBytes    = int64(32 << 20)
	DefaultMaxRequestBody  = int64(64 << 20)
	DefaultMaxConc         = 256
	DefaultResponseTimeout = 300 * time.Second
	DefaultShutdownGrace   = 5 * time.Second
)

type FileConfig struct {
	BaseURL string  `json:"baseUrl"`
	APIKey  string  `json:"apiKey"`
	Port    int     `json:"port"`
	Listen  *string `json:"listen"`

	Mode                     *string `json:"mode"`
	Tags                     *string `json:"tags"`
	BlockTags                *string `json:"blockTags"`
	ReasoningField           *string `json:"reasoningField"`
	StripMalformedLeading    *bool   `json:"stripMalformedLeading"`
	RespectCodeFences        *bool   `json:"respectCodeFences"`
	TrimLeadingWS            *bool   `json:"trimLeadingWS"`
	StripSummaryGate         *bool   `json:"stripSummaryGate"`
	StripDSML                *bool   `json:"stripDSML"`
	SummaryGateOverflow      *string `json:"summaryGateOverflow"`
	MaxGateBytes             *int    `json:"maxGateBytes"`
	MaxJSONBytes             *int64  `json:"maxJSONBytes"`
	ResponseHeaderTimeoutSec *int    `json:"responseHeaderTimeoutSec"`

	MaxRequestBodyBytes   *int64 `json:"maxRequestBodyBytes"`
	MaxSSELineBytes       *int   `json:"maxSSELineBytes"`
	MaxSSEEventBytes      *int   `json:"maxSSEEventBytes"`
	MaxConcurrentRequests *int   `json:"maxConcurrentRequests"`
	DryRun                *bool  `json:"dryRun"`
	EnableMetrics         *bool  `json:"enableMetrics"`
	ShutdownGraceSec      *int   `json:"shutdownGraceSec"`
}

func (c FileConfig) HasValues() bool {
	return c.BaseURL != "" || c.APIKey != "" || c.Port != 0 || c.Listen != nil ||
		c.Mode != nil || c.Tags != nil || c.BlockTags != nil || c.ReasoningField != nil ||
		c.StripMalformedLeading != nil || c.RespectCodeFences != nil || c.TrimLeadingWS != nil ||
		c.StripSummaryGate != nil || c.StripDSML != nil || c.SummaryGateOverflow != nil ||
		c.MaxGateBytes != nil || c.MaxJSONBytes != nil || c.ResponseHeaderTimeoutSec != nil ||
		c.MaxRequestBodyBytes != nil || c.MaxSSELineBytes != nil || c.MaxSSEEventBytes != nil ||
		c.MaxConcurrentRequests != nil || c.DryRun != nil || c.EnableMetrics != nil ||
		c.ShutdownGraceSec != nil
}

func DefaultPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "llm-cleanproxy", "config.json")
}

func ResolvePath(explicit string) string {
	if explicit != "" {
		return explicit
	}
	return DefaultPath()
}

func Load(path string, explicit bool) (FileConfig, error) {
	if path == "" {
		return FileConfig{}, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !explicit {
			return FileConfig{}, nil
		}
		return FileConfig{}, err
	}
	var cfg FileConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return FileConfig{}, fmt.Errorf("parse %s: %w", path, err)
	}
	cfg.BaseURL = strings.TrimSpace(cfg.BaseURL)
	cfg.APIKey = strings.TrimSpace(cfg.APIKey)
	return cfg, nil
}

type Flags struct {
	Listen                string
	Upstream              string
	Config                string
	Mode                  string
	Tags                  string
	BlockTags             string
	ReasoningField        string
	StripMalformedLeading bool
	RespectCodeFences     bool
	TrimLeadingWS         bool
	StripSummaryGate      bool
	StripDSML             bool
	SummaryGateOverflow   string
	MaxGateBytes          int
	MaxJSONBytes          int64
	ResponseHeaderTimeout time.Duration
	MaxRequestBodyBytes   int64
	MaxSSELineBytes       int
	MaxSSEEventBytes      int
	MaxConcurrentRequests int
	DryRun                bool
	EnableMetrics         bool
	ShutdownGrace         time.Duration
	Set                   map[string]bool
}

type Runtime struct {
	BaseURL               *url.URL
	UpstreamSource        string
	APIKey                string
	ListenAddr            string
	ParserOptions         sanitize.Options
	Parser                sanitize.Config
	MaxJSONBytes          int64
	MaxRequestBodyBytes   int64
	MaxSSELineBytes       int
	MaxSSEEventBytes      int
	MaxConcurrentRequests int
	ResponseHeaderTimeout time.Duration
	ShutdownGrace         time.Duration
	DryRun                bool
	EnableMetrics         bool
	ConfigPath            string
}

func pickString(set map[string]bool, name, flagVal string, cfgVal *string, def string) string {
	if set[name] {
		return strings.TrimSpace(flagVal)
	}
	if cfgVal != nil {
		return strings.TrimSpace(*cfgVal)
	}
	return def
}

func pickBool(set map[string]bool, name string, flagVal bool, cfgVal *bool, def bool) bool {
	if set[name] {
		return flagVal
	}
	if cfgVal != nil {
		return *cfgVal
	}
	return def
}

func pickInt(set map[string]bool, name string, flagVal int, cfgVal *int, def int) int {
	if set[name] {
		return flagVal
	}
	if cfgVal != nil {
		return *cfgVal
	}
	return def
}

func pickInt64(set map[string]bool, name string, flagVal int64, cfgVal *int64, def int64) int64 {
	if set[name] {
		return flagVal
	}
	if cfgVal != nil {
		return *cfgVal
	}
	return def
}

func Resolve(fc FileConfig, flags Flags) (Runtime, error) {
	set := flags.Set
	if set == nil {
		set = map[string]bool{}
	}
	baseStr := fc.BaseURL
	if set["upstream"] {
		baseStr = strings.TrimSpace(flags.Upstream)
	}
	if baseStr == "" {
		return Runtime{}, errors.New("upstream baseUrl is required (use -upstream or config baseUrl)")
	}
	u, err := url.Parse(baseStr)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return Runtime{}, fmt.Errorf("invalid upstream URL %q", baseStr)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return Runtime{}, fmt.Errorf("upstream URL scheme must be http or https, got %q", u.Scheme)
	}
	if u.User != nil {
		return Runtime{}, errors.New("upstream URL must not include userinfo")
	}
	if u.Fragment != "" {
		return Runtime{}, errors.New("upstream URL must not include a fragment")
	}
	upstreamSource := "config"
	if set["upstream"] {
		upstreamSource = "flag"
	} else if fc.BaseURL == "" {
		upstreamSource = "default"
	}

	listenAddr := ""
	if set["listen"] && strings.TrimSpace(flags.Listen) != "" {
		listenAddr = strings.TrimSpace(flags.Listen)
	} else if fc.Listen != nil && strings.TrimSpace(*fc.Listen) != "" {
		listenAddr = strings.TrimSpace(*fc.Listen)
	} else {
		port := fc.Port
		if port == 0 {
			port = DefaultPort
		}
		if port < 1 || port > 65535 {
			return Runtime{}, fmt.Errorf("invalid config port %d", port)
		}
		listenAddr = "127.0.0.1:" + strconv.Itoa(port)
	}
	if fc.Port != 0 && (fc.Port < 1 || fc.Port > 65535) {
		return Runtime{}, fmt.Errorf("invalid config port %d", fc.Port)
	}

	popts := sanitize.Options{
		Mode:                  pickString(set, "mode", flags.Mode, fc.Mode, "strip"),
		TagsCSV:               pickString(set, "tags", flags.Tags, fc.Tags, sanitize.DefaultTagsCSV),
		BlockTagsCSV:          pickString(set, "block-tags", flags.BlockTags, fc.BlockTags, ""),
		ReasoningField:        pickString(set, "reasoning-field", flags.ReasoningField, fc.ReasoningField, "reasoning_content"),
		StripMalformedLeading: pickBool(set, "strip-malformed-leading", flags.StripMalformedLeading, fc.StripMalformedLeading, true),
		RespectCodeFences:     pickBool(set, "respect-code-fences", flags.RespectCodeFences, fc.RespectCodeFences, true),
		TrimLeadingWS:         pickBool(set, "trim-leading-ws", flags.TrimLeadingWS, fc.TrimLeadingWS, true),
		StripSummaryGate:      pickBool(set, "strip-summary-gate", flags.StripSummaryGate, fc.StripSummaryGate, true),
		StripDSML:             pickBool(set, "strip-dsml", flags.StripDSML, fc.StripDSML, true),
		MaxGateBytes:          pickInt(set, "max-gate-bytes", flags.MaxGateBytes, fc.MaxGateBytes, sanitize.DefaultMaxGateBytes),
		SummaryGateOverflow:   pickString(set, "summary-gate-overflow", flags.SummaryGateOverflow, fc.SummaryGateOverflow, "strip"),
	}
	parserCfg, err := sanitize.BuildConfigWithOptions(popts)
	if err != nil {
		return Runtime{}, err
	}

	maxJSON := pickInt64(set, "max-json-bytes", flags.MaxJSONBytes, fc.MaxJSONBytes, DefaultMaxJSONBytes)
	if maxJSON < 0 {
		return Runtime{}, errors.New("max-json-bytes cannot be negative")
	}
	if maxJSON == 0 {
		maxJSON = DefaultMaxJSONBytes
	}
	maxBody := pickInt64(set, "max-request-body-bytes", flags.MaxRequestBodyBytes, fc.MaxRequestBodyBytes, DefaultMaxRequestBody)
	if maxBody < 0 {
		return Runtime{}, errors.New("max-request-body-bytes cannot be negative")
	}
	if maxBody == 0 {
		maxBody = DefaultMaxRequestBody
	}
	maxConcurrent := pickInt(set, "max-concurrent-requests", flags.MaxConcurrentRequests, fc.MaxConcurrentRequests, DefaultMaxConc)
	if maxConcurrent < 0 {
		return Runtime{}, errors.New("max-concurrent-requests cannot be negative")
	}
	if maxConcurrent == 0 {
		maxConcurrent = DefaultMaxConc
	}
	maxSSELine := pickInt(set, "max-sse-line-bytes", flags.MaxSSELineBytes, fc.MaxSSELineBytes, sse.DefaultMaxLineBytes)
	if maxSSELine < 0 {
		return Runtime{}, errors.New("max-sse-line-bytes cannot be negative")
	}
	if maxSSELine == 0 {
		maxSSELine = sse.DefaultMaxLineBytes
	}
	maxSSEEvent := pickInt(set, "max-sse-event-bytes", flags.MaxSSEEventBytes, fc.MaxSSEEventBytes, sse.DefaultMaxEventBytes)
	if maxSSEEvent < 0 {
		return Runtime{}, errors.New("max-sse-event-bytes cannot be negative")
	}
	if maxSSEEvent == 0 {
		maxSSEEvent = sse.DefaultMaxEventBytes
	}

	rhs := DefaultResponseTimeout
	if set["response-header-timeout"] {
		if flags.ResponseHeaderTimeout < 0 {
			return Runtime{}, errors.New("response-header-timeout cannot be negative")
		}
		rhs = flags.ResponseHeaderTimeout
	} else if fc.ResponseHeaderTimeoutSec != nil {
		sec := *fc.ResponseHeaderTimeoutSec
		if sec < 0 {
			return Runtime{}, errors.New("responseHeaderTimeoutSec cannot be negative")
		}
		rhs = time.Duration(sec) * time.Second
	}

	shutdownGrace := DefaultShutdownGrace
	if set["shutdown-grace"] {
		if flags.ShutdownGrace < 0 {
			return Runtime{}, errors.New("shutdown-grace cannot be negative")
		}
		shutdownGrace = flags.ShutdownGrace
	} else if fc.ShutdownGraceSec != nil {
		sec := *fc.ShutdownGraceSec
		if sec < 0 {
			return Runtime{}, errors.New("shutdownGraceSec cannot be negative")
		}
		shutdownGrace = time.Duration(sec) * time.Second
	}

	dryRun := pickBool(set, "dry-run", flags.DryRun, fc.DryRun, false)
	enableMetrics := pickBool(set, "metrics", flags.EnableMetrics, fc.EnableMetrics, true)

	return Runtime{
		BaseURL:               u,
		UpstreamSource:        upstreamSource,
		APIKey:                fc.APIKey,
		ListenAddr:            listenAddr,
		ParserOptions:         popts,
		Parser:                parserCfg,
		MaxJSONBytes:          maxJSON,
		MaxRequestBodyBytes:   maxBody,
		MaxSSELineBytes:       maxSSELine,
		MaxSSEEventBytes:      maxSSEEvent,
		MaxConcurrentRequests: maxConcurrent,
		ResponseHeaderTimeout: rhs,
		ShutdownGrace:         shutdownGrace,
		DryRun:                dryRun,
		EnableMetrics:         enableMetrics,
	}, nil
}

// Summary returns a printable effective configuration with secrets redacted.
func (r Runtime) Summary() []string {
	return []string{
		fmt.Sprintf("listen=%s", r.ListenAddr),
		fmt.Sprintf("upstream=%s source=%s", r.BaseURL.String(), r.UpstreamSource),
		fmt.Sprintf("api_key=%t", r.APIKey != ""),
		fmt.Sprintf("mode=%s", r.Parser.ModeString()),
		fmt.Sprintf("tags=%s", r.ParserOptions.TagsCSV),
		fmt.Sprintf("block_tags=%s", r.Parser.BlockTagDisplay()),
		fmt.Sprintf("reasoning_field=%s", r.Parser.ReasoningField),
		fmt.Sprintf("strip_malformed=%t code_fences=%t trim_ws=%t summary_gate=%t summary_overflow=%s dsml=%t",
			r.ParserOptions.StripMalformedLeading, r.ParserOptions.RespectCodeFences, r.ParserOptions.TrimLeadingWS,
			r.ParserOptions.StripSummaryGate, r.ParserOptions.SummaryGateOverflow, r.ParserOptions.StripDSML),
		fmt.Sprintf("max_gate_bytes=%d max_json_bytes=%d max_request_body_bytes=%d max_sse_line_bytes=%d max_sse_event_bytes=%d",
			r.Parser.MaxGateBytes(), r.MaxJSONBytes, r.MaxRequestBodyBytes, r.MaxSSELineBytes, r.MaxSSEEventBytes),
		fmt.Sprintf("max_concurrent=%d response_header_timeout=%s shutdown_grace=%s dry_run=%t metrics=%t",
			r.MaxConcurrentRequests, r.ResponseHeaderTimeout, r.ShutdownGrace, r.DryRun, r.EnableMetrics),
	}
}
