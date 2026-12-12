package httpeval

import (
	"strings"
	"testing"
)

// TestStoredShortlists: the candidates file's shortlists come from the stored
// facts the link step reads: the stored caller (a closed set of /orders/* and
// /users/*) ranks the routes its values may reach first, where the text path
// ranks the items route its URL names.
func TestStoredShortlists(t *testing.T) {
	c := crowdedCorpus()
	const id = "storefront:shop/c.py:5"

	_, text := Shortlists(c, ShortlistSize, nil)
	if got := text[id]; len(got) == 0 || got[0].Template != "/items/{id}" {
		t.Fatalf("text path shortlist starts %v, want the items route first", got)
	}

	callers, short := storedShortlists(c, severalFacts(t, c), ShortlistSize)
	if len(callers) != 1 || callers[0].ID() != id || callers[0].Res == nil || callers[0].Res.State != StateSeveral {
		t.Fatalf("callers = %+v, want the stored several caller %s", callers, id)
	}
	got := short[id]
	if len(got) != ShortlistSize {
		t.Fatalf("shortlist has %d endpoints, want %d", len(got), ShortlistSize)
	}
	if !strings.HasPrefix(got[0].Template, "/orders/") {
		t.Errorf("stored shortlist starts %q, want an /orders route its values may reach", got[0].Template)
	}

	if _, all := storedShortlists(c, severalFacts(t, c), 0); len(all[id]) != 21 {
		t.Errorf("size 0 lists %d endpoints, want all 21", len(all[id]))
	}
}
