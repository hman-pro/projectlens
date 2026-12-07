package httpeval

import (
	"bytes"
	"context"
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

var (
	keepKey   = regexp.MustCompile(`(?i)url|host|endpoint|base|address`)
	secretKey = regexp.MustCompile(`(?i)secret|password|passwd|token|key|credential`)
	skipDirs  = map[string]bool{"vendor": true, "node_modules": true, "bin": true, "obj": true}
)

// ReadConfig returns the URL-like string values of the git-tracked
// configuration files under root (appsettings*.json, *.yaml, *.yml, *.toml),
// and the number of string values dropped because their key path looks like a
// secret. It never reads .env files or untracked files, and a root that is not
// a git work tree yields no values and no error. Values are not URL-stripped;
// the Redactor does that.
func ReadConfig(ctx context.Context, member, root string) ([]ConfigValue, int, error) {
	cmd := gitenv.Command(ctx, root, "ls-files", "-z")
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, 0, fmt.Errorf("httpeval: list tracked files in %s: %w", root, ctx.Err())
		}
		return nil, 0, nil // not a git work tree (or git unusable): no configuration
	}
	var vals []ConfigValue
	dropped := 0
	for _, rel := range strings.Split(string(out), "\x00") {
		if !isConfigFile(rel) {
			continue
		}
		fi, err := os.Stat(filepath.Join(root, rel))
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxConfigBytes {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			continue
		}
		var leaves []leaf
		if strings.EqualFold(path.Ext(rel), ".toml") {
			leaves = tomlLeaves(data)
		} else {
			leaves = yamlLeaves(data) // JSON is YAML
		}
		for _, l := range leaves {
			switch {
			case secretKey.MatchString(l.key):
				dropped++
			case keepKey.MatchString(l.key):
				vals = append(vals, ConfigValue{Member: member, File: rel, Line: l.line, Key: l.key, Value: l.value})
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
