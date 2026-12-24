package dispatch

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// world is a small workspace written as text. A type is "repo Name" (C#,
// namespace N; "i:" marks an interface, "py:" a Python class of module m);
// bases follow a colon. A base is a type's name, prefixed "?" when only a
// guess, "~" when the type has no such definition anywhere, or "a|b" when it
// may be either.
type world struct {
	members map[string]*Member
	methods []Method
	ids     map[string]Ref // "repo Name" and "repo Name.method"
	next    int64
}

func build(t *testing.T, types []string, methods []string) (*Hierarchy, Methods, *world) {
	t.Helper()
	w := &world{members: map[string]*Member{}, ids: map[string]Ref{}}
	type decl struct {
		repo, name, lang, kind string
		bases                  []string
	}
	var ds []decl
	for _, s := range types {
		head, bases, _ := strings.Cut(s, ":=")
		f := strings.Fields(head)
		d := decl{repo: f[0], name: f[1], lang: "csharp", kind: "class", bases: strings.Fields(bases)}
		if n, ok := strings.CutPrefix(d.name, "i:"); ok {
			d.name, d.kind = n, "interface"
		}
		if n, ok := strings.CutPrefix(d.name, "py:"); ok {
			d.name, d.lang = n, "python"
		}
		ds = append(ds, d)
		w.next++
		w.ids[d.repo+" "+d.name] = Ref{d.repo, w.next}
		m := w.members[d.repo]
		if m == nil {
			m = &Member{Repo: d.repo}
			w.members[d.repo] = m
		}
		m.Types = append(m.Types, Type{ID: w.next, Language: d.lang, Scip: scip(d.lang, d.name), Package: "N", Chain: d.name, Kind: d.kind})
	}
	for _, d := range ds {
		m := w.members[d.repo]
		for _, b := range d.bases {
			base := Base{SourceID: w.ids[d.repo+" "+d.name].ID, Language: d.lang}
			switch {
			case b[0] == '?': // a project-wide name match
				base.Name, base.Guessed = b[1:], true
				base.BaseIDs = []int64{w.ids[d.repo+" "+b[1:]].ID}
				base.Targets = []string{"Elsewhere:" + b[1:]}
			case b[0] == '~':
				base.Name, base.Targets = b[1:], []string{"Lib:" + b[1:]}
			default:
				names := strings.Split(b, "|")
				base.Name = names[0]
				for _, n := range names {
					base.Targets = append(base.Targets, "N:"+n)
				}
			}
			m.Bases = append(m.Bases, base)
		}
	}
	for _, s := range methods { // "repo Type.Name(params)" with a leading "abstract " or "explicit:I "
		var me Method
		if r, ok := strings.CutPrefix(s, "abstract "); ok {
			me.Abstract, s = true, r
		}
		if r, ok := strings.CutPrefix(s, "explicit:"); ok {
			me.Explicit, s, _ = strings.Cut(r, " ")
		}
		repo, rest, _ := strings.Cut(s, " ")
		typ, name, _ := strings.Cut(rest, ".")
		w.next++
		me.Ref = Ref{repo, w.next}
		lang := "csharp"
		for _, d := range ds {
			if d.repo == repo && d.name == typ {
				lang = d.lang
			}
		}
		me.Scip = scip(lang, typ) + name + "."
		w.methods = append(w.methods, me)
	}
	var all []Member
	for _, repo := range []string{"a", "b", "c"} {
		if m := w.members[repo]; m != nil {
			all = append(all, *m)
		}
	}
	h := Build(all)
	return h, h.Methods(w.methods), w
}

func scip(lang, typ string) string { return lang + " p N . " + typ + "#" }

func groupNames(r Result) []string {
	var out []string
	for _, g := range r.Groups {
		var ms []string
		for _, m := range g.Methods {
			_, d, _ := strings.Cut(m.Scip, " . ")
			ms = append(ms, g.Type.Repo+" "+strings.TrimSuffix(d, "."))
		}
		out = append(out, strings.Join(ms, "+"))
	}
	slices.Sort(out)
	return out
}

func TestImplementations(t *testing.T) {
	for _, tc := range []struct {
		name           string
		types, methods []string
		on             string // the declared type; two when comma-separated
		union          bool
		want           []string
		certain        bool
		none           bool // no dispatch at all
	}{
		{name: "one implementation", on: "a IStore", types: []string{"a i:IStore", "a Sql := IStore"},
			methods: []string{"abstract a IStore.Save()", "a Sql.Save()"}, want: []string{"a Sql#Save()"}, certain: true},
		{name: "chain across members", on: "a IStore", types: []string{"a i:IStore", "b i:IUser := IStore", "c Base := IUser", "c Sql := Base"},
			methods: []string{"abstract a IStore.Save()", "c Base.Save()"}, want: []string{"c Base#Save()"}, certain: true},
		{name: "two implementations", on: "a IStore", types: []string{"a i:IStore", "a Sql := IStore", "b Mem := IStore"},
			methods: []string{"abstract a IStore.Save()", "a Sql.Save()", "b Mem.Save()"}, want: []string{"a Sql#Save()", "b Mem#Save()"}},
		{name: "none", on: "a IStore", types: []string{"a i:IStore"}, methods: []string{"abstract a IStore.Save()"}},
		{name: "only types below the declared one", on: "a IUser", types: []string{"a i:IStore", "a i:IUser := IStore", "a i:IOrder := IStore", "a U := IUser", "a O := IOrder"},
			methods: []string{"abstract a IStore.Create()", "a U.Create()", "a O.Create()"}, want: []string{"a U#Create()"}, certain: true},
		{name: "inherited from a base that does not implement it", on: "a IStore", types: []string{"a i:IStore", "a Base", "a Sql := Base IStore"},
			methods: []string{"abstract a IStore.Save()", "a Base.Save()"}, want: []string{"a Base#Save()"}, certain: true},
		{name: "abstract class in between", on: "a IStore", types: []string{"a i:IStore", "a Mid := IStore", "a Sql := Mid"},
			methods: []string{"abstract a IStore.Save()", "abstract a Mid.Save()", "a Sql.Save()"}, want: []string{"a Sql#Save()"}, certain: true},
		{name: "template method", on: "a Mid", types: []string{"a Mid", "a Sql := Mid", "a Other"},
			methods: []string{"abstract a Mid.Step()", "a Sql.Step()", "a Other.Step()"}, want: []string{"a Sql#Step()"}, certain: true},
		{name: "a concrete class is no dispatch", on: "a Mid", types: []string{"a Mid", "a Sql := Mid"},
			methods: []string{"a Mid.Step()", "a Sql.Step()"}, none: true},
		{name: "overloads are one implementation", on: "a IStore", types: []string{"a i:IStore", "a Sql := IStore"},
			methods: []string{"abstract a IStore.Save(int)", "abstract a IStore.Save(string)", "a Sql.Save(int)", "a Sql.Save(string)", "a Sql.Save(int,Map<int,int>)"},
			want:    []string{"a Sql#Save(int)+a Sql#Save(string)"}, certain: true},
		{name: "explicit implementation wins for its interface", on: "a IStore", types: []string{"a i:IStore", "a Sql := IStore"},
			methods: []string{"abstract a IStore.Save()", "explicit:IStore a Sql.Save()", "a Sql.Save()[2]"}, want: []string{"a Sql#Save()"}, certain: true},
		{name: "explicit implementation of another interface", on: "a IStore", types: []string{"a i:IStore", "a i:ILog", "a Base := IStore", "a Sql := Base ILog"},
			methods: []string{"abstract a IStore.Save()", "abstract a ILog.Save()", "a Base.Save()", "explicit:ILog a Sql.Save()"}, want: []string{"a Base#Save()"}, certain: true},
		{name: "default body alone", on: "a IStore", types: []string{"a i:IStore", "a Sql := IStore"},
			methods: []string{"a IStore.Save()"}, want: []string{"a IStore#Save()"}, certain: true},
		{name: "default body replaced", on: "a IStore", types: []string{"a i:IStore", "a Sql := IStore"},
			methods: []string{"a IStore.Save()", "a Sql.Save()"}, want: []string{"a IStore#Save()", "a Sql#Save()"}},
		{name: "decorator", on: "a IStore", types: []string{"a i:IStore", "a Sql := IStore", "a Cache := IStore"},
			methods: []string{"abstract a IStore.Save()", "a Sql.Save()", "a Cache.Save()"}, want: []string{"a Cache#Save()", "a Sql#Save()"}},
		{name: "guessed base", on: "a IStore", types: []string{"a i:IStore", "a Sql := IStore", "a Odd := ?IStore"},
			methods: []string{"abstract a IStore.Save()", "a Sql.Save()", "a Odd.Save()"}, want: []string{"a Sql#Save()"}},
		{name: "only a guessed base", on: "a IStore", types: []string{"a i:IStore", "a Odd := ?IStore"},
			methods: []string{"abstract a IStore.Save()", "a Odd.Save()"}},
		{name: "base that may be either", on: "a IStore", types: []string{"a i:IStore", "a i:IOther", "a Sql := IStore|IOther"},
			methods: []string{"abstract a IStore.Save()", "a Sql.Save()"}, want: []string{"a Sql#Save()"}},
		{name: "same name in two members", on: "a IStore", types: []string{"a i:IStore", "b i:IStore", "c Sql := IStore"},
			methods: []string{"abstract a IStore.Save()", "abstract b IStore.Save()", "c Sql.Save()"}, want: []string{"c Sql#Save()"}},
		{name: "a library base may implement it unseen", on: "a IStore", types: []string{"a i:IStore", "a Sql := IStore", "a Odd := ~LibStore IStore"},
			methods: []string{"abstract a IStore.Save()", "a Sql.Save()"}, want: []string{"a Sql#Save()"}},
		{name: "a library interface cannot", on: "a IStore", types: []string{"a i:IStore", "a Sql := ~IDisposable IStore"},
			methods: []string{"abstract a IStore.Save()", "a Sql.Save()"}, want: []string{"a Sql#Save()"}, certain: true},
		{name: "union receiver", on: "a IStore", union: true, types: []string{"a i:IStore", "a Sql := IStore"},
			methods: []string{"abstract a IStore.Save()", "a Sql.Save()"}, want: []string{"a Sql#Save()"}},
		{name: "cycle", on: "a A", types: []string{"a A := C", "a B := A", "a C := B"},
			methods: []string{"abstract a A.Go()", "a B.Go()"}, want: []string{"a B#Go()"}, certain: true},
		{name: "protocol", on: "a R", types: []string{"a py:R := ~Protocol", "a py:F := R"},
			methods: []string{"abstract a R.read()", "a F.read()"}, want: []string{"a F#read()"}},
		{name: "python abstract base", on: "a R", types: []string{"a py:R := ~ABC", "a py:F := R"},
			methods: []string{"abstract a R.read()", "a F.read()"}, want: []string{"a F#read()"}, certain: true},
		{name: "a mixin inherits the body the abstract base lacks", on: "a R",
			types:   []string{"a py:R := ~ABC", "a py:Mem := R", "a py:Base", "a py:Mixin := Base", "a py:Sql := Mixin R"},
			methods: []string{"abstract a R.save()", "a Mem.save()", "a Base.save()"}, want: []string{"a Base#save()", "a Mem#save()"}},
		{name: "a mixin's body is the only one", on: "a R", types: []string{"a py:R := ~ABC", "a py:Base", "a py:Mixin := Base", "a py:Sql := Mixin R"},
			methods: []string{"abstract a R.save()", "a Base.save()"}, want: []string{"a Base#save()"}, certain: true},
		{name: "a library mixin may hold the body", on: "a R", types: []string{"a py:R := ~ABC", "a py:Mem := R", "a py:Sql := ~LibMixin R"},
			methods: []string{"abstract a R.save()", "a Mem.save()"}, want: []string{"a Mem#save()"}},
		{name: "two bases with a body are both possible", on: "a R", types: []string{"a py:R := ~ABC", "a py:A", "a py:B", "a py:Deep := B", "a py:Sql := Deep A R"},
			methods: []string{"abstract a R.save()", "a A.save()", "a B.save()"}, want: []string{"a A#save()", "a B#save()"}},
		{name: "an overridden base is not run", on: "a R", types: []string{"a py:R := ~ABC", "a py:Base := R", "a py:A := Base", "a py:B := Base", "a py:Sql := A B"},
			methods: []string{"abstract a R.save()", "abstract a Base.save()", "a A.save()"}, want: []string{"a A#save()"}, certain: true},
		{name: "languages never mix", on: "a IStore", types: []string{"a i:IStore", "a py:Sql := IStore"},
			methods: []string{"abstract a IStore.Save()", "a Sql.Save()"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, ms, w := build(t, tc.types, tc.methods)
			ref, ok := w.ids[tc.on]
			if !ok {
				t.Fatalf("no type %s", tc.on)
			}
			got := h.Implementations([]Ref{ref}, !tc.union, ms)
			if tc.none != (len(got.Abstract) == 0) {
				t.Fatalf("dispatches = %v, want %v", len(got.Abstract) > 0, !tc.none)
			}
			if names := groupNames(got); !slices.Equal(names, tc.want) || got.Certain != tc.certain {
				t.Errorf("implementations = %v certain %v, want %v %v", names, got.Certain, tc.want, tc.certain)
			}
			if len(tc.want) == 1 && !tc.certain && got.Candidates() != 2 {
				t.Errorf("candidates = %d, want 2 for an unseen alternative", got.Candidates())
			}
		})
	}
}

func TestNamedFollowsReexports(t *testing.T) {
	h := Build([]Member{
		{Repo: "lib", Types: []Type{{ID: 1, Language: "python", Scip: "s1", Package: "lib.db.repo", Chain: "IRepo", Kind: "class"}},
			Reexports: []Reexport{{"lib", "Repo", "lib.db", "IRepo"}, {"lib.db", "*", "lib.db.repo", "*"}, {"lib.db.repo", "*", "lib.db", "*"}}},
		{Repo: "app", Types: []Type{{ID: 1, Language: "python", Scip: "s2", Package: "app", Chain: "Sql", Kind: "class"}},
			Bases: []Base{{SourceID: 1, Language: "python", Name: "Repo", Targets: []string{"lib:Repo"}}}},
	})
	if got := fmt.Sprint(h.Named("python", []string{"lib:Repo", "lib:Missing"})); got != "[{lib 1}]" {
		t.Errorf("named = %s", got)
	}
	if up := h.nodes[Ref{"app", 1}].up; len(up) != 1 || up[0].trust != sure {
		t.Errorf("base through a re-export = %+v", up)
	}
}

func TestOwnerScipAndParams(t *testing.T) {
	for scip, want := range map[string]struct {
		owner string
		n     int
	}{
		"csharp a/b.csproj N . Repo`1#Save(Map<int,int>,int[]).": {"csharp a/b.csproj N . Repo`1#", 2},
		"csharp a/b(x)#1.csproj N . A#B#Run().":                  {"csharp a/b(x)#1.csproj N . A#B#", 0},
		"python app app.svc . Svc#go().":                         {"python app app.svc . Svc#", 0},
		"csharp p N . A#M((int,string)).":                        {"csharp p N . A#", 1},
	} {
		if o, n := ownerScip(scip), params(scip); o != want.owner || n != want.n {
			t.Errorf("%s = %q %d, want %q %d", scip, o, n, want.owner, want.n)
		}
	}
}
