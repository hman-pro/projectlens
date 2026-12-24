package efcore

import (
	"slices"
	"strings"
	"unicode"

	"github.com/hman-pro/projectlens/internal/syntax"
)

// entity is a class a context may map: a type of the member, or a name only
// when the member has no class for it.
type entity struct {
	name string // qualified, without type arguments
	typ  *typ
}

// dbContext is one context class of the member.
type dbContext struct {
	typ      *typ
	in       instance
	identity bool // it derives from one of ASP.NET Core Identity's contexts
	roles    bool // and that one has the role entities
	sets     []*set
	maps     map[*entity]*mapping
	order    []*entity // maps' keys, in the order found
	snapshot bool      // a snapshot names its tables
}

// set is a DbSet a context offers under a name.
type set struct {
	name string
	of   tref
}

// identitySets are the sets of Identity's contexts: the type that a context
// names in the position of its type arguments, and its default table. The
// first four belong to IdentityUserContext too.
var identitySets = []struct {
	set, entity, table string
	arg                int // position among IdentityDbContext's eight arguments
	userArg            int // among IdentityUserContext's five
}{
	{"Users", "IdentityUser", "AspNetUsers", 0, 0},
	{"UserClaims", "IdentityUserClaim", "AspNetUserClaims", 3, 2},
	{"UserLogins", "IdentityUserLogin", "AspNetUserLogins", 5, 3},
	{"UserTokens", "IdentityUserToken", "AspNetUserTokens", 7, 4},
	{"Roles", "IdentityRole", "AspNetRoles", 1, -1},
	{"UserRoles", "IdentityUserRole", "AspNetUserRoles", 4, -1},
	{"RoleClaims", "IdentityRoleClaim", "AspNetRoleClaims", 6, -1},
}

const identityNamespace = "Microsoft.AspNetCore.Identity."

// contextBase reports whether a base the member does not define is an EF Core
// context: DbContext, or a library's class named like one. EF6 has a
// DbContext too, in System.Data.Entity.
func (c *code) contextBase(b flatBase) bool {
	if len(b.typs) > 0 || strings.HasPrefix(b.name, "System.Data.Entity") {
		return false
	}
	name := b.name[strings.LastIndexAny(b.name, ".:")+1:]
	if name != "IdentityUserContext" && !strings.HasSuffix(name, "DbContext") {
		return false
	}
	if r := []rune(name); len(r) > 1 && r[0] == 'I' && unicode.IsUpper(r[1]) {
		return false // an interface
	}
	ef6 := func(u using) bool { return u.target == "System.Data.Entity" }
	return !slices.ContainsFunc(b.f.usings, ef6) && !slices.ContainsFunc(c.globals[b.f.project], ef6)
}

// findContexts lists the member's contexts, by the flat facts alone.
func (c *code) findContexts() []*typ {
	is := map[*typ]bool{}
	var context func(*typ, int) bool
	context = func(t *typ, depth int) bool {
		if v, ok := is[t]; ok || depth > 16 {
			return v
		}
		is[t] = false
		for _, b := range c.flatBases(t) {
			if c.contextBase(b) || slices.ContainsFunc(b.typs, func(o *typ) bool { return context(o, depth+1) }) {
				is[t] = true
				break
			}
		}
		return is[t]
	}
	var out []*typ
	for _, t := range c.types {
		if t.kind == "class" && context(t, 0) {
			out = append(out, t)
		}
	}
	return out
}

// newContext reads the sets a context declares or inherits.
func (c *code) newContext(t *typ) *dbContext {
	x := &dbContext{typ: t, in: c.instance(t), maps: map[*entity]*mapping{}}
	c.ancestry(x.in, func(in instance, b tref) bool {
		if in.typ == nil {
			x.addIdentity(b)
			return true
		}
		x.addSets(c, in)
		return true
	})
	return x
}

func (x *dbContext) addSets(c *code, in instance) {
	for _, d := range in.typ.decls {
		if d.node.Child("body") == nil {
			continue
		}
		eachMember(d.node.Child("body"), func(n *syntax.Node) {
			if n.Kind != "property_declaration" {
				return
			}
			name := n.Child("name").Str()
			for _, m := range in.typ.members[name] {
				if m.node != n || x.set(name) != nil {
					continue
				}
				if r := c.ref(m.typeNode, c.memberScope(m, in)); r.isSet() {
					x.sets = append(x.sets, &set{name: name, of: r.args[0]})
				}
			}
		})
	}
}

func (x *dbContext) set(name string) *set {
	for _, s := range x.sets {
		if s.name == name {
			return s
		}
	}
	return nil
}

func (x *dbContext) addIdentity(b tref) {
	dbc := b.name == "IdentityDbContext" || b.name == "ApiAuthorizationDbContext"
	if !dbc && b.name != "IdentityUserContext" {
		return
	}
	x.identity, x.roles = true, dbc
	for _, s := range identitySets {
		arg := s.arg
		if !dbc {
			arg = s.userArg
		}
		if arg < 0 || x.set(s.set) != nil {
			continue
		}
		of := tref{name: s.entity, full: identityNamespace + s.entity}
		if arg < len(b.args) {
			of = b.args[arg]
			of.viaParam = false
		}
		x.sets = append(x.sets, &set{name: s.set, of: of})
	}
}

func (r tref) isSet() bool { return r.name == "DbSet" && len(r.typs) == 0 && len(r.args) == 1 }

// isAnyContext reports the DbContext class itself.
func (r tref) isAnyContext() bool { return r.name == "DbContext" && len(r.typs) == 0 }

func (t *typ) abstract() bool {
	return slices.ContainsFunc(t.decls, func(d decl) bool { return d.node.HasModifier("abstract") })
}

// eachMember calls f for every declaration of a type body, those under #if
// included.
func eachMember(body *syntax.Node, f func(*syntax.Node)) {
	if body == nil {
		return
	}
	for _, ch := range body.Children {
		if strings.HasPrefix(ch.Kind, "preproc_") {
			eachMember(ch, f)
			continue
		}
		f(ch)
	}
}
