package jobs_test

import (
	"reflect"
	"testing"

	"github.com/hman-pro/projectlens/internal/tui/jobs"
)

func TestBuildArgs_AppendsRegistryWorkspaceRepo(t *testing.T) {
	target := jobs.RunnerTarget{
		BinaryPath:   "/bin/lens",
		DatabaseURL:  "postgres://u:p@h:5432/d",
		RegistryPath: "/etc/configs/workspaces.yaml",
		Workspace:    "acme",
		Repo:         "ingest",
	}
	spec := jobs.Spec{Args: []string{"reindex", "--full"}}
	got := jobs.BuildArgs(spec, target)
	want := []string{
		"reindex", "--full",
		"--registry", "/etc/configs/workspaces.yaml",
		"--workspace", "acme",
		"--repo", "ingest",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("BuildArgs mismatch\n got: %v\nwant: %v", got, want)
	}
}

func TestBuildArgs_OmitsEmptyFields(t *testing.T) {
	target := jobs.RunnerTarget{Workspace: "acme", Repo: "ingest"}
	got := jobs.BuildArgs(jobs.Spec{Args: []string{"reindex"}}, target)
	want := []string{"reindex", "--workspace", "acme", "--repo", "ingest"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestBuildArgs_DoesNotMutateSpec(t *testing.T) {
	spec := jobs.Spec{Args: []string{"reindex"}}
	target := jobs.RunnerTarget{DatabaseURL: "/d", Workspace: "w", Repo: "r"}
	_ = jobs.BuildArgs(spec, target)
	if len(spec.Args) != 1 || spec.Args[0] != "reindex" {
		t.Fatalf("spec.Args mutated: %v", spec.Args)
	}
}

// The database URL may carry a password: it goes to the child through the
// environment, never argv (ps, the TUI's job header and logs show argv).
func TestChildEnv_CarriesDatabaseURL(t *testing.T) {
	base := []string{"HOME=/h", "PROJECTLENS_DATABASE_URL=postgres://old", "PATH=/bin"}
	got := jobs.ChildEnv(base, jobs.RunnerTarget{DatabaseURL: "postgres://u:p@h/d"})
	want := []string{"HOME=/h", "PATH=/bin", "PROJECTLENS_DATABASE_URL=postgres://u:p@h/d"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ChildEnv = %v, want %v", got, want)
	}
	if base[1] != "PROJECTLENS_DATABASE_URL=postgres://old" {
		t.Fatalf("base mutated: %v", base)
	}
	if got := jobs.ChildEnv(base, jobs.RunnerTarget{}); !reflect.DeepEqual(got, base) {
		t.Fatalf("an empty URL must keep the inherited env: %v", got)
	}
}
