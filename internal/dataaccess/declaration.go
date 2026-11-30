package dataaccess

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/hman-pro/projectlens/internal/config"
)

// getter is one way to obtain a container object: a call `call(arg)` or a
// subscript `subscript[x]`. arg argGetContainer applies the .NET rule.
type getter struct {
	call, subscript string
	arg             int
}

// accessMethod is a declared access method of one class.
type accessMethod struct {
	id        string // "access_classes[i].methods[j] <name>"
	arg       config.DataArg
	direction string // read, write, readwrite or none
}

type accessClass struct {
	id       string // "access_classes[i] <class>"
	lang     string
	qual     string
	kind     string
	database string
	inner    map[string]string // attribute -> qualified access class
	methods  map[string]*accessMethod
	getters  []getter
}

type catalog struct {
	id   string // "catalogs[i] <class>"
	lang string
	qual string
	kind string
}

type kindInfo struct {
	sdk       map[string]string // SDK method -> direction
	getters   []getter
	databases []string // ambiguity candidates, sorted
}

type exclClass struct {
	id   string // "exclude.classes[i] <class>"
	qual string
}

// Compiled is a data declaration compiled into lookup maps. It is read-only
// after Compile and safe to share between goroutines.
type Compiled struct {
	cap      int
	kinds    map[string]*kindInfo
	kindList []string                // sorted kind names
	catalogs map[string]*catalog     // langKey(lang, qual)
	classes  map[string]*accessClass // langKey(lang, qual)
	// byMethod and byGetter index access classes by method or getter name
	// per language, for receivers no rule binds (research R7 step 4).
	byMethod     map[string][]*accessClass // langKey(lang, method)
	byCallGetter map[string][]*accessClass // langKey(lang, call getter)
	bySubscript  map[string][]*accessClass // langKey(lang, subscript getter)
	exclClasses  []exclClass
	exclModules  []string
	exclPaths    []string
}

func langKey(lang, name string) string { return lang + "\x00" + name }

// Compile validates the parts Recognise depends on (path globs) and builds
// the lookup maps. ambiguityCap is resolution.ambiguity_cap: an ambiguous
// access with more candidate databases than that is recorded once under the
// unknown database (""); a value <= 0 means the default.
func Compile(d *config.DataDeclaration, ambiguityCap int) (*Compiled, error) {
	if d == nil {
		return nil, errors.New("compile data declaration: no declaration")
	}
	if ambiguityCap <= 0 {
		ambiguityCap = config.DefaultAmbiguityCap
	}
	c := &Compiled{
		cap:          ambiguityCap,
		kinds:        map[string]*kindInfo{},
		catalogs:     map[string]*catalog{},
		classes:      map[string]*accessClass{},
		byMethod:     map[string][]*accessClass{},
		byCallGetter: map[string][]*accessClass{},
		bySubscript:  map[string][]*accessClass{},
		exclModules:  slices.Clone(d.Exclude.Modules),
	}
	for i, p := range d.Exclude.Paths {
		if !doublestar.ValidatePattern(p) {
			return nil, fmt.Errorf("compile data declaration: exclude.paths[%d]: invalid glob %q", i, p)
		}
		c.exclPaths = append(c.exclPaths, p)
	}
	for i, q := range d.Exclude.Classes {
		c.exclClasses = append(c.exclClasses, exclClass{id: fmt.Sprintf("exclude.classes[%d] %s", i, q), qual: q})
	}

	kind := func(k string) *kindInfo {
		if ki, ok := c.kinds[k]; ok {
			return ki
		}
		ki := &kindInfo{sdk: maps.Clone(builtinSDK[k]), getters: slices.Clone(builtinGetters[k])}
		if ki.sdk == nil {
			ki.sdk = map[string]string{}
		}
		c.kinds[k] = ki
		return ki
	}
	kind(config.BuiltinDataKindCosmos)

	declaredDBs := map[string][]string{}
	for _, s := range d.Stores {
		ki := kind(s.Kind)
		for _, n := range s.SDKMethods.Ignore {
			delete(ki.sdk, n)
		}
		for n, dir := range directions(s.SDKMethods.Read, s.SDKMethods.Write) {
			ki.sdk[n] = dir
		}
		for _, g := range s.ContainerGetters {
			ki.getters = append(ki.getters, getter{call: g.Call, subscript: g.Subscript, arg: g.Arg})
		}
		declaredDBs[s.Kind] = append(declaredDBs[s.Kind], s.Databases...)
	}

	for i, ct := range d.Catalogs {
		kind(ct.Kind)
		c.catalogs[langKey(ct.Language, ct.Class)] = &catalog{
			id: fmt.Sprintf("catalogs[%d] %s", i, ct.Class), lang: ct.Language, qual: ct.Class, kind: ct.Kind,
		}
	}

	classDBs := map[string][]string{}
	for i, a := range d.AccessClasses {
		kind(a.Kind)
		ac := &accessClass{
			id: fmt.Sprintf("access_classes[%d] %s", i, a.Class), lang: a.Language, qual: a.Class,
			kind: a.Kind, database: a.Database, inner: a.Inner, methods: map[string]*accessMethod{},
		}
		for j, m := range a.Methods {
			ac.methods[m.Name] = &accessMethod{
				id: fmt.Sprintf("access_classes[%d].methods[%d] %s", i, j, m.Name), arg: m.ContainerArg, direction: m.Direction,
			}
		}
		for _, g := range a.ContainerGetters {
			ac.getters = append(ac.getters, getter{call: g.Call, subscript: g.Subscript, arg: g.Arg})
		}
		c.classes[langKey(a.Language, a.Class)] = ac
		classDBs[a.Kind] = append(classDBs[a.Kind], a.Database)
	}
	for _, ac := range c.sortedClasses() {
		for _, name := range slices.Sorted(maps.Keys(ac.methods)) {
			k := langKey(ac.lang, name)
			c.byMethod[k] = append(c.byMethod[k], ac)
		}
		for _, g := range ac.getters {
			if g.call != "" {
				c.byCallGetter[langKey(ac.lang, g.call)] = append(c.byCallGetter[langKey(ac.lang, g.call)], ac)
			} else {
				c.bySubscript[langKey(ac.lang, g.subscript)] = append(c.bySubscript[langKey(ac.lang, g.subscript)], ac)
			}
		}
	}

	for k, ki := range c.kinds {
		dbs := declaredDBs[k]
		if len(dbs) == 0 {
			dbs = classDBs[k]
		}
		ki.databases = uniqueSorted(dbs)
		c.kindList = append(c.kindList, k)
	}
	sort.Strings(c.kindList)
	return c, nil
}

// sortedClasses returns the access classes in declaration-id order.
func (c *Compiled) sortedClasses() []*accessClass {
	out := slices.Collect(maps.Values(c.classes))
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out
}

func uniqueSorted(xs []string) []string {
	out := slices.Clone(xs)
	sort.Strings(out)
	return slices.Compact(out)
}
