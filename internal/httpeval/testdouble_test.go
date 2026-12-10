package httpeval

import "testing"

func TestIsTestDouble(t *testing.T) {
	for file, want := range map[string]bool{
		"connector-next/Connector.FakeBackend/FakeBackendServer.cs": true,
		"src/HTTPMockServer.cs":                                     true,
		"Billing.Tests/Fakes/InvoiceApi.cs":                         true,
		"tests/server.py":                                           true,
		"testdata/app.go":                                           true,
		"src/stub_server.py":                                        true,
		"src/api/routers/images_router.py":                          false,
		"Controllers/InvoicesController.cs":                         false,
		"pkg/mockserver/main.go":                                    false, // known gap: one token
		"src/latest/api.go":                                         false,
		"src/contest/api.go":                                        false,
		"src/Mockingbird.cs":                                        false,
		"src/stubborn.py":                                           false,
	} {
		if got := IsTestDouble(file); got != want {
			t.Errorf("IsTestDouble(%q) = %v, want %v", file, got, want)
		}
	}
}
