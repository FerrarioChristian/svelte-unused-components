package resolver

import (
	"reflect"
	"testing"

	"github.com/FerrarioChristian/svelte-unused-components/internal/config"
	"github.com/FerrarioChristian/svelte-unused-components/internal/parser"
)

func TestResolver_Resolve(t *testing.T) {
	cfg := &config.ProjectConfig{
		PackageName: "@acme/ui",
		BaseURL:     "src",
		Aliases: []config.Alias{
			{Find: "#lib/", Replacements: []string{"src/lib/"}, Wildcard: true},
			{Find: "#lib", Replacements: []string{"src/lib/index.ts"}, MatchPrefix: false},
			{Find: "$components", Replacements: []string{"src/components"}, MatchPrefix: true},
			{Find: "$lib", Replacements: []string{"src/lib"}, MatchPrefix: true},
			{Find: "@/", Replacements: []string{"src/"}, Wildcard: true},
		},
		PackageExports: []config.PackageExport{
			{Subpath: ".", Targets: []string{"src/lib/index.ts"}},
			{Subpath: "./*", Targets: []string{"src/lib/*"}},
		},
	}

	files := []string{
		"src/main.ts",
		"src/App.svelte",
		"src/routes/+page.svelte",
		"src/lib/index.ts",
		"src/lib/Button.svelte",
		"src/lib/store.svelte.ts",
		"src/lib/utils.ts",
		"src/lib/helpers/index.ts",
		"src/components/Modal.svelte",
		"src/icons/Home.svelte",
		"src/icons/nav/Back.svelte",
		"src/icons/Legacy.svelte",
	}

	r := New(cfg, files)

	tests := []struct {
		name         string
		from         string
		spec         string
		wantTarget   string
		wantExternal bool
		wantOK       bool
	}{
		{"relative svelte", "src/main.ts", "./App.svelte", "src/App.svelte", false, true},
		{"relative with query", "src/main.ts", "./App.svelte?raw", "src/App.svelte", false, true},
		{"ts extension remap .js->.ts", "src/routes/+page.svelte", "../lib/utils.js", "src/lib/utils.ts", false, true},
		{"svelte 5 .svelte.js->.svelte.ts", "src/routes/+page.svelte", "../lib/store.svelte.js", "src/lib/store.svelte.ts", false, true},
		{"extensionless .ts", "src/routes/+page.svelte", "../lib/utils", "src/lib/utils.ts", false, true},
		{"directory index", "src/routes/+page.svelte", "../lib/helpers", "src/lib/helpers/index.ts", false, true},
		{"$lib prefix alias", "src/routes/+page.svelte", "$lib/Button.svelte", "src/lib/Button.svelte", false, true},
		{"$lib exact barrel", "src/routes/+page.svelte", "$lib", "src/lib/index.ts", false, true},
		{"#lib subpath import", "src/routes/+page.svelte", "#lib/Button.svelte", "src/lib/Button.svelte", false, true},
		{"#lib subpath import with query", "src/routes/+page.svelte", "#lib/Button.svelte?raw", "src/lib/Button.svelte", false, true},
		{"#lib exact subpath import", "src/routes/+page.svelte", "#lib", "src/lib/index.ts", false, true},
		{"custom kit alias", "src/routes/+page.svelte", "$components/Modal.svelte", "src/components/Modal.svelte", false, true},
		{"wildcard tsconfig alias", "src/routes/+page.svelte", "@/components/Modal.svelte", "src/components/Modal.svelte", false, true},
		{"root-relative vite path", "index.html", "/src/main.ts", "src/main.ts", false, true},
		{"baseUrl lookup", "src/routes/+page.svelte", "components/Modal.svelte", "src/components/Modal.svelte", false, true},
		{"self-package root", "src/routes/+page.svelte", "@acme/ui", "src/lib/index.ts", false, true},
		{"self-package subpath", "src/routes/+page.svelte", "@acme/ui/Button.svelte", "src/lib/Button.svelte", false, true},
		{"sveltekit virtual $app", "src/routes/+page.svelte", "$app/stores", "", true, false},
		{"sveltekit virtual $env", "src/routes/+page.svelte", "$env/static/public", "", true, false},
		{"external npm pkg", "src/routes/+page.svelte", "lucide-svelte", "", true, false},
		{"missing relative file", "src/routes/+page.svelte", "./DoesNotExist.svelte", "", false, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ext, ok := r.Resolve(tc.from, tc.spec)
			if got != tc.wantTarget || ext != tc.wantExternal || ok != tc.wantOK {
				t.Errorf("Resolve(%q, %q) = (%q, ext=%v, ok=%v), want (%q, ext=%v, ok=%v)",
					tc.from, tc.spec, got, ext, ok, tc.wantTarget, tc.wantExternal, tc.wantOK)
			}
		})
	}
}

func TestResolver_ResolveGlob(t *testing.T) {
	cfg := &config.ProjectConfig{
		Aliases: []config.Alias{
			{Find: "$lib", Replacements: []string{"src/lib"}, MatchPrefix: true},
		},
	}
	files := []string{
		"src/routes/+page.svelte",
		"src/icons/Home.svelte",
		"src/icons/nav/Back.svelte",
		"src/icons/Legacy.svelte",
		"src/lib/widgets/Chart.svelte",
	}
	r := New(cfg, files)

	// 1. Relative glob with negation.
	got := r.ResolveGlob("src/routes/+page.svelte", []parser.GlobPattern{
		{Pattern: "../icons/**/*.svelte"},
		{Pattern: "../icons/Legacy.svelte", Negated: true},
	})
	want := []string{"src/icons/Home.svelte", "src/icons/nav/Back.svelte"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ResolveGlob relative+negation = %v, want %v", got, want)
	}

	// 2. Dynamic template pattern `./icons/**.svelte`.
	gotTpl := r.ResolveGlob("src/App.svelte", []parser.GlobPattern{
		{Pattern: "./icons/**.svelte"},
	})
	wantTpl := []string{"src/icons/Home.svelte", "src/icons/Legacy.svelte", "src/icons/nav/Back.svelte"}
	if !reflect.DeepEqual(gotTpl, wantTpl) {
		t.Errorf("ResolveGlob template = %v, want %v", gotTpl, wantTpl)
	}

	// 3. Alias glob `$lib/widgets/*.svelte`.
	gotAlias := r.ResolveGlob("src/routes/+page.svelte", []parser.GlobPattern{
		{Pattern: "$lib/widgets/*.svelte"},
	})
	wantAlias := []string{"src/lib/widgets/Chart.svelte"}
	if !reflect.DeepEqual(gotAlias, wantAlias) {
		t.Errorf("ResolveGlob alias = %v, want %v", gotAlias, wantAlias)
	}
}
