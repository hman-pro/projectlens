package mcpserver

import (
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
)

func TestMatchRouteFoldsCaseForCSharpOnly(t *testing.T) {
	eps := []storage.HTTPLinkEndpointRow{
		{Identity: "cs|/orders/{}|A", Language: "csharp", Norm: "/orders/{}"},
		{Identity: "go|/orders/{}|B", Language: "go", Norm: "/orders/{}"},
	}
	got := matchRoute(eps, "", "/Orders/42")
	if len(got) != 1 || got[0].Identity != "cs|/orders/{}|A" {
		t.Fatalf("got %+v, want only the C# endpoint", got)
	}
	if got := matchRoute(eps, "", "/orders/42"); len(got) != 2 {
		t.Fatalf("exact case matches both: %+v", got)
	}
}
