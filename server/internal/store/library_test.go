package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
)

func createTestUser(t *testing.T, st *Store, id, name string) {
	t.Helper()
	err := st.CreateUser(context.Background(), User{
		ID:        id,
		Kind:      domain.KindHuman,
		Name:      name,
		CreatedAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestFavoritesLifecycleAndCheck(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	createTestUser(t, st, "u_1", "User One")
	createTestUser(t, st, "u_2", "User Two")

	now := time.Date(2026, 12, 15, 21, 0, 0, 0, time.UTC)

	// Initially no favorites playlist row exists
	if pl, err := st.GetFavoritesPlaylist(ctx, "u_1"); err != nil || pl != nil {
		t.Fatalf("expected nil favorites before first add, got %+v, err=%v", pl, err)
	}

	dur := 210.0
	t1 := domain.Track{
		Source: "youtube", SourceID: "v1",
		Title: "晴天 (Official MV)", Artist: "Jay Chou - Topic",
		DurationSec: &dur, CoverURL: "https://img/1.jpg", URL: "https://youtu.be/v1",
	}
	added, item, err := st.AddFavorite(ctx, "u_1", PlaylistItemInput{
		Track:           t1,
		RoomID:          "r_1",
		RoomName:        "周五歌房",
		RequestedByName: "Alice",
	}, now)
	if err != nil || !added {
		t.Fatalf("AddFavorite failed: added=%v err=%v", added, err)
	}
	if item.CleanQuery != "Jay Chou 晴天" {
		t.Fatalf("expected clean_query 'Jay Chou 晴天', got %q", item.CleanQuery)
	}

	// Duplicate favorite is idempotent
	added2, _, err := st.AddFavorite(ctx, "u_1", PlaylistItemInput{Track: t1}, now.Add(time.Second))
	if err != nil || added2 {
		t.Fatalf("expected idempotent duplicate skip, added=%v err=%v", added2, err)
	}

	// Second track
	t2 := domain.Track{Source: "fake", SourceID: "f2", Title: "Night Drive", Artist: "Synth", CoverURL: "https://img/2.jpg"}
	if added, _, err := st.AddFavorite(ctx, "u_1", PlaylistItemInput{Track: t2}, now.Add(2*time.Second)); err != nil || !added {
		t.Fatalf("second AddFavorite failed: %v", err)
	}

	// Batch check
	favKeys, err := st.CheckFavoritedTracks(ctx, "u_1", []TrackRef{
		{Source: "youtube", SourceID: "v1"},
		{Source: "fake", SourceID: "missing"},
		{Source: "fake", SourceID: "f2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(favKeys) != 2 || favKeys[0] != "youtube:v1" || favKeys[1] != "fake:f2" {
		t.Fatalf("unexpected CheckFavoritedTracks: %+v", favKeys)
	}

	// Isolation: u_2 sees nothing
	favKeys2, err := st.CheckFavoritedTracks(ctx, "u_2", []TrackRef{{Source: "youtube", SourceID: "v1"}})
	if err != nil || len(favKeys2) != 0 {
		t.Fatalf("u_2 should have no favorites, got %+v err=%v", favKeys2, err)
	}

	// Search & cursor pagination
	pl, err := st.GetFavoritesPlaylist(ctx, "u_1")
	if err != nil || pl == nil {
		t.Fatal(err)
	}
	page1, cursor, err := st.ListPlaylistItems(ctx, pl.ID, "", "", 1)
	if err != nil || len(page1) != 1 || page1[0].SourceID != "f2" || cursor == "" {
		t.Fatalf("unexpected page1: %+v cursor=%q err=%v", page1, cursor, err)
	}
	page2, cursor2, err := st.ListPlaylistItems(ctx, pl.ID, "", cursor, 1)
	if err != nil || len(page2) != 1 || page2[0].SourceID != "v1" || cursor2 != "" {
		t.Fatalf("unexpected page2: %+v cursor2=%q err=%v", page2, cursor2, err)
	}
	searched, _, err := st.ListPlaylistItems(ctx, pl.ID, "周五歌房", "", 10)
	if err != nil || len(searched) != 1 || searched[0].SourceID != "v1" {
		t.Fatalf("search by room_name failed: %+v err=%v", searched, err)
	}

	// Favorites cannot be renamed or deleted
	newName := "改名"
	if _, err := st.UpdateCustomPlaylist(ctx, "u_1", pl.ID, &newName, nil, now); !errors.Is(err, ErrFavoritesImmutable) {
		t.Fatalf("expected ErrFavoritesImmutable on update, got %v", err)
	}
	if err := st.DeleteCustomPlaylist(ctx, "u_1", pl.ID); !errors.Is(err, ErrFavoritesImmutable) {
		t.Fatalf("expected ErrFavoritesImmutable on delete, got %v", err)
	}

	// Remove favorite idempotently
	removed, err := st.RemoveFavoriteByTrack(ctx, "u_1", "youtube", "v1", now.Add(3*time.Second))
	if err != nil || !removed {
		t.Fatalf("expected removed=true, got %v err=%v", removed, err)
	}
	removed2, err := st.RemoveFavoriteByTrack(ctx, "u_1", "youtube", "v1", now.Add(4*time.Second))
	if err != nil || removed2 {
		t.Fatalf("expected second remove idempotent false, got %v err=%v", removed2, err)
	}
}

func TestCustomPlaylistCRUDLimitsAndOwnership(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	createTestUser(t, st, "u_a", "A")
	createTestUser(t, st, "u_b", "B")
	now := time.Date(2026, 12, 15, 21, 0, 0, 0, time.UTC)

	pl, addRes, err := st.CreateCustomPlaylist(ctx, "u_a", "深夜场", "23点后", []PlaylistItemInput{
		{Track: domain.Track{Source: "fake", SourceID: "1", Title: "One", CoverURL: "https://c/1.png"}},
		{Track: domain.Track{Source: "fake", SourceID: "1", Title: "One", CoverURL: "https://c/1.png"}},
		{Track: domain.Track{Source: "fake", SourceID: "2", Title: "Two", CoverURL: "https://c/2.png"}},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if addRes.Added != 2 || addRes.Skipped != 1 || pl.ItemCount != 2 || len(pl.CoverURLs) != 2 {
		t.Fatalf("unexpected create result: pl=%+v addRes=%+v", pl, addRes)
	}

	// Non-owner cannot read, update, or delete
	if _, err := st.GetUserPlaylist(ctx, "u_b", pl.ID); !errors.Is(err, ErrPlaylistNotFound) {
		t.Fatalf("expected ErrPlaylistNotFound for non-owner, got %v", err)
	}
	if err := st.DeleteCustomPlaylist(ctx, "u_b", pl.ID); !errors.Is(err, ErrPlaylistNotFound) {
		t.Fatalf("expected ErrPlaylistNotFound on non-owner delete, got %v", err)
	}

	// Owner updates & removes one item
	renamed := "清晨场"
	updated, err := st.UpdateCustomPlaylist(ctx, "u_a", pl.ID, &renamed, nil, now.Add(time.Minute))
	if err != nil || updated.Name != "清晨场" {
		t.Fatalf("UpdateCustomPlaylist failed: %+v err=%v", updated, err)
	}
	items, _, err := st.ListPlaylistItems(ctx, pl.ID, "", "", 10)
	if err != nil || len(items) != 2 {
		t.Fatalf("ListPlaylistItems failed: %+v err=%v", items, err)
	}
	if removed, err := st.RemovePlaylistItemByID(ctx, "u_a", pl.ID, items[0].ID, now.Add(2*time.Minute)); err != nil || !removed {
		t.Fatalf("RemovePlaylistItemByID failed: removed=%v err=%v", removed, err)
	}

	// List user playlists includes favorites first if created
	if _, _, err := st.AddFavorite(ctx, "u_a", PlaylistItemInput{
		Track: domain.Track{Source: "fake", SourceID: "fav1", Title: "Fav"},
	}, now); err != nil {
		t.Fatal(err)
	}
	list, err := st.ListUserPlaylists(ctx, "u_a")
	if err != nil || len(list) != 2 || list[0].Kind != PlaylistKindFavorites || list[1].ID != pl.ID {
		t.Fatalf("unexpected ListUserPlaylists order: %+v err=%v", list, err)
	}

	// Playlist count limit
	for i := 1; i < MaxCustomPlaylistsPerUser; i++ {
		if _, _, err := st.CreateCustomPlaylist(ctx, "u_a", fmt.Sprintf("P%d", i), "", nil, now); err != nil {
			t.Fatalf("CreateCustomPlaylist %d failed: %v", i, err)
		}
	}
	if _, _, err := st.CreateCustomPlaylist(ctx, "u_a", "Overflow", "", nil, now); !errors.Is(err, ErrPlaylistLimitExceeded) {
		t.Fatalf("expected ErrPlaylistLimitExceeded, got %v", err)
	}

	// Delete custom playlist
	if err := st.DeleteCustomPlaylist(ctx, "u_a", pl.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetUserPlaylist(ctx, "u_a", pl.ID); !errors.Is(err, ErrPlaylistNotFound) {
		t.Fatalf("expected deleted playlist to be gone, got %v", err)
	}
}
