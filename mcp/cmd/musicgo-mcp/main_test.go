package main

import (
	"bytes"
	"regexp"
	"strings"
	"testing"
)

func envLookup(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestRunFailsWithoutToken(t *testing.T) {
	var stderr bytes.Buffer
	code := run(envLookup(map[string]string{}), &stderr)
	if code == 0 {
		t.Fatal("run returned 0 without MUSICGO_TOKEN")
	}
	if !strings.Contains(stderr.String(), "MUSICGO_TOKEN") {
		t.Fatalf("stderr = %q, want MUSICGO_TOKEN error", stderr.String())
	}
	if regexp.MustCompile(`mgt_[0-9a-f]{8,}`).MatchString(stderr.String()) {
		t.Fatalf("stderr unexpectedly contains a token: %q", stderr.String())
	}
}

func TestRunFailsWithInvalidServerAndDoesNotLeakToken(t *testing.T) {
	var stderr bytes.Buffer
	code := run(envLookup(map[string]string{
		"MUSICGO_SERVER": "ftp://127.0.0.1:8870",
		"MUSICGO_TOKEN":  "test-secret-startup",
	}), &stderr)
	if code == 0 {
		t.Fatal("run returned 0 with invalid server")
	}
	if !strings.Contains(stderr.String(), "MUSICGO_SERVER") {
		t.Fatalf("stderr = %q, want MUSICGO_SERVER error", stderr.String())
	}
	if strings.Contains(stderr.String(), "test-secret-startup") {
		t.Fatalf("stderr leaked token: %q", stderr.String())
	}
}
