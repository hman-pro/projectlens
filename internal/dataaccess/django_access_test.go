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

// shopModels is the model file most cases query.
const shopModels = importModels + `
from django.db.models import Manager, QuerySet
class Order(models.Model):
    class Meta:
        db_table = "orders"
class Item(models.Model):
    class Meta:
        db_table = "items"
class Invoice(models.Model):
    pass
class Base(models.Model):
    class Meta:
        abstract = True
class Odd(models.Model):
    class Meta:
        db_table = f"{X}_odd"
class ParcelManager(Manager):
    def open(self):
        return self.filter(open=True)
class ParcelQuery(QuerySet):
    pass
class Parcel(models.Model):
    objects = ParcelManager()
    plain = Manager()
    fast = ParcelQuery.as_manager()
    mixed = ParcelManager.from_queryset(ParcelQuery)()
    size = models.IntegerField()
    class Meta:
        db_table = "parcels"
class Tool:
    objects = []
`

const shopImports = "from shop.models import Order, Item, Invoice, Base, Odd, Parcel, Tool\n"

// accessRows renders accesses as "<symbol> <direction> <table> <class>",
// "-" for module-level code, "/n" the candidates of an ambiguous one.
func accessRows(files []syntax.FileResult, res ORMResult) []string {
	byPath := map[string]*syntax.FileResult{}
	for i := range files {
		byPath[files[i].Path] = &files[i]
	}
	out := []string{}
	for _, a := range res.Accesses {
		sym := "-"
		if a.FromSymbol >= 0 {
			s := byPath[a.File].Symbols[a.FromSymbol]
			sym = joinDot(s.Receiver, s.Name)
		}
		r := fmt.Sprintf("%s %s %s %s", sym, a.Direction, a.Table, a.Class)
		if a.Candidates > 0 {
			r += fmt.Sprintf("/%d", a.Candidates)
		}
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

type accessCase struct {
	name string
	code string // shop/views.py, after shopImports
	want []string
	miss map[string]int // Unattached; nil: none
}

func runAccessCases(t *testing.T, cases []accessCase, more ...src) {
	t.Helper()
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			in := append([]src{{"shop/models.py", shopModels}, {"shop/views.py", shopImports + tt.code}}, more...)
			files := parsePy(t, in...)
			res := RecogniseModels(files, 3)
			sort.Strings(tt.want)
			if got := accessRows(files, res); !slices.Equal(got, tt.want) {
				t.Errorf("accesses\n got  %q\n want %q", got, tt.want)
			}
			if tt.miss == nil {
				tt.miss = map[string]int{}
			}
			if !reflect.DeepEqual(res.Unattached, tt.miss) {
				t.Errorf("unattached = %v, want %v", res.Unattached, tt.miss)
			}
		})
	}
}

func TestDjangoSteps(t *testing.T) {
	for dir, steps := range map[string]string{
		DirRead: "all filter exclude get first last latest earliest count exists aggregate values values_list " +
			"dates datetimes in_bulk iterator contains explain order_by annotate alias distinct none only defer " +
			"select_related prefetch_related select_for_update fetch_mode using union reverse extra get_queryset " +
			"aget afirst alast alatest aearliest acount aexists aaggregate ain_bulk aiterator acontains aexplain",
		DirWrite:     "create bulk_create update bulk_update delete acreate abulk_create aupdate abulk_update adelete",
		DirReadWrite: "get_or_create update_or_create aget_or_create aupdate_or_create",
		DirReference: "raw custom acustom afilter",
	} {
		for _, step := range strings.Fields(steps) {
			files := parsePy(t, src{"shop/models.py", shopModels},
				src{"shop/views.py", shopImports + "def f():\n    Order.objects." + step + "(1)\n"})
			class := ClassExtracted
			if strings.HasSuffix(step, "custom") || step == "afilter" {
				class = ClassInferred
			}
			want := []string{"f " + dir + " orders " + class}
			if got := accessRows(files, RecogniseModels(files, 3)); !slices.Equal(got, want) {
				t.Errorf("%s: got %q, want %q", step, got, want)
			}
		}
	}
}

func TestDjangoChains(t *testing.T) {
	long := "Order.objects" + strings.Repeat(".filter(a=1)", 20)
	runAccessCases(t, []accessCase{
		{name: "one access per chain, the last deciding step wins", code: `
def a():
    return Order.objects.filter(x=1).exclude(y=2)
def b():
    Order.objects.filter(x=1).delete()
def c():
    Order.objects.select_for_update().filter(x=1).update(y=2)
async def d():
    await Order.objects.filter(x=1).adelete()
async def e():
    (await Order.objects.aget(x=1)).total()
`, want: []string{"a read orders extracted", "b write orders extracted", "c write orders extracted",
			"d write orders extracted", "e read orders extracted"}},
		{name: "a default table name is inferred", code: `
def a():
    Invoice.objects.create()
`, want: []string{"a write shop_invoice inferred"}},
		{name: "a chain the tree cannot hold", code: "def a():\n    " + long + ".delete()\ndef b():\n    " + long + "\n",
			want: []string{"a write orders extracted", "b read orders extracted"}},
		{name: "a chain without a spine is counted, never half read", code: "def a():\n    Order.objects" +
			strings.Repeat(".filter(a=1)", 70) + ".delete()\n    Item.objects.all().first()\ndef b():\n    make()()" + strings.Repeat(".f()", 80) + "\n",
			want: []string{"a read items extracted"}, miss: map[string]int{"unknown_model": 1}},
		{name: "arguments are accesses of their own", code: `
def a():
    Order.objects.filter(item__in=Item.objects.filter(x=1).values("id")).update(n=Invoice.objects.count())
`, want: []string{"a read items extracted", "a read shop_invoice inferred", "a write orders extracted"}},
		{name: "a row of a chain", code: `
def a():
    Order.objects.get(id=1).delete()
def b():
    Order.objects.filter(x=1).first().save()
def c():
    Order.objects.order_by("x")[0].delete()
def d():
    Order.objects.get(id=1).items.create(x=1)
def e():
    Order.objects.get_or_create(x=1)[0].save()
def f():
    Order.objects.all()[:5].count()
def g():
    Order.objects.values("a").first().update(x=1)
def h(i):
    Order.objects.all()[i - 1].save()
def i():
    Order.objects.all()[:5][0].save()
`, want: []string{"h write orders extracted", "i write orders extracted", "a write orders extracted", "b write orders extracted", "c write orders extracted",
			"d read orders extracted", "e write orders extracted", "f read orders extracted", "g read orders extracted"}},
		{name: "related tables are left out", code: `
def a():
    Order.objects.select_related("item").filter(item__name="x")
def b(order: Order):
    order.items.all()
    order.item.save()
`, want: []string{"a read orders extracted"}},
		{name: "module-level code and class bodies", code: `
FIRST = Order.objects.first()
qs = Order.objects.all()
qs.delete()
class View:
    queryset = Item.objects.all()
    def get(self, q=Invoice.objects.all()):
        pass
`, want: []string{"- read orders extracted", "- write orders inferred",
			"View read items extracted", "View read shop_invoice inferred"}},
		{name: "a variable continues the chain", code: `
def a(flag):
    qs = Order.objects.filter(x=1)
    if flag:
        qs = qs.exclude(y=1)
    qs.delete()
def b():
    manager = Order.objects
    manager.create()
def c():
    model = Order
    model.objects.count()
def d():
    qs = Order.objects.all()
    def inner():
        return qs.count()
    def other(qs):
        return qs.count()
`, want: []string{"a write orders inferred",
			"b write orders inferred", "c read orders inferred", "d read orders extracted", "inner read orders inferred"}},
		{name: "a variable of the module does not reach into functions", code: `
qs = Order.objects.all()
def a():
    qs.delete()
`, want: []string{"- read orders extracted"}},
		{name: "a variable with two models, or one unknown value", code: `
def a(flag):
    qs = Order.objects.all()
    if flag:
        qs = Item.objects.all()
    qs.delete()
def b(qs):
    if not qs:
        qs = Order.objects.all()
    qs.delete()
def c():
    p = Order.objects.all()
    q = p.all()
    p = q.all()
    p.delete()
`, want: []string{"a write items ambiguous/2", "a write orders ambiguous/2",
			"b read orders extracted", "c read orders extracted"},
			miss: map[string]int{"unknown_model": 3}},
		{name: "names that are not the model", code: `
def a(Order):
    Order.objects.all()
def b():
    for Order in things():
        Order.objects.all()
def c():
    class Order:
        pass
    Order.objects.all()
def d():
    def Order(): pass
    Order.objects.all()
def e():
    from elsewhere import Order
    Order.objects.all()
def f():
    Tool.objects.all()
    Tool().objects.all()
`, miss: map[string]int{"unknown_model": 3}},
		{name: "imports inside a function", code: `
def a():
    from shop.models import Item as Order
    Order.objects.all()
def b():
    import shop.models
    shop.models.Item.objects.all()
def c():
    from shop import models as m
    m.Order.objects.all()
    m.Order(x=1).save()
    def inner():
        m.Item.objects.all()
def d():
    from shop.models import ParcelQuery as Late
    Late.objects.all()
def e():
    Late.objects.all()
`, want: []string{"a read items extracted", "b read items extracted", "c read orders extracted", "c write orders extracted",
			"inner read items extracted"}, miss: map[string]int{"unknown_model": 1}},
		{name: "a name that may be something unseen", code: `
try:
    from vendor import Fancy
except ImportError:
    Fancy = Order
if X:
    Made = Item
else:
    Made = build()
def a():
    Fancy.objects.all()
    Made.objects.all()
`, want: []string{"a read items ambiguous/2", "a read orders ambiguous/2"}},
		{name: "unattached reasons", code: `
from vendor.models import Ghost
def a(model):
    Ghost.objects.all()
    model.objects.filter(x=1)
    self.model.objects.filter(x=1)
    Base.objects.all()
    Odd.objects.create()
    Odd().save()
    bag.objects.append(1)
`, miss: map[string]int{"unknown_model": 3, "abstract_model": 1, "no_table_name": 2}},
		{name: "managers that are not Django's plain one", code: `
def a():
    Parcel.objects.filter(x=1).delete()
def b():
    Parcel.objects.open()
def c():
    Parcel.plain.create()
def d():
    Parcel.fast.all()
def e():
    Parcel.mixed.all()
def f():
    Parcel.size.all()
def g():
    Parcel.objects.get(id=1).delete()
def h():
    Order.objects.custom().delete()
def i():
    Parcel._default_manager.all()
    Order._default_manager.all()
def j():
    parcel = Parcel.objects.first()
    parcel.save()
`, want: []string{"a write parcels extracted", "b read parcels inferred", "c write parcels extracted",
			"d read parcels extracted", "e read parcels extracted", "g write parcels extracted",
			"h reference orders inferred", "i read parcels extracted", "i read orders extracted",
			"j read parcels extracted", "j write parcels inferred"}},
		{name: "conditional expressions", code: `
def a(flag):
    (Order if flag else Item).objects.create()
def b(flag):
    qs = Order.objects.all() if flag else None
    qs.delete()
`, want: []string{"a write items ambiguous/2", "a write orders ambiguous/2", "b write orders inferred"}},
	})
}

func TestDjangoInsideModels(t *testing.T) {
	files := parsePy(t, src{"shop/models.py", importModels + `
class Base(models.Model):
    class Meta:
        abstract = True
    def touch(self):
        self.save()
        super().save()
    @classmethod
    def any(cls):
        return cls.objects.all()
class Order(Base):
    class Meta:
        db_table = "orders"
    @classmethod
    def make(cls):
        cls.objects.create()
        cls().save()
    @staticmethod
    def static(self):
        self.save()
    def close(self):
        self.__class__.objects.count()
        type(self).objects.count()
        self.save()
        self.helper.save()
        def later():
            self.delete()
    def save(self, *args):
        super().save(*args)
    def delete(self):
        super(Order, self).delete()
        super().clean()
class Mixin:
    def close(self):
        self.save()
        super().save()
class Outer(models.Model):
    class Form:
        def go(self):
            self.save()
`})
	res := RecogniseModels(files, 3)
	want := []string{
		"Order.close read orders inferred", "Order.close read orders inferred", "Order.close write orders inferred",
		"Order.delete write orders inferred", "Order.later write orders inferred",
		"Order.make write orders inferred", "Order.make write orders inferred", "Order.save write orders inferred",
	}
	if got := accessRows(files, res); !slices.Equal(got, want) {
		t.Errorf("accesses\n got  %q\n want %q", got, want)
	}
	if want := map[string]int{"abstract_model": 3}; !reflect.DeepEqual(res.Unattached, want) {
		t.Errorf("unattached = %v, want %v", res.Unattached, want)
	}
}

func TestDjangoInstanceWrites(t *testing.T) {
	runAccessCases(t, []accessCase{
		{name: "built here", code: `
def a():
    order = Order(x=1)
    order.total = 3
    order.save()
def b():
    Order(x=1).save()
async def c():
    order = Invoice()
    await order.asave()
    await order.adelete()
def d():
    order = Order.objects.model(x=1)
    order.save()
`, want: []string{"a write orders inferred", "b write orders extracted", "c write shop_invoice inferred",
			"c write shop_invoice inferred", "d write orders inferred"}},
		{name: "taken from a query", code: `
def a():
    order = Order.objects.get(id=1)
    order.save()
def b():
    qs = Item.objects.filter(x=1)
    item = qs.first()
    item.delete()
def c():
    order, created = Order.objects.get_or_create(x=1)
    order.save()
def d():
    order = Order.objects.create()
    order.save()
def e():
    order = Order.objects.all()[0]
    order.save()
def f():
    pair = Order.objects.update_or_create(x=1)
    pair[0].save()
`, want: []string{"a read orders extracted", "a write orders inferred", "b read items inferred",
			"b write items inferred", "c readwrite orders extracted", "c write orders inferred",
			"d write orders extracted", "d write orders inferred", "e read orders extracted", "e write orders inferred",
			"f readwrite orders extracted", "f write orders inferred"}},
		{name: "loops and comprehensions", code: `
def a():
    for order in Order.objects.filter(x=1):
        order.save()
def b():
    qs = Item.objects.all()
    [item.delete() for item in qs.iterator()]
def c():
    for order in Order.objects.values("id"):
        order.save()
def d():
    for order in Order.objects.in_bulk([1]):
        order.save()
def e():
    for order in Order.objects.values_list("id").distinct():
        order.save()
def f():
    for order in Order.objects.bulk_create(rows):
        order.save()
`, want: []string{"a read orders extracted", "a write orders inferred", "b read items inferred",
			"b write items inferred", "c read orders extracted", "d read orders extracted", "e read orders extracted",
			"f write orders extracted", "f write orders inferred"}},
		{name: "declared types", code: `
from typing import Optional, Union
def a(order: Order):
    order.save()
def b(order: "Optional[Order]" = None):
    order.delete()
def c(thing: Order | Item):
    thing.save()
def d():
    order: Order = load()
    order.save()
def e(orders: list[Order]):
    orders.save()
def f(*orders: Order):
    orders.save()
def g(thing: Union[Order, Tool]):
    thing.save()
def h(order: Order):
    def inner():
        order.save()
def i(Order: Order):
    Order.save()
`, want: []string{"a write orders inferred", "b write orders inferred", "c write items ambiguous/2", "c write orders ambiguous/2",
			"d write orders inferred", "inner write orders inferred", "i write orders inferred"},
			miss: map[string]int{"unknown_instance": 1}},
		{name: "bindings that disagree", code: `
def a(flag):
    x = Order()
    if flag:
        x = Item()
    x.save()
def b(x):
    if not x:
        x = Order()
    x.save()
def c():
    x = Order.objects.filter(a=1)
    x = x.first()
    x.save()
def d():
    x = None
    x = Order()
    x.save()
def e():
    x = Order()
    x = load()
    x.save()
def f():
    global x
    x = Order()
    x.save()
`, want: []string{"a write items ambiguous/2", "a write orders ambiguous/2", "c read orders inferred",
			"c write orders inferred", "d write orders inferred"}, miss: map[string]int{"unknown_instance": 3}},
		{name: "no model at all", code: `
order = Order()
def a(form, x: Tool):
    form.save()
    x.save()
    load().save()
    self.thing.save()
    order.save()
    Order.save(x)
`},
		{name: "above the cap", code: `
def a(x: Order | Item | Invoice | Parcel):
    x.save()
def b(x: Order | Item | Invoice):
    x.save()
`, want: []string{"b write items ambiguous/3", "b write orders ambiguous/3", "b write shop_invoice ambiguous/3"},
			miss: map[string]int{"too_many_models": 1}},
	})
}

func TestDjangoUserAccesses(t *testing.T) {
	member := src{"users/models.py", importModels + "class Member(models.Model):\n    class Meta:\n        db_table = \"members\"\n"}
	views := src{"shop/views.py", `
from django.conf import settings
from django.contrib.auth import get_user_model
from django.contrib import auth
from django.contrib.auth.models import AnonymousUser
User = get_user_model()
def a():
    User.objects.filter(x=1)
def b():
    get_user_model().objects.create_user("x")
def c(user: settings.AUTH_USER_MODEL):
    user.save()
def d(user: User | AnonymousUser):
    user.save()
def e():
    auth.get_user_model().objects.get(id=1)
def f():
    U = get_user_model()
    U().save()
`}
	other := src{"shop/other.py", "from shop.views import User\ndef g():\n    User.objects.all()\n"}
	direct := src{"shop/direct.py", "from django.contrib.auth.models import User, Group\ndef h(g: Group):\n    User.objects.all()\n"}
	rowsOf := func(table string) []string {
		return []string{"a read " + table + " inferred", "c write " + table + " inferred", "d write " + table + " inferred",
			"e read " + table + " inferred", "f write " + table + " inferred", "g read " + table + " inferred"}
	}
	for _, tt := range []struct {
		name   string
		in     []src
		want   []string
		models []string
		miss   map[string]int
	}{
		{"Django's user", []src{views, other}, append(rowsOf("auth_user"), "b write auth_user inferred"),
			[]string{"django.contrib.auth.models.User auth_user builtin"}, map[string]int{}},
		{"a configured one", []src{member, views, other, {"conf/settings.py", `AUTH_USER_MODEL = "users.Member"`}},
			append(rowsOf("members"), "b reference members inferred"),
			[]string{"users.models.Member members explicit"}, map[string]int{}},
		{"a built-in named by the code", []src{direct}, []string{"h read auth_user extracted"},
			[]string{"django.contrib.auth.models.User auth_user builtin"}, map[string]int{}},
		{"an unknown configured one", []src{{"conf/settings.py", `AUTH_USER_MODEL = "gone.Member"`}, other, views},
			[]string{}, []string{}, map[string]int{"unknown_model": 4}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			files := parsePy(t, tt.in...)
			res := RecogniseModels(files, 3)
			sort.Strings(tt.want)
			if got := accessRows(files, res); !slices.Equal(got, tt.want) {
				t.Errorf("accesses\n got  %q\n want %q", got, tt.want)
			}
			if got := modelRows(res); !slices.Equal(got, tt.models) {
				t.Errorf("models = %q, want %q", got, tt.models)
			}
			if !reflect.DeepEqual(res.Unattached, tt.miss) {
				t.Errorf("unattached = %v, want %v", res.Unattached, tt.miss)
			}
		})
	}
}

// The managers Django gives its own models keep their directions on the
// member's models that use them.
func TestDjangoOwnManagers(t *testing.T) {
	files := parsePy(t, src{"people/models.py", importModels + `
from django.contrib.auth.models import AbstractUser, UserManager
from vendor import LibModel
class Member(AbstractUser):
    class Meta:
        db_table = "members"
class Guest(models.Model):
    objects = UserManager()
    class Meta:
        db_table = "guests"
class Odd(LibModel, models.Model):
    class Meta:
        db_table = "odd"
class Renamed(models.Model):
    objects = models.Manager()
    class Meta:
        db_table = "renamed"
        base_manager_name = "objects"
def f():
    Member.objects.create_user("x")
    Guest.objects.get_by_natural_key("x")
    Member.objects.normalize_email("x")
    Odd.objects.all()
    Renamed._base_manager.all()
    Renamed.objects.all()
`})
	want := []string{"f read guests extracted", "f read renamed extracted", "f reference odd inferred",
		"f reference renamed inferred", "f write members extracted"}
	if got := accessRows(files, RecogniseModels(files, 3)); !slices.Equal(got, want) {
		t.Errorf("accesses\n got  %q\n want %q", got, want)
	}
}

// Each question has maxVisits steps. A name found within them is found
// whatever was asked before; one beyond them is unseen, never guessed.
func TestDjangoManyWildcards(t *testing.T) {
	for n, want := range map[int]int{maxVisits / 4: 1, maxVisits: 0} {
		in := []src{{"shop/models.py", shopModels},
			{"pkg/__init__.py", "from shop.models import *\n" + lines(n, "from lib.m# import *\n")},
			{"shop/a.py", "from pkg import Order\nOrder.objects.all()\n"},
			{"shop/b.py", "def f():\n    from pkg import Order\n    Order.objects.all()\n"}}
		for range 2 {
			res := RecogniseModels(parsePy(t, in...), 3)
			if len(res.Accesses) != 2*want || res.Unattached[missUnknownModel] != 2-2*want {
				t.Errorf("%d wildcards: accesses %v, unattached %v", n, res.Accesses, res.Unattached)
			}
			slices.Reverse(in)
		}
	}
}

// A name nobody can follow to its end says nothing of the file that asks: not
// of its own variable of that name, and not to the next file that imports the
// same.
func TestDjangoUnfinishedNameIsShared(t *testing.T) {
	use := "def f():\n    from hub import User\n    User.objects.all()\n"
	a := src{"shop/a.py", "from django.contrib.auth import get_user_model\nUser = get_user_model()\n" + use}
	b := src{"shop/b.py", use}
	for name, hub := range map[string][]src{
		"past the budget": {{"hub/__init__.py", lines(2*maxVisits, "from lib.m# import *\n")}},
		"a cycle":         {{"hub/__init__.py", "from loop import User\n"}, {"loop.py", "from hub import User\n"}},
	} {
		for order, in := range map[string][]src{"a, b": {a, b}, "b, a": {b, a}} {
			res := RecogniseModels(parsePy(t, append(in, hub...)...), 3)
			if len(res.Accesses) != 0 || res.Unattached[missUnknownModel] != 2 {
				t.Errorf("%s, files %s: accesses %v, unattached %v", name, order, res.Accesses, res.Unattached)
			}
		}
	}
}

// A package of many model modules, each with the names of a base module that
// has those of Django, keeps its names.
func TestDjangoLargePackage(t *testing.T) {
	for n, want := range map[int]int{250: 1, 400: 0} {
		in := []src{{"pkg/__init__.py", lines(n, "from pkg.m# import *\n") + "from pkg.orders import *\n"},
			{"pkg/base.py", "from django.db.models import *\n"}, {"pkg/orders.py", shopModels},
			{"shop/views.py", "from pkg import Order\nOrder.objects.all()\n"}}
		for i := range n {
			in = append(in, src{fmt.Sprintf("pkg/m%d.py", i), "from pkg.base import *\n"})
		}
		if res := RecogniseModels(parsePy(t, in...), 3); len(res.Accesses) != want {
			t.Errorf("%d modules: accesses %v, unattached %v, want %d", n, res.Accesses, res.Unattached, want)
		}
	}
}

// The imports one scope has for one name are bounded.
func TestDjangoManyImportsOfOneName(t *testing.T) {
	code := func(n int) string {
		return "def f():\n" + lines(n, "    from lib.m# import Order\n") + "    from shop.models import Order\n    Order.objects.all()\n"
	}
	for n, want := range map[int]string{maxImports - 1: "f read orders ambiguous/2", maxImports: ""} {
		files := parsePy(t, src{"shop/models.py", shopModels}, src{"shop/views.py", code(n)})
		res := RecogniseModels(files, 3)
		if got := strings.Join(accessRows(files, res), "; "); got != want {
			t.Errorf("%d imports: %q, want %q", n, got, want)
		}
	}
}

func TestDjangoAccessProjects(t *testing.T) {
	order := importModels + "class Order(models.Model):\n    class Meta:\n        db_table = \"%s\"\n"
	use := "from shop.models import Order\ndef f():\n    Order.objects.create()\n"
	for _, tt := range []struct {
		name string
		in   []src
		want []string
		miss map[string]int
	}{
		{"defined in another project", []src{{"a:shop/models.py", fmt.Sprintf(order, "x")}, {"b:jobs/run.py", use}},
			[]string{"f write x extracted"}, map[string]int{}},
		{"two projects, two tables", []src{{"a:shop/models.py", fmt.Sprintf(order, "x")}, {"b:shop/models.py", fmt.Sprintf(order, "y")}, {"c:jobs/run.py", use}},
			[]string{"f write x ambiguous/2", "f write y ambiguous/2"}, map[string]int{}},
		{"two projects, one table", []src{{"a:shop/models.py", fmt.Sprintf(order, "x")}, {"b:shop/models.py", fmt.Sprintf(order, "x")}, {"c:jobs/run.py", use}},
			[]string{"f write x extracted"}, map[string]int{}},
		{"tests and migrations", []src{{"shop/models.py", fmt.Sprintf(order, "x")}, {"tests/test_run.py", use}, {"shop/migrations/0002_fill.py", use}},
			[]string{}, map[string]int{}},
		{"another member's model", []src{{"jobs/run.py", use}}, []string{}, map[string]int{"unknown_model": 1}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			files := parsePy(t, tt.in...)
			res := RecogniseModels(files, 3)
			if got := accessRows(files, res); !slices.Equal(got, tt.want) {
				t.Errorf("accesses\n got  %q\n want %q", got, tt.want)
			}
			if !reflect.DeepEqual(res.Unattached, tt.miss) {
				t.Errorf("unattached = %v, want %v", res.Unattached, tt.miss)
			}
			slices.Reverse(files)
			if rev := RecogniseModels(files, 3); !reflect.DeepEqual(rev, res) {
				t.Errorf("the files in reverse order give\n%+v, want\n%+v", rev, res)
			}
		})
	}
}

func TestDjangoAccessLine(t *testing.T) {
	files := parsePy(t, src{"shop/models.py", shopModels}, src{"shop/views.py", shopImports + `
def f():
    return (
        Order.objects
        .filter(x=1)
        .delete()
    )
`})
	want := []TableAccess{{File: "shop/views.py", FromSymbol: 0, Line: 7, Table: "orders", Direction: DirWrite, Class: ClassExtracted}}
	if got := RecogniseModels(files, 3).Accesses; !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// A variable that holds a query set continues its chain: one access, at the
// end of the chain (FR-007).
func TestDjangoContinuedQueries(t *testing.T) {
	runAccessCases(t, []accessCase{
		{name: "the start is no access of its own", code: `
def a():
    qs = Order.objects.filter(x=1)
    qs.delete()
def b():
    qs = Order.objects.filter(x=1)
    return qs
def c():
    qs = Order.objects.filter(x=1)
    if qs.exists():
        qs.delete()
def d():
    qs = Order.objects.filter(x=1)
    qs.first().delete()
def e():
    qs = Order.objects.filter(x=1)[:5]
    qs.count()
def f():
    qs = Order.objects.filter(x=1)
    return qs.query
`, want: []string{"a write orders inferred", "b read orders extracted", "c read orders inferred", "c write orders inferred",
			"d write orders inferred", "e read orders inferred", "f read orders extracted"}},
		{name: "an instance ends the chain", code: `
def a():
    order = Order.objects.get(id=1)
    order.save()
def b():
    order = Order.objects.filter(x=1)[0]
    order.save()
def c(i):
    order = Order.objects.all()[i - 1]
    order.save()
`, want: []string{"a read orders extracted", "a write orders inferred", "b read orders extracted", "b write orders inferred",
			"c read orders extracted", "c write orders inferred"}},
		{name: "a loop runs the query", code: `
def a():
    qs = Order.objects.all()
    for order in qs:
        order.total()
    qs.delete()
def b():
    qs = Order.objects.all()
    ids = [o.id for o in qs]
    qs.update(x=1)
def c():
    qs = Order.objects.all()
    qs = qs.exclude(y=1)
    for order in qs:
        order.save()
def d():
    qs = Order.objects.all()
    qs = qs.exclude(id__in=[o.id for o in qs])
    qs.delete()
`, want: []string{"a read orders extracted", "a write orders inferred", "b read orders extracted", "b write orders inferred",
			"c read orders extracted", "c read orders inferred", "c write orders inferred",
			"d read orders extracted", "d read orders inferred", "d write orders inferred"}},
		{name: "a loop that unpacks rows", code: `
def a():
    qs = Order.objects.values_list("a", "b")
    for a, b in qs:
        pass
    qs.update(x=1)
def b():
    qs = Order.objects.values_list("a", "b")
    pairs = {a: b for a, b in qs}
    qs.update(x=1)
async def c():
    qs = Order.objects.values_list("a", "b")
    async for a, b in qs:
        pass
    await qs.aupdate(x=1)
`, want: []string{"a read orders extracted", "a write orders inferred", "b read orders extracted", "b write orders inferred",
			"c read orders extracted", "c write orders inferred"}},
		{name: "a variable used bare", code: `
def a():
    qs = Order.objects.all()
    rows = list(qs)
    qs.delete()
def b():
    qs = Order.objects.all()
    send(key=qs)
    qs.delete()
def c():
    qs = Order.objects.all()
    if qs:
        qs.delete()
def d():
    qs = Order.objects.all()
    qs.delete()
    return qs
def e():
    qs = Order.objects.all()
    def inner():
        return list(qs)
    qs.delete()
def f():
    qs = Order.objects.all()
    first = qs[0]
    qs.delete()
def g():
    qs = Order.objects.all()
    qs.delete()
def h(qs):
    return list(qs)
`, want: []string{"a read orders extracted", "a write orders inferred", "b read orders extracted", "b write orders inferred",
			"c read orders extracted", "c write orders inferred", "d read orders extracted", "d write orders inferred",
			"e read orders extracted", "e write orders inferred", "f read orders extracted", "f write orders inferred",
			"g write orders inferred"}},
		{name: "a variable bound to itself, or to another", code: `
def a(x):
    qs = Order.objects.all()
    qs = qs.exclude(y=1)
    if x:
        qs = qs.filter(z=1)
    qs.delete()
def b(x):
    qs = Order.objects.all()
    qs = qs.exclude(y=1)
    qs = qs.filter(z=1)
    return qs
def c():
    first = Order.objects.all()
    second = first
    second.delete()
def d():
    first = Order.objects.all()
    second = first
    for order in second:
        pass
    second.delete()
def e():
    qs = Order.objects.all()
    late = qs.filter(x=1)
    late.update(x=2)
`, want: []string{"a write orders inferred", "b read orders extracted", "b read orders inferred", "b read orders inferred",
			"c read orders extracted", "c write orders inferred", "d read orders extracted", "d write orders inferred", "e write orders inferred"}},
		{name: "a query written after the use", code: `
def a():
    qs = Order.objects.all()
    qs.count()
    qs = Order.objects.filter(x=1)
    qs = None
`, want: []string{"a read orders inferred", "a read orders extracted"}},
		{name: "another function's use is its own", code: `
def a():
    qs = Order.objects.all()
    def inner():
        qs.delete()
`, want: []string{"a read orders extracted", "inner write orders inferred"}},
		{name: "a choice of queries", code: `
def a(z):
    (Order.objects.all() if z else Item.objects.all()).delete()
def b(z):
    qs = Order.objects.all()
    (qs if z else Order.objects.none()).delete()
def c(z):
    qs = Order.objects.all() if z else Item.objects.all()
    qs.delete()
`, want: []string{"a write items ambiguous/2", "a write orders ambiguous/2", "b read orders extracted", "b write orders inferred",
			"c write items ambiguous/2", "c write orders ambiguous/2"}},
		{name: "a use nobody can attach takes nothing away", code: `
def a(qs):
    if not qs:
        qs = Order.objects.all()
    qs.delete()
def b(qs):
    if not qs:
        qs = Order.objects.all()
    late = qs.filter(x=1)
    late.delete()
`, want: []string{"a read orders extracted", "b read orders extracted"}, miss: map[string]int{"unknown_model": 2}},
	})
}

func TestDjangoModelBehindAName(t *testing.T) {
	runAccessCases(t, []accessCase{
		{name: "built-in types in a union", code: `
def a(o: Order | int):
    o.save()
def b(o: Order | str | None):
    o.save()
def c(o: Order | list):
    o.save()
`, want: []string{"a write orders inferred", "b write orders inferred"}, miss: map[string]int{"unknown_instance": 1}},
		{name: "a declared variable", code: `
def a(x):
    o: Order
    if x:
        o = load()
    else:
        o = make()
    o.save()
def b():
    o: Order = load()
    o = make()
    o.save()
def c():
    o: Order
    o = Item()
    o.save()
def d():
    o: Tool
    o = load()
    o.save()
`, want: []string{"a write orders inferred", "b write orders inferred", "c write items ambiguous/2", "c write orders ambiguous/2"}},
		{name: "a default value", code: `
def a(o=Order()):
    o.save()
def b(qs=Order.objects.all()):
    qs.delete()
def c(o=None):
    o.save()
`, want: []string{"- read orders extracted"}, miss: map[string]int{"unknown_instance": 1, "unknown_model": 1}},
		{name: "a model known from a variable, here or elsewhere", code: `
from shop.names import Alias, Reexported, Account
Here = Order
def a():
    Alias.objects.all()
    Alias(x=1).save()
def b():
    Here.objects.all()
def c():
    from shop.names import Alias as Inner
    Inner.objects.all()
def d():
    Reexported.objects.all()
def e():
    Account.objects.all()
`, want: []string{"a read orders inferred", "a write orders inferred", "b read orders inferred", "c read orders inferred",
			"d read orders extracted", "e read auth_user inferred"}},
	}, src{"shop/names.py", "from shop.models import Order as Reexported\nfrom django.contrib.auth.models import User\nAlias = Reexported\nAccount = User\n"})

	files := parsePy(t, src{"shop/models.py", shopModels + `
def build():
    class Order(models.Model):
        class Meta:
            db_table = "inner"
    Order.objects.create()
def f():
    Order.objects.all()
`}, src{"shop/views.py", shopImports + "def g():\n    Order.objects.all()\n"})
	want := []string{"build write inner extracted", "f read orders extracted", "g read orders extracted"}
	if got := accessRows(files, RecogniseModels(files, 3)); !slices.Equal(got, want) {
		t.Errorf("a class inside a function\n got  %q\n want %q", got, want)
	}
}

// Two functions that happen to share a name, a global statement, and a name
// only a class body binds.
func TestDjangoScopes(t *testing.T) {
	runAccessCases(t, []accessCase{
		{name: "one function's names are not another's", code: `
def a():
    x = Order()
    x.save()
def b():
    x = Item()
    x.save()
`, want: []string{"a write orders inferred", "b write items inferred"}},
		{name: "global in one function leaves others alone", code: `
def a():
    global x
    x = Order()
    x.save()
def b():
    x = Item()
    x.save()
`, want: []string{"b write items inferred"}, miss: map[string]int{"unknown_instance": 1}},
		{name: "nonlocal reaches the function around", code: `
def a():
    x = Order()
    def inner():
        nonlocal x
        x = load()
    x.save()
`, miss: map[string]int{"unknown_instance": 1}},
		{name: "a class body's names stay in it", code: `
class View:
    Order = Item
    rows = Order.objects.all()
    def get(self):
        Order.objects.count()
`, want: []string{"View read items inferred", "View.get read orders extracted"}},
		{name: "a model inside a function", code: `
from django.db import models
def a():
    class Local(models.Model):
        class Meta:
            db_table = "local"
    Local.objects.create()
def b():
    Local.objects.create()
`, want: []string{"a write local extracted"}, miss: map[string]int{"unknown_model": 1}},
	})
}

// lines repeats a line n times, "#" standing for the count.
func lines(n int, line string) string {
	var b strings.Builder
	for i := range n {
		b.WriteString(strings.ReplaceAll(line, "#", fmt.Sprint(i)))
	}
	return b.String()
}

// hostileShapes are sources that make a careless reader's work quadratic.
var hostileShapes = map[string]func(n int) []src{
	"functions importing one name through many wildcards": func(n int) []src {
		return []src{{"pkg/__init__.py", lines(n, "from lib.m# import *\n")},
			{"shop/views.py", lines(n, "def f#():\n    from pkg import Order\n    Order.objects.all()\n")}}
	},
	"many names through many wildcards": func(n int) []src {
		return []src{{"pkg/__init__.py", lines(n, "from lib.m# import *\n")},
			{"shop/views.py", lines(n, "from pkg import N#\nN#.objects.all()\n")}}
	},
	"many wildcards inside the member": func(n int) []src {
		return []src{{"pkg/__init__.py", strings.Repeat("from pkg.m0 import *\n", 1) + lines(n, "from pkg.m# import *\n")},
			{"pkg/m0.py", lines(n, "from lib.x import K#\n")}, {"pkg/m1.py", "x = 1\n"},
			{"shop/views.py", lines(n, "from pkg import N#\nN#.objects.all()\n")}}
	},
	"one name imported many times in one function": func(n int) []src {
		return []src{{"shop/views.py", "def f():\n" + lines(n, "    from m# import Order\n") + lines(n, "    Order.x#.all()\n")}}
	},
	"the user model bound many times": func(n int) []src {
		return []src{{"shop/conf.py", "from django.contrib.auth import get_user_model\n" + lines(n, "User = get_user_model()\n")},
			{"shop/views.py", lines(n, "def f#():\n    from shop.conf import User\n    User.objects.all()\n")}}
	},
	"one class declared many times": func(n int) []src {
		return []src{{"shop/many.py", importModels + lines(n, "if X:\n    class A(models.Model): pass\n")},
			{"shop/views.py", lines(n, "def f#():\n    from shop.many import A\n    A.objects.all()\n")}}
	},
	"a name of many bindings used often": func(n int) []src {
		return []src{{"shop/views.py", shopImports + "def f():\n" + lines(n, "    from shop.models import Order as O\n") +
			lines(n, "    O.objects.all()\n")}}
	},
	"aliases of aliases": func(n int) []src {
		return []src{{"shop/names.py", shopImports + lines(n, "A = B#\nB# = C\nC = D#\n")},
			{"shop/views.py", lines(n, "def f#():\n    from shop.names import A\n    A.objects.all()\n")}}
	},
	"one variable bound and used often": func(n int) []src {
		return []src{{"shop/views.py", shopImports + "def f():\n" + lines(n, "    qs = Order.objects.all()\n    qs.delete()\n    for o in qs: pass\n")}}
	},
	"a chain of variables": func(n int) []src {
		return []src{{"shop/views.py", shopImports + "def f():\n    v0 = Order.objects.all()\n" +
			lines(n, "    w# = v#.filter() if x else v#.exclude()\n    v# = w#\n    v0 = v#\n")}}
	},
	"the chain asked from its end": func(n int) []src {
		var b strings.Builder
		for i := n; i > 0; i-- {
			fmt.Fprintf(&b, "    v%d = v%d.filter() if x else v%d.exclude()\n", i, i-1, i-1)
		}
		return []src{{"shop/views.py", shopImports + "def f():\n" + b.String() + "    v0 = Order.objects.all()\n"}}
	},
	"many functions": func(n int) []src {
		return []src{{"shop/views.py", shopImports + lines(n, "def f(a, b: Order):\n    a.save()\n    b.save()\n")}}
	},
	"continued queries": func(n int) []src {
		return []src{{"shop/views.py", shopImports + "def f():\n" +
			lines(n, "    a# = Order.objects.all()\n    b# = a# if x else Order.objects.none()\n    b#.delete()\n    qs = Order.objects.all()\n    qs = qs.exclude()\n    c = qs\n    for o in c: pass\n")}}
	},
	"many models with one manager whose method is long": func(n int) []src {
		return []src{{"shop/big.py", importModels + "class M(models.Manager):\n    def long(self):\n" + lines(n, "        self.filter(x=#)\n") +
			lines(n, "class M#(models.Model):\n    objects = M()\n")},
			{"shop/views.py", lines(n, "from shop.big import M#\nM#.objects.long()\n")}}
	},
	"a method that calls the next": func(n int) []src {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, "    def m%d(self):\n        return self.m%d()\n", i, i+1)
		}
		return []src{{"shop/big.py", importModels + "class M(models.Manager):\n" + b.String() + "class A(models.Model):\n    objects = M()\n"},
			{"shop/views.py", "from shop.big import A\n" + lines(n, "A.objects.m#()\n")}}
	},
	"methods that call many others": func(n int) []src {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, "    def m%d(self):\n", i)
			for j := range 8 {
				fmt.Fprintf(&b, "        x%d = self.m%d()\n", j, (i*7+j*31+1)%n)
			}
			b.WriteString("        return x0 if y else x1\n")
		}
		return []src{{"shop/big.py", importModels + "class M(models.Manager):\n" + b.String() + "class A(models.Model):\n    objects = M()\n"},
			{"shop/views.py", "from shop.big import A\n" + lines(n, "A.objects.m#().delete()\n")}}
	},
	"managers deriving from one another": func(n int) []src {
		var b strings.Builder
		b.WriteString(importModels + "class M0(models.Manager):\n    def last(self):\n        return self.all()\n")
		for i := range n {
			fmt.Fprintf(&b, "class M%d(M%d):\n    def get_queryset(self):\n        return super().get_queryset().filter()\n", i+1, i)
			fmt.Fprintf(&b, "class A%d(models.Model):\n    objects = M%d()\n", i, i)
		}
		return []src{{"shop/big.py", b.String()}, {"shop/views.py", lines(n, "from shop.big import A#\nA#.objects.filter().last()\nA#.objects.last()\n")}}
	},
	"instances of many models with one long method": func(n int) []src {
		return []src{{"shop/big.py", importModels + "class Base(models.Model):\n    class Meta:\n        abstract = True\n    def long(self):\n" +
			lines(n, "        self.f#()\n") + "        self.save()\n" + lines(n, "class M#(Base): pass\n")},
			{"shop/views.py", lines(n, "from shop.big import M#\nM#().long()\n")}}
	},
	"managers with alternatives": func(n int) []src {
		return []src{{"shop/big.py", importModels + "if X:\n    class M(models.Manager): pass\nelse:\n    class M(models.Manager):\n        x = 1\n" +
			lines(n, "class M#(M):\n    def f(self):\n        return self.g#().h#()\nclass A#(models.Model):\n    objects = M#()\n")},
			{"shop/views.py", lines(n, "from shop.big import A#\nA#.objects.f()\nA#.objects.g#()\n")}}
	},
	"super of other classes": func(n int) []src {
		return []src{{"shop/base.py", importModels + "class P(models.Manager): pass\n"}, {"shop/big.py", importModels + "from shop.base import P\nclass M(P):\n" +
			lines(n, "    def m#(self):\n        return super(P, self).all()"+strings.Repeat(".filter()", 8)+"\n") +
			"class A(models.Model):\n    objects = M()\n"}, {"shop/views.py", "from shop.big import A\n" + lines(n, "A.objects.m#()\n")}}
	},
	"query sets of either kind": func(n int) []src {
		const kinds = 6
		var b strings.Builder
		b.WriteString(importModels + lines(kinds, "class Q#(models.QuerySet):\n    x = 1\n") + "class M(models.Manager):\n")
		for level := range 3 {
			for i := range kinds {
				fmt.Fprintf(&b, "    def l%d_%d(self):\n", level, i)
				for j := range kinds {
					if level == 0 {
						fmt.Fprintf(&b, "        if x: return Q%d(self.model)\n", (i+j)%kinds)
					} else {
						fmt.Fprintf(&b, "        if x: return self.l%d_%d()\n", level-1, (i+j)%kinds)
					}
				}
			}
		}
		b.WriteString("    def long(self):\n        q = self.l2_0()\n" + strings.Repeat("        q"+strings.Repeat(".filter()", 5)+"\n", 20))
		b.WriteString(lines(n, "class A#(models.Model):\n    objects = M()\n"))
		return []src{{"shop/big.py", b.String()}, {"shop/views.py", lines(n, "from shop.big import A#\nA#.objects.long()\nA#.objects.l2_0().filter()\n")}}
	},
	"nested functions": func(n int) []src {
		var b strings.Builder
		for i := range 90 {
			fmt.Fprintf(&b, "%sdef f%d():\n%sOrder.objects.all()\n", strings.Repeat(" ", i), i, strings.Repeat(" ", i+1))
		}
		return []src{{"shop/views.py", shopImports + strings.Repeat(b.String(), n/90)}}
	},
}

// Work grows with the input: twice the code, about twice the steps, the
// resolution of names and methods included.
func TestDjangoAccessWorkIsLinear(t *testing.T) {
	// Each wildcard takes at least two steps, each statement of a method one:
	// a question that can has used up its budget at n already, and costs no
	// more at 2n.
	const n = 200
	small := limits{names: 2 * n, method: n}
	for name, shape := range hostileShapes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			work := func(n int) int {
				files := parsePy(t, append([]src{{"shop/models.py", shopModels}}, shape(n)...)...)
				r := newAccessReader(newLimitedIndex(files, small), 3)
				r.read()
				return r.work
			}
			once, twice := work(n), work(2*n)
			if once == 0 || twice > 2*once+once/4 {
				t.Errorf("work %d for %d, %d for %d", once, n, twice, 2*n)
			}
		})
	}
}

// What many callers ask is worked out once: the total for 300 of them stays
// under a fixed number, which it passes when any of the answers behind it (of
// a method's facts or effect, a lookup along the bases, an import, a query set
// of two kinds) is worked out for each caller again.
func TestDjangoAnswersAreShared(t *testing.T) {
	const n = 300
	var bases, steps strings.Builder
	for i := range 20 {
		fmt.Fprintf(&bases, "class M%d(M%d): pass\n", i+1, i)
		fmt.Fprintf(&steps, "    def s%d(self):\n        return self.filter(x=1)\n", i)
	}
	files := []src{
		{"shop/big.py", importModels + "class Q(models.QuerySet): pass\nclass M0(models.Manager):\n" + steps.String() +
			"    def long(self):\n" + lines(20, "        self.s#()\n") +
			"    def two(self):\n        return Q(self.model) if x else self.filter()\n" + bases.String() +
			"class M(M20):\n" + lines(n, "    def m#(self):\n        self.long()\n") + "class A(models.Model):\n    objects = M()\n    class Meta:\n        db_table = \"a\"\n"},
		{"shop/r0.py", "from shop.big import A\n"},
	}
	for i := range 6 {
		files = append(files, src{fmt.Sprintf("shop/r%d.py", i+1), fmt.Sprintf("from shop.r%d import A\n", i)})
	}
	for i := range n {
		files = append(files, src{fmt.Sprintf("shop/v%d.py", i),
			fmt.Sprintf("from shop.r6 import A\nA.objects.m%d()\nA.objects.long()\nA.objects.two()%s\n", i, strings.Repeat(".filter()", 20))})
	}
	r := newAccessReader(newDjangoIndex(parsePy(t, files...)), 3)
	r.read()
	if len(r.accesses) != 3*n {
		t.Errorf("%d accesses, want %d", len(r.accesses), 3*n)
	}
	const limit = 32_000
	if r.work > limit {
		t.Errorf("work %d, want at most %d", r.work, limit)
	}
}
