package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func loadPython(t *testing.T, body string) ([]PythonProject, error) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "index.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(p)
	if err != nil {
		return nil, err
	}
	return cfg.Python.Projects, nil
}

func TestLoad_PythonProjects(t *testing.T) {
	got, err := loadPython(t, `
python:
  projects:
    - path: ./services/api/
      import_roots: [".", "./app/"]
    - path: .
      import_roots: [src]
`)
	if err != nil {
		t.Fatal(err)
	}
	want := []PythonProject{
		{Path: "services/api", ImportRoots: []string{".", "app"}},
		{Path: ".", ImportRoots: []string{"src"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("projects = %+v, want %+v", got, want)
	}
	if got, err := loadPython(t, "index: {}\n"); err != nil || len(got) != 0 {
		t.Errorf("no python block: %+v, %v", got, err)
	}
}

func TestLoad_PythonProjectsErrors(t *testing.T) {
	tests := []struct{ name, entries, want string }{
		{"no path", `[{import_roots: ["."]}]`, "projects[0].path is required"},
		{"absolute path", `[{path: /srv/api, import_roots: ["."]}]`, "projects[0].path"},
		{"path leaves the repository", `[{path: a/../../api, import_roots: ["."]}]`, "projects[0].path"},
		{"path twice", `[{path: api, import_roots: ["."]}, {path: ./api, import_roots: [app]}]`, "projects[1].path"},
		{"no roots", `[{path: api}]`, "projects[0].import_roots is required"},
		{"empty root", `[{path: api, import_roots: [""]}]`, "projects[0].import_roots[0]"},
		{"absolute root", `[{path: api, import_roots: [/app]}]`, "projects[0].import_roots[0]"},
		{"root leaves the project", `[{path: api, import_roots: [".", ../lib]}]`, "projects[0].import_roots[1]"},
		{"root twice", `[{path: api, import_roots: [app, ./app]}]`, "projects[0].import_roots[1]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := loadPython(t, "python:\n  projects: "+tt.entries+"\n")
			if err == nil || !strings.Contains(err.Error(), "python."+tt.want) {
				t.Errorf("error = %v, want it to contain %q", err, "python."+tt.want)
			}
		})
	}
}
