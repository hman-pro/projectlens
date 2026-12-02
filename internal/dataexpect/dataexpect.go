// Package dataexpect parses the `expect:` comments of the data fixture
// (testdata/data-workspace, specs 003 and 004), so the recogniser, lens-mcp
// and smoke tests read one grammar the same way. The grammar is documented
// in the fixture's index.yaml. Tests only; no production code imports it.
package dataexpect

import (
	"bufio"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Comment is one `expect:` comment: the line it sits on and its entries
// (none when it says `expect: none`).
type Comment struct {
	Repo, File string // member slug; slash-separated path inside the member
	Line       int
	None       bool
	Entries    [][]string // each `;`-separated entry's tokens
}

// Member parses every `# expect:` / `// expect:` comment of one member's
// .py and .cs files under root/repo, ordered by file and line.
func Member(root, repo string) ([]Comment, error) {
	dir := filepath.Join(root, repo)
	var out []Comment
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || (filepath.Ext(p) != ".py" && filepath.Ext(p) != ".cs") {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		for line := 1; sc.Scan(); line++ {
			text := sc.Text()
			i := strings.Index(text, "expect: ")
			if i < 0 || !(strings.Contains(text[:i], "# ") || strings.Contains(text[:i], "// ")) {
				continue
			}
			c := Comment{Repo: repo, File: filepath.ToSlash(rel), Line: line}
			spec := strings.TrimSpace(text[i+len("expect: "):])
			if spec == "none" {
				c.None = true
			} else {
				for _, e := range strings.Split(spec, ";") {
					c.Entries = append(c.Entries, strings.Fields(e))
				}
			}
			out = append(out, c)
		}
		return sc.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("dataexpect: %s: %w", repo, err)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].File != out[j].File {
			return out[i].File < out[j].File
		}
		return out[i].Line < out[j].Line
	})
	return out, nil
}

// Members parses several members, in the order given.
func Members(root string, repos []string) ([]Comment, error) {
	var out []Comment
	for _, r := range repos {
		cs, err := Member(root, r)
		if err != nil {
			return nil, err
		}
		out = append(out, cs...)
	}
	return out, nil
}

// IsLink reports whether an entry is spec 004's: a line linked across
// projects (`repo=`) or an unresolved call. Spec 003 never records these.
func IsLink(fields []string) bool {
	if len(fields) > 0 && fields[0] == "unresolved" {
		return true
	}
	for _, f := range fields {
		if strings.HasPrefix(f, "repo=") {
			return true
		}
	}
	return false
}

// Container is one container: its database ("" when unknown) and name.
type Container struct{ Database, Name string }

// Link is a `repo=` entry: a consumer line reaching a container through a
// helper in another project.
type Link struct {
	Direction string // read | write | both (readwrite)
	Container Container
	ViaRepo   string
	Via       string
	Calls     string
	Hops      int
}

// Unresolved is an `unresolved <n> [containers=...]` entry.
type Unresolved struct {
	Candidates int
	Containers []Container
}

// ParseLink reads a `repo=` entry:
// `<direction> inferred <database> <container> repo=… via=… [calls=…] hops=<n>`.
func ParseLink(fields []string) (Link, error) {
	if len(fields) < 6 || fields[1] != "inferred" {
		return Link{}, fmt.Errorf("dataexpect: link entry %q: want <direction> inferred <database> <container> repo= via= [calls=] hops=", strings.Join(fields, " "))
	}
	l := Link{Direction: fields[0], Container: container(fields[2], fields[3])}
	if l.Direction == "readwrite" {
		l.Direction = "both"
	}
	for _, f := range fields[4:] {
		k, v, ok := strings.Cut(f, "=")
		if !ok {
			return Link{}, fmt.Errorf("dataexpect: link entry %q: token %q", strings.Join(fields, " "), f)
		}
		switch k {
		case "repo":
			l.ViaRepo = v
		case "via":
			l.Via = v
		case "calls":
			l.Calls = v
		case "hops":
			n, err := strconv.Atoi(v)
			if err != nil {
				return Link{}, fmt.Errorf("dataexpect: link entry %q: hops: %w", strings.Join(fields, " "), err)
			}
			l.Hops = n
		default:
			return Link{}, fmt.Errorf("dataexpect: link entry %q: unknown key %q", strings.Join(fields, " "), k)
		}
	}
	if l.ViaRepo == "" || l.Via == "" || l.Hops == 0 {
		return Link{}, fmt.Errorf("dataexpect: link entry %q lacks repo, via or hops", strings.Join(fields, " "))
	}
	return l, nil
}

// ParseUnresolved reads an `unresolved <n> [containers=<db>/<name>,...]` entry.
func ParseUnresolved(fields []string) (Unresolved, error) {
	if len(fields) < 2 || len(fields) > 3 || fields[0] != "unresolved" {
		return Unresolved{}, fmt.Errorf("dataexpect: unresolved entry %q", strings.Join(fields, " "))
	}
	n, err := strconv.Atoi(fields[1])
	if err != nil {
		return Unresolved{}, fmt.Errorf("dataexpect: unresolved entry %q: %w", strings.Join(fields, " "), err)
	}
	u := Unresolved{Candidates: n}
	if len(fields) == 3 {
		list, ok := strings.CutPrefix(fields[2], "containers=")
		if !ok {
			return Unresolved{}, fmt.Errorf("dataexpect: unresolved entry %q: want containers=", strings.Join(fields, " "))
		}
		for _, c := range strings.Split(list, ",") {
			db, name, ok := strings.Cut(c, "/")
			if !ok {
				return Unresolved{}, fmt.Errorf("dataexpect: unresolved entry %q: container %q", strings.Join(fields, " "), c)
			}
			u.Containers = append(u.Containers, container(db, name))
		}
	}
	return u, nil
}

func container(database, name string) Container {
	if database == "-" {
		database = ""
	}
	return Container{Database: database, Name: name}
}

// Access is a spec 003 entry: `<direction> <class> <database> <container>`.
type Access struct {
	Repo, File string
	Line       int
	Direction  string // read | write | both (readwrite) | reference
	Class      string
	Container  Container
}

// Accesses returns the spec 003 entries of the comments (spec 004 entries
// are skipped).
func Accesses(comments []Comment) ([]Access, error) {
	var out []Access
	for _, c := range comments {
		for _, f := range c.Entries {
			if IsLink(f) {
				continue
			}
			if len(f) != 4 {
				return nil, fmt.Errorf("dataexpect: %s/%s:%d: entry %q does not have 4 tokens", c.Repo, c.File, c.Line, strings.Join(f, " "))
			}
			dir := f[0]
			if dir == "readwrite" {
				dir = "both"
			}
			out = append(out, Access{Repo: c.Repo, File: c.File, Line: c.Line, Direction: dir, Class: f[1], Container: container(f[2], f[3])})
		}
	}
	return out, nil
}

// Row renders one answered or expected access as a comparable string.
func Row(repo, file string, line int, direction, class string, candidates []string) string {
	s := fmt.Sprintf("%s %s:%d %s %s", repo, file, line, direction, class)
	if len(candidates) > 0 {
		s += " candidates=" + strings.Join(candidates, ",")
	}
	return s
}

// Rows groups the accesses' rows by container, sorted. An ambiguous
// entry's candidates are the known databases its comment names for that
// container.
func Rows(accesses []Access) map[Container][]string {
	out := map[Container][]string{}
	for _, a := range accesses {
		var candidates []string
		if a.Class == "ambiguous" {
			for _, o := range accesses {
				if o.Repo == a.Repo && o.File == a.File && o.Line == a.Line && o.Container.Name == a.Container.Name &&
					o.Container.Database != "" && !slices.Contains(candidates, o.Container.Database) {
					candidates = append(candidates, o.Container.Database)
				}
			}
			sort.Strings(candidates)
		}
		out[a.Container] = append(out[a.Container], Row(a.Repo, a.File, a.Line, a.Direction, a.Class, candidates))
	}
	for k := range out {
		sort.Strings(out[k])
	}
	return out
}
