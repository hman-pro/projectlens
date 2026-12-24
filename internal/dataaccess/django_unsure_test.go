package dataaccess

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// base is a module defining an abstract model Base with the given Meta body.
func base(options ...string) string {
	return importModels + "class Base(models.Model):\n    class Meta:\n        abstract = True\n        " +
		strings.Join(options, "\n        ") + "\n"
}

// A table name is reported only when every reading of the source gives it.
func TestDjangoUnsureNames(t *testing.T) {
	order := func(imp string) string { return imp + "\nclass Order(Base):\n    pass\n" }
	const concrete = "class Order(models.Model):\n    class Meta:\n        db_table = %q\n"
	tests := []struct {
		name string
		in   []src
		want []string
	}{
		// I1
		{"models module inside a models package", []src{
			{"shop/models/models.py", importModels + "class A(models.Model): pass\n"},
			{"models/models.py", importModels + "class B(models.Model): pass\n"},
		}, []string{"models.models.B  unreadable", "shop.models.models.A shop_a default"}},

		// I2
		{"one base, two projects, two labels", []src{
			{"a:shared/base.py", base(`app_label = "one"`)}, {"b:shared/base.py", base(`app_label = "two"`)},
			{"c:shop/models.py", order("from shared.base import Base")},
		}, []string{"shop.models.Order  unreadable"}},
		{"one base, two projects, one label", []src{
			{"a:shared/base.py", base(`app_label = "one"`)}, {"b:shared/base.py", base(`app_label = "one"`)},
			{"c:shop/models.py", order("from shared.base import Base")},
		}, []string{"shop.models.Order one_order default"}},
		{"labels differ, table stated by both", []src{
			{"a:shared/base.py", base(`app_label = "one"`, `db_table = "t"`)}, {"b:shared/base.py", base(`app_label = "two"`, `db_table = "t"`)},
			{"c:shop/models.py", order("from shared.base import Base")},
		}, []string{"shop.models.Order t explicit"}},
		{"differing bases do not matter to an own Meta", []src{
			{"a:shared/base.py", base(`app_label = "one"`)}, {"b:shared/base.py", base(`app_label = "two"`)},
			{"c:shop/models.py", "from shared.base import Base\nclass Order(Base):\n    class Meta:\n        ordering = []\n"},
		}, []string{"shop.models.Order shop_order default"}},
		{"proxy of two parents", []src{
			{"a:shared/models.py", importModels + fmt.Sprintf(concrete, "p1")}, {"b:shared/models.py", importModels + fmt.Sprintf(concrete, "p2")},
			{"c:shop/models.py", "from shared.models import Order\nclass P(Order):\n    class Meta:\n        proxy = True\n"},
		}, []string{"shared.models.Order p1 explicit", "shared.models.Order p2 explicit", "shop.models.P  unreadable"}},
		{"proxy of two parents with one table", []src{
			{"a:shared/models.py", importModels + fmt.Sprintf(concrete, "p1")}, {"b:shared/models.py", importModels + fmt.Sprintf(concrete, "p1")},
			{"c:shop/models.py", "from shared.models import Order\nclass P(Order):\n    class Meta:\n        proxy = True\n"},
		}, []string{"shared.models.Order p1 explicit", "shared.models.Order p1 explicit", "shop.models.P p1 explicit"}},
		{"if/else base", []src{{"shop/models.py", importModels + `
if X:
    class Base(models.Model):
        class Meta:
            abstract = True
            db_table = "b1"
else:
    class Base(models.Model):
        class Meta:
            abstract = True
            db_table = "b2"
class Order(Base):
    pass
`}}, []string{"shop.models.Order  unreadable"}},
		{"if/else Meta", []src{{"shop/models.py", importModels + `
class Order(models.Model):
    if X:
        class Meta:
            db_table = "m1"
    else:
        class Meta:
            db_table = "m2"
class Same(models.Model):
    if X:
        class Meta:
            db_table = "s"
            ordering = []
    else:
        class Meta:
            db_table = "s"
class Half(models.Model):
    if X:
        class Meta:
            abstract = True
    else:
        class Meta:
            db_table = "h"
`}}, []string{"shop.models.Half  unreadable", "shop.models.Order  unreadable", "shop.models.Same s explicit"}},

		// I3
		{"constant with an import fallback", []src{{"shop/models.py", importModels + `
try:
    from local_conf import T
except ImportError:
    T = "fallback"
class Order(models.Model):
    class Meta:
        db_table = T
`}}, []string{"shop.models.Order  unreadable"}},
		{"constant with a fallback behind a re-export", []src{
			{"shop/compat.py", "try:\n    from local_conf import T\nexcept ImportError:\n    T = \"fallback\"\n"},
			{"shop/models.py", importModels + "from shop.compat import T\nclass Order(models.Model):\n    class Meta:\n        db_table = T\n"},
		}, []string{"shop.models.Order  unreadable"}},
		{"constant with a fallback for the member's own", []src{
			{"shop/conf.py", "T = \"real\"\nSAME = \"same\"\n"},
			{"shop/models.py", importModels + `
try:
    from shop.conf import T, SAME
except ImportError:
    T = "fallback"
    SAME = "same"
class Order(models.Model):
    class Meta:
        db_table = T
class Item(models.Model):
    class Meta:
        db_table = SAME
`}}, []string{"shop.models.Item same explicit", "shop.models.Order  unreadable"}},
		{"a definition hides a wildcard import", []src{{"shop/models.py", importModels + `
from local_conf import *
T = "orders"
class Order(models.Model):
    class Meta:
        db_table = T
`}}, []string{"shop.models.Order orders explicit"}},
		{"base with an import fallback", []src{{"shop/models.py", importModels + `
try:
    from vendor import Base
except ImportError:
    class Base(models.Model):
        class Meta:
            abstract = True
            app_label = "fallback"
class Order(Base):
    pass
class Item(Base):
    class Meta:
        db_table = "items"
class Line(Base):
    class Meta(Base.Meta):
        pass
`}}, []string{"shop.models.Item items explicit", "shop.models.Line  unreadable", "shop.models.Order  unreadable"}},
		{"a module named like a function its package imports", []src{
			{"shop/__init__.py", "from .names import names\n"},
			{"shop/names.py", "T = \"orders\"\ndef names(): pass\n"},
			{"shop/models.py", importModels + "from shop.names import T\nclass Order(models.Model):\n    class Meta:\n        db_table = T\n"},
		}, []string{"shop.models.Order orders explicit"}},

		// I4
		{"library base", []src{{"shop/models.py", importModels + `
from vendor import LibModel
class Base(models.Model):
    class Meta:
        abstract = True
        db_table = "base_t"
class A(LibModel, models.Model):
    pass
class B(LibModel, models.Model):
    class Meta:
        ordering = []
class C(LibModel, models.Model):
    class Meta(LibModel.Meta):
        pass
class D(LibModel, Base):
    pass
class E(Base, LibModel):
    pass
class F(models.Model, LibModel):
    pass
class Mixin(LibModel):
    pass
class G(Mixin, models.Model):
    pass
class H(A):
    pass
`}}, []string{"shop.models.A  unreadable", "shop.models.B shop_b default", "shop.models.C  unreadable",
			"shop.models.D  unreadable", "shop.models.E base_t explicit", "shop.models.F  unreadable",
			"shop.models.G  unreadable", "shop.models.H  unreadable"}},
		{"bases that carry no options", []src{{"shop/models.py", importModels + `
import abc
import enum
import typing as t
from abc import ABC
from typing import Generic, TypeVar
from django.contrib.auth.models import PermissionsMixin
from django.utils.functional import SimpleLazyObject
T = TypeVar("T")
class A(Generic[T], models.Model): pass
class B(ABC, models.Model): pass
class C(abc.ABC, t.Generic[T], models.Model): pass
class D(PermissionsMixin, models.Model): pass
class E(SimpleLazyObject, models.Model): pass
class F(object, models.Model): pass
class G(enum.Enum, dict, models.Model): pass
`}}, []string{"shop.models.A shop_a default", "shop.models.B shop_b default", "shop.models.C shop_c default",
			"shop.models.D shop_d default", "shop.models.E shop_e default", "shop.models.F shop_f default",
			"shop.models.G shop_g default"}},

		// M1
		{"C3 order", []src{{"shop/models.py", importModels + `
class A(models.Model):
    class Meta:
        abstract = True
        app_label = "a"
class B(models.Model):
    class Meta:
        abstract = True
        app_label = "b"
class P(A, B): pass
class Q(A): pass
class X(P, Q): pass
`}}, []string{"shop.models.P a_p default", "shop.models.Q a_q default", "shop.models.X a_x default"}},
		{"no C3 order", []src{{"shop/models.py", importModels + `
class A(models.Model):
    class Meta:
        abstract = True
        app_label = "a"
class B(A):
    class Meta:
        abstract = True
        app_label = "b"
class X(A, B): pass
`}}, []string{"shop.models.X b_x default"}},
		{"Meta diamond", []src{{"shop/models.py", importModels + `
class Root:
    db_table = "root"
class Left(Root): pass
class Right(Root):
    db_table = "right"
class X(models.Model):
    class Meta(Left, Right):
        pass
`}}, []string{"shop.models.X right explicit"}},

		// M2
		{"an abstract parent's Meta says abstract is off", []src{{"shop/models.py", importModels + `
class Mix:
    abstract = True
class Base(models.Model):
    class Meta:
        abstract = True
class Order(Base):
    class Meta(Base.Meta, Mix):
        pass
class Other(Base):
    class Meta(Mix, Base.Meta):
        pass
`}}, []string{"shop.models.Order shop_order default"}},

		{"parent whose abstract is computed", []src{{"shop/models.py", importModels + `
class Base(models.Model):
    class Meta:
        abstract = pick()
        app_label = "desk"
        db_table = "t"
class Order(Base):
    pass
class Item(Base):
    class Meta(Base.Meta):
        pass
class Line(Base):
    class Meta:
        db_table = "lines"
`}}, []string{"shop.models.Base  unreadable", "shop.models.Item  unreadable",
			"shop.models.Line lines explicit", "shop.models.Order  unreadable"}},
		{"parent whose Meta has too many ancestors", []src{{"shop/models.py", importModels + plainChain(200) + `
class Base(models.Model):
    class Meta(P199):
        abstract = True
        app_label = "desk"
class Order(Base):
    pass
`}}, []string{"shop.models.Base  unreadable", "shop.models.Order  unreadable"}},
		{"Meta extends that of the import its class replaces", []src{
			{"core/models.py", base(`app_label = "core"`)},
			{"shop/models.py", "from core.models import Base\nclass Base(Base):\n    class Meta(Base.Meta):\n        ordering = []\n"},
		}, []string{"shop.models.Base core_base default"}},

		// M3
		{"config below the app package", []src{
			{"backend/shop/config/apps.py", "from django.apps import AppConfig\nclass C(AppConfig):\n    name = \"shop\"\n    label = \"store\"\n"},
			{"backend/shop/models.py", importModels + "class A(models.Model): pass\n"},
		}, []string{"backend.shop.models.A store_a default"}},
		{"config inheriting from differing bases", []src{
			{"a:shared/apps.py", "from django.apps import AppConfig\nclass Base(AppConfig):\n    label = \"one\"\n"},
			{"b:shared/apps.py", "from django.apps import AppConfig\nclass Base(AppConfig):\n    label = \"two\"\n"},
			{"c:shop/apps.py", "from shared.apps import Base\nclass C(Base):\n    name = \"shop\"\n"},
			{"c:shop/models.py", importModels + "class A(models.Model): pass\n"},
		}, []string{"shop.models.A  unreadable"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := modelRows(RecogniseModels(parsePy(t, tt.in...), 5)); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

// plainChain is n plain classes P0.., each deriving from the one before.
func plainChain(n int) string {
	var b strings.Builder
	b.WriteString("class P0:\n    x = 1\n")
	for i := 1; i < n; i++ {
		fmt.Fprintf(&b, "class P%d(P%d):\n    x = 1\n", i, i-1)
	}
	return b.String()
}

// chain is n models, each deriving from the one before; meta is the Meta of
// each class, with %d for the parent's number.
func chain(n int, meta string) string {
	var b strings.Builder
	b.WriteString(importModels + "class C0(models.Model):\n    class Meta:\n        abstract = True\n")
	for i := 1; i < n; i++ {
		fmt.Fprintf(&b, "class C%d(C%d):\n    x = 1\n%s", i, i-1, strings.ReplaceAll(meta, "%d", fmt.Sprint(i-1)))
	}
	return b.String()
}

func sources(res ORMResult) map[string]int {
	out := map[string]int{}
	for _, m := range res.Models {
		out[m.NameSource]++
	}
	return out
}

// A class with more ancestors than maxAncestors is a model without a table
// name, never one with a guessed name.
func TestDjangoDeepChain(t *testing.T) {
	for name, meta := range map[string]string{
		"no Meta":       "",
		"Meta extended": "    class Meta(C%d.Meta):\n        abstract = True\n        app_label = \"desk\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			code := chain(1000, meta) + "class Last(C999): pass\nclass Early(C5): pass\n"
			got := map[string]string{}
			res := RecogniseModels(parsePy(t, src{"shop/models.py", code}), 5)
			for _, m := range res.Models {
				got[lastSegment(m.Model)] = m.Table + " " + m.NameSource
			}
			early := "shop_early default"
			if meta != "" {
				early = "desk_early default"
			}
			if got["Last"] != " unreadable" || got["Early"] != early {
				t.Errorf("Last %q, Early %q (%v)", got["Last"], got["Early"], sources(res))
			}
		})
	}
}

// Every class of a layer extends every class of the layer below: the paths
// between them multiply, the work must not.
func TestDjangoLayeredMeta(t *testing.T) {
	var b strings.Builder
	b.WriteString(importModels + "class M0_0:\n    x = 1\n")
	prev := []string{"M0_0"}
	for l := 1; l <= 9; l++ {
		var layer []string
		for i := range 8 {
			name := fmt.Sprintf("M%d_%d", l, i)
			fmt.Fprintf(&b, "class %s(%s):\n    x = 1\n", name, strings.Join(prev, ", "))
			layer = append(layer, name)
		}
		prev = layer
	}
	fmt.Fprintf(&b, "class Order(models.Model):\n    class Meta(%s):\n        pass\n", strings.Join(prev, ", "))
	ix := newDjangoIndex(parsePy(t, src{"shop/models.py", b.String()}))
	if got := refs(ix.models); !reflect.DeepEqual(got, []string{"shop/models.py shop.models.Order shop_order"}) {
		t.Errorf("models = %q", got)
	}
	line, complete := ancestors(ix, ix.models[0].cls.metas[0])
	if len(line) != 1+9*8+1 || !complete {
		t.Errorf("Meta has %d ancestors, complete %v; want 74, each once", len(line), complete)
	}
}

// Candidates multiply over the bases: beyond maxReadings nothing is sure.
func TestDjangoTooManyReadings(t *testing.T) {
	in := []src{{"z:shop/models.py", "from shared.base import Base\nclass Order(Base): pass\n"}}
	for i := range maxReadings {
		in = append(in, src{fmt.Sprintf("p%d:shared/base.py", i), base(`app_label = "one"`)})
	}
	if got := modelRows(RecogniseModels(parsePy(t, in...), 5)); !reflect.DeepEqual(got, []string{"shop.models.Order one_order default"}) {
		t.Errorf("at the bound: %q", got)
	}
	in = append(in, src{"q:shared/base.py", base(`app_label = "one"`)})
	if got := modelRows(RecogniseModels(parsePy(t, in...), 5)); !reflect.DeepEqual(got, []string{"shop.models.Order  unreadable"}) {
		t.Errorf("above the bound: %q", got)
	}
}

// ancestors is c and the member's classes it derives from, in resolution order.
func ancestors(ix *djangoIndex, c *pyClass) (line []*pyClass, complete bool) {
	a := newAccessReader(ix, 5).ancestry(c)
	return slices.DeleteFunc(slices.Clone(a.line), (*pyClass).isOutside), a.complete
}

func TestDjangoAncestors(t *testing.T) {
	ix := newDjangoIndex(parsePy(t, src{"shop/managers.py", `
from django.db.models import Manager
from vendor import LibManager
class A(Manager): pass
class B(A): pass
class C(A): pass
class D(B, C): pass
class E(LibManager, A): pass
if X:
    class F(A): pass
else:
    class F(Manager): pass
class G(F): pass
class Loop1(Loop2): pass
class Loop2(Loop1): pass
`}))
	fc := fileAt(ix, "shop/managers.py")
	for name, want := range map[string]string{
		"D": "D B C A true", "E": "E A false", "G": "G F A false", "Loop1": " false",
	} {
		c := ix.classesAt(fc, []string{name}).classes[0]
		line, complete := ancestors(ix, c)
		var names []string
		for _, a := range line {
			names = append(names, lastSegment(a.qual))
		}
		if got := strings.Join(names, " ") + fmt.Sprint(" ", complete); got != want {
			t.Errorf("ancestors of %s = %q, want %q", name, got, want)
		}
	}
	managers := ix.derives(func(q string) bool { return q == "django.db.models.Manager" })
	if len(managers) != 8 { // both F
		t.Errorf("%d classes derive from Manager, want 8", len(managers))
	}
}

// ambiguousRoot is n definitions of one abstract model Root, alike in all
// that matters to a table name.
func ambiguousRoot(n int) []string {
	out := []string{importModels}
	for range n {
		out = append(out, "if X:\n    class Root(models.Model):\n        class Meta:\n            abstract = True\n            app_label = \"desk\"\n")
	}
	return out
}

// The work one question may take is bounded in all its readings together, and
// an answer cut short is unreadable. What a question is given does not depend
// on the questions before it: classes written in reverse order, so asked in
// reverse order, get the same names.
func TestDjangoWorkIsBounded(t *testing.T) {
	deep := ambiguousRoot(32)
	parent := "Root"
	for i := range 500 {
		deep = append(deep, fmt.Sprintf("class C%d(%s):\n    x = 1\n", i, parent))
		parent = fmt.Sprintf("C%d", i)
	}
	wide := ambiguousRoot(2)
	all := []string{"Root"}
	for i := range 99 {
		wide = append(wide, fmt.Sprintf("class C%d(%s):\n    x = 1\n", i, strings.Join(all, ", ")))
		all = slices.Insert(all, 0, fmt.Sprintf("C%d", i)) // the latest first: C3 has an order
	}
	for i := range 20 {
		wide = append(wide, fmt.Sprintf("class Leaf%d(%s):\n    x = 1\n", i, strings.Join(all, ", ")))
	}
	for name, code := range map[string][]string{"deep chain": deep, "every earlier class": wide} {
		t.Run(name, func(t *testing.T) {
			ix := newDjangoIndex(parsePy(t, src{"shop/models.py", strings.Join(code, "")}))
			got := refs(ix.models)
			// Two questions a model: its label and its table.
			if limit := 2 * len(ix.models) * maxWork; ix.work > limit {
				t.Errorf("work = %d for %d models, want at most %d", ix.work, len(ix.models), limit)
			}
			tables := map[string]string{}
			for _, m := range ix.models {
				tables[lastSegment(m.qual)] = m.table
				if !m.abstract && m.table != "" && m.table != "desk_"+strings.ToLower(lastSegment(m.qual)) {
					t.Errorf("%s has the table %q", m.qual, m.table)
				}
			}
			last := "C499"
			if name != "deep chain" {
				last = "Leaf19"
			}
			if tables["C0"] != "desk_c0" || tables["C2"] != "desk_c2" || tables[last] != "" {
				t.Errorf("C0 %q, C2 %q, %s %q", tables["C0"], tables["C2"], last, tables[last])
			}
			slices.Reverse(code)
			if rev := refs(newDjangoIndex(parsePy(t, src{"shop/models.py", strings.Join(code, "")})).models); !reflect.DeepEqual(rev, got) {
				t.Errorf("asked in reverse order, the names differ")
			}
		})
	}
}

// The files of a member come in any order: a configuration whose readings
// disagree gives the same names in each, never the first one's.
func TestDjangoAppConfigReadingsDisagree(t *testing.T) {
	a := src{"a:libs/base.py", "from django.apps import AppConfig\nclass B(AppConfig):\n    verbose_name = \"x\"\n"}
	b := src{"b:libs/base.py", "from django.apps import AppConfig\nclass B(AppConfig):\n    name = \"shop\"\n    label = \"store\"\n"}
	app := []src{
		{"c:shop/apps.py", "from libs.base import B\nclass C(B):\n    x = 1\n"},
		{"c:shop/models.py", importModels + "class A(models.Model): pass\n"},
	}
	want := []string{"shop.models.A  unreadable"}
	for name, in := range map[string][]src{"no name first": {a, b}, "name first": {b, a}} {
		t.Run(name, func(t *testing.T) {
			if got := modelRows(RecogniseModels(parsePy(t, append(in, app...)...), 5)); !reflect.DeepEqual(got, want) {
				t.Errorf("got %q, want %q", got, want)
			}
		})
	}
	// Sure of having no name, a configuration is a shared base class.
	if got := modelRows(RecogniseModels(parsePy(t, append([]src{a}, app...)...), 5)); !reflect.DeepEqual(got, []string{"shop.models.A shop_a default"}) {
		t.Errorf("one base without a name: %q", got)
	}
}

// Repeated bindings of a constant are read once, not once per model and per
// binding of the name they lead to.
func TestDjangoRepeatedConstants(t *testing.T) {
	const n = 60
	code := importModels + strings.Repeat("A = B\n", n) + strings.Repeat("B = \"t\"\n", n)
	for i := range n {
		code += fmt.Sprintf("class M%d(models.Model):\n    class Meta:\n        db_table = A\n", i)
	}
	ix := newDjangoIndex(parsePy(t, src{"shop/models.py", code}))
	for _, m := range ix.models {
		if m.table != "t" || m.nameSource != NameExplicit {
			t.Fatalf("%s: table %q, %s", m.qual, m.table, m.nameSource)
		}
	}
	// One read for each model's db_table, one for each literal, one for A = B.
	if limit := 2*n + 10; ix.reads > limit {
		t.Errorf("%d expressions read for %d models, want at most %d", ix.reads, n, limit)
	}
	mixed := strings.Replace(code, "B = \"t\"\n", "B = \"other\"\n", 1)
	if got := sources(RecogniseModels(parsePy(t, src{"shop/models.py", mixed}), 5)); got[NameUnreadable] != n {
		t.Errorf("two values: %v, want %d unreadable", got, n)
	}
}
