package proofread

import (
	"bytes"
	"testing"
)

func TestParseWriteRoundTripBOMCRLF(t *testing.T) {
	in := []byte("\xef\xbb\xbf1\r\n00:00:01,000 --> 00:00:02,500\r\nこんにちは\r\n\r\n2\r\n00:00:03,000 --> 00:00:04,000\r\nさようなら")
	f, err := ParseSRT(in)
	if err != nil {
		t.Fatal(err)
	}
	if !f.BOM || !f.CRLF || f.TrailingNewline {
		t.Fatalf("flags = %+v", f)
	}
	if len(f.Cues) != 2 || f.Cues[1].Index != 2 || f.Cues[0].Timing != "00:00:01,000 --> 00:00:02,500" {
		t.Fatalf("cues = %+v", f.Cues)
	}
	if got := WriteSRT(f); !bytes.Equal(got, in) {
		t.Fatalf("round trip mismatch:\n%q\n%q", got, in)
	}
}

func TestParseRoundTripTrailingNewlineLF(t *testing.T) {
	in := []byte("1\n00:00:01,000 --> 00:00:02,000\na\n\n2\n00:00:02,000 --> 00:00:03,000\nb\n")
	f, err := ParseSRT(in)
	if err != nil {
		t.Fatal(err)
	}
	if got := WriteSRT(f); !bytes.Equal(got, in) {
		t.Fatalf("round trip mismatch: %q", got)
	}
}

func TestParseKeepsMultiLineCue(t *testing.T) {
	f, err := ParseSRT([]byte("1\n00:00:01,000 --> 00:00:02,000\n一行目\n二行目\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Cues) != 1 || len(f.Cues[0].Lines) != 2 {
		t.Fatalf("cues = %+v", f.Cues)
	}
	if got := f.Cues[0].Text(); got != "一行目 二行目" {
		t.Fatalf("Text() = %q", got)
	}
}

func TestParseRejectsGarbage(t *testing.T) {
	if _, err := ParseSRT([]byte("this is not\nan srt file\n")); err == nil {
		t.Fatal("expected error")
	}
}
