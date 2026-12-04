package client

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type incrementReader struct{ next byte }

func (r *incrementReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = r.next
		r.next++
	}
	return len(p), nil
}

func fixedRand(fill byte) io.Reader {
	return &incrementReader{next: fill}
}

func newTestClient(t *testing.T, handler http.Handler) (*Client, *httptest.Server) {
	t.Helper()
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	c, err := New(Options{
		BaseURL:    ts.URL,
		Token:      "test-super-secret-token",
		Timeout:    2 * time.Second,
		HTTPClient: ts.Client(),
		Rand:       fixedRand(0xab),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c, ts
}

func TestEnqueueSendsAuthIdempotencyAndOnBehalfOf(t *testing.T) {
	type recorded struct {
		auth, idem, contentType string
		body                    map[string]any
	}
	var got recorded
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.auth = r.Header.Get("Authorization")
		got.idem = r.Header.Get("Idempotency-Key")
		got.contentType = r.Header.Get("Content-Type")
		_ = json.NewDecoder(r.Body).Decode(&got.body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"entry":{"id":"e_1","track":{"source":"fake","source_id":"a","title":"T","artist":"A","duration_sec":180,"url":"fake://track/a","capabilities":{"background_playback":true}},"requested_by":"u_agent","on_behalf_of":"u_human","queued_at":"2026-12-02T15:00:00Z"},"playback":{"entry_id":"e_1","entry":null,"status":"playing","position_sec":0},"revision":3}`)
	}))

	res, err := c.Enqueue(context.Background(), "r_room", EnqueueRequest{
		URL:        "fake://track/a",
		OnBehalfOf: "u_human",
	})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if got.auth != "Bearer test-super-secret-token" {
		t.Fatalf("Authorization = %q", got.auth)
	}
	if !strings.HasPrefix(got.idem, "mcp-") || len(got.idem) < 20 {
		t.Fatalf("Idempotency-Key = %q", got.idem)
	}
	if got.contentType != "application/json" {
		t.Fatalf("Content-Type = %q", got.contentType)
	}
	if got.body["url"] != "fake://track/a" {
		t.Fatalf("body url = %v", got.body["url"])
	}
	if got.body["on_behalf_of"] != "u_human" {
		t.Fatalf("body on_behalf_of = %v", got.body["on_behalf_of"])
	}
	if res.Entry == nil || res.Entry.ID != "e_1" || res.Entry.OnBehalfOf != "u_human" {
		t.Fatalf("entry = %+v", res.Entry)
	}
}

func TestIdempotencyKeysAreUniquePerRequest(t *testing.T) {
	var mu sync.Mutex
	var keys []string
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		keys = append(keys, r.Header.Get("Idempotency-Key"))
		mu.Unlock()
		_, _ = io.WriteString(w, `{"retracted":"e_1"}`)
	}))
	for i := 0; i < 2; i++ {
		if err := c.Retract(context.Background(), "r_room", "e_1"); err != nil {
			t.Fatalf("Retract: %v", err)
		}
	}
	if len(keys) != 2 || keys[0] == keys[1] {
		t.Fatalf("keys = %v, want two distinct keys", keys)
	}
}

func TestReadRequestsHaveNoIdempotencyKey(t *testing.T) {
	var idem string
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		idem = r.Header.Get("Idempotency-Key")
		_, _ = io.WriteString(w, `{"rooms":[]}`)
	}))
	if _, err := c.ListRooms(context.Background()); err != nil {
		t.Fatalf("ListRooms: %v", err)
	}
	if idem != "" {
		t.Fatalf("GET sent Idempotency-Key %q", idem)
	}
}

func TestAPIErrorParsing(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = io.WriteString(w, `{"error":{"code":"queue_limit_exceeded","message":"点歌数量达到上限","details":{"limit":2}}}`)
	}))
	_, err := c.Enqueue(context.Background(), "r_room", EnqueueRequest{URL: "fake://track/a"})
	if err == nil {
		t.Fatal("Enqueue succeeded, want error")
	}
	ae, ok := AsAPIError(err)
	if !ok {
		t.Fatalf("error type = %T, want *APIError", err)
	}
	if ae.Status != http.StatusUnprocessableEntity || ae.Code != "queue_limit_exceeded" {
		t.Fatalf("APIError = %+v", ae)
	}
	if limit, ok := ae.DetailInt("limit"); !ok || limit != 2 {
		t.Fatalf("limit = %d, %v", limit, ok)
	}
	if !strings.Contains(err.Error(), "queue_limit_exceeded") {
		t.Fatalf("Error() = %q", err.Error())
	}
}

func TestDuplicateTrackDetail(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"error":{"code":"duplicate_track","message":"已在队列","details":{"existing_entry":{"id":"e_existing"}}}}`)
	}))
	_, err := c.Enqueue(context.Background(), "r_room", EnqueueRequest{URL: "fake://track/a"})
	ae, ok := AsAPIError(err)
	if !ok {
		t.Fatalf("want APIError, got %T", err)
	}
	if got := ae.ExistingEntryID(); got != "e_existing" {
		t.Fatalf("ExistingEntryID = %q", got)
	}
}

func TestNonJSONErrorBecomesHTTPError(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, "upstream boom")
	}))
	_, err := c.Me(context.Background())
	ae, ok := AsAPIError(err)
	if !ok || ae.Code != "http_error" || ae.Status != http.StatusBadGateway {
		t.Fatalf("error = %#v", err)
	}
	if !strings.Contains(ae.Message, "upstream boom") {
		t.Fatalf("message = %q", ae.Message)
	}
}

func TestTransportErrorDoesNotLeakToken(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := ts.URL
	ts.Close() // 端口关闭，连接失败
	c, err := New(Options{BaseURL: url, Token: "test-do-not-leak-me", Timeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	_, err = c.Me(context.Background())
	if err == nil {
		t.Fatal("Me succeeded against closed server")
	}
	if strings.Contains(err.Error(), "test-do-not-leak-me") {
		t.Fatalf("transport error leaked token: %v", err)
	}
	if !strings.Contains(err.Error(), "请求 GET /v1/me 失败") {
		t.Fatalf("error = %v", err)
	}
}

func TestRedact(t *testing.T) {
	c, err := New(Options{BaseURL: "http://127.0.0.1:1", Token: "test-redact"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	got := c.Redact("token=test-redact in a message")
	if strings.Contains(got, "test-redact") {
		t.Fatalf("Redact left token: %q", got)
	}
	if !strings.Contains(got, "mgt_[REDACTED]") {
		t.Fatalf("Redact = %q", got)
	}
}

func TestSearchQueryParams(t *testing.T) {
	var gotQuery string
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		_, _ = io.WriteString(w, `{"tracks":[{"source":"fake","source_id":"s1","title":"x","artist":"y","duration_sec":null,"url":"fake://track/s1","capabilities":{"background_playback":true}}]}`)
	}))
	tracks, err := c.SearchTracks(context.Background(), "fake", "hello world", 3)
	if err != nil {
		t.Fatalf("SearchTracks: %v", err)
	}
	if len(tracks) != 1 || tracks[0].SourceID != "s1" {
		t.Fatalf("tracks = %+v", tracks)
	}
	if !strings.Contains(gotQuery, "source=fake") || !strings.Contains(gotQuery, "limit=3") {
		t.Fatalf("query = %q", gotQuery)
	}
}
