package dataaccess

import (
	"testing"

	"github.com/hman-pro/projectlens/internal/syntax"
)

func TestExcluded(t *testing.T) {
	decl := compileT(t, testDecl(), 0)

	vend := pyFile(t, "orders-svc/vendored/pkg/db.py", "pkg.db")
	vFn := vend.fn("run")
	local := pyFile(t, "pkg/local.py", "pkg.local")
	lc := local.class("LocalCache", "")
	lm := local.method("LocalCache", "get")
	mig := pyFile(t, "pkg/migrations/seed.py", "pkg.migrations.seed")
	mFn := mig.fn("seed")
	cat := pyFile(t, "pkg/catalog.py", "pkg.catalog")
	cc := cat.class("C", "")
	cHelper := cat.fn("partition_key")
	live := pyFile(t, "pkg/live.py", "pkg.live")
	lvFn := live.fn("handle")
	other := pyFile(t, "pkg/localish.py", "pkg.localish")
	oc := other.class("LocalCacheLike", "")

	files := []syntax.FileResult{vend.fr, local.fr, mig.fr, cat.fr, live.fr, other.fr}
	got := Excluded(files, decl)

	for _, s := range []string{vend.scip(vFn), local.scip(lc), local.scip(lm), mig.scip(mFn), cat.scip(cc), cat.scip(cHelper)} {
		if !got[s] {
			t.Errorf("want %q excluded", s)
		}
	}
	for _, s := range []string{live.scip(lvFn), other.scip(oc)} {
		if got[s] {
			t.Errorf("%q must not be excluded", s)
		}
	}
	if len(got) != 6 {
		t.Errorf("got %d excluded, want 6: %v", len(got), got)
	}
}

func TestExcludedFiles(t *testing.T) {
	decl := compileT(t, testDecl(), 0)
	vend := pyFile(t, "orders-svc/vendored/pkg/db.py", "pkg.db")
	mig := pyFile(t, "pkg/migrations/seed.py", "pkg.migrations.seed")
	cat := pyFile(t, "pkg/catalog.py", "pkg.catalog")
	cat.class("C", "")
	live := pyFile(t, "pkg/live.py", "pkg.live")
	live.fn("handle")
	got := ExcludedFiles([]syntax.FileResult{vend.fr, mig.fr, cat.fr, live.fr}, decl)
	for _, p := range []string{vend.fr.Path, mig.fr.Path, cat.fr.Path} {
		if !got[p] {
			t.Errorf("want file %q excluded", p)
		}
	}
	if got[live.fr.Path] || len(got) != 3 {
		t.Errorf("ExcludedFiles = %v, want exactly the vendored, migrations and catalog files", got)
	}
}
