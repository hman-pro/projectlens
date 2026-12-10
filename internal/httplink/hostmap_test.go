package httplink

import (
	"testing"

	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/httpeval"
)

func testHostMap() HostMap {
	return NewHostMap([]config.HTTPMemberHosts{
		{Member: "billing", Hosts: []string{"billing.internal"}, ConfigKeys: []string{"BILLING_URL"}},
		{Member: "catalog", Hosts: []string{"catalog-svc"}, ConfigKeys: []string{"CATALOG_URL"}},
	})
}

func TestHostMapPlace(t *testing.T) {
	m := testHostMap()
	tests := []struct {
		name   string
		res    httpeval.Resolution
		member string
		ok     bool
	}{
		{"host", httpeval.Resolution{BaseHost: "billing.internal"}, "billing", true},
		{"host case-insensitive", httpeval.Resolution{BaseHost: "Billing.Internal"}, "billing", true},
		{"resolved host", httpeval.Resolution{Host: "catalog-svc"}, "catalog", true},
		{"config key", httpeval.Resolution{BaseKey: "CATALOG_URL"}, "catalog", true},
		{"key is exact", httpeval.Resolution{BaseKey: "catalog_url"}, "", false},
		{"host and key of one member", httpeval.Resolution{BaseHost: "billing.internal", BaseKey: "BILLING_URL"}, "billing", true},
		{"two members place nowhere", httpeval.Resolution{BaseHost: "billing.internal", BaseKey: "CATALOG_URL"}, "", false},
		{"no match", httpeval.Resolution{BaseHost: "other.example"}, "", false},
		{"empty", httpeval.Resolution{}, "", false},
	}
	for _, tt := range tests {
		got, ok := m.Place(tt.res)
		if got != tt.member || ok != tt.ok {
			t.Errorf("%s: Place = %q, %v; want %q, %v", tt.name, got, ok, tt.member, tt.ok)
		}
	}
	var none HostMap
	if _, ok := none.Place(httpeval.Resolution{BaseHost: "billing.internal"}); ok || none.Declared() || none.Entries() != 0 {
		t.Errorf("zero map places or declares: %+v", none)
	}
	if !m.Declared() || m.Entries() != 2 {
		t.Errorf("declared %v entries %d, want true and 2", m.Declared(), m.Entries())
	}
	if !m.Hosts()["billing.internal"] || !m.Hosts()["catalog-svc"] || len(m.Hosts()) != 2 {
		t.Errorf("hosts = %v", m.Hosts())
	}
}
