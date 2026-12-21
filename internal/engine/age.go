package engine

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ParseStale reads an age such as 90d, 6w, 3mo or 1y. Empty means off.
func ParseStale(s string) (time.Duration, error) {
	if s == "" {
		return 0, nil
	}
	day := 24 * time.Hour
	for _, u := range []struct {
		suffix string
		unit   time.Duration
	}{{"mo", 30 * day}, {"d", day}, {"w", 7 * day}, {"y", 365 * day}, {"h", time.Hour}} {
		if num, ok := strings.CutSuffix(s, u.suffix); ok {
			n, err := strconv.Atoi(num)
			if err != nil || n <= 0 || n > 100000 {
				break
			}
			return time.Duration(n) * u.unit, nil
		}
	}
	return 0, fmt.Errorf("invalid age %q: want a positive number with h, d, w, mo or y, such as 90d", s)
}
