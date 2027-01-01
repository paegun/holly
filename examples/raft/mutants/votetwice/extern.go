package votetwice

import "strconv"

func peers(self string, n int) []string {
	var out []string
	for i := 1; i <= n; i++ {
		if id := "n" + strconv.Itoa(i); id != self {
			out = append(out, id)
		}
	}
	return out
}
