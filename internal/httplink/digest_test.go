package httplink

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/httpeval"
)

func tagsServer(status int, body string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tags" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
}

func TestModelDigest(t *testing.T) {
	srv := tagsServer(200, `{"models":[{"name":"nimble:9b","model":"nimble:9b","digest":"abc"},{"name":"bare:latest","digest":"def"}]}`)
	defer srv.Close()
	ctx := context.Background()
	for model, want := range map[string]string{"nimble:9b": "abc", "bare": "def", "bare:latest": "def"} {
		got, err := ModelDigest(ctx, srv.Client(), srv.URL, model)
		if err != nil || got != want {
			t.Errorf("%s: %q %v", model, got, err)
		}
	}
	if _, err := ModelDigest(ctx, srv.Client(), srv.URL, "nimble"); !errors.Is(err, ErrModelNotFound) {
		t.Errorf("tagless name must not match a tagged model: %v", err)
	}
	if _, err := ModelDigest(ctx, srv.Client(), srv.URL, "nope:1"); !errors.Is(err, ErrModelNotFound) {
		t.Errorf("absent: %v", err)
	}
}

func TestModelDigestBodyIsCapped(t *testing.T) {
	big := `{"models":[{"name":"m:1","digest":"x"}],"pad":"` + strings.Repeat("a", httpeval.MaxReplyBytes+10) + `"}`
	srv := tagsServer(200, big)
	defer srv.Close()
	if _, err := ModelDigest(context.Background(), srv.Client(), srv.URL, "m:1"); !errors.Is(err, ErrCannotConnect) {
		t.Errorf("oversized body must not decode: %v", err)
	}
}

func TestModelDigestFailures(t *testing.T) {
	srv := tagsServer(500, "boom")
	defer srv.Close()
	if _, err := ModelDigest(context.Background(), srv.Client(), srv.URL, "m"); !errors.Is(err, ErrCannotConnect) {
		t.Errorf("non-200: %v", err)
	}
	bad := tagsServer(200, "not json")
	defer bad.Close()
	if _, err := ModelDigest(context.Background(), bad.Client(), bad.URL, "m"); !errors.Is(err, ErrCannotConnect) {
		t.Errorf("bad body: %v", err)
	}
	dead := tagsServer(200, "")
	url := dead.URL
	dead.Close()
	if _, err := ModelDigest(context.Background(), http.DefaultClient, url, "m"); !errors.Is(err, ErrCannotConnect) {
		t.Errorf("refused: %v", err)
	}
}
