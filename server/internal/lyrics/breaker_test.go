// MusicGo: source circuit breaker tests: a source failing repeatedly is left
// alone for a while, and then tried again.
package lyrics

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestSourcesPauseFailingSource(t *testing.T) {
	clock := time.Unix(1000, 0)
	now := func() time.Time { return clock }
	flaky := &fakeSource{name: "flaky", err: errors.New("down")}
	healthy := &fakeSource{name: "healthy"}
	s := &Sources{All: []Source{flaky, healthy}, now: now}

	for i := range breakerAfter {
		if _, err := s.Find(context.Background(), spring); err == nil {
			t.Fatalf("lookup %d: no error while a source is down", i)
		}
	}
	if flaky.asked != breakerAfter || healthy.asked != breakerAfter {
		t.Fatalf("asked flaky %d, healthy %d times", flaky.asked, healthy.asked)
	}

	// The failing source is paused: the healthy source's "none" is the
	// answer, not unavailable.
	lines, err := s.Find(context.Background(), spring)
	if err != nil || len(lines) != 0 {
		t.Fatalf("while paused: %+v, %v", lines, err)
	}
	if flaky.asked != breakerAfter || healthy.asked != breakerAfter+1 {
		t.Fatalf("paused source was asked: flaky %d, healthy %d", flaky.asked, healthy.asked)
	}

	// After the pause the source is tried again, and its success clears the
	// state.
	clock = clock.Add(breakerPause + time.Second)
	flaky.err, flaky.found = nil, Found{LRC: timeless}
	lines, err = s.Find(context.Background(), spring)
	if err != nil || len(lines) != 1 {
		t.Fatalf("after pause: %+v, %v", lines, err)
	}
	if flaky.asked != breakerAfter+1 {
		t.Fatalf("recovered source asked %d times, want %d", flaky.asked, breakerAfter+1)
	}
}

func TestSourcesAllPaused(t *testing.T) {
	clock := time.Unix(1000, 0)
	now := func() time.Time { return clock }
	a := &fakeSource{name: "a", err: errors.New("down")}
	b := &fakeSource{name: "b", err: errors.New("down")}
	s := &Sources{All: []Source{a, b}, now: now}

	for i := range breakerAfter {
		if _, err := s.Find(context.Background(), spring); err == nil {
			t.Fatalf("lookup %d: no error while both sources are down", i)
		}
	}
	if _, err := s.Find(context.Background(), spring); !errors.Is(err, ErrAllPaused) {
		t.Fatalf("all paused: %v", err)
	}
	if a.asked != breakerAfter || b.asked != breakerAfter {
		t.Fatalf("a source was asked while all paused: a %d, b %d", a.asked, b.asked)
	}
}

// blockingSource signals every Find and waits for its context, so a test
// knows it was asked before the lookup is canceled.
type blockingSource struct {
	name    string
	started chan struct{}
	mu      sync.Mutex
	asked   int
}

func (b *blockingSource) Name() string { return b.name }

func (b *blockingSource) Find(ctx context.Context, _ Query) (Found, error) {
	b.mu.Lock()
	b.asked++
	b.mu.Unlock()
	b.started <- struct{}{}
	<-ctx.Done()
	return Found{}, ctx.Err()
}

func (b *blockingSource) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.asked
}

// A source canceled because another one answered isn't a failed source: it
// must still be asked on the next lookup, not paused.
func TestSourcesCanceledSourceNotPaused(t *testing.T) {
	clock := time.Unix(1000, 0)
	now := func() time.Time { return clock }
	slow := &blockingSource{name: "slow", started: make(chan struct{}, breakerAfter+1)}
	fast := sourceFunc{name: "fast", find: func(context.Context, Query) (Found, error) {
		<-slow.started // slow is inside its Find and will be canceled
		return Found{
			YRC:         "[1000,500](1000,500,0)春(1500,500,0)日影\n",
			Translation: "[00:01.00]春日之影\n",
		}, nil
	}}
	s := &Sources{All: []Source{slow, fast}, now: now}

	for i := range breakerAfter + 1 {
		lines, err := s.Find(context.Background(), spring)
		if err != nil || len(lines) == 0 {
			t.Fatalf("lookup %d: %+v, %v", i, lines, err)
		}
	}
	if got := slow.count(); got != breakerAfter+1 {
		t.Fatalf("canceled source asked %d times, want %d (it was paused)", got, breakerAfter+1)
	}
}
