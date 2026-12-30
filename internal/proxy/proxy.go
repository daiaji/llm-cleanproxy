package proxy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/daiaji/llm-cleanproxy/internal/obs"
	"github.com/daiaji/llm-cleanproxy/internal/protocol/openai"
	"github.com/daiaji/llm-cleanproxy/internal/sanitize"
	"github.com/daiaji/llm-cleanproxy/internal/sse"
)

const (
	DefaultMaxJSONBytes        = 32 << 20
	DefaultMaxRequestBodyBytes = 64 << 20
	DefaultMaxConcurrent       = 256
	DefaultResponseHeaderWait  = 300 * time.Second
)

type Options struct {
	MaxJSONBytes             int64
	MaxRequestBodyBytes      int64
	MaxSSELineBytes          int
	MaxSSEEventBytes         int
	MaxConcurrent            int
	ResponseHeaderTimeout    time.Duration
	ResponseHeaderTimeoutSet bool
	DryRun                   bool
	Metrics                  *obs.Metrics
	Logger                   *log.Logger
}

type Gateway struct {
	upstream       *url.URL
	apiKey         string
	cfg            sanitize.Config
	client         *http.Client
	transport      *http.Transport
	maxJSONBytes   int64
	maxRequestBody int64
	sseLimits      sse.Limits
	concurrency    chan struct{}
	dryRun         bool
	metrics        *obs.Metrics
	logger         *log.Logger
}

func New(upstream *url.URL, apiKey string, cfg sanitize.Config, opts Options) (*Gateway, error) {
	if upstream == nil {
		return nil, errors.New("upstream URL is required")
	}
	maxJSON := opts.MaxJSONBytes
	if maxJSON <= 0 {
		maxJSON = DefaultMaxJSONBytes
	}
	maxBody := opts.MaxRequestBodyBytes
	if maxBody < 0 {
		return nil, errors.New("max request body bytes cannot be negative")
	}
	if maxBody == 0 {
		maxBody = DefaultMaxRequestBodyBytes
	}
	maxConc := opts.MaxConcurrent
	if maxConc < 0 {
		return nil, errors.New("max concurrent requests cannot be negative")
	}
	if maxConc == 0 {
		maxConc = DefaultMaxConcurrent
	}
	rhs := opts.ResponseHeaderTimeout
	if rhs < 0 {
		return nil, errors.New("response header timeout cannot be negative")
	}
	if !opts.ResponseHeaderTimeoutSet && rhs == 0 {
		rhs = DefaultResponseHeaderWait
	}
	return newGatewayWithTransport(upstream, apiKey, cfg, opts, rhs, maxJSON, maxBody, maxConc)
}

func NewWithTimeouts(upstream *url.URL, apiKey string, cfg sanitize.Config, opts Options, responseHeaderTimeout time.Duration) (*Gateway, error) {
	opts.ResponseHeaderTimeout = responseHeaderTimeout
	opts.ResponseHeaderTimeoutSet = true
	return New(upstream, apiKey, cfg, opts)
}

func newGatewayWithTransport(upstream *url.URL, apiKey string, cfg sanitize.Config, opts Options, rhs time.Duration, maxJSON, maxBody int64, maxConc int) (*Gateway, error) {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = http.ProxyFromEnvironment
	tr.DialContext = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	tr.TLSHandshakeTimeout = 10 * time.Second
	tr.ExpectContinueTimeout = time.Second
	tr.MaxIdleConns = 200
	tr.MaxIdleConnsPerHost = 100
	tr.IdleConnTimeout = 90 * time.Second
	tr.ResponseHeaderTimeout = rhs
	g := &Gateway{
		upstream:       upstream,
		apiKey:         apiKey,
		cfg:            cfg,
		client:         &http.Client{Transport: tr},
		transport:      tr,
		maxJSONBytes:   maxJSON,
		maxRequestBody: maxBody,
		sseLimits:      sse.Limits{MaxLineBytes: opts.MaxSSELineBytes, MaxEventBytes: opts.MaxSSEEventBytes},
		concurrency:    make(chan struct{}, maxConc),
		dryRun:         opts.DryRun,
		metrics:        opts.Metrics,
		logger:         opts.Logger,
	}
	return g, nil
}

func (g *Gateway) Close() {
	if g.transport != nil {
		g.transport.CloseIdleConnections()
	}
}

func (g *Gateway) logf(format string, args ...any) {
	if g.logger != nil {
		g.logger.Printf(format, args...)
		return
	}
	log.Printf(format, args...)
}

func bearerToken(key string) string {
	if len(key) >= 7 && strings.EqualFold(key[:7], "Bearer ") {
		return key
	}
	return "Bearer " + key
}

var hopHeaders = map[string]bool{
	"Connection":          true,
	"Keep-Alive":          true,
	"Proxy-Authenticate":  true,
	"Proxy-Authorization": true,
	"Te":                  true,
	"Trailer":             true,
	"Transfer-Encoding":   true,
	"Upgrade":             true,
}

func dynamicHopHeaders(h http.Header) map[string]bool {
	var extra map[string]bool
	for _, v := range h.Values("Connection") {
		for _, tok := range strings.Split(v, ",") {
			ck := http.CanonicalHeaderKey(strings.TrimSpace(tok))
			if ck != "" {
				if extra == nil {
					extra = make(map[string]bool)
				}
				extra[ck] = true
			}
		}
	}
	return extra
}

func copyRequestHeaders(dst, src http.Header) {
	extra := dynamicHopHeaders(src)
	for k, vv := range src {
		ck := http.CanonicalHeaderKey(k)
		if hopHeaders[ck] || extra[ck] ||
			strings.EqualFold(k, "Host") ||
			strings.EqualFold(k, "Accept-Encoding") ||
			strings.EqualFold(k, "Content-Length") {
			continue
		}
		for _, v := range vv {
			dst.Add(k, v)
		}
	}
}

func copyResponseHeaders(dst, src http.Header) {
	extra := dynamicHopHeaders(src)
	for k, vv := range src {
		ck := http.CanonicalHeaderKey(k)
		if hopHeaders[ck] || extra[ck] {
			continue
		}
		for _, v := range vv {
			dst.Add(k, v)
		}
	}
}

func joinURLPath(a, b string) string {
	if a == "" {
		a = "/"
	}
	if b == "" {
		return a
	}
	aslash := strings.HasSuffix(a, "/")
	bslash := strings.HasPrefix(b, "/")
	switch {
	case aslash && bslash:
		return a + b[1:]
	case !aslash && !bslash:
		return a + "/" + b
	default:
		return a + b
	}
}

func (g *Gateway) targetURL(reqPath, rawQuery string) string {
	return g.targetURLWithRawPath(reqPath, "", rawQuery)
}

func (g *Gateway) targetURLWithRawPath(reqPath, reqRawPath, rawQuery string) string {
	up := *g.upstream
	upPath := strings.TrimRight(g.upstream.Path, "/")
	p := reqPath
	rp := reqRawPath
	if strings.HasSuffix(upPath, "/v1") && (p == "/v1" || strings.HasPrefix(p, "/v1/")) {
		p = strings.TrimPrefix(p, "/v1")
		if rp != "" {
			if rp == "/v1" {
				rp = ""
			} else if strings.HasPrefix(rp, "/v1/") {
				rp = strings.TrimPrefix(rp, "/v1")
			}
		}
	}
	if p == "" {
		up.Path = upPath
		if up.Path == "" {
			up.Path = "/"
		}
	} else {
		up.Path = joinURLPath(g.upstream.Path, p)
	}
	if rp != "" && rp != "/" {
		up.RawPath = joinURLPath(g.upstream.EscapedPath(), rp)
	} else {
		up.RawPath = ""
	}
	up.RawQuery = rawQuery
	return up.String()
}

func (g *Gateway) acquire(ctx context.Context) bool {
	select {
	case g.concurrency <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func (g *Gateway) release() { <-g.concurrency }

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if g.metrics != nil {
		g.metrics.Requests.Add(1)
	}
	switch r.URL.Path {
	case "/healthz":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok\n")
		return
	case "/metrics":
		if g.metrics != nil {
			g.metrics.Handler().ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
		return
	}
	if g.maxRequestBody > 0 && r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, g.maxRequestBody)
	}
	if !g.acquire(r.Context()) {
		if g.metrics != nil {
			g.metrics.RequestErrors.Add(1)
		}
		return
	}
	defer g.release()

	target := g.targetURLWithRawPath(r.URL.Path, r.URL.RawPath, r.URL.RawQuery)
	outReq, err := http.NewRequestWithContext(r.Context(), r.Method, target, r.Body)
	if err != nil {
		if g.metrics != nil {
			g.metrics.RequestErrors.Add(1)
		}
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	copyRequestHeaders(outReq.Header, r.Header)
	if g.apiKey != "" && strings.TrimSpace(r.Header.Get("Authorization")) == "" {
		outReq.Header.Set("Authorization", bearerToken(g.apiKey))
	}
	outReq.ContentLength = r.ContentLength
	resp, err := g.client.Do(outReq)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			if g.metrics != nil {
				g.metrics.RequestErrors.Add(1)
			}
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		if g.metrics != nil {
			g.metrics.UpstreamErrors.Add(1)
		}
		g.logf("upstream error: %v", err)
		if r.Context().Err() == nil {
			http.Error(w, "bad gateway", http.StatusBadGateway)
		}
		return
	}
	defer resp.Body.Close()

	copyResponseHeaders(w.Header(), resp.Header)
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	ce := strings.TrimSpace(resp.Header.Get("Content-Encoding"))

	if r.Method == http.MethodHead || resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusNotModified {
		w.WriteHeader(resp.StatusCode)
		return
	}

	if ce == "" && strings.Contains(ct, "text/event-stream") {
		w.Header().Del("Content-Length")
		w.WriteHeader(resp.StatusCode)
		if err := g.forwardSSE(w, resp.Body, r.Method, r.URL.Path); err != nil {
			if g.metrics != nil {
				g.metrics.SSEErrors.Add(1)
			}
			g.logf("sse forward error: %v", err)
		}
		return
	}

	if ce == "" && strings.Contains(ct, "application/json") &&
		resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if resp.ContentLength > g.maxJSONBytes {
			if g.metrics != nil {
				g.metrics.JSONOversize.Add(1)
			}
			g.logf("%s %s: JSON response %d bytes exceeds max_json_bytes=%d, pass-through",
				r.Method, r.URL.Path, resp.ContentLength, g.maxJSONBytes)
			w.WriteHeader(resp.StatusCode)
			if _, err := io.Copy(w, resp.Body); err != nil {
				g.logf("response copy error: %v", err)
			}
			return
		}
		head, err := io.ReadAll(io.LimitReader(resp.Body, g.maxJSONBytes+1))
		if err != nil {
			g.logf("upstream read error: %v", err)
			w.Header().Del("Content-Length")
			if g.metrics != nil {
				g.metrics.UpstreamErrors.Add(1)
			}
			http.Error(w, "upstream read error", http.StatusBadGateway)
			return
		}
		if int64(len(head)) > g.maxJSONBytes {
			if g.metrics != nil {
				g.metrics.JSONOversize.Add(1)
			}
			g.logf("%s %s: JSON response exceeds max_json_bytes=%d, pass-through",
				r.Method, r.URL.Path, g.maxJSONBytes)
			w.Header().Del("Content-Length")
			w.WriteHeader(resp.StatusCode)
			if _, err := w.Write(head); err != nil {
				g.logf("response write error: %v", err)
				return
			}
			if _, err := io.Copy(w, resp.Body); err != nil {
				g.logf("response copy error: %v", err)
			}
			return
		}
		cleaned, removed, routed, anomalies, err := openai.SanitizeJSONBodyReport(head, g.cfg)
		if err != nil {
			if g.metrics != nil {
				g.metrics.JSONParseErrors.Add(1)
			}
			g.logf("json sanitize error: %v", err)
			cleaned = head
		}
		g.recordReport(r.Method, r.URL.Path, false, removed, routed, anomalies)
		out := cleaned
		if g.dryRun {
			out = head
		}
		if !bytes.Equal(out, head) {
			w.Header().Del("Content-Length")
		}
		w.WriteHeader(resp.StatusCode)
		if _, err := w.Write(out); err != nil {
			g.logf("response write error: %v", err)
		}
		return
	}

	w.WriteHeader(resp.StatusCode)
	if _, err := io.Copy(w, resp.Body); err != nil {
		g.logf("response copy error: %v", err)
	}
}

func (g *Gateway) recordReport(method, path string, stream bool, removed, routed int, anomalies sanitize.AnomalyReport) {
	if g.metrics != nil {
		g.metrics.RecordReport(removed, routed, anomalies)
	}
	if removed > 0 || routed > 0 || anomalies.Any() ||
		anomalies.SummaryGateStripped > 0 || len(anomalies.RemovedTags) > 0 {
		g.logf("%s %s: cleaned stream=%t removed=%d routed_bytes=%d tags=%s summary_gate=%d summary_gate_overflows=%d dsml_reasoning=%d content_dsml_markers=%d reasoning_visible_tail=%t",
			method, path, stream, removed, routed, sanitize.FormatTagHits(anomalies.RemovedTags),
			anomalies.SummaryGateStripped, anomalies.SummaryGateOverflows,
			anomalies.ReasoningDSMLRemoved, anomalies.ContentDSMLMarkers, anomalies.ReasoningVisibleTail)
	}
}

func writeDataEvent(w http.ResponseWriter, payload []byte, rc *http.ResponseController) error {
	ev := &sse.Event{HasData: true, Data: string(payload)}
	if err := sse.WriteEvent(w, ev); err != nil {
		return err
	}
	if rc != nil {
		_ = rc.Flush()
	}
	return nil
}

func (g *Gateway) forwardSSE(w http.ResponseWriter, body io.Reader, method, path string) error {
	rc := http.NewResponseController(w)
	if g.metrics != nil {
		g.metrics.ActiveStreams.Add(1)
		defer g.metrics.ActiveStreams.Add(-1)
	}
	ss := openai.NewStreamSanitizer(g.cfg)
	reader := sse.NewReader(body, g.sseLimits)
	for {
		ev, err := reader.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return err
		}
		isDone := ev.HasData && strings.TrimSpace(ev.Data) == "[DONE]"
		if isDone && !g.dryRun {
			if extra := ss.FlushAll(); len(extra) > 0 {
				if err := writeDataEvent(w, extra, rc); err != nil {
					return err
				}
			}
		}
		if ev.HasData {
			payload := strings.TrimSpace(ev.Data)
			if payload != "" && payload != "[DONE]" {
				cleaned, err := ss.SanitizeChunk([]byte(payload))
				if err != nil {
					g.logf("sse chunk sanitize error: %v", err)
				} else if !g.dryRun {
					ev.Data = string(cleaned)
				}
			}
		}
		if err := sse.WriteEvent(w, ev); err != nil {
			return err
		}
		if err := rc.Flush(); err != nil {
			// ResponseController returns an error if the writer isn't flushable;
			// keep streaming without treating it as a fatal transport error.
			if _, ok := w.(http.Flusher); !ok {
				g.logf("sse flush unsupported: %v", err)
			}
		}
	}
	if !g.dryRun {
		if extra := ss.FlushAll(); len(extra) > 0 {
			if err := writeDataEvent(w, extra, rc); err != nil {
				return err
			}
		}
	}
	removed, routed := ss.Stats()
	g.recordReport(method, path, true, removed, routed, ss.Anomalies())
	return nil
}
