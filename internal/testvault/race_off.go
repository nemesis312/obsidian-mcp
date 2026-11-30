//go:build !race

package testvault

// RaceEnabled reports whether the program runs under the race detector,
// which slows code 5-20x; timing assertions scale their limits by it.
const RaceEnabled = false
