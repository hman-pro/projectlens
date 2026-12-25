package syntax

import (
	"testing"

	"github.com/hman-pro/projectlens/internal/config"
)

func declared(path string, roots ...string) config.PythonProject {
	return config.PythonProject{Path: path, ImportRoots: roots}
}

// TestDeclarePython_Modules: a file is named from the outermost import root
// that contains it, whatever the order of the roots.
func TestDeclarePython_Modules(t *testing.T) {
	tests := []struct {
		name       string
		markers    []string
		projects   []config.PythonProject
		path       string
		wantKey    string
		wantModule string
	}{
		{"nested root", nil, []config.PythonProject{declared("svc/api", ".", "app")}, "svc/api/app/db.py", "svc/api", "app.db"},
		{"nested root first", nil, []config.PythonProject{declared("svc/api", "app", ".")}, "svc/api/app/db.py", "svc/api", "app.db"},
		{"only an inner root", nil, []config.PythonProject{declared("svc/api", "code")}, "svc/api/code/pkg/__init__.py", "svc/api", "pkg"},
		{"under no root", nil, []config.PythonProject{declared("svc/api", "code")}, "svc/api/scripts/run.py", "svc/api", "scripts.run"},
		{"src is not special", nil, []config.PythonProject{declared("svc/api", ".")}, "svc/api/src/a.py", "svc/api", "src.a"},
		{"src declared", nil, []config.PythonProject{declared("svc/api", "src")}, "svc/api/src/a.py", "svc/api", "a"},
		{"a name that only starts like a root", nil, []config.PythonProject{declared("svc/api", "app")}, "svc/api/app2/a.py", "svc/api", "app2.a"},
		{"repository root", nil, []config.PythonProject{declared(".", ".", "app")}, "app/db.py", "", "app.db"},
		{"beats a marker beside it", []string{"svc/api/pyproject.toml"}, []config.PythonProject{declared("svc/api", "code")}, "svc/api/code/a.py", "svc/api", "a"},
		{"a marker inside starts its own project", []string{"svc/api/ext/lib/setup.py"}, []config.PythonProject{declared("svc/api", ".")}, "svc/api/ext/lib/x/a.py", "svc/api/ext/lib", "x.a"},
		{"another directory", nil, []config.PythonProject{declared("svc/api", ".")}, "src/tools/a.py", "", "tools.a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			idx := BuildProjectIndex(tt.markers, nil)
			idx.DeclarePython(tt.projects, []string{tt.path})
			if got := idx.ProjectFor("python", tt.path).Key; got != tt.wantKey {
				t.Errorf("Key = %q, want %q", got, tt.wantKey)
			}
			if got := idx.PythonModulePath(tt.path); got != tt.wantModule {
				t.Errorf("module = %q, want %q", got, tt.wantModule)
			}
		})
	}
}

// TestPythonImport: an absolute import is looked up in the import roots in
// order and named as the file it reaches is; one no root holds stays as written.
func TestPythonImport(t *testing.T) {
	files := []string{
		"svc/api/run.py",
		"svc/api/app/__init__.py", "svc/api/app/db.py", "svc/api/app/core/__init__.py", "svc/api/app/core/auth.py",
		"svc/api/app/jobs/nightly.py",   // a plain folder
		"svc/api/app/docker/build.py",   // a plain folder named like a library
		"svc/api/shared/__init__.py",    // a package in the outer root ...
		"svc/api/app/shared/notes.py",   // ... and a plain folder in the inner one
		"svc/api/app/both/__init__.py",  // in both roots: the order decides
		"svc/api/both/__init__.py",      //
		"svc/api/ext/setup.py",          // another project
		"svc/api/app/vendored/setup.py", // another project inside a root
		"svc/api/app/vendored/lib.py",
		"svc/other/billing.py",
	}
	markers := []string{"svc/api/ext/setup.py", "svc/api/app/vendored/setup.py"}
	const from = "svc/api/app/db.py"
	tests := []struct {
		name           string
		roots          []string
		from           string
		module, member string
		want           string
	}{
		{"module in the inner root", []string{".", "app"}, from, "db", "Session", "app.db"},
		{"from a file outside the inner root", []string{".", "app"}, "svc/api/run.py", "db", "", "app.db"},
		{"through the outer root", []string{".", "app"}, from, "app.db", "Session", "app.db"},
		{"dotted, inner root", []string{".", "app"}, from, "core.auth", "", "app.core.auth"},
		{"a name the module does not have", []string{".", "app"}, from, "core.missing", "", "app.core.missing"},
		{"order decides: outer first", []string{".", "app"}, from, "both", "", "both"},
		{"order decides: inner first", []string{"app", "."}, from, "both", "", "app.both"},
		{"a package wins over a plain folder", []string{"app", "."}, from, "shared", "x", "shared"},
		{"plain folder, module", []string{".", "app"}, from, "jobs.nightly", "", "app.jobs.nightly"},
		{"plain folder, member is the module", []string{".", "app"}, from, "jobs", "nightly", "app.jobs"},
		{"plain folder named like a library", []string{".", "app"}, from, "docker", "from_env", "docker"},
		{"plain folder alone", []string{".", "app"}, from, "docker", "", "docker"},
		{"library", []string{".", "app"}, from, "requests.adapters", "HTTPAdapter", "requests.adapters"},
		{"another project's file", []string{".", "app"}, from, "vendored.lib", "", "vendored.lib"},
		{"another service", []string{".", "app"}, from, "billing", "", "billing"},
		{"names start at the only root", []string{"app"}, from, "core.auth", "", "core.auth"},
		{"undeclared project", []string{".", "app"}, "svc/other/billing.py", "db", "", "db"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			idx := BuildProjectIndex(markers, nil)
			idx.DeclarePython([]config.PythonProject{declared("svc/api", tt.roots...)}, files)
			if got := idx.PythonImport(tt.from, tt.module, tt.member); got != tt.want {
				t.Errorf("PythonImport(%q, %q) = %q, want %q", tt.module, tt.member, got, tt.want)
			}
		})
	}
	t.Run("nothing declared", func(t *testing.T) {
		idx := BuildProjectIndex(nil, nil)
		if got := idx.PythonImport(from, "db", ""); got != "db" {
			t.Errorf("PythonImport = %q, want \"db\"", got)
		}
	})
}
