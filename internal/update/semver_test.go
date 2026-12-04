package update_test

import (
	"math/rand"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/update"
)

func TestCanonical(t *testing.T) {
	long := strings.Repeat("x", 1024)
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"2.0.0", "v2.0.0", true},
		{"v2.0.0", "v2.0.0", true},
		{"v2.0.0-rc.1", "v2.0.0-rc.1", true},
		{"2.0.0-rc.1", "v2.0.0-rc.1", true},
		{"v2.0.0-3-gabc1234", "v2.0.0+3.gabc1234", true},
		{"v2.0.0-3-gabc1234-dirty", "v2.0.0+3.gabc1234.dirty", true},
		{"v2.0.0-rc.1-3-gabc1234", "v2.0.0-rc.1+3.gabc1234", true},
		{"v2.0.0-dirty", "v2.0.0+dirty", true},
		{"2.0.0-dirty", "v2.0.0+dirty", true},
		{"v2.0.0-rc.1-dirty", "v2.0.0-rc.1+dirty", true},
		{"v2.0.1-0.20261203120000-abcdef123456", "v2.0.1-0.20261203120000-abcdef123456", true},
		{"v2.0.1-0.20261203120000-abcdef123456+dirty", "v2.0.1-0.20261203120000-abcdef123456+dirty", true},
		{"abc1234", "abc1234", false},
		{"dev", "dev", false},
		{"latest", "latest", false},
		{"", "", false},
		{"v01.0.0", "v01.0.0", false},
		{"v1.0", "v1.0", false},
	}
	for _, c := range cases {
		got, ok := update.Canonical(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("Canonical(%q) = %q, %v; want %q, %v", c.in, got, ok, c.want, c.ok)
		}
	}
	if _, ok := update.Canonical(long); ok {
		t.Error("1 KB garbage must not be semver")
	}
}

func TestCompare(t *testing.T) {
	order := []string{
		"1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta",
		"1.0.0-beta.2", "1.0.0-beta.11", "1.0.0-rc.1", "1.0.0",
		"1.0.1", "1.1.0", "2.0.0",
	}
	for i := range order {
		for j := range order {
			got, err := update.Compare(order[i], order[j])
			if err != nil {
				t.Fatalf("Compare(%q,%q): %v", order[i], order[j], err)
			}
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got != want {
				t.Errorf("Compare(%q,%q) = %d, want %d", order[i], order[j], got, want)
			}
		}
	}
}

func TestCompareDetails(t *testing.T) {
	eq := [][2]string{
		{"v1.0.0+a", "v1.0.0+b"},
		{"v2.0.0-3-gabc1234-dirty", "v2.0.0"},
		{"v2.0.0-dirty", "v2.0.0"},
		{"v2.0.0", "2.0.0"},
		{"v1.0.0-rc.1+x", "1.0.0-rc.1"},
	}
	for _, p := range eq {
		if got, err := update.Compare(p[0], p[1]); err != nil || got != 0 {
			t.Errorf("Compare(%q,%q) = %d, %v; want 0", p[0], p[1], got, err)
		}
	}
	pseudo := "v2.0.1-0.20261203120000-abcdef123456"
	for _, p := range [][3]any{{pseudo, "v2.0.1", -1}, {pseudo, "v2.0.0", 1}} {
		if got, err := update.Compare(p[0].(string), p[1].(string)); err != nil || got != p[2].(int) {
			t.Errorf("Compare(%q,%q) = %d, %v; want %d", p[0], p[1], got, err, p[2])
		}
	}
	// Numeric comparison beyond int64 must not overflow.
	if got, err := update.Compare("v99999999999999999999.0.0", "v100000000000000000000.0.0"); err != nil || got != -1 {
		t.Errorf("big numbers: %d, %v", got, err)
	}
	for _, bad := range []string{"", "dev", "v1.0", "v01.0.0", "v1.0.0-01", "v1.0.0-", "v1.0.0+", "v1.0.0-a..b", "latest", strings.Repeat("1", 1000)} {
		if _, err := update.Compare(bad, "v1.0.0"); err == nil {
			t.Errorf("Compare(%q, ...) must fail", bad)
		}
		if _, err := update.Compare("v1.0.0", bad); err == nil {
			t.Errorf("Compare(..., %q) must fail", bad)
		}
	}
}

func FuzzCompare(f *testing.F) {
	seeds := []string{"1.0.0", "v1.0.0-alpha", "1.0.0-rc.1+x", "v2.0.0-3-gabc1234-dirty", "dev", "", "1.0.0-01"}
	for _, a := range seeds {
		for _, b := range seeds {
			f.Add(a, b, "v1.2.3")
		}
	}
	f.Fuzz(func(t *testing.T, a, b, c string) {
		ab, e1 := update.Compare(a, b)
		ba, e2 := update.Compare(b, a)
		if (e1 == nil) != (e2 == nil) {
			t.Fatalf("error asymmetry %q %q", a, b)
		}
		if e1 != nil {
			return
		}
		if ab != -ba {
			t.Fatalf("antisymmetry %q %q: %d %d", a, b, ab, ba)
		}
		bc, e3 := update.Compare(b, c)
		ac, e4 := update.Compare(a, c)
		if e3 != nil || e4 != nil {
			return
		}
		if ab <= 0 && bc <= 0 && ac > 0 {
			t.Fatalf("transitivity %q <= %q <= %q but a > c", a, b, c)
		}
		if ab >= 0 && bc >= 0 && ac < 0 {
			t.Fatalf("transitivity %q >= %q >= %q but a < c", a, b, c)
		}
	})
}

func TestCompareTransitiveRandom(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	pool := []string{"1.0.0", "1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-1", "1.0.0-beta.2", "1.0.1", "0.9.9", "1.0.0-rc.1", "2.0.0-0.2026-abc"}
	for i := 0; i < 2000; i++ {
		a, b, c := pool[r.Intn(len(pool))], pool[r.Intn(len(pool))], pool[r.Intn(len(pool))]
		ab, _ := update.Compare(a, b)
		bc, _ := update.Compare(b, c)
		ac, _ := update.Compare(a, c)
		if ab < 0 && bc < 0 && ac >= 0 {
			t.Fatalf("%s < %s < %s but a>=c", a, b, c)
		}
	}
}
