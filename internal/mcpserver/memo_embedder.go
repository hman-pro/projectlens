package mcpserver

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/hman-pro/projectlens/internal/retrieval"
)

// memoCapacity bounds the query-embedding cache (research R10).
const memoCapacity = 256

// memoCallTimeout bounds a shared embedding call, which runs detached from
// any one caller's cancellation.
const memoCallTimeout = 20 * time.Second

// memoEmbedder caches query embeddings by text so a cross-member search
// embeds its query once, however many members' routers ask (research R10).
// Concurrent misses on the same text share one inner call. The cache is
// cleared when it reaches memoCapacity. Errors are never cached.
type memoEmbedder struct {
	inner retrieval.QueryEmbedder

	mu       sync.Mutex
	cache    map[string][]float32
	inflight map[string]*memoCall
}

type memoCall struct {
	done chan struct{}
	vec  []float32
	err  error
}

func newMemoEmbedder(inner retrieval.QueryEmbedder) *memoEmbedder {
	return &memoEmbedder{inner: inner, cache: map[string][]float32{}, inflight: map[string]*memoCall{}}
}

// EmbedBatch implements retrieval.QueryEmbedder. Single-text calls (every
// query path) go through the cache; larger batches go straight to the inner
// embedder.
func (m *memoEmbedder) EmbedBatch(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) != 1 {
		return m.inner.EmbedBatch(ctx, texts)
	}
	vec, err := m.embedOne(ctx, texts[0])
	if err != nil {
		return nil, err
	}
	return [][]float32{vec}, nil
}

func (m *memoEmbedder) embedOne(ctx context.Context, text string) ([]float32, error) {
	m.mu.Lock()
	if v, ok := m.cache[text]; ok {
		m.mu.Unlock()
		return clone(v), nil
	}
	c, ok := m.inflight[text]
	if !ok {
		c = &memoCall{done: make(chan struct{})}
		m.inflight[text] = c
		go m.run(ctx, text, c)
	}
	m.mu.Unlock()

	// Every caller, the first included, waits on its own context; the
	// shared call runs detached, so one caller giving up fails no other.
	select {
	case <-c.done:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if c.err != nil {
		return nil, c.err
	}
	return clone(c.vec), nil
}

// run performs the shared inner call for text on a context detached from
// the caller's cancellation but bounded by memoCallTimeout. The deferred
// block always releases the inflight entry and closes done, even on panic.
func (m *memoEmbedder) run(ctx context.Context, text string, c *memoCall) {
	defer func() {
		if r := recover(); r != nil {
			c.vec, c.err = nil, fmt.Errorf("embed query: panic: %v", r)
		}
		m.mu.Lock()
		delete(m.inflight, text)
		if c.err == nil {
			if len(m.cache) >= memoCapacity {
				clear(m.cache)
			}
			m.cache[text] = c.vec
		}
		m.mu.Unlock()
		close(c.done)
	}()
	callCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), memoCallTimeout)
	defer cancel()
	out, err := m.inner.EmbedBatch(callCtx, []string{text})
	if err == nil && len(out) == 0 {
		err = errEmptyEmbedding
	}
	if err != nil {
		c.err = err
		return
	}
	c.vec = clone(out[0])
}

type memoError string

func (e memoError) Error() string { return string(e) }

const errEmptyEmbedding = memoError("embedder returned no vectors")

func clone(v []float32) []float32 { return append([]float32(nil), v...) }

// ProviderName forwards the inner embedder's provider name, so index_status
// reports the real provider.
func (m *memoEmbedder) ProviderName() string {
	if n, ok := m.inner.(interface{ ProviderName() string }); ok {
		return n.ProviderName()
	}
	return ""
}

// Ping probes the inner embedder, never the cache: with its own Ping when it
// has one, else with an uncached embed call.
func (m *memoEmbedder) Ping(ctx context.Context) error {
	if p, ok := m.inner.(interface{ Ping(context.Context) error }); ok {
		return p.Ping(ctx)
	}
	_, err := m.inner.EmbedBatch(ctx, []string{"ping"})
	return err
}
