package plugin

import (
	"os"
	"runtime"
	"testing"
	"time"
)

// shorten sets one of the runtime's lifetimes for a test.
func shorten(t *testing.T, which *time.Duration, d time.Duration) {
	t.Helper()
	was := *which
	*which = d
	t.Cleanup(func() { *which = was })
}

// stopped waits for the plugin's runtime to stop.
func stopped(p *Plugin, within time.Duration) bool {
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if p.current() == nil {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}

const counter = `
let calls = 0;
export function suggest() { calls++; return [String(calls)]; }
export async function album() {
  await new Promise((r) => setTimeout(r, 200));
  return { id: "1", title: "t", tracks: [] };
}`

func suggestion(t *testing.T, p *Plugin) string {
	t.Helper()
	got, err := p.Suggest("a")
	if err != nil || len(got) != 1 {
		t.Fatalf("suggest: %v, %v", got, err)
	}
	return got[0]
}

// A plugin no call reaches for a while stops, and what it kept in memory goes
// with it; the next call starts it again, its storage still there.
func TestIdlePluginStops(t *testing.T) {
	shorten(t, &idleAfter, 30*time.Millisecond)
	p := load(t, plain, counter+`
export function home() { return { sections: [{ title: String(host.storage.get("k") || "") }] }; }
export function recent() { host.storage.set("k", "kept"); return []; }`)
	if got := suggestion(t, p); got != "1" {
		t.Fatalf("first call: %s", got)
	}
	if _, err := p.Recent(); err != nil {
		t.Fatal(err)
	}
	if !stopped(p, 2*time.Second) {
		t.Fatal("an idle plugin kept running")
	}
	if got := suggestion(t, p); got != "1" {
		t.Fatalf("after stopping it kept its memory: %s", got)
	}
	b, err := p.Home()
	if err != nil || len(b.Sections) != 1 || b.Sections[0].Title != "kept" {
		t.Fatalf("storage after restarting: %+v, %v", b, err)
	}
}

// One busy with a call isn't idle, however long the call takes.
func TestBusyPluginKeepsRunning(t *testing.T) {
	shorten(t, &idleAfter, 30*time.Millisecond)
	p := load(t, plain, counter)
	suggestion(t, p)
	if _, err := p.Album("1"); err != nil { // outlasts idleAfter
		t.Fatal(err)
	}
	if got := suggestion(t, p); got != "2" {
		t.Fatalf("it stopped during a call: %s", got)
	}
}

// One that's never idle long enough starts over between calls once it's old.
func TestOldPluginStartsOver(t *testing.T) {
	p := load(t, plain, counter)
	suggestion(t, p)
	if got := suggestion(t, p); got != "2" {
		t.Fatalf("young plugin restarted: %s", got)
	}
	shorten(t, &maxAge, 0)
	if got := suggestion(t, p); got != "1" {
		t.Fatalf("old plugin kept running: %s", got)
	}
}

// Stopping would end the programs a plugin started, so one with programs
// running stays.
func TestPluginWithProgramsKeepsRunning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no echo program here")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(echoEnv, "1")
	shorten(t, &idleAfter, 20*time.Millisecond)
	p := load(t, `{"id":"x","permissions":{"process":true}}`, `
export function suggest() { return [String(host.spawn(host.setting("program"), []).pid)]; }`)
	p.Grant(true)
	p.SetSetting("program", self)
	if _, err := p.Suggest("a"); err != nil {
		t.Fatal(err)
	}
	if stopped(p, 200*time.Millisecond) {
		t.Fatal("stopped a plugin whose program was running")
	}
}
