package release

import (
	"strconv"
	"strings"
)

// Normalize strips a leading v and surrounding space.
func Normalize(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	return v
}

// IsPrerelease reports whether version carries a prerelease suffix.
func IsPrerelease(v string) bool {
	v = Normalize(v)
	core, _, ok := strings.Cut(v, "-")
	if !ok {
		return false
	}
	return core != "" && strings.Contains(v, "-")
}

// Compare returns -1, 0, or 1. Invalid versions compare as older than valid ones.
func Compare(a, b string) int {
	ap, aok := parse(a)
	bp, bok := parse(b)
	if !aok && !bok {
		return 0
	}
	if !aok {
		return -1
	}
	if !bok {
		return 1
	}
	for i := 0; i < 3; i++ {
		if ap.nums[i] < bp.nums[i] {
			return -1
		}
		if ap.nums[i] > bp.nums[i] {
			return 1
		}
	}
	if ap.pre == bp.pre {
		return 0
	}
	if ap.pre == "" {
		return 1
	}
	if bp.pre == "" {
		return -1
	}
	if ap.pre < bp.pre {
		return -1
	}
	return 1
}

type parsed struct {
	nums [3]int
	pre  string
}

func parse(v string) (parsed, bool) {
	v = Normalize(v)
	if v == "" {
		return parsed{}, false
	}
	core, pre, _ := strings.Cut(v, "-")
	parts := strings.Split(core, ".")
	if len(parts) == 0 || len(parts) > 3 {
		return parsed{}, false
	}
	var out parsed
	out.pre = pre
	for i, part := range parts {
		if part == "" {
			return parsed{}, false
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return parsed{}, false
		}
		out.nums[i] = n
	}
	return out, true
}
