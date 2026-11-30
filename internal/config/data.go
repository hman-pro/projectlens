package config

import (
	"fmt"
	"regexp"
	"sort"

	"gopkg.in/yaml.v3"
)

// BuiltinDataKindCosmos is the only store kind with built-in SDK defaults.
const BuiltinDataKindCosmos = "cosmos"

var dataKindRE = regexp.MustCompile(`^[a-z0-9_]+$`)

// DataDeclaration is the `datastore.data` subtree of the workspace config
// (specs/003-shared-data-containers/contracts/config.md). config.Load decodes
// it leniently and never fails because of its content; Validate is strict.
type DataDeclaration struct {
	Stores        []DataStore       `yaml:"stores"`
	Catalogs      []DataCatalog     `yaml:"catalogs"`
	AccessClasses []DataAccessClass `yaml:"access_classes"`
	Exclude       DataExclude       `yaml:"exclude"`

	node      *yaml.Node // raw subtree, for the strict key check in Validate
	decodeErr error      // lenient decode failure, reported by Validate
}

// DataStore declares per-kind store settings.
type DataStore struct {
	Kind             string         `yaml:"kind"`
	Databases        []string       `yaml:"databases"`
	SDKMethods       DataSDKMethods `yaml:"sdk_methods"`
	ContainerGetters []DataGetter   `yaml:"container_getters"`
}

// DataSDKMethods lists SDK method names by direction.
type DataSDKMethods struct {
	Read   []string `yaml:"read"`
	Write  []string `yaml:"write"`
	Ignore []string `yaml:"ignore"`
}

// DataCatalog names a class holding container-name constants.
type DataCatalog struct {
	Language string `yaml:"language"`
	Class    string `yaml:"class"`
	Kind     string `yaml:"kind"`
}

// DataAccessClass names a class whose instances reach one database.
type DataAccessClass struct {
	Language         string            `yaml:"language"`
	Class            string            `yaml:"class"`
	Kind             string            `yaml:"kind"`
	Database         string            `yaml:"database"`
	Inner            map[string]string `yaml:"inner"`
	Methods          []DataMethod      `yaml:"methods"`
	ContainerGetters []DataGetter      `yaml:"container_getters"`
}

// DataMethod declares which argument of a method names the container.
type DataMethod struct {
	Name         string  `yaml:"name"`
	ContainerArg DataArg `yaml:"container_arg"`
	Direction    string  `yaml:"direction"`
}

// DataArg is a container argument: a position, or a keyword when Key != "".
// A value that is neither an int >= 0 nor a non-empty string decodes to
// Pos = -1 with an empty Key, which Validate rejects.
type DataArg struct {
	Pos int
	Key string
}

// UnmarshalYAML never fails; invalid values are reported by Validate.
func (a *DataArg) UnmarshalYAML(node *yaml.Node) error {
	*a = DataArg{Pos: -1}
	if node.Kind != yaml.ScalarNode {
		return nil
	}
	switch node.ShortTag() {
	case "!!int":
		var n int
		if node.Decode(&n) == nil && n >= 0 {
			a.Pos = n
		}
	case "!!str":
		if node.Value != "" {
			a.Pos, a.Key = 0, node.Value
		}
	}
	return nil
}

// DataGetter is a way to obtain a container: exactly one of Call or Subscript.
type DataGetter struct {
	Call      string `yaml:"call"`
	Subscript string `yaml:"subscript"`
	Arg       int    `yaml:"arg"`
}

// DataExclude lists code that contributes no data access.
type DataExclude struct {
	Classes []string `yaml:"classes"`
	Modules []string `yaml:"modules"`
	Paths   []string `yaml:"paths"`
}

// UnmarshalYAML decodes leniently: a malformed subtree is remembered and
// reported by Validate, so config.Load keeps working.
func (d *DataDeclaration) UnmarshalYAML(node *yaml.Node) error {
	type plain DataDeclaration
	var p plain
	err := node.Decode(&p)
	*d = DataDeclaration(p)
	d.node = node
	d.decodeErr = err
	return nil
}

// strict key sets per mapping, by path shape.
var (
	keysData    = []string{"stores", "catalogs", "access_classes", "exclude"}
	keysStore   = []string{"kind", "databases", "sdk_methods", "container_getters"}
	keysSDK     = []string{"read", "write", "ignore"}
	keysCatalog = []string{"language", "class", "kind"}
	keysAccess  = []string{"language", "class", "kind", "database", "inner", "methods", "container_getters"}
	keysMethod  = []string{"name", "container_arg", "direction"}
	keysGetter  = []string{"call", "subscript", "arg"}
	keysExclude = []string{"classes", "modules", "paths"}
	validLangs  = map[string]bool{"python": true, "csharp": true}
	validDirs   = map[string]bool{"read": true, "write": true, "readwrite": true, "none": true}
)

func mapping(n *yaml.Node) *yaml.Node {
	for n != nil && n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	if n != nil && n.Kind == yaml.MappingNode {
		return n
	}
	return nil
}

func mapValue(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func checkKeys(n *yaml.Node, path string, allowed []string) error {
	m := mapping(n)
	if m == nil {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		k := m.Content[i].Value
		ok := false
		for _, a := range allowed {
			if a == k {
				ok = true
			}
		}
		if !ok {
			return fmt.Errorf("%s: unknown key %q", path, k)
		}
	}
	return nil
}

func checkList(parent *yaml.Node, key, path string, allowed []string, each func(item *yaml.Node, p string) error) error {
	m := mapping(parent)
	if m == nil {
		return nil
	}
	v := mapValue(m, key)
	if v == nil || v.Kind != yaml.SequenceNode {
		return nil
	}
	for i, item := range v.Content {
		p := fmt.Sprintf("%s.%s[%d]", path, key, i)
		if err := checkKeys(item, p, allowed); err != nil {
			return err
		}
		if each != nil {
			if err := each(item, p); err != nil {
				return err
			}
		}
	}
	return nil
}

// walkKeys rejects unknown keys anywhere in the subtree.
func (d *DataDeclaration) walkKeys() error {
	const root = "datastore.data"
	if err := checkKeys(d.node, root, keysData); err != nil {
		return err
	}
	getters := func(item *yaml.Node, p string) error {
		return checkList(item, "container_getters", p, keysGetter, nil)
	}
	if err := checkList(d.node, "stores", root, keysStore, func(item *yaml.Node, p string) error {
		if m := mapping(item); m != nil {
			if err := checkKeys(mapValue(m, "sdk_methods"), p+".sdk_methods", keysSDK); err != nil {
				return err
			}
		}
		return getters(item, p)
	}); err != nil {
		return err
	}
	if err := checkList(d.node, "catalogs", root, keysCatalog, nil); err != nil {
		return err
	}
	if err := checkList(d.node, "access_classes", root, keysAccess, func(item *yaml.Node, p string) error {
		if err := checkList(item, "methods", p, keysMethod, func(mi *yaml.Node, mp string) error {
			if m := mapping(mi); m != nil && mapValue(m, "container_arg") == nil {
				return fmt.Errorf("%s.container_arg: required", mp)
			}
			return nil
		}); err != nil {
			return err
		}
		return getters(item, p)
	}); err != nil {
		return err
	}
	if m := mapping(d.node); m != nil {
		return checkKeys(mapValue(m, "exclude"), root+".exclude", keysExclude)
	}
	return nil
}

// Validate applies the strict rules of contracts/config.md § Validation.
// Errors name the path of the offending key.
func (d *DataDeclaration) Validate() error {
	const root = "datastore.data"
	if d.node != nil {
		if err := d.walkKeys(); err != nil {
			return err
		}
	}
	if d.decodeErr != nil {
		return fmt.Errorf("%s: %w", root, d.decodeErr)
	}

	storeKinds := map[string]bool{BuiltinDataKindCosmos: true}
	for i, s := range d.Stores {
		p := fmt.Sprintf("%s.stores[%d]", root, i)
		if err := checkKind(p+".kind", s.Kind); err != nil {
			return err
		}
		storeKinds[s.Kind] = true
		if err := validateGetters(p, s.ContainerGetters); err != nil {
			return err
		}
	}

	seen := map[string]bool{}
	for i, c := range d.Catalogs {
		p := fmt.Sprintf("%s.catalogs[%d]", root, i)
		if err := checkClassHeader(p, c.Language, c.Class, c.Kind); err != nil {
			return err
		}
		if k := c.Language + "/" + c.Class; seen[k] {
			return fmt.Errorf("%s: duplicate catalog class %q", p, c.Class)
		} else {
			seen[k] = true
		}
	}

	declared := map[string]bool{}
	for i, a := range d.AccessClasses {
		p := fmt.Sprintf("%s.access_classes[%d]", root, i)
		if err := checkClassHeader(p, a.Language, a.Class, a.Kind); err != nil {
			return err
		}
		if a.Database == "" {
			return fmt.Errorf("%s.database: required", p)
		}
		if k := a.Language + "/" + a.Class; declared[k] {
			return fmt.Errorf("%s: duplicate access class %q", p, a.Class)
		} else {
			declared[k] = true
		}
		if !storeKinds[a.Kind] && len(a.Methods) == 0 {
			return fmt.Errorf("%s.kind: %q has no store entry or built-in defaults and the class declares no methods", p, a.Kind)
		}
		for j, m := range a.Methods {
			mp := fmt.Sprintf("%s.methods[%d]", p, j)
			if m.Name == "" {
				return fmt.Errorf("%s.name: required", mp)
			}
			if m.ContainerArg.Key == "" && m.ContainerArg.Pos < 0 {
				return fmt.Errorf("%s.container_arg: must be an integer >= 0 or a non-empty string", mp)
			}
			if !validDirs[m.Direction] {
				return fmt.Errorf("%s.direction: %q is not one of read, write, readwrite, none", mp, m.Direction)
			}
		}
		if err := validateGetters(p, a.ContainerGetters); err != nil {
			return err
		}
	}
	for i, a := range d.AccessClasses {
		attrs := make([]string, 0, len(a.Inner))
		for attr := range a.Inner {
			attrs = append(attrs, attr)
		}
		sort.Strings(attrs)
		for _, attr := range attrs {
			if !declared[a.Language+"/"+a.Inner[attr]] {
				return fmt.Errorf("%s.access_classes[%d].inner.%s: %q is not a declared access class", root, i, attr, a.Inner[attr])
			}
		}
	}
	return nil
}

func checkKind(path, kind string) error {
	if kind == "" {
		return fmt.Errorf("%s: required", path)
	}
	if !dataKindRE.MatchString(kind) {
		return fmt.Errorf("%s: %q must match [a-z0-9_]+", path, kind)
	}
	return nil
}

func checkClassHeader(p, lang, class, kind string) error {
	if !validLangs[lang] {
		return fmt.Errorf("%s.language: %q is not python or csharp", p, lang)
	}
	if class == "" {
		return fmt.Errorf("%s.class: required", p)
	}
	return checkKind(p+".kind", kind)
}

func validateGetters(p string, gs []DataGetter) error {
	for i, g := range gs {
		gp := fmt.Sprintf("%s.container_getters[%d]", p, i)
		if (g.Call == "") == (g.Subscript == "") {
			return fmt.Errorf("%s: exactly one of call or subscript is required", gp)
		}
		if g.Arg < 0 {
			return fmt.Errorf("%s.arg: must be >= 0", gp)
		}
	}
	return nil
}

// IDs lists every declaration entry that can match something, in the id
// format the indexer reports as matched_decls: "catalogs[i] <class>",
// "access_classes[i] <class>", "access_classes[i].methods[j] <name>" and
// "exclude.classes[i] <class>". Nil for a nil declaration.
func (d *DataDeclaration) IDs() []string {
	if d == nil {
		return nil
	}
	var ids []string
	for i, c := range d.Catalogs {
		ids = append(ids, fmt.Sprintf("catalogs[%d] %s", i, c.Class))
	}
	for i, a := range d.AccessClasses {
		ids = append(ids, fmt.Sprintf("access_classes[%d] %s", i, a.Class))
		for j, m := range a.Methods {
			ids = append(ids, fmt.Sprintf("access_classes[%d].methods[%d] %s", i, j, m.Name))
		}
	}
	for i, c := range d.Exclude.Classes {
		ids = append(ids, fmt.Sprintf("exclude.classes[%d] %s", i, c))
	}
	return ids
}
