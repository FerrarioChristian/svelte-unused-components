package analyzer

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/FerrarioChristian/svelte-unused-components/internal/config"
	"github.com/FerrarioChristian/svelte-unused-components/internal/graph"
	"github.com/FerrarioChristian/svelte-unused-components/internal/parser"
	"github.com/FerrarioChristian/svelte-unused-components/internal/resolver"
)

// Mode controls how unused components are determined.
type Mode string

const (
	// ModeAuto uses reachability analysis when entry points are detected and falls back
	// to unreferenced mode (with a warning) if no entry points exist.
	ModeAuto Mode = "auto"
	// ModeReachability marks every component not reachable from detected entry points as unused.
	ModeReachability Mode = "reachability"
	// ModeUnreferenced reports components with zero incoming references (or recursive pruning).
	ModeUnreferenced Mode = "unreferenced"
)

// Options configures an analysis run.
type Options struct {
	TargetDir      string
	ProjectRoot    string
	Mode           Mode
	Recursive      bool
	DirectOnly     bool
	IncludeTests   bool
	IncludeStories bool
	EntryPatterns  []string
	IgnorePatterns []string
	IgnoreFile     string
	UseGitIgnore   bool
	Workers        int
}

// EntryPointInfo describes a discovered entry point and why it was classified as one.
type EntryPointInfo struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// Warning captures a non-fatal diagnostic emitted during analysis.
type Warning struct {
	File    string `json:"file,omitempty"`
	Line    int    `json:"line,omitempty"`
	Message string `json:"message"`
}

// Result holds the complete structured outcome of an analysis run.
type Result struct {
	ProjectRoot       string                  `json:"project_root"`
	TargetDir         string                  `json:"target_dir"`
	Framework         config.Framework        `json:"framework"`
	ModeUsed          Mode                    `json:"mode_used"`
	TotalFilesScanned int                     `json:"total_files_scanned"`
	TotalComponents   int                     `json:"total_components"`
	EntryPoints       []EntryPointInfo        `json:"entry_points"`
	LoadedConfigs     []string                `json:"loaded_configs,omitempty"`
	Aliases           []config.Alias          `json:"-"`
	Unused            []graph.UnusedComponent `json:"unused"`
	Warnings          []Warning               `json:"warnings,omitempty"`
	Duration          time.Duration           `json:"duration_ns"`
}

type discoveredFile struct {
	relPath     string
	absPath     string
	extKind     fileKind
	isComponent bool
	isTest      bool
	isStory     bool
	inScope     bool
}

type fileKind int

const (
	kindUnknown fileKind = iota
	kindSvelte
	kindSVX
	kindJS
	kindHTML
)

type parsedFile struct {
	info parser.ModuleInfo
	err  error
}

// Analyze scans the target Svelte project, parses source modules concurrently,
// resolves imports/aliases/globs, builds the dependency graph, and returns all
// detected unused Svelte components.
func Analyze(ctx context.Context, opts Options) (*Result, error) {
	start := time.Now()

	if opts.TargetDir == "" {
		opts.TargetDir = "."
	}
	if opts.Mode == "" {
		opts.Mode = ModeAuto
	}
	if opts.Workers <= 0 {
		opts.Workers = runtime.GOMAXPROCS(0)
		if opts.Workers < 1 {
			opts.Workers = 1
		}
	}

	absTarget, err := filepath.Abs(opts.TargetDir)
	if err != nil {
		return nil, fmt.Errorf("resolve target directory: %w", err)
	}
	targetStat, err := os.Stat(absTarget)
	if err != nil {
		return nil, fmt.Errorf("cannot access directory %q: %w", opts.TargetDir, err)
	}
	if !targetStat.IsDir() {
		return nil, fmt.Errorf("target path %q is not a directory", opts.TargetDir)
	}

	projectRoot := opts.ProjectRoot
	if projectRoot == "" {
		projectRoot, err = config.FindProjectRoot(absTarget)
		if err != nil {
			return nil, err
		}
	} else {
		projectRoot, err = filepath.Abs(projectRoot)
		if err != nil {
			return nil, fmt.Errorf("resolve project root: %w", err)
		}
		if st, statErr := os.Stat(projectRoot); statErr != nil || !st.IsDir() {
			return nil, fmt.Errorf("project root %q is not a valid directory", opts.ProjectRoot)
		}
	}

	// Ensure targetDir is inside projectRoot; if the user passed an explicit projectRoot
	// outside targetDir, treat projectRoot as targetDir.
	targetRelPrefix := ""
	if rel, relErr := filepath.Rel(projectRoot, absTarget); relErr == nil && !strings.HasPrefix(rel, "..") && rel != "." {
		targetRelPrefix = filepath.ToSlash(rel)
	}

	projCfg, err := config.Load(projectRoot)
	if err != nil {
		return nil, fmt.Errorf("load project configuration: %w", err)
	}

	ignoreMatcher, err := buildIgnoreMatcher(projectRoot, opts)
	if err != nil {
		return nil, err
	}

	// 1. Walk project root and index all relevant source files.
	files, err := discoverFiles(ctx, projectRoot, targetRelPrefix, projCfg, ignoreMatcher)
	if err != nil {
		return nil, err
	}

	relPaths := make([]string, len(files))
	for i, f := range files {
		relPaths[i] = f.relPath
	}
	res := resolver.New(projCfg, relPaths)

	// 2. Parse all discovered source files concurrently using a bounded worker pool.
	parsed, err := parseFilesConcurrently(ctx, files, opts.Workers)
	if err != nil {
		return nil, err
	}

	// 3. Build dependency graph.
	g := graph.New()
	var warnings []Warning
	for _, cw := range projCfg.Warnings {
		warnings = append(warnings, Warning{Message: cw})
	}

	totalComponents := 0
	for i, f := range files {
		if parsed[i].err != nil {
			warnings = append(warnings, Warning{
				File:    f.relPath,
				Message: fmt.Sprintf("failed to read file: %v", parsed[i].err),
			})
		}
		for _, pw := range parsed[i].info.Warnings {
			warnings = append(warnings, Warning{
				File:    f.relPath,
				Line:    pw.Line,
				Message: pw.Message,
			})
		}

		isPureBarrel := parsed[i].info.IsPureBarrel && f.extKind == kindJS
		g.AddNode(&graph.Node{
			Path:         f.relPath,
			IsComponent:  f.isComponent,
			IsTest:       f.isTest,
			IsStory:      f.isStory,
			IsPureBarrel: isPureBarrel,
			InScope:      f.inScope,
		})

		if f.isComponent && f.inScope &&
			(!f.isTest || opts.IncludeTests) &&
			(!f.isStory || opts.IncludeStories) {
			totalComponents++
		}
	}

	// Populate edges.
	for i, f := range files {
		info := parsed[i].info
		for _, imp := range info.Imports {
			target, _, ok := res.Resolve(f.relPath, imp.Specifier)
			if !ok {
				continue
			}
			switch {
			case imp.Kind == parser.ImportReExport:
				for _, re := range imp.ReExports {
					g.AddReExport(f.relPath, target, re.ExportedName, re.ImportedName)
				}
			case !imp.ImportAll && !imp.SideEffectOnly && len(imp.ImportedNames) > 0:
				g.AddSymbolDep(f.relPath, target, imp.ImportedNames)
			default:
				g.AddWholeDep(f.relPath, target)
			}
		}
		for _, gc := range info.GlobCalls {
			for _, target := range res.ResolveGlob(f.relPath, gc.Patterns) {
				g.AddWholeDep(f.relPath, target)
			}
		}
	}

	// 4. Identify entry points.
	markEntryPoints(g, projCfg, res, files, opts)
	entryNodes := g.EntryPoints()
	entryInfos := make([]EntryPointInfo, len(entryNodes))
	for i, ep := range entryNodes {
		entryInfos[i] = EntryPointInfo{
			Path:   ep.Path,
			Reason: ep.EntryReason,
		}
	}

	// 5. Run dead-code analysis according to selected mode.
	modeUsed := opts.Mode
	var unused []graph.UnusedComponent

	switch opts.Mode {
	case ModeUnreferenced:
		unused = g.AnalyzeUnreferenced(graph.UnreferencedOptions{
			Recursive:      opts.Recursive,
			IncludeTests:   opts.IncludeTests,
			IncludeStories: opts.IncludeStories,
		})
	case ModeReachability:
		if len(entryNodes) == 0 {
			warnings = append(warnings, Warning{
				Message: "reachability mode requested, but no entry points were detected; pass --entry to specify entry points",
			})
		}
		unused = g.AnalyzeReachability(graph.ReachabilityOptions{
			IncludeTests:   opts.IncludeTests,
			IncludeStories: opts.IncludeStories,
			DirectOnly:     opts.DirectOnly,
		})
	default: // ModeAuto
		if len(entryNodes) > 0 {
			modeUsed = ModeReachability
			unused = g.AnalyzeReachability(graph.ReachabilityOptions{
				IncludeTests:   opts.IncludeTests,
				IncludeStories: opts.IncludeStories,
				DirectOnly:     opts.DirectOnly,
			})
		} else {
			modeUsed = ModeUnreferenced
			warnings = append(warnings, Warning{
				Message: "no entry points detected; fell back to unreferenced mode (pass --entry to enable full reachability analysis)",
			})
			unused = g.AnalyzeUnreferenced(graph.UnreferencedOptions{
				Recursive:      opts.Recursive,
				IncludeTests:   opts.IncludeTests,
				IncludeStories: opts.IncludeStories,
			})
		}
	}

	if unused == nil {
		unused = []graph.UnusedComponent{}
	}

	sort.Slice(warnings, func(i, j int) bool {
		if warnings[i].File != warnings[j].File {
			return warnings[i].File < warnings[j].File
		}
		if warnings[i].Line != warnings[j].Line {
			return warnings[i].Line < warnings[j].Line
		}
		return warnings[i].Message < warnings[j].Message
	})

	return &Result{
		ProjectRoot:       projectRoot,
		TargetDir:         absTarget,
		Framework:         projCfg.Framework,
		ModeUsed:          modeUsed,
		TotalFilesScanned: len(files),
		TotalComponents:   totalComponents,
		EntryPoints:       entryInfos,
		LoadedConfigs:     projCfg.LoadedConfigFiles,
		Aliases:           projCfg.Aliases,
		Unused:            unused,
		Warnings:          warnings,
		Duration:          time.Since(start),
	}, nil
}

func buildIgnoreMatcher(projectRoot string, opts Options) (*config.IgnoreMatcher, error) {
	m := &config.IgnoreMatcher{}

	if opts.UseGitIgnore {
		gi := filepath.Join(projectRoot, ".gitignore")
		if _, err := os.Stat(gi); err == nil {
			_ = m.LoadFile(gi)
		}
	}

	// Auto-load `.sucignore` at project root when present.
	sucIgnore := filepath.Join(projectRoot, ".sucignore")
	if _, err := os.Stat(sucIgnore); err == nil {
		if err := m.LoadFile(sucIgnore); err != nil {
			return nil, fmt.Errorf("read %s: %w", sucIgnore, err)
		}
	}

	if opts.IgnoreFile != "" {
		if err := m.LoadFile(opts.IgnoreFile); err != nil {
			return nil, fmt.Errorf("read ignore file %q: %w", opts.IgnoreFile, err)
		}
	}

	for _, pat := range opts.IgnorePatterns {
		m.AddPattern(pat)
	}

	return m, nil
}

func discoverFiles(
	ctx context.Context,
	projectRoot string,
	targetRelPrefix string,
	projCfg *config.ProjectConfig,
	ignoreMatcher *config.IgnoreMatcher,
) ([]discoveredFile, error) {
	viteHTMLInputs := make(map[string]bool)
	for _, inp := range projCfg.ViteInputs {
		viteHTMLInputs[inp] = true
	}

	var files []discoveredFile

	err := filepath.WalkDir(projectRoot, func(absPath string, d fs.DirEntry, walkErr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if walkErr != nil {
			// Skip unreadable subdirectories rather than crashing the whole run.
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		if absPath == projectRoot {
			return nil
		}

		relOS, err := filepath.Rel(projectRoot, absPath)
		if err != nil {
			return nil
		}
		rel := filepath.ToSlash(relOS)

		if d.IsDir() {
			if config.DefaultExcludedDirs[d.Name()] {
				return filepath.SkipDir
			}
			if ignoreMatcher.Match(rel, true) {
				return filepath.SkipDir
			}
			return nil
		}

		if ignoreMatcher.Match(rel, false) {
			return nil
		}

		kind := classifyFileKind(rel, viteHTMLInputs)
		if kind == kindUnknown {
			return nil
		}

		inScope := targetRelPrefix == "" || rel == targetRelPrefix || strings.HasPrefix(rel, targetRelPrefix+"/")
		files = append(files, discoveredFile{
			relPath:     rel,
			absPath:     absPath,
			extKind:     kind,
			isComponent: kind == kindSvelte,
			isTest:      isTestFile(rel),
			isStory:     isStoryFile(rel),
			inScope:     inScope,
		})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk project directory: %w", err)
	}

	sort.Slice(files, func(i, j int) bool {
		return files[i].relPath < files[j].relPath
	})
	return files, nil
}

func classifyFileKind(relPath string, viteHTMLInputs map[string]bool) fileKind {
	lower := strings.ToLower(relPath)

	// Skip TypeScript declaration files (`.d.ts`, `.d.mts`, `.d.cts`).
	if strings.HasSuffix(lower, ".d.ts") || strings.HasSuffix(lower, ".d.mts") || strings.HasSuffix(lower, ".d.cts") {
		return kindUnknown
	}

	switch path.Ext(lower) {
	case ".svelte":
		return kindSvelte
	case ".svx":
		return kindSVX
	case ".js", ".ts", ".mjs", ".cjs", ".mts", ".cts", ".jsx", ".tsx":
		return kindJS
	case ".html":
		// Only index root `index.html` or HTML files explicitly listed in Vite rollupOptions.input.
		if lower == "index.html" || viteHTMLInputs[relPath] {
			return kindHTML
		}
		return kindUnknown
	default:
		return kindUnknown
	}
}

func parseFilesConcurrently(ctx context.Context, files []discoveredFile, workers int) ([]parsedFile, error) {
	results := make([]parsedFile, len(files))
	if len(files) == 0 {
		return results, nil
	}
	if workers > len(files) {
		workers = len(files)
	}

	var nextIdx atomic.Int64
	var wg sync.WaitGroup
	wg.Add(workers)

	for range workers {
		go func() {
			defer wg.Done()
			for {
				if ctx.Err() != nil {
					return
				}
				idx := int(nextIdx.Add(1) - 1)
				if idx >= len(files) {
					return
				}
				f := files[idx]
				raw, err := os.ReadFile(f.absPath)
				if err != nil {
					results[idx] = parsedFile{err: err}
					continue
				}
				src := string(raw)
				var info parser.ModuleInfo
				switch f.extKind {
				case kindSvelte:
					info = parser.ParseSvelte(src)
				case kindSVX:
					info = parser.ParseSVX(src)
				case kindJS:
					info = parser.ParseJS(src)
				case kindHTML:
					info = parser.ParseHTML(src)
				}
				results[idx] = parsedFile{info: info}
			}
		}()
	}

	wg.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return results, nil
}

func markEntryPoints(
	g *graph.Graph,
	cfg *config.ProjectConfig,
	res *resolver.Resolver,
	files []discoveredFile,
	opts Options,
) {
	mark := func(relPath, reason string) {
		node := g.Node(relPath)
		if node == nil || node.IsEntryPoint {
			return
		}
		node.IsEntryPoint = true
		node.EntryReason = reason
	}

	paramsPrefix := strings.TrimSuffix(cfg.ParamsDir, "/")

	// 1. SvelteKit route files (`+page.svelte`, `+layout.svelte`, `+error.svelte`, `+page.ts`, `+server.ts`, etc.).
	hasAnySvelteKitRoutes := false
	for _, f := range files {
		if f.isTest || f.isStory {
			continue
		}
		if isSvelteKitRouteFile(path.Base(f.relPath)) {
			mark(f.relPath, "sveltekit route")
			hasAnySvelteKitRoutes = true
		}
	}

	// SvelteKit hooks, params, service worker, instrumentation.
	if cfg.Framework == config.FrameworkSvelteKit || hasAnySvelteKitRoutes {
		for _, hookBase := range []string{cfg.HooksClient, cfg.HooksServer, cfg.HooksUniversal} {
			if target, ok := res.ResolveCandidate(hookBase); ok {
				mark(target, "sveltekit hook")
			}
		}
		if target, ok := res.ResolveCandidate(cfg.ServiceWorker); ok {
			mark(target, "sveltekit service worker")
		}
		if target, ok := res.ResolveCandidate("src/instrumentation.server"); ok {
			mark(target, "sveltekit instrumentation")
		}
		if paramsPrefix != "" {
			for _, f := range files {
				if strings.HasPrefix(f.relPath, paramsPrefix+"/") && f.extKind == kindJS && !f.isTest {
					mark(f.relPath, "sveltekit param matcher")
				}
			}
		}
	}

	// 2. HTML entry files (`index.html` and Vite `build.rollupOptions.input`).
	if node := g.Node("index.html"); node != nil {
		mark("index.html", "html entry")
	}
	for _, inp := range cfg.ViteInputs {
		if target, ok := res.ResolveCandidate(inp); ok {
			mark(target, "vite rollup input")
		}
	}

	// 3. `package.json` entry exports (`svelte`, `main`, `module`, `exports`).
	for _, exp := range cfg.PackageExports {
		for _, t := range exp.Targets {
			if strings.Contains(t, "*") {
				for _, f := range files {
					if config.MatchGlob(t, f.relPath) {
						mark(f.relPath, "package.json export")
					}
				}
				continue
			}
			if target, ok := res.ResolveCandidate(t); ok {
				mark(target, "package.json export")
			}
		}
	}

	// 4. User-specified `--entry` patterns.
	for _, pat := range opts.EntryPatterns {
		pat = strings.TrimSpace(pat)
		if pat == "" {
			continue
		}
		if target, ok := res.ResolveCandidate(pat); ok {
			mark(target, "user --entry")
			continue
		}
		for _, f := range files {
			if config.MatchGlob(pat, f.relPath) {
				mark(f.relPath, "user --entry")
			}
		}
	}

	// 5. Fallback conventional SPA entries ONLY when no framework/package/HTML/user entry points were found.
	if len(g.EntryPoints()) == 0 {
		for _, cand := range []string{"src/main", "src/index"} {
			if target, ok := res.ResolveCandidate(cand); ok {
				mark(target, "conventional entry")
			}
		}
	}

	// 6. Optional test / story entry points when requested.
	if opts.IncludeTests {
		for _, f := range files {
			if f.isTest {
				mark(f.relPath, "test file")
			}
		}
	}
	if opts.IncludeStories {
		for _, f := range files {
			if f.isStory {
				mark(f.relPath, "story file")
			}
		}
	}
}

func isSvelteKitRouteFile(base string) bool {
	if !strings.HasPrefix(base, "+") {
		return false
	}
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)

	switch ext {
	case ".svelte", ".svx":
		if stem == "+page" || stem == "+layout" || stem == "+error" {
			return true
		}
		// SvelteKit named layout overrides: `+page@foo.svelte`, `+page@.svelte`, `+layout@(group).svelte`
		if strings.HasPrefix(stem, "+page@") || strings.HasPrefix(stem, "+layout@") {
			return true
		}
	case ".ts", ".js", ".mts", ".mjs":
		switch stem {
		case "+page", "+page.server", "+layout", "+layout.server", "+server":
			return true
		}
	}
	return false
}

func isTestFile(relPath string) bool {
	lower := strings.ToLower(relPath)
	base := path.Base(lower)
	if strings.Contains(base, ".test.") || strings.Contains(base, ".spec.") {
		return true
	}
	segs := strings.Split(lower, "/")
	for i, seg := range segs {
		switch seg {
		case "__tests__", "__mocks__", "e2e", "playwright", "cypress":
			return true
		case "test", "tests":
			// Only treat top-level `test/` or `tests/` directories as automated test roots,
			// not feature directories nested inside `src/` (e.g. `src/routes/test/+page.svelte`).
			if i == 0 {
				return true
			}
		}
	}
	return false
}

func isStoryFile(relPath string) bool {
	lower := strings.ToLower(relPath)
	base := path.Base(lower)
	if strings.Contains(base, ".stories.") || strings.Contains(base, ".story.") {
		return true
	}
	for _, seg := range strings.Split(lower, "/") {
		if seg == ".storybook" {
			return true
		}
	}
	return false
}
