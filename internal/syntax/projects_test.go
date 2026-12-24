package syntax

import (
	"errors"
	"testing"
)

// fakeFS returns a readFile func backed by a map of repo-relative paths.
func fakeFS(files map[string]string) func(string) ([]byte, error) {
	return func(p string) ([]byte, error) {
		c, ok := files[p]
		if !ok {
			return nil, errors.New("not found: " + p)
		}
		return []byte(c), nil
	}
}

const plainCsproj = `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net8.0</TargetFramework></PropertyGroup></Project>`

func TestProjectFor_CSharpNearestCsprojWins(t *testing.T) {
	files := map[string]string{
		"src/App/App.csproj":            plainCsproj,
		"src/App/Plugins/Plugin.csproj": plainCsproj,
	}
	markers := []string{"src/App/App.csproj", "src/App/Plugins/Plugin.csproj"}
	idx := BuildProjectIndex(markers, fakeFS(files))

	tests := []struct {
		path    string
		wantKey string
		wantDir string
	}{
		{"src/App/Program.cs", "src/App/App.csproj", "src/App"},
		{"src/App/Models/User.cs", "src/App/App.csproj", "src/App"},
		{"src/App/Plugins/Hook.cs", "src/App/Plugins/Plugin.csproj", "src/App/Plugins"},
		{"src/App/Plugins/Deep/More.cs", "src/App/Plugins/Plugin.csproj", "src/App/Plugins"},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			p := idx.ProjectFor("csharp", tt.path)
			if p.Language != "csharp" {
				t.Errorf("Language = %q, want csharp", p.Language)
			}
			if p.Key != tt.wantKey {
				t.Errorf("Key = %q, want %q", p.Key, tt.wantKey)
			}
			if p.Root != tt.wantDir {
				t.Errorf("Root = %q, want %q", p.Root, tt.wantDir)
			}
		})
	}
}

func TestProjectFor_CSharpTwoCsprojInOneDirIsDeterministic(t *testing.T) {
	files := map[string]string{
		"lib/B.csproj": plainCsproj,
		"lib/A.csproj": plainCsproj,
	}
	idx := BuildProjectIndex([]string{"lib/B.csproj", "lib/A.csproj"}, fakeFS(files))
	if got := idx.ProjectFor("csharp", "lib/X.cs").Key; got != "lib/A.csproj" {
		t.Errorf("Key = %q, want lib/A.csproj (first by sort order)", got)
	}
}

func TestProjectFor_CSharpTestProjectDetection(t *testing.T) {
	files := map[string]string{
		"app/App.csproj":                   plainCsproj,
		"app.Tests/App.Tests.csproj":       plainCsproj,
		"app.Test/App.Test.csproj":         plainCsproj,
		"specs/Specs.csproj":               `<Project><ItemGroup><PackageReference Include="xunit" Version="2.6.0" /></ItemGroup></Project>`,
		"nspecs/NSpecs.csproj":             `<Project><ItemGroup><PackageReference Include="NUnit" Version="4.0.0" /></ItemGroup></Project>`,
		"mspecs/MSpecs.csproj":             `<Project><ItemGroup><PackageReference Include="MSTest.TestFramework" /></ItemGroup></Project>`,
		"sdkspecs/SdkSpecs.csproj":         `<Project><ItemGroup><PackageReference Include="Microsoft.NET.Test.Sdk" /></ItemGroup></Project>`,
		"contest/Contest.csproj":           plainCsproj, // "Contest" must not count as a test name
		"unreadable/Unreadable.csproj":     "",
		"apptests/AppTestsHelper.csproj":   plainCsproj, // name does not end in .Tests/.Test
		"weird/Lower.tests.csproj":         plainCsproj,
		"another/Another.UnitTests.csproj": plainCsproj,

		"logger/Logger.csproj":           `<Project><ItemGroup><PackageReference Include="XunitXml.TestLogger" Version="3.0.0" /></ItemGroup></Project>`,
		"loggerxunit/LoggerXunit.csproj": `<Project><ItemGroup><PackageReference Include="XunitXml.TestLogger" /><PackageReference Include="xunit" /></ItemGroup></Project>`,
		"comment/Comment.csproj":         `<Project><!-- run with xunit --></Project>`,
		"optout/OptOut.csproj":           `<Project><PropertyGroup><IsTestProject>false</IsTestProject></PropertyGroup><ItemGroup><PackageReference Include="Microsoft.NET.Test.Sdk" /></ItemGroup></Project>`,
		"optin/OptIn.csproj":             `<Project><PropertyGroup><IsTestProject>true</IsTestProject></PropertyGroup></Project>`,
		"mssdk/MsSdk.csproj":             `<Project Sdk="MSTest.Sdk/3.6.0"></Project>`,
		"sdkelem/SdkElem.csproj":         `<Project><Sdk Name="MSTest.Sdk" /></Project>`,
		"oldstyle/OldStyle.csproj":       `<Project xmlns="http://schemas.microsoft.com/developer/msbuild/2003"><ItemGroup><Reference Include="nunit.framework, Version=2.6.4.14350, Culture=neutral" /></ItemGroup></Project>`,
		"multiline/Multiline.csproj":     "<Project><ItemGroup><PackageReference\n  Include=\"xunit.v3\"\n  Version=\"1.0.0\" /></ItemGroup></Project>",
		"malformed/Malformed.csproj":     `<Project><ItemGroup><PackageReference Include="Serilog" />`,
		"charset/Charset.csproj":         "<?xml version=\"1.0\" encoding=\"windows-1252\"?><Project><ItemGroup><PackageReference Include=\"xunit\" /></ItemGroup></Project>",
		"importsdk/ImportSdk.csproj":     `<Project><Import Project="Sdk.props" Sdk="MSTest.Sdk" /></Project>`,
		"semi/Semi.csproj":               `<Project><ItemGroup><PackageReference Include="Serilog;xunit" /></ItemGroup></Project>`,
		"semisdk/SemiSdk.csproj":         `<Project Sdk="Microsoft.NET.Sdk;MSTest.Sdk"></Project>`,
		"lastwins/LastWins.csproj":       `<Project><PropertyGroup><IsTestProject>true</IsTestProject><IsTestProject>false</IsTestProject></PropertyGroup><ItemGroup><PackageReference Include="xunit" /></ItemGroup></Project>`,
		"nonbool/NonBool.csproj":         `<Project><PropertyGroup><IsTestProject>$(IsTest)</IsTestProject></PropertyGroup><ItemGroup><PackageReference Include="xunit" /></ItemGroup></Project>`,
		"malrefbefore/MalRef.csproj":     `<Project><ItemGroup><PackageReference Include="xunit" /></ItemGroup><Foo>`,
		"named/Foo.Tests.csproj":         `<Project><PropertyGroup><IsTestProject>false</IsTestProject></PropertyGroup></Project>`,
	}
	markers := make([]string, 0, len(files))
	for p := range files {
		markers = append(markers, p)
	}
	read := fakeFS(files)
	readWithErr := func(p string) ([]byte, error) {
		if p == "unreadable/Unreadable.csproj" {
			return nil, errors.New("permission denied")
		}
		return read(p)
	}
	idx := BuildProjectIndex(markers, readWithErr)

	tests := []struct {
		path string
		want bool
	}{
		{"app/X.cs", false},
		{"app.Tests/XTests.cs", true},
		{"app.Test/XTest.cs", true},
		{"specs/S.cs", true},
		{"nspecs/S.cs", true},
		{"mspecs/S.cs", true},
		{"sdkspecs/S.cs", true},
		{"contest/C.cs", false},
		{"unreadable/U.cs", false},
		{"apptests/A.cs", false},
		{"weird/W.cs", true},
		{"another/A.cs", false}, // ".UnitTests" is not ".Tests"; content rules cover real test projects
		{"logger/L.cs", false},  // a test logger is not a test framework
		{"loggerxunit/L.cs", true},
		{"comment/C.cs", false},
		{"optout/O.cs", false},
		{"optin/O.cs", true},
		{"mssdk/M.cs", true},
		{"sdkelem/S.cs", true},
		{"oldstyle/O.cs", true},
		{"multiline/M.cs", true},
		{"malformed/M.cs", false},
		{"charset/C.cs", true},
		{"importsdk/I.cs", true},
		{"semi/S.cs", true},
		{"semisdk/S.cs", true},
		{"lastwins/L.cs", false}, // last IsTestProject wins
		{"nonbool/N.cs", true},   // a non-boolean value falls through to references
		{"malrefbefore/M.cs", true},
		{"named/F.cs", true}, // the name rule runs before IsTestProject
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			if got := idx.ProjectFor("csharp", tt.path).IsTest; got != tt.want {
				t.Errorf("IsTest = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestProjectFor_PythonRoots(t *testing.T) {
	markers := []string{
		"services/reports/pyproject.toml",
		"services/notify/setup.py",
		"libs/legacy/setup.cfg",
	}
	idx := BuildProjectIndex(markers, fakeFS(nil))

	tests := []struct {
		path    string
		wantKey string
	}{
		{"services/reports/reports/service.py", "services/reports"},
		{"services/reports/src/reports/util.py", "services/reports"},
		{"services/notify/notify/send.py", "services/notify"},
		{"libs/legacy/legacy/core.py", "libs/legacy"},
		{"scripts/tool.py", ""},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			p := idx.ProjectFor("python", tt.path)
			if p.Language != "python" {
				t.Errorf("Language = %q, want python", p.Language)
			}
			if p.Key != tt.wantKey {
				t.Errorf("Key = %q, want %q", p.Key, tt.wantKey)
			}
			if p.Root != tt.wantKey {
				t.Errorf("Root = %q, want %q", p.Root, tt.wantKey)
			}
			if p.IsTest {
				t.Error("IsTest = true; Python projects are never test projects")
			}
		})
	}
}

func TestProjectFor_NestedPythonRootWins(t *testing.T) {
	idx := BuildProjectIndex([]string{"pyproject.toml", "tools/gen/pyproject.toml"}, fakeFS(nil))
	if got := idx.ProjectFor("python", "tools/gen/gen/main.py").Key; got != "tools/gen" {
		t.Errorf("Key = %q, want tools/gen", got)
	}
	if got := idx.ProjectFor("python", "app/main.py").Key; got != "" {
		t.Errorf("Key = %q, want \"\" (repo-root pyproject)", got)
	}
}

func TestProjectFor_NoMarkerIsImplicitRoot(t *testing.T) {
	idx := BuildProjectIndex(nil, fakeFS(nil))
	for _, lang := range []string{"csharp", "python", "go"} {
		p := idx.ProjectFor(lang, "a/b/c.x")
		if p.Key != "" || p.Root != "" || p.IsTest {
			t.Errorf("%s: got %+v, want implicit root project", lang, p)
		}
		if p.Language != lang {
			t.Errorf("%s: Language = %q", lang, p.Language)
		}
	}
}

func TestProjectFor_MarkersDoNotCrossLanguages(t *testing.T) {
	files := map[string]string{"svc/Svc.csproj": plainCsproj}
	idx := BuildProjectIndex([]string{"svc/Svc.csproj", "svc/pyproject.toml"}, fakeFS(files))
	if got := idx.ProjectFor("python", "svc/x.py").Key; got != "svc" {
		t.Errorf("python Key = %q, want svc", got)
	}
	if got := idx.ProjectFor("csharp", "svc/x.cs").Key; got != "svc/Svc.csproj" {
		t.Errorf("csharp Key = %q, want svc/Svc.csproj", got)
	}
	if got := idx.ProjectFor("go", "svc/x.go").Key; got != "" {
		t.Errorf("go Key = %q, want \"\" (Go is one repo-wide project)", got)
	}
}

func TestProjectFor_IgnoresNonMarkers(t *testing.T) {
	idx := BuildProjectIndex([]string{"a/README.md", "b/pyproject.toml.bak", "c/notcsproj"}, fakeFS(nil))
	if got := idx.ProjectFor("python", "b/x.py").Key; got != "" {
		t.Errorf("Key = %q, want \"\"", got)
	}
}

func TestPythonModulePath(t *testing.T) {
	idx := BuildProjectIndex([]string{
		"services/reports/pyproject.toml",
		"libs/srclayout/setup.py",
	}, fakeFS(nil))

	tests := []struct {
		path string
		want string
	}{
		{"services/reports/reports/service.py", "reports.service"},
		{"services/reports/reports/__init__.py", "reports"},
		{"services/reports/reports/sub/__init__.py", "reports.sub"},
		{"services/reports/manage.py", "manage"},
		{"libs/srclayout/src/pkg/mod.py", "pkg.mod"},
		{"libs/srclayout/src/pkg/__init__.py", "pkg"},
		{"libs/srclayout/other/mod.py", "other.mod"},
		{"scripts/tool.py", "scripts.tool"},
		{"src/app/main.py", "app.main"},
		{"top.py", "top"},
		{"services/reports/__init__.py", ""},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			if got := idx.PythonModulePath(tt.path); got != tt.want {
				t.Errorf("PythonModulePath(%q) = %q, want %q", tt.path, got, tt.want)
			}
		})
	}
}

// TestProjectFor_ManagePy covers when a manage.py marks an import root: it is
// Django's, not inside a package, and not in a src/ that already is one.
func TestProjectFor_ManagePy(t *testing.T) {
	const dj = "import sys\n\nfrom django.core.management import execute_from_command_line\n\nexecute_from_command_line(sys.argv)\n"
	backend := map[string]string{"backend/manage.py": dj}

	tests := []struct {
		name       string
		markers    []string
		files      map[string]string
		path       string
		wantKey    string
		wantModule string
	}{
		{"no other marker", []string{"backend/manage.py"}, backend,
			"backend/shop/models.py", "backend", "shop.models"},
		{"the file itself", []string{"backend/manage.py"}, backend,
			"backend/manage.py", "backend", "manage"},
		{"code beside the directory", []string{"backend/manage.py"}, backend,
			"tools/run.py", "", "tools.run"},
		{"settings string only", []string{"backend/manage.py"},
			map[string]string{"backend/manage.py": "import os\nos.environ.setdefault(\"DJANGO_SETTINGS_MODULE\", \"shop.settings\")\n"},
			"backend/shop/models.py", "backend", "shop.models"},
		{"packaging file above", []string{"pyproject.toml", "backend/manage.py"}, backend,
			"backend/shop/models.py", "backend", "shop.models"},
		{"packaging file beside", []string{"backend/setup.py", "backend/manage.py"}, backend,
			"backend/shop/models.py", "backend", "shop.models"},
		{"repository root", []string{"manage.py"}, map[string]string{"manage.py": dj},
			"shop/models.py", "", "shop.models"},
		{"not Django", []string{"backend/manage.py"},
			map[string]string{"backend/manage.py": "from flask_script import Manager\n"},
			"backend/shop/models.py", "", "backend.shop.models"},
		{"inside a package", []string{"pkg/manage.py"},
			map[string]string{"pkg/manage.py": dj, "pkg/__init__.py": ""},
			"pkg/models.py", "", "pkg.models"},
		{"src with no marker", []string{"src/manage.py"}, map[string]string{"src/manage.py": dj},
			"src/shop/models.py", "", "shop.models"},
		{"src under a project", []string{"svc/src/manage.py", "svc/pyproject.toml"},
			map[string]string{"svc/src/manage.py": dj},
			"svc/src/shop/models.py", "svc", "shop.models"},
		{"src under a manage.py project", []string{"svc/src/manage.py", "svc/manage.py"},
			map[string]string{"svc/src/manage.py": dj, "svc/manage.py": dj},
			"svc/src/shop/models.py", "svc", "shop.models"},
		{"src that is not an import root", []string{"a/src/manage.py"}, map[string]string{"a/src/manage.py": dj},
			"a/src/shop/models.py", "a/src", "shop.models"},
		{"unreadable", []string{"backend/manage.py"}, nil,
			"backend/shop/models.py", "", "backend.shop.models"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			idx := BuildProjectIndex(tt.markers, fakeFS(tt.files))
			if got := idx.ProjectFor("python", tt.path).Key; got != tt.wantKey {
				t.Errorf("Key = %q, want %q", got, tt.wantKey)
			}
			if got := idx.PythonModulePath(tt.path); got != tt.wantModule {
				t.Errorf("module = %q, want %q", got, tt.wantModule)
			}
		})
	}
	t.Run("nil readFile", func(t *testing.T) {
		idx := BuildProjectIndex([]string{"backend/manage.py"}, nil)
		if got := idx.ProjectFor("python", "backend/shop/models.py").Key; got != "" {
			t.Errorf("Key = %q, want \"\"", got)
		}
	})
}

func TestIsProjectMarker(t *testing.T) {
	tests := map[string]bool{
		"svc/Svc.csproj":          true,
		"pyproject.toml":          true,
		"a/setup.py":              true,
		"a/b/setup.cfg":           true,
		"a/setup.py.orig":         false,
		"a/manage.py":             true,
		"a/manage.pyc":            false,
		"a/my_manage.py":          false,
		"a/csproj.txt":            false,
		"a/Directory.Build.props": false,
		"a/main.py":               false,
	}
	for p, want := range tests {
		if got := IsProjectMarker(p); got != want {
			t.Errorf("IsProjectMarker(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestScipManager(t *testing.T) {
	tests := []struct {
		p    Project
		want string
	}{
		{Project{Language: "csharp"}, "."},
		{Project{Language: "python", Key: "", Root: ""}, "."},
		{Project{Language: "csharp", Key: "services/billing/Billing.csproj"}, "services/billing/Billing.csproj"},
		{Project{Language: "python", Key: "services/reports"}, "services/reports"},
		{Project{Language: "csharp", Key: "My App/My App.csproj"}, "My%20App/My%20App.csproj"},
	}
	for _, tt := range tests {
		if got := ScipManager(tt.p); got != tt.want {
			t.Errorf("ScipManager(%+v) = %q, want %q", tt.p, got, tt.want)
		}
	}
}
