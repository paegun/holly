package commitonack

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

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
