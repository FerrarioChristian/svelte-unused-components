package analyzer

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/FerrarioChristian/svelte-unused-components/internal/config"
	"github.com/FerrarioChristian/svelte-unused-components/internal/graph"
)

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAnalyze_RealisticSvelteKitApp(t *testing.T) {
	root := t.TempDir()

	writeFiles(t, root, map[string]string{
		"package.json": `{
			"name": "demo-sveltekit-app",
			"devDependencies": {
				"@sveltejs/kit": "^2.5.0",
				"svelte": "^5.0.0"
			}
		}`,
		"svelte.config.js": `
			export default {
				kit: {
					alias: {
						'$ui': 'src/ui',
					},
				},
			};
		`,
		"tsconfig.json": `{
			// JSONC comment
			"compilerOptions": {
				"paths": {
					"$lib": ["./src/lib"],
					"$lib/*": ["./src/lib/*"],
				},
			},
		}`,
		// Should be ignored automatically (node_modules & .svelte-kit)
		"node_modules/some-pkg/VendorComp.svelte": `<script></script><div>vendor</div>`,
		".svelte-kit/generated/Root.svelte":       `<script></script><div>gen</div>`,

		// Entry points
		"src/routes/+layout.svelte": `
			<script lang="ts">
				import Header from '$lib/components/Header.svelte';
				let { children } = $props();
			</script>
			<Header />
			{@render children()}
		`,
		"src/routes/+page.svelte": `
			<!-- <script>import CommentedOut from '$lib/components/DeadCommented.svelte';</script> -->
			<script module lang="ts">
				import ModuleBadge from '$lib/components/ModuleBadge.svelte';
				export const badge = ModuleBadge;
			</script>
			<script lang="ts" generics="T extends Record<string, Array<number>>">
				import { UsedButton } from '$lib/components';
				import Modal from '$ui/Modal.svelte';
				import { openToast } from '$lib/toast.svelte.js';
				// import DeadCommented from '$lib/components/DeadCommented.svelte';

				const icons = import.meta.glob('$lib/icons/*.svelte', { eager: true });
				const loadWidget = (name: string) => import(` + "`../lib/widgets/${name}.svelte`" + `);
				const opaque = (p: string) => import(p);
			</script>
			<UsedButton />
			<Modal />
		`,
		"src/routes/about/+page@root.svelte": `
			<script>
				import TeamCard from '$lib/components/TeamCard.svelte';
			</script>
			<TeamCard />
		`,
		"src/routes/docs/+page.svx": `---
title: Docs
---
<script>
	import DocCallout from '$lib/components/DocCallout.svelte';
</script>
<DocCallout />
`,
		"src/routes/dashboard/+page.ts": `
			import ChartWidget from '$lib/components/ChartWidget.svelte';
			export function load() {
				return { widget: ChartWidget };
			}
		`,

		// Svelte 5 rune module importing a component (imported via .svelte.js -> .svelte.ts remap!)
		"src/lib/toast.svelte.ts": `
			import ToastBanner from './components/ToastBanner.svelte';
			export function openToast() { return ToastBanner; }
		`,

		// Pure barrel file: UsedButton is used, DeadBarrelModal is NOT!
		"src/lib/components/index.ts": `
			export { default as UsedButton } from './UsedButton.svelte';
			export { default as DeadBarrelModal } from './DeadBarrelModal.svelte';
		`,

		// Used components
		"src/lib/components/Header.svelte":      `<header>Header</header>`,
		"src/lib/components/ModuleBadge.svelte": `<span>Badge</span>`,
		"src/lib/components/UsedButton.svelte":  `<button>Click</button>`,
		"src/ui/Modal.svelte":                   `<div>Modal</div>`,
		"src/lib/components/TeamCard.svelte":    `<div>Team</div>`,
		"src/lib/components/DocCallout.svelte":  `<aside>Note</aside>`,
		"src/lib/components/ChartWidget.svelte": `<canvas></canvas>`,
		"src/lib/components/ToastBanner.svelte": `<div>Toast</div>`,
		"src/lib/icons/Check.svelte":            `<svg></svg>`,
		"src/lib/icons/Close.svelte":            `<svg></svg>`,
		"src/lib/widgets/Weather.svelte":        `<div>Weather</div>`,

		// Story file (should NOT be flagged as unused by default)
		"src/lib/components/UsedButton.stories.svelte": `<script>import UsedButton from './UsedButton.svelte';</script>`,

		// Same basename collision test: `Header.svelte` in another dir is DEAD!
		"src/lib/legacy/Header.svelte": `<header>Old Unused Header</header>`,
		// Substring collision test: `Button.svelte` is substring of `UsedButton.svelte`, must STILL be flagged!
		"src/lib/components/Button.svelte": `<button>Dead substring match</button>`,

		// Dead components of every kind
		"src/lib/components/DeadCommented.svelte":   `<div>Only in comment</div>`,
		"src/lib/components/DeadBarrelModal.svelte": `<div>Only in barrel</div>`,
		"src/lib/components/DeadParent.svelte":      `<script>import DeadChild from './DeadChild.svelte';</script><DeadChild />`,
		"src/lib/components/DeadChild.svelte":       `<div>Only used by DeadParent</div>`,
		"src/lib/components/DeadCycleA.svelte":      `<script>import B from './DeadCycleB.svelte';</script><B />`,
		"src/lib/components/DeadCycleB.svelte":      `<script>import A from './DeadCycleA.svelte';</script><A />`,
		"src/lib/components/DeadSelfTree.svelte":    `<script>import Tree from './DeadSelfTree.svelte';</script><Tree />`,
		"src/lib/components/DeadOnlyTested.svelte":  `<div>Only in unit test</div>`,
		"src/lib/components/DeadOnlyTested.test.ts": `import DeadOnlyTested from './DeadOnlyTested.svelte'; export { DeadOnlyTested };`,
	})

	res, err := Analyze(context.Background(), Options{
		TargetDir:    root,
		Mode:         ModeAuto,
		UseGitIgnore: true,
	})
	if err != nil {
		t.Fatalf("Analyze failed: %v", err)
	}

	if res.Framework != config.FrameworkSvelteKit {
		t.Errorf("Framework = %q, want %q", res.Framework, config.FrameworkSvelteKit)
	}
	if res.ModeUsed != ModeReachability {
		t.Errorf("ModeUsed = %q, want %q", res.ModeUsed, ModeReachability)
	}

	wantUnused := []graph.UnusedComponent{
		{Path: "src/lib/components/Button.svelte", Reason: graph.ReasonUnreferenced},
		{Path: "src/lib/components/DeadBarrelModal.svelte", Reason: graph.ReasonOnlyInBarrels, ImportedBy: []string{"src/lib/components/index.ts"}},
		{Path: "src/lib/components/DeadChild.svelte", Reason: graph.ReasonUnreachable, ImportedBy: []string{"src/lib/components/DeadParent.svelte"}},
		{Path: "src/lib/components/DeadCommented.svelte", Reason: graph.ReasonUnreferenced},
		{Path: "src/lib/components/DeadCycleA.svelte", Reason: graph.ReasonUnreachable, ImportedBy: []string{"src/lib/components/DeadCycleB.svelte"}},
		{Path: "src/lib/components/DeadCycleB.svelte", Reason: graph.ReasonUnreachable, ImportedBy: []string{"src/lib/components/DeadCycleA.svelte"}},
		{Path: "src/lib/components/DeadOnlyTested.svelte", Reason: graph.ReasonOnlyInTests, ImportedBy: []string{"src/lib/components/DeadOnlyTested.test.ts"}},
		{Path: "src/lib/components/DeadParent.svelte", Reason: graph.ReasonUnreferenced},
		{Path: "src/lib/components/DeadSelfTree.svelte", Reason: graph.ReasonUnreferenced},
		{Path: "src/lib/legacy/Header.svelte", Reason: graph.ReasonUnreferenced},
	}

	if !reflect.DeepEqual(res.Unused, wantUnused) {
		t.Fatalf("Unused mismatch:\ngot:\n%+v\nwant:\n%+v", res.Unused, wantUnused)
	}

	// Verify the opaque `import(p)` warning was surfaced for transparency.
	if len(res.Warnings) != 1 || res.Warnings[0].File != "src/routes/+page.svelte" {
		t.Errorf("expected 1 opaque dynamic import warning in src/routes/+page.svelte, got %+v", res.Warnings)
	}

	// Verify subdirectory targeting (`suc ./src/lib/legacy`) resolves project root properly
	// and reports ONLY unused components within `src/lib/legacy` (zero false positives on used comps!).
	subRes, err := Analyze(context.Background(), Options{
		TargetDir:    filepath.Join(root, "src", "lib", "legacy"),
		Mode:         ModeAuto,
		UseGitIgnore: true,
	})
	if err != nil {
		t.Fatalf("sub-dir Analyze failed: %v", err)
	}
	wantSub := []graph.UnusedComponent{
		{Path: "src/lib/legacy/Header.svelte", Reason: graph.ReasonUnreferenced},
	}
	if !reflect.DeepEqual(subRes.Unused, wantSub) {
		t.Errorf("sub-dir Unused = %+v, want %+v", subRes.Unused, wantSub)
	}

	// Verify `--include-tests` marks DeadOnlyTested as used.
	withTestsRes, err := Analyze(context.Background(), Options{
		TargetDir:    root,
		Mode:         ModeAuto,
		IncludeTests: true,
	})
	if err != nil {
		t.Fatalf("IncludeTests Analyze failed: %v", err)
	}
	for _, u := range withTestsRes.Unused {
		if u.Path == "src/lib/components/DeadOnlyTested.svelte" {
			t.Errorf("DeadOnlyTested.svelte should be marked used when IncludeTests=true")
		}
	}
}

func TestAnalyze_ViteSPAProject(t *testing.T) {
	root := t.TempDir()

	writeFiles(t, root, map[string]string{
		"package.json": `{"name": "vite-svelte-spa", "devDependencies": {"vite": "^5.0.0", "svelte": "^5.0.0"}}`,
		"vite.config.ts": `
			import { defineConfig } from 'vite';
			import path from 'path';
			export default defineConfig({
				resolve: {
					alias: {
						'@': path.resolve(__dirname, 'src'),
					},
				},
			});
		`,
		"index.html": `<!doctype html>
<html>
  <body>
    <div id="app"></div>
    <script type="module" src="/src/main.ts"></script>
  </body>
</html>`,
		"src/main.ts": `
			import { mount } from 'svelte';
			import App from './App.svelte';
			mount(App, { target: document.getElementById('app')! });
		`,
		"src/App.svelte": `
			<script lang="ts">
				import Counter from '@/components/Counter.svelte';
			</script>
			<Counter />
		`,
		"src/components/Counter.svelte": `<button>0</button>`,
		"src/components/Unused.svelte":  `<div>Never imported</div>`,
	})

	res, err := Analyze(context.Background(), Options{TargetDir: root})
	if err != nil {
		t.Fatalf("Analyze failed: %v", err)
	}
	if res.Framework != config.FrameworkVite {
		t.Errorf("Framework = %q, want %q", res.Framework, config.FrameworkVite)
	}
	if res.ModeUsed != ModeReachability {
		t.Errorf("ModeUsed = %q, want %q", res.ModeUsed, ModeReachability)
	}
	want := []graph.UnusedComponent{
		{Path: "src/components/Unused.svelte", Reason: graph.ReasonUnreferenced},
	}
	if !reflect.DeepEqual(res.Unused, want) {
		t.Fatalf("Unused = %+v, want %+v", res.Unused, want)
	}
}

func TestAnalyze_ComponentLibraryPackageExports(t *testing.T) {
	root := t.TempDir()

	writeFiles(t, root, map[string]string{
		"package.json": `{
			"name": "@acme/svelte-ui",
			"svelte": "./src/lib/index.ts",
			"exports": {
				".": {
					"svelte": "./src/lib/index.ts",
					"types": "./dist/index.d.ts"
				}
			}
		}`,
		"src/lib/index.ts": `
			export { default as Button } from './Button.svelte';
			export { default as Card } from './Card.svelte';
		`,
		"src/lib/Button.svelte":       `<button>Btn</button>`,
		"src/lib/Card.svelte":         `<div>Card</div>`,
		"src/lib/InternalDead.svelte": `<div>Unexported dead component</div>`,
	})

	res, err := Analyze(context.Background(), Options{TargetDir: root})
	if err != nil {
		t.Fatalf("Analyze failed: %v", err)
	}
	if res.Framework != config.FrameworkLibrary {
		t.Errorf("Framework = %q, want %q", res.Framework, config.FrameworkLibrary)
	}
	want := []graph.UnusedComponent{
		{Path: "src/lib/InternalDead.svelte", Reason: graph.ReasonUnreferenced},
	}
	if !reflect.DeepEqual(res.Unused, want) {
		t.Fatalf("Unused = %+v, want %+v", res.Unused, want)
	}
}

func TestAnalyze_FallbackUnreferencedWhenNoEntryPoints(t *testing.T) {
	root := t.TempDir()

	writeFiles(t, root, map[string]string{
		"A.svelte": `<script>import B from './B.svelte';</script><B />`,
		"B.svelte": `<div>B</div>`,
		"C.svelte": `<div>C</div>`,
	})

	res, err := Analyze(context.Background(), Options{
		TargetDir: root,
		Mode:      ModeAuto,
	})
	if err != nil {
		t.Fatalf("Analyze failed: %v", err)
	}
	if res.ModeUsed != ModeUnreferenced {
		t.Errorf("ModeUsed = %q, want %q", res.ModeUsed, ModeUnreferenced)
	}
	if len(res.Warnings) == 0 {
		t.Errorf("expected fallback warning when no entry points detected")
	}

	// Non-recursive unreferenced reports A and C (B is imported by A).
	want := []graph.UnusedComponent{
		{Path: "A.svelte", Reason: graph.ReasonUnreferenced},
		{Path: "C.svelte", Reason: graph.ReasonUnreferenced},
	}
	if !reflect.DeepEqual(res.Unused, want) {
		t.Fatalf("Unused = %+v, want %+v", res.Unused, want)
	}
}

func TestAnalyze_IgnoreFileAndCustomEntries(t *testing.T) {
	root := t.TempDir()

	writeFiles(t, root, map[string]string{
		".sucignore": `
# Ignore legacy folder
src/legacy/**
`,
		"src/custom-root.ts": `
			import Live from './Live.svelte';
			export default Live;
		`,
		"src/Live.svelte":          `<div>Live</div>`,
		"src/Dead.svelte":          `<div>Dead</div>`,
		"src/legacy/Legacy.svelte": `<div>Ignored</div>`,
	})

	res, err := Analyze(context.Background(), Options{
		TargetDir:     root,
		EntryPatterns: []string{"src/custom-root.ts"},
	})
	if err != nil {
		t.Fatalf("Analyze failed: %v", err)
	}
	want := []graph.UnusedComponent{
		{Path: "src/Dead.svelte", Reason: graph.ReasonUnreferenced},
	}
	if !reflect.DeepEqual(res.Unused, want) {
		t.Fatalf("Unused = %+v, want %+v", res.Unused, want)
	}
}
