package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// countingEmbedder returns [len(text)] for each text and counts its calls.
type countingEmbedder struct {
	calls atomic.Int32
	delay time.Duration
	fail  atomic.Bool
}

func (c *countingEmbedder) EmbedBatch(_ context.Context, texts []string) ([][]float32, error) {
	c.calls.Add(1)
	if c.delay > 0 {
		time.Sleep(c.delay)
	}
	if c.fail.Load() {
		return nil, errors.New("ollama down")
	}
	out := make([][]float32, len(texts))
	for i, s := range texts {
		out[i] = []float32{float32(len(s))}
	}
	return out, nil
}

func (c *countingEmbedder) ProviderName() string { return "fake" }

func TestMemoEmbedderOneInnerCallPerText(t *testing.T) {
	inner := &countingEmbedder{}
	m := newMemoEmbedder(inner)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		v, err := m.EmbedBatch(ctx, []string{"hello"})
		if err != nil || len(v) != 1 || v[0][0] != 5 {
			t.Fatalf("EmbedBatch = %v, %v", v, err)
		}
		v[0][0] = 99 // a caller mutating its copy must not poison the cache
	}
	if n := inner.calls.Load(); n != 1 {
		t.Fatalf("inner calls = %d, want 1", n)
	}
	v, _ := m.EmbedBatch(ctx, []string{"hello"})
	if v[0][0] != 5 {
		t.Fatalf("cached vector was mutated: %v", v)
	}
}

func TestMemoEmbedderConcurrentSameText(t *testing.T) {
	inner := &countingEmbedder{delay: 30 * time.Millisecond}
	m := newMemoEmbedder(inner)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := m.EmbedBatch(context.Background(), []string{"same query"}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := inner.calls.Load(); n != 1 {
		t.Fatalf("inner calls = %d for 8 concurrent identical queries, want 1 (research R10)", n)
	}
}

func TestMemoEmbedderEvictsAt256(t *testing.T) {
	if memoCapacity != 256 {
		t.Fatalf("memoCapacity = %d, want 256", memoCapacity)
	}
	inner := &countingEmbedder{}
	m := newMemoEmbedder(inner)
	ctx := context.Background()
	for i := 0; i < memoCapacity; i++ {
		if _, err := m.EmbedBatch(ctx, []string{fmt.Sprintf("q%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = m.EmbedBatch(ctx, []string{"q0"})
	if n := inner.calls.Load(); n != 256 {
		t.Fatalf("calls after refilling = %d, want 256 (q0 still cached)", n)
	}
	_, _ = m.EmbedBatch(ctx, []string{"q256"}) // full: clears, then caches q256
	_, _ = m.EmbedBatch(ctx, []string{"q256"})
	if n := inner.calls.Load(); n != 257 {
		t.Fatalf("calls = %d, want 257", n)
	}
	_, _ = m.EmbedBatch(ctx, []string{"q0"})
	if n := inner.calls.Load(); n != 258 {
		t.Fatalf("calls = %d, want 258 (q0 evicted by the clear)", n)
	}
}

func TestMemoEmbedderDoesNotCacheErrors(t *testing.T) {
	inner := &countingEmbedder{}
	inner.fail.Store(true)
	m := newMemoEmbedder(inner)
	ctx := context.Background()
	if _, err := m.EmbedBatch(ctx, []string{"x"}); err == nil {
		t.Fatal("want error")
	}
	inner.fail.Store(false)
	if _, err := m.EmbedBatch(ctx, []string{"x"}); err != nil {
		t.Fatal(err)
	}
	if n := inner.calls.Load(); n != 2 {
		t.Fatalf("calls = %d, want 2", n)
	}
}

func TestMemoEmbedderBatchAndProbe(t *testing.T) {
	inner := &countingEmbedder{}
	m := newMemoEmbedder(inner)
	ctx := context.Background()
	v, err := m.EmbedBatch(ctx, []string{"a", "bbb"})
	if err != nil || len(v) != 2 || v[1][0] != 3 {
		t.Fatalf("batch = %v, %v", v, err)
	}
	if m.ProviderName() != "fake" {
		t.Errorf("ProviderName = %q", m.ProviderName())
	}
	// Ping must reach the provider every time, never the cache.
	before := inner.calls.Load()
	for i := 0; i < 2; i++ {
		if err := m.Ping(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if got := inner.calls.Load() - before; got != 2 {
		t.Fatalf("Ping made %d inner calls, want 2", got)
	}
	inner.fail.Store(true)
	if err := m.Ping(ctx); err == nil {
		t.Fatal("Ping hid a provider failure")
	}
}
