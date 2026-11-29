package syntax_test

import (
	"testing"

	"github.com/hman-pro/projectlens/internal/syntax"
	"github.com/hman-pro/projectlens/internal/syntax/csharp"
)

// TestCanonicalizePartials_GroupsPerProject: two C# projects that each
// declare `partial class Program` in the global namespace get distinct SCIP
// ids (the project key fills the manager slot), so each keeps its own
// canonical part instead of one demoting the other (FR-011).
func TestCanonicalizePartials_GroupsPerProject(t *testing.T) {
	ex, err := csharp.New()
	if err != nil {
		t.Fatalf("csharp.New: %v", err)
	}
	defer ex.Close()

	idx := syntax.BuildProjectIndex([]string{"apps/a/A.csproj", "apps/b/B.csproj"}, nil)
	src := []byte("partial class Program { static void Main() {} }")
	var files []syntax.FileResult
	for _, rel := range []string{"apps/a/Program.cs", "apps/b/Program.cs"} {
		res, err := ex.Extract(syntax.FileContext{RelPath: rel, Project: idx.ProjectFor("csharp", rel)}, src)
		if err != nil {
			t.Fatalf("Extract %s: %v", rel, err)
		}
		files = append(files, res)
	}

	parts := syntax.CanonicalizePartials(files)

	if len(parts) != 2 {
		t.Fatalf("partial groups = %v, want one per project", parts)
	}
	for _, f := range files {
		for _, s := range f.Symbols {
			if s.Name == "Program" && s.Roles != 1 {
				t.Errorf("%s: Program roles = %d, want 1 (scip %q)", f.Path, s.Roles, s.Scip)
			}
		}
	}
	for scip, paths := range parts {
		if len(paths) != 1 {
			t.Errorf("group %q spans %v, want a single file", scip, paths)
		}
	}
}
