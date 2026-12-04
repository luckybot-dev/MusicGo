package config

import (
	"strings"
	"testing"
)

func envMap(m map[string]string) Lookup {
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(envMap(map[string]string{"MUSICGO_TOKEN": "  test-token  "}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ServerURL != DefaultServerURL {
		t.Fatalf("ServerURL = %q, want %q", cfg.ServerURL, DefaultServerURL)
	}
	if cfg.Token != "test-token" {
		t.Fatalf("Token = %q, want trimmed token", cfg.Token)
	}
	if cfg.RoomID != "" {
		t.Fatalf("RoomID = %q, want empty", cfg.RoomID)
	}
}

func TestLoadTrimsServerAndRoom(t *testing.T) {
	cfg, err := Load(envMap(map[string]string{
		"MUSICGO_SERVER":  " https://music.example.com/ ",
		"MUSICGO_TOKEN":   "test-token-abc",
		"MUSICGO_ROOM_ID": " r_123 ",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ServerURL != "https://music.example.com" {
		t.Fatalf("ServerURL = %q", cfg.ServerURL)
	}
	if cfg.RoomID != "r_123" {
		t.Fatalf("RoomID = %q", cfg.RoomID)
	}
}

func TestLoadMissingToken(t *testing.T) {
	for _, m := range []map[string]string{
		{},
		{"MUSICGO_TOKEN": ""},
		{"MUSICGO_TOKEN": "   "},
	} {
		_, err := Load(envMap(m))
		if err == nil {
			t.Fatalf("Load(%v) succeeded, want error", m)
		}
		if !strings.Contains(err.Error(), "MUSICGO_TOKEN") {
			t.Fatalf("error %q does not mention MUSICGO_TOKEN", err)
		}
	}
}

func TestLoadInvalidServer(t *testing.T) {
	cases := []string{
		"ftp://127.0.0.1:8870",
		"127.0.0.1:8870",
		"http://",
		"http://127.0.0.1:8870/api",
		"http://user" + ":secret@" + "127.0.0.1:8870",
		"http://127.0.0.1:8870?token=secret",
		"http://127.0.0.1:8870#frag",
	}
	for _, server := range cases {
		_, err := Load(envMap(map[string]string{
			"MUSICGO_SERVER": server,
			"MUSICGO_TOKEN":  "test-token-abc",
		}))
		if err == nil {
			t.Fatalf("Load server=%q succeeded, want error", server)
		}
		if !strings.Contains(err.Error(), "MUSICGO_SERVER") {
			t.Fatalf("Load server=%q error %q does not mention MUSICGO_SERVER", server, err)
		}
	}
}

func TestNormalizeServerURL(t *testing.T) {
	cases := map[string]string{
		"http://127.0.0.1:8870":     "http://127.0.0.1:8870",
		"http://127.0.0.1:8870/":    "http://127.0.0.1:8870",
		"HTTPS://Music.Example.com": "https://music.example.com",
	}
	for in, want := range cases {
		got, err := NormalizeServerURL(in)
		if err != nil {
			t.Fatalf("NormalizeServerURL(%q): %v", in, err)
		}
		if got != want {
			t.Fatalf("NormalizeServerURL(%q) = %q, want %q", in, got, want)
		}
	}
}
