package sanitize

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/daiaji/llm-cleanproxy/internal/rules"
)

type sanitizeMode int

const (
	modeStrip sanitizeMode = iota
	modeRoute
	modeDrop
)

func (m sanitizeMode) String() string {
	switch m {
	case modeStrip:
		return "strip"
	case modeRoute:
		return "route"
	case modeDrop:
		return "drop"
	default:
		return "unknown"
	}
}

type gateOverflowMode int

const (
	gateOverflowStrip gateOverflowMode = iota
	gateOverflowPass
	gateOverflowDrop
)

type Options struct {
	Mode                  string
	TagsCSV               string
	BlockTagsCSV          string
	ReasoningField        string
	StripMalformedLeading bool
	RespectCodeFences     bool
	TrimLeadingWS         bool
	StripSummaryGate      bool
	StripDSML             bool
	MaxGateBytes          int
	SummaryGateOverflow   string
}

type Config struct {
	mode                  sanitizeMode
	openTags              []string
	closeTags             []string
	blockOpenTags         []string
	blockCloseTags        []string
	strayOpenTags         []string
	strayCloseTags        []string
	malformedLeading      []string
	ReasoningField        string
	stripMalformedLeading bool
	respectCodeFences     bool
	trimLeadingWS         bool
	stripSummaryGate      bool
	maxGateBytes          int
	stripDSML             bool
	gateOverflow          gateOverflowMode
}

// Compatibility aliases used by in-package tests and older adapters.
type parserConfig = Config
type parserOptions = Options

var (
	DefaultTagsCSV      = rules.Default().TagsCSV()
	DefaultBlockTagsCSV = rules.Default().BlockTagsCSV()
	defaultTagsCSV      = DefaultTagsCSV
	defaultBlockTagsCSV = DefaultBlockTagsCSV
)

const defaultMaxGateBytes = 64 * 1024

const DefaultMaxGateBytes = defaultMaxGateBytes

func (c Config) ModeString() string { return c.mode.String() }
func (c Config) MaxGateBytes() int  { return c.maxGateBytes }
func (c Config) BlockTagDisplay() string {
	return tagDisplay(c.blockOpenTags)
}
func (c Config) forReasoningField() Config {
	out := c
	out.mode = modeStrip
	out.respectCodeFences = false
	return out
}

func isPureASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func isASCIIWS(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

func asciiEqualFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

func matchTags(data string, tags []string) (matchedLen int, isPrefix bool) {
	if data == "" || len(tags) == 0 {
		return 0, false
	}
	for _, tag := range tags {
		if len(data) >= len(tag) {
			if asciiEqualFold(data[:len(tag)], tag) {
				return len(tag), false
			}
		} else if asciiEqualFold(data, tag[:len(data)]) {
			isPrefix = true
		}
	}
	return 0, isPrefix
}

func parseTagNames(csv string) ([]string, error) {
	seen := make(map[string]bool)
	var names []string
	for _, raw := range strings.Split(csv, ",") {
		name := strings.ToLower(strings.TrimSpace(raw))
		if name == "" {
			continue
		}
		if !isPureASCII(name) {
			return nil, fmt.Errorf("tag name %q must be ASCII", raw)
		}
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	sortTagNames(names)
	return names, nil
}

func sortTagNames(names []string) {
	sort.Slice(names, func(i, j int) bool {
		if len(names[i]) != len(names[j]) {
			return len(names[i]) > len(names[j])
		}
		return names[i] < names[j]
	})
}

func wrapTagNames(names []string, open bool) []string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		if open {
			out = append(out, "<"+n+">")
		} else {
			out = append(out, "</"+n+">")
		}
	}
	return out
}

func tagDisplay(openTags []string) string {
	names := make([]string, 0, len(openTags))
	for _, t := range openTags {
		names = append(names, strings.TrimSuffix(strings.TrimPrefix(t, "<"), ">"))
	}
	return strings.Join(names, ",")
}

func parseGateOverflow(s string) (gateOverflowMode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "strip", "overflow-strip", "overflow_strip", "overflowstrip":
		return gateOverflowStrip, nil
	case "pass", "overflow-pass", "overflow_pass", "overflowpass":
		return gateOverflowPass, nil
	case "drop", "overflow-drop", "overflow_drop", "overflowdrop":
		return gateOverflowDrop, nil
	default:
		return gateOverflowStrip, fmt.Errorf("invalid summary-gate-overflow %q (want strip, pass, or drop)", s)
	}
}

func BuildConfig(modeStr, tagsCSV, reasoningField string, stripMalformed, respectFences, trimWS bool) (Config, error) {
	return BuildConfigWithOptions(Options{
		Mode:                  modeStr,
		TagsCSV:               tagsCSV,
		ReasoningField:        reasoningField,
		StripMalformedLeading: stripMalformed,
		RespectCodeFences:     respectFences,
		TrimLeadingWS:         trimWS,
		StripSummaryGate:      true,
		StripDSML:             true,
		MaxGateBytes:          DefaultMaxGateBytes,
	})
}

func buildParserConfig(modeStr, tagsCSV, reasoningField string, stripMalformed, respectFences, trimWS bool) (Config, error) {
	return BuildConfig(modeStr, tagsCSV, reasoningField, stripMalformed, respectFences, trimWS)
}

func BuildConfigWithOptions(opts Options) (Config, error) {
	return buildParserConfigWithOptions(opts)
}

func buildParserConfigWithOptions(opts Options) (Config, error) {
	mode, err := parseMode(opts.Mode)
	if err != nil {
		return Config{}, err
	}
	rf := strings.TrimSpace(opts.ReasoningField)
	if mode == modeRoute && rf == "" {
		return Config{}, errors.New("reasoning-field cannot be empty when mode=route")
	}
	if mode == modeRoute && strings.EqualFold(rf, "content") {
		return Config{}, errors.New("reasoning-field cannot be content (it would overwrite visible response)")
	}
	names, err := parseTagNames(opts.TagsCSV)
	if err != nil {
		return Config{}, err
	}
	if len(names) == 0 {
		return Config{}, errors.New("tags must contain at least one tag name")
	}
	var blockNames []string
	if strings.TrimSpace(opts.BlockTagsCSV) != "" {
		blockNames, err = parseTagNames(opts.BlockTagsCSV)
		if err != nil {
			return Config{}, err
		}
		if len(blockNames) == 0 {
			return Config{}, errors.New("block-tags must contain at least one tag name")
		}
		inNames := make(map[string]bool, len(names))
		for _, n := range names {
			inNames[n] = true
		}
		added := false
		for _, b := range blockNames {
			if !inNames[b] {
				names = append(names, b)
				inNames[b] = true
				added = true
			}
		}
		if added {
			sortTagNames(names)
		}
	} else {
		defaultBlocks := map[string]bool{"think": true, "thinking": true, "thought": true}
		for _, n := range names {
			if defaultBlocks[n] {
				blockNames = append(blockNames, n)
			}
		}
		if len(blockNames) == 0 {
			blockNames = append(blockNames, names...)
		}
	}
	blockSet := make(map[string]bool, len(blockNames))
	for _, b := range blockNames {
		blockSet[b] = true
	}
	var strayNames []string
	for _, n := range names {
		if !blockSet[n] {
			strayNames = append(strayNames, n)
		}
	}
	malformed := make([]string, 0, len(names)*2)
	for _, n := range names {
		malformed = append(malformed, "/"+n+">", n+">")
	}
	if opts.MaxGateBytes < 0 {
		return Config{}, errors.New("max-gate-bytes cannot be negative")
	}
	maxGate := opts.MaxGateBytes
	if maxGate == 0 {
		maxGate = DefaultMaxGateBytes
	}
	gm, err := parseGateOverflow(opts.SummaryGateOverflow)
	if err != nil {
		return Config{}, err
	}
	return Config{
		mode:                  mode,
		openTags:              wrapTagNames(names, true),
		closeTags:             wrapTagNames(names, false),
		blockOpenTags:         wrapTagNames(blockNames, true),
		blockCloseTags:        wrapTagNames(blockNames, false),
		strayOpenTags:         wrapTagNames(strayNames, true),
		strayCloseTags:        wrapTagNames(strayNames, false),
		malformedLeading:      malformed,
		ReasoningField:        rf,
		stripMalformedLeading: opts.StripMalformedLeading,
		respectCodeFences:     opts.RespectCodeFences,
		trimLeadingWS:         opts.TrimLeadingWS,
		stripSummaryGate:      opts.StripSummaryGate,
		maxGateBytes:          maxGate,
		stripDSML:             opts.StripDSML,
		gateOverflow:          gm,
	}, nil
}

func parseMode(s string) (sanitizeMode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "strip":
		return modeStrip, nil
	case "route":
		return modeRoute, nil
	case "drop":
		return modeDrop, nil
	default:
		return modeStrip, fmt.Errorf("invalid mode %q (want strip, route, or drop)", s)
	}
}
