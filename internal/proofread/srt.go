// Package proofread proofreads Japanese subtitles with a local LLM. This
// file holds the SRT model: parsing and writing that keeps timing lines
// verbatim so a proofread file differs from the original only in text.
package proofread

import (
	"errors"
	"strconv"
	"strings"
)

// Cue is one subtitle entry. Timing is the raw timing line (for example
// "00:00:01,000 --> 00:00:02,500"), kept verbatim so times are never
// reformatted.
type Cue struct {
	Index  int
	Timing string
	Lines  []string
}

// Text returns the cue's lines joined with a single space, which is what
// the model sees.
func (c Cue) Text() string {
	return strings.Join(c.Lines, " ")
}

// File is a parsed SRT file plus the formatting flags needed to write it
// back byte-for-byte.
type File struct {
	Cues            []Cue
	BOM             bool
	CRLF            bool
	TrailingNewline bool
}

const utf8BOM = "\xef\xbb\xbf"

// ParseSRT parses SRT data. Blocks without a timing line are skipped; an
// error is returned only when no cue parses.
func ParseSRT(data []byte) (File, error) {
	s := string(data)
	var f File
	if strings.HasPrefix(s, utf8BOM) {
		f.BOM = true
		s = strings.TrimPrefix(s, utf8BOM)
	}
	if strings.Contains(s, "\r\n") {
		f.CRLF = true
		s = strings.ReplaceAll(s, "\r\n", "\n")
	}
	f.TrailingNewline = strings.HasSuffix(s, "\n")

	var block []string
	flush := func() {
		if c, ok := parseBlock(block); ok {
			f.Cues = append(f.Cues, c)
		}
		block = block[:0]
	}
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		block = append(block, line)
	}
	flush()

	if len(f.Cues) == 0 {
		return File{}, errors.New("no subtitle cues found")
	}
	return f, nil
}

// parseBlock turns one blank-line-delimited block into a cue. The timing
// line is the first or second line; a numeric line before it is the index.
func parseBlock(lines []string) (Cue, bool) {
	for i := 0; i < len(lines) && i < 2; i++ {
		if !strings.Contains(lines[i], "-->") {
			continue
		}
		c := Cue{Timing: lines[i], Lines: append([]string(nil), lines[i+1:]...)}
		if i == 1 {
			n, err := strconv.Atoi(strings.TrimSpace(lines[0]))
			if err != nil {
				return Cue{}, false
			}
			c.Index = n
		}
		return c, true
	}
	return Cue{}, false
}

// WriteSRT serialises f, restoring the BOM, line endings and trailing
// newline recorded at parse time.
func WriteSRT(f File) []byte {
	var b strings.Builder
	for i, c := range f.Cues {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(strconv.Itoa(c.Index))
		b.WriteString("\n")
		b.WriteString(c.Timing)
		for _, l := range c.Lines {
			b.WriteString("\n")
			b.WriteString(l)
		}
		b.WriteString("\n")
	}
	out := b.String()
	if !f.TrailingNewline {
		out = strings.TrimSuffix(out, "\n")
	}
	if f.CRLF {
		out = strings.ReplaceAll(out, "\n", "\r\n")
	}
	if f.BOM {
		out = utf8BOM + out
	}
	return []byte(out)
}
