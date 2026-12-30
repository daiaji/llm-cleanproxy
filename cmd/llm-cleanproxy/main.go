package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/daiaji/llm-cleanproxy/internal/config"
	"github.com/daiaji/llm-cleanproxy/internal/obs"
	"github.com/daiaji/llm-cleanproxy/internal/proxy"
	"github.com/daiaji/llm-cleanproxy/internal/sanitize"
	"github.com/daiaji/llm-cleanproxy/internal/server"
	"github.com/daiaji/llm-cleanproxy/internal/sse"
)

const version = "0.3.0"

func main() {
	var (
		listen                = flag.String("listen", "", "listen address (overrides config listen/port; default 127.0.0.1:18080)")
		upstreamStr           = flag.String("upstream", "", "upstream base URL (overrides config baseUrl)")
		configPath            = flag.String("config", "", "config file path (default ~/.config/llm-cleanproxy/config.json)")
		modeStr               = flag.String("mode", "strip", "handling mode: strip, route, or drop")
		tagsCSV               = flag.String("tags", sanitize.DefaultTagsCSV, "comma-separated reasoning/tool tag names (ASCII)")
		blockTagsCSV          = flag.String("block-tags", "", "comma-separated block-level reasoning tag names (default derived from -tags)")
		reasoningField        = flag.String("reasoning-field", "reasoning_content", "target field name for routed reasoning")
		stripMalformed        = flag.Bool("strip-malformed-leading", true, "strip leading malformed closing tags like </think>, /think>, think>")
		respectFences         = flag.Bool("respect-code-fences", true, "ignore tags inside Markdown fenced code blocks in content")
		trimWS                = flag.Bool("trim-leading-ws", true, "trim leading whitespace immediately after stripped/closed tags")
		stripSummaryGate      = flag.Bool("strip-summary-gate", true, "strip block-start lone <summary> opening tags")
		stripDSML             = flag.Bool("strip-dsml", true, "strip DSML tag tokens from reasoning fields")
		summaryGateOverflow   = flag.String("summary-gate-overflow", "strip", "summary gate overflow policy: strip, pass, or drop")
		maxGateBytes          = flag.Int("max-gate-bytes", sanitize.DefaultMaxGateBytes, "maximum bytes buffered while waiting for </summary>")
		maxJSONBytes          = flag.Int64("max-json-bytes", config.DefaultMaxJSONBytes, "maximum 2xx JSON response size to sanitize (larger responses pass through)")
		responseHeaderTimeout = flag.Duration("response-header-timeout", config.DefaultResponseTimeout, "upstream response header timeout (0 disables)")
		maxRequestBodyBytes   = flag.Int64("max-request-body-bytes", config.DefaultMaxRequestBody, "maximum request body bytes (0 uses default)")
		maxSSELineBytes       = flag.Int("max-sse-line-bytes", sse.DefaultMaxLineBytes, "maximum SSE line bytes")
		maxSSEEventBytes      = flag.Int("max-sse-event-bytes", sse.DefaultMaxEventBytes, "maximum SSE event bytes")
		maxConcurrent         = flag.Int("max-concurrent-requests", config.DefaultMaxConc, "maximum concurrent proxy requests")
		dryRun                = flag.Bool("dry-run", false, "observe and log cleanup hits without modifying responses")
		enableMetrics         = flag.Bool("metrics", true, "expose /metrics JSON endpoint")
		shutdownGrace         = flag.Duration("shutdown-grace", config.DefaultShutdownGrace, "graceful shutdown timeout")
		checkConfig           = flag.Bool("check-config", false, "validate configuration, print effective config, and exit")
		printConfig           = flag.Bool("print-config", false, "print effective configuration and exit")
		showVersion           = flag.Bool("version", false, "print version and exit")
	)
	flag.Parse()
	if *showVersion {
		fmt.Printf("llm-cleanproxy %s\n", version)
		return
	}
	set := make(map[string]bool)
	flag.Visit(func(f *flag.Flag) { set[f.Name] = true })

	path := config.ResolvePath(*configPath)
	explicit := *configPath != ""
	fc, err := config.Load(path, explicit)
	if err != nil {
		fmt.Fprintf(os.Stderr, "load config: %v\n", err)
		os.Exit(1)
	}
	flags := config.Flags{
		Listen:                *listen,
		Upstream:              *upstreamStr,
		Config:                *configPath,
		Mode:                  *modeStr,
		Tags:                  *tagsCSV,
		BlockTags:             *blockTagsCSV,
		ReasoningField:        *reasoningField,
		StripMalformedLeading: *stripMalformed,
		RespectCodeFences:     *respectFences,
		TrimLeadingWS:         *trimWS,
		StripSummaryGate:      *stripSummaryGate,
		StripDSML:             *stripDSML,
		SummaryGateOverflow:   *summaryGateOverflow,
		MaxGateBytes:          *maxGateBytes,
		MaxJSONBytes:          *maxJSONBytes,
		ResponseHeaderTimeout: *responseHeaderTimeout,
		MaxRequestBodyBytes:   *maxRequestBodyBytes,
		MaxSSELineBytes:       *maxSSELineBytes,
		MaxSSEEventBytes:      *maxSSEEventBytes,
		MaxConcurrentRequests: *maxConcurrent,
		DryRun:                *dryRun,
		EnableMetrics:         *enableMetrics,
		ShutdownGrace:         *shutdownGrace,
		Set:                   set,
	}
	cfg, err := config.Resolve(fc, flags)
	if err != nil {
		fmt.Fprintf(os.Stderr, "invalid config: %v\n", err)
		os.Exit(1)
	}
	cfg.ConfigPath = path
	if fc.HasValues() {
		log.Printf("loaded config from %s (baseUrl=%t apiKey=%t port=%d)",
			path, fc.BaseURL != "", fc.APIKey != "", fc.Port)
	}
	if *checkConfig || *printConfig {
		fmt.Printf("llm-cleanproxy %s\n", version)
		fmt.Printf("config=%s\n", cfg.ConfigPath)
		for _, line := range cfg.Summary() {
			fmt.Println(strings.TrimSpace(line))
		}
		return
	}

	var metrics *obs.Metrics
	if cfg.EnableMetrics {
		metrics = &obs.Metrics{}
	}
	g, err := proxy.New(cfg.BaseURL, cfg.APIKey, cfg.Parser, proxy.Options{
		MaxJSONBytes:             cfg.MaxJSONBytes,
		MaxRequestBodyBytes:      cfg.MaxRequestBodyBytes,
		MaxSSELineBytes:          cfg.MaxSSELineBytes,
		MaxSSEEventBytes:         cfg.MaxSSEEventBytes,
		MaxConcurrent:            cfg.MaxConcurrentRequests,
		ResponseHeaderTimeout:    cfg.ResponseHeaderTimeout,
		ResponseHeaderTimeoutSet: true,
		DryRun:                   cfg.DryRun,
		Metrics:                  metrics,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "gateway init: %v\n", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Printf("llm-cleanproxy %s listening on %s -> %s (upstream_source=%s api_key_fallback=%t)",
		version, cfg.ListenAddr, cfg.BaseURL.String(), cfg.UpstreamSource, cfg.APIKey != "")
	for _, line := range cfg.Summary() {
		log.Printf("effective %s", strings.TrimSpace(line))
	}
	if err := server.Run(ctx, g, cfg.ListenAddr, cfg.ShutdownGrace, log.Default(), g.Close); err != nil {
		log.Fatal(err)
	}
}
