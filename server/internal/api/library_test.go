package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/filter"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
	"github.com/luckybot-dev/MusicGo/server/internal/store"
)

func TestFavoritesAndPlaylistsAPI(t *testing.T) {
	env := newEnv(t)
	env.newUser("alice", domain.KindHuman)
	env.newUser("bob", domain.KindHuman)
	alice := env.client("alice")
	bob := env.client("bob")

	roomID, _ := alice.createRoom("Friday Room")

	// Enqueue & play a track so it's in room Current
	code, enqOut, raw := alice.do("POST", "/rooms/"+roomID+"/queue", map[string]any{
		"url": "fake://track/f1?duration=180&title=" + "晴天 (Official MV)" + "&artist=Jay+Chou",
	})
	if code != 200 {
		t.Fatalf("enqueue failed: %d %s", code, raw)
	}
	entryID := enqOut["entry"].(map[string]any)["id"].(string)

	// List playlists before any favorites: virtual favorites entry always present
	code, out, raw := alice.do("GET", "/me/playlists", nil)
	if code != 200 {
		t.Fatalf("list playlists failed: %d %s", code, raw)
	}
	pls := out["playlists"].([]any)
	if len(pls) != 1 || pls[0].(map[string]any)["kind"] != "favorites" {
		t.Fatalf("expected virtual favorites first, got %s", raw)
	}

	// Non-member cannot favorite by room_id + entry_id
	code, _, raw = bob.do("PUT", "/me/favorites", map[string]any{
		"room_id": roomID, "entry_id": entryID,
	})
	if code != 403 {
		t.Fatalf("expected 403 for non-member favorite, got %d %s", code, raw)
	}

	// Alice favorites the playing track
	code, out, raw = alice.do("PUT", "/me/favorites", map[string]any{
		"room_id": roomID, "entry_id": entryID,
	})
	if code != 200 || out["added"] != true {
		t.Fatalf("PUT /me/favorites failed: %d %s", code, raw)
	}
	item := out["item"].(map[string]any)
	if item["room_name"] != "Friday Room" || item["requested_by_name"] != "alice" || item["clean_query"] != "Jay Chou 晴天" {
		t.Fatalf("unexpected favorite item metadata: %s", raw)
	}

	// Idempotent duplicate favorite
	code, out, raw = alice.do("PUT", "/me/favorites", map[string]any{
		"room_id": roomID, "entry_id": entryID,
	})
	if code != 200 || out["added"] != false {
		t.Fatalf("expected added=false on duplicate favorite, got %d %s", code, raw)
	}

	// Batch check
	code, out, raw = alice.do("POST", "/me/favorites/check", map[string]any{
		"tracks": []map[string]any{
			{"source": "fake", "source_id": "f1"},
			{"source": "fake", "source_id": "missing"},
		},
	})
	if code != 200 {
		t.Fatalf("check failed: %d %s", code, raw)
	}
	favs := out["favorited"].([]any)
	if len(favs) != 1 || favs[0] != "fake:f1" {
		t.Fatalf("unexpected favorited keys: %s", raw)
	}

	// Direct track with CSV-injection payload
	code, _, raw = alice.do("PUT", "/me/favorites", map[string]any{
		"track": map[string]any{
			"source":    "custom",
			"source_id": "slash/id/1",
			"title":     "=HYPERLINK(\"http://evil\")",
			"artist":    "+Artist",
		},
		"room_name": "@Room",
	})
	if code != 200 {
		t.Fatalf("direct track favorite failed: %d %s", code, raw)
	}

	// Export favorites CSV & check BOM + formula neutralization
	req, _ := http.NewRequest("GET", alice.base()+"/v1/me/favorites/export?format=csv", nil)
	req.Header.Set("Authorization", "Bearer "+alice.token)
	resp, err := httpDefaultClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	csvBody := readAllString(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("export csv failed: %d %s", resp.StatusCode, csvBody)
	}
	if !strings.HasPrefix(csvBody, "\xEF\xBB\xBFTrack Name,Artist Name") {
		t.Fatalf("missing UTF-8 BOM or header: %q", csvBody[:40])
	}
	if !strings.Contains(csvBody, "'=HYPERLINK") || !strings.Contains(csvBody, "'+Artist") || !strings.Contains(csvBody, "'@Room") {
		t.Fatalf("expected formula neutralization in CSV: %s", csvBody)
	}

	// Export TXT
	reqTxt, _ := http.NewRequest("GET", alice.base()+"/v1/me/favorites/export?format=txt", nil)
	reqTxt.Header.Set("Authorization", "Bearer "+alice.token)
	respTxt, err := httpDefaultClient().Do(reqTxt)
	if err != nil {
		t.Fatal(err)
	}
	txtBody := readAllString(respTxt.Body)
	respTxt.Body.Close()
	if respTxt.StatusCode != 200 || !strings.Contains(txtBody, "Jay Chou - 晴天") {
		t.Fatalf("unexpected txt export: %d %s", respTxt.StatusCode, txtBody)
	}

	// Remove favorite using query params (handles source_id containing '/')
	code, out, raw = alice.do("DELETE", "/me/favorites?source=custom&source_id=slash/id/1", nil)
	if code != 200 || out["removed"] != true {
		t.Fatalf("delete favorite by query failed: %d %s", code, raw)
	}

	// Create custom playlist from room history/current
	code, out, raw = alice.do("POST", "/me/playlists", map[string]any{
		"name":        "周五精选",
		"description": "今晚的歌",
		"from_room_history": map[string]any{
			"room_id":   roomID,
			"entry_ids": []string{entryID},
		},
	})
	if code != 201 || out["added"].(float64) != 1 {
		t.Fatalf("create playlist failed: %d %s", code, raw)
	}
	plID := out["playlist"].(map[string]any)["id"].(string)

	// Bob gets 404 on Alice's custom playlist
	code, _, raw = bob.do("GET", "/me/playlists/"+plID, nil)
	if code != 404 {
		t.Fatalf("expected 404 for non-owner playlist, got %d %s", code, raw)
	}

	// Favorites cannot be PATCHed or DELETEd
	code, _, raw = alice.do("PATCH", "/me/playlists/favorites", map[string]any{"name": "Hack"})
	if code != 400 {
		t.Fatalf("expected 400 on patching favorites, got %d %s", code, raw)
	}
	code, _, raw = alice.do("DELETE", "/me/playlists/favorites", nil)
	if code != 400 {
		t.Fatalf("expected 400 on deleting favorites, got %d %s", code, raw)
	}

	// Rename custom playlist, add item, remove item, delete playlist
	code, out, raw = alice.do("PATCH", "/me/playlists/"+plID, map[string]any{"name": "周六精选"})
	if code != 200 || out["playlist"].(map[string]any)["name"] != "周六精选" {
		t.Fatalf("patch playlist failed: %d %s", code, raw)
	}
	code, out, raw = alice.do("DELETE", "/me/playlists/"+plID, nil)
	if code != 200 || out["deleted"] != true {
		t.Fatalf("delete playlist failed: %d %s", code, raw)
	}
}

func TestRoomHistorySessionsAndExport(t *testing.T) {
	env := newEnv(t)
	env.newUser("alice", domain.KindHuman)
	env.newUser("stranger", domain.KindHuman)
	alice := env.client("alice")
	stranger := env.client("stranger")

	roomID, _ := alice.createRoom("Late Night Room")

	// Seed room_play_history spanning an old session + a midnight-crossing session
	day1 := time.Date(2026, 12, 13, 14, 0, 0, 0, time.UTC)
	night1 := time.Date(2026, 12, 14, 23, 50, 0, 0, time.UTC)
	night2 := time.Date(2026, 12, 15, 0, 10, 0, 0, time.UTC) // 17m after night1 ended -> same session!

	err := env.rt.Mutate(roomID, func(rd *domain.Room, _ server.Live) ([]domain.Event, error) {
		rd.History = []domain.HistoryItem{
			{
				EntryID:     "e_night2",
				Track:       domain.Track{Source: "fake", SourceID: "n2", Title: "Midnight Two", Artist: "B"},
				RequestedBy: env.users["alice"].ID,
				SetID:       "set_dj_night",
				StartedAt:   night2,
				EndedAt:     night2.Add(3 * time.Minute),
			},
			{
				EntryID:     "e_night1",
				Track:       domain.Track{Source: "fake", SourceID: "n1", Title: "Midnight One", Artist: "A"},
				RequestedBy: env.users["alice"].ID,
				StartedAt:   night1,
				EndedAt:     night1.Add(3 * time.Minute),
			},
			{
				EntryID:     "e_old1",
				Track:       domain.Track{Source: "fake", SourceID: "o1", Title: "Yesterday Song", Artist: "Y"},
				RequestedBy: env.users["alice"].ID,
				StartedAt:   day1,
				EndedAt:     day1.Add(4 * time.Minute),
			},
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var rdCopy *domain.Room
	_ = env.rt.Read(roomID, func(rd *domain.Room, _ server.Live) { rdCopy = rd })
	if err := env.st.BackfillRoomHistory(context.Background(), rdCopy); err != nil {
		t.Fatal(err)
	}

	// Non-member rejected
	code, _, raw := stranger.do("GET", "/rooms/"+roomID+"/history/sessions", nil)
	if code != 403 {
		t.Fatalf("expected 403 for non-member sessions, got %d %s", code, raw)
	}

	// Query sessions (gap=60 min) -> 2 sessions (newest midnight session with 2 items, older day1 session with 1 item)
	code, out, raw := alice.do("GET", "/rooms/"+roomID+"/history/sessions?gap_minutes=60", nil)
	if code != 200 {
		t.Fatalf("history/sessions failed: %d %s", code, raw)
	}
	sessions := out["sessions"].([]any)
	if len(sessions) != 2 {
		t.Fatalf("expected 2 sessions, got %d: %s", len(sessions), raw)
	}
	latest := sessions[0].(map[string]any)
	if int(latest["track_count"].(float64)) != 2 {
		t.Fatalf("expected 2 tracks in midnight session, got %v", latest)
	}
	djSets := latest["dj_sets"].([]any)
	if len(djSets) != 1 || djSets[0] != "set_dj_night" {
		t.Fatalf("expected dj_sets=[set_dj_night], got %v", djSets)
	}
	items := latest["items"].([]any)
	if items[0].(map[string]any)["entry_id"] != "e_night1" || items[1].(map[string]any)["entry_id"] != "e_night2" {
		t.Fatalf("expected chronological items in session, got %v", items)
	}

	// Export specific entries as TXT
	req, _ := http.NewRequest("GET", alice.base()+"/v1/rooms/"+roomID+"/history/export?format=txt&entry_ids=e_night1,e_night2", nil)
	req.Header.Set("Authorization", "Bearer "+alice.token)
	resp, err := httpDefaultClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	txt := readAllString(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(txt, "A - Midnight One") || !strings.Contains(txt, "B - Midnight Two") || strings.Contains(txt, "Yesterday Song") {
		t.Fatalf("unexpected selective history export: %d %s", resp.StatusCode, txt)
	}
}

func TestFavoritesContentFilter(t *testing.T) {
	env := newEnv(t)
	chk, err := filter.NewWordlistChecker([]string{"bannedword"}, nil, newTestLogger(t))
	if err != nil {
		t.Fatal(err)
	}
	env.rt.SetFilter(chk)

	env.newUser("alice", domain.KindHuman)
	alice := env.client("alice")

	code, _, raw := alice.do("PUT", "/me/favorites", map[string]any{
		"track": map[string]any{
			"source":    "fake",
			"source_id": "bad1",
			"title":     "Song with bannedword",
			"artist":    "Artist",
		},
	})
	if code != 422 {
		t.Fatalf("expected 422 content_blocked, got %d %s", code, raw)
	}
	var _ store.Playlist
}
