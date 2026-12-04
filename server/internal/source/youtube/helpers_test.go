package youtubesrc

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func jsonMarshal(v any) ([]byte, error)      { return json.Marshal(v) }
func jsonUnmarshal(b []byte, into any) error { return json.Unmarshal(b, into) }

func split(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, ",")
}

func writeJSON(t *testing.T, w http.ResponseWriter, v any) {
	t.Helper()
	if err := json.NewEncoder(w).Encode(v); err != nil {
		t.Fatal(err)
	}
}

func TestParseISODuration(t *testing.T) {
	cases := map[string]float64{
		"PT3M33S":  213,
		"PT1H2M3S": 3723,
		"PT1M":     60,
		"PT30S":    30,
		"PT1.5S":   1.5,
		"P1DT1H":   90000,
	}
	for in, want := range cases {
		got := parseISODuration(in)
		if got == nil || *got != want {
			t.Errorf("parseISODuration(%q) = %v, want %v", in, got, want)
		}
	}
	if parseISODuration("") != nil || parseISODuration("P0D") != nil {
		t.Error("空/P0D 应返回 nil（时长未知）")
	}
}
