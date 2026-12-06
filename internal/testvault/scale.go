package testvault

import (
	"runtime"
	"testing"
	"time"
)

// Slowdown factors of the test environments, the only place a wall-clock gate
// moves. Every time assertion in the repo passes its Linux/macOS limit
// through Scale or Factor, so the policy is uniform. Without -short a gate
// never gets looser on a plain Linux or macOS run; under -short it is
// widened by shortFactor.
const (
	// raceFactor covers the race detector, which slows code 5-20x. Only the
	// CI Linux job runs with -race.
	raceFactor = 15
	// windowsFactor covers the Windows runner, which runs without -race. The
	// failures observed there were 1.0x to 3.6x over the gates tuned on
	// Linux and macOS (Build of the adversarial vault 6.6 s against 2 s, the
	// search of its 5 MB note 7.2 s against 2 s, a 100 ms gate missed by
	// 50 ms). The cost is file-system bound (NTFS and Defender scanning of
	// every file the tests create, 3-5x slower opens and stats than ext4 or
	// APFS) and the runners are shared, so a factor of 5 leaves the worst
	// observed case about 40% of headroom. A quadratic regression is still
	// caught: it misses a gate by orders of magnitude, not by a small
	// multiple.
	windowsFactor = 5
	// shortFactor widens every gate under go test -short, the mode CI runs on
	// shared runners (including Windows) where a wall-clock assertion is
	// noise. The test bodies still run, so their functional checks stay; the
	// gate only trips on a regression that is off by more than an order of
	// magnitude. The strict gates run in the heavy suite (make test-heavy).
	shortFactor = 20
)

// SkipIfShort skips t under go test -short with the repo's standard message.
// Use it for tests that are heavy (large vaults, subprocesses) or whose point
// is a wall-clock measurement; the full suite (make test-heavy) runs them.
func SkipIfShort(t testing.TB, reason string) {
	t.Helper()
	if testing.Short() {
		t.Skip("heavy: " + reason + "; run with make test-heavy")
	}
}

// Factor is the multiplier of every time gate in this run: the race detector
// and Windows compound, though CI never runs both together. -short widens
// the gates further (see shortFactor).
func Factor() int {
	n := 1
	if RaceEnabled {
		n *= raceFactor
	}
	if runtime.GOOS == "windows" {
		n *= windowsFactor
	}
	if testing.Short() {
		n *= shortFactor
	}
	return n
}

// Scale returns d, the limit tuned for a plain Linux or macOS run, widened for
// the race detector and for Windows.
func Scale(d time.Duration) time.Duration {
	return d * time.Duration(Factor())
}

// CheckDuration reports took against limit (already scaled), but on Windows it
// only logs an overrun: file-I/O-bound gates swing 2x between shared runners (NTFS and Defender), so a failure there is noise, not a regression.
// Use it only for gates dominated by disk reads; CPU-bound gates keep t.Errorf with Scale.
func CheckDuration(t testing.TB, what string, took, limit time.Duration) {
	t.Helper()
	if took <= limit {
		return
	}
	if runtime.GOOS == "windows" {
		t.Logf("%s took %v, over the %v gate (not enforced on Windows: disk-bound)", what, took, limit)
		return
	}
	t.Errorf("%s took %v, limit %v", what, took, limit)
}
