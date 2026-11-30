package main

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/storage/writelock"
)

type fakeRecorder struct {
	command  string
	finished bool
	status   string
	members  map[string]storage.MemberOutcome
}

func (f *fakeRecorder) StartWorkspaceRun(_ context.Context, command string) (int64, error) {
	f.command = command
	return 42, nil
}

func (f *fakeRecorder) FinishWorkspaceRun(_ context.Context, id int64, status string, members map[string]storage.MemberOutcome) error {
	if id != 42 {
		return errors.New("wrong id")
	}
	f.finished = true
	f.status = status
	f.members = members
	return nil
}

func TestRunMembersMixedOutcomes(t *testing.T) {
	rec := &fakeRecorder{}
	var out bytes.Buffer
	var ran []string
	targets := []memberTarget{
		{Slug: "d"},
		{Slug: "b", Skip: "missing"},
		{Slug: "a"},
		{Slug: "c"},
		{Slug: "e"},
	}
	err := runMembers(context.Background(), &out, rec, "index-all", targets,
		func(_ context.Context, slug string) error {
			ran = append(ran, slug)
			switch slug {
			case "a":
				return errors.New("boom")
			case "c":
				return writelock.ErrBusy{HolderPID: 7, HolderHost: "h", HolderCmd: "reindex", HolderStartedAt: time.Now()}
			case "e":
				return skipMember("not_ready: schema missing")
			}
			return nil
		})

	if !reflect.DeepEqual(ran, []string{"a", "c", "d", "e"}) {
		t.Fatalf("ran %v, want slug order without the skipped member", ran)
	}
	want := strings.Join([]string{
		"a: failed (boom)",
		"b: skipped (missing)",
		`c: failed (locked by pid=7 host=h cmd="reindex")`,
		"d: succeeded",
		"e: skipped (not_ready: schema missing)",
		"workspace run 42: failed",
	}, "\n") + "\n"
	if out.String() != want {
		t.Fatalf("output:\n%s\nwant:\n%s", out.String(), want)
	}

	var ee *exitError
	if !errors.As(err, &ee) || ee.code != 1 {
		t.Fatalf("want an exit-1 error, got %v", err)
	}

	if rec.command != "index-all" || !rec.finished || rec.status != "failed" {
		t.Fatalf("recorder: %+v", rec)
	}
	wantOutcomes := map[string]string{"a": "failed", "b": "skipped", "c": "failed", "d": "succeeded", "e": "skipped"}
	for slug, o := range wantOutcomes {
		if rec.members[slug].Outcome != o {
			t.Errorf("%s outcome = %q, want %q", slug, rec.members[slug].Outcome, o)
		}
	}
	if rec.members["a"].Reason != "boom" || rec.members["b"].Reason != "missing" ||
		!strings.HasPrefix(rec.members["c"].Reason, "locked by ") || rec.members["d"].Reason != "" {
		t.Errorf("reasons: %+v", rec.members)
	}
}

func TestRunMembersAllSucceed(t *testing.T) {
	rec := &fakeRecorder{}
	var out bytes.Buffer
	err := runMembers(context.Background(), &out, rec, "reindex",
		[]memberTarget{{Slug: "b"}, {Slug: "a"}},
		func(context.Context, string) error { return nil })
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if out.String() != "a: succeeded\nb: succeeded\nworkspace run 42: completed\n" {
		t.Fatalf("output:\n%s", out.String())
	}
	if rec.status != "completed" || len(rec.members) != 2 {
		t.Fatalf("recorder: %+v", rec)
	}
}

func TestRunMembersSkipsAreNotFailures(t *testing.T) {
	rec := &fakeRecorder{}
	var out bytes.Buffer
	err := runMembers(context.Background(), &out, rec, "index-history",
		[]memberTarget{{Slug: "a", Skip: "missing"}},
		func(context.Context, string) error { t.Fatal("ran a skipped member"); return nil })
	if err != nil || rec.status != "completed" {
		t.Fatalf("err = %v, status = %s", err, rec.status)
	}
}

func TestRunMembersFailedBodyKeepsReasonOnOneLine(t *testing.T) {
	rec := &fakeRecorder{}
	var out bytes.Buffer
	_ = runMembers(context.Background(), &out, rec, "reindex",
		[]memberTarget{{Slug: "a"}},
		func(context.Context, string) error { return errors.New("line one\nline two") })
	if !strings.HasPrefix(out.String(), "a: failed (line one line two)\n") {
		t.Fatalf("output:\n%s", out.String())
	}
}

func TestRunMembersStopsWhenInterrupted(t *testing.T) {
	rec := &fakeRecorder{}
	var out bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var ran []string
	err := runMembers(ctx, &out, rec, "index-all",
		[]memberTarget{{Slug: "a"}, {Slug: "b"}, {Slug: "c"}, {Slug: "d", Skip: "missing"}},
		func(ctx context.Context, slug string) error {
			ran = append(ran, slug)
			if slug == "b" {
				cancel()
				return ctx.Err()
			}
			return nil
		})
	if !reflect.DeepEqual(ran, []string{"a", "b"}) {
		t.Fatalf("ran %v, want the loop to stop after the interrupt", ran)
	}
	want := "a: succeeded\nb: failed (context canceled)\nc: skipped (interrupted)\nd: skipped (missing)\nworkspace run 42: failed\n"
	if out.String() != want {
		t.Fatalf("output:\n%s\nwant:\n%s", out.String(), want)
	}
	if rec.status != "failed" || rec.members["c"].Outcome != "skipped" || rec.members["c"].Reason != "interrupted" {
		t.Fatalf("recorder: %+v", rec)
	}
	var ee *exitError
	if !errors.As(err, &ee) || ee.code != 1 {
		t.Fatalf("want an exit-1 error, got %v", err)
	}
}

func TestRunMembersInterruptedWithoutFailureStillFails(t *testing.T) {
	rec := &fakeRecorder{}
	var out bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := runMembers(ctx, &out, rec, "index-all",
		[]memberTarget{{Slug: "a"}, {Slug: "b"}},
		func(context.Context, string) error { cancel(); return nil })
	if rec.status != "failed" || rec.members["b"].Reason != "interrupted" {
		t.Fatalf("recorder: %+v", rec)
	}
	var ee *exitError
	if !errors.As(err, &ee) || ee.code != 1 {
		t.Fatalf("want an exit-1 error for an interrupted run, got %v", err)
	}
}
