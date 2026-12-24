package dataaccess

import (
	"fmt"
	"path"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/parser"
	"github.com/hman-pro/projectlens/internal/syntax"
	"github.com/hman-pro/projectlens/internal/syntax/python"
)

// src is one inline Python file. A path "svc:shop/models.py" puts the file in
// the project "svc", whose module paths start below it.
type src struct{ path, code string }

func parsePy(t testing.TB, in ...src) []syntax.FileResult {
	t.Helper()
	ex, err := python.New()
	if err != nil {
		t.Fatal(err)
	}
	defer ex.Close()
	var out []syntax.FileResult
	for _, s := range in {
		project, rel, ok := strings.Cut(s.path, ":")
		if !ok {
			project, rel = "", s.path
		}
		module := strings.TrimSuffix(strings.TrimSuffix(rel, ".py"), "/__init__")
		fr, err := ex.Extract(syntax.FileContext{
			RelPath: path.Join(project, rel),
			Project: syntax.Project{Language: "python", Key: project, Root: project},
			Module:  strings.ReplaceAll(module, "/", "."),
		}, []byte(s.code))
		if err != nil {
			t.Fatalf("extract %s: %v", s.path, err)
		}
		out = append(out, fr)
	}
	return out
}

func modelRows(res ORMResult) []string {
	out := []string{}
	for _, m := range res.Models {
		out = append(out, fmt.Sprintf("%s %s %s", m.Model, m.Table, m.NameSource))
	}
	sort.Strings(out)
	return out
}

const importModels = "from django.db import models\n"

func TestDjangoTableNames(t *testing.T) {
	tests := []struct {
		name string
		in   []src
		want []string // "<model> <table> <source>", sorted
	}{
		{"explicit", []src{{"shop/models.py", importModels + `
class Order(models.Model):
    class Meta:
        db_table = "shop_orders"
`}}, []string{"shop.models.Order shop_orders explicit"}},
		{"default", []src{{"billing/models.py", importModels + `
class LineItem(models.Model):
    pass
`}}, []string{"billing.models.LineItem billing_lineitem default"}},
		{"empty and None names are the default", []src{{"billing/models.py", importModels + `
class A(models.Model):
    class Meta:
        db_table = ""
class B(models.Model):
    class Meta:
        db_table = None
`}}, []string{"billing.models.A billing_a default", "billing.models.B billing_b default"}},
		{"other spellings of the base", []src{{"shop/models.py", `
import django.db.models
import django.db.models as m
from django.db.models import Model
from django.db.models.base import Model as Base
from django.contrib.gis.db import models as gis
Alias = Model
class A(django.db.models.Model): pass
class B(m.Model): pass
class C(Model): pass
class D(Base): pass
class E(gis.Model): pass
class F(Alias): pass
class G(Unknown): pass
class H: pass
`}}, []string{"shop.models.A shop_a default", "shop.models.B shop_b default", "shop.models.C shop_c default",
			"shop.models.D shop_d default", "shop.models.E shop_e default", "shop.models.F shop_f default"}},
		{"constants", []src{
			{"shop/names.py", "INVOICES = \"shop_invoices\"\nclass Names:\n    ITEMS = \"shop_items\"\n"},
			{"shop/models.py", importModels + `
from shop import names
from shop.names import INVOICES, Names
ORDERS = "shop_orders"
class Order(models.Model):
    class Meta:
        db_table = ORDERS
class Invoice(models.Model):
    class Meta:
        db_table = INVOICES
class Item(models.Model):
    class Meta:
        db_table = Names.ITEMS
class Far(models.Model):
    class Meta:
        db_table = names.Names.ITEMS
class Own(models.Model):
    class Meta:
        prefix = "shop_own"
        db_table = prefix
`}}, []string{"shop.models.Far shop_items explicit", "shop.models.Invoice shop_invoices explicit",
			"shop.models.Item shop_items explicit", "shop.models.Order shop_orders explicit",
			"shop.models.Own shop_own explicit"}},
		{"unreadable", []src{{"shop/models.py", importModels + `
from django.conf import settings
P = "x"
TWICE = "a"
TWICE = "b"
GROWN = "a"
GROWN += "b"
class A(models.Model):
    class Meta:
        db_table = f"{P}_a"
class B(models.Model):
    class Meta:
        db_table = name("b")
class C(models.Model):
    class Meta:
        db_table = settings.TABLE
class D(models.Model):
    class Meta:
        db_table = TWICE
class E(models.Model):
    class Meta:
        db_table = GROWN
class F(models.Model):
    class Meta:
        if P:
            db_table = "f1"
        else:
            db_table = "f2"
class G(models.Model):
    TABLE = "g"
    class Meta:
        db_table = TABLE
`}}, []string{"shop.models.A  unreadable", "shop.models.B  unreadable", "shop.models.C  unreadable",
			"shop.models.D  unreadable", "shop.models.E  unreadable", "shop.models.F  unreadable",
			"shop.models.G  unreadable"}},
		{"schema quotes", []src{{"shop/models.py", importModels + `
class A(models.Model):
    class Meta:
        db_table = '"sales"."orders"'
class B(models.Model):
    class Meta:
        db_table = "\"sales\".\"items\""
class C(models.Model):
    class Meta:
        db_table = 'sales"."lines'
`}}, []string{"shop.models.A sales.orders explicit", "shop.models.B sales.items explicit",
			"shop.models.C sales.lines explicit"}},
		{"unmanaged", []src{{"shop/models.py", importModels + `
class A(models.Model):
    class Meta:
        managed = False
        db_table = "legacy_a"
`}}, []string{"shop.models.A legacy_a explicit"}},
		{"two models share a table", []src{{"shop/models.py", importModels + `
class A(models.Model):
    class Meta:
        db_table = "t"
class B(models.Model):
    class Meta:
        db_table = "t"
`}}, []string{"shop.models.A t explicit", "shop.models.B t explicit"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := modelRows(RecogniseModels(parsePy(t, tt.in...), 5)); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestDjangoAppLabel(t *testing.T) {
	model := importModels + "class Order(models.Model):\n    pass\n"
	config := func(body string) string {
		return "from django.apps import AppConfig\nclass Config(AppConfig):\n    " + body + "\n"
	}
	tests := []struct {
		name string
		in   []src
		want []string
	}{
		{"Meta.app_label wins", []src{
			{"shop/apps.py", config("name = \"shop\"\n    label = \"store\"")},
			{"shop/models.py", importModels + "class Order(models.Model):\n    class Meta:\n        app_label = \"desk\"\n"},
		}, []string{"shop.models.Order desk_order default"}},
		{"Meta.app_label computed", []src{
			{"shop/models.py", importModels + "class Order(models.Model):\n    class Meta:\n        app_label = pick()\n"},
		}, []string{"shop.models.Order  unreadable"}},
		{"config label", []src{
			{"shop/apps.py", config("name = \"shop\"\n    label = \"store\"")}, {"shop/models.py", model},
		}, []string{"shop.models.Order store_order default"}},
		{"config name", []src{
			{"acme/shop/apps.py", config(`name = "acme.shop"`)}, {"acme/shop/db/orders.py", model},
		}, []string{"acme.shop.db.orders.Order shop_order default"}},
		{"longest config", []src{
			{"acme/apps.py", config("name = \"acme\"\n    label = \"root\"")},
			{"acme/shop/apps.py", config("name = \"acme.shop\"\n    label = \"store\"")},
			{"acme/shop/models.py", model}, {"acme/shopping/models.py", model},
		}, []string{"acme.shop.models.Order store_order default", "acme.shopping.models.Order root_order default"}},
		{"config name relative to a source directory", []src{
			{"backend/shop/apps.py", config("name = \"shop\"\n    label = \"store\"")}, {"backend/shop/models.py", model},
		}, []string{"backend.shop.models.Order store_order default"}},
		{"config label computed", []src{
			{"shop/apps.py", config("name = \"shop\"\n    label = pick()")}, {"shop/models.py", model},
		}, []string{"shop.models.Order  unreadable"}},
		{"config name computed", []src{
			{"shop/apps.py", config("name = pick()\n    label = \"store\"")}, {"shop/models.py", model},
		}, []string{"shop.models.Order store_order default"}},
		{"config label inherited", []src{
			{"shop/apps.py", config("name = \"shop\"\n    label = \"store\"") + "class Special(Config):\n    default = True\n"},
			{"shop/models.py", model},
		}, []string{"shop.models.Order store_order default"}},
		{"config of another project", []src{
			{"one:shop/apps.py", config("name = \"shop\"\n    label = \"store\"")}, {"two:shop/models.py", model},
		}, []string{"shop.models.Order shop_order default"}},
		{"nested package, models package", []src{
			{"acme/apps/billing/models/invoices/order.py", model},
		}, []string{"acme.apps.billing.models.invoices.order.Order billing_order default"}},
		{"beside a models module", []src{
			{"acme/shop/models.py", ""}, {"acme/shop/db/orders.py", model},
		}, []string{"acme.shop.db.orders.Order shop_order default"}},
		{"no app to be seen", []src{{"acme/orders.py", model}, {"models.py", model}},
			[]string{"acme.orders.Order  unreadable", "models.Order  unreadable"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := modelRows(RecogniseModels(parsePy(t, tt.in...), 5)); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestDjangoInheritance(t *testing.T) {
	tests := []struct {
		name string
		in   []src
		want []string
	}{
		{"abstract maps nothing, its Meta passes on without abstract", []src{{"shop/models.py", importModels + `
class Base(models.Model):
    class Meta:
        abstract = True
        db_table = "base_t"
        app_label = "desk"
class NoMeta(Base):
    pass
class OwnMeta(Base):
    class Meta:
        ordering = ["id"]
class Extends(Base):
    class Meta(Base.Meta):
        ordering = ["id"]
class Overrides(Base):
    class Meta(Base.Meta):
        db_table = "mine"
class StillAbstract(Base):
    class Meta(Base.Meta):
        abstract = True
class Leaf(StillAbstract):
    pass
`}}, []string{"shop.models.Extends base_t explicit", "shop.models.Leaf base_t explicit",
			"shop.models.NoMeta base_t explicit", "shop.models.Overrides mine explicit",
			"shop.models.OwnMeta shop_ownmeta default"}},
		{"app_label inherited, default name", []src{{"shop/models.py", importModels + `
class Base(models.Model):
    class Meta:
        abstract = True
        app_label = "desk"
class Order(Base):
    pass
`}}, []string{"shop.models.Order desk_order default"}},
		{"plain Meta mixin passes abstract on", []src{{"shop/models.py", importModels + `
class Options:
    abstract = True
class Base(models.Model):
    class Meta(Options):
        pass
class Order(Base):
    class Meta(Base.Meta):
        pass
`}}, []string{"shop.models.Order shop_order default"}},
		{"computed abstract", []src{{"shop/models.py", importModels + `
class Order(models.Model):
    class Meta:
        abstract = pick()
        db_table = "t"
`}}, []string{"shop.models.Order  unreadable"}},
		{"assigned Meta is not followed, nor guessed past", []src{{"shop/models.py", importModels + `
class Options:
    db_table = "t"
class Order(models.Model):
    Meta = Options
class Child(Order):
    pass
`}}, []string{"shop.models.Child  unreadable", "shop.models.Order  unreadable"}},
		{"Meta from an unknown library", []src{{"shop/models.py", importModels + `
from django.contrib.auth.models import AbstractUser
from django_stubs_ext.db.models import TypedModelMeta
from vendor import LibMeta
class A(models.Model):
    class Meta(LibMeta):
        pass
class B(models.Model):
    class Meta(LibMeta):
        db_table = "b"
class C(models.Model):
    class Meta(TypedModelMeta):
        pass
class D(AbstractUser):
    class Meta(AbstractUser.Meta):
        pass
`}}, []string{"shop.models.A  unreadable", "shop.models.B b explicit", "shop.models.C shop_c default",
			"shop.models.D shop_d default"}},
		{"multi-table child keeps its own table", []src{{"shop/models.py", importModels + `
class Place(models.Model):
    class Meta:
        db_table = "places"
class Cafe(Place):
    pass
`}}, []string{"shop.models.Cafe shop_cafe default", "shop.models.Place places explicit"}},
		{"diamond follows the MRO", []src{{"shop/models.py", importModels + `
class Root(models.Model):
    class Meta:
        abstract = True
        app_label = "root"
class Left(Root):
    pass
class Plain(Root):
    class Meta:
        abstract = True
        app_label = "plain"
class Side(Left, Plain):
    pass
`}}, []string{"shop.models.Left root_left default", "shop.models.Side plain_side default"}},
		{"proxy uses the concrete parent's table", []src{{"shop/models.py", importModels + `
from django.contrib.auth.models import User
class Order(models.Model):
    class Meta:
        db_table = "orders"
class Late(Order):
    class Meta:
        proxy = True
        db_table = "ignored"
class Later(Late):
    class Meta:
        proxy = True
class Bill(models.Model):
    pass
class OldBill(Bill):
    class Meta:
        proxy = True
class Staff(User):
    class Meta:
        proxy = True
class Lost(models.Model):
    class Meta:
        proxy = True
`}}, []string{"shop.models.Bill shop_bill default", "shop.models.Late orders explicit",
			"shop.models.Later orders explicit", "shop.models.Lost  unreadable",
			"shop.models.OldBill shop_bill default", "shop.models.Order orders explicit",
			"shop.models.Staff auth_user builtin"}},
		{"built-in abstract parents", []src{{"users/models.py", `
from django.contrib.auth.models import AbstractUser, PermissionsMixin
from django.contrib.auth.base_user import AbstractBaseUser
from django.contrib.sessions.base_session import AbstractBaseSession
class User(AbstractUser): pass
class Account(AbstractBaseUser, PermissionsMixin): pass
class Session(AbstractBaseSession): pass
`}}, []string{"users.models.Account users_account default", "users.models.Session users_session default",
			"users.models.User users_user default"}},
		{"same name as the base", []src{
			{"core/models.py", importModels + "class Order(models.Model):\n    class Meta:\n        abstract = True\n"},
			{"shop/models.py", "from core.models import Order\nclass Order(Order):\n    pass\n"},
		}, []string{"shop.models.Order shop_order default"}},
		{"an own class hides the import it extends", []src{
			{"core/models.py", importModels + "class Order(models.Model):\n    class Meta:\n        db_table = \"core\"\n"},
			{"shop/models.py", "from core.models import Order\nclass Order(Order):\n    class Meta:\n        db_table = \"mine\"\n"},
			{"desk/models.py", "from shop.models import Order\nclass Desk(Order):\n    class Meta:\n        proxy = True\n"},
		}, []string{"core.models.Order core explicit", "desk.models.Desk mine explicit", "shop.models.Order mine explicit"}},
		{"base cycle", []src{{"shop/models.py", "class A(B): pass\nclass B(A): pass\n"}}, []string{}},
		{"base through a re-export", []src{
			{"core/db/__init__.py", "from .base import *\n"},
			{"core/db/base.py", importModels + "class Model(models.Model):\n    class Meta:\n        abstract = True\n        app_label = \"core\"\n"},
			{"shop/models.py", "from core.db import Model\nclass Order(Model):\n    pass\n"},
		}, []string{"shop.models.Order core_order default"}},
		{"base in another project, re-exported there", []src{
			{"lib:shared/__init__.py", "from .base import Base\n"},
			{"lib:shared/base.py", importModels + "class Base(models.Model):\n    class Meta:\n        abstract = True\n        app_label = \"shared\"\n"},
			{"svc:shop/models.py", "from shared import Base\nclass Order(Base):\n    pass\n"},
		}, []string{"shop.models.Order shared_order default"}},
		{"migrations and tests hold no models", []src{
			{"shop/migrations/0001_initial.py", importModels + "class A(models.Model): pass\n"},
			{"shop/migrations/__init__.py", importModels + "class B(models.Model): pass\n"},
			{"shop/tests/models.py", importModels + "class C(models.Model): pass\n"},
			{"shop/test_models.py", importModels + "class D(models.Model): pass\n"},
			{"shop/models/migrations.py", importModels + "class E(models.Model): pass\n"},
		}, []string{"shop.models.migrations.E shop_e default"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := modelRows(RecogniseModels(parsePy(t, tt.in...), 5)); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestRecogniseModelsResult(t *testing.T) {
	files := parsePy(t,
		src{"shop/models.py", importModels + "\nclass Order(models.Model):\n    pass\n"},
		src{"shop/users.py", "from django.contrib.auth.models import User\nUser.objects.all()\n"})
	files = append(files, syntax.FileResult{Path: "Shop/Order.cs", Language: "csharp", Package: "Shop"})
	res := RecogniseModels(files, 5)
	want := []MappedModel{
		{Framework: "django", Model: "django.contrib.auth.models.User", Table: "auth_user", NameSource: "builtin"},
		{Framework: "django", Model: "shop.models.Order", Table: "shop_order", NameSource: "default", File: "shop/models.py", Line: 3},
	}
	if !reflect.DeepEqual(res.Models, want) {
		t.Errorf("models = %+v, want %+v", res.Models, want)
	}
	access := []TableAccess{{File: "shop/users.py", FromSymbol: -1, Line: 2, Table: "auth_user", Direction: DirRead, Class: ClassExtracted}}
	if !reflect.DeepEqual(res.Accesses, access) || res.Unattached == nil || len(res.Unattached) != 0 {
		t.Errorf("accesses %v, unattached %v: want %v, and a usable map", res.Accesses, res.Unattached, access)
	}
}

// refs renders models as "<file or -> <model> <table>[ abstract]".
func refs(ms []*djangoModel) []string {
	out := []string{}
	for _, m := range ms {
		file := "-"
		if m.cls != nil {
			file = m.cls.fc.f.Path
		}
		s := file + " " + m.qual + " " + m.table
		if m.abstract {
			s += " abstract"
		}
		out = append(out, strings.TrimSpace(s))
	}
	sort.Strings(out)
	return out
}

// fileAt is the file of ix at a repo-relative path, nil when there is none.
func fileAt(ix *djangoIndex, path string) *fileCtx {
	for _, fc := range ix.files {
		if fc.f.Path == path {
			return fc
		}
	}
	return nil
}

// modelsAt is what a dotted name in the file at path denotes for code in the
// function named scope, "" for the module: the rule the accesses are read by.
func modelsAt(ix *djangoIndex, path, scope, name string) (models []*djangoModel, complete bool) {
	fc := fileAt(ix, path)
	s := newAccessReader(ix, 5).scopes(fc)
	sym := slices.IndexFunc(fc.f.Symbols, func(s parser.Symbol) bool { return s.Name == scope })
	var steps []chainStep
	for _, p := range strings.Split(name, ".") {
		steps = append(steps, chainStep{name: p})
	}
	v, _ := s.root(steps, sym)
	for _, a := range v.alts {
		models = append(models, a.model)
	}
	return models, !v.unseen && !v.unknown
}

func TestDjangoModelsAt(t *testing.T) {
	order := importModels + "class Order(models.Model):\n    pass\n"
	ix := newDjangoIndex(parsePy(t,
		src{"a:shop/models.py", order + "class Base(models.Model):\n    class Meta:\n        abstract = True\n"},
		src{"b:shop/models.py", order},
		src{"lib:shared/__init__.py", "from .tables import Item\n"},
		src{"lib:shared/tables.py", importModels + "class Item(models.Model):\n    class Meta:\n        db_table = \"items\"\n"},
		src{"a:shop/views.py", "from shop import models\nfrom shop.models import Order as O, Base\nfrom shared import Item\n"},
		src{"c:jobs/run.py", "from shop.models import Order\nfrom django.contrib.auth.models import User\n"},
		src{"c:jobs/gone.py", "class View: pass\n"},
		src{"c:jobs/soft.py", importModels + `
try:
    from vendor import Order, User
except ImportError:
    from django.contrib.auth.models import User
    class Order(models.Model): pass
def f():
    from shop.models import Order as Inner
`},
	))
	for _, tt := range []struct {
		file, name string
		want       []string
		partial    bool // the name may also be something unseen
	}{
		{"a/shop/views.py", "O", []string{"a/shop/models.py shop.models.Order shop_order"}, false},
		{"a/shop/views.py", "models.Order", []string{"a/shop/models.py shop.models.Order shop_order"}, false},
		{"a/shop/views.py", "Base", []string{"a/shop/models.py shop.models.Base  abstract"}, false},
		{"a/shop/views.py", "Item", []string{"lib/shared/tables.py shared.tables.Item items"}, false},
		{"c/jobs/run.py", "Order", []string{"a/shop/models.py shop.models.Order shop_order", "b/shop/models.py shop.models.Order shop_order"}, false},
		{"c/jobs/run.py", "User", []string{"- django.contrib.auth.models.User auth_user"}, false},
		{"c/jobs/gone.py", "Order", []string{}, true},
		{"c/jobs/gone.py", "View", []string{}, false},
		{"c/jobs/soft.py", "Order", []string{"c/jobs/soft.py jobs.soft.Order"}, true},
		{"c/jobs/soft.py", "User", []string{"- django.contrib.auth.models.User auth_user"}, true},
		{"c/jobs/soft.py", "Inner", []string{"a/shop/models.py shop.models.Order shop_order", "b/shop/models.py shop.models.Order shop_order"}, false},
	} {
		scope := ""
		if tt.name == "Inner" {
			scope = "f"
		}
		ms, complete := modelsAt(ix, tt.file, scope, tt.name)
		if got := refs(ms); !reflect.DeepEqual(got, tt.want) || complete == tt.partial {
			t.Errorf("%s in %s = %q, complete %v, want %q, partial %v", tt.name, tt.file, got, complete, tt.want, tt.partial)
		}
	}
}

// A module of the asking project is never looked up in another project that
// happens to hold a module of the same name.
func TestDjangoSameModuleInTwoProjects(t *testing.T) {
	ix := newDjangoIndex(parsePy(t,
		src{"a:shop/models.py", importModels + "class Order(models.Model):\n    pass\n"},
		src{"b:shop/models.py", "class Other: pass\n"},
		src{"b:shop/views.py", "from shop.models import Order\n"},
	))
	for _, f := range []string{"b/shop/models.py", "b/shop/views.py"} {
		ms, _ := modelsAt(ix, f, "", "Order")
		if got := refs(ms); len(got) != 0 {
			t.Errorf("Order in %s = %q, want none", f, got)
		}
	}
}

func TestDjangoUserModel(t *testing.T) {
	users := importModels + "class Member(models.Model):\n    pass\n"
	builtin := "- django.contrib.auth.models.User auth_user"
	for _, tt := range []struct {
		name string
		in   []src
		want []string // asked from project ""
	}{
		{"none configured", []src{{"users/models.py", users}}, []string{builtin}},
		{"swapped", []src{{"users/models.py", users}, {"conf/settings.py", `AUTH_USER_MODEL = "users.Member"`}},
			[]string{"users/models.py users.models.Member users_member"}},
		{"chained assignment", []src{{"users/models.py", users}, {"conf/settings.py", `OTHER = AUTH_USER_MODEL = "users.Member"`}},
			[]string{"users/models.py users.models.Member users_member"}},
		{"settings class", []src{{"users/models.py", users}, {"conf/settings.py", "class Base:\n    AUTH_USER_MODEL = \"users.Member\"\n"}},
			[]string{"users/models.py users.models.Member users_member"}},
		{"two literals", []src{{"users/models.py", users}, {"conf/a.py", `AUTH_USER_MODEL = "users.Member"`}, {"conf/b.py", `AUTH_USER_MODEL = "auth.User"`}},
			[]string{builtin, "users/models.py users.models.Member users_member"}},
		{"unknown model is not auth.User", []src{{"conf/a.py", `AUTH_USER_MODEL = "gone.Member"`}}, []string{}},
		{"a copy of the setting is no literal", []src{{"users/models.py", `AUTH_USER_MODEL = getattr(settings, "AUTH_USER_MODEL", "auth.User")`}},
			[]string{builtin}},
		{"another project's setting", []src{{"svc:users/models.py", users}, {"svc:conf/a.py", `AUTH_USER_MODEL = "users.Member"`}},
			[]string{"svc/users/models.py users.models.Member users_member"}},
		{"own project's setting wins", []src{{"users/models.py", users}, {"conf/a.py", `AUTH_USER_MODEL = "users.Member"`},
			{"svc:conf/a.py", `AUTH_USER_MODEL = "auth.User"`}},
			[]string{"users/models.py users.models.Member users_member"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := refs(newDjangoIndex(parsePy(t, tt.in...)).userModels("")); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

// A db_table too long for the table index is an unreadable name.
func TestDjangoTableNameLength(t *testing.T) {
	for _, tc := range []struct {
		length int
		want   string
	}{{255, NameExplicit}, {256, NameUnreadable}} {
		files := parsePy(t, src{"shop/models.py", "from django.db import models\nclass Order(models.Model):\n" +
			"    class Meta:\n        db_table = \"" + strings.Repeat("a", tc.length) + "\"\n"})
		got := RecogniseModels(files, 3).Models
		if len(got) != 1 || got[0].NameSource != tc.want || (tc.want == NameExplicit) != (len(got[0].Table) == tc.length) {
			t.Errorf("%d bytes: models = %+v, want name source %s", tc.length, got, tc.want)
		}
	}
}
