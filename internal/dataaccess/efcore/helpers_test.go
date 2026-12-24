package efcore

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/dataaccess"
	"github.com/hman-pro/projectlens/internal/syntax"
	"github.com/hman-pro/projectlens/internal/syntax/csharp"
)

// sources are C# files by path. A file's project is its first path segment
// when it has one ("api/Orders.cs"), else ".".
type sources map[string]string

// input is what the indexer hands over: files named *ModelSnapshot.cs are
// snapshots and are not parsed for symbols, as they are generated code.
func (s sources) input(t testing.TB) Input {
	t.Helper()
	ex, err := csharp.New()
	if err != nil {
		t.Fatal(err)
	}
	defer ex.Close()
	tp, err := csharp.NewTreeParser()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tp.Close)
	in := Input{Parse: tp.Parse, AmbiguityCap: 3, Source: func(p string) ([]byte, error) {
		src, ok := s[p]
		if !ok {
			return nil, fmt.Errorf("no file %s", p)
		}
		return []byte(src), nil
	}}
	paths := make([]string, 0, len(s))
	for p := range s {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	for _, p := range paths {
		if strings.HasSuffix(p, "ModelSnapshot.cs") {
			in.Snapshots = append(in.Snapshots, p)
			continue
		}
		project := "."
		if dir, _, ok := strings.Cut(p, "/"); ok {
			project = dir
		}
		fr, err := ex.Extract(syntax.FileContext{RelPath: p, Project: syntax.Project{Key: project}}, []byte(s[p]))
		if err != nil {
			t.Fatal(err)
		}
		if fr.ErrorNodes > 0 {
			t.Fatalf("%s has %d syntax errors", p, fr.ErrorNodes)
		}
		in.Files = append(in.Files, fr)
	}
	return in
}

func recognise(t testing.TB, s sources) (dataaccess.ORMResult, Input) {
	t.Helper()
	in := s.input(t)
	return Recognise(in), in
}

// modelLines renders the models as "model|table|name_source|file:line".
func modelLines(res dataaccess.ORMResult) []string {
	var out []string
	for _, m := range res.Models {
		out = append(out, fmt.Sprintf("%s|%s|%s|%s:%d", m.Model, m.Table, m.NameSource, m.File, m.Line))
	}
	slices.Sort(out)
	return out
}

// accessLines renders the accesses as "function table direction class", with
// " via M", " 1/n" and " for C" where they apply; function is "-" for the file.
func accessLines(res dataaccess.ORMResult, in Input) []string {
	names := map[string][]string{}
	for _, f := range in.Files {
		for _, sym := range f.Symbols {
			names[f.Path] = append(names[f.Path], sym.Name)
		}
	}
	var out []string
	for _, a := range res.Accesses {
		fn := "-"
		if a.FromSymbol >= 0 {
			fn = names[a.File][a.FromSymbol]
		}
		s := fmt.Sprintf("%s %s %s %s", fn, a.Table, a.Direction, a.Class)
		if a.Via != "" {
			s += " via " + a.Via
		}
		if a.Candidates > 0 {
			s += fmt.Sprintf(" 1/%d", a.Candidates)
		}
		if len(a.For) > 0 {
			s += " for " + strings.Join(a.For, ", ")
		}
		out = append(out, s)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func diffLines(t testing.TB, what string, got, want []string) {
	t.Helper()
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("%s\n got: %s\nwant: %s", what, strings.Join(got, "\n      "), strings.Join(want, "\n      "))
	}
}
