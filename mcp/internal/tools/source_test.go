package tools

import (
	"testing"

	"github.com/luckybot-dev/MusicGo/mcp/internal/client"
)

func TestDefaultSource(t *testing.T) {
	list := func(ids ...string) (out []client.Source) {
		for _, id := range ids {
			out = append(out, client.Source{ID: id})
		}
		return
	}
	for want, sources := range map[string][]client.Source{
		"youtube":  list("fake", "bilibili", "youtube"),
		"bilibili": list("fake", "bilibili", "netease"),
	} {
		if got := defaultSource(sources); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
	if defaultSource(nil) != "youtube" || defaultSource(list("fake")) != "youtube" {
		t.Error("want youtube when nothing is known")
	}
}
