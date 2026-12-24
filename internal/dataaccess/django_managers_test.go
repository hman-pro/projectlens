package dataaccess

import (
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/syntax"
)

// A class-body value that a library nobody can see may have made a manager
// leaves the default manager unknown.
func TestDjangoMaybeManagers(t *testing.T) {
	for _, tt := range []struct{ body, want string }{
		{"    items = VendorManager()", "reference inferred"},
		{"    items = vendor.pick()()", "reference inferred"},
		{"    items = LocalManager()", "reference inferred"},
		{"    size = models.IntegerField()", "read extracted"},
		{"    size = LocalField()", "read extracted"},
		{"    size = property(len)", "read extracted"},
		{"    size = VendorManager", "read extracted"},
	} {
		files := parsePy(t, src{"shop/models.py", importModels + `
import vendor
from vendor import VendorManager
class LocalManager(VendorManager): pass
class LocalField(models.IntegerField): pass
class Order(models.Model):
` + tt.body + `
    class Meta:
        db_table = "orders"
def f():
    Order._default_manager.filter(x=1)
`})
		dir, class, _ := strings.Cut(tt.want, " ")
		want := []string{"f " + dir + " orders " + class}
		if got := accessRows(files, RecogniseModels(files, 3)); !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", strings.TrimSpace(tt.body), got, want)
		}
	}

	// The field itself is no access of the table, and no silence either.
	files := parsePy(t, src{"shop/models.py", importModels + `
from vendor import VendorManager
class Order(models.Model):
    items = VendorManager()
    size = models.IntegerField()
def f():
    Order.items.filter(x=1)
    Order.items.describe()
    Order.size.filter(x=1)
`})
	res := RecogniseModels(files, 3)
	if want := map[string]int{"unknown_model": 1}; len(res.Accesses) != 0 || !reflect.DeepEqual(res.Unattached, want) {
		t.Errorf("accesses %v, unattached %v, want none and %v", res.Accesses, res.Unattached, want)
	}
}

// A function called get_user_model that may be another library's may return
// another model.
func TestDjangoUserModelFallback(t *testing.T) {
	const fallback = `
try:
    from custom.auth import get_user_model
except ImportError:
    from django.contrib.auth import get_user_model
`
	in := []src{{"shop/names.py", fallback + "Account = get_user_model()\n"},
		{"shop/views.py", fallback + `
from shop.names import Account as Shared
User = get_user_model()
def a():
    get_user_model().objects.all()
def b():
    User.objects.all()
def c():
    Shared.objects.all()
def d():
    try:
        from custom.auth import get_user_model
    except ImportError:
        from django.contrib.auth import get_user_model
    get_user_model().objects.all()
`}, {"shop/sure.py", "from django.contrib.auth import get_user_model\ndef e():\n    get_user_model().objects.all()\n"}}
	want := []string{"a read auth_user ambiguous/2", "b read auth_user ambiguous/2", "c read auth_user ambiguous/2",
		"d read auth_user ambiguous/2", "e read auth_user inferred"}
	for range 2 {
		files := parsePy(t, in...)
		if got := accessRows(files, RecogniseModels(files, 3)); !slices.Equal(got, want) {
			t.Errorf("got  %q\nwant %q", got, want)
		}
		slices.Reverse(in)
	}
}

// shopManagers holds the managers the cases below call.
const shopManagers = importModels + `
from django.db.models import Manager, QuerySet
from django.db.models.manager import BaseManager
from vendor import VendorManager
from shop.helpers import touch, missing_one
from shop.models import Order

class OrderQuery(QuerySet["Order"]):
    def open(self):
        return self.filter(open=True)
    def close_all(self):
        self.update(open=False)
    def rows(self):
        return self.values("id")
    def newest(self):
        return self.order_by("-id").first()
    def update(self, **kw):
        log(kw)
        return super().update(**kw)
    def tuned(self):
        qs = self._clone()
        qs.tuned = True
        return qs

Made = BaseManager.from_queryset(OrderQuery, "Made")

class OrderManager(Made["Order"]):
    def build(self, **kw):
        obj = self.model(**kw)
        obj.save()
        return obj
    def fetch(self):
        return self.open().first()
    def swap(self):
        self.filter(x=1).count()
        self.build()
    def plan(self):
        return compute(self)
    def ping(self):
        return self.pong() or self.filter(x=1)
    def pong(self):
        return self.ping()
    def by_name(self):
        return Order.objects.filter(name="x")
    def other_table(self):
        return Item.objects.create()
    def wipe(self):
        def later():
            self.all().delete()
        later()
    def raw_sql(self):
        self.count()
        with connection.cursor() as c:
            c.execute("x")
    def looks_up(self):
        return [o.id for o in self]
    def create(self, **kw):
        return super().create(**kw)
    def odd(self):
        return self.filter(x=1).vendor_step()
    def drop_newest(self):
        row = self.newest()
        row.delete()
    def drop_walrus(self):
        if row := self.newest():
            row.delete()
    def drop_each(self):
        for row in self.listed():
            row.save(update_fields=["x"])
    def drop_listed(self):
        found = self.listed()
        found.update(x=1)
    def listed(self):
        return list(self.filter(x=1))
    def drop_given(self, row):
        self.count()
        row.delete()
    def uncache(self, row):
        found = {}
        found.update(x=self.count())
        cache.delete("x")
        store = make_store()
        store.delete("x")
    alias = fetch
    touch = touch
    gone = missing_one
    @property
    def live(self):
        return self.filter(live=True)
    @staticmethod
    def note():
        return Order.objects.count()

class Hidden(VendorManager, OrderManager):
    def own(self):
        return self.filter(x=1)
class Late(OrderManager, VendorManager):
    pass
class Called(Manager.from_queryset(OrderQuery)):
    pass
class Lost(build_base(), Manager):
    pass
`

const managedModels = importModels + `
from django.db.models import Manager
from shop import managers as m
from shop.managers import OrderManager, OrderQuery
class Base(models.Model):
    objects = OrderManager()
    class Meta:
        abstract = True
class Order(Base):
    renamed = OrderManager()
    class Meta:
        db_table = "orders"
class Item(models.Model):
    objects = OrderQuery.as_manager()
    direct = Manager.from_queryset(OrderQuery)()
    called = m.Called()
    class Meta:
        db_table = "items"
class Plain(models.Model):
    class Meta:
        db_table = "plains"
class Tag(models.Model):
    hidden = m.Hidden()
    late = m.Late()
    lost = m.Lost()
    class Meta:
        db_table = "tags"
class First(models.Model):
    items = OrderManager()
    plain = Manager()
    class Meta:
        db_table = "firsts"
`

const shopHelpers = `
def touch(manager, **kw):
    manager.filter(x=1).update(**kw)
`

// viaRows is accessRows with the project method of each access.
func viaRows(files []syntax.FileResult, res ORMResult) []string {
	out := []string{}
	for _, a := range res.Accesses {
		one := accessRows(files, ORMResult{Accesses: []TableAccess{a}})[0]
		if a.Via != "" {
			one += " via " + a.Via
		}
		if (a.Via == "") != (a.ViaScip == "") {
			one += " BUT SCIP " + a.ViaScip
		}
		out = append(out, one)
	}
	sort.Strings(out)
	return out
}

// Each statement is one function's body: a table of what it comes to.
func runStatements(t *testing.T, base []src, imports string, rows [][2]string) {
	t.Helper()
	code := imports
	for i, r := range rows {
		code += fmt.Sprintf("def f%d(x):\n    %s\n", i, strings.ReplaceAll(r[0], "\n", "\n    "))
	}
	in := append(slices.Clone(base), src{"shop/views.py", code})
	var first ORMResult
	for turn := range 2 {
		files := parsePy(t, in...)
		res := RecogniseModels(files, 5)
		got := map[string][]string{}
		for _, row := range viaRows(files, ORMResult{Accesses: slices.DeleteFunc(slices.Clone(res.Accesses), func(a TableAccess) bool { return a.File != "shop/views.py" })}) {
			f, rest, _ := strings.Cut(row, " ")
			got[f] = append(got[f], rest)
		}
		for i, r := range rows {
			if g := strings.Join(got[fmt.Sprintf("f%d", i)], "; "); g != r[1] {
				t.Errorf("%s\n got  %q\n want %q", r[0], g, r[1])
			}
		}
		if turn == 0 {
			first = res
		} else if !reflect.DeepEqual(first, res) {
			t.Errorf("the files in reverse order give another result")
		}
		slices.Reverse(in)
	}
}

func managed() []src {
	return []src{{"shop/managers.py", shopManagers}, {"shop/models.py", managedModels}, {"shop/helpers.py", shopHelpers}}
}

func TestDjangoProjectManagers(t *testing.T) {
	runStatements(t, managed(), "from shop.models import Order, Item, Plain, Tag, First\n", [][2]string{
		// Steps the project does not override.
		{"Order.objects.filter(x=1)", "read orders extracted"},
		{"Order.objects.filter(x=1).delete()", "write orders extracted"},
		{"Order.objects.get_or_create(x=1)", "readwrite orders extracted"},
		{"Order.renamed.all()", "read orders extracted"},
		{"Order._default_manager.fetch()", "read orders inferred via OrderManager.fetch"},
		{"First._default_manager.build()", "write firsts inferred via OrderManager.build"},
		{"First._base_manager.all()", "read firsts extracted"},
		{"Plain.objects.count()", "read plains extracted"},
		{"Order.objects.vanished()", "reference orders inferred"},
		// Project methods.
		{"Order.objects.open()", "read orders inferred via OrderQuery.open"},
		{"Order.objects.filter(x=1).open()", "read orders inferred via OrderQuery.open"},
		{"Order.objects.build()", "write orders inferred via OrderManager.build"},
		{"Order.objects.fetch()", "read orders inferred via OrderManager.fetch"},
		{"Order.objects.alias()", "read orders inferred via OrderManager.fetch"},
		{"Order.objects.swap()", "readwrite orders inferred via OrderManager.swap"},
		{"Order.objects.plan()", "reference orders inferred via OrderManager.plan"},
		{"Order.objects.ping()", "read orders inferred via OrderManager.ping"},
		{"Order.objects.pong()", "read orders inferred via OrderManager.pong"},
		{"Order.objects.by_name()", "read orders inferred via OrderManager.by_name"},
		{"Order.objects.other_table()", "reference orders inferred via OrderManager.other_table"},
		{"Order.objects.wipe()", "write orders inferred via OrderManager.wipe"},
		{"Order.objects.raw_sql()", "reference orders inferred via OrderManager.raw_sql"},
		{"Order.objects.looks_up()", "read orders inferred via OrderManager.looks_up"},
		{"Order.objects.odd()", "reference orders inferred via OrderManager.odd"},
		{"Order.objects.touch(x=1)", "write orders inferred via touch"},
		{"Order.objects.gone()", "reference orders inferred"},
		{"Order.objects.note()", "read orders inferred via OrderManager.note"},
		{"Order.objects.live.delete()", "write orders inferred via OrderManager.live"},
		// Something nobody can read is written, and may be a row.
		{"Order.objects.drop_newest()", "reference orders inferred via OrderManager.drop_newest"},
		{"Order.objects.drop_walrus()", "reference orders inferred via OrderManager.drop_walrus"},
		{"Order.objects.drop_each()", "reference orders inferred via OrderManager.drop_each"},
		{"Order.objects.drop_listed()", "reference orders inferred via OrderManager.drop_listed"},
		{"Order.objects.drop_given(x)", "reference orders inferred via OrderManager.drop_given"},
		{"Order.objects.uncache(x)", "read orders inferred via OrderManager.uncache"},
		// Overrides.
		{"Order.objects.create(x=1)", "write orders inferred via OrderManager.create"},
		{"Order.objects.update(x=1)", "write orders inferred via OrderQuery.update"},
		{"Order.objects.filter(x=1).update(x=1)", "write orders inferred via OrderQuery.update"},
		// The step after the method.
		{"Order.objects.open().delete()", "write orders inferred via OrderQuery.open"},
		{"Order.objects.open().close_all()", "write orders inferred via OrderQuery.close_all"},
		{"Order.objects.tuned().count()", "read orders inferred via OrderQuery.tuned"},
		{"Order.objects.open().first().save()", "write orders inferred"},
		{"Order.objects.rows().first().save()", "read orders inferred via OrderQuery.rows"},
		{"Order.objects.newest().delete()", "reference orders inferred via OrderQuery.newest"},
		{"Order.objects.build().delete()", "write orders inferred via OrderManager.build"},
		{"o = Order.objects.newest()\no.save()", "read orders inferred via OrderQuery.newest"},
		{"qs = Order.objects.open()\nqs.delete()", "write orders inferred"},
		{"for o in Order.objects.open():\n    o.save()", "read orders inferred via OrderQuery.open; write orders inferred"},
		// Ways to a manager.
		{"Item.objects.open()", "read items inferred via OrderQuery.open"},
		{"Item.objects.filter(x=1).close_all()", "write items inferred via OrderQuery.close_all"},
		{"Item.direct.close_all()", "write items inferred via OrderQuery.close_all"},
		{"Item.direct.all()", "read items extracted"},
		{"Item.called.close_all()", "write items inferred via OrderQuery.close_all"},
		// A base nobody can see.
		{"Tag.hidden.filter(x=1)", "reference tags inferred"},
		{"Tag.hidden.fetch()", "reference tags inferred"},
		{"Tag.hidden.own()", "reference tags inferred via Hidden.own"},
		{"Tag.late.build()", "write tags inferred via OrderManager.build"},
		{"Tag.late.fetch()", "reference tags inferred via OrderManager.fetch"},
		{"Tag.late.filter(x=1)", "reference tags inferred"},
		{"Tag.lost.filter(x=1)", "reference tags inferred"},
	})
}

// The query set a get_queryset of the project returns has the methods of its
// class.
func TestDjangoOwnQuerySets(t *testing.T) {
	runStatements(t, []src{{"shop/models.py", importModels + `
from django.db.models import Manager, QuerySet
class LiveQuery(QuerySet):
    def live(self):
        return self.filter(live=True)
    def delete(self):
        self.update(gone=True)
class LiveManager(Manager):
    def get_queryset(self):
        if flag():
            return super().get_queryset()
        return LiveQuery(self.model, using=self._db).filter(gone=False)
class QueryManager(Manager):
    def get_queryset(self):
        return LiveQuery(self.model, using=self._db)
    def live(self):
        return self.get_queryset().live()
class ClassManager(Manager):
    _queryset_class = LiveQuery
    def get_queryset(self):
        return self._queryset_class(self.model, using=self._db)
class Order(models.Model):
    objects = LiveManager()
    queries = QueryManager()
    classes = ClassManager()
    class Meta:
        db_table = "orders"
`}}, "from shop.models import Order\n", [][2]string{
		{"Order.queries.live()", "read orders inferred via QueryManager.live"},
		{"Order.queries.filter(x=1).live()", "read orders inferred via LiveQuery.live"},
		{"Order.queries.live().delete()", "write orders inferred via LiveQuery.delete"},
		{"Order.queries.get_queryset()", "read orders inferred via QueryManager.get_queryset"},
		{"Order.classes.get_queryset().live()", "read orders inferred via LiveQuery.live"},
		{"Order.classes.all().live()", "read orders inferred via LiveQuery.live"},
		// Two classes: the method is of one of them only.
		{"Order.objects.filter(x=1)", "read orders extracted"},
		{"Order.objects.filter(x=1).live()", "reference orders inferred"},
	})
}

// FR-009: a method of the model that writes the instance makes its caller a
// writer, any other method says nothing.
func TestDjangoInstanceMethods(t *testing.T) {
	runStatements(t, []src{{"shop/helpers.py", `
def update(instance, using=None, **kw):
    return instance.__class__.objects.using(using).filter(pk=instance.pk).update(**kw)
`}, {"shop/models.py", importModels + `
from shop.helpers import update
from vendor import VendorModel
class Stamped:
    def stamp(self):
        self.save()
class Base(models.Model):
    update = update
    class Meta:
        abstract = True
    def shut(self):
        self.close()
    def close(self):
        pass
class Order(Stamped, Base):
    class Meta:
        db_table = "orders"
    def close(self):
        self.open = False
        self.save()
    def title(self):
        return self.name.title()
    def reload(self):
        return Order.objects.get(id=self.id)
    def clone(self):
        Order.objects.create(name=self.name)
    def save(self, *args):
        log(self)
    def parent(self):
        super().close()
    def lines(self):
        self.items.all().delete()
        Item.objects.create()
    @classmethod
    def make(cls):
        cls.objects.create()
class Item(Base):
    class Meta:
        db_table = "items"
class Odd(VendorModel, Base):
    class Meta:
        db_table = "odds"
`}}, "from shop.models import Order, Item, Odd\n", [][2]string{
		{"Order(x=1).close()", "write orders inferred via Order.close"},
		{"Order(x=1).shut()", "write orders inferred via Base.shut"},
		{"Item(x=1).shut()", ""},
		{"Order(x=1).stamp()", "write orders inferred via Stamped.stamp"},
		{"Order(x=1).update(a=1)", "write orders inferred via update"},
		{"Order(x=1).title()", ""},
		{"Order(x=1).reload()", ""},
		{"Order(x=1).clone()", "write orders inferred via Order.clone"},
		{"Order(x=1).save()", "write orders extracted"},
		{"Order(x=1).parent()", ""},
		{"Order(x=1).lines()", ""},
		{"Order(x=1).make()", "write orders inferred via Order.make"},
		{"Order.objects.get(id=1).close()", "write orders inferred via Order.close"},
		{"Order.objects.get(id=1).title()", "read orders extracted"},
		{"Order.objects.all()[0].close()", "write orders inferred via Order.close"},
		{"Order.objects.all()[x - 1].close()", "write orders inferred via Order.close"},
		{"for o in Order.objects.all():\n    o.close()", "read orders extracted; write orders inferred via Order.close"},
		{"x.close()", ""},
		{"Odd(x=1).update(a=1)", ""},
	})
}

// The body of a project's method is an access of its own function where the
// code there shows the model, and nowhere else.
func TestDjangoMethodBodies(t *testing.T) {
	files := parsePy(t, managed()...)
	res := RecogniseModels(files, 3)
	want := []string{
		"OrderManager.by_name read orders extracted",
		"OrderManager.note read orders extracted",
	}
	if got := viaRows(files, res); !slices.Equal(got, want) {
		t.Errorf("accesses\n got  %q\n want %q", got, want)
	}
}

// Methods are followed to a depth of maxMethodDepth, and a cycle adds
// nothing, whichever of its methods is asked first.
func TestDjangoMethodDepth(t *testing.T) {
	chain := func(last string) []src {
		code := importModels + "class M(models.Manager):\n"
		for i := range maxMethodDepth + 2 {
			code += fmt.Sprintf("    def m%d(self):\n        self.m%d()\n", i, i+1)
		}
		return []src{{"shop/models.py", code + fmt.Sprintf("    def m%d(self):\n        %s\n", maxMethodDepth+2, last) +
			"    def both(self):\n        self.count()\n        self.m0()\n    def sure(self):\n        self.all().delete()\n        self.m0()\n" +
			"class Order(models.Model):\n    objects = M()\n    class Meta:\n        db_table = \"orders\"\n"}}
	}
	imports := "from shop.models import Order\n"
	runStatements(t, chain("self.all().delete()"), imports, [][2]string{
		{"Order.objects.m1()", "reference orders inferred via M.m1"},
		{"Order.objects.m2()", "write orders inferred via M.m2"},
		{"Order.objects.both()", "reference orders inferred via M.both"},
		{"Order.objects.sure()", "write orders inferred via M.sure"},
	})
	runStatements(t, []src{{"shop/models.py", importModels + `
class M(models.Manager):
    def a(self):
        self.b()
    def b(self):
        self.c()
        self.get()
    def c(self):
        self.d()
    def d(self):
        self.a()
class Order(models.Model):
    objects = M()
    class Meta:
        db_table = "orders"
`}}, imports, [][2]string{
		{"Order.objects.a()", "read orders inferred via M.a"},
		{"Order.objects.b()", "read orders inferred via M.b"},
		{"Order.objects.c()", "read orders inferred via M.c"},
		{"Order.objects.d()", "read orders inferred via M.d"},
	})
}

// A method too long to read shows nothing, and says so.
func TestDjangoMethodBudget(t *testing.T) {
	code := func(n int) []src {
		return []src{{"shop/models.py", importModels + "class M(models.Manager):\n    def long(self):\n" +
			lines(n, "        self.filter(x=#)\n") + "class Order(models.Model):\n    objects = M()\n"}}
	}
	for n, want := range map[int]string{100: DirRead, maxMethodWork: DirReference} {
		files := parsePy(t, append(code(n), src{"shop/views.py", "from shop.models import Order\nOrder.objects.long()\n"})...)
		if res := RecogniseModels(files, 3); len(res.Accesses) != 1 || res.Accesses[0].Direction != want {
			t.Errorf("%d statements: %+v, want one %s", n, res.Accesses, want)
		}
	}
}

// A literal __all__ keeps what a module imports for itself out of `import *`:
// the name another module exports is not in doubt.
func TestDjangoExportedNames(t *testing.T) {
	for all, want := range map[string]string{
		`__all__ = ("SizeField",)`:                                  "read lib_order inferred via M.live",
		"__all__ = [  # public\n    'SizeField',\n    \"Other\"\n]": "read lib_order inferred via M.live",
		`__all__ = ("SizeField", "Model")`:                          "reference lib_order inferred",
		"__all__ = [\"SizeField\"]\n__all__ += more":                "reference lib_order inferred",
		"__all__ = [\"SizeField\"]\n__all__.append(\"Model\")":      "reference lib_order inferred",
		"__all__ = [\"SizeField\"] + more":                          "reference lib_order inferred",
		"":                                                          "reference lib_order inferred",
	} {
		runStatements(t, []src{
			{"base/__init__.py", "from .models import *\nfrom .fields import *\n"},
			{"base/fields.py", "from django.db.models import IntegerField, Model\n" + all + "\nclass SizeField(IntegerField): pass\n"},
			{"base/models.py", importModels + "class M(models.Manager):\n    def live(self):\n        return self.filter(x=1)\n" +
				"class Model(models.Model):\n    objects = M()\n    class Meta:\n        abstract = True\n"},
			{"lib/models.py", "from base import Model\nclass Order(Model): pass\n"},
		}, "from lib.models import Order\n", [][2]string{{"Order.objects.live()", want}})
	}
}

// A class whose bases the source gives alternatives for has the manager and
// the methods that every alternative gives it.
func TestDjangoManagersInEveryReading(t *testing.T) {
	runStatements(t, []src{{"shop/models.py", importModels + `
class Live(models.Manager):
    def live(self):
        return self.filter(live=True)
class Gone(models.Manager):
    def live(self):
        return self.filter(live=False)
if TYPE_CHECKING:
    class Typed: pass
else:
    class Typed: x = 1
if X:
    class Pick(models.Model):
        objects = Live()
        rest = Live()
        class Meta:
            abstract = True
        def close(self): self.save()
        def shut(self): self.save()
else:
    class Pick(models.Model):
        objects = Live()
        rest = Gone()
        class Meta:
            abstract = True
        def close(self): pass
class Same(models.Model):
    objects = Live()
    class Meta:
        abstract = True
    def close(self): self.save()
class LiveToo(Live, Typed): pass
class Order(Same, Typed):
    more = LiveToo()
    class Meta:
        db_table = "orders"
class Item(Pick):
    class Meta:
        db_table = "items"
`}}, "from shop.models import Order, Item\n", [][2]string{
		{"Order.objects.live()", "read orders inferred via Live.live"},
		{"Order._default_manager.live()", "read orders inferred via Live.live"},
		{"Order.more.live()", "read orders inferred via Live.live"},
		{"Order.more.create()", "write orders extracted"},
		{"Order(x=1).close()", "write orders inferred via Same.close"},
		{"Item.objects.live()", "read items inferred via Live.live"},
		{"Item.rest.live()", "reference items inferred"},
		{"Item(x=1).close()", ""},
	})
}

// Every way to write a manager class, and what each leaves unknown.
func TestDjangoWaysToAManager(t *testing.T) {
	runStatements(t, []src{{"lib/base.py", `
from django.db import models
from django.db.models.manager import BaseManager
class Q(models.QuerySet):
    def live(self):
        return self.filter(live=True)
_Base = BaseManager.from_queryset(Q)
if X:
    _Maybe = BaseManager.from_queryset(Q)
else:
    _Maybe = build()
_Computed = BaseManager.from_queryset(pick())
class OwnAs(Q):
    @classmethod
    def as_manager(cls):
        return build(cls)
`}, {"shop/models.py", importModels + `
from typing import ClassVar, Generic, TypeVar
from django.contrib.auth.models import UserManager
from django.contrib.sites.managers import CurrentSiteManager
from django.db.models import Manager
from lib import base
from lib.base import Q, OwnAs, _Base, _Maybe, _Computed
T = TypeVar("T")
class Generics(Manager[T], Generic[T]):
    def live(self): return self.filter(live=True)
class Imported(_Base["Order"]): pass
class Dotted(base._Base): pass
class Unsure(_Maybe): pass
class Unnamed(_Computed): pass
@decorated("class Direct(x)")
class Direct(
    Manager["Order"].from_queryset(Q["Order"], class_name="Direct"),
    Generic[T],
    metaclass=Meta(1),
): pass
class Keyword(Manager.from_queryset(queryset_class=base.Q)): pass
class People(UserManager["Order"]): pass
class Order(models.Model):
    generics: ClassVar[Generics["Order"]] = Generics["Order"]()
    imported = Imported()
    dotted = Dotted()
    held = _Base()
    unsure = Unsure()
    unnamed = Unnamed()
    direct = Direct()
    keyword = Keyword()
    people = People()
    site = CurrentSiteManager()
    typed = Q["Order"].as_manager()
    own = OwnAs.as_manager()
    inline = Manager["Order"].from_queryset(Q["Order"])()
    twice = Imported()
    twice = Dotted()
    same = Imported()
    same = Imported()
    class Meta:
        db_table = "orders"
class Child(Order):
    class Meta:
        db_table = "children"
`}}, "from shop.models import Order, Child\n", [][2]string{
		{"Order.generics.live()", "read orders inferred via Generics.live"},
		{"Order.imported.live()", "read orders inferred via Q.live"},
		{"Order.dotted.live()", "read orders inferred via Q.live"},
		{"Order.held.live()", "read orders inferred via Q.live"},
		{"Order.unsure.all()", ""}, // counted as unknown_model
		{"Order.unnamed.all()", "reference orders inferred"},
		{"Order.direct.live()", "read orders inferred via Q.live"},
		{"Order.keyword.live()", "read orders inferred via Q.live"},
		{"Order.people.create_user('x')", "write orders extracted"},
		{"Order.people.all()", "read orders extracted"},
		{"Order.site.all()", "read orders extracted"},
		{"Order.typed.live()", "read orders inferred via Q.live"},
		{"Order.own.live()", "reference orders inferred"},
		{"Order.inline.live()", "read orders inferred via Q.live"},
		{"Order.twice.all()", "reference orders inferred"},
		{"Order.same.live()", "read orders inferred via Q.live"},
		{"Child.imported.live()", "read children inferred via Q.live"},
		{"Child._default_manager.live()", "read children inferred via Generics.live"},
	})
}

func TestDjangoMethodDefinitions(t *testing.T) {
	runStatements(t, []src{{"shop/models.py", importModels + `
from typing import overload
class Root(models.Manager):
    def __load(self):
        return self.filter(x=1)
    def load(self):
        return self.__load()
    def __one(self):
        self.count()
    def one(self):
        self.__one()
class M(Root):
    def __load(self):
        self.create()
    @overload
    def pick(self, x: int): ...
    @overload
    def pick(self, x: str): ...
    def pick(self, x):
        return self.filter(x=x)
    if X:
        def either(self): return self.all()
    else:
        def either(self): self.create()
    def bump(self):
        self.update(x=1)
        return self.all()
    def itself(self):
        return self
    def some(self):
        if x():
            return self
        return self.filter(x=1)
    def nothing(self):
        return None
    def gen(self):
        yield self.first()
    def deep(self):
        return ` + "self.all()" + strings.Repeat(".filter(a=1)", 70) + `
    size = 3
    maker = make(1)
    first_alias = second_alias
    second_alias = first_alias
    @classmethod
    def of_class(cls):
        return cls.create()
    def by_class(self):
        return self.__class__.objects
    def through_model(self):
        self.model.objects.update(x=1)
    def with_row(self):
        for row in self.all():
            row.close()
class Order(models.Model):
    objects = M()
    class Meta:
        db_table = "orders"
    def close(self):
        super().save()
`}}, "from shop.models import Order\n", [][2]string{
		{"Order.objects.load()", "reference orders inferred via Root.load"},
		{"Order.objects.one()", "read orders inferred via Root.one"},
		{"Order.objects.pick(1)", "read orders inferred via M.pick"},
		{"Order.objects.either()", "reference orders inferred"},
		{"Order.objects.bump()", "readwrite orders inferred via M.bump"},
		{"Order.objects.bump().count()", "readwrite orders inferred via M.bump"},
		{"qs = Order.objects.bump()\nqs.count()", "read orders inferred; readwrite orders inferred via M.bump"},
		{"qs = Order.objects.pick(1)\nqs.count()", "read orders inferred"},
		{"Order.objects.itself()", "reference orders inferred via M.itself"},
		{"Order.objects.itself().pick(1)", "read orders inferred via M.pick"},
		{"Order.objects.some().delete()", "write orders inferred via M.some"},
		{"Order.objects.some().bump()", "reference orders inferred via M.some"},
		{"Order.objects.nothing().delete()", "reference orders inferred via M.nothing"},
		{"Order.objects.gen().count()", "read orders inferred via M.gen"},
		{"Order.objects.deep()", "reference orders inferred via M.deep"},
		{"Order.objects.size()", "reference orders inferred"},
		{"Order.objects.maker()", "reference orders inferred"},
		{"Order.objects.first_alias()", "reference orders inferred"},
		{"Order.objects.of_class()", "reference orders inferred via M.of_class"},
		{"Order.objects.by_class()", "reference orders inferred via M.by_class"},
		{"Order.objects.through_model()", "write orders inferred via M.through_model"},
		{"Order.objects.with_row()", "readwrite orders inferred via M.with_row"},
		{"(Order.objects.pick(1) if x else Order.objects.bump()).delete()",
			"readwrite orders inferred via M.bump; readwrite orders inferred via M.pick"},
	})
}

// A get_queryset nobody can read may give a query set of any class.
func TestDjangoUnreadableQuerySet(t *testing.T) {
	runStatements(t, []src{{"shop/models.py", importModels + `
class Hidden(models.Manager):
    def get_queryset(self):
        return build(self.model)
class Order(models.Model):
    objects = Hidden()
    class Meta:
        db_table = "orders"
`}}, "from shop.models import Order\n", [][2]string{
		{"Order.objects.filter(x=1)", "reference orders inferred"},
		{"Order.objects.create(x=1)", "reference orders inferred"},
	})
}
