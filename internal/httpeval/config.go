package httpeval

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
	"gopkg.in/yaml.v3"

	"github.com/hman-pro/projectlens/internal/gitenv"
)

const maxConfigBytes = 1 << 20

// ErrNotWorkTree is returned by ReadConfig when the path is not a git work tree.
var ErrNotWorkTree = errors.New("httpeval: not a git work tree")

var (
	// keepKey names whole last key segments and their _x/-x suffixes (api_base);
	// keepCamel catches OrdersUrl, CatalogHost, ApiBase.
	keepKey         = regexp.MustCompile(`(?i)^(urls?|uris?|hosts?|hostnames?|endpoints?|bases?|baseurl|base_url|baseaddress|base_address|addresses|address|server)$|(^|[_-])(url|uri|host|endpoint|address|base)s?$`)
	keepCamel       = regexp.MustCompile(`[a-z0-9](Url|Uri|Host|Endpoint|Address|Base)s?$`)
	credentialValue = regexp.MustCompile(`(?i)(password|passwd|pwd|pass|pw|credential|secret|secret_access_key|access_key|accesskey|accountkey|sharedaccesskey|sharedaccesssignature|apikey|api_key|token|sig|signature|auth|authorization|key)\s*=`)
	secretKey       = regexp.MustCompile(`(?i)secret|password|passwd|token|key|credential`)
	skipDirs        = map[string]bool{"vendor": true, "node_modules": true, "bin": true, "obj": true}
)

// ReadConfig returns the URL-like string values of the git-tracked
// configuration files under root (appsettings*.json, *.yaml, *.yml, *.toml),
// and the number of string values dropped because their key path looks like a
// secret, the value carries a credential marker, or it holds an ambiguous '@'
// (ambiguousAt). It never reads .env files,
// untracked files or symlinks (also through parent directories). Every kept
// value is redacted with red (URL userinfo, query and fragment, token-like
// strings, all before the 8192-byte cap; a nil red gets a fresh Redactor), so
// the caller's counts accumulate. A root that is
// not a git work tree returns ErrNotWorkTree; any other git failure is wrapped.
func ReadConfig(ctx context.Context, member, root string, red *Redactor) ([]ConfigValue, int, error) {
	if err := checkWorkTree(ctx, root); err != nil {
		return nil, 0, err
	}
	cmd := gitenv.Command(ctx, root, "ls-files", "-z")
	out, err := cmd.Output()
	if err != nil {
		return nil, 0, fmt.Errorf("httpeval: list tracked files in %s: %w", root, err)
	}
	if red == nil {
		red = NewRedactor()
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, 0, fmt.Errorf("httpeval: resolve %s: %w", root, err)
	}
	var vals []ConfigValue
	dropped := 0
	for _, rel := range strings.Split(string(out), "\x00") {
		if !isConfigFile(rel) {
			continue
		}
		full := filepath.Join(root, filepath.FromSlash(rel))
		if !underRoot(realRoot, full) {
			continue
		}
		fi, err := os.Lstat(full) // never follow a tracked symlink
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxConfigBytes {
			continue
		}
		data, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		var leaves []leaf
		if strings.EqualFold(path.Ext(rel), ".toml") {
			leaves = tomlLeaves(data)
		} else {
			if strings.EqualFold(path.Ext(rel), ".json") {
				data = stripJSONComments(data)
			}
			leaves = yamlLeaves(data) // JSON is YAML
		}
		for _, l := range leaves {
			switch {
			case secretKey.MatchString(l.key), keptKey(l.key) && (credentialShaped(l.value) || ambiguousAt(l.value)):
				dropped++
			case keptKey(l.key):
				vals = append(vals, ConfigValue{Member: member, File: rel, Line: l.line, Key: l.key, Value: red.configValue(l.value)})
			}
		}
	}
	sort.SliceStable(vals, func(i, j int) bool {
		a, b := vals[i], vals[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Key < b.Key
	})
	return vals, dropped, nil
}

type leaf struct {
	key, value string
	line       int
}

func isConfigFile(rel string) bool {
	if rel == "" {
		return false
	}
	parts := strings.Split(rel, "/")
	for _, p := range parts[:len(parts)-1] {
		if strings.HasPrefix(p, ".") || skipDirs[p] {
			return false
		}
	}
	base := parts[len(parts)-1]
	if strings.HasPrefix(base, ".") { // hidden, including .env*
		return false
	}
	lower := strings.ToLower(base)
	switch {
	case strings.HasPrefix(lower, "appsettings") && strings.HasSuffix(lower, ".json"):
		return true
	}
	switch path.Ext(lower) {
	case ".yaml", ".yml", ".toml":
		return true
	}
	return false
}

func yamlLeaves(data []byte) []leaf {
	var out []leaf
	dec := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var n yaml.Node
		if err := dec.Decode(&n); err != nil {
			return out // io.EOF, or a syntax error: keep what parsed
		}
		walkYAML(&n, "", &out)
	}
}

func walkYAML(n *yaml.Node, key string, out *[]leaf) {
	switch n.Kind {
	case yaml.DocumentNode:
		for _, c := range n.Content {
			walkYAML(c, key, out)
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i].Value
			if k == "<<" {
				continue
			}
			walkYAML(n.Content[i+1], joinKey(key, k), out)
		}
	case yaml.SequenceNode:
		for i, c := range n.Content {
			walkYAML(c, key+"["+strconv.Itoa(i)+"]", out)
		}
	case yaml.ScalarNode:
		if n.Tag == "!!str" && key != "" {
			*out = append(*out, leaf{key: key, value: n.Value, line: n.Line})
		}
	}
}

func joinKey(prefix, k string) string {
	if prefix == "" {
		return k
	}
	return prefix + "." + k
}

func tomlLeaves(data []byte) []leaf {
	var doc map[string]any
	if err := toml.Unmarshal(data, &doc); err != nil {
		return nil
	}
	var out []leaf
	text := string(data)
	var walk func(v any, key, last string)
	walk = func(v any, key, last string) {
		switch t := v.(type) {
		case map[string]any:
			names := make([]string, 0, len(t))
			for k := range t {
				names = append(names, k)
			}
			sort.Strings(names)
			for _, k := range names {
				walk(t[k], joinKey(key, k), k)
			}
		case []any:
			for i, e := range t {
				walk(e, key+"["+strconv.Itoa(i)+"]", last)
			}
		case []map[string]any:
			for i, e := range t {
				walk(e, key+"["+strconv.Itoa(i)+"]", last)
			}
		case string:
			out = append(out, leaf{key: key, value: t, line: tomlLine(text, last, t)})
		}
	}
	walk(doc, "", "")
	return out
}

// tomlLine finds the 1-based line of value: the first occurrence of the value
// text after the first occurrence of the last key segment, else the first
// occurrence anywhere, else 0.
func tomlLine(text, lastKey, value string) int {
	from := 0
	if lastKey != "" {
		if i := strings.Index(text, lastKey); i >= 0 {
			from = i
		}
	}
	i := strings.Index(text[from:], value)
	if i < 0 {
		if i = strings.Index(text, value); i < 0 {
			return 0
		}
		from = 0
	}
	return strings.Count(text[:from+i], "\n") + 1
}

// keptKey reports whether the key path's last segment names a URL-like value
// (url, uri, host, endpoint, address, server, base and their suffixed forms).
// DataBase is a camel-case Base that names a database, not a URL base.
func keptKey(key string) bool {
	last := key
	if i := strings.LastIndexByte(last, '.'); i >= 0 {
		last = last[i+1:]
	}
	for strings.HasSuffix(last, "]") {
		i := strings.LastIndexByte(last, '[')
		if i < 0 {
			break
		}
		last = last[:i]
	}
	if strings.EqualFold(last, "database") || strings.EqualFold(last, "databases") {
		return false
	}
	return keepKey.MatchString(last) || keepCamel.MatchString(last)
}

func checkWorkTree(ctx context.Context, root string) error {
	cmd := gitenv.Command(ctx, root, "rev-parse", "--is-inside-work-tree")
	cmd.Env = append(cmd.Env, "LC_ALL=C", "LANGUAGE=C") // the "not a git repository" check reads English
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err == nil {
		if strings.TrimSpace(string(out)) == "true" {
			return nil
		}
		return ErrNotWorkTree
	}
	if strings.Contains(stderr.String(), "not a git repository") {
		return ErrNotWorkTree
	}
	return fmt.Errorf("httpeval: check git work tree %s: %w: %s", root, err, strings.TrimSpace(stderr.String()))
}

// stripJSONComments removes // line comments and /* */ blocks outside strings
// (appsettings.json commonly carries them); newlines are kept so line numbers hold.
func stripJSONComments(b []byte) []byte {
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); i++ {
		c := b[i]
		switch {
		case c == '"':
			out = append(out, c)
			for i++; i < len(b); i++ {
				out = append(out, b[i])
				if b[i] == '\\' && i+1 < len(b) {
					i++
					out = append(out, b[i])
				} else if b[i] == '"' {
					break
				}
			}
		case c == '/' && i+1 < len(b) && b[i+1] == '/':
			for i < len(b) && b[i] != '\n' {
				i++
			}
			if i < len(b) {
				out = append(out, '\n')
			}
		case c == '/' && i+1 < len(b) && b[i+1] == '*':
			for i += 2; i < len(b) && !(b[i] == '*' && i+1 < len(b) && b[i+1] == '/'); i++ {
				if b[i] == '\n' {
					out = append(out, '\n')
				}
			}
			i++
		default:
			out = append(out, c)
		}
	}
	return out
}

// underRoot reports whether full, with every symlink (also in parent
// directories) resolved, lies inside the already resolved root.
func underRoot(realRoot, full string) bool {
	real, err := filepath.EvalSymlinks(full)
	if err != nil {
		return false
	}
	r, err := filepath.Rel(realRoot, real)
	return err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))
}

// credentialShaped reports whether a value carries a credential keyword once
// only the query/fragment tail that URL stripping removes is set aside.
// Userinfo is not removed for the check: dropUserinfo cuts up to the last '@',
// which would cut a password containing '@' in the middle and keep its tail.
// The cut tail is always a suffix of raw, so whatever is kept lies inside the
// checked text.
func credentialShaped(raw string) bool {
	u, _ := dropUserinfo(raw)
	tail := ""
	if q := strings.IndexAny(u, "?#"); q >= 0 {
		tail = u[q:]
	}
	return credentialValue.MatchString(raw[:len(raw)-len(tail)])
}
