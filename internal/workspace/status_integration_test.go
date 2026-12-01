//go:build integration

package workspace

import (
	"context"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
)

func TestBuildMemberStatusAgainstSeededSchema(t *testing.T) {
	f := newWSFixture(t, "alpha", "beta")
	ctx := context.Background()
	if _, err := Migrate(ctx, f.root, f.reg, f.ws, f.migDir, ""); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	rt, err := Open(ctx, f.reg, f.ws)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	git := func(context.Context, string) (string, bool) { return "head1", false }

	a, b := rt.Members["alpha"], rt.Members["beta"]
	// beta: a failed code run only.
	id, err := b.DB.StartRun(ctx, "bbb", storage.RunProviders{})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.DB.FailRun(ctx, id, "boom"); err != nil {
		t.Fatal(err)
	}
	st, err := BuildMemberStatus(ctx, "beta", b.Path, b.DB, "", git)
	if err != nil {
		t.Fatal(err)
	}
	if st.State != StateNotIndexed || st.Stale != nil || st.LastRun == nil || st.LastRun.Error != "boom" || st.Head != "head1" {
		t.Fatalf("beta = %+v last_run %+v", st, st.LastRun)
	}

	// alpha: completed at head0, then a failed rerun; HEAD moved on.
	id, _ = a.DB.StartRun(ctx, "head0", storage.RunProviders{})
	if err := a.DB.CompleteRun(ctx, id, map[string]any{"files": 1, "symbols": 1}); err != nil {
		t.Fatal(err)
	}
	id, _ = a.DB.StartRun(ctx, "head1", storage.RunProviders{})
	if err := a.DB.FailRun(ctx, id, "later"); err != nil {
		t.Fatal(err)
	}
	st, err = BuildMemberStatus(ctx, "alpha", a.Path, a.DB, "", git)
	if err != nil {
		t.Fatal(err)
	}
	if st.State != StateReady || st.IndexedCommit != "head0" || st.Stale == nil || !*st.Stale ||
		st.LastRun.Status != "failed" || st.Stages["code"].Status != "failed" {
		t.Fatalf("alpha = %+v last_run %+v", st, st.LastRun)
	}
}
