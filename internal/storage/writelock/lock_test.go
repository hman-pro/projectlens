package writelock_test

import (
	"strings"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/internal/storage/writelock"
)

func TestLockIDFor(t *testing.T) {
	a1, err := writelock.LockIDFor("project_a")
	if err != nil {
		t.Fatalf("LockIDFor(project_a): %v", err)
	}
	a2, err := writelock.LockIDFor("project_a")
	if err != nil {
		t.Fatalf("LockIDFor(project_a) again: %v", err)
	}
	if a1 != a2 {
		t.Errorf("LockIDFor not deterministic: %d vs %d", a1, a2)
	}
	b, err := writelock.LockIDFor("project_b")
	if err != nil {
		t.Fatalf("LockIDFor(project_b): %v", err)
	}
	if a1 == b {
		t.Error("LockIDFor produced collision across distinct schemas")
	}
	if _, err := writelock.LockIDFor(""); err == nil {
		t.Error("LockIDFor(\"\") returned no error")
	}
	// "public" is an ordinary schema: it hashes like any other, with no
	// legacy constant special case.
	p, err := writelock.LockIDFor("public")
	if err != nil {
		t.Fatalf("LockIDFor(public): %v", err)
	}
	if p == 9_876_543_210 {
		t.Error("LockIDFor(public) returned the bare seed; want a hash")
	}
}

func TestErrBusy_ErrorFormat(t *testing.T) {
	e := writelock.ErrBusy{
		HolderPID:       4242,
		HolderHost:      "laptop",
		HolderCmd:       "reindex",
		HolderStartedAt: time.Date(2026, 4, 30, 12, 0, 0, 0, time.UTC),
	}
	got := e.Error()
	for _, want := range []string{
		"another writer holds the lock",
		"pid=4242",
		"host=laptop",
		`cmd="reindex"`,
		"started=2026-04-30T12:00:00Z",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("Error() missing %q\n%s", want, got)
		}
	}
}
