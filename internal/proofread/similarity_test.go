package proofread

import (
	"math"
	"testing"
)

func TestSimilarity(t *testing.T) {
	tests := []struct {
		name, a, b string
		want       float64
	}{
		{"identical", "abc", "abc", 1.0},
		{"one char differs", "abc", "abd", 2.0 * 2 / 6},
		{"one empty", "", "abc", 0},
		{"both empty", "", "", 1},
		{"japanese", "今日は", "今日わ", 2.0 * 2 / 6},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Similarity(tt.a, tt.b); math.Abs(got-tt.want) > 1e-9 {
				t.Fatalf("Similarity(%q, %q) = %v, want %v", tt.a, tt.b, got, tt.want)
			}
		})
	}
}
