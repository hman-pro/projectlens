package mcpserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNotReadyHandlerHintsMigrate(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle("/broken/", NotReadyHandler("broken", errSchemaGone{}))
	ts := httptest.NewServer(mux)
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/broken/api/mcp")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body map[string]string
	_ = json.NewDecoder(resp.Body).Decode(&body)
	if resp.StatusCode != http.StatusServiceUnavailable || body["hint"] != "lens migrate --workspace broken" || body["workspace"] != "broken" {
		t.Fatalf("status %d body %v", resp.StatusCode, body)
	}
}

type errSchemaGone struct{}

func (errSchemaGone) Error() string { return "catalog schema ws_broken does not exist" }
