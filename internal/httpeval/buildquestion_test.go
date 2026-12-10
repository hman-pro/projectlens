package httpeval

import (
	"strings"
	"testing"
)

// TestBuildQuestionModes: BuildQuestion shows the redacted resolved path with
// its mode, the given config and candidates, as Assemble's questions do.
func TestBuildQuestionModes(t *testing.T) {
	cfg := []ConfigValue{{Member: "a", File: "c.yaml", Line: 1, Key: "svc.url", Value: "http://svc:80"}}
	cands := []Endpoint{{Ref: Ref{Member: "b", File: "r.go", Line: 3}, Method: "GET", Template: "/items/{id}", Norm: "/items/{}", ShownTemplate: "/items/{id}"}}
	strict := Caller{Ref: Ref{Member: "a", File: "x.py", Line: 2}, Method: "GET", URLExpr: `"http://svc:80/items/" + id`,
		Res: &Resolution{Full: "http://svc:80/items/{}", Host: "svc"}}
	red := NewRedactor()

	q := BuildQuestion(strict, cfg, cands, map[string]bool{"svc": true}, red)
	if len(q.Config) != 1 || len(q.Candidates) != 1 || q.Caller.ID() != strict.ID() {
		t.Fatalf("question fields: %+v", q)
	}
	if p := CallerMaterial(q); !strings.Contains(p, "  resolved path: /items/{param}\n") {
		t.Errorf("strict mode missing:\n%s", p)
	}
	q = BuildQuestion(strict, cfg, cands, map[string]bool{}, red)
	if p := CallerMaterial(q); !strings.Contains(p, "(host not found in config)") {
		t.Errorf("unchecked mode missing:\n%s", p)
	}
	tok := Caller{Ref: Ref{Member: "a", File: "x.py", Line: 4}, Method: "GET",
		Res: &Resolution{Full: "http://svc:80/hooks/AbCdEf0123456789AbCdEf0123456789xyz", Host: "svc"}}
	before := red.Counts().ExcerptRedactions
	q = BuildQuestion(tok, cfg, cands, map[string]bool{"svc": true}, red)
	if p := CallerMaterial(q); !strings.Contains(p, "/hooks/[REDACTED]") || strings.Contains(p, "AbCdEf") {
		t.Errorf("token not masked:\n%s", p)
	}
	if red.Counts().ExcerptRedactions <= before {
		t.Error("redactor did not count the masked path")
	}
}
