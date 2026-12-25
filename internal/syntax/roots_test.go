package syntax

import (
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/config"
)

func declared(path string, roots ...string) config.PythonProject {
	return config.PythonProject{Path: path, ImportRoots: roots}
}

// onDisk is what directories offer an import when files are all there is.
func onDisk(files []string) func(string) map[string]Offer {
	return func(dir string) map[string]Offer {
		names := map[string]Offer{}
		for _, f := range files {
			rest, ok := under(f, dir)
			if !ok {
				continue
			}
			name, inner, nested := strings.Cut(rest, "/")
			offer := OffersFolder
			if !nested {
				name, offer = strings.TrimSuffix(name, ".py"), OffersModule
			} else if inner == "__init__.py" {
				offer = OffersPackage
			}
			names[name] = max(names[name], offer)
		}
		return names
	}
}

// importOf is the name an import in file gets.
func importOf(idx *ProjectIndex, file, module, member string) string {
	if f := idx.PythonImports(file); f != nil {
		return f(module, member)
	}
	return module
}

// declare declares projects over files, all of them on disk.
func declare(t *testing.T, idx *ProjectIndex, projects []config.PythonProject, files []string) {
	t.Helper()
	if _, err := idx.DeclarePython(projects, files, onDisk(files)); err != nil {
		t.Fatal(err)
	}
}

// TestDeclarePython_Modules: a file is named by the longest name an import
// reaches it by, whatever the order of the roots; one no import reaches by its
// path in the project.
func TestDeclarePython_Modules(t *testing.T) {
	tests := []struct {
		name       string
		markers    []string
		projects   []config.PythonProject
		path       string
		wantKey    string
		wantModule string
		others     []string
	}{
		{"nested root", nil, []config.PythonProject{declared("svc/api", ".", "app")}, "svc/api/app/db.py", "svc/api", "app.db", []string{"svc/api/app/__init__.py"}},
		{"nested root first", nil, []config.PythonProject{declared("svc/api", "app", ".")}, "svc/api/app/db.py", "svc/api", "app.db", []string{"svc/api/app/__init__.py"}},
		{"only an inner root", nil, []config.PythonProject{declared("svc/api", "code")}, "svc/api/code/pkg/__init__.py", "svc/api", "pkg", nil},
		{"under no root", nil, []config.PythonProject{declared("svc/api", "code")}, "svc/api/scripts/run.py", "svc/api", "/.scripts.run", []string{"svc/api/code/a.py"}},
		{"src is not special", nil, []config.PythonProject{declared("svc/api", ".")}, "svc/api/src/a.py", "svc/api", "src.a", nil},
		{"src declared", nil, []config.PythonProject{declared("svc/api", "src")}, "svc/api/src/a.py", "svc/api", "a", nil},
		{"a name that only starts like a root", nil, []config.PythonProject{declared("svc/api", "app")}, "svc/api/app2/a.py", "svc/api", "/.app2.a", []string{"svc/api/app/a.py"}},
		{"repository root", nil, []config.PythonProject{declared(".", ".", "app")}, "app/db.py", "", "app.db", []string{"app/__init__.py"}},
		{"beats a marker beside it", []string{"svc/api/pyproject.toml"}, []config.PythonProject{declared("svc/api", "code")}, "svc/api/code/a.py", "svc/api", "a", nil},
		{"a marker inside starts its own project", []string{"svc/api/ext/lib/setup.py"}, []config.PythonProject{declared("svc/api", ".")}, "svc/api/ext/lib/x/a.py", "svc/api/ext/lib", "x.a", []string{"svc/api/a.py"}},
		{"another directory", nil, []config.PythonProject{declared("svc/api", ".")}, "src/tools/a.py", "", "tools.a", []string{"svc/api/a.py"}},
		{"a marker in an import root", []string{"svc/api/app/setup.py"}, []config.PythonProject{declared("svc/api", ".", "app")}, "svc/api/app/db.py", "svc/api", "app.db", []string{"svc/api/app/__init__.py"}},
		{"hidden by an earlier root", nil, []config.PythonProject{declared("svc", "one", "two")}, "svc/two/util.py", "svc", "/.two.util", []string{"svc/one/util.py"}},
		{"in a package an earlier root hides", nil, []config.PythonProject{declared("svc", "one", "two")}, "svc/two/pkg/a.py", "svc", "/.two.pkg.a", []string{"svc/two/pkg/__init__.py", "svc/one/pkg.py"}},
		{"the outer name is hidden, the inner is not", nil, []config.PythonProject{declared("svc", "app", ".")}, "svc/app/db.py", "svc", "db", []string{"svc/app/app.py"}},
		{"in a plain folder", nil, []config.PythonProject{declared("svc", ".", "src")}, "svc/src/lib/db.py", "svc", "src.lib.db", []string{"svc/src/lib/__init__.py"}},
		{"beside a package of its name", nil, []config.PythonProject{declared("svc", ".")}, "svc/a/x.py", "svc", "/.a./x", []string{"svc/a/x/__init__.py"}},
		{"in a folder a module file hides", nil, []config.PythonProject{declared("svc", ".")}, "svc/x/a.py", "svc", "/./x.a", []string{"svc/x.py"}},
		{"named like a built-in module", nil, []config.PythonProject{declared("svc", "app")}, "svc/app/time.py", "svc", "/.app.time", nil},
		{"built-in name inside a package", nil, []config.PythonProject{declared("svc", ".", "app")}, "svc/app/time.py", "svc", "app.time", []string{"svc/app/__init__.py"}},
		{"the project's own __init__", nil, []config.PythonProject{declared("svc", ".")}, "svc/__init__.py", "svc", "/", []string{"svc/a.py"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			idx := BuildProjectIndex(tt.markers, nil)
			declare(t, idx, tt.projects, append([]string{tt.path}, tt.others...))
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
		"svc/api/app/time.py", "svc/api/app/signal.py",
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
		{"built-in module", []string{".", "app"}, from, "time", "sleep", "time"},
		{"standard library module Python lets a file hide", []string{".", "app"}, from, "signal", "", "app.signal"},
		{"undeclared project", []string{".", "app"}, "svc/other/billing.py", "db", "", "db"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			idx := BuildProjectIndex(markers, nil)
			declare(t, idx, []config.PythonProject{declared("svc/api", tt.roots...)}, files)
			if got := importOf(idx, tt.from, tt.module, tt.member); got != tt.want {
				t.Errorf("PythonImport(%q, %q) = %q, want %q", tt.module, tt.member, got, tt.want)
			}
		})
	}
	t.Run("nothing declared", func(t *testing.T) {
		idx := BuildProjectIndex(nil, nil)
		if got := importOf(idx, from, "db", ""); got != "db" {
			t.Errorf("PythonImport = %q, want \"db\"", got)
		}
	})
}

// TestPythonImport_Hidden: a module an earlier root offers hides a later one
// also when the index does not hold it, and the later one keeps no name the
// import could match.
func TestPythonImport_Hidden(t *testing.T) {
	files := []string{"svc/util.py", "svc/common.py", "svc/app/main.py", "svc/app/common/__init__.py", "svc/lib.py", "svc/app/lib.py"}
	disk := append([]string{"svc/app/util.py", "svc/app/lib/__init__.py"}, files...) // not indexed: vendored or linked
	idx := BuildProjectIndex([]string{"svc/app/common/setup.py"}, nil)
	if _, err := idx.DeclarePython([]config.PythonProject{declared("svc", "app", ".")}, files, onDisk(disk)); err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"util", "common", "lib"} {
		if got := importOf(idx, "svc/app/main.py", m, "f"); got != m {
			t.Errorf("import %s = %q, want it as written", m, got)
		}
		if got, want := idx.PythonModulePath("svc/"+m+".py"), "/."+m; got != want {
			t.Errorf("module of svc/%s.py = %q, want %q", m, got, want)
		}
	}
}

// TestPythonImport_SharedFolder: a plain folder is searched together with the
// one of its name in another root also when the index holds nothing of it.
func TestPythonImport_SharedFolder(t *testing.T) {
	files := []string{"svc/two/common/deep/x.py", "svc/two/common/y.py", "svc/two/use.py"}
	disk := append([]string{"svc/one/common/deep/x.py", "svc/one/other/z.py"}, files...)
	idx := BuildProjectIndex(nil, nil)
	if _, err := idx.DeclarePython([]config.PythonProject{declared("svc", "one", "two")}, files, onDisk(disk)); err != nil {
		t.Fatal(err)
	}
	if got := importOf(idx, "svc/two/use.py", "common.deep.x", "f"); got != "common.deep.x" {
		t.Errorf("import = %q, want it as written", got)
	}
	if got := idx.PythonModulePath("svc/two/common/deep/x.py"); got != "/.two.common.deep.x" {
		t.Errorf("module hidden by one/common/deep/x.py = %q", got)
	}
	if got := importOf(idx, "svc/two/use.py", "common.y", "f"); got != "common.y" || idx.PythonModulePath("svc/two/common/y.py") != got {
		t.Errorf("import = %q, want common.y, the name of its file", got)
	}
}

// TestDeclarePython_NoEffect: a root that holds no file of the project is
// reported; a project without any such root is refused.
func TestDeclarePython_NoEffect(t *testing.T) {
	files := []string{"svc/app/a.py", "svc/lib/pkg/a.py"}
	idx := BuildProjectIndex(nil, nil)
	warnings, err := idx.DeclarePython([]config.PythonProject{declared("svc", "app", "App")}, files, onDisk(files))
	if err != nil || len(warnings) != 1 || !strings.Contains(warnings[0], `"App"`) {
		t.Errorf("warnings = %q, %v; want one that names \"App\"", warnings, err)
	}
	idx = BuildProjectIndex([]string{"svc/lib/setup.py"}, nil)
	if _, err := idx.DeclarePython([]config.PythonProject{declared("svc", "lib/pkg")}, files, onDisk(files)); err == nil || !strings.Contains(err.Error(), `"lib/pkg"`) {
		t.Errorf("error = %v, want one that names \"lib/pkg\"", err)
	}
}
