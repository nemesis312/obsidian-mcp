package search_test

import (
	"time"
)

// scaled returns d, or ten times d under the race detector.
func scaled(d time.Duration) time.Duration {
	if raceEnabled {
		return 10 * d
	}
	return d
}
