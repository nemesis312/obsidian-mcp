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
