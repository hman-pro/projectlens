package httpeval

import "testing"

func TestEndpointKey(t *testing.T) {
	ep := func(lang, file string, line int, method, tmpl, handler string) Endpoint {
		return Endpoint{Ref: Ref{Member: "m", File: file, Line: line}, Language: lang,
			Method: method, Template: tmpl, Norm: Normalize(tmpl), Handler: handler}
	}
	getA := ep("python", "app.py", 3, "GET", "/items/{id}", "item")
	postA := ep("python", "app.py", 5, "POST", "/items/{item_id}", "item")
	moved := ep("python", "routes/app.py", 40, "GET", "/items/{id}", "item")
	other := ep("python", "app.py", 7, "GET", "/items/{id}", "item_v2")

	if got, want := EndpointKey(getA), "/items/{}|item"; got != want {
		t.Errorf("EndpointKey = %q, want %q", got, want)
	}
	if EndpointKey(getA) != EndpointKey(postA) {
		t.Errorf("two methods, one route and handler: %q != %q", EndpointKey(getA), EndpointKey(postA))
	}
	if EndpointKey(getA) != EndpointKey(moved) {
		t.Errorf("file and line changed the key: %q != %q", EndpointKey(getA), EndpointKey(moved))
	}
	if EndpointKey(getA) == EndpointKey(other) {
		t.Errorf("different handlers share key %q", EndpointKey(getA))
	}

	// C# routes match case-insensitively, so their key is case-folded.
	cs1 := ep("csharp", "A.cs", 9, "GET", "api/Invoices/{id}", "Get")
	cs2 := ep("csharp", "A.cs", 30, "GET", "API/invoices/{invoiceId}", "Get")
	if got, want := EndpointKey(cs1), "/api/invoices/{}|Get"; got != want {
		t.Errorf("C# EndpointKey = %q, want %q", got, want)
	}
	if EndpointKey(cs1) != EndpointKey(cs2) {
		t.Errorf("C# case changed the key: %q != %q", EndpointKey(cs1), EndpointKey(cs2))
	}
	// Other languages keep case.
	py := ep("python", "app.py", 3, "GET", "/Items/{id}", "item")
	if EndpointKey(py) == EndpointKey(getA) {
		t.Errorf("python key folded case: %q", EndpointKey(py))
	}

	// Norm is used when set, Template normalised otherwise; handler
	// whitespace is collapsed.
	noNorm := Endpoint{Language: "go", Template: "/a/{x}/", Handler: "  h\n\t x "}
	if got, want := EndpointKey(noNorm), "/a/{}|h x"; got != want {
		t.Errorf("EndpointKey without Norm = %q, want %q", got, want)
	}

	if got, want := EndpointIdentity("billing-api", EndpointKey(cs1)), "billing-api|/api/invoices/{}|Get"; got != want {
		t.Errorf("EndpointIdentity = %q, want %q", got, want)
	}
}
