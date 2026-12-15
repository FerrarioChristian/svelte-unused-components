package analyzer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// BenchmarkAnalyze measures end-to-end analysis speed on synthetic SvelteKit projects
// of varying sizes (100 and 500 Svelte components) using Go's standard testing.B framework.
func BenchmarkAnalyze(b *testing.B) {
	for _, numComponents := range []int{100, 500} {
		b.Run(fmt.Sprintf("components=%d", numComponents), func(b *testing.B) {
			root := b.TempDir()
			buildSyntheticProject(b, root, numComponents)

			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				res, err := Analyze(context.Background(), Options{
					TargetDir: root,
					Mode:      ModeAuto,
				})
				if err != nil {
					b.Fatal(err)
				}
				if len(res.Unused) == 0 {
					b.Fatal("expected unused components in synthetic project")
				}
			}
		})
	}
}

func buildSyntheticProject(b *testing.B, root string, count int) {
	b.Helper()

	mustWrite := func(rel, content string) {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			b.Fatal(err)
		}
	}

	mustWrite("package.json", `{"name":"bench-app","devDependencies":{"@sveltejs/kit":"^2.0.0"}}`)
	mustWrite("tsconfig.json", `{"compilerOptions":{"paths":{"$lib":["./src/lib"],"$lib/*":["./src/lib/*"]}}}`)

	// Create 10 route entry points importing ~80% of components via barrel + direct imports.
	var barrelExports string
	for i := 0; i < count; i++ {
		name := fmt.Sprintf("Comp%04d", i)
		var body string
		if i > 0 && i%5 == 0 {
			prev := fmt.Sprintf("Comp%04d", i-1)
			body = fmt.Sprintf("<script lang=\"ts\">\nimport %s from './%s.svelte';\nlet count = $state(0);\n</script>\n<%s />\n<div>{count}</div>\n", prev, prev, prev)
		} else {
			body = fmt.Sprintf("<script lang=\"ts\">\nlet label = $props();\n</script>\n<div>%s: {label}</div>\n", name)
		}
		mustWrite(fmt.Sprintf("src/lib/components/%s.svelte", name), body)
		barrelExports += fmt.Sprintf("export { default as %s } from './%s.svelte';\n", name, name)
	}
	mustWrite("src/lib/components/index.ts", barrelExports)

	liveLimit := (count * 4) / 5
	perRoute := liveLimit / 10
	if perRoute < 1 {
		perRoute = 1
	}
	for r := 0; r < 10; r++ {
		var imports string
		start := r * perRoute
		end := start + perRoute
		if end > liveLimit {
			end = liveLimit
		}
		for i := start; i < end; i++ {
			imports += fmt.Sprintf("import { Comp%04d } from '$lib/components';\n", i)
		}
		mustWrite(fmt.Sprintf("src/routes/r%d/+page.svelte", r), "<script lang=\"ts\">\n"+imports+"</script>\n<main>route</main>\n")
	}
}
