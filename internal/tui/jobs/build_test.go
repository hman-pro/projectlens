package jobs_test

import (
	"reflect"
	"testing"

	"github.com/hman-pro/projectlens/internal/tui/jobs"
)

func TestBuildArgs_AppendsRegistryWorkspaceRepoDB(t *testing.T) {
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
		"--db", "postgres://u:p@h:5432/d",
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
