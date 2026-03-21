package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// Framework identifies the detected Svelte project flavor.
type Framework string

const (
	FrameworkUnknown   Framework = "unknown"
	FrameworkSvelteKit Framework = "sveltekit"
	FrameworkVite      Framework = "vite"
	FrameworkLibrary   Framework = "library"
)

// Alias represents a single path alias rule mapping import specifiers to project-relative paths.
//
// Matching modes:
//   - If Wildcard is true: Find is a prefix ending before `*` (e.g., `$lib/` from `$lib/*`),
//     and each Replacement has `*` replaced by the matched suffix.
//   - If Wildcard is false and MatchPrefix is true (SvelteKit `kit.alias` / Vite `resolve.alias`):
//     matches exact `Find` OR `Find + "/..."`.
//   - If Wildcard is false and MatchPrefix is false (exact tsconfig/package alias):
//     matches exact `Find` only.
type Alias struct {
	Find         string
	Replacements []string
	Wildcard     bool
	MatchPrefix  bool
	Source       string
}

// PackageExport maps a package export subpath (e.g. "." or "./Button") to source candidate paths.
type PackageExport struct {
	Subpath string
	Targets []string
}

// ProjectConfig captures resolved project metadata, aliases, and framework conventions.
type ProjectConfig struct {
	ProjectRoot       string
	Framework         Framework
	PackageName       string
	PackageExports    []PackageExport
	Aliases           []Alias
	BaseURL           string // project-relative slash path, empty if unset
	RoutesDir         string // default "src/routes"
	LibDir            string // default "src/lib"
	ParamsDir         string // default "src/params"
	ServiceWorker     string // default "src/service-worker"
	HooksClient       string // default "src/hooks.client"
	HooksServer       string // default "src/hooks.server"
	HooksUniversal    string // default "src/hooks"
	ViteInputs        []string
	LoadedConfigFiles []string
	Warnings          []string
}

// FindProjectRoot locates the nearest ancestor directory of targetDir containing
// a project marker (`svelte.config.*`, `package.json`, `vite.config.*`, `tsconfig.json`,
// or `jsconfig.json`), stopping at a `.git` boundary so it never escapes the repository.
// If no marker is found, targetDir itself is returned.
func FindProjectRoot(targetDir string) (string, error) {
	abs, err := filepath.Abs(targetDir)
	if err != nil {
		return "", fmt.Errorf("resolve target directory: %w", err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("stat target directory %q: %w", abs, err)
	}
	if !info.IsDir() {
		abs = filepath.Dir(abs)
	}

	markers := []string{
		"svelte.config.js",
		"svelte.config.ts",
		"svelte.config.mjs",
		"svelte.config.cjs",
		"package.json",
		"vite.config.ts",
		"vite.config.js",
		"vite.config.mts",
		"vite.config.mjs",
		"tsconfig.json",
		"jsconfig.json",
	}

	bestFallback := ""
	curr := abs
	for {
		for _, m := range markers {
			if fileExists(filepath.Join(curr, m)) {
				// Prefer stopping immediately on svelte.config.* or package.json.
				if strings.HasPrefix(m, "svelte.config.") || m == "package.json" {
					return curr, nil
				}
				if bestFallback == "" {
					bestFallback = curr
				}
			}
		}

		// Stop walking upward after checking the directory that owns `.git`.
		if pathExists(filepath.Join(curr, ".git")) {
			if bestFallback != "" {
				return bestFallback, nil
			}
			return abs, nil
		}

		parent := filepath.Dir(curr)
		if parent == curr {
			break
		}
		curr = parent
	}

	if bestFallback != "" {
		return bestFallback, nil
	}
	return abs, nil
}

// Load discovers and parses project configuration files in projectRoot.
func Load(projectRoot string) (*ProjectConfig, error) {
	absRoot, err := filepath.Abs(projectRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve project root: %w", err)
	}

	cfg := &ProjectConfig{
		ProjectRoot:    absRoot,
		Framework:      FrameworkUnknown,
		RoutesDir:      "src/routes",
		LibDir:         "src/lib",
		ParamsDir:      "src/params",
		ServiceWorker:  "src/service-worker",
		HooksClient:    "src/hooks.client",
		HooksServer:    "src/hooks.server",
		HooksUniversal: "src/hooks",
	}

	hasSvelteKitDep := false
	hasViteDep := false
	hasSvelteConfig := false
	hasViteConfig := false
	hasPkgExports := false

	// 1. Load package.json
	pkgPath := filepath.Join(absRoot, "package.json")
	if fileExists(pkgPath) {
		if err := cfg.loadPackageJSON(pkgPath, &hasSvelteKitDep, &hasViteDep, &hasPkgExports); err != nil {
			cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("failed to parse package.json: %v", err))
		} else {
			cfg.LoadedConfigFiles = append(cfg.LoadedConfigFiles, "package.json")
		}
	}

	// 2. Load svelte.config.{js,ts,mjs,cjs}
	for _, name := range []string{"svelte.config.js", "svelte.config.ts", "svelte.config.mjs", "svelte.config.cjs"} {
		full := filepath.Join(absRoot, name)
		if !fileExists(full) {
			continue
		}
		hasSvelteConfig = true
		raw, err := os.ReadFile(full)
		if err != nil {
			cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("failed to read %s: %v", name, err))
			break
		}
		cfg.LoadedConfigFiles = append(cfg.LoadedConfigFiles, name)
		sc := parseSvelteConfig(string(raw))
		if sc.RoutesDir != "" {
			cfg.RoutesDir = normalizeRelPath(sc.RoutesDir)
		}
		if sc.LibDir != "" {
			cfg.LibDir = normalizeRelPath(sc.LibDir)
		}
		if sc.ParamsDir != "" {
			cfg.ParamsDir = normalizeRelPath(sc.ParamsDir)
		}
		if sc.ServiceWorker != "" {
			cfg.ServiceWorker = normalizeRelPath(sc.ServiceWorker)
		}
		if sc.HooksClient != "" {
			cfg.HooksClient = normalizeRelPath(sc.HooksClient)
		}
		if sc.HooksServer != "" {
			cfg.HooksServer = normalizeRelPath(sc.HooksServer)
		}
		if sc.HooksUniversal != "" {
			cfg.HooksUniversal = normalizeRelPath(sc.HooksUniversal)
		}
		// Sort keys for deterministic alias ordering.
		keys := make([]string, 0, len(sc.Aliases))
		for k := range sc.Aliases {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			cfg.addSvelteKitAlias(k, sc.Aliases[k], name)
		}
		break
	}

	// 3. Load vite.config.{ts,js,mts,mjs,cjs}
	for _, name := range []string{"vite.config.ts", "vite.config.js", "vite.config.mts", "vite.config.mjs", "vite.config.cjs"} {
		full := filepath.Join(absRoot, name)
		if !fileExists(full) {
			continue
		}
		hasViteConfig = true
		raw, err := os.ReadFile(full)
		if err != nil {
			cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("failed to read %s: %v", name, err))
			break
		}
		cfg.LoadedConfigFiles = append(cfg.LoadedConfigFiles, name)
		vc := parseViteConfig(string(raw))
		for _, a := range vc.Aliases {
			repl := normalizeRelPath(a.Replacement)
			cfg.Aliases = append(cfg.Aliases, Alias{
				Find:         strings.TrimSuffix(a.Find, "/"),
				Replacements: []string{repl},
				MatchPrefix:  true,
				Source:       name,
			})
		}
		for _, inp := range vc.Inputs {
			cfg.ViteInputs = append(cfg.ViteInputs, normalizeRelPath(inp))
		}
		break
	}

	// 4. Load tsconfig.json or jsconfig.json (following `extends` chains).
	for _, name := range []string{"tsconfig.json", "jsconfig.json"} {
		full := filepath.Join(absRoot, name)
		if !fileExists(full) {
			continue
		}
		visited := make(map[string]bool)
		if err := cfg.loadTSConfig(full, visited); err != nil {
			cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("failed to parse %s: %v", name, err))
		}
		break
	}

	// 5. Determine framework flavor.
	hasRoutesDir := dirExists(filepath.Join(absRoot, filepath.FromSlash(cfg.RoutesDir)))
	switch {
	case hasSvelteKitDep || (hasSvelteConfig && hasRoutesDir):
		cfg.Framework = FrameworkSvelteKit
	case hasViteConfig || hasViteDep || fileExists(filepath.Join(absRoot, "index.html")):
		if hasPkgExports && !fileExists(filepath.Join(absRoot, "index.html")) {
			cfg.Framework = FrameworkLibrary
		} else {
			cfg.Framework = FrameworkVite
		}
	case hasPkgExports:
		cfg.Framework = FrameworkLibrary
	}

	// 6. Register built-in SvelteKit `$lib` alias when SvelteKit is active (or `src/lib` exists).
	if cfg.Framework == FrameworkSvelteKit || hasSvelteConfig || dirExists(filepath.Join(absRoot, filepath.FromSlash(cfg.LibDir))) {
		cfg.Aliases = append(cfg.Aliases,
			Alias{
				Find:         "$lib",
				Replacements: []string{cfg.LibDir},
				MatchPrefix:  true,
				Source:       "sveltekit-default",
			},
		)
	}

	// Sort aliases by specificity so more specific rules always win.
	sortAliases(cfg.Aliases)

	return cfg, nil
}

func (c *ProjectConfig) addSvelteKitAlias(find, target, source string) {
	normTarget := normalizeRelPath(target)
	if strings.HasSuffix(find, "/*") {
		c.Aliases = append(c.Aliases, Alias{
			Find:         strings.TrimSuffix(find, "*"),
			Replacements: []string{strings.TrimSuffix(normTarget, "*")},
			Wildcard:     true,
			Source:       source,
		})
		return
	}
	c.Aliases = append(c.Aliases, Alias{
		Find:         strings.TrimSuffix(find, "/"),
		Replacements: []string{normTarget},
		MatchPrefix:  true,
		Source:       source,
	})
}

type rawPackageJSON struct {
	Name            string            `json:"name"`
	Main            string            `json:"main"`
	Module          string            `json:"module"`
	Svelte          string            `json:"svelte"`
	Exports         any               `json:"exports"`
	Imports         map[string]any    `json:"imports"`
	Dependencies    map[string]string `json:"dependencies"`
	DevDependencies map[string]string `json:"devDependencies"`
	PeerDeps        map[string]string `json:"peerDependencies"`
}

func (c *ProjectConfig) loadPackageJSON(pkgPath string, hasSvelteKit, hasVite, hasExports *bool) error {
	raw, err := os.ReadFile(pkgPath)
	if err != nil {
		return err
	}
	var pkg rawPackageJSON
	if err := json.Unmarshal(raw, &pkg); err != nil {
		return err
	}

	c.PackageName = pkg.Name

	checkDep := func(deps map[string]string) {
		if _, ok := deps["@sveltejs/kit"]; ok {
			*hasSvelteKit = true
		}
		if _, ok := deps["vite"]; ok {
			*hasVite = true
		}
	}
	checkDep(pkg.Dependencies)
	checkDep(pkg.DevDependencies)
	checkDep(pkg.PeerDeps)

	var rootTargets []string
	for _, field := range []string{pkg.Svelte, pkg.Module, pkg.Main} {
		if field != "" {
			rootTargets = append(rootTargets, normalizeRelPath(field))
		}
	}
	if len(rootTargets) > 0 {
		c.PackageExports = append(c.PackageExports, PackageExport{
			Subpath: ".",
			Targets: dedupeStrings(rootTargets),
		})
		*hasExports = true
	}

	if pkg.Exports != nil {
		extractPackageExports(pkg.Exports, ".", &c.PackageExports)
		if len(c.PackageExports) > 0 {
			*hasExports = true
		}
	}

	// Node subpath imports (`#...`) from `package.json#imports`.
	if len(pkg.Imports) > 0 {
		keys := make([]string, 0, len(pkg.Imports))
		for k := range pkg.Imports {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if !strings.HasPrefix(k, "#") {
				continue
			}
			var targets []string
			collectExportStrings(pkg.Imports[k], &targets)
			if len(targets) == 0 {
				continue
			}
			for i := range targets {
				targets[i] = normalizeRelPath(targets[i])
			}
			if idx := strings.IndexByte(k, '*'); idx >= 0 {
				prefix := k[:idx]
				repls := make([]string, 0, len(targets))
				for _, t := range targets {
					repls = append(repls, strings.Replace(t, "*", "", 1))
				}
				c.Aliases = append(c.Aliases, Alias{
					Find:         prefix,
					Replacements: repls,
					Wildcard:     true,
					Source:       "package.json#imports",
				})
			} else {
				c.Aliases = append(c.Aliases, Alias{
					Find:         k,
					Replacements: targets,
					MatchPrefix:  false,
					Source:       "package.json#imports",
				})
			}
		}
	}

	return nil
}

func extractPackageExports(val any, subpath string, out *[]PackageExport) {
	switch v := val.(type) {
	case string:
		if v != "" {
			*out = append(*out, PackageExport{
				Subpath: subpath,
				Targets: []string{normalizeRelPath(v)},
			})
		}
	case []any:
		var targets []string
		collectExportStrings(v, &targets)
		if len(targets) > 0 {
			for i := range targets {
				targets[i] = normalizeRelPath(targets[i])
			}
			*out = append(*out, PackageExport{
				Subpath: subpath,
				Targets: dedupeStrings(targets),
			})
		}
	case map[string]any:
		// Determine whether keys are subpath keys (starting with ".") or condition keys ("svelte", "import", "default", ...).
		hasSubpathKeys := false
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
			if strings.HasPrefix(k, ".") {
				hasSubpathKeys = true
			}
		}
		sort.Strings(keys)

		if hasSubpathKeys {
			for _, k := range keys {
				if strings.HasPrefix(k, ".") {
					extractPackageExports(v[k], k, out)
				}
			}
			return
		}

		// Condition object (e.g. { "svelte": "./src/lib/index.ts", "types": "./dist/index.d.ts", "default": "./dist/index.js" }).
		var targets []string
		// Prefer svelte/import/default conditions over types-only paths.
		preferredOrder := []string{"svelte", "import", "module", "default", "browser", "node"}
		seen := make(map[string]bool)
		for _, cond := range preferredOrder {
			if sub, ok := v[cond]; ok {
				seen[cond] = true
				collectExportStrings(sub, &targets)
			}
		}
		for _, k := range keys {
			if seen[k] || k == "types" {
				continue
			}
			collectExportStrings(v[k], &targets)
		}
		if len(targets) > 0 {
			for i := range targets {
				targets[i] = normalizeRelPath(targets[i])
			}
			*out = append(*out, PackageExport{
				Subpath: subpath,
				Targets: dedupeStrings(targets),
			})
		}
	}
}

func collectExportStrings(val any, out *[]string) {
	switch v := val.(type) {
	case string:
		if v != "" {
			*out = append(*out, v)
		}
	case []any:
		for _, elem := range v {
			collectExportStrings(elem, out)
		}
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if k == "types" {
				continue
			}
			collectExportStrings(v[k], out)
		}
	}
}

type rawTSConfig struct {
	Extends         any `json:"extends"`
	CompilerOptions struct {
		BaseURL string              `json:"baseUrl"`
		Paths   map[string][]string `json:"paths"`
	} `json:"compilerOptions"`
}

func (c *ProjectConfig) loadTSConfig(tsPath string, visited map[string]bool) error {
	absPath, err := filepath.Abs(tsPath)
	if err != nil {
		return err
	}
	if visited[absPath] {
		return nil
	}
	visited[absPath] = true

	raw, err := os.ReadFile(absPath)
	if err != nil {
		return err
	}

	cleaned := StripJSONC(raw)
	var cfg rawTSConfig
	if err := json.Unmarshal(cleaned, &cfg); err != nil {
		return err
	}

	relConfigFile, err := filepath.Rel(c.ProjectRoot, absPath)
	if err != nil {
		relConfigFile = filepath.Base(absPath)
	}
	relConfigFile = filepath.ToSlash(relConfigFile)
	c.LoadedConfigFiles = append(c.LoadedConfigFiles, relConfigFile)

	configDir := filepath.Dir(absPath)

	// Load extended parent configs FIRST so child configs take precedence.
	var extendList []string
	switch ext := cfg.Extends.(type) {
	case string:
		if ext != "" {
			extendList = append(extendList, ext)
		}
	case []any:
		for _, item := range ext {
			if s, ok := item.(string); ok && s != "" {
				extendList = append(extendList, s)
			}
		}
	}
	for _, ext := range extendList {
		if !strings.HasPrefix(ext, ".") && !filepath.IsAbs(ext) {
			// Skip npm package extends (e.g. `@tsconfig/svelte/tsconfig.json`).
			continue
		}
		parentPath := filepath.Join(configDir, filepath.FromSlash(ext))
		if !fileExists(parentPath) && !strings.HasSuffix(parentPath, ".json") {
			if fileExists(parentPath + ".json") {
				parentPath += ".json"
			}
		}
		if fileExists(parentPath) {
			_ = c.loadTSConfig(parentPath, visited)
		}
	}

	// Determine base directory for resolving `paths` defined in this tsconfig.
	pathsBaseDir := configDir
	if cfg.CompilerOptions.BaseURL != "" {
		baseAbs := filepath.Join(configDir, filepath.FromSlash(cfg.CompilerOptions.BaseURL))
		pathsBaseDir = baseAbs
		if rel, err := filepath.Rel(c.ProjectRoot, baseAbs); err == nil && !strings.HasPrefix(rel, "..") {
			c.BaseURL = normalizeRelPath(filepath.ToSlash(rel))
		}
	}

	if len(cfg.CompilerOptions.Paths) > 0 {
		keys := make([]string, 0, len(cfg.CompilerOptions.Paths))
		for k := range cfg.CompilerOptions.Paths {
			keys = append(keys, k)
		}
		sort.Strings(keys)

		for _, key := range keys {
			rawTargets := cfg.CompilerOptions.Paths[key]
			var resolvedTargets []string
			for _, t := range rawTargets {
				// Expand TS 5.5 `${configDir}` variable.
				t = strings.ReplaceAll(t, "${configDir}", ".")
				base := pathsBaseDir
				if strings.HasPrefix(t, "./") && cfg.CompilerOptions.BaseURL == "" {
					base = configDir
				}
				// Strip wildcard `*` for path joining, then restore if needed.
				hasStar := strings.Contains(t, "*")
				tClean := strings.Replace(t, "*", "", 1)
				absTarget := filepath.Join(base, filepath.FromSlash(tClean))
				relTarget, err := filepath.Rel(c.ProjectRoot, absTarget)
				if err != nil || strings.HasPrefix(relTarget, "..") {
					continue
				}
				relSlash := normalizeRelPath(filepath.ToSlash(relTarget))
				if hasStar && strings.HasSuffix(t, "/*") && relSlash != "" && relSlash != "." {
					relSlash += "/"
				}
				resolvedTargets = append(resolvedTargets, relSlash)
			}
			if len(resolvedTargets) == 0 {
				continue
			}

			if starIdx := strings.IndexByte(key, '*'); starIdx >= 0 {
				c.Aliases = append(c.Aliases, Alias{
					Find:         key[:starIdx],
					Replacements: resolvedTargets,
					Wildcard:     true,
					Source:       relConfigFile,
				})
			} else {
				c.Aliases = append(c.Aliases, Alias{
					Find:         key,
					Replacements: resolvedTargets,
					Wildcard:     false,
					MatchPrefix:  false,
					Source:       relConfigFile,
				})
			}
		}
	}

	return nil
}

func sortAliases(aliases []Alias) {
	sort.SliceStable(aliases, func(i, j int) bool {
		a, b := aliases[i], aliases[j]
		// Exact non-wildcard aliases before wildcard aliases of the same length,
		// and longer prefixes before shorter prefixes.
		if len(a.Find) != len(b.Find) {
			return len(a.Find) > len(b.Find)
		}
		if a.Wildcard != b.Wildcard {
			return !a.Wildcard
		}
		return a.Find < b.Find
	})
}

func normalizeRelPath(p string) string {
	p = strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	p = strings.TrimPrefix(p, "/")
	cleaned := path.Clean(p)
	cleaned = strings.TrimPrefix(cleaned, "./")
	if cleaned == "." {
		return ""
	}
	return cleaned
}

func dedupeStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func dirExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
