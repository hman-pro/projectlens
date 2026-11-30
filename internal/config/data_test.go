package config

import (
	"strings"
	"testing"
)

const dataExample = `
datastore:
  data:
    stores:
      - kind: cosmos
        databases: [main, archive]
      - kind: docstore
        sdk_methods:
          read: [find, find_one]
          write: [insert_one]
          ignore: [x]
        container_getters:
          - { call: collection, arg: 0 }
    catalogs:
      - { language: python, class: shop_lib.catalog.Containers, kind: cosmos }
      - { language: csharp, class: Orders.Data.ContainerNames, kind: cosmos }
    access_classes:
      - language: python
        class: shop_lib.db.MainDb
        kind: cosmos
        database: main
        inner: { archive: shop_lib.db.ArchiveDb }
        methods:
          - { name: query, container_arg: 0, direction: read }
          - { name: upsert, container_arg: 1, direction: write }
          - { name: merge, container_arg: name, direction: readwrite }
          - { name: partition_key, container_arg: 0, direction: none }
        container_getters:
          - { subscript: containers }
      - language: python
        class: shop_lib.db.ArchiveDb
        kind: cosmos
        database: archive
      - language: csharp
        class: Orders.Data.SharedRecords
        kind: cosmos
        database: main
        container_getters:
          - { call: containers, arg: 0 }
    exclude:
      classes: [shop_lib.local.LocalCache]
      modules: [shop_lib.migrations]
      paths: ["**/vendored/**"]
`

func loadData(t *testing.T, body string) *DataDeclaration {
	t.Helper()
	cfg, err := Load(writeYAML(t, body))
	if err != nil {
		t.Fatalf("Load must not fail on data content: %v", err)
	}
	return cfg.Datastore.Data
}

func TestData_ExampleDecodesAndValidates(t *testing.T) {
	d := loadData(t, dataExample)
	if d == nil {
		t.Fatal("nil declaration")
	}
	if err := d.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if len(d.Stores) != 2 || len(d.Catalogs) != 2 || len(d.AccessClasses) != 3 {
		t.Fatalf("counts: %+v", d)
	}
	ac := d.AccessClasses[0]
	if ac.Inner["archive"] != "shop_lib.db.ArchiveDb" || ac.Database != "main" {
		t.Errorf("access class = %+v", ac)
	}
	if ac.Methods[1].ContainerArg != (DataArg{Pos: 1}) || ac.Methods[2].ContainerArg != (DataArg{Key: "name"}) {
		t.Errorf("args = %+v", ac.Methods)
	}
	if ac.ContainerGetters[0].Subscript != "containers" || d.AccessClasses[2].ContainerGetters[0].Call != "containers" {
		t.Errorf("getters wrong")
	}
	if d.Stores[1].SDKMethods.Read[1] != "find_one" || d.Stores[1].ContainerGetters[0].Call != "collection" {
		t.Errorf("store = %+v", d.Stores[1])
	}
	if d.Exclude.Paths[0] != "**/vendored/**" || d.Exclude.Modules[0] != "shop_lib.migrations" {
		t.Errorf("exclude = %+v", d.Exclude)
	}
}

func TestData_AbsentIsNil(t *testing.T) {
	cfg, err := Load(writeYAML(t, "datastore:\n  sql_scan_paths: [a]\n"))
	if err != nil || cfg.Datastore.Data != nil {
		t.Fatalf("data = %v, err = %v", cfg.Datastore.Data, err)
	}
}

func TestData_ValidateErrors(t *testing.T) {
	ac := func(extra string) string {
		return "datastore:\n  data:\n    access_classes:\n      - language: python\n        class: a.B\n        kind: cosmos\n        database: main\n" + extra
	}
	tests := []struct {
		name, body string
		want       []string
	}{
		{"unknown key", "datastore:\n  data:\n    catalogs:\n      - {language: python, class: a.B, kind: cosmos}\n      - {language: python, class: a.C, kinds: cosmos}\n",
			[]string{`datastore.data.catalogs[1]`, `unknown key "kinds"`}},
		{"unknown top key", "datastore:\n  data:\n    bogus: 1\n", []string{"datastore.data", `unknown key "bogus"`}},
		{"missing database", "datastore:\n  data:\n    access_classes:\n      - {language: python, class: a.B, kind: cosmos}\n",
			[]string{"datastore.data.access_classes[0].database"}},
		{"bad direction", ac("        methods:\n          - {name: q, container_arg: 0, direction: sideways}\n"),
			[]string{"access_classes[0].methods[0].direction", "sideways"}},
		{"bad kind", "datastore:\n  data:\n    catalogs:\n      - {language: python, class: a.B, kind: Cosmos-DB}\n",
			[]string{"catalogs[0].kind"}},
		{"bad language", "datastore:\n  data:\n    catalogs:\n      - {language: go, class: a.B, kind: cosmos}\n",
			[]string{"catalogs[0].language"}},
		{"getter both", ac("        container_getters:\n          - {call: f, subscript: g}\n"),
			[]string{"access_classes[0].container_getters[0]", "exactly one"}},
		{"getter neither", ac("        container_getters:\n          - {arg: 1}\n"),
			[]string{"access_classes[0].container_getters[0]", "exactly one"}},
		{"negative getter arg", ac("        container_getters:\n          - {call: f, arg: -1}\n"),
			[]string{"container_getters[0].arg"}},
		{"duplicate class", "datastore:\n  data:\n    access_classes:\n      - {language: python, class: a.B, kind: cosmos, database: m}\n      - {language: python, class: a.B, kind: cosmos, database: m}\n",
			[]string{"access_classes[1]", "duplicate", "a.B"}},
		{"duplicate catalog", "datastore:\n  data:\n    catalogs:\n      - {language: python, class: a.B, kind: cosmos}\n      - {language: python, class: a.B, kind: cosmos}\n",
			[]string{"catalogs[1]", "duplicate"}},
		{"inner undeclared", ac("        inner: {x: a.Missing}\n"),
			[]string{"access_classes[0].inner.x", "a.Missing"}},
		{"negative arg", ac("        methods:\n          - {name: q, container_arg: -1, direction: read}\n"),
			[]string{"methods[0].container_arg"}},
		{"float arg", ac("        methods:\n          - {name: q, container_arg: 1.5, direction: read}\n"),
			[]string{"methods[0].container_arg"}},
		{"list arg", ac("        methods:\n          - {name: q, container_arg: [1], direction: read}\n"),
			[]string{"methods[0].container_arg"}},
		{"empty string arg", ac("        methods:\n          - {name: q, container_arg: \"\", direction: read}\n"),
			[]string{"methods[0].container_arg"}},
		{"missing arg", ac("        methods:\n          - {name: q, direction: read}\n"),
			[]string{"methods[0].container_arg"}},
		{"unknown kind without methods", "datastore:\n  data:\n    access_classes:\n      - {language: python, class: a.B, kind: docstore, database: m}\n",
			[]string{"access_classes[0].kind", "docstore"}},
		{"wrong shape", "datastore:\n  data:\n    stores: nope\n", []string{"datastore.data"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := loadData(t, tc.body)
			if d == nil {
				t.Fatal("nil declaration")
			}
			err := d.Validate()
			if err == nil {
				t.Fatal("want error")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q lacks %q", err, w)
				}
			}
		})
	}
}

func TestData_KindWithMethodsOrStoreAccepted(t *testing.T) {
	body := "datastore:\n  data:\n    stores: [{kind: docstore}]\n    access_classes:\n      - {language: python, class: a.B, kind: docstore, database: m}\n      - {language: python, class: a.C, kind: other, database: m, methods: [{name: q, container_arg: 0, direction: read}]}\n"
	if err := loadData(t, body).Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestData_ValidateRequiredStoreAndCatalogKeys(t *testing.T) {
	d := &DataDeclaration{Stores: []DataStore{{}}, Catalogs: []DataCatalog{{Language: "python"}}}
	err := d.Validate()
	if err == nil || !strings.Contains(err.Error(), "stores[0].kind") {
		t.Fatalf("err = %v", err)
	}
}

func TestDataDeclarationIDs(t *testing.T) {
	got := strings.Join(loadData(t, dataExample).IDs(), "\n")
	for _, want := range []string{
		"catalogs[0] shop_lib.catalog.Containers",
		"catalogs[1] Orders.Data.ContainerNames",
		"access_classes[0] shop_lib.db.MainDb",
		"access_classes[0].methods[0] query",
		"access_classes[0].methods[3] partition_key",
		"access_classes[1] shop_lib.db.ArchiveDb",
		"exclude.classes[0] shop_lib.local.LocalCache",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("IDs missing %q in:\n%s", want, got)
		}
	}
	if (*DataDeclaration)(nil).IDs() != nil {
		t.Error("nil declaration must have no ids")
	}
}
