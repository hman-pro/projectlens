package httpeval

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

// maxReplyBytes bounds a model reply read into memory.
const maxReplyBytes = 8 << 20

// routeMissing is the plain-text body Ollama answers for a route it does not
// have (as opposed to a JSON error from a route it has).
const routeMissing = "404 page not found"

// modelCall is one POST of a JSON body to endpoint+path, shared by the model
// deciders. gone is set once the route answered routeMissing; every call
// after that returns ErrUnavailable without a request.
type modelCall struct {
	client  *http.Client
	url     string
	timeout time.Duration
	gone    *atomic.Bool
}

// post sends body and returns the 200 reply body. A route the endpoint does
// not have is ErrUnavailable; any other status, a transport error or the
// per-decision timeout is an ordinary error.
func (m modelCall) post(ctx context.Context, body any) ([]byte, error) {
	if m.gone.Load() {
		return nil, fmt.Errorf("%w: POST %s answered %s", ErrUnavailable, m.url, routeMissing)
	}
	if m.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, m.timeout)
		defer cancel()
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.url, bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	client := m.client
	if client == nil {
		client = &http.Client{}
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("POST %s: no answer within %v: %w", m.url, m.timeout, ctx.Err())
		}
		return nil, fmt.Errorf("POST %s: %w", m.url, err)
	}
	defer resp.Body.Close()
	reply, err := io.ReadAll(io.LimitReader(resp.Body, maxReplyBytes))
	if err != nil {
		return nil, fmt.Errorf("POST %s: read reply: %w", m.url, err)
	}
	if resp.StatusCode == http.StatusNotFound && strings.TrimSpace(string(reply)) == routeMissing {
		m.gone.Store(true)
		return nil, fmt.Errorf("%w: POST %s answered %s", ErrUnavailable, m.url, routeMissing)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("POST %s: status %d: %s", m.url, resp.StatusCode, clip(reply, 200))
	}
	return reply, nil
}

// validProb reports whether p is a probability: finite and in [0, 1].
func validProb(p float64) bool { return !math.IsNaN(p) && p >= 0 && p <= 1 }

func clip(b []byte, n int) string {
	s := strings.TrimSpace(string(b))
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

func endpointURL(endpoint, path string) string { return strings.TrimRight(endpoint, "/") + path }
