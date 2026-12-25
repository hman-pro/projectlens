package python_test

import (
	"reflect"
	"testing"

	"github.com/hman-pro/projectlens/internal/syntax"
)

// TestExtract_ImportRoots: absolute imports are recorded under the module name
// they stand for, bound to the names the statement binds. Relative ones are
// looked up with their dots.
func TestExtract_ImportRoots(t *testing.T) {
	lookup := func(module, member string) string {
		switch {
		case module == "db", module == "core.auth", module == "sibling":
			return "app." + module
		case module == ".sibling":
			return "pkg.sibling"
		case module == "." && member == "db":
			return "" // at the top of a root
		case module == "jobs" && member == "nightly":
			return "app.jobs"
		}
		return module
	}
	type imp struct{ Name, Imported, Member, Binds string }
	tests := []struct {
		src  string
		want []imp
	}{
		{"from db import Session\n", []imp{{"Session", "app.db", "Session", ""}}},
		{"from db import Session as S\n", []imp{{"S", "app.db", "Session", ""}}},
		{"from db import *\n", []imp{{"*", "app.db", "", ""}}},
		{"import db\n", []imp{{"db", "app.db", "", "app.db"}}},
		{"import db as d\n", []imp{{"d", "app.db", "", "app.db"}}},
		{"import core.auth\n", []imp{{"core", "app.core.auth", "", "app.core"}}},
		{"import core.auth as a\n", []imp{{"a", "app.core.auth", "", "app.core.auth"}}},
		{"from jobs import nightly, other\n", []imp{{"nightly", "app.jobs", "nightly", ""}, {"other", "jobs", "other", ""}}},
		{"import os.path\nimport requests\n", []imp{{"os", "os.path", "", "os"}, {"requests", "requests", "", "requests"}}},
		{"from .sibling import x\nfrom . import db\n", []imp{{"x", "pkg.sibling", "x", ""}, {"db", "", "db", ""}}},
	}
	for _, tt := range tests {
		t.Run(tt.src, func(t *testing.T) {
			res, err := newExtractor(t).Extract(syntax.FileContext{RelPath: "svc/pkg/m.py", Project: testProject, Module: "pkg.m", Import: lookup}, []byte(tt.src))
			if err != nil {
				t.Fatal(err)
			}
			var got []imp
			for _, r := range res.Refs {
				if r.Kind == syntax.RefImport {
					got = append(got, imp{r.Name, r.Imported, r.Member, r.Binds})
				}
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("imports = %+v, want %+v", got, tt.want)
			}
		})
	}
}
