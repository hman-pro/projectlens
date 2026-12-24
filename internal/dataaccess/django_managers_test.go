package dataaccess

import (
	"reflect"
	"slices"
	"strings"
	"testing"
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
