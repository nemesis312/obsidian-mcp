package index_test

import "github.com/nemesis312/obsidian-mcp/v2/internal/testvault"

func testvaultRace() bool { return testvault.RaceEnabled }
