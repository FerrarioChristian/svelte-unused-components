package graph

import "sort"

// UnusedReason classifies why a Svelte component was reported as unused.
type UnusedReason string

const (
	// ReasonUnreferenced means no other file in the project imports this component.
	ReasonUnreferenced UnusedReason = "unreferenced"
	// ReasonUnreachable means the component is imported only by other unused/unreachable
	// files or participates solely in a dead cycle unreachable from any entry point.
	ReasonUnreachable UnusedReason = "unreachable"
	// ReasonOnlyInBarrels means the component is only re-exported by barrel file(s)
	// whose export of this component is never imported anywhere.
	ReasonOnlyInBarrels UnusedReason = "only_in_barrels"
	// ReasonOnlyInTests means the component is only imported by test or story files
	// and never referenced by production code.
	ReasonOnlyInTests UnusedReason = "only_in_tests"
)

// SymbolDep records named symbols imported from a target module.
type SymbolDep struct {
	Target string
	Names  []string
}

// ReExportTarget maps a re-exported name to a target module and imported name.
type ReExportTarget struct {
	Target       string
	ImportedName string // "default", "*", or named export
}

// Node represents a source file in the project dependency graph.
type Node struct {
	Path         string
	IsComponent  bool
	IsEntryPoint bool
	EntryReason  string
	IsTest       bool
	IsStory      bool
	IsPureBarrel bool
	InScope      bool

	WholeDeps      []string
	SymbolDeps     []SymbolDep
	NamedReExports map[string][]ReExportTarget
	StarReExports  []string

	importers map[string]struct{}
}

// UnusedComponent describes a detected unused Svelte component along with diagnostic context.
type UnusedComponent struct {
	Path       string       `json:"path"`
	Reason     UnusedReason `json:"reason"`
	ImportedBy []string     `json:"imported_by,omitempty"`
}

// Graph holds the project module dependency graph.
type Graph struct {
	nodes map[string]*Node
}

// New creates an empty dependency graph.
func New() *Graph {
	return &Graph{
		nodes: make(map[string]*Node),
	}
}

// AddNode inserts or replaces a node in the graph.
func (g *Graph) AddNode(n *Node) {
	if n.importers == nil {
		n.importers = make(map[string]struct{})
	}
	if n.NamedReExports == nil {
		n.NamedReExports = make(map[string][]ReExportTarget)
	}
	g.nodes[n.Path] = n
}

// Node returns the node for relPath, or nil if absent.
func (g *Graph) Node(relPath string) *Node {
	return g.nodes[relPath]
}

// Nodes returns all nodes in deterministic sorted path order.
func (g *Graph) Nodes() []*Node {
	out := make([]*Node, 0, len(g.nodes))
	for _, n := range g.nodes {
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Path < out[j].Path
	})
	return out
}

// AddWholeDep records an unconditional module-level dependency `from -> to`.
func (g *Graph) AddWholeDep(from, to string) {
	src := g.nodes[from]
	dst := g.nodes[to]
	if src == nil || dst == nil {
		return
	}
	src.WholeDeps = append(src.WholeDeps, to)
	if from != to {
		dst.importers[from] = struct{}{}
	}
}

// AddSymbolDep records that `from` imports specific symbol names from `to`.
func (g *Graph) AddSymbolDep(from, to string, names []string) {
	src := g.nodes[from]
	dst := g.nodes[to]
	if src == nil || dst == nil || len(names) == 0 {
		return
	}
	src.SymbolDeps = append(src.SymbolDeps, SymbolDep{
		Target: to,
		Names:  names,
	})
	if from != to {
		dst.importers[from] = struct{}{}
	}
}

// AddReExport records a re-export edge on a barrel node `from`.
func (g *Graph) AddReExport(from, to, exportedName, importedName string) {
	src := g.nodes[from]
	dst := g.nodes[to]
	if src == nil || dst == nil {
		return
	}
	if exportedName == "*" {
		src.StarReExports = append(src.StarReExports, to)
	} else {
		src.NamedReExports[exportedName] = append(src.NamedReExports[exportedName], ReExportTarget{
			Target:       to,
			ImportedName: importedName,
		})
	}
	if from != to {
		dst.importers[from] = struct{}{}
	}
}

// EntryPoints returns all nodes marked as entry points in sorted path order.
func (g *Graph) EntryPoints() []*Node {
	var eps []*Node
	for _, n := range g.nodes {
		if n.IsEntryPoint {
			eps = append(eps, n)
		}
	}
	sort.Slice(eps, func(i, j int) bool {
		return eps[i].Path < eps[j].Path
	})
	return eps
}

// ReachabilityOptions configures reachability analysis.
type ReachabilityOptions struct {
	IncludeTests   bool
	IncludeStories bool
	DirectOnly     bool
}

type reachWorkItem struct {
	path   string
	symbol string // "*" for whole module / all exports, or a specific exported symbol name
}

// AnalyzeReachability computes all Svelte components within scope that are NOT
// reachable from any entry point, using symbol-aware traversal across pure barrel files.
func (g *Graph) AnalyzeReachability(opts ReachabilityOptions) []UnusedComponent {
	fileReached := make(map[string]bool)
	wholeExpanded := make(map[string]bool)
	barrelSideEffectsDone := make(map[string]bool)
	symbolExpanded := make(map[string]map[string]bool)

	var queue []reachWorkItem
	enqueue := func(p, sym string) {
		node := g.nodes[p]
		if node == nil {
			return
		}
		if !node.IsPureBarrel {
			sym = "*"
		}
		if sym == "*" {
			if wholeExpanded[p] {
				return
			}
		} else {
			if wholeExpanded[p] {
				return
			}
			if symbolExpanded[p] != nil && symbolExpanded[p][sym] {
				return
			}
		}
		queue = append(queue, reachWorkItem{path: p, symbol: sym})
	}

	for _, ep := range g.EntryPoints() {
		enqueue(ep.Path, "*")
	}

	for len(queue) > 0 {
		item := queue[0]
		queue = queue[1:]

		node := g.nodes[item.path]
		if node == nil {
			continue
		}
		fileReached[node.Path] = true

		if !node.IsPureBarrel {
			if wholeExpanded[node.Path] {
				continue
			}
			wholeExpanded[node.Path] = true

			for _, dep := range node.WholeDeps {
				enqueue(dep, "*")
			}
			for _, sdep := range node.SymbolDeps {
				target := g.nodes[sdep.Target]
				if target != nil && target.IsPureBarrel {
					for _, sym := range sdep.Names {
						enqueue(sdep.Target, sym)
					}
				} else {
					enqueue(sdep.Target, "*")
				}
			}
			// Non-pure barrels may also contain re-exports alongside runtime code:
			// conservatively follow all of them whenever the file is reached.
			for _, targets := range node.NamedReExports {
				for _, rt := range targets {
					target := g.nodes[rt.Target]
					if target != nil && target.IsPureBarrel && rt.ImportedName != "*" {
						enqueue(rt.Target, rt.ImportedName)
					} else {
						enqueue(rt.Target, "*")
					}
				}
			}
			for _, starTarget := range node.StarReExports {
				enqueue(starTarget, "*")
			}
			continue
		}

		// Pure barrel traversal.
		if !barrelSideEffectsDone[node.Path] {
			barrelSideEffectsDone[node.Path] = true
			for _, dep := range node.WholeDeps {
				enqueue(dep, "*")
			}
		}

		if item.symbol == "*" {
			if wholeExpanded[node.Path] {
				continue
			}
			wholeExpanded[node.Path] = true

			for _, targets := range node.NamedReExports {
				for _, rt := range targets {
					target := g.nodes[rt.Target]
					if target != nil && target.IsPureBarrel && rt.ImportedName != "*" {
						enqueue(rt.Target, rt.ImportedName)
					} else {
						enqueue(rt.Target, "*")
					}
				}
			}
			for _, starTarget := range node.StarReExports {
				enqueue(starTarget, "*")
			}
			continue
		}

		// Specific symbol requested from a pure barrel.
		if wholeExpanded[node.Path] {
			continue
		}
		if symbolExpanded[node.Path] == nil {
			symbolExpanded[node.Path] = make(map[string]bool)
		}
		if symbolExpanded[node.Path][item.symbol] {
			continue
		}
		symbolExpanded[node.Path][item.symbol] = true

		if targets, ok := node.NamedReExports[item.symbol]; ok {
			for _, rt := range targets {
				target := g.nodes[rt.Target]
				if target != nil && target.IsPureBarrel && rt.ImportedName != "*" {
					enqueue(rt.Target, rt.ImportedName)
				} else {
					enqueue(rt.Target, "*")
				}
			}
		} else {
			// Forward lookup through `export * from ...` chains.
			for _, starTarget := range node.StarReExports {
				target := g.nodes[starTarget]
				if target != nil && target.IsPureBarrel {
					enqueue(starTarget, item.symbol)
				} else {
					enqueue(starTarget, "*")
				}
			}
		}
	}

	var unused []UnusedComponent
	for _, node := range g.Nodes() {
		if !isCandidateComponent(node, opts.IncludeTests, opts.IncludeStories) {
			continue
		}
		if fileReached[node.Path] {
			continue
		}
		uc := g.classifyUnused(node, opts.IncludeTests, opts.IncludeStories)
		if opts.DirectOnly && uc.Reason != ReasonUnreferenced {
			continue
		}
		unused = append(unused, uc)
	}
	return unused
}

// UnreferencedOptions configures fallback reference-count analysis (used when
// no entry points exist or when `--mode=unreferenced` is explicitly requested).
type UnreferencedOptions struct {
	Recursive      bool
	IncludeTests   bool
	IncludeStories bool
}

// AnalyzeUnreferenced detects Svelte components with zero non-self importers.
// When Recursive is true, components imported solely by already-unused components
// are iteratively pruned as well.
func (g *Graph) AnalyzeUnreferenced(opts UnreferencedOptions) []UnusedComponent {
	removed := make(map[string]bool)
	firstWave := make(map[string]bool)

	isActiveImporter := func(imp *Node) bool {
		if imp == nil || removed[imp.Path] {
			return false
		}
		if imp.IsTest && !opts.IncludeTests {
			return false
		}
		if imp.IsStory && !opts.IncludeStories {
			return false
		}
		return true
	}

	wave := 0
	for {
		var newlyUnused []string
		for _, node := range g.Nodes() {
			if removed[node.Path] || node.IsEntryPoint {
				continue
			}
			if !isCandidateComponent(node, opts.IncludeTests, opts.IncludeStories) {
				continue
			}

			hasActive := false
			for impPath := range node.importers {
				if isActiveImporter(g.nodes[impPath]) {
					hasActive = true
					break
				}
			}
			if !hasActive {
				newlyUnused = append(newlyUnused, node.Path)
			}
		}

		if len(newlyUnused) == 0 {
			break
		}
		for _, p := range newlyUnused {
			removed[p] = true
			if wave == 0 {
				firstWave[p] = true
			}
		}
		if !opts.Recursive {
			break
		}
		wave++
	}

	var unused []UnusedComponent
	for _, node := range g.Nodes() {
		if !removed[node.Path] {
			continue
		}
		uc := g.classifyUnused(node, opts.IncludeTests, opts.IncludeStories)
		if !firstWave[node.Path] && uc.Reason == ReasonUnreferenced {
			uc.Reason = ReasonUnreachable
		}
		unused = append(unused, uc)
	}
	return unused
}

func isCandidateComponent(n *Node, includeTests, includeStories bool) bool {
	if !n.IsComponent || !n.InScope || n.IsEntryPoint {
		return false
	}
	if n.IsTest && !includeTests {
		return false
	}
	if n.IsStory && !includeStories {
		return false
	}
	return true
}

func (g *Graph) classifyUnused(node *Node, includeTests, includeStories bool) UnusedComponent {
	var prodImporters []string
	var barrelImporters []string
	var testOrStoryImporters []string

	for impPath := range node.importers {
		imp := g.nodes[impPath]
		if imp == nil {
			continue
		}
		if (imp.IsTest && !includeTests) || (imp.IsStory && !includeStories) {
			testOrStoryImporters = append(testOrStoryImporters, impPath)
			continue
		}
		if imp.IsPureBarrel {
			barrelImporters = append(barrelImporters, impPath)
			continue
		}
		prodImporters = append(prodImporters, impPath)
	}

	sort.Strings(prodImporters)
	sort.Strings(barrelImporters)
	sort.Strings(testOrStoryImporters)

	switch {
	case len(prodImporters) > 0:
		all := append(prodImporters, barrelImporters...)
		sort.Strings(all)
		return UnusedComponent{
			Path:       node.Path,
			Reason:     ReasonUnreachable,
			ImportedBy: all,
		}
	case len(barrelImporters) > 0:
		return UnusedComponent{
			Path:       node.Path,
			Reason:     ReasonOnlyInBarrels,
			ImportedBy: barrelImporters,
		}
	case len(testOrStoryImporters) > 0:
		return UnusedComponent{
			Path:       node.Path,
			Reason:     ReasonOnlyInTests,
			ImportedBy: testOrStoryImporters,
		}
	default:
		return UnusedComponent{
			Path:   node.Path,
			Reason: ReasonUnreferenced,
		}
	}
}
