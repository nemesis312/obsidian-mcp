package search_test

import (
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
)

// scaled widens a time limit for the race detector and Windows.
func scaled(d time.Duration) time.Duration { return testvault.Scale(d) }
