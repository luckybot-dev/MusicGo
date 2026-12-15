package store

import (
	"context"
	"testing"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
)

func TestSaveRoomWritesPlayHistoryAtomically(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()

	t0 := time.Date(2026, 12, 15, 20, 0, 0, 0, time.UTC)
	owner := domain.Actor{UserID: "u_owner", Name: "房主", Kind: domain.KindHuman}
	r, createEv, err := domain.CreateRoom(owner, "r_hist", "测试房", t0)
	if err != nil {
		t.Fatal(err)
	}
	owner = r.Actor("u_owner")
	if err := st.CreateRoom(ctx, r, createEv); err != nil {
		t.Fatal(err)
	}

	dur := 180.0
	trk := domain.Track{Source: "youtube", SourceID: "vid1", Title: "Song One", Artist: "Artist A", DurationSec: &dur, URL: "https://youtu.be/vid1"}
	_, evts1, err := r.Enqueue(owner, trk, "", t0.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveRoom(ctx, r, evts1); err != nil {
		t.Fatal(err)
	}
	if recs, err := st.ListRoomPlayHistory(ctx, r.ID, nil, 10); err != nil || len(recs) != 0 {
		t.Fatalf("expected 0 history records while playing, got %d (err=%v)", len(recs), err)
	}

	// Finish track via tick
	evts2 := r.Tick(t0.Add(185 * time.Second))
	if err := st.SaveRoom(ctx, r, evts2); err != nil {
		t.Fatal(err)
	}

	recs, err := st.ListRoomPlayHistory(ctx, r.ID, nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 {
		t.Fatalf("expected 1 history record after track ended, got %d", len(recs))
	}
	if recs[0].SourceID != "vid1" || recs[0].RequestedByName != "房主" || recs[0].EndReason != "duration_reached" {
		t.Fatalf("unexpected history record: %+v", recs[0])
	}
}

func TestBackfillAndPruneRoomPlayHistory(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()

	t0 := time.Date(2026, 12, 15, 20, 0, 0, 0, time.UTC)
	owner := domain.Actor{UserID: "u_owner", Name: "Alice", Kind: domain.KindHuman}
	r, createEv, err := domain.CreateRoom(owner, "r_bf", "Backfill Room", t0)
	if err != nil {
		t.Fatal(err)
	}
	r.History = []domain.HistoryItem{
		{
			EntryID:     "e_2",
			Track:       domain.Track{Source: "fake", SourceID: "s2", Title: "Two"},
			RequestedBy: "u_owner",
			SetID:       "set_dj_1",
			StartedAt:   t0.Add(10 * time.Minute),
			EndedAt:     t0.Add(13 * time.Minute),
		},
		{
			EntryID:     "e_1",
			Track:       domain.Track{Source: "fake", SourceID: "s1", Title: "One"},
			RequestedBy: "u_owner",
			StartedAt:   t0,
			EndedAt:     t0.Add(3 * time.Minute),
		},
	}
	if err := st.CreateRoom(ctx, r, createEv); err != nil {
		t.Fatal(err)
	}

	// Backfill twice: must remain idempotent
	if err := st.BackfillRoomHistory(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err := st.BackfillRoomHistory(ctx, r); err != nil {
		t.Fatal(err)
	}

	recs, err := st.ListRoomPlayHistory(ctx, r.ID, nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 2 || recs[0].EntryID != "e_2" || recs[0].SetID != "set_dj_1" || recs[1].EntryID != "e_1" {
		t.Fatalf("unexpected backfill result: %+v", recs)
	}

	// Prune to keep=1: should retain e_2 (latest)
	if err := st.PruneRoomPlayHistory(ctx, r.ID, 1); err != nil {
		t.Fatal(err)
	}
	recs, err = st.ListRoomPlayHistory(ctx, r.ID, nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 || recs[0].EntryID != "e_2" {
		t.Fatalf("expected only e_2 after prune, got %+v", recs)
	}
}
