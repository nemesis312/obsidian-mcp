package memory

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestReconcileIndependentFieldsAndUpdates(t *testing.T) {
	base := []byte("---\nid: test\ntags: [base, remove]\nstatus: open\n---\nHuman introduction\n\n## Updates\n\n### 2026-01-01T00:00:00Z\n\nInitial update.\n")
	left := []byte(strings.ReplaceAll(strings.ReplaceAll(string(base), "[base, remove]", "[base, left]"), "status: open", "status: resolved") +
		"\n### 2026-01-02T00:00:00Z\n\nLeft update.\n")
	right := []byte(strings.ReplaceAll(string(base), "[base, remove]", "[base, remove, right]") +
		"\n### 2026-01-03T00:00:00Z\n\nRight update.\n")
	got, err := Reconcile(base, left, right, nil)
	swap, swapErr := Reconcile(base, right, left, nil)
	if err != nil || swapErr != nil || !bytes.Equal(got, swap) {
		t.Fatalf("wanted symmetric merge: %q %v %v", got, err, swapErr)
	}
	for _, expected := range []string{"Human introduction", "status: resolved", "left", "right", "Initial update.", "Left update.", "Right update."} {
		if !bytes.Contains(got, []byte(expected)) {
			t.Fatalf("missing %q in %q", expected, got)
		}
	}
	if bytes.Contains(got, []byte("remove")) {
		t.Fatalf("reintroduced a removed membership: %q", got)
	}
}

func TestReconcileConflictsPreserveOriginalInputs(t *testing.T) {
	base := []byte("Existing note.\n")
	left := []byte("Manual change.\n")
	right := []byte("Different change.\n")
	for _, versions := range [][2][]byte{{left, right}, {nil, right}, {base, []byte("---\na: 1\na: 2\n---\n")}} {
		if got, err := Reconcile(base, versions[0], versions[1], nil); got != nil || !errors.Is(err, ErrReconcileConflict) {
			t.Fatalf("expected refusal instead of rewriting bytes: %q %v", got, err)
		}
	}
	got, err := Reconcile(base, base, right, nil)
	if err != nil || !bytes.Equal(got, right) {
		t.Fatalf("one-sided edit: %q %v", got, err)
	}
}

func TestReconcileServerStampsKeepEarliestCreatedAndLatestUpdated(t *testing.T) {
	note := func(created, updated, body string) []byte {
		return []byte("---\nid: test\ncreated: " + created + "\nupdated: " + updated + "\n---\n" + body)
	}
	base := note(`"2026-12-01T00:00:00Z"`, `"2026-12-01T00:00:00Z"`, "Shared.\n")
	left := note(`"2026-12-01T00:00:00Z"`, `"2026-12-03T00:00:00Z"`, "Shared.\n\n## Updates\n\n### 2026-12-03T00:00:00Z\n\nLeft.\n")
	right := note(`"2026-12-01T00:00:00Z"`, `"2026-12-02T00:00:00Z"`, "Shared.\n\n## Updates\n\n### 2026-12-02T00:00:00Z\n\nRight.\n")
	// Independent creation: no base, different creation instants, same body.
	early := note(`"2026-12-09T23:30:00Z"`, `"2026-12-09T23:30:00Z"`, "Same.\n")
	late := note(`2026-12-10T23:30:00Z`, `"2026-12-10T23:30:00Z"`, "Same.\n")
	for _, tc := range []struct {
		name                     string
		base, left, right        []byte
		created, updated, absent string
	}{
		{"concurrent updates", base, left, right, `created: "2026-12-01T00:00:00Z"`, `updated: "2026-12-03T00:00:00Z"`, "2026-12-02T00:00:00Z\"\n"},
		{"independent creation", nil, early, late, `created: "2026-12-09T23:30:00Z"`, `updated: "2026-12-10T23:30:00Z"`, "created: 2026-12-10"},
	} {
		got, err := Reconcile(tc.base, tc.left, tc.right, nil)
		swap, swapErr := Reconcile(tc.base, tc.right, tc.left, nil)
		if err != nil || swapErr != nil || !bytes.Equal(got, swap) {
			t.Fatalf("%s: wanted symmetric merge: %q %q %v %v", tc.name, got, swap, err, swapErr)
		}
		for _, want := range []string{tc.created, tc.updated} {
			if !bytes.Contains(got, []byte(want)) {
				t.Fatalf("%s: missing %s in %q", tc.name, want, got)
			}
		}
		if bytes.Contains(got, []byte(tc.absent)) {
			t.Fatalf("%s: kept a superseded stamp %q in %q", tc.name, tc.absent, got)
		}
	}
	for _, bad := range [][]byte{
		note(`"2026-12-01T00:00:00Z"`, `"not a time"`, "Shared.\n"),
		[]byte("---\nid: test\ncreated: \"2026-12-01T00:00:00Z\"\n---\nShared.\n"),
	} {
		if got, err := Reconcile(base, left, bad, nil); got != nil || !errors.Is(err, ErrReconcileConflict) {
			t.Fatalf("a missing or invalid stamp must conflict: %q %v", got, err)
		}
	}
}
