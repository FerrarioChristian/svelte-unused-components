package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStripJSONC(t *testing.T) {
	input := `{
		// line comment
		"extends": "./.svelte-kit/tsconfig.json",
		/* block
		   comment */
		"compilerOptions": {
			"url": "https://example.com//keep-slashes/*keep*/",
			"paths": {
				"@/*": ["src/*",],
			},
		},
	}`
	got := string(StripJSONC([]byte(input)))
	if got == "" {
		t.Fatal("expected non-empty output")
	}

	// Verify it parses cleanly as strict JSON via ProjectConfig loader test below.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tsconfig.json"), []byte(input), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(dir)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if len(cfg.Warnings) != 0 {
		t.Fatalf("expected 0 warnings parsing JSONC tsconfig, got %v", cfg.Warnings)
	}
	found := false
	for _, a := range cfg.Aliases {
		if a.Find == "@/" && a.Wildcard && len(a.Replacements) == 1 && a.Replacements[0] == "src/" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected @/ -> src/ alias from JSONC tsconfig, got %+v", cfg.Aliases)
	}
}

func TestMatchGlob(t *testing.T) {
	tests := []struct {
		pattern string
		path    string
		want    bool
	}{
		{"*.svelte", "Button.svelte", true},
		{"*.svelte", "sub/Button.svelte", false},
		{"**/*.svelte", "Button.svelte", true},
		{"**/*.svelte", "src/lib/Button.svelte", true},
		{"src/**/*.svelte", "src/Button.svelte", true},
		{"src/**/*.svelte", "src/a/b/Button.svelte", true},
		{"src/legacy/**", "src/legacy/Old.svelte", true},
		{"src/legacy/**", "src/legacy2/Old.svelte", false},
		{"**/legacy/**", "legacy/Old.svelte", true},
		{"**/legacy/**", "a/legacy/Old.svelte", true},
		{"**/legacy/**", "a/mylegacy/Old.svelte", false},
		{"src/icons/**.svelte", "src/icons/Home.svelte", true},
		{"src/icons/**.svelte", "src/icons/nav/Home.svelte", true},
		{"**/*.{svelte,svx}", "src/Page.svx", true},
		{"**/*.{svelte,svx}", "src/Page.ts", false},
		{"src/Button?.svelte", "src/Button1.svelte", true},
		{"src/Button[1-3].svelte", "src/Button2.svelte", true},
		{"src/Button[!1-3].svelte", "src/Button2.svelte", false},
	}

	for _, tc := range tests {
		got := MatchGlob(tc.pattern, tc.path)
		if got != tc.want {
			t.Errorf("MatchGlob(%q, %q) = %v, want %v", tc.pattern, tc.path, got, tc.want)
		}
	}
}

func TestIgnoreMatcher(t *testing.T) {
	m := NewIgnoreMatcher([]string{
		"# comment",
		"",
		"legacy/",
		"*.stories.svelte",
		"!legacy/Keep.svelte",
		"/src/generated/**",
	})

	cases := []struct {
		path  string
		isDir bool
		want  bool
	}{
		{"legacy", true, true},
		{"legacy/Old.svelte", false, true},
		{"legacy/Keep.svelte", false, false},
		{"src/lib/Button.stories.svelte", false, true},
		{"src/lib/Button.svelte", false, false},
		{"src/generated/Comp.svelte", false, true},
		{"other/src/generated/Comp.svelte", false, false},
	}
	for _, tc := range cases {
		if got := m.Match(tc.path, tc.isDir); got != tc.want {
			t.Errorf("Match(%q, %v) = %v, want %v", tc.path, tc.isDir, got, tc.want)
		}
	}
}

func TestLoad_SvelteKitProject(t *testing.T) {
	root := t.TempDir()

	writeTestFile(t, filepath.Join(root, "package.json"), `{
		"name": "my-kit-app",
		"devDependencies": { "@sveltejs/kit": "^2.0.0" },
		"imports": {
			"#utils/*": "./src/utils/*"
		}
	}`)
	writeTestFile(t, filepath.Join(root, "svelte.config.js"), `
		import adapter from '@sveltejs/adapter-auto';
		/** @type {import('@sveltejs/kit').Config} */
		const config = {
			kit: {
				adapter: adapter(),
				alias: {
					'$components': 'src/components',
					'$ui/*': 'src/ui/*',
				},
				files: {
					routes: 'src/app-routes',
					lib: 'src/shared-lib',
				},
			},
		};
		export default config;
	`)
	writeTestFile(t, filepath.Join(root, ".svelte-kit/tsconfig.json"), `{
		"compilerOptions": {
			"paths": {
				"$lib": ["../src/shared-lib"],
				"$lib/*": ["../src/shared-lib/*"]
			}
		}
	}`)
	writeTestFile(t, filepath.Join(root, "tsconfig.json"), `{
		"extends": "./.svelte-kit/tsconfig.json",
		"compilerOptions": {
			"strict": true
		}
	}`)

	cfg, err := Load(root)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.Framework != FrameworkSvelteKit {
		t.Errorf("Framework = %q, want %q", cfg.Framework, FrameworkSvelteKit)
	}
	if cfg.RoutesDir != "src/app-routes" {
		t.Errorf("RoutesDir = %q, want src/app-routes", cfg.RoutesDir)
	}
	if cfg.LibDir != "src/shared-lib" {
		t.Errorf("LibDir = %q, want src/shared-lib", cfg.LibDir)
	}

	hasAlias := func(find, repl string) bool {
		for _, a := range cfg.Aliases {
			if a.Find == find {
				for _, r := range a.Replacements {
					if r == repl {
						return true
					}
				}
			}
		}
		return false
	}

	if !hasAlias("$components", "src/components") {
		t.Errorf("missing $components -> src/components alias in %+v", cfg.Aliases)
	}
	if !hasAlias("$ui/", "src/ui/") {
		t.Errorf("missing $ui/ -> src/ui/ alias in %+v", cfg.Aliases)
	}
	if !hasAlias("$lib/", "src/shared-lib/") {
		t.Errorf("missing $lib/ -> src/shared-lib/ alias from extended .svelte-kit/tsconfig.json in %+v", cfg.Aliases)
	}
	if !hasAlias("#utils/", "src/utils/") {
		t.Errorf("missing #utils/ -> src/utils/ alias from package.json#imports in %+v", cfg.Aliases)
	}
}

func TestLoad_ViteConfigAliasesAndInputs(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "package.json"), `{"name": "vite-app", "devDependencies": {"vite": "^5.0.0"}}`)
	writeTestFile(t, filepath.Join(root, "vite.config.ts"), `
		import { defineConfig } from 'vite';
		import path from 'path';
		import { fileURLToPath, URL } from 'node:url';

		export default defineConfig({
			resolve: {
				alias: {
					'@': fileURLToPath(new URL('./src', import.meta.url)),
					'@components': path.resolve(__dirname, 'src/components'),
				},
			},
			build: {
				rollupOptions: {
					input: {
						main: path.resolve(__dirname, 'index.html'),
						admin: path.resolve(__dirname, 'admin.html'),
					},
				},
			},
		});
	`)

	cfg, err := Load(root)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.Framework != FrameworkVite {
		t.Errorf("Framework = %q, want %q", cfg.Framework, FrameworkVite)
	}
	if len(cfg.ViteInputs) != 2 {
		t.Errorf("expected 2 ViteInputs, got %v", cfg.ViteInputs)
	}

	aliasMap := make(map[string]string)
	for _, a := range cfg.Aliases {
		if len(a.Replacements) > 0 {
			aliasMap[a.Find] = a.Replacements[0]
		}
	}
	if aliasMap["@"] != "src" {
		t.Errorf("alias @ = %q, want src", aliasMap["@"])
	}
	if aliasMap["@components"] != "src/components" {
		t.Errorf("alias @components = %q, want src/components", aliasMap["@components"])
	}
}

func TestFindProjectRoot_StopsAtGitBoundary(t *testing.T) {
	parent := t.TempDir()
	writeTestFile(t, filepath.Join(parent, "package.json"), `{"name": "outer"}`)

	repo := filepath.Join(parent, "repo")
	sub := filepath.Join(repo, "src", "components")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	got, err := FindProjectRoot(sub)
	if err != nil {
		t.Fatal(err)
	}
	if got != sub {
		t.Errorf("FindProjectRoot(%q) = %q, want %q (should not escape .git boundary)", sub, got, sub)
	}
}

func writeTestFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
