package lyrics

import (
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	opencc "github.com/yanmingcao/opencc-go"
)

// openccT2S is OpenCC's t2s configuration with the text dictionaries of
// the Go port, which are embedded in the binary (no data files at runtime).
const openccT2S = `{"name":"t2s","segmentation":{"type":"mmseg","dict":{"type":"text","file":"TSPhrases.txt"}},"conversion_chain":[{"dict":{"type":"group","dicts":[{"type":"text","file":"TSPhrases.txt"},{"type":"text","file":"TSCharacters.txt"}]}}]}`

// toSimplified is OpenCC's Traditional to Simplified converter, built once:
// its dictionaries are embedded in the binary and a build takes a moment.
var toSimplified = sync.OnceValue(func() *opencc.SimpleConverter {
	c, err := opencc.NewSimpleConverterFromData([]byte(openccT2S))
	if err != nil {
		return nil // matching still works, only across scripts it won't
	}
	return c
})

// normMatch normalizes text for containment checks: full-width characters
// become half-width, Traditional Chinese becomes Simplified, case is
// folded, and everything that isn't a letter or digit becomes a space.
func normMatch(s string) string {
	s = widthFold(s)
	if c := toSimplified(); c != nil {
		s = c.Convert(s)
	}
	s = strings.ToLower(s)
	var b strings.Builder
	space := false
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) {
			if space && b.Len() > 0 {
				b.WriteByte(' ')
			}
			space = false
			b.WriteRune(r)
			continue
		}
		space = true
	}
	return b.String()
}

// widthFold turns full-width ASCII and the ideographic space into their
// ASCII forms, as "ＭＹ ＦＩＲＳＴ ＳＴＯＲＹ".
func widthFold(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\u3000':
			b.WriteByte(' ')
		case r >= '\uff01' && r <= '\uff5e':
			b.WriteRune(r - 0xfee0)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// scriptClass is a writing system that a mixed-script fragment is split by.
// Han, kana and Hangul are one class: Japanese mixes kanji and kana, so
// splitting those would break names like 残酷な天使のテーゼ.
type scriptClass int

const (
	scriptNone scriptClass = iota
	scriptCJK
	scriptLatin
	scriptCyrillic
	scriptOther
)

func scriptOf(r rune) scriptClass {
	switch {
	case r == '\u30fc' || r == '\u3005':
		// The prolonged sound mark and the ideographic iteration mark are
		// part of Japanese names, as in 残酷な天使のテーゼ and 日日.
		return scriptCJK
	case isCJK(r):
		return scriptCJK
	case unicode.Is(unicode.Latin, r):
		return scriptLatin
	case unicode.Is(unicode.Cyrillic, r):
		return scriptCyrillic
	case unicode.IsLetter(r):
		return scriptOther
	default:
		return scriptNone
	}
}

// scriptRuns splits text into runs of one script class, as
// "大風吹 Simon Says" into 大風吹 and Simon Says. Spaces, digits and
// punctuation stay inside the run, so "No Party For Cao Dong",
// "Bling-Bang-Bang-Born" and "24K Magic" stay whole; leading/trailing
// punctuation is trimmed. A number at the start of a run starts a Latin run.
func scriptRuns(s string) []string {
	var out []string
	var cur strings.Builder
	class := scriptNone
	flush := func() {
		if t := trimScriptRun(cur.String()); t != "" {
			out = append(out, t)
		}
		cur.Reset()
		class = scriptNone
	}
	for _, r := range s {
		c := scriptOf(r)
		switch {
		case c == scriptNone:
			switch {
			case cur.Len() > 0:
				cur.WriteRune(r)
			case unicode.IsDigit(r):
				class = scriptLatin
				cur.WriteRune(r)
			}
		case class == scriptNone:
			class = c
			cur.WriteRune(r)
		case c == class:
			cur.WriteRune(r)
		default:
			flush()
			class = c
			cur.WriteRune(r)
		}
	}
	flush()
	return out
}

func trimScriptRun(s string) string {
	return strings.TrimFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r)
	})
}

// youtubeNear is the length window for YouTube queries. A music video often
// carries an intro, an outro or an announcement that the source's track
// doesn't, while the candidate's name and artist are already checked; so the
// window is wider than mygoify's 3 seconds, which came from Spotify's exact
// lengths. The nearest within it still wins.
const youtubeNear = 10 * time.Second

// nearFor is how far apart a track and its lyrics' track may be.
func nearFor(q Query) time.Duration {
	if q.Title != "" {
		return youtubeNear
	}
	return near
}

// confirmed reports whether p can be the lyrics of q: both its name and one
// of its artists are in the video's title and channel name. q must carry a
// raw Title, which only YouTube queries do; Spotify-shaped queries keep
// mygoify's length-only matching.
func confirmed(p pick, q Query) bool {
	hay := normMatch(strings.TrimSpace(q.Title + " " + q.Artist))
	if hay == "" {
		return false
	}
	name := normMatch(p.Name)
	if !plausibleName(name) || !containsName(hay, name) {
		return false
	}
	return artistConfirmed(p.Artist, hay)
}

// matchTokens splits normalized text into words and CJK characters. CJK is
// written without spaces, so each character is a token; Latin and other
// scripts stay whole words. This lets a Latin name match only as a whole
// word ("Sun" is not in "Sunday Morning") while CJK names still match as a
// run of characters.
func matchTokens(s string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for _, r := range s {
		switch {
		case isCJK(r):
			flush()
			out = append(out, string(r))
		case unicode.IsSpace(r):
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return out
}

// containsName reports whether name occurs in hay as a run of normalized
// tokens: whole words for Latin, a run of characters for CJK.
func containsName(hay, name string) bool {
	nameTokens := matchTokens(name)
	if len(nameTokens) == 0 {
		return false
	}
	hayTokens := matchTokens(hay)
	for i := 0; i+len(nameTokens) <= len(hayTokens); i++ {
		match := true
		for j := range nameTokens {
			if hayTokens[i+j] != nameTokens[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// plausibleName rejects one-letter Latin names, which would match almost any
// title. A single CJK character, as 唱, is a real song name.
func plausibleName(name string) bool {
	if name == "" {
		return false
	}
	if utf8.RuneCountInString(name) > 1 {
		return true
	}
	for _, r := range name {
		return isCJK(r)
	}
	return false
}

// artistConfirmed checks the whole credit, then each artist of a
// collaboration: "A / B" is confirmed when A or B appears.
func artistConfirmed(credit, hay string) bool {
	credit = strings.TrimSpace(credit)
	if credit == "" {
		return false
	}
	if full := normMatch(credit); utf8.RuneCountInString(full) >= 2 && strings.Contains(hay, full) {
		return true
	}
	for _, part := range splitArtists(credit) {
		name := normMatch(part)
		if utf8.RuneCountInString(name) < 2 {
			continue
		}
		if strings.Contains(hay, name) {
			return true
		}
	}
	// A source may credit both scripts in one name, as
	// "No Party for Cao Dong (草東沒有派對)"; either run appearing is enough.
	for _, run := range scriptRuns(credit) {
		name := normMatch(run)
		if utf8.RuneCountInString(name) < 2 {
			continue
		}
		if strings.Contains(hay, name) {
			return true
		}
	}
	return false
}

// artistSeparators are how sources join collaborators ("A / B", "A & B",
// "A feat. B"). A single artist name with one of these inside is also tried
// whole by artistConfirmed first.
var artistSeparators = regexp.MustCompile(`(?i)\s*(?:/|,|，|、|&|;|；|\bfeat\.?\b|\bfeaturing\b|\bwith\b|\bx\b)\s*`)

func splitArtists(credit string) []string {
	parts := artistSeparators.Split(credit, -1)
	out := parts[:0]
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// titleSeparators split "Artist - Song", "Song / Artist", "Artist | Song"
// and the like, without any list of artists or songs.
var titleSeparators = regexp.MustCompile(`\s+(?:-|–|—|/|\||:)\s+`)

// quoted are the brackets YouTube titles put the song in: YOASOBI「群青」.
var quoted = regexp.MustCompile(`[「『〈《]([^」』〉》]+)[」』〉》]`)

// maxSearchNames is how many search terms one source may try for a video,
// keeping a bilingual title from turning into many upstream searches.
const maxSearchNames = 6

// titleVariants returns the search terms a cleaned title may be found by:
// bracketed names first, then the script runs of its separator pieces
// (shortest first, as a song name is usually shorter than the artist or the
// video label), then the whole pieces and finally the exact cleaned title.
// At most maxSearchNames are returned, each once when normalized.
func titleVariants(name string) []string {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	var raw []string
	add := func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			raw = append(raw, s)
		}
	}
	for _, m := range quoted.FindAllStringSubmatch(name, -1) {
		add(m[1])
	}
	pieces := titleSeparators.Split(name, -1)
	var runs []string
	for _, p := range pieces {
		runs = append(runs, scriptRuns(p)...)
	}
	sort.SliceStable(runs, func(i, j int) bool {
		return utf8.RuneCountInString(runs[i]) < utf8.RuneCountInString(runs[j])
	})
	for _, r := range runs {
		add(r)
	}
	sort.SliceStable(pieces, func(i, j int) bool {
		return utf8.RuneCountInString(pieces[i]) < utf8.RuneCountInString(pieces[j])
	})
	for _, p := range pieces {
		add(p)
	}
	add(name)
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, maxSearchNames)
	for _, s := range raw {
		k := normMatch(s)
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, s)
		if len(out) == maxSearchNames {
			break
		}
	}
	return out
}

// searchNames is what a source searches for: a YouTube title's cleaned form
// and its likely song-name pieces, else mygoify's name and name without
// what Spotify adds to it.
func searchNames(q Query) []string {
	if q.Title != "" {
		return titleVariants(q.Name)
	}
	names := []string{q.Name}
	if bare := bareName(q.Name); bare != q.Name {
		names = append(names, bare)
	}
	return names
}

// searchKeyword builds the keyword NetEase and QQ Music are searched with.
// A YouTube channel is often a label rather than the artist, so it is only
// added when the title doesn't already name it; verification filters out
// what a noisy channel brings in.
func searchKeyword(q Query, name string) string {
	name = strings.TrimSpace(name)
	artist := searchArtist(q)
	if artist == "" {
		return name
	}
	if q.Title != "" && strings.Contains(normMatch(name), normMatch(artist)) {
		return name
	}
	return strings.TrimSpace(name + " " + artist)
}

// searchArtist is the artist term a query is searched with. A channel often
// mixes scripts, as "草東沒有派對 No Party For Cao Dong" or "周杰倫 Jay Chou";
// the shortest script run is the likely artist name, and the no-artist
// fallback in LRCLIB covers the rest. One-script names are unchanged.
func searchArtist(q Query) string {
	artist := strings.TrimSpace(q.Artist)
	if artist == "" {
		return ""
	}
	runs := scriptRuns(artist)
	if len(runs) < 2 {
		return artist
	}
	sort.SliceStable(runs, func(i, j int) bool {
		return utf8.RuneCountInString(runs[i]) < utf8.RuneCountInString(runs[j])
	})
	for _, r := range runs {
		if utf8.RuneCountInString(normMatch(r)) >= 2 {
			return r
		}
	}
	return artist
}
