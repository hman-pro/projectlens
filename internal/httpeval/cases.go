package httpeval

import (
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Case is one labelled caller. Expect is an endpoint id or "none".
type Case struct {
	Caller string   `yaml:"caller"`
	Expect string   `yaml:"expect"`
	Tags   []string `yaml:"tags,omitempty"`
}

// CaseFile is a labelled-case file. Seed is set when the file was sampled.
type CaseFile struct {
	Workspace string `yaml:"workspace,omitempty"`
	Seed      *int64 `yaml:"seed,omitempty"`
	Cases     []Case `yaml:"cases"`
}

// LoadCases reads a labelled-case file and rejects any case with no expect.
func LoadCases(path string) (CaseFile, error) {
	var cf CaseFile
	b, err := os.ReadFile(path)
	if err != nil {
		return cf, fmt.Errorf("read cases %s: %w", path, err)
	}
	if err := yaml.Unmarshal(b, &cf); err != nil {
		return CaseFile{}, fmt.Errorf("parse cases %s: %w", path, err)
	}
	for _, c := range cf.Cases {
		if c.Expect == "" {
			return CaseFile{}, fmt.Errorf("cases %s: case for caller %q has an empty expect (use an endpoint id or none)", path, c.Caller)
		}
	}
	return cf, nil
}

// WorkspaceMismatch returns a warning when the cases file names a workspace
// other than the run's: its case ids name another workspace's members, so
// every case would likely be stale. A file naming no workspace is not checked.
func WorkspaceMismatch(cf CaseFile, workspace string) (string, bool) {
	if cf.Workspace == "" || cf.Workspace == workspace {
		return "", false
	}
	return fmt.Sprintf("cases file is labelled for workspace %q, not %q: its cases are likely all stale",
		cf.Workspace, workspace), true
}

// Sample draws n callers, deterministic for a seed and spread across members:
// every member with callers is represented when n is at least their number
// (one random caller each first, then the rest drawn from what is left); a
// smaller n takes n distinct members, drawn at random. n <= 0 or n at least
// len(callers) returns every caller. The result is in id order.
func Sample(callers []Caller, n int, seed int64) []Caller {
	all := append([]Caller(nil), callers...)
	sort.SliceStable(all, func(i, j int) bool { return all[i].ID() < all[j].ID() })
	if n <= 0 || n >= len(all) {
		return all
	}
	rng := rand.New(rand.NewPCG(uint64(seed), 0x6c656e73))
	var members []string
	byMember := map[string][]int{} // member -> indexes into all
	for i, c := range all {
		if _, ok := byMember[c.Member]; !ok {
			members = append(members, c.Member)
		}
		byMember[c.Member] = append(byMember[c.Member], i)
	}
	sort.Strings(members)
	rng.Shuffle(len(members), func(i, j int) { members[i], members[j] = members[j], members[i] })
	taken := map[int]bool{}
	for _, m := range members {
		if len(taken) == n {
			break
		}
		idxs := byMember[m]
		taken[idxs[rng.IntN(len(idxs))]] = true
	}
	var rest []int
	for i := range all {
		if !taken[i] {
			rest = append(rest, i)
		}
	}
	rng.Shuffle(len(rest), func(i, j int) { rest[i], rest[j] = rest[j], rest[i] })
	for _, i := range rest[:n-len(taken)] {
		taken[i] = true
	}
	out := make([]Caller, 0, n)
	for i, c := range all {
		if taken[i] {
			out = append(out, c)
		}
	}
	return out
}

// oneLine folds line breaks to spaces so a display field stays inside its
// YAML comment line.
func oneLine(s string) string {
	return strings.Join(strings.Fields(strings.NewReplacer("\r", " ", "\n", " ").Replace(s)), " ")
}

// yamlScalar is s as a YAML scalar (quoted only when it must be).
func yamlScalar(s string) (string, error) {
	b, err := yaml.Marshal(s)
	if err != nil {
		return "", fmt.Errorf("encode %q: %w", s, err)
	}
	return strings.TrimRight(string(b), "\n"), nil
}

// WriteCandidates writes the labelling file: every caller, in the order
// given, with empty expect and tags: [], each preceded by one comment line
// with the caller's method ("?" when unknown) and URL expression, then one per
// shortlist endpoint. The comment lines show the caller's URLExpr (redacted
// where callers are built) and the endpoints' display fields (ShownTemplate,
// ShownHandler), never raw source, Template or Handler: the file leaves the
// process, so it holds only text redacted upstream. seed is written when the
// callers were sampled.
func WriteCandidates(w io.Writer, workspace string, callers []Caller, shortlists map[string][]Endpoint, seed *int64) error {
	var b strings.Builder
	if workspace != "" {
		ws, err := yamlScalar(workspace)
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, "workspace: %s\n", ws)
	}
	if seed != nil {
		fmt.Fprintf(&b, "seed: %d\n", *seed)
	}
	b.WriteString("cases:\n")
	for _, c := range callers {
		method := oneLine(c.Method)
		if method == "" {
			method = "?"
		}
		fmt.Fprintf(&b, "  # call: %s %s\n", method, oneLine(c.URLExpr))
		fmt.Fprintf(&b, "  # path: %s\n", pathComment(c))
		eps := shortlists[c.ID()]
		width := 0
		for _, e := range eps {
			width = max(width, len(oneLine(e.ID())))
		}
		for _, e := range eps {
			method := oneLine(e.Method)
			if method == "" {
				method = "ANY"
			}
			handler := oneLine(e.ShownHandler)
			if handler == "" {
				handler = "(unknown)"
			}
			fmt.Fprintf(&b, "  # %-*s  %-6s %s  %s\n", width, oneLine(e.ID()), method, oneLine(e.ShownTemplate), handler)
		}
		id, err := yamlScalar(c.ID())
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, "  - caller: %s\n    expect:\n    tags: []\n", id)
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("write candidates: %w", err)
	}
	return nil
}

// pathComment is the caller's path state, and for a path not resolved its
// source: "resolved" or "<state> <source>". A caller with no stored
// resolution reads as unresolved with an unknown source.
func pathComment(c Caller) string {
	state, source := callerPath(c)
	if state == StateResolved {
		return state
	}
	return state + " " + source
}

// callerPath is the caller's path state and source ("" when resolved).
func callerPath(c Caller) (state, source string) {
	if c.Res == nil {
		return StateUnresolved, SourceUnknown
	}
	state = c.Res.State
	if state == "" {
		state = c.Res.pathState()
	}
	if state == StateResolved {
		return state, ""
	}
	source = c.Res.Source
	if source == "" {
		source = SourceUnknown
	}
	return state, source
}
