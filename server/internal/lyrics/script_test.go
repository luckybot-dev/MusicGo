// MusicGo: tests for splitting bilingual YouTube titles by script, and for
// the LRCLIB searches that need a fragment rather than the whole title.
package lyrics

import (
	"net/http"
	"testing"
	"time"
)

func TestScriptRuns(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"大風吹 Simon Says", []string{"大風吹", "Simon Says"}},
		{"No Party For Cao Dong", []string{"No Party For Cao Dong"}},
		{"BTS 봄날 Spring Day", []string{"BTS", "봄날", "Spring Day"}},
		{"残酷な天使のテーゼ", []string{"残酷な天使のテーゼ"}},
		{"春日影", []string{"春日影"}},
		{"群青", []string{"群青"}},
		{"千本桜", []string{"千本桜"}},
		{"YOASOBI「群青」", []string{"YOASOBI", "群青"}},
		{"Кино Kino", []string{"Кино", "Kino"}},
		{"24K Magic", []string{"24K Magic"}},
		{"Bling-Bang-Bang-Born", []string{"Bling-Bang-Bang-Born"}},
	}
	for _, tc := range cases {
		got := scriptRuns(tc.in)
		if len(got) != len(tc.want) {
			t.Errorf("scriptRuns(%q) = %q, want %q", tc.in, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("scriptRuns(%q) = %q, want %q", tc.in, got, tc.want)
				break
			}
		}
	}
}

func TestTitleVariantsBilingual(t *testing.T) {
	cases := []struct {
		title string
		want  string // the first, most likely song term
	}{
		{"草東沒有派對 No Party For Cao Dong - 大風吹 Simon Says【Official Music Video】", "大風吹"},
		{"BTS - 봄날 Spring Day (Official Video)", "봄날"},
		{"YOASOBI - 夜に駆ける Into the Night (Official Video)", "夜に駆ける"},
	}
	for _, tc := range cases {
		names := titleVariants(CleanTitle(tc.title))
		if len(names) == 0 || names[0] != tc.want {
			t.Errorf("titleVariants(%q) = %q, want first %q", tc.title, names, tc.want)
		}
		if len(names) > maxSearchNames {
			t.Errorf("titleVariants(%q) has %d terms, over the cap", tc.title, len(names))
		}
	}
}

// A Japanese name mixing kanji and kana must not be split into pieces.
func TestTitleVariantsKeepsJapaneseNames(t *testing.T) {
	for _, name := range []string{"春日影", "群青", "千本桜", "残酷な天使のテーゼ"} {
		vs := titleVariants(name)
		if len(vs) != 1 || vs[0] != name {
			t.Errorf("titleVariants(%q) = %q, want just the name", name, vs)
		}
	}
}

func TestSearchArtist(t *testing.T) {
	cases := map[string]string{
		"草東沒有派對 No Party For Cao Dong": "草東沒有派對",
		"周杰倫 Jay Chou":                 "周杰倫",
		"BTS 방탄소년단":                    "BTS",
		"MyGO!!!!!":                    "MyGO!!!!!",
		"YOASOBI":                      "YOASOBI",
		"":                             "",
	}
	for in, want := range cases {
		if got := searchArtist(Query{Artist: in}); got != want {
			t.Errorf("searchArtist(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSearchKeywordSplitsArtist(t *testing.T) {
	q := Query{
		Title:  "草東沒有派對 No Party For Cao Dong - 大風吹 Simon Says (Official Video)",
		Name:   CleanTitle("草東沒有派對 No Party For Cao Dong - 大風吹 Simon Says (Official Video)"),
		Artist: "草東沒有派對 No Party For Cao Dong",
	}
	if got := searchKeyword(q, "大風吹"); got != "大風吹 草東沒有派對" {
		t.Errorf("keyword = %q", got)
	}
}

// LRCLIB only has 大風吹, not 大風吹 Simon Says: the split term must be
// searched, with the split artist, and the 247s record chosen for a 248s
// video.
func TestLRCLIBScriptSplitHit(t *testing.T) {
	cases := []struct {
		name     string
		title    string
		channel  string
		duration time.Duration
		wantTerm string
		wantArt  string
		record   record
	}{
		{
			name:     "Chinese and English",
			title:    "草東沒有派對 No Party For Cao Dong - 大風吹 Simon Says【Official Music Video】",
			channel:  "草東沒有派對 No Party For Cao Dong",
			duration: 248 * time.Second,
			wantTerm: "大風吹",
			wantArt:  "草東沒有派對",
			record:   record{TrackName: "大風吹", ArtistName: "草東沒有派對", AlbumName: "醜奴兒", Duration: 247, SyncedLyrics: "[00:01.00]大風吹著誰\n"},
		},
		{
			name:     "Korean and English",
			title:    "BTS - 봄날 Spring Day (Official Video)",
			channel:  "BTS",
			duration: 245 * time.Second,
			wantTerm: "봄날",
			wantArt:  "BTS",
			record:   record{TrackName: "봄날", ArtistName: "BTS", Duration: 245, SyncedLyrics: "[00:01.00]봄날\n"},
		},
		{
			name:     "Japanese and English",
			title:    "YOASOBI - 夜に駆ける Into the Night (Official Video)",
			channel:  "YOASOBI",
			duration: 260 * time.Second,
			wantTerm: "夜に駆ける",
			wantArt:  "YOASOBI",
			record:   record{TrackName: "夜に駆ける", ArtistName: "YOASOBI", Duration: 260, SyncedLyrics: "[00:01.00]夜に駆ける\n"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotTerm, gotArtist string
			l, _ := lrclib(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/get" {
					http.NotFound(w, r)
					return
				}
				term := r.URL.Query().Get("track_name")
				if term == tc.wantTerm {
					gotTerm = term
					gotArtist = r.URL.Query().Get("artist_name")
					reply(w, []record{tc.record})
					return
				}
				reply(w, []record{})
			})
			q := Query{
				ID: "youtube:" + tc.name, Name: CleanTitle(tc.title), Artist: tc.channel,
				Title: tc.title, Duration: tc.duration,
			}
			lines, err := findLines(t, l, q)
			if err != nil || len(lines) == 0 {
				t.Fatalf("found %+v, %v", lines, err)
			}
			if gotTerm != tc.wantTerm || gotArtist != tc.wantArt {
				t.Fatalf("searched track_name=%q artist_name=%q, want %q / %q", gotTerm, gotArtist, tc.wantTerm, tc.wantArt)
			}
		})
	}
}

// A music video much longer than the source's track (Ditto side A, 334s vs
// 185s) must stay none; name and artist matching isn't enough to force it.
func TestLRCLIBLongVideoStaysNone(t *testing.T) {
	l, _ := lrclib(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/get" {
			http.NotFound(w, r)
			return
		}
		reply(w, []record{{
			TrackName: "Ditto", ArtistName: "NewJeans", Duration: 185,
			SyncedLyrics: "[00:01.00]Ditto\n",
		}})
	})
	q := Query{
		ID: "youtube:ditto-side-a", Name: CleanTitle("NewJeans - Ditto (Official Music Video)"),
		Artist: "NewJeans", Title: "NewJeans - Ditto (Official Music Video)", Duration: 334 * time.Second,
	}
	lines, err := findLines(t, l, q)
	if err != nil || len(lines) != 0 {
		t.Fatalf("found %+v, %v", lines, err)
	}
}
