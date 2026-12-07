package httpeval

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func writeFile(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func gitRun(t *testing.T, root string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.email=t@example.com", "-c", "user.name=t"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestReadConfig(t *testing.T) {
	root := t.TempDir()
	gitRun(t, root, "init", "-q")
	writeFile(t, root, "config/app.yaml", "service:\n  name: storefront\n  base_url: http://catalog-api/v1\n  api_key: abc\n  hosts:\n    - billing-api\n")
	writeFile(t, root, "appsettings.json", "{\n  \"Services\": {\n    \"OrdersUrl\": \"http://orders:8080\"\n  },\n  \"ConnectionStrings\": {\n    \"Password\": \"x\"\n  }\n}\n")
	writeFile(t, root, "svc.toml", "[client]\nendpoint = \"http://invoices/api\"\ntoken = \"t\"\n")
	writeFile(t, root, "vendor/dep.yaml", "base_url: http://vendor-host\n")
	writeFile(t, root, ".env", "BASE_URL=http://env-host\n")
	writeFile(t, root, ".env.yaml", "base_url: http://envyaml-host\n")
	gitRun(t, root, "add", "-A")
	gitRun(t, root, "add", "-f", "vendor/dep.yaml", ".env", ".env.yaml")
	writeFile(t, root, "local.yaml", "base_url: http://local-host\n") // untracked

	vals, dropped, err := ReadConfig(context.Background(), "storefront", root)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]ConfigValue{}
	for _, v := range vals {
		got[v.Key] = v
	}
	want := map[string]struct {
		file, value string
		line        int
	}{
		"service.base_url":   {"config/app.yaml", "http://catalog-api/v1", 3},
		"service.hosts[0]":   {"config/app.yaml", "billing-api", 6},
		"Services.OrdersUrl": {"appsettings.json", "http://orders:8080", 3},
		"client.endpoint":    {"svc.toml", "http://invoices/api", 2},
	}
	if len(got) != len(want) {
		t.Fatalf("values = %+v", vals)
	}
	for k, w := range want {
		v, ok := got[k]
		if !ok || v.File != w.file || v.Value != w.value || v.Line != w.line || v.Member != "storefront" {
			t.Errorf("%s = %+v, want %+v", k, v, w)
		}
	}
	if dropped != 3 {
		t.Errorf("dropped = %d, want 3 (api_key, Password, token)", dropped)
	}

	plain := t.TempDir()
	writeFile(t, plain, "a.yaml", "base_url: http://x\n")
	vals, dropped, err = ReadConfig(context.Background(), "m", plain)
	if err != nil || len(vals) != 0 || dropped != 0 {
		t.Fatalf("non-git = %+v, %d, %v", vals, dropped, err)
	}
}
