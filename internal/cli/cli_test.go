package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupSampleProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"package.json": `{"name":"cli-test","devDependencies":{"@sveltejs/kit":"^2.0.0"}}`,
		"src/routes/+page.svelte": `
			<script>
				import Live from '$lib/Live.svelte';
			</script>
			<Live />
		`,
		"src/lib/Live.svelte": `<div>live</div>`,
		"src/lib/Dead.svelte": `<div>dead</div>`,
	}
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestRun_TextJSONPlainAndFailOnUnused(t *testing.T) {
	root := setupSampleProject(t)

	// 1. Positional dir BEFORE flags + JSON output + --fail-on-unused -> exit 1
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{root, "--format", "json", "--fail-on-unused", "-v"}, &stdout, &stderr)
	if code != ExitUnusedFound {
		t.Fatalf("exit code = %d, want %d; stderr=%s", code, ExitUnusedFound, stderr.String())
	}

	var parsed jsonOutput
	if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid JSON output: %v\nraw:\n%s", err, stdout.String())
	}
	if parsed.UnusedCount != 1 || len(parsed.Unused) != 1 || parsed.Unused[0].Path != "src/lib/Dead.svelte" {
		t.Fatalf("unexpected JSON unused list: %+v", parsed)
	}
	if !strings.Contains(stderr.String(), "entry points (1):") {
		t.Errorf("expected verbose diagnostics on stderr, got: %s", stderr.String())
	}

	// 2. Plain format written to `-o` output file without `--fail-on-unused` -> exit 0
	outFile := filepath.Join(t.TempDir(), "unused.txt")
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"-d", root, "-f", "plain", "-o", outFile}, &stdout, &stderr)
	if code != ExitOK {
		t.Fatalf("exit code = %d, want %d; stderr=%s", code, ExitOK, stderr.String())
	}
	raw, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("failed reading -o output file: %v", err)
	}
	if strings.TrimSpace(string(raw)) != "src/lib/Dead.svelte" {
		t.Fatalf("output file = %q, want %q", string(raw), "src/lib/Dead.svelte")
	}

	// 3. Invalid mode -> exit 2
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"--mode", "bogus", root}, &stdout, &stderr)
	if code != ExitError {
		t.Fatalf("exit code = %d, want %d", code, ExitError)
	}

	// 4. --version -> exit 0
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"--version"}, &stdout, &stderr)
	if code != ExitOK || !strings.HasPrefix(stdout.String(), "suc ") {
		t.Fatalf("version check failed: code=%d stdout=%q", code, stdout.String())
	}
}
