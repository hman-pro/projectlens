package httpeval

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// countingTransport counts round trips and dials through dial.
type countingTransport struct {
	trips atomic.Int64
	base  http.RoundTripper
}

func (c *countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	c.trips.Add(1)
	return c.base.RoundTrip(r)
}

func dialFails(err error) *countingTransport {
	return &countingTransport{base: &http.Transport{
		DialContext: func(context.Context, string, string) (net.Conn, error) { return nil, err },
	}}
}

// modelDeciders builds a qwen and an autotrust decider against url, both on
// client, with the question each is asked.
func modelDeciders(url string, client *http.Client) map[string]func() Answer {
	q := newQwen(url)
	q.HTTP = client
	a := newAutotrust(url)
	a.HTTP = client
	return map[string]func() Answer{
		"qwen":      func() Answer { return q.Decide(context.Background(), promptQuestion()) },
		"autotrust": func() Answer { return a.Decide(context.Background(), recordedQuestion()) },
	}
}

// TestModelUnavailableClasses: a model service that does not answer is
// unavailable, once and for good: a route it lacks (plain-text 404), a model
// it lacks (Ollama's JSON 404), a refused connection and an unknown host.
// Neither a timeout nor a 5xx is (TestQwenErrors, TestQwenTimeout).
func TestModelUnavailableClasses(t *testing.T) {
	refused := httptest.NewServer(http.NotFoundHandler())
	refusedURL := refused.URL
	refused.Close()
	for name, tc := range map[string]struct {
		url string
		tr  func() *countingTransport
	}{
		"model not found": {tr: func() *countingTransport { return &countingTransport{base: http.DefaultTransport} }},
		"no route":        {tr: func() *countingTransport { return &countingTransport{base: http.DefaultTransport} }},
		"connection refused": {url: refusedURL,
			tr: func() *countingTransport { return &countingTransport{base: &http.Transport{}} }},
		"unknown host": {url: "http://no-such-host.invalid:11434", tr: func() *countingTransport {
			return dialFails(&net.OpError{Op: "dial", Net: "tcp",
				Err: &net.DNSError{Err: "no such host", Name: "no-such-host.invalid", IsNotFound: true}})
		}},
	} {
		for decider := range modelDeciders("", nil) {
			t.Run(name+"/"+decider, func(t *testing.T) {
				url := tc.url
				if url == "" {
					body := []byte(`{"error":"model \"x:1\" not found, try pulling it first"}`)
					if name == "no route" {
						// A stock Ollama without /v1/systemone.
						body = []byte("404 page not found")
					}
					s := newChatServer(t, replay(body, http.StatusNotFound))
					url = s.URL
				}
				tr := tc.tr()
				decide := modelDeciders(url, &http.Client{Transport: tr})[decider]
				// The first answer names why, for the link step's summary.
				wantReason := ReasonCannotConnect
				switch name {
				case "model not found":
					wantReason = ReasonModelNotFound
				case "no route":
					wantReason = ReasonNoRoute
					if decider == "qwen" {
						wantReason = reasonNoChatRoute
					}
				}
				for i := 0; i < 3; i++ {
					a := decide()
					if !errors.Is(a.Err, ErrUnavailable) {
						t.Errorf("call %d: %v, want ErrUnavailable", i, a.Err)
					}
					if i == 0 && ErrorReason(a.Err) != wantReason {
						t.Errorf("reason %q, want %q", ErrorReason(a.Err), wantReason)
					}
				}
				if n := tr.trips.Load(); n != 1 {
					t.Errorf("requests = %d, want 1 (none after it was found unavailable)", n)
				}
			})
		}
	}
}

// TestDNSTimeoutIsNotUnavailable: a lookup that timed out may succeed on the
// next decision, so it is an ordinary error.
func TestDNSTimeoutIsNotUnavailable(t *testing.T) {
	tr := dialFails(&net.OpError{Op: "dial", Net: "tcp",
		Err: &net.DNSError{Err: "i/o timeout", Name: "slow.invalid", IsTimeout: true}})
	decide := modelDeciders("http://slow.invalid:11434", &http.Client{Transport: tr})["qwen"]
	for i := 0; i < 2; i++ {
		if a := decide(); a.Err == nil || errors.Is(a.Err, ErrUnavailable) {
			t.Errorf("call %d: %v, want an ordinary error", i, a.Err)
		}
	}
	if n := tr.trips.Load(); n != 2 {
		t.Errorf("requests = %d, want 2", n)
	}
}

// TestErrorReasonHasNoReplyText: the printable reason of a decision error is
// fixed text of this package, never the model's reply or the prompt.
func TestErrorReasonHasNoReplyText(t *testing.T) {
	const marker = "REPLY-TEXT-7f3a"
	for name, tc := range map[string]struct {
		decider string
		h       func(w http.ResponseWriter, r *http.Request)
		reason  string
	}{
		"server error":    {"qwen", replay([]byte(`{"error":"`+marker+`"}`), http.StatusInternalServerError), "status 500"},
		"bad request":     {"autotrust", replay([]byte(marker), http.StatusBadRequest), "status 400"},
		"reply not json":  {"qwen", replay([]byte(marker), http.StatusOK), "cannot decode the reply"},
		"answer not json": {"qwen", chatContent(`{"choice": "` + marker), "answer is not valid JSON"},
		"choice outside list": {"qwen", chatContent(`{"choice":"` + marker + `","confidence":0.9,"evidence":[]}`),
			"choice is not a listed option"},
		"autotrust choice outside list": {"autotrust",
			replay([]byte(`{"answers":{"endpoint":{"choice":"`+marker+`","probabilities":{}}}}`), http.StatusOK),
			"choice is not a listed option"},
		"autotrust unknown option": {"autotrust", replay([]byte(`{"answers":{"endpoint":{"choice":"none",`+
			`"probabilities":{"none":0.5,"`+marker+`":0.5}}}}`), http.StatusOK), "probability for an option that is not listed"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newChatServer(t, tc.h)
			a := modelDeciders(s.URL, &http.Client{})[tc.decider]()
			if a.Err == nil {
				t.Fatal("want an error")
			}
			got := ErrorReason(a.Err)
			if strings.Contains(got, marker) || got != tc.reason {
				t.Errorf("reason %q, want %q", got, tc.reason)
			}
		})
	}
	if got := ErrorReason(context.DeadlineExceeded); got != "no answer within the time limit" {
		t.Errorf("deadline reason %q", got)
	}
	if got := ErrorReason(errors.New("first line " + marker + "\nsecond")); got != "other error" {
		t.Errorf("unclassified reason %q, want other error", got)
	}
}

// TestModelClientDoesNotFollowRedirects: the prompt is POSTed to the endpoint
// named and nowhere else (FR-016); a 307 or 308 is an error, not a re-POST.
func TestModelClientDoesNotFollowRedirects(t *testing.T) {
	var target atomic.Int64
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { target.Add(1) }))
	defer elsewhere.Close()
	for _, code := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		s := newChatServer(t, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, elsewhere.URL+r.URL.Path, code)
		})
		for _, client := range []*http.Client{NewModelClient(), nil} {
			q := newQwen(s.URL)
			q.HTTP, q.Timeout = client, 2*time.Second
			a := q.Decide(context.Background(), promptQuestion())
			if a.Err == nil || errors.Is(a.Err, ErrUnavailable) {
				t.Errorf("%d: answer %+v, want an error", code, a)
			}
		}
	}
	if n := target.Load(); n != 0 {
		t.Errorf("redirect target got %d requests, want 0", n)
	}
}

// refusedAfter is a transport that dials the real server for the first n
// connections and refuses every later one, as a model host going away
// mid-run would. Keep-alives are off, so every request dials.
func refusedAfter(n int64) *countingTransport {
	var dials atomic.Int64
	d := &net.Dialer{}
	return &countingTransport{base: &http.Transport{DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if dials.Add(1) > n {
				return nil, &net.OpError{Op: "dial", Net: network, Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
			}
			return d.DialContext(ctx, network, addr)
		}}}
}

// TestModelLostAfterAnswering: once the service has answered, a refused
// connection or a missing model is an error for that case (reason "cannot
// connect" / "model not found"), not unavailability: the decider keeps asking.
func TestModelLostAfterAnswering(t *testing.T) {
	ok := `{"choice":"none","confidence":0.5,"evidence":[]}`
	t.Run("connection refused", func(t *testing.T) {
		s := newChatServer(t, chatContent(ok))
		tr := refusedAfter(1)
		decide := modelDeciders(s.URL, &http.Client{Transport: tr})["qwen"]
		if a := decide(); a.Err != nil {
			t.Fatalf("first answer: %v", a.Err)
		}
		for i := 0; i < 2; i++ {
			a := decide()
			if a.Err == nil || errors.Is(a.Err, ErrUnavailable) || ErrorReason(a.Err) != "cannot connect" {
				t.Errorf("call %d after an answer: %v (reason %q), want a cannot connect error", i, a.Err, ErrorReason(a.Err))
			}
		}
		if n := tr.trips.Load(); n != 3 {
			t.Errorf("requests = %d, want 3 (still asking)", n)
		}
	})
	t.Run("model not found", func(t *testing.T) {
		var n atomic.Int64
		s := newChatServer(t, func(w http.ResponseWriter, r *http.Request) {
			if n.Add(1) == 1 {
				chatContent(ok)(w, r)
				return
			}
			replay([]byte(`{"error":"model \"x:1\" not found"}`), http.StatusNotFound)(w, r)
		})
		decide := modelDeciders(s.URL, &http.Client{})["qwen"]
		if a := decide(); a.Err != nil {
			t.Fatalf("first answer: %v", a.Err)
		}
		for i := 0; i < 2; i++ {
			a := decide()
			if a.Err == nil || errors.Is(a.Err, ErrUnavailable) || ErrorReason(a.Err) != "model not found" {
				t.Errorf("call %d after an answer: %v (reason %q), want a model not found error", i, a.Err, ErrorReason(a.Err))
			}
		}
		if got := s.calls.Load(); got != 3 {
			t.Errorf("requests = %d, want 3", got)
		}
	})
}

func TestPostSizeRejected(t *testing.T) {
	tokenBody, err := os.ReadFile("testdata/systemone_token_limit_response.json")
	if err != nil {
		t.Fatal(err)
	}
	bodyLimit, err := os.ReadFile("testdata/systemone_body_limit_response.json")
	if err != nil {
		t.Fatal(err)
	}
	post := func(status int, reply []byte) error {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			w.Write(reply)
		}))
		defer srv.Close()
		m := modelCall{url: srv.URL, model: "m", gone: new(atomic.Bool), answered: new(atomic.Bool)}
		_, err := m.post(context.Background(), map[string]string{"text": "hello"})
		return err
	}
	var sr *sizeRejected
	err = post(400, tokenBody)
	if !errors.As(err, &sr) || sr.Measured != 12157 || sr.Limit != 8192 || ErrorReason(err) != "status 400" {
		t.Errorf("400 token limit: err=%v sr=%v reason=%q", err, sr, ErrorReason(err))
	}
	sr = nil
	err = post(413, bodyLimit)
	reqLen := len(`{"text":"hello"}`)
	if !errors.As(err, &sr) || sr.Measured != reqLen || sr.Limit != 65536 || ErrorReason(err) != "status 413" {
		t.Errorf("413: err=%v sr=%v reason=%q", err, sr, ErrorReason(err))
	}
	sr = nil
	err = post(400, []byte(`{"error":"prompt 0 has 9000 tokens; expected 1-8192 (input is never truncated)"}`))
	if !errors.As(err, &sr) || sr.Measured != 9000 || sr.Limit != 8192 {
		t.Errorf("400 ascii hyphen: err=%v sr=%v", err, sr)
	}
	sr = nil
	err = post(400, []byte(`{"error":"bad schema"}`))
	if errors.As(err, &sr) || ErrorReason(err) != "status 400" {
		t.Errorf("other 400: err=%v reason=%q", err, ErrorReason(err))
	}
}
