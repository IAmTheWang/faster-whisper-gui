package proofread

// Similarity returns the Ratcliff-Obershelp similarity of a and b measured
// on runes, equal to Python's difflib.SequenceMatcher(None, a, b).ratio()
// without autojunk: 2*M/T, where M is the number of matched runes and T the
// total rune count. Two empty strings give 1.0.
func Similarity(a, b string) float64 {
	ra, rb := []rune(a), []rune(b)
	total := len(ra) + len(rb)
	if total == 0 {
		return 1.0
	}
	return 2.0 * float64(matchedRunes(ra, rb)) / float64(total)
}

// matchedRunes sums the longest common blocks of a and b, recursing on the
// parts to the left and right of each block.
func matchedRunes(a, b []rune) int {
	i, j, k := longestMatch(a, b)
	if k == 0 {
		return 0
	}
	return k + matchedRunes(a[:i], b[:j]) + matchedRunes(a[i+k:], b[j+k:])
}

// longestMatch finds the longest common substring, preferring the earliest
// start in a and then in b, as difflib does.
func longestMatch(a, b []rune) (bi, bj, best int) {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for i := range a {
		for j := range b {
			if a[i] != b[j] {
				cur[j+1] = 0
				continue
			}
			n := prev[j] + 1
			cur[j+1] = n
			if n > best {
				best, bi, bj = n, i-n+1, j-n+1
			}
		}
		prev, cur = cur, prev
	}
	return bi, bj, best
}
