package httpeval

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// maxReplyBytes bounds a model reply read into memory.
const maxReplyBytes = 8 << 20

// MaxReplyBytes is maxReplyBytes for readers of other model-service replies.
const MaxReplyBytes = maxReplyBytes

// routeMissing is the plain-text body Ollama answers for a route it does not
// have (as opposed to a JSON error from a route it has).
const routeMissing = "404 page not found"

// modelCall is one POST of a JSON body to endpoint+path, shared by the model
// deciders. gone is set once the service is found not to answer (see post);
// every call after that returns ErrUnavailable without a request. answered is
// set by the first 200 reply. model names the model in the messages.
// noRoute is the printable reason of a missing route (default
// ReasonNoRoute, the systemone route).
type modelCall struct {
	client   *http.Client
	url      string
	model    string
	timeout  time.Duration
	gone     *atomic.Bool
	answered *atomic.Bool
	noRoute  string
}

// post sends body and returns the 200 reply body. A service that does not
// answer is ErrUnavailable, once and for the rest of the run: a route it
// lacks (plain-text 404), a model it lacks (Ollama's JSON 404 "model … not
// found"), or a connection that cannot be established (refused, unreachable,
// unknown host); its printable reason is the no-route reason for a missing
// route, "model not found" for a missing model, else "cannot connect". Once
// the service has answered, a missing route or model or a failed connection
// is only an error for that case (same reasons): the decider keeps its
// earlier answers and is asked on. A
// timeout, any other status or any other transport error is an ordinary error
// with a printable reason (ErrorReason).
func (m modelCall) post(ctx context.Context, body any) ([]byte, error) {
	if m.gone.Load() {
		return nil, withReason(ReasonCannotConnect, fmt.Errorf("%w: POST %s: not asked again after it did not answer", ErrUnavailable, m.url))
	}
	if m.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, m.timeout)
		defer cancel()
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, reasonf("cannot encode the request", "encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.url, bytes.NewReader(raw))
	if err != nil {
		return nil, reasonf("cannot build the request", "build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	client := m.client
	if client == nil {
		client = NewModelClient()
	}
	resp, err := client.Do(req)
	if err != nil {
		switch {
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			return nil, reasonf(ReasonTimeout, "POST %s: no answer within %v: %w", m.url, m.timeout, ctx.Err())
		case ctx.Err() == nil && cannotConnect(err):
			var ue *url.Error
			if errors.As(err, &ue) {
				err = ue.Err
			}
			if m.answered.Load() {
				return nil, reasonf(ReasonCannotConnect, "POST %s: cannot connect: %w", m.url, err)
			}
			m.gone.Store(true)
			return nil, withReason(ReasonCannotConnect, fmt.Errorf("%w: POST %s: cannot connect: %w", ErrUnavailable, m.url, err))
		}
		return nil, reasonf("request failed", "POST %s: %w", m.url, err)
	}
	defer resp.Body.Close()
	reply, err := io.ReadAll(io.LimitReader(resp.Body, maxReplyBytes))
	if err != nil {
		return nil, reasonf("cannot read the reply", "POST %s: read reply: %w", m.url, err)
	}
	if resp.StatusCode == http.StatusNotFound {
		switch {
		case strings.TrimSpace(string(reply)) == routeMissing && m.answered.Load():
			return nil, reasonf(m.noRouteReason(), "POST %s answered %s", m.url, routeMissing)
		case strings.TrimSpace(string(reply)) == routeMissing:
			m.gone.Store(true)
			return nil, withReason(m.noRouteReason(), fmt.Errorf("%w: POST %s answered %s", ErrUnavailable, m.url, routeMissing))
		case modelMissing(reply) && m.answered.Load():
			return nil, reasonf(ReasonModelNotFound, "POST %s answered 404: model %s not found", m.url, m.model)
		case modelMissing(reply):
			m.gone.Store(true)
			return nil, withReason(ReasonModelNotFound, fmt.Errorf("%w: POST %s answered 404: model %s not found", ErrUnavailable, m.url, m.model))
		}
	}
	if resp.StatusCode != http.StatusOK {
		err := reasonf(fmt.Sprintf("status %d", resp.StatusCode),
			"POST %s: status %d: %s", m.url, resp.StatusCode, clip(reply, 200))
		if sr := rejectedForSize(resp.StatusCode, reply, len(raw)); sr != nil {
			return nil, &sizeRejectedError{sr: sr, err: err}
		}
		return nil, err
	}
	m.answered.Store(true)
	return reply, nil
}

// noRouteReason is the printable reason of a missing route.
func (m modelCall) noRouteReason() string {
	if m.noRoute != "" {
		return m.noRoute
	}
	return ReasonNoRoute
}

// sizeRejected is a service's answer that the request was too big: Measured
// is the size it saw and Limit the size it allows (tokens for a 400, bytes for
// a 413; Bytes is true for a 413).
type sizeRejected struct {
	Measured, Limit int
	Bytes           bool
}

func (s *sizeRejected) Error() string {
	return fmt.Sprintf("request too large: %d, limit %d", s.Measured, s.Limit)
}

// sizeRejectedError carries a *sizeRejected beside the status error, so the
// printable reason stays "status N".
type sizeRejectedError struct {
	sr  *sizeRejected
	err error
}

func (e *sizeRejectedError) Error() string   { return e.err.Error() }
func (e *sizeRejectedError) Unwrap() []error { return []error{e.err, e.sr} }

// bodyLimitBytes is the request body size systemone accepts, the limit a 413
// answer reports (64 KiB).
const bodyLimitBytes = 65536

var tokenLimitRe = regexp.MustCompile(`has (\d+) tokens; expected 1[–-](\d+)`)

// rejectedForSize recognises HTTP 413 and the 400 whose body names a token
// count over the limit (research R5); nil for any other reply.
func rejectedForSize(status int, reply []byte, sent int) *sizeRejected {
	switch status {
	case http.StatusRequestEntityTooLarge:
		return &sizeRejected{Measured: sent, Limit: bodyLimitBytes, Bytes: true}
	case http.StatusBadRequest:
		m := tokenLimitRe.FindSubmatch(reply)
		if m == nil {
			return nil
		}
		measured, err1 := strconv.Atoi(string(m[1]))
		limit, err2 := strconv.Atoi(string(m[2]))
		if err1 != nil || err2 != nil || limit <= 0 {
			return nil
		}
		return &sizeRejected{Measured: measured, Limit: limit}
	}
	return nil
}

// NewModelClient is the HTTP client of the model deciders. It follows no
// redirect: a 307 or 308 would re-POST the prompt to another address than the
// endpoint named (FR-016), so the redirect is answered as an ordinary status.
func NewModelClient() *http.Client {
	return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// cannotConnect reports whether a transport error means no connection could
// be established: refused, host or network unreachable, or a failed name
// lookup (except a lookup timeout, which may pass next time).
func cannotConnect(err error) bool {
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ENETUNREACH) {
		return true
	}
	var dns *net.DNSError
	return errors.As(err, &dns) && !dns.IsTimeout
}

// modelMissing reports whether a 404 body is Ollama's JSON error for a model
// it does not have.
func modelMissing(reply []byte) bool {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(reply, &e) != nil {
		return false
	}
	msg := strings.ToLower(e.Error)
	return strings.Contains(msg, "model") && strings.Contains(msg, "not found")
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
