package proxy

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/daiaji/llm-cleanproxy/internal/obs"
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

func newTestGatewayWithOptions(t *testing.T, upstream, apiKey string, opts Options) (*Gateway, *httptest.Server) {
	t.Helper()
	u, err := url.Parse(upstream)
	if err != nil {
		t.Fatal(err)
	}
	g, err := New(u, apiKey, defaultTestConfig(t), opts)
	if err != nil {
		t.Fatal(err)
	}
	tr := &http.Transport{}
	g.client = &http.Client{Transport: tr}
	g.transport = tr
	return g, httptest.NewServer(g)
}

func newTestGateway(t *testing.T, upstream string) *httptest.Server {
	t.Helper()
	_, srv := newTestGatewayWithOptions(t, upstream, "", Options{Metrics: &obs.Metrics{}, Logger: nil})
	return srv
}

func newTestGatewayWithKey(t *testing.T, upstream, apiKey string) *httptest.Server {
	t.Helper()
	_, srv := newTestGatewayWithOptions(t, upstream, apiKey, Options{Metrics: &obs.Metrics{}})
	return srv
}

func TestGatewayAPIKeyFallback(t *testing.T) {
	var gotAuth string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[]}`)
	}))
	defer upstream.Close()
	gw := newTestGatewayWithKey(t, upstream.URL, "sk-config")
	defer gw.Close()
	resp, err := http.Post(gw.URL+"/v1/models", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if gotAuth != "Bearer sk-config" {
		t.Fatalf("fallback auth = %q, want Bearer sk-config", gotAuth)
	}
	req, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/models", nil)
	req.Header.Set("Authorization", "Bearer client-key")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if gotAuth != "Bearer client-key" {
		t.Fatalf("client auth = %q, want Bearer client-key", gotAuth)
	}
	if got := bearerToken("Bearer sk-x"); got != "Bearer sk-x" {
		t.Fatalf("bearerToken prefixed = %q", got)
	}
	if got := bearerToken("sk-x"); got != "Bearer sk-x" {
		t.Fatalf("bearerToken = %q", got)
	}
}

func TestGatewayNonStreamJSON(t *testing.T) {
	var gotPath, gotQuery, gotAuth string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery, gotAuth = r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"</thinking>ok<thinking>x</thinking>","reasoning_content":"<summary>\nThe pipeline"}}]}`)
	}))
	defer upstream.Close()
	gw := newTestGateway(t, upstream.URL)
	defer gw.Close()
	req, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions?foo=bar", strings.NewReader(`{"model":"m","stream":false}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer test-key")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body=%s", resp.StatusCode, body)
	}
	if gotPath != "/v1/chat/completions" || gotQuery != "foo=bar" || gotAuth != "Bearer test-key" {
		t.Fatalf("forwarded path=%q query=%q auth=%q", gotPath, gotQuery, gotAuth)
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	if out.Choices[0].Message.Content != "okx" || out.Choices[0].Message.ReasoningContent != "The pipeline" {
		t.Fatalf("cleaned = %+v", out.Choices[0].Message)
	}
}

func TestGatewayUpstreamBaseWithV1(t *testing.T) {
	var gotPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[]}`)
	}))
	defer upstream.Close()
	gw := newTestGateway(t, upstream.URL+"/v1")
	defer gw.Close()
	resp, err := http.Post(gw.URL+"/v1/models", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if gotPath != "/v1/models" {
		t.Fatalf("upstream path = %q, want /v1/models", gotPath)
	}
}

func TestGatewayCompressedJSONPassThrough(t *testing.T) {
	want := []byte("opaque-brotli-payload")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "br")
		_, _ = w.Write(want)
	}))
	defer upstream.Close()
	gw := newTestGateway(t, upstream.URL)
	defer gw.Close()
	resp, err := http.Post(gw.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, _ := io.ReadAll(resp.Body)
	if !bytes.Equal(got, want) {
		t.Fatalf("compressed payload changed: %q", got)
	}
}

func TestConnectionHeaderFiltering(t *testing.T) {
	src := http.Header{
		"Connection": {"X-Custom, keep-alive"},
		"X-Custom":   {"drop me"},
		"X-Keep":     {"keep me"},
	}
	dst := http.Header{}
	copyRequestHeaders(dst, src)
	if dst.Get("X-Custom") != "" || dst.Get("X-Keep") != "keep me" || dst.Get("Connection") != "" {
		t.Fatalf("filtered headers = %v", dst)
	}
	respSrc := http.Header{
		"Connection": {"X-Hop"},
		"X-Hop":      {"drop"},
		"X-Keep":     {"keep"},
		"Trailer":    {"X-Trailer"},
	}
	respDst := http.Header{}
	copyResponseHeaders(respDst, respSrc)
	if respDst.Get("X-Hop") != "" || respDst.Get("Trailer") != "" || respDst.Get("X-Keep") != "keep" {
		t.Fatalf("filtered response headers = %v", respDst)
	}
}

func TestGatewayUpstreamErrorReturns502(t *testing.T) {
	_, gw := newTestGatewayWithOptions(t, "http://127.0.0.1:1", "", Options{Metrics: &obs.Metrics{}})
	defer gw.Close()
	resp, err := http.Get(gw.URL + "/v1/chat/completions")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status=%d, want 502", resp.StatusCode)
	}
}

func readSSEEvents(t *testing.T, r io.Reader) []string {
	t.Helper()
	var events []string
	var cur []string
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if len(cur) > 0 {
				events = append(events, strings.Join(cur, "\n"))
				cur = nil
			}
			continue
		}
		cur = append(cur, line)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if len(cur) > 0 {
		events = append(events, strings.Join(cur, "\n"))
	}
	return events
}

func collectSSEStream(t *testing.T, events []string) (reason, content string, sawDone bool) {
	t.Helper()
	var rb, cb strings.Builder
	for _, ev := range events {
		var dataLines []string
		for _, line := range strings.Split(ev, "\n") {
			if strings.HasPrefix(line, "data: ") {
				dataLines = append(dataLines, strings.TrimPrefix(line, "data: "))
			}
		}
		if len(dataLines) == 0 {
			continue
		}
		payload := strings.Join(dataLines, "\n")
		if payload == "[DONE]" {
			sawDone = true
			continue
		}
		var ch struct {
			Choices []struct {
				Delta struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(payload), &ch); err != nil {
			t.Fatalf("bad SSE json %q: %v", payload, err)
		}
		for _, c := range ch.Choices {
			rb.WriteString(c.Delta.ReasoningContent)
			cb.WriteString(c.Delta.Content)
		}
	}
	return rb.String(), cb.String(), sawDone
}

func TestGatewaySSEStream(t *testing.T) {
	chunks := []string{
		`{"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"reasoning_content":"<summary>\nThe "}}]}`,
		`{"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"reasoning_content":"pipeline"}}]}`,
		`{"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":"<thi"}}]}`,
		`{"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":"nking>rea</thinking>"}}]}`,
		`{"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":"</think"}}]}`,
		`{"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":">ans"}}]}`,
		`{"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
	}
	var gotAuth string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		for _, c := range chunks {
			io.WriteString(w, "data: "+c+"\n\n")
			if fl != nil {
				fl.Flush()
			}
		}
		io.WriteString(w, "data: [DONE]\n\n")
		if fl != nil {
			fl.Flush()
		}
	}))
	defer upstream.Close()
	gw := newTestGateway(t, upstream.URL)
	defer gw.Close()
	req, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{"model":"m","stream":true}`))
	req.Header.Set("Authorization", "Bearer test-key")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if gotAuth != "Bearer test-key" {
		t.Fatalf("auth not forwarded: %q", gotAuth)
	}
	for _, tag := range []string{"<thinking>", "</thinking>", "<think>", "</think>", "<summary>"} {
		if strings.Contains(string(raw), tag) {
			t.Fatalf("%s leaked in SSE: %s", tag, raw)
		}
	}
	reason, content, sawDone := collectSSEStream(t, readSSEEvents(t, strings.NewReader(string(raw))))
	if !sawDone {
		t.Fatal("missing [DONE]")
	}
	if reason != "The pipeline" || content != "reaans" {
		t.Fatalf("reason=%q content=%q, want The pipeline / reaans", reason, content)
	}
}

func TestGatewaySSEFlushesTrailingPartialPrefix(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":"ok<thin"}}]}`+"\n\n")
		io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	gw := newTestGateway(t, upstream.URL)
	defer gw.Close()
	resp, err := http.Post(gw.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"stream":true}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	events := readSSEEvents(t, strings.NewReader(string(raw)))
	_, content, sawDone := collectSSEStream(t, events)
	if !sawDone || content != "ok<thin" {
		t.Fatalf("content=%q sawDone=%v events=%v", content, sawDone, events)
	}
}

func TestGatewaySSEPreservesEventsAndMultiLineData(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, ": comment\nid: 1\nevent: message\ndata: {\"choices\":[\n")
		io.WriteString(w, "data: {\"index\":0,\"delta\":{\"content\":\"ok\"}}]}\n\n")
		io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	gw := newTestGateway(t, upstream.URL)
	defer gw.Close()
	resp, err := http.Get(gw.URL + "/v1/chat/completions")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(raw), ": comment\n") || !strings.Contains(string(raw), "event: message\n") || !strings.Contains(string(raw), "id: 1\n") {
		t.Fatalf("non-data fields lost: %q", raw)
	}
	events := readSSEEvents(t, strings.NewReader(string(raw)))
	_, content, sawDone := collectSSEStream(t, events)
	if content != "ok" || !sawDone {
		t.Fatalf("content=%q sawDone=%v raw=%q", content, sawDone, raw)
	}
}

func TestGatewayPassThroughAndBoundaries(t *testing.T) {
	t.Run("text_plain_keeps_content_length", func(t *testing.T) {
		h := make(http.Header)
		h.Set("Content-Length", "5")
		dst := make(http.Header)
		copyResponseHeaders(dst, h)
		if dst.Get("Content-Length") != "5" {
			t.Fatalf("copyResponseHeaders dropped Content-Length: %v", dst)
		}
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			w.Header().Set("Content-Length", "5")
			io.WriteString(w, "hello")
		}))
		defer upstream.Close()
		gw := newTestGateway(t, upstream.URL)
		defer gw.Close()
		resp, err := http.Get(gw.URL + "/v1/test")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if string(raw) != "hello" || resp.ContentLength != 5 {
			t.Fatalf("body=%q contentLength=%d", raw, resp.ContentLength)
		}
	})
	t.Run("5xx_json_passthrough", func(t *testing.T) {
		errorBody := `{"error":"<think>keep</think>"}`
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Length", strconv.Itoa(len(errorBody)))
			w.WriteHeader(http.StatusInternalServerError)
			io.WriteString(w, errorBody)
		}))
		defer upstream.Close()
		gw := newTestGateway(t, upstream.URL)
		defer gw.Close()
		resp, err := http.Get(gw.URL + "/v1/chat/completions")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 500 || string(raw) != errorBody {
			t.Fatalf("status=%d body=%q", resp.StatusCode, raw)
		}
	})
	t.Run("max_json_bytes_passthrough", func(t *testing.T) {
		bigBody := `{"choices":[{"message":{"content":"<think>long</think> ` + strings.Repeat("x", 64) + `"}}]}`
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Length", strconv.Itoa(len(bigBody)))
			io.WriteString(w, bigBody)
		}))
		defer upstream.Close()
		_, gw := newTestGatewayWithOptions(t, upstream.URL, "", Options{MaxJSONBytes: 8, Metrics: &obs.Metrics{}})
		defer gw.Close()
		resp, err := http.Get(gw.URL + "/v1/chat/completions")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if string(raw) != bigBody || resp.ContentLength != int64(len(bigBody)) {
			t.Fatalf("oversized JSON changed: body=%q len=%d", raw, resp.ContentLength)
		}
	})
	t.Run("v1_path_not_doubled", func(t *testing.T) {
		gotPath := ""
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"ok":true}`)
		}))
		defer upstream.Close()
		gw := newTestGateway(t, upstream.URL+"/v1")
		defer gw.Close()
		resp, err := http.Get(gw.URL + "/v1")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if gotPath != "/v1" {
			t.Fatalf("upstream path=%q, want /v1", gotPath)
		}
	})
}

func TestGatewaySpecialHTTPResponses(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/head":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Head", "yes")
			w.WriteHeader(http.StatusOK)
		case "/204":
			w.WriteHeader(http.StatusNoContent)
		case "/304":
			w.Header().Set("ETag", `"x"`)
			w.WriteHeader(http.StatusNotModified)
		default:
			io.WriteString(w, "ok")
		}
	}))
	defer upstream.Close()
	gw := newTestGateway(t, upstream.URL)
	defer gw.Close()
	resp, err := http.Head(gw.URL + "/head")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("X-Head") != "yes" {
		t.Fatalf("HEAD status=%d headers=%v", resp.StatusCode, resp.Header)
	}
	resp, err = http.Get(gw.URL + "/204")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 204 || len(body) != 0 {
		t.Fatalf("204 status=%d body=%q", resp.StatusCode, body)
	}
	resp, err = http.Get(gw.URL + "/304")
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 304 || len(body) != 0 || resp.Header.Get("ETag") != `"x"` {
		t.Fatalf("304 status=%d body=%q etag=%q", resp.StatusCode, body, resp.Header.Get("ETag"))
	}
}

func TestGatewayHealthzMetricsDryRunAndBodyLimit(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/echo" {
			raw, _ := io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(raw)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"content":"</thinking>ok"}}]}`)
	}))
	defer upstream.Close()
	metrics := &obs.Metrics{}
	g, gw := newTestGatewayWithOptions(t, upstream.URL, "", Options{Metrics: metrics, DryRun: true, MaxRequestBodyBytes: 4})
	defer gw.Close()
	defer g.Close()
	resp, err := http.Get(gw.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "ok\n" {
		t.Fatalf("healthz=%q", body)
	}
	resp, err = http.Get(gw.URL + "/chat")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(raw), "</thinking>") {
		t.Fatalf("dry-run modified body: %q", raw)
	}
	resp, err = http.Get(gw.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	var snap obs.Snapshot
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if snap.Sanitized == 0 || snap.RemovedTags == 0 {
		t.Fatalf("metrics=%+v", snap)
	}
	// Body over limit should be rejected with 413, not forwarded.
	req, _ := http.NewRequest(http.MethodPost, gw.URL+"/echo", strings.NewReader("12345"))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge && resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("oversized request status=%d", resp.StatusCode)
	}
}

func TestGatewaySSEEventLimit(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: "+strings.Repeat("x", 200)+"\n\n")
	}))
	defer upstream.Close()
	_, gw := newTestGatewayWithOptions(t, upstream.URL, "", Options{
		Metrics: &obs.Metrics{}, MaxSSELineBytes: 32, MaxSSEEventBytes: 64,
	})
	defer gw.Close()
	resp, err := http.Get(gw.URL + "/chat")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.Contains(string(raw), "xxxxxxxx") {
		t.Fatalf("oversized SSE line was forwarded: %q", raw)
	}
}

func TestTargetURLWithRawPath(t *testing.T) {
	u, _ := url.Parse("https://up.test/v1/")
	g := &Gateway{upstream: u}
	if got := g.targetURLWithRawPath("/v1/a b", "/v1/a%20b", "x=1"); got != "https://up.test/v1/a%20b?x=1" {
		t.Fatalf("target=%q", got)
	}
	if got := g.targetURL("/v1", ""); got != "https://up.test/v1" {
		t.Fatalf("target v1=%q", got)
	}
}

var _ = time.Second
