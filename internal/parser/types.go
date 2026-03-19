package parser

// ImportKind classifies how a module specifier was referenced.
type ImportKind int

const (
	// ImportStatic represents an ES static import declaration (`import ... from 'spec'`).
	ImportStatic ImportKind = iota
	// ImportDynamic represents a dynamic import expression (`import('spec')`).
	ImportDynamic
	// ImportRequire represents a CommonJS require call (`require('spec')` or `import x = require('spec')`).
	ImportRequire
	// ImportReExport represents an ES re-export declaration (`export ... from 'spec'`).
	ImportReExport
)

func (k ImportKind) String() string {
	switch k {
	case ImportStatic:
		return "static"
	case ImportDynamic:
		return "dynamic"
	case ImportRequire:
		return "require"
	case ImportReExport:
		return "re-export"
	default:
		return "unknown"
	}
}

// ReExportBinding maps a symbol exported by the current module to the symbol
// imported from the target module.
//
// Examples:
//   - `export { default as Button } from './Button.svelte'` -> ExportedName: "Button", ImportedName: "default"
//   - `export { Foo } from './mod'`                         -> ExportedName: "Foo", ImportedName: "Foo"
//   - `export * from './mod'`                               -> ExportedName: "*", ImportedName: "*"
//   - `export * as UI from './mod'`                         -> ExportedName: "UI", ImportedName: "*"
type ReExportBinding struct {
	ExportedName string
	ImportedName string
}

// ImportSpec describes a single static, dynamic, require, or re-export reference.
type ImportSpec struct {
	Specifier      string
	Kind           ImportKind
	IsType         bool
	Line           int
	SideEffectOnly bool
	ImportAll      bool
	ImportedNames  []string
	ReExports      []ReExportBinding
}

// GlobPattern is a single pattern inside a dynamic import template or import.meta.glob call.
type GlobPattern struct {
	Pattern string
	Negated bool
}

// GlobCall represents a single `import.meta.glob(...)` or dynamic template `import(...)`
// call whose patterns (including negations) are evaluated together.
type GlobCall struct {
	Patterns []GlobPattern
	Line     int
}

// ParseWarning records non-fatal analysis limitations (e.g., opaque dynamic imports).
type ParseWarning struct {
	Line    int
	Message string
}

// ModuleInfo holds all module dependency information extracted from a source file.
type ModuleInfo struct {
	Imports            []ImportSpec
	GlobCalls          []GlobCall
	Warnings           []ParseWarning
	IsPureBarrel       bool
	HasNonReExportCode bool
}

// ScriptBlock represents a top-level `<script>` block extracted from a Svelte or HTML file.
type ScriptBlock struct {
	Content   string
	Lang      string
	Src       string
	IsModule  bool
	StartLine int // 1-based line number where Content begins in the parent file
}
