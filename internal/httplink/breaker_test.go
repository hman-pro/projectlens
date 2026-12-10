package httplink

import (
	"context"
	"errors"
	"fmt"
	"testing"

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
	if TrippedReason != "3 consecutive timeouts" {
		t.Error("reason")
	}
}
