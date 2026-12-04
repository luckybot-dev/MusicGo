package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"testing"
	"time"
)

func httpNewRequest(method, url string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

func httpDefaultClient() *http.Client { return &http.Client{Timeout: 10 * time.Second} }

func readAllString(r io.Reader) string {
	b, _ := io.ReadAll(r)
	return string(b)
}

// doWithKey 带 Idempotency-Key 发请求。
func (c *testClient) doWithKey(method, path string, body any, key string) (int, map[string]any, string) {
	c.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		json.NewEncoder(&buf).Encode(body)
	}
	req, err := http.NewRequest(method, c.base()+"/v1"+path, &buf)
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	resp, err := httpDefaultClient().Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw := readAllString(resp.Body)
	var out map[string]any
	json.Unmarshal([]byte(raw), &out)
	return resp.StatusCode, out, raw
}

// sameJSON 比较 JSON 语义相等。
func sameJSON(a, b map[string]any) bool {
	ab, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	return bytes.Equal(ab, bb)
}

func newTestLogger(t *testing.T) *slog.Logger {
	if testing.Verbose() {
		return slog.New(slog.NewJSONHandler(&testWriter{t: t}, nil))
	}
	return slog.New(slog.NewJSONHandler(io.Discard, nil))
}

type testWriter struct{ t *testing.T }

func (w *testWriter) Write(p []byte) (int, error) {
	w.t.Log(string(p))
	return len(p), nil
}

var _ = context.Background

func osWriteFile(path, content string) {
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		panic(err)
	}
}

func httpGetBody(url string) string {
	resp, err := http.Get(url)
	if err != nil {
		return "ERR:" + err.Error()
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

func httpGetStatus(url string) int {
	resp, err := http.Get(url)
	if err != nil {
		return 0
	}
	resp.Body.Close()
	return resp.StatusCode
}

func httpNewMux() *http.ServeMux { return http.NewServeMux() }

// newStaticForTest 直接使用生产实现（internal/api/static.go）。
func newStaticForTest(dir string) *StaticHandler {
	return NewStaticHandler(dir, slog.New(slog.NewJSONHandler(io.Discard, nil)))
}
