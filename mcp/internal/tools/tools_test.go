package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/luckybot-dev/MusicGo/mcp/internal/client"
)

const testToken = "test-token-secret-do-not-log"

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeAPIError(w http.ResponseWriter, status int, code, message string, details map[string]any) {
	body := map[string]any{"error": map[string]any{"code": code, "message": message}}
	if details != nil {
		body["error"].(map[string]any)["details"] = details
	}
	writeJSON(w, status, body)
}

func fixtureSnapshot() client.Snapshot {
	queuedAt := time.Date(2026, 12, 2, 15, 0, 0, 0, time.UTC)
	return client.Snapshot{
		ID:       "r_room",
		Name:     "周五音乐房",
		Revision: 7,
		Settings: client.Settings{
			VoteRatio: 0.5, MaxPendingHuman: 5, MaxPendingAgent: 2,
			OrderMode: "fair", AutoAdvanceGraceSeconds: 3,
		},
		Members: []client.Member{
			{UserID: "u_agent", Name: "点歌机器人", Kind: "agent", Role: "member"},
			{UserID: "u_owner", Name: "房主", Kind: "human", Role: "owner"},
		},
		Queue: []*client.Entry{
			{
				ID: "e_queue", Track: client.Track{
					Source: "fake", SourceID: "q1", Title: "待播歌", Artist: "歌手",
					DurationSec: ptr(180.0), URL: "fake://track/q1", Capabilities: client.Capabilities{BackgroundPlayback: true},
				},
				RequestedBy: "u_agent", OnBehalfOf: "u_owner", QueuedAt: queuedAt,
			},
			{
				ID: "e_other", Track: client.Track{
					Source: "fake", SourceID: "q2", Title: "别人的歌", Artist: "别的歌手",
					URL: "fake://track/q2", Capabilities: client.Capabilities{BackgroundPlayback: true},
				},
				RequestedBy: "u_owner", QueuedAt: queuedAt,
			},
		},
		Playback: client.Playback{Status: "idle"},
		Votes:    client.Votes{Count: 0, Threshold: 1, Voters: []string{}},
		Online:   []string{"u_agent", "u_owner"},
	}
}

func newMux(t *testing.T, configure func(mux *http.ServeMux)) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	configure(mux)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

func connectSession(t *testing.T, baseURL, defaultRoom string) *mcp.ClientSession {
	t.Helper()
	c, err := client.New(client.Options{BaseURL: baseURL, Token: testToken, Timeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}
	srv := NewServer(c, Options{DefaultRoomID: defaultRoom})
	ctx := context.Background()
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	serverSession, err := srv.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })

	mc := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil)
	cs, err := mc.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func callTool(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("CallTool(%s): %v", name, err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String(), res.IsError
}

func decodeOut[T any](t *testing.T, text string) T {
	t.Helper()
	var out T
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("decode output %q: %v", text, err)
	}
	return out
}

func baseHandlers(mux *http.ServeMux, snap client.Snapshot) {
	mux.HandleFunc("GET /v1/me", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"id": "u_agent", "kind": "agent", "name": "点歌机器人", "identities": []any{}})
	})
	mux.HandleFunc("GET /v1/rooms/r_room", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"room": snap})
	})
}

func TestRegistersExactlyTheFocusedTools(t *testing.T) {
	ts := newMux(t, func(mux *http.ServeMux) {})
	cs := connectSession(t, ts.URL, "")
	want := []string{
		"list_rooms", "get_now_playing", "get_queue", "search_tracks", "enqueue_track",
		"retract_track", "vote_skip", "skip_track", "pause_playback", "resume_playback",
		"edit_queue",
	}
	got := map[string]bool{}
	for tool, err := range cs.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatalf("list tools: %v", err)
		}
		got[tool.Name] = true
	}
	if len(got) != len(want) {
		t.Fatalf("got %d tools %v, want %d", len(got), got, len(want))
	}
	for _, name := range want {
		if !got[name] {
			t.Fatalf("missing tool %q; got %v", name, got)
		}
	}
}

func TestMissingRoomIDGuidance(t *testing.T) {
	rooms := []map[string]any{{"id": "r_room"}, {"id": "r_other"}}
	ts := newMux(t, func(mux *http.ServeMux) {
		baseHandlers(mux, fixtureSnapshot())
		mux.HandleFunc("GET /v1/rooms", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{"rooms": rooms})
		})
	})
	cs := connectSession(t, ts.URL, "") // 没有默认房间，在两个房间里
	text, isErr := callTool(t, cs, "get_now_playing", map[string]any{})
	if !isErr {
		t.Fatalf("expected error, got %q", text)
	}
	for _, fragment := range []string{"[invalid_request]", "list_rooms", "MUSICGO_ROOM_ID"} {
		if !strings.Contains(text, fragment) {
			t.Fatalf("error %q missing %q", text, fragment)
		}
	}
}

// 没有默认房间：只在一个房间里就用它，一个都没有则说明怎么加入。
func TestOnlyRoomIsTheDefault(t *testing.T) {
	rooms := []map[string]any{{"id": "r_room"}}
	ts := newMux(t, func(mux *http.ServeMux) {
		baseHandlers(mux, fixtureSnapshot())
		mux.HandleFunc("GET /v1/rooms", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{"rooms": rooms})
		})
	})
	cs := connectSession(t, ts.URL, "")
	if text, isErr := callTool(t, cs, "get_now_playing", nil); isErr || !strings.Contains(text, "r_room") {
		t.Fatalf("应使用唯一的房间: %s", text)
	}
	rooms = nil
	if text, isErr := callTool(t, cs, "get_now_playing", nil); !isErr || !strings.Contains(text, "邀请码") {
		t.Fatalf("应说明怎么加入房间: %s", text)
	}
}

func TestMissingEntryIDGuidance(t *testing.T) {
	ts := newMux(t, func(mux *http.ServeMux) {})
	cs := connectSession(t, ts.URL, "r_room")
	cases := map[string]string{
		"retract_track": "get_queue",
		"vote_skip":     "get_now_playing",
		"skip_track":    "get_now_playing",
	}
	for tool, want := range cases {
		text, isErr := callTool(t, cs, tool, map[string]any{})
		if !isErr {
			t.Fatalf("%s: expected error", tool)
		}
		if !strings.Contains(text, "[invalid_request]") || !strings.Contains(text, want) || !strings.Contains(text, "entry_id") {
			t.Fatalf("%s error = %q, want [invalid_request] + entry_id + %q", tool, text, want)
		}
	}
}

func TestEnqueueInputValidation(t *testing.T) {
	ts := newMux(t, func(mux *http.ServeMux) {})
	cs := connectSession(t, ts.URL, "r_room")
	text, isErr := callTool(t, cs, "enqueue_track", map[string]any{})
	if !isErr || !strings.Contains(text, "search_tracks") {
		t.Fatalf("empty enqueue error = %q, isErr=%v", text, isErr)
	}
	text, isErr = callTool(t, cs, "enqueue_track", map[string]any{
		"url": "fake://track/a", "source": "fake", "track_id": "a",
	})
	if !isErr || !strings.Contains(text, "二选一") {
		t.Fatalf("both-input enqueue error = %q, isErr=%v", text, isErr)
	}
}

func TestGetNowPlayingIdle(t *testing.T) {
	snap := fixtureSnapshot()
	snap.Queue = nil
	ts := newMux(t, func(mux *http.ServeMux) { baseHandlers(mux, snap) })
	cs := connectSession(t, ts.URL, "")
	text, isErr := callTool(t, cs, "get_now_playing", map[string]any{"room_id": "r_room"})
	if isErr {
		t.Fatalf("get_now_playing error: %s", text)
	}
	out := decodeOut[nowPlayingOut](t, text)
	if out.Room.RoomID != "r_room" || out.Room.Name != "周五音乐房" {
		t.Fatalf("room = %+v", out.Room)
	}
	if out.Me.Role != "member" || out.Me.Kind != "agent" {
		t.Fatalf("me = %+v", out.Me)
	}
	if out.Me.PendingLimit == nil || *out.Me.PendingLimit != 2 {
		t.Fatalf("pending limit = %v, want 2", out.Me.PendingLimit)
	}
	if out.Playback.Status != "idle" {
		t.Fatalf("playback = %+v", out.Playback)
	}
	if !strings.Contains(out.Notice, "idle") {
		t.Fatalf("notice = %q", out.Notice)
	}
	if out.Room.OnlineHumans != 1 {
		t.Fatalf("online humans = %d, want 1", out.Room.OnlineHumans)
	}
}

func TestGetQueueMarksMineAndOnBehalf(t *testing.T) {
	snap := fixtureSnapshot()
	ts := newMux(t, func(mux *http.ServeMux) {
		baseHandlers(mux, snap)
		mux.HandleFunc("GET /v1/rooms/r_room/queue", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{"entries": snap.Queue})
		})
	})
	cs := connectSession(t, ts.URL, "")
	text, isErr := callTool(t, cs, "get_queue", map[string]any{"room_id": "r_room"})
	if isErr {
		t.Fatalf("get_queue error: %s", text)
	}
	out := decodeOut[getQueueOut](t, text)
	if len(out.Entries) != 2 || out.Total != 2 {
		t.Fatalf("queue = %+v", out)
	}
	first := out.Entries[0]
	if first.EntryID != "e_queue" || !first.IsMine || first.OnBehalfOf != "u_owner" || first.Position != 1 {
		t.Fatalf("first entry = %+v", first)
	}
	if out.Entries[1].IsMine {
		t.Fatalf("second entry should not be mine: %+v", out.Entries[1])
	}
	if out.MyPending != 1 || out.MyLimit == nil || *out.MyLimit != 2 {
		t.Fatalf("my pending = %d, limit = %v", out.MyPending, out.MyLimit)
	}
}

func TestSearchDefaultsAndClamp(t *testing.T) {
	var calls []string
	ts := newMux(t, func(mux *http.ServeMux) {
		mux.HandleFunc("GET /v1/tracks/search", func(w http.ResponseWriter, r *http.Request) {
			calls = append(calls, r.URL.Query().Get("source")+"|"+r.URL.Query().Get("limit"))
			writeJSON(w, http.StatusOK, map[string]any{"tracks": []any{
				map[string]any{
					"source": "fake", "source_id": "s1", "title": "结果", "artist": "歌手",
					"duration_sec": 120, "url": "fake://track/s1",
					"capabilities": map[string]any{"background_playback": true},
				},
			}})
		})
	})
	cs := connectSession(t, ts.URL, "")
	text, isErr := callTool(t, cs, "search_tracks", map[string]any{"query": "hello"})
	if isErr {
		t.Fatalf("search error: %s", text)
	}
	out := decodeOut[searchOut](t, text)
	if out.Source != "youtube" || out.Count != 1 || out.Tracks[0].SourceID != "s1" {
		t.Fatalf("out = %+v", out)
	}
	if _, isErr := callTool(t, cs, "search_tracks", map[string]any{"query": "x", "limit": 100, "source": "fake"}); isErr {
		t.Fatal("search with limit 100 should clamp, not error")
	}
	if len(calls) != 2 || calls[0] != "youtube|5" || calls[1] != "fake|25" {
		t.Fatalf("calls = %v", calls)
	}
}

func TestForbiddenGuidancePerOperation(t *testing.T) {
	ts := newMux(t, func(mux *http.ServeMux) {
		baseHandlers(mux, fixtureSnapshot())
		mux.HandleFunc("POST /v1/rooms/r_room/playback/pause", func(w http.ResponseWriter, r *http.Request) {
			writeAPIError(w, http.StatusForbidden, "forbidden", "只有 owner/admin 可以暂停", nil)
		})
		mux.HandleFunc("POST /v1/rooms/r_room/playback/resume", func(w http.ResponseWriter, r *http.Request) {
			writeAPIError(w, http.StatusForbidden, "forbidden", "只有 owner/admin 可以继续播放", nil)
		})
		mux.HandleFunc("POST /v1/rooms/r_room/playback/skip", func(w http.ResponseWriter, r *http.Request) {
			writeAPIError(w, http.StatusForbidden, "forbidden", "只有 owner/admin 或点歌人本人可以切这首歌", nil)
		})
		mux.HandleFunc("DELETE /v1/rooms/r_room/queue/e_other", func(w http.ResponseWriter, r *http.Request) {
			writeAPIError(w, http.StatusForbidden, "forbidden", "只能撤回自己点的歌", nil)
		})
	})
	cs := connectSession(t, ts.URL, "r_room")

	cases := []struct {
		tool     string
		args     map[string]any
		fragment string
	}{
		{"pause_playback", map[string]any{}, "owner"},
		{"resume_playback", map[string]any{}, "admin"},
		{"skip_track", map[string]any{"entry_id": "e_1"}, "vote_skip"},
		{"retract_track", map[string]any{"entry_id": "e_other"}, "is_mine=true"},
	}
	for _, tc := range cases {
		text, isErr := callTool(t, cs, tc.tool, tc.args)
		if !isErr {
			t.Fatalf("%s: expected IsError", tc.tool)
		}
		if !strings.Contains(text, "[forbidden]") || !strings.Contains(text, tc.fragment) {
			t.Fatalf("%s = %q, want [forbidden] + %q", tc.tool, text, tc.fragment)
		}
	}
}

func TestQueueLimitGuidance(t *testing.T) {
	ts := newMux(t, func(mux *http.ServeMux) {
		baseHandlers(mux, fixtureSnapshot())
		mux.HandleFunc("POST /v1/rooms/r_room/queue", func(w http.ResponseWriter, r *http.Request) {
			writeAPIError(w, http.StatusUnprocessableEntity, "queue_limit_exceeded", "点歌数量达到上限", map[string]any{"limit": 2})
		})
	})
	cs := connectSession(t, ts.URL, "r_room")
	text, isErr := callTool(t, cs, "enqueue_track", map[string]any{"url": "fake://track/new"})
	if !isErr {
		t.Fatal("expected IsError")
	}
	for _, fragment := range []string{"[queue_limit_exceeded]", "最多 2 首", "retract_track", "get_queue"} {
		if !strings.Contains(text, fragment) {
			t.Fatalf("error %q missing %q", text, fragment)
		}
	}
}

func TestDuplicateTrackGuidance(t *testing.T) {
	ts := newMux(t, func(mux *http.ServeMux) {
		baseHandlers(mux, fixtureSnapshot())
		mux.HandleFunc("POST /v1/rooms/r_room/queue", func(w http.ResponseWriter, r *http.Request) {
			writeAPIError(w, http.StatusConflict, "duplicate_track", "这首歌已在队列中",
				map[string]any{"existing_entry": map[string]any{"id": "e_existing"}})
		})
	})
	cs := connectSession(t, ts.URL, "r_room")
	text, isErr := callTool(t, cs, "enqueue_track", map[string]any{"url": "fake://track/dup"})
	if !isErr {
		t.Fatal("expected IsError")
	}
	for _, fragment := range []string{"[duplicate_track]", "e_existing", "get_queue"} {
		if !strings.Contains(text, fragment) {
			t.Fatalf("error %q missing %q", text, fragment)
		}
	}
}

func TestStaleEntryGuidance(t *testing.T) {
	ts := newMux(t, func(mux *http.ServeMux) {
		baseHandlers(mux, fixtureSnapshot())
		mux.HandleFunc("POST /v1/rooms/r_room/playback/vote-skip", func(w http.ResponseWriter, r *http.Request) {
			writeAPIError(w, http.StatusConflict, "stale_entry", "entry_id 不是当前条目", nil)
		})
	})
	cs := connectSession(t, ts.URL, "r_room")
	text, isErr := callTool(t, cs, "vote_skip", map[string]any{"entry_id": "e_old"})
	if !isErr {
		t.Fatal("expected IsError")
	}
	for _, fragment := range []string{"[stale_entry]", "e_old", "不是当前", "正在播放", "待播", "get_now_playing", "get_queue", "retract_track", "不要复用"} {
		if !strings.Contains(text, fragment) {
			t.Fatalf("error %q missing %q", text, fragment)
		}
	}
	// 条目可能还在待播队列里，文案不得再说“已不是…待播条目”。
	if strings.Contains(text, "已不是当前播放或待播条目") {
		t.Fatalf("stale_entry 文案仍使用误导性旧说法：%q", text)
	}
}

func TestStaleRetractPlayingGuidance(t *testing.T) {
	ts := newMux(t, func(mux *http.ServeMux) {
		baseHandlers(mux, fixtureSnapshot())
		mux.HandleFunc("DELETE /v1/rooms/r_room/queue/e_playing", func(w http.ResponseWriter, r *http.Request) {
			writeAPIError(w, http.StatusConflict, "stale_entry", "该条目正在播放，不能撤回，请用切歌", nil)
		})
	})
	cs := connectSession(t, ts.URL, "r_room")
	text, isErr := callTool(t, cs, "retract_track", map[string]any{"entry_id": "e_playing"})
	if !isErr {
		t.Fatal("expected IsError")
	}
	for _, fragment := range []string{"[stale_entry]", "e_playing", "正在播放", "skip_track", "vote_skip", "不要空找"} {
		if !strings.Contains(text, fragment) {
			t.Fatalf("error %q missing %q", text, fragment)
		}
	}
}

func TestRetractNotFoundGuidance(t *testing.T) {
	// 重复撤回（条目已不在队列）时服务端返回 not_found，
	// 文案应先说明可能已撤回、已播完或 ID 有误，而不是只说“房间或条目不存在”。
	ts := newMux(t, func(mux *http.ServeMux) {
		baseHandlers(mux, fixtureSnapshot())
		mux.HandleFunc("DELETE /v1/rooms/r_room/queue/e_dup", func(w http.ResponseWriter, r *http.Request) {
			writeAPIError(w, http.StatusNotFound, "not_found", "条目不存在", nil)
		})
	})
	cs := connectSession(t, ts.URL, "r_room")
	text, isErr := callTool(t, cs, "retract_track", map[string]any{"entry_id": "e_dup"})
	if !isErr {
		t.Fatal("expected IsError")
	}
	for _, fragment := range []string{"[not_found]", "e_dup", "撤回过", "播完", "get_queue", "list_rooms", "不要"} {
		if !strings.Contains(text, fragment) {
			t.Fatalf("error %q missing %q", text, fragment)
		}
	}
	if strings.Contains(text, "房间或条目不存在（服务端说明") {
		t.Fatalf("retract not_found 文案仍使用误导性旧说法：%q", text)
	}
}

func TestReadForbiddenGuidance(t *testing.T) {
	ts := newMux(t, func(mux *http.ServeMux) {
		mux.HandleFunc("GET /v1/me", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{"id": "u_agent", "kind": "agent", "name": "agent"})
		})
		mux.HandleFunc("GET /v1/rooms/r_other", func(w http.ResponseWriter, r *http.Request) {
			writeAPIError(w, http.StatusForbidden, "forbidden", "不是房间成员", nil)
		})
	})
	cs := connectSession(t, ts.URL, "")
	text, isErr := callTool(t, cs, "get_now_playing", map[string]any{"room_id": "r_other"})
	if !isErr {
		t.Fatal("expected IsError")
	}
	for _, fragment := range []string{"[forbidden]", "r_other", "list_rooms", "邀请码"} {
		if !strings.Contains(text, fragment) {
			t.Fatalf("error %q missing %q", text, fragment)
		}
	}
}

func TestPauseInvalidRequestGuidance(t *testing.T) {
	ts := newMux(t, func(mux *http.ServeMux) {
		baseHandlers(mux, fixtureSnapshot())
		mux.HandleFunc("POST /v1/rooms/r_room/playback/pause", func(w http.ResponseWriter, r *http.Request) {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "当前没有正在播放的条目", nil)
		})
	})
	cs := connectSession(t, ts.URL, "r_room")
	text, isErr := callTool(t, cs, "pause_playback", map[string]any{})
	if !isErr {
		t.Fatal("expected IsError")
	}
	for _, fragment := range []string{"[invalid_request]", "idle", "get_now_playing"} {
		if !strings.Contains(text, fragment) {
			t.Fatalf("error %q missing %q", text, fragment)
		}
	}
}

func TestVoteAgentNotCountedNotice(t *testing.T) {
	ts := newMux(t, func(mux *http.ServeMux) {
		baseHandlers(mux, fixtureSnapshot())
		mux.HandleFunc("POST /v1/rooms/r_room/playback/vote-skip", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{
				"counted": false, "count": 0, "threshold": 1, "skipped": false,
				"playback": map[string]any{"entry_id": "e_current", "status": "playing", "position_sec": 12},
				"revision": 8,
			})
		})
	})
	cs := connectSession(t, ts.URL, "r_room")
	text, isErr := callTool(t, cs, "vote_skip", map[string]any{"entry_id": "e_current"})
	if isErr {
		t.Fatalf("vote error: %s", text)
	}
	out := decodeOut[voteOut](t, text)
	if out.Counted || out.Threshold != 1 {
		t.Fatalf("vote out = %+v", out)
	}
	for _, fragment := range []string{"agent", "不计入", "threshold=1", "skip_track"} {
		if !strings.Contains(out.Notice, fragment) {
			t.Fatalf("notice %q missing %q", out.Notice, fragment)
		}
	}
}

func TestEnqueuePlayingNowWithOnBehalfOf(t *testing.T) {
	ts := newMux(t, func(mux *http.ServeMux) {
		baseHandlers(mux, fixtureSnapshot())
		mux.HandleFunc("POST /v1/rooms/r_room/queue", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{
				"entry": map[string]any{
					"id": "e_new", "requested_by": "u_agent", "on_behalf_of": "u_owner",
					"queued_at": "2026-12-02T15:00:00Z",
					"track": map[string]any{
						"source": "fake", "source_id": "new", "title": "新歌", "artist": "歌手",
						"duration_sec": 200, "url": "fake://track/new",
						"capabilities": map[string]any{"background_playback": true},
					},
				},
				"playback": map[string]any{
					"entry_id": "e_new", "status": "playing", "position_sec": 0,
					"revision": 9, "entry": nil,
				},
				"revision": 9,
			})
		})
	})
	cs := connectSession(t, ts.URL, "r_room")
	text, isErr := callTool(t, cs, "enqueue_track", map[string]any{
		"url": "fake://track/new", "on_behalf_of": "u_owner",
	})
	if isErr {
		t.Fatalf("enqueue error: %s", text)
	}
	out := decodeOut[enqueueOut](t, text)
	if out.EntryID != "e_new" || !out.PlayingNow || out.OnBehalfOf != "u_owner" {
		t.Fatalf("out = %+v", out)
	}
	if !strings.Contains(out.Notice, "已开始播放") || !strings.Contains(out.Notice, "u_owner") {
		t.Fatalf("notice = %q", out.Notice)
	}
}

func TestPauseSuccessOutput(t *testing.T) {
	ts := newMux(t, func(mux *http.ServeMux) {
		baseHandlers(mux, fixtureSnapshot())
		mux.HandleFunc("POST /v1/rooms/r_room/playback/pause", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{
				"playback": map[string]any{"entry_id": "e_current", "status": "paused", "position_sec": 42.3},
				"revision": 10,
			})
		})
	})
	cs := connectSession(t, ts.URL, "r_room")
	text, isErr := callTool(t, cs, "pause_playback", map[string]any{})
	if isErr {
		t.Fatalf("pause error: %s", text)
	}
	out := decodeOut[playbackControlOut](t, text)
	if out.Status != "paused" || out.EntryID != "e_current" || out.PositionSec != 42.3 {
		t.Fatalf("out = %+v", out)
	}
}

func TestConnectionFailureGuidance(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := ts.URL
	ts.Close()
	cs := connectSession(t, url, "")
	text, isErr := callTool(t, cs, "list_rooms", nil)
	if !isErr {
		t.Fatal("expected IsError")
	}
	for _, fragment := range []string{"[connection_failed]", url, "MUSICGO_SERVER", "下一步建议"} {
		if !strings.Contains(text, fragment) {
			t.Fatalf("error %q missing %q", text, fragment)
		}
	}
	if strings.Contains(text, testToken) {
		t.Fatalf("error leaked token: %q", text)
	}
}

func TestServerMessageTokenIsRedacted(t *testing.T) {
	ts := newMux(t, func(mux *http.ServeMux) {
		mux.HandleFunc("GET /v1/rooms", func(w http.ResponseWriter, r *http.Request) {
			writeAPIError(w, http.StatusInternalServerError, "internal", fmt.Sprintf("debug: %s", testToken), nil)
		})
	})
	cs := connectSession(t, ts.URL, "")
	text, isErr := callTool(t, cs, "list_rooms", nil)
	if !isErr {
		t.Fatal("expected IsError")
	}
	if strings.Contains(text, testToken) {
		t.Fatalf("error leaked token: %q", text)
	}
	if !strings.Contains(text, "mgt_[REDACTED]") {
		t.Fatalf("error did not redact: %q", text)
	}
}

func TestTimeoutGuidance(t *testing.T) {
	f := errorFormatter{serverURL: "http://127.0.0.1:8870"}
	got := f.format(errorContext{Op: opRead, RoomID: "r_room"}, context.DeadlineExceeded)
	for _, fragment := range []string{"[timeout]", "无法连接服务端", "http://127.0.0.1:8870", "下一步建议"} {
		if !strings.Contains(got, fragment) {
			t.Fatalf("timeout output %q missing %q", got, fragment)
		}
	}
}

func TestAllServerErrorCodesHaveActionableMapping(t *testing.T) {
	codes := []string{
		"invalid_request", "unauthorized", "forbidden", "not_found", "stale_entry",
		"duplicate_track", "already_member", "invite_invalid", "queue_limit_exceeded",
		"not_embeddable", "unsupported_url", "rate_limited", "idempotency_in_progress",
		"source_error", "youtube_api_key_missing", "internal", "http_error",
	}
	f := errorFormatter{serverURL: "http://127.0.0.1:8870"}
	for _, code := range codes {
		got := f.format(errorContext{Op: opEnqueue, RoomID: "r_room"}, &client.APIError{
			Status: 400, Code: code, Message: "服务端说明",
			Details: map[string]any{"limit": 3, "retry_after_seconds": 7, "url": "bad"},
		})
		if !strings.Contains(got, "["+code+"]") {
			t.Fatalf("%s: output %q missing code prefix", code, got)
		}
		if !strings.Contains(got, "下一步建议") {
			t.Fatalf("%s: output %q missing 下一步建议", code, got)
		}
	}
}
