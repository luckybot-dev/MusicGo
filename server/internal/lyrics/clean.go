// MusicGo: title cleaning for YouTube videos, following the rules of
// @web-scrobbler/metadata-filter v3.3.0 (MIT, https://github.com/web-scrobbler/metadata-filter).
// The rules are re-expressed here instead of calling JavaScript; the few
// MusicGo additions are marked. No song, artist or genre names are listed:
// these rules only remove the labels YouTube adds around a title.
package lyrics

import (
	"regexp"
	"strings"
)

type cleanRule struct {
	re  *regexp.Regexp
	to  string
	all bool // replace every match, as JavaScript's /g does
}

func applyCleanRules(s string, rules []cleanRule) string {
	for _, r := range rules {
		if r.all {
			s = r.re.ReplaceAllString(s, r.to)
			continue
		}
		s = replaceOnce(r.re, s, r.to)
	}
	return s
}

// replaceOnce replaces the first match of re, expanding $1 etc. as Go's
// ReplaceAllString does. metadata-filter's rules without /g replace once.
func replaceOnce(re *regexp.Regexp, s, to string) string {
	m := re.FindStringSubmatchIndex(s)
	if m == nil {
		return s
	}
	repl := re.ExpandString(nil, to, s, m)
	return s[:m[0]] + string(repl) + s[m[1]:]
}

// Rules transcribed from @web-scrobbler/metadata-filter v3.3.0's
// dist/filter.esm.js. Character classes with a literal "(" or "[" were
// written out, and \uXXXX escapes became Go escapes; behavior is otherwise
// the same.
var (
	cleanExplicitRules = []cleanRule{
		{re: regexp.MustCompile(`(?i)\s[([]Explicit(\sVersion)?[)\]]`), to: ""},
		{re: regexp.MustCompile(`(?i)\s[([]Clean(\sVersion)?[)\]]`), to: ""},
	}
	featureRules = []cleanRule{
		{re: regexp.MustCompile(`(?i)\s[([]feat. .+[)\]]`), to: ""},
		{re: regexp.MustCompile(`(?i)\s(feat. .+)`), to: ""},
	}
	liveRules = []cleanRule{
		{re: regexp.MustCompile(`(?i)\s-\sLive(\s.+)?$`), to: ""},
		{re: regexp.MustCompile(`(?i)\s[([]Live[)\]]$`), to: ""},
	}
	remasteredRules = []cleanRule{
		{re: regexp.MustCompile(`(?i)\s/\sRemastered[^)\]]*`), to: ""},
		{re: regexp.MustCompile(`(?i)\s[([].*Re-?master(ed)?.*[)\]]$`), to: ""},
		{re: regexp.MustCompile(`(?i)\s-\s\d{4}(\s-)?\s.*(Re)?-?master(ed)?.*$`), to: ""},
		{re: regexp.MustCompile(`(?i)\s-\sRe-?master(ed)?.*$`), to: ""},
		{re: regexp.MustCompile(`(?i)\s\[Remastered\]\s\(Remastered\sVersion\)$`), to: ""},
	}
	versionRules = []cleanRule{
		{re: regexp.MustCompile(`(?i)\s[([]Album Version[)\]]$`), to: ""},
		{re: regexp.MustCompile(`(?i)\s[([]LP Version[)\]]$`), to: ""},
		{re: regexp.MustCompile(`(?i)\s[([]Re-?recorded[)\]]$`), to: ""},
		{re: regexp.MustCompile(`(?i)\s[([]Single Version[)\]]$`), to: ""},
		{re: regexp.MustCompile(`(?i)\s[([]Radio Edit[)\]]$`), to: ""},
		{re: regexp.MustCompile(`(?i)\s[-\(\[]\s?Edit[)\]]?`), to: ""},
		{re: regexp.MustCompile(`(?i)\s-\sMono Version$`), to: ""},
		{re: regexp.MustCompile(`(?i)\s-\sStereo Version$`), to: ""},
		{re: regexp.MustCompile(`(?i)\s\(Deluxe Edition\)$`), to: ""},
		{re: regexp.MustCompile(`(?i)\s[([]Expanded.*[)\]]$`), to: ""},
		{re: regexp.MustCompile(`(?i)\s-\sExpanded Edition$`), to: ""},
		{re: regexp.MustCompile(`(?i)\s[([]Bonus Track Edition[)\]]`), to: ""},
		{re: regexp.MustCompile(`(?i)\s[([]\d+th\sAnniversary.*[)\]]`), to: ""},
		{re: regexp.MustCompile(`(?i)\s-\sOriginal$`), to: ""},
		{re: regexp.MustCompile(`(?i)\s-\sOriginal.*Version(\s\d{4})?$`), to: ""},
		{re: regexp.MustCompile(`(?i)\s[-\(\[]\s?Video Version[)\]]?`), to: ""},
		{re: regexp.MustCompile(`(?i)\s[-\(\[]\s?Platinum Collection Version[)\]]?`), to: ""},
		{re: regexp.MustCompile(`(?i)\s[-\(\[]\s?From ".*".*[)\]]?`), to: ""},
	}
	// YouTube's own labels, from metadata-filter's
	// YOUTUBE_TRACK_FILTER_RULES and TRIM_SYMBOLS_FILTER_RULES.
	youtubeRules = []cleanRule{
		{re: regexp.MustCompile(`\*+\s?\S+\s?\*+$`), to: ""},
		{re: regexp.MustCompile(`\[[^\]]+\]`), to: "", all: true},
		{re: regexp.MustCompile(`【[^】]+】`), to: "", all: true},
		{re: regexp.MustCompile(`（[^）]+）`), to: "", all: true},
		{re: regexp.MustCompile(`(?i)\([^)]*version\)$`), to: ""},
		{re: regexp.MustCompile(`(?i)\.(avi|wmv|mpg|mpeg|flv)$`), to: ""},
		{re: regexp.MustCompile(`(?i)\(.*lyrics?\s*(video)?\)`), to: ""},
		{re: regexp.MustCompile(`(?i)\((of+icial\s*)?(track\s*)?stream\)`), to: ""},
		{re: regexp.MustCompile(`(?i)\((of+icial\s*)?(track\s*)?visuali[sz]er\)`), to: ""},
		{re: regexp.MustCompile(`(?i)\((of+icial\s*)?((music|hd)\s*)?(video|audio)\)`), to: ""},
		{re: regexp.MustCompile(`(?i)-\s(of+icial\s*)?(music\s*)?(video|audio)$`), to: ""},
		{re: regexp.MustCompile(`(?i)\(.*?original\s*(video|song)\)`), to: ""},
		{re: regexp.MustCompile(`(?i)\(.*Album\sTrack\)`), to: ""},
		{re: regexp.MustCompile(`(?i)\(\s*of+icial\s*\)`), to: ""},
		{re: regexp.MustCompile(`(?i)\(\s*[0-9]{4}\s*\)`), to: ""},
		{re: regexp.MustCompile(`\(\s*(HD|HQ)\s*\)$`), to: ""},
		{re: regexp.MustCompile(`(HD|HQ)\s?$`), to: ""},
		{re: regexp.MustCompile(`(?i)(vid[ée]o)?\s?clip\sof+ici[ae]l`), to: ""},
		{re: regexp.MustCompile(`(?i)of+iziel+es\s*video`), to: ""},
		{re: regexp.MustCompile(`(?i)vid[ée]o\s?clip`), to: ""},
		{re: regexp.MustCompile(`(?i)\sclip`), to: ""},
		{re: regexp.MustCompile(`(?i)full\s*album`), to: ""},
		{re: regexp.MustCompile(`(?i)\(live.*?\)$`), to: ""},
		{re: regexp.MustCompile(`(?i)\|.*$`), to: ""},
		{re: regexp.MustCompile(`^(?:.*\s)?("(.{5,})")(?:\s.*)?$`), to: "$1"},
		{re: regexp.MustCompile(`^(?:.*\s)?('(.{5,})')(?:\s.*)?$`), to: "$1"},
		{re: regexp.MustCompile(`(?i)\(.*[0-9]{1,2}/[0-9]{1,2}/[0-9]{2,4}.*\)`), to: ""},
		{re: regexp.MustCompile(`(?i)sub\s*español`), to: ""},
		{re: regexp.MustCompile(`(?i)\s\(Letra\)`), to: ""},
		{re: regexp.MustCompile(`(?i)\s\(En\svivo\)`), to: ""},
		{re: regexp.MustCompile(`\(+\s*\)+`), to: ""},
		{re: regexp.MustCompile(`^[/,:;~\s"-]+`), to: ""},
		{re: regexp.MustCompile(`[/,:;~\s"-]+$`), to: ""},
	}
	// MusicGo additions: labels that often stay when YouTube puts them
	// outside brackets, as "Official Music Video" after the song. These
	// are structural labels, not names of songs or artists.
	musicgoLabelRules = []cleanRule{
		{re: regexp.MustCompile(`(?i)\s*(?:official\s*(?:music\s*)?(?:video|audio|mv|m/v)|official|music\s*video|lyric\s*video|lyrics?|mv|m/v|高音质|高畫質|高清|完整版|中文字幕|字幕版|动态歌词|動態歌詞)\s*$`), to: ""},
	}
	// MusicGo addition: MV/PV in round or square brackets, which
	// metadata-filter leaves behind.
	musicgoBracketRules = []cleanRule{
		{re: regexp.MustCompile(`(?i)\s*[\(\[]\s*(?:official\s*)?(?:mv|m/v|pv)\s*[\)\]]`), to: ""},
	}
)

// CleanTitle removes the labels YouTube adds around a title, as
// "Car Bomb - Scattered Sprites (Official Music Video)" becoming "Car Bomb -
// Scattered Sprites". It returns the input unchanged if everything was
// removed, so a track always has something to search for.
func CleanTitle(raw string) string {
	s := replaceNbsp(replaceZeroWidth(raw))
	s = replaceSmartQuotes(s)
	s = strings.TrimSpace(s)
	s = applyCleanRules(s, youtubeRules)
	s = applyCleanRules(s, musicgoBracketRules)
	s = applyCleanRules(s, cleanExplicitRules)
	s = applyCleanRules(s, featureRules)
	s = applyCleanRules(s, remasteredRules)
	s = applyCleanRules(s, versionRules)
	s = applyCleanRules(s, liveRules)
	// A label can be exposed by removing another, as "Song (Official Video
	// HD)" -> "Song HD"; a few passes settle it.
	for range 3 {
		before := s
		s = applyCleanRules(s, musicgoLabelRules)
		s = applyCleanRules(s, youtubeRules)
		s = applyCleanRules(s, musicgoBracketRules)
		if s == before {
			break
		}
	}
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return strings.TrimSpace(replaceNbsp(replaceZeroWidth(raw)))
	}
	return s
}

var artistChannelSuffixRe = regexp.MustCompile(`(?i)(?:\s*-\s*topic|\s+official\s+channel|\s+official|\s*vevo)$`)

// BuildCleanQuery produces a cleaned search query combining artist and title
// for looking up a track on external music platforms (Spotify, Apple Music, etc.).
func BuildCleanQuery(title, artist string) string {
	ct := CleanTitle(title)
	ca := strings.TrimSpace(replaceNbsp(replaceZeroWidth(artist)))
	for range 2 {
		trimmed := strings.TrimSpace(artistChannelSuffixRe.ReplaceAllString(ca, ""))
		if trimmed == "" || trimmed == ca {
			break
		}
		ca = trimmed
	}
	if ca == "" {
		return ct
	}
	if strings.Contains(ct, " - ") || strings.Contains(strings.ToLower(ct), strings.ToLower(ca)) {
		return ct
	}
	if ct == "" {
		return ca
	}
	return ca + " " + ct
}

// The zero-width, non-breaking space and quote helpers are from
// metadata-filter too.
func replaceZeroWidth(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '\u200b', '\u200c', '\u200d', '\ufeff':
			return -1
		}
		return r
	}, s)
}

func replaceNbsp(s string) string { return strings.ReplaceAll(s, "\u00a0", " ") }

func replaceSmartQuotes(s string) string {
	s = strings.ReplaceAll(s, "\u2018", "'")
	s = strings.ReplaceAll(s, "\u2019", "'")
	s = strings.ReplaceAll(s, "\u201c", "\"")
	return strings.ReplaceAll(s, "\u201d", "\"")
}
