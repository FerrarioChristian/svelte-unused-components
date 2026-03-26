package resolver

import (
	"path"
	"sort"
	"strings"

	"github.com/FerrarioChristian/svelte-unused-components/internal/config"
	"github.com/FerrarioChristian/svelte-unused-components/internal/parser"
)

// Extension search order when resolving extensionless specifiers.
var extensionCandidates = []string{
	".ts",
	".tsx",
	".svelte.ts",
	".js",
	".jsx",
	".svelte.js",
	".mts",
	".mjs",
	".cts",
	".cjs",
	".svelte",
	".svx",
}

// Known virtual/external prefixes in SvelteKit, Vite, Node, Bun, and Deno.
var virtualPrefixes = []string{
	"$app/",
	"$env/",
	"virtual:",
	"node:",
	"bun:",
	"deno:",
	"http://",
	"https://",
	"data:",
}

// Resolver maps raw JS/TS/Svelte/HTML module specifiers and glob patterns to
// canonical project-relative file paths using an in-memory file index.
type Resolver struct {
	cfg     *config.ProjectConfig
	fileSet map[string]struct{}
	files   []string
}

// New constructs a Resolver backed by the given project configuration and list of
// project-relative, slash-separated file paths.
func New(cfg *config.ProjectConfig, relFiles []string) *Resolver {
	fileSet := make(map[string]struct{}, len(relFiles))
	files := make([]string, 0, len(relFiles))
	for _, f := range relFiles {
		norm := normalizeSlashPath(f)
		if norm == "" {
			continue
		}
		if _, exists := fileSet[norm]; !exists {
			fileSet[norm] = struct{}{}
			files = append(files, norm)
		}
	}
	sort.Strings(files)
	if cfg == nil {
		cfg = &config.ProjectConfig{}
	}
	return &Resolver{
		cfg:     cfg,
		fileSet: fileSet,
		files:   files,
	}
}

// Resolve resolves specifier as imported from fromRelPath.
// Returns:
//   - target: canonical project-relative path if resolved to an indexed file
//   - isExternal: true if specifier refers to an external/virtual package
//   - ok: true if resolved to a local file in the index
func (r *Resolver) Resolve(fromRelPath, specifier string) (target string, isExternal bool, ok bool) {
	spec := stripQueryAndHash(strings.TrimSpace(specifier))
	if spec == "" {
		return "", false, false
	}

	if isVirtualOrExternalSpecifier(spec) {
		return "", true, false
	}

	// 1. Relative specifier (`./...`, `../...`, `.`, `..`).
	if spec == "." || spec == ".." || strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../") {
		fromDir := path.Dir(normalizeSlashPath(fromRelPath))
		joined := path.Clean(path.Join(fromDir, spec))
		if joined == ".." || strings.HasPrefix(joined, "../") {
			return "", false, false
		}
		if resolved, found := r.resolveCandidate(joined); found {
			return resolved, false, true
		}
		return "", false, false
	}

	// 2. Root-relative specifier (`/src/...` — common in Vite & index.html).
	if strings.HasPrefix(spec, "/") {
		trimmed := normalizeSlashPath(strings.TrimPrefix(spec, "/"))
		if resolved, found := r.resolveCandidate(trimmed); found {
			return resolved, false, true
		}
		return "", false, false
	}

	// 3. Configured path aliases (`svelte.config`, `vite.config`, `tsconfig`/`jsconfig`, `$lib`, `#imports`).
	for _, candidate := range r.expandAliasCandidates(spec) {
		if resolved, found := r.resolveCandidate(candidate); found {
			return resolved, false, true
		}
	}

	// 4. `tsconfig.json` / `jsconfig.json` `baseUrl`.
	if r.cfg.BaseURL != "" || hasBaseURLDot(r.cfg) {
		joined := normalizeSlashPath(path.Join(r.cfg.BaseURL, spec))
		if resolved, found := r.resolveCandidate(joined); found {
			return resolved, false, true
		}
	}

	// 5. Self-referencing package import (matching `package.json` `name` + `exports`).
	if r.cfg.PackageName != "" && (spec == r.cfg.PackageName || strings.HasPrefix(spec, r.cfg.PackageName+"/")) {
		if resolved, found := r.resolveSelfPackage(spec); found {
			return resolved, false, true
		}
	}

	// Unmatched bare specifier -> external package (e.g. `svelte`, `lucide-svelte`).
	return "", true, false
}

// ResolveCandidate resolves a project-relative candidate path (e.g. from `package.json` exports
// or `vite.config` inputs) using standard extension and index resolution.
func (r *Resolver) ResolveCandidate(relPath string) (string, bool) {
	return r.resolveCandidate(normalizeSlashPath(relPath))
}

// ResolveGlob evaluates a single glob call (e.g. `import.meta.glob` or dynamic template `import()`)
// relative to fromRelPath and returns the sorted list of matched project-relative files.
func (r *Resolver) ResolveGlob(fromRelPath string, patterns []parser.GlobPattern) []string {
	if len(patterns) == 0 {
		return nil
	}
	matched := make(map[string]bool)
	fromDir := path.Dir(normalizeSlashPath(fromRelPath))

	for _, gp := range patterns {
		raw := stripQueryAndHash(strings.TrimSpace(gp.Pattern))
		if raw == "" {
			continue
		}
		expandedPatterns := r.resolveGlobPattern(fromDir, raw)
		for _, pat := range expandedPatterns {
			for _, f := range r.files {
				if config.MatchGlob(pat, f) {
					if gp.Negated {
						delete(matched, f)
					} else {
						matched[f] = true
					}
				}
			}
		}
	}

	if len(matched) == 0 {
		return nil
	}
	out := make([]string, 0, len(matched))
	for f := range matched {
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}

func (r *Resolver) resolveGlobPattern(fromDir, raw string) []string {
	raw = strings.ReplaceAll(raw, "\\", "/")

	// Relative pattern (`./...` or `../...`)
	if strings.HasPrefix(raw, "./") || strings.HasPrefix(raw, "../") {
		joined := path.Clean(path.Join(fromDir, raw))
		if joined == ".." || strings.HasPrefix(joined, "../") {
			return nil
		}
		return []string{strings.TrimPrefix(joined, "./")}
	}

	// Root-relative pattern (`/...`)
	if strings.HasPrefix(raw, "/") {
		return []string{strings.TrimPrefix(path.Clean(strings.TrimPrefix(raw, "/")), "./")}
	}

	// Alias-prefixed pattern (`$lib/icons/*.svelte`, `@/components/**/*.svelte`)
	if aliasExpanded := r.expandAliasCandidates(raw); len(aliasExpanded) > 0 {
		return aliasExpanded
	}

	// Fallback: treat as relative to project root.
	return []string{strings.TrimPrefix(path.Clean(raw), "./")}
}

func (r *Resolver) expandAliasCandidates(spec string) []string {
	var candidates []string
	for _, a := range r.cfg.Aliases {
		switch {
		case a.Wildcard:
			if strings.HasPrefix(spec, a.Find) {
				rest := spec[len(a.Find):]
				for _, repl := range a.Replacements {
					joined := combinePrefixAndRest(repl, rest)
					if joined != "" {
						candidates = append(candidates, joined)
					}
				}
			}
		case a.MatchPrefix:
			if spec == a.Find {
				for _, repl := range a.Replacements {
					if norm := normalizeSlashPath(repl); norm != "" {
						candidates = append(candidates, norm)
					}
				}
			} else if strings.HasPrefix(spec, a.Find+"/") {
				rest := spec[len(a.Find)+1:]
				for _, repl := range a.Replacements {
					joined := normalizeSlashPath(path.Join(repl, rest))
					if joined != "" {
						candidates = append(candidates, joined)
					}
				}
			}
		default:
			if spec == a.Find {
				for _, repl := range a.Replacements {
					if norm := normalizeSlashPath(repl); norm != "" {
						candidates = append(candidates, norm)
					}
				}
			}
		}
	}
	return candidates
}

func combinePrefixAndRest(prefix, rest string) string {
	if prefix == "" {
		return normalizeSlashPath(rest)
	}
	if strings.HasSuffix(prefix, "/") {
		return normalizeSlashPath(prefix + strings.TrimPrefix(rest, "/"))
	}
	if rest == "" {
		return normalizeSlashPath(prefix)
	}
	if strings.HasPrefix(rest, "/") {
		return normalizeSlashPath(prefix + rest)
	}
	return normalizeSlashPath(prefix + "/" + rest)
}

func (r *Resolver) resolveSelfPackage(spec string) (string, bool) {
	subpath := "."
	if spec != r.cfg.PackageName {
		subpath = "./" + strings.TrimPrefix(spec, r.cfg.PackageName+"/")
	}

	for _, exp := range r.cfg.PackageExports {
		if exp.Subpath == subpath {
			for _, t := range exp.Targets {
				if resolved, ok := r.resolveCandidate(t); ok {
					return resolved, true
				}
			}
		} else if starIdx := strings.IndexByte(exp.Subpath, '*'); starIdx >= 0 {
			prefix := exp.Subpath[:starIdx]
			suffix := exp.Subpath[starIdx+1:]
			if strings.HasPrefix(subpath, prefix) && strings.HasSuffix(subpath, suffix) &&
				len(subpath) >= len(prefix)+len(suffix) {
				matched := subpath[len(prefix) : len(subpath)-len(suffix)]
				for _, t := range exp.Targets {
					candidate := strings.Replace(t, "*", matched, 1)
					if resolved, ok := r.resolveCandidate(candidate); ok {
						return resolved, true
					}
				}
			}
		}
	}
	return "", false
}

func (r *Resolver) resolveCandidate(p string) (string, bool) {
	if p == "" || p == "." {
		return "", false
	}

	// 1. Exact file match.
	if _, ok := r.fileSet[p]; ok {
		return p, true
	}

	// 2. TypeScript ESM extension remapping (e.g. importing `./foo.js` when `./foo.ts` exists).
	if remapped, ok := r.tryTSExtensionRemap(p); ok {
		return remapped, true
	}

	// 3. Extensionless file resolution (`./Button` -> `./Button.ts`, `./Button.svelte`, etc.).
	for _, ext := range extensionCandidates {
		cand := p + ext
		if _, ok := r.fileSet[cand]; ok {
			return cand, true
		}
	}

	// 4. Directory index resolution (`./components` -> `./components/index.ts`, etc.).
	for _, ext := range extensionCandidates {
		cand := p + "/index" + ext
		if _, ok := r.fileSet[cand]; ok {
			return cand, true
		}
	}

	return "", false
}

func (r *Resolver) tryTSExtensionRemap(p string) (string, bool) {
	type remap struct {
		from string
		tos  []string
	}
	remaps := []remap{
		{".js", []string{".ts", ".tsx", ".jsx"}},
		{".mjs", []string{".mts"}},
		{".cjs", []string{".cts"}},
		{".jsx", []string{".tsx"}},
	}
	for _, rm := range remaps {
		if strings.HasSuffix(p, rm.from) {
			stem := strings.TrimSuffix(p, rm.from)
			for _, to := range rm.tos {
				cand := stem + to
				if _, ok := r.fileSet[cand]; ok {
					return cand, true
				}
			}
		}
	}
	return "", false
}

func hasBaseURLDot(cfg *config.ProjectConfig) bool {
	// If BaseURL was explicitly configured as ".", Load normalized it to "";
	// only fall back when BaseURL is explicitly set to a non-empty subdir.
	return cfg.BaseURL != ""
}

func isVirtualOrExternalSpecifier(spec string) bool {
	if spec == "$service-worker" {
		return true
	}
	for _, p := range virtualPrefixes {
		if strings.HasPrefix(spec, p) {
			return true
		}
	}
	return false
}

func stripQueryAndHash(spec string) string {
	// Node.js subpath imports begin with '#' (e.g. "#lib/Button.svelte"), so '#' at index 0
	// is part of the specifier rather than a URL fragment.
	start := 0
	if strings.HasPrefix(spec, "#") {
		start = 1
	}
	if idx := strings.IndexAny(spec[start:], "?#"); idx >= 0 {
		return spec[:start+idx]
	}
	return spec
}

func normalizeSlashPath(p string) string {
	p = strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	if p == "" {
		return ""
	}
	cleaned := path.Clean(p)
	cleaned = strings.TrimPrefix(cleaned, "./")
	if cleaned == "." {
		return ""
	}
	return cleaned
}
