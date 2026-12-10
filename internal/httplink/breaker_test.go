package httplink

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/internal/httpeval"
)

var errMalformed = errors.New("malformed")

func trips(errs ...error) []bool {
	b := Breaker{Limit: BreakerLimit}
	var out []bool
	for _, e := range errs {
		out = append(out, b.Record(e))
	}
	return out
}

func TestBreaker(t *testing.T) {
	to := context.DeadlineExceeded
	if got := trips(to, to, to); got[2] != true || got[1] {
		t.Errorf("3 timeouts: %v", got)
	}
	if got := trips(to, errMalformed, to, to); got[3] {
		t.Errorf("reset by malformed: %v", got)
	}
	if got := trips(to, nil, to, to); got[3] {
		t.Errorf("reset by nil: %v", got)
	}
	conn := fmt.Errorf("x: %w", httpeval.ErrUnavailable)
	if got := trips(conn, conn, conn); !got[2] {
		t.Errorf("connection errors: %v", got)
	}
}

func TestIsOutage(t *testing.T) {
	if !IsOutage(context.DeadlineExceeded) || !IsOutage(httpeval.ErrUnavailable) || IsOutage(errMalformed) || IsOutage(nil) {
		t.Error("IsOutage wrong")
	}
	if TrippedReason != "3 consecutive timeouts or connection failures" {
		t.Error("reason")
	}
}

func TestBreakerZeroLimitUsesDefault(t *testing.T) {
	for _, limit := range []int{0, -1} {
		b := Breaker{Limit: limit}
		to := context.DeadlineExceeded
		if b.Record(to) || b.Record(to) || !b.Record(to) {
			t.Errorf("limit %d must behave as BreakerLimit", limit)
		}
	}
}

// A real decider against a service that answered once and then died: its
// connection failures trip the breaker.
func TestBreakerWithRealDeciderAfterServiceDies(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"answers":{"endpoint":{"type":"choice","choice":"none","probabilities":{"m:f.go:1":0.1,"none":0.9}}}}`))
	}))
	d := &httpeval.Autotrust{Endpoint: srv.URL, Model: "m:1", HTTP: &http.Client{}, Timeout: 2 * time.Second}
	q := httpeval.Question{
		Caller:     httpeval.Caller{Ref: httpeval.Ref{Member: "a", File: "c.go", Line: 1}, URLExpr: `"/x"`},
		Candidates: []httpeval.Endpoint{{Ref: httpeval.Ref{Member: "m", File: "f.go", Line: 1}, Template: "/x", ShownTemplate: "/x"}},
	}
	if a := d.Decide(context.Background(), q); a.Err != nil {
		t.Fatalf("first answer: %v", a.Err)
	}
	srv.Close()
	b := Breaker{Limit: BreakerLimit}
	tripped := false
	for i := 0; i < BreakerLimit; i++ {
		a := d.Decide(context.Background(), q)
		if a.Err == nil {
			t.Fatal("expected a connection error")
		}
		tripped = b.Record(a.Err)
	}
	if !tripped {
		t.Error("breaker did not trip on connection failures after an answer")
	}
}

// TestBreakerNoRouteAfterAnswering: a route lost after the service answered
// is, like a lost model, an error that is not an outage.
func TestBreakerNoRouteAfterAnswering(t *testing.T) {
	var n atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			_, _ = w.Write([]byte(`{"answers":{"endpoint":{"type":"choice","choice":"none","probabilities":{"m:f.go:1":0.1,"none":0.9}}}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("404 page not found"))
	}))
	defer srv.Close()
	d := &httpeval.Autotrust{Endpoint: srv.URL, Model: "m:1", HTTP: &http.Client{}, Timeout: 2 * time.Second}
	q := httpeval.Question{
		Caller:     httpeval.Caller{Ref: httpeval.Ref{Member: "a", File: "c.go", Line: 1}, URLExpr: `"/x"`},
		Candidates: []httpeval.Endpoint{{Ref: httpeval.Ref{Member: "m", File: "f.go", Line: 1}, Template: "/x", ShownTemplate: "/x"}},
	}
	if a := d.Decide(context.Background(), q); a.Err != nil {
		t.Fatalf("first answer: %v", a.Err)
	}
	a := d.Decide(context.Background(), q)
	if a.Err == nil || errors.Is(a.Err, httpeval.ErrUnavailable) || httpeval.ErrorReason(a.Err) != httpeval.ReasonNoRoute {
		t.Fatalf("after an answer: %v (reason %q), want a no-route error", a.Err, httpeval.ErrorReason(a.Err))
	}
	if IsOutage(a.Err) {
		t.Error("a missing route counted as an outage")
	}
}
