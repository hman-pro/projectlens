package resolve_test

// Spec 005 SC-001 and SC-002 (research R9): small synthetic C# and Python
// projects under testdata/receiver-types, read by the real extractors; the
// `no-edge:` lines of Outside.cs and forms.py are calls on library, builtin
// and collection types (US2), and Wiring.cs / wiring.py the outside base a
// project type implements (FR-008). A comment on a call line states the
// expected edge:
//
//	// edge: UserStore#Save(string).      (Python: # edge: UserStore#save().)
//	// no-edge: AuditLog#Save(string).    the caller has no edge to that target
//
// The suffix is matched against the end of the target's SCIP id. Each fixture
// function makes one call per target, so a call line names its caller.

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/syntax"
	"github.com/hman-pro/projectlens/internal/syntax/resolve"
)

const receiverRoot = "testdata/receiver-types"

// receiverGaps lists "file:line" comments the resolver does not satisfy yet.
// They are logged, not asserted; the value says why.
var receiverGaps = map[string]string{}

var expectRe = regexp.MustCompile(`(?://|#)\s*(no-edge|edge):\s*(\S+)`)

type expectation struct {
	file    string
	line    int
	negate  bool
	suffix  string
	callers []string // SCIP ids of the symbols the line's calls sit in
}

// receiverExpectations reads the comments of the fixture files, in dir.
func receiverExpectations(t *testing.T, dir string, fs []syntax.FileResult) []expectation {
	t.Helper()
	var out []expectation
	for _, fr := range fs {
		src, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(fr.Path)))
		if err != nil {
			t.Fatal(err)
		}
		for i, l := range strings.Split(string(src), "\n") {
			m := expectRe.FindStringSubmatch(l)
			if m == nil {
				continue
			}
			ex := expectation{file: fr.Path, line: i + 1, negate: m[1] == "no-edge", suffix: m[2]}
			for _, c := range fr.Calls {
				if c.Line == ex.line && c.FromSymbol >= 0 {
					if s := fr.Symbols[c.FromSymbol].Scip; !slices.Contains(ex.callers, s) {
						ex.callers = append(ex.callers, s)
					}
				}
			}
			out = append(out, ex)
		}
	}
	return out
}

func targetsOf(edges []resolve.Edge, caller string, line int) []string {
	var out []string
	for _, e := range edges {
		if e.EdgeType == resolve.EdgeCalls && e.SourceScip == caller && (line == 0 || e.Line == line) {
			out = append(out, e.TargetScip)
		}
	}
	return out
}

func checkReceiverProject(t *testing.T, lang string) {
	dir := filepath.Join(receiverRoot, lang)
	fs := loadTree(t, dir)
	if len(fs) == 0 {
		t.Fatalf("%s: no fixture files loaded", dir)
	}
	exps := receiverExpectations(t, dir, fs)
	if len(exps) == 0 {
		t.Fatalf("%s: no edge comments found", dir)
	}
	edges, _ := resolve.Resolve(fs, resolve.DefaultCap)

	// FR-011: the file order does not matter.
	rev := slices.Clone(fs)
	slices.Reverse(rev)
	if got, _ := resolve.Resolve(rev, resolve.DefaultCap); !reflect.DeepEqual(got, edges) {
		t.Errorf("%s: reversed file order changes the edges:\n got  %+v\n want %+v", lang, got, edges)
	}

	// Expected targets per call line, for check (c).
	wantAt := map[string][]string{}
	for _, ex := range exps {
		if !ex.negate {
			k := fmt.Sprintf("%s:%d", ex.file, ex.line)
			wantAt[k] = append(wantAt[k], ex.suffix)
		}
	}

	for _, ex := range exps {
		where := fmt.Sprintf("%s:%d", ex.file, ex.line)
		if why, ok := receiverGaps[where]; ok {
			t.Logf("gap %s (%s): not asserted", where, why)
			continue
		}
		if len(ex.callers) == 0 {
			t.Errorf("%s: comment on a line with no call inside a symbol", where)
			continue
		}
		for _, caller := range ex.callers {
			if ex.negate {
				for _, tg := range targetsOf(edges, caller, 0) {
					if strings.HasSuffix(tg, ex.suffix) {
						t.Errorf("%s: %s has an edge to %s, want none to ...%s", where, caller, tg, ex.suffix)
					}
				}
				continue
			}
			got := targetsOf(edges, caller, ex.line)
			if !slices.ContainsFunc(got, func(tg string) bool { return strings.HasSuffix(tg, ex.suffix) }) {
				t.Errorf("%s: %s: want an edge to ...%s, got %v", where, caller, ex.suffix, got)
			}
			// (c) no edge at this line to a same-named method of another type.
			name := methodName(ex.suffix)
			for _, tg := range got {
				d := desc(tg)
				if !strings.Contains(d, "#") || methodName(d) != name {
					continue
				}
				if !slices.ContainsFunc(wantAt[where], func(s string) bool { return strings.HasSuffix(tg, s) }) {
					t.Errorf("%s: %s: edge to %s, a same-named method of another type than ...%s", where, caller, tg, ex.suffix)
				}
			}
		}
	}
}

func TestReceiverTypesFixture(t *testing.T) {
	for _, lang := range []string{"csharp", "python"} {
		t.Run(lang, func(t *testing.T) { checkReceiverProject(t, lang) })
	}
	for where, why := range receiverGaps {
		t.Logf("resolver gap %s: %s", where, why)
	}
}
