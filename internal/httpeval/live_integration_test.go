//go:build integration

package httpeval

import (
	"context"
	"net/http"
	"os"
	"slices"
	"testing"
	"time"
)

// liveTimeout allows for a cold model load on the first call.
const liveTimeout = 5 * time.Minute

// liveEndpoint is the first set variable of names, else Ollama's default.
func liveEndpoint(names ...string) string {
	for _, n := range names {
		if v := os.Getenv(n); v != "" {
			return v
		}
	}
	return "http://localhost:11434"
}

// liveQuestions are two questions shaped like the fixture workspace's
// (testdata/http-workspace): a direct call to a catalog route and a call to an
// external host.
func liveQuestions() []Question {
	cands := []Endpoint{
		{Ref: Ref{Member: "catalog-api", File: "main.go", Line: 10}, Language: "go",
			Method: "GET", Template: "/items/{id}", Handler: "getItem",
			ShownTemplate: "/items/{id}", ShownHandler: "getItem"},
		{Ref: Ref{Member: "catalog-api", File: "main.go", Line: 11}, Language: "go",
			Method: "GET", Template: "/items/{id}/reviews", Handler: "listReviews",
			ShownTemplate: "/items/{id}/reviews", ShownHandler: "listReviews"},
		{Ref: Ref{Member: "billing-api", File: "Controllers/InvoicesController.cs", Line: 9}, Language: "csharp",
			Method: "POST", Template: "/api/Invoices/{id}/pay", Handler: "Pay",
			ShownTemplate: "/api/Invoices/{id}/pay", ShownHandler: "Pay"},
	}
	cfg := []ConfigValue{{Member: "storefront", File: "config.yaml", Line: 3,
		Key: "services.billing.base_url", Value: "http://billing-api:5000/api"}}
	return []Question{
		{Caller: Caller{Ref: Ref{Member: "storefront", File: "shop/catalog_client.py", Line: 13},
			Language: "python", Method: "GET", Symbol: "show_item",
			URLExpr:      `f"http://catalog-api:8080/items/{item_id}"`,
			Snippet:      "def show_item(item_id):\n    return requests.get(f\"http://catalog-api:8080/items/{item_id}\").json()",
			SnippetStart: 12}, Config: cfg, Candidates: cands},
		{Caller: Caller{Ref: Ref{Member: "storefront", File: "shop/billing_client.py", Line: 27},
			Language: "python", Method: "GET", Symbol: "exchange_rate",
			URLExpr:      `"https://api.example.com/items/7"`,
			Snippet:      "def exchange_rate():\n    return requests.get(\"https://api.example.com/items/7\").json()",
			SnippetStart: 26}, Config: cfg, Candidates: cands},
	}
}

// TestLive asks both model deciders the two questions against real
// endpoints and checks the answers are well formed (not that they are right:
// that is what the evaluation measures). It runs only with
// PROJECTLENS_EVAL_LIVE=1; endpoints come from PROJECTLENS_EVAL_QWEN_ENDPOINT
// and PROJECTLENS_EVAL_AUTOTRUST_ENDPOINT, each defaulting to
// PROJECTLENS_OLLAMA_ENDPOINT.
func TestLive(t *testing.T) {
	if os.Getenv("PROJECTLENS_EVAL_LIVE") != "1" {
		t.Skip("set PROJECTLENS_EVAL_LIVE=1 to call the live model endpoints")
	}
	deciders := []Decider{
		&Qwen{Endpoint: liveEndpoint("PROJECTLENS_EVAL_QWEN_ENDPOINT", "PROJECTLENS_OLLAMA_ENDPOINT"),
			Model: DefaultQwenModel, HTTP: &http.Client{}, Timeout: liveTimeout},
		&Autotrust{Endpoint: liveEndpoint("PROJECTLENS_EVAL_AUTOTRUST_ENDPOINT", "PROJECTLENS_OLLAMA_ENDPOINT"),
			Model: DefaultAutotrustModel, HTTP: &http.Client{}, Timeout: liveTimeout},
	}
	for _, d := range deciders {
		for _, q := range liveQuestions() {
			start := time.Now()
			a := d.Decide(context.Background(), q)
			t.Logf("%s %s → %q probs %v evidence %v in %v", d.Name(), q.Caller.ID(), a.Choice, a.Probs, a.Evidence,
				time.Since(start).Round(time.Millisecond))
			if a.Err != nil {
				t.Errorf("%s %s: %v", d.Name(), q.Caller.ID(), a.Err)
				continue
			}
			if !slices.Contains(options(q), a.Choice) {
				t.Errorf("%s %s: choice %q is not an option", d.Name(), q.Caller.ID(), a.Choice)
			}
			if p, ok := a.Probs[a.Choice]; !ok || !validProb(p) {
				t.Errorf("%s %s: probability of the choice %v (present %v)", d.Name(), q.Caller.ID(), p, ok)
			}
		}
	}
}
