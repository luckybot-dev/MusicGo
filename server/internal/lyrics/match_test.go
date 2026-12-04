// MusicGo: tests for matching a YouTube title and channel to a source's
// song name and artist, and for cleaning YouTube titles.
package lyrics

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// Real YouTube titles from the categories MusicGo rooms play, plus the
// lookalikes that must not match: covers, live takes and same-name songs by
// other artists.
func TestConfirmedYouTubeTitles(t *testing.T) {
	cases := []struct {
		name string
		q    Query
		p    pick
		want bool
	}{
		{
			name: "华语 official MV, traditional channel",
			q:    Query{Title: "周杰伦 - 晴天 (Official Music Video)", Artist: "周杰倫 Jay Chou"},
			p:    pick{Name: "晴天", Artist: "周杰伦"},
			want: true,
		},
		{
			name: "华语, traditional title and simplified credit",
			q:    Query{Title: "周杰倫 - 晴天", Artist: "JAY CHOU"},
			p:    pick{Name: "晴天", Artist: "周杰伦"},
			want: true,
		},
		{
			name: "J-pop, song in Japanese brackets",
			q:    Query{Title: "YOASOBI「群青」Official Music Video", Artist: "YOASOBI"},
			p:    pick{Name: "群青", Artist: "YOASOBI"},
			want: true,
		},
		{
			name: "Vocaloid, producer channel",
			q:    Query{Title: "【初音ミク】千本桜【オリジナルPV】", Artist: "黒うさP"},
			p:    pick{Name: "千本桜", Artist: "黒うさP"},
			want: true,
		},
		{
			name: "K-pop, M/V suffix",
			q:    Query{Title: "BLACKPINK - 'How You Like That' M/V", Artist: "BLACKPINK"},
			p:    pick{Name: "How You Like That", Artist: "BLACKPINK"},
			want: true,
		},
		{
			name: "rock, official video",
			q:    Query{Title: "Radiohead - Creep (Official Video)", Artist: "Radiohead"},
			p:    pick{Name: "Creep", Artist: "Radiohead"},
			want: true,
		},
		{
			name: "Russian, different case",
			q:    Query{Title: "Кино - Группа крови (Official Video)", Artist: "КИНО"},
			p:    pick{Name: "Группа крови", Artist: "Кино"},
			want: true,
		},
		{
			name: "anime song, traditional title",
			q:    Query{Title: "LiSA - 紅蓮華 / THE FIRST TAKE", Artist: "LiSA"},
			p:    pick{Name: "紅蓮華", Artist: "LiSA"},
			want: true,
		},
		{
			name: "full-width letters",
			q:    Query{Title: "ＭＹ ＦＩＲＳＴ ＳＴＯＲＹ - 不可逆リプレイス", Artist: "ＭＹ ＦＩＲＳＴ ＳＴＯＲＹ"},
			p:    pick{Name: "不可逆リプレイス", Artist: "MY FIRST STORY"},
			want: true,
		},
		{
			name: "bilingual artist credit",
			q:    Query{Title: "草東沒有派對 No Party For Cao Dong - 大風吹 Simon Says", Artist: "草東沒有派對 No Party For Cao Dong"},
			p:    pick{Name: "大風吹", Artist: "No Party for Cao Dong (草東沒有派對)"},
			want: true,
		},
		{
			name: "collaboration credit, one artist in the title",
			q:    Query{Title: "Lady Gaga - Rain On Me (Official Video)", Artist: "Lady Gaga"},
			p:    pick{Name: "Rain On Me", Artist: "Lady Gaga / Ariana Grande"},
			want: true,
		},
		{
			name: "cover by someone else",
			q:    Query{Title: "晴天 (Cover by 小明的房间)", Artist: "小明的房间"},
			p:    pick{Name: "晴天", Artist: "周杰伦"},
			want: false,
		},
		{
			name: "live take by another artist",
			q:    Query{Title: "五月天 - 晴天 (Live)", Artist: "五月天"},
			p:    pick{Name: "晴天", Artist: "周杰伦"},
			want: false,
		},
		{
			name: "same-name song by another artist",
			q:    Query{Title: "Adele - Hello (Official Video)", Artist: "Adele"},
			p:    pick{Name: "Hello", Artist: "Lionel Richie"},
			want: false,
		},
		{
			name: "artist is there, song is not",
			q:    Query{Title: "周杰伦 - 七里香", Artist: "周杰伦"},
			p:    pick{Name: "晴天", Artist: "周杰伦"},
			want: false,
		},
		{
			name: "Latin short name is not a prefix of a longer word",
			q:    Query{Title: "Sunday Morning (Official Video)", Artist: "Sunday"},
			p:    pick{Name: "Sun", Artist: "Sunday"},
			want: false,
		},
		{
			name: "Latin short name as a whole word",
			q:    Query{Title: "Sun - Official Video", Artist: "Sun"},
			p:    pick{Name: "Sun", Artist: "Sun"},
			want: true,
		},
		{
			name: "Latin word glued to CJK",
			q:    Query{Title: "米津玄師Lemon (Official Video)", Artist: "米津玄師"},
			p:    pick{Name: "Lemon", Artist: "米津玄師"},
			want: true,
		},
		{
			name: "one-letter Latin name would match anything",
			q:    Query{Title: "A - B", Artist: "C"},
			p:    pick{Name: "A", Artist: "B"},
			want: false,
		},
		{
			name: "one-character artist credit is too weak",
			q:    Query{Title: "周杰伦 - 晴天", Artist: "周杰伦"},
			p:    pick{Name: "晴天", Artist: "周"},
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := confirmed(tc.p, tc.q); got != tc.want {
				t.Errorf("confirmed(%q by %q in %q by %q) = %v, want %v",
					tc.p.Name, tc.p.Artist, tc.q.Title, tc.q.Artist, got, tc.want)
			}
		})
	}
}

// A query without a raw YouTube title keeps mygoify's length-only matching,
// as the ported tests and any non-YouTube source pass those.
func TestConfirmedLeavesOtherQueriesAlone(t *testing.T) {
	q := Query{Name: "春日影", Artist: "MyGO!!!!!"}
	p := pick{Name: "春日影", Artist: "Someone Else"}
	if !matchesAny(p, q) {
		t.Fatal("a query without a Title was checked, unlike mygoify")
	}
}

// matchesAny is nearestOf with a single pick: the query has no Title, so
// the pick is considered whatever its artist.
func matchesAny(p pick, q Query) bool {
	p.HasLyrics, p.Length = true, q.Duration
	return nearestOf([]pick{p}, q, near) == 0
}

func TestContainsName(t *testing.T) {
	cases := []struct {
		hay, name string
		want      bool
	}{
		{"sunday morning official video sunday", "sun", false},
		{"sun sunday morning", "sun", true},
		{"ado唱 official video ado", "ado", true},
		{"米津玄師lemon official video 米津玄師", "lemon", true},
		{"周杰伦 晴天", "晴天", true},
		{"周杰伦 雨天", "晴天", false},
		{"bling bang bang born", "bang bang", true},
		{"blingbangbangborn", "bang bang", false},
		{"группа крови official video кино", "группа крови", true},
		{"группа крови", "крови", true},
		{"", "sun", false},
		{"sun", "", false},
	}
	for _, tc := range cases {
		if got := containsName(tc.hay, tc.name); got != tc.want {
			t.Errorf("containsName(%q, %q) = %v, want %v", tc.hay, tc.name, got, tc.want)
		}
	}
}

func TestCleanTitle(t *testing.T) {
	cases := map[string]string{
		"Car Bomb - Scattered Sprites (Official Music Video)": "Car Bomb - Scattered Sprites",
		"【MV】周杰伦 - 晴天【高清】":                                    "周杰伦 - 晴天",
		"周杰伦 - 晴天 (Official Music Video) [HD]":                "周杰伦 - 晴天",
		"Song - Official Music Video":                         "Song",
		"Radiohead - Creep [Remastered 2017]":                 "Radiohead - Creep",
		"Adele - Hello (Live at the Royal Albert Hall)":       "Adele - Hello",
		"Artist - Song (feat. Someone)":                       "Artist - Song",
		"Artist - Song (2019 Remaster)":                       "Artist - Song",
		"Artist - Song (Album Version)":                       "Artist - Song",
		"Artist - Song - Remastered 2011":                     "Artist - Song",
		"Artist - Song - Live":                                "Artist - Song",
		"Artist - Song (MV)":                                  "Artist - Song",
		"Artist - Song | Official Video":                      "Artist - Song",
		"Artist - Song (Lyrics)":                              "Artist - Song",
		"Artist - Song (Color Coded Lyrics)":                  "Artist - Song",
		"Artist - Song (Official Audio)":                      "Artist - Song",
		"Artist - Song (Official)":                            "Artist - Song",
		"Artist - Song (HD)":                                  "Artist - Song",
		"Artist - Song HD":                                    "Artist - Song",
		"Artist - Song (Clean)":                               "Artist - Song",
		"Artist - Song (Explicit)":                            "Artist - Song",
		"Official Video":                                      "Official Video", // never empty
	}
	for in, want := range cases {
		if got := CleanTitle(in); got != want {
			t.Errorf("CleanTitle(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTitleVariants(t *testing.T) {
	cases := map[string]string{
		"Ado - 唱":                     "唱",
		"YOASOBI「群青」":                 "群青",
		"LiSA - 紅蓮華 / THE FIRST TAKE": "紅蓮華",
		"周杰伦 - 晴天":                    "晴天",
	}
	for in, want := range cases {
		got := titleVariants(in)
		found := false
		for _, v := range got {
			if v == want {
				found = true
			}
		}
		if !found {
			t.Errorf("titleVariants(%q) = %q, want one of them to be %q", in, got, want)
		}
	}
	if got := titleVariants("   "); len(got) != 0 {
		t.Errorf("titleVariants of blank = %q", got)
	}
}

func TestNormalizeMatch(t *testing.T) {
	same := [][2]string{
		{"周杰倫", "周杰伦"},
		{"ＭＹ ＦＩＲＳＴ ＳＴＯＲＹ", "my first story"},
		{"BLACKPINK", "blackpink"},
		{"Bling-Bang-Bang-Born", "bling bang bang born"},
	}
	for _, pair := range same {
		if a, b := normMatch(pair[0]), normMatch(pair[1]); a != b {
			t.Errorf("normMatch(%q) = %q, normMatch(%q) = %q", pair[0], a, pair[1], b)
		}
	}
}

func TestSearchKeyword(t *testing.T) {
	q := Query{Title: "YOASOBI「群青」", Name: "YOASOBI「群青」", Artist: "YOASOBI"}
	if got := searchKeyword(q, "群青"); got != "群青 YOASOBI" {
		t.Errorf("keyword = %q", got)
	}
	if got := searchKeyword(q, "YOASOBI「群青」"); strings.Count(got, "YOASOBI") != 1 {
		t.Errorf("keyword repeats the channel: %q", got)
	}
	// Spotify-shaped queries are searched exactly as mygoify did.
	if got := searchKeyword(Query{Name: "春日影", Artist: "MyGO!!!!!"}, "春日影"); got != "春日影 MyGO!!!!!" {
		t.Errorf("keyword = %q", got)
	}
}

// A YouTube-shaped LRCLIB query searches the cleaned title's pieces, then
// keeps only a candidate whose name and artist are in the video; a video
// length seven seconds off the source's track is still near, as music
// videos often have an intro or an outro.
func TestLRCLIBYouTubeTitle(t *testing.T) {
	l, _ := lrclib(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/get" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("track_name") == "晴天" {
			reply(w, []record{
				{TrackName: "晴天", ArtistName: "五月天", Duration: 269, SyncedLyrics: "[00:01.00]别人的晴天\n"},
				{TrackName: "晴天", ArtistName: "周杰伦", Duration: 276, SyncedLyrics: "[00:01.00]故事的小黄花\n"},
			})
			return
		}
		reply(w, []record{})
	})
	q := Query{
		ID: "youtube:abc", Name: CleanTitle("周杰伦 - 晴天 (Official Music Video)"),
		Artist: "周杰倫 Jay Chou", Title: "周杰伦 - 晴天 (Official Music Video)", Duration: 269 * time.Second,
	}
	lines, err := findLines(t, l, q)
	if err != nil || len(lines) != 1 || lines[0].Text != "故事的小黄花" {
		t.Fatalf("found %+v, %v", lines, err)
	}
	// The same 7-second gap without a raw YouTube title (mygoify's Spotify
	// queries) stays outside its 3-second window.
	if got := nearFor(Query{Name: "晴天", Artist: "周杰伦"}); got != near {
		t.Errorf("non-YouTube near = %v, want %v", got, near)
	}
}
