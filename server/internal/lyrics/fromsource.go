package lyrics

import (
	"sort"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/source"
)

// FromSource turns the lyrics a source has of its own into lines: those it
// gives as lines, or else its LRC.
func FromSource(l *source.Lyrics) []Line {
	if len(l.Lines) == 0 {
		return Build(l.LRC, l.Translation, "")
	}
	ms := func(n int64) time.Duration { return time.Duration(n) * time.Millisecond }
	out := make([]Line, 0, len(l.Lines))
	for _, from := range l.Lines {
		if from.Text == "" {
			continue
		}
		line := Line{At: ms(from.StartMS), End: ms(from.EndMS), Text: from.Text, Translation: from.Translation, Timed: len(from.Words) > 0}
		for _, w := range from.Words {
			line.Words = append(line.Words, Word{Text: w.Text, Start: ms(w.StartMS), End: ms(w.EndMS)})
		}
		out = append(out, line)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At < out[j].At })
	for i := range out {
		if out[i].End <= out[i].At {
			// As Build has it: a line lasts until the next, the last for a while.
			out[i].End = out[i].At + 5*time.Second
			if i+1 < len(out) {
				out[i].End = out[i+1].At
			}
		}
		if !out[i].Timed {
			out[i].Words = SpreadWords(out[i].Text, out[i].At, out[i].End)
		}
	}
	return out
}
