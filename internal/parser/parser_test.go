package parser

import (
	"reflect"
	"testing"
)

func TestParseJS_StaticImports(t *testing.T) {
	src := `
// import CommentedOut from './CommentedOut.svelte';
/* import BlockCommented from './BlockCommented.svelte'; */
const str = "import Fake from './Fake.svelte'";
const tpl = ` + "`import FakeTpl from './FakeTpl.svelte'`" + `;
const re = /import FakeRe from '\.\/FakeRe\.svelte'/gi;
const div = (10 + 20) / 5 / 2;
const obj = { import: './NotAnImport.svelte', export: './NotAnExport.svelte' };
obj.import('./MethodCall.svelte');
obj.require('./MethodRequire.svelte');

import Button from './Button.svelte';
import { Card, Modal as Dialog, "kebab-name" as Kebab } from './components';
import DefaultComp, { helper, type Props } from './DefaultComp.svelte';
import * as Icons from './icons';
import './global.css';
import type TypeOnly from './TypeOnly.svelte';
import { type OnlyA, type OnlyB } from './TypesOnly';
import type from './LiteralTypeDefault.svelte';
import { type as renamedType, type as as renamedAs } from './EdgeTypes';
import Legacy = require('./Legacy.svelte');
import Data from './data.json' with { type: 'json' };
`
	info := ParseJS(src)

	if info.IsPureBarrel {
		t.Fatalf("expected IsPureBarrel=false for module with runtime code")
	}
	if len(info.Warnings) != 0 {
		t.Fatalf("expected 0 warnings, got %+v", info.Warnings)
	}

	wantSpecs := []struct {
		specifier      string
		kind           ImportKind
		isType         bool
		sideEffectOnly bool
		importAll      bool
		names          []string
	}{
		{"./Button.svelte", ImportStatic, false, false, false, []string{"default"}},
		{"./components", ImportStatic, false, false, false, []string{"Card", "Modal", "kebab-name"}},
		{"./DefaultComp.svelte", ImportStatic, false, false, false, []string{"default", "helper", "Props"}},
		{"./icons", ImportStatic, false, false, true, nil},
		{"./global.css", ImportStatic, false, true, false, nil},
		{"./TypeOnly.svelte", ImportStatic, true, false, false, []string{"default"}},
		{"./TypesOnly", ImportStatic, true, false, false, []string{"OnlyA", "OnlyB"}},
		{"./LiteralTypeDefault.svelte", ImportStatic, false, false, false, []string{"default"}},
		{"./EdgeTypes", ImportStatic, false, false, false, []string{"type", "as"}},
		{"./Legacy.svelte", ImportRequire, false, false, true, nil},
		{"./data.json", ImportStatic, false, false, false, []string{"default"}},
	}

	if len(info.Imports) != len(wantSpecs) {
		t.Fatalf("got %d imports, want %d:\ngot: %+v", len(info.Imports), len(wantSpecs), info.Imports)
	}

	// Note: Legacy = require(...) is emitted immediately when encountered, while static imports
	// are emitted in finalizeBarrel(), so verify by specifier lookup.
	bySpec := make(map[string]ImportSpec, len(info.Imports))
	for _, imp := range info.Imports {
		bySpec[imp.Specifier] = imp
	}

	for _, want := range wantSpecs {
		got, ok := bySpec[want.specifier]
		if !ok {
			t.Errorf("missing expected import %q", want.specifier)
			continue
		}
		if got.Kind != want.kind {
			t.Errorf("%q: Kind = %v, want %v", want.specifier, got.Kind, want.kind)
		}
		if got.IsType != want.isType {
			t.Errorf("%q: IsType = %v, want %v", want.specifier, got.IsType, want.isType)
		}
		if got.SideEffectOnly != want.sideEffectOnly {
			t.Errorf("%q: SideEffectOnly = %v, want %v", want.specifier, got.SideEffectOnly, want.sideEffectOnly)
		}
		if got.ImportAll != want.importAll {
			t.Errorf("%q: ImportAll = %v, want %v", want.specifier, got.ImportAll, want.importAll)
		}
		if !reflect.DeepEqual(got.ImportedNames, want.names) {
			t.Errorf("%q: ImportedNames = %v, want %v", want.specifier, got.ImportedNames, want.names)
		}
	}
}

func TestParseJS_DynamicImportsAndGlobs(t *testing.T) {
	src := `
async function load(name: string, flag: boolean) {
	const a = await import('./LazyModal.svelte');
	const b = await import(` + "`./StaticTemplate.svelte`" + `);
	const c = await import(flag ? './BranchA.svelte' : './BranchB.svelte');
	const d = await import(` + "`./icons/${name}.svelte`" + `);
	const e = await import('./widgets/' + name + '/Index.svelte');
	const f = await import(completelyDynamicVar);
	const g = import.meta.glob('./pages/*.svelte', { eager: true });
	const h = import.meta.glob(['./cards/**/*.svelte', '!./cards/Legacy.svelte']);
	const i = import.meta.globEager('./eager/*.svelte');
	const j = require('./CjsComponent.svelte');
}
`
	info := ParseJS(src)

	wantImports := map[string]ImportKind{
		"./LazyModal.svelte":      ImportDynamic,
		"./StaticTemplate.svelte": ImportDynamic,
		"./BranchA.svelte":        ImportDynamic,
		"./BranchB.svelte":        ImportDynamic,
		"./CjsComponent.svelte":   ImportRequire,
	}
	if len(info.Imports) != len(wantImports) {
		t.Fatalf("got %d imports, want %d: %+v", len(info.Imports), len(wantImports), info.Imports)
	}
	for _, imp := range info.Imports {
		wantKind, ok := wantImports[imp.Specifier]
		if !ok {
			t.Errorf("unexpected import %+v", imp)
			continue
		}
		if imp.Kind != wantKind {
			t.Errorf("%q: Kind = %v, want %v", imp.Specifier, imp.Kind, wantKind)
		}
	}

	wantGlobs := [][]GlobPattern{
		{{Pattern: "./icons/**.svelte"}},
		{{Pattern: "./widgets/**/Index.svelte"}},
		{{Pattern: "./pages/*.svelte"}},
		{{Pattern: "./cards/**/*.svelte"}, {Pattern: "./cards/Legacy.svelte", Negated: true}},
		{{Pattern: "./eager/*.svelte"}},
	}
	if len(info.GlobCalls) != len(wantGlobs) {
		t.Fatalf("got %d glob calls, want %d: %+v", len(info.GlobCalls), len(wantGlobs), info.GlobCalls)
	}
	for i, want := range wantGlobs {
		if !reflect.DeepEqual(info.GlobCalls[i].Patterns, want) {
			t.Errorf("glob[%d] = %+v, want %+v", i, info.GlobCalls[i].Patterns, want)
		}
	}

	if len(info.Warnings) != 1 {
		t.Fatalf("expected 1 warning for opaque dynamic import, got %+v", info.Warnings)
	}
}

func TestParseJS_PureBarrelDirectReExports(t *testing.T) {
	src := `
export { default as Button } from './Button.svelte';
export { default as Modal } from './Modal.svelte';
export { helper as utilHelper } from './utils';
export * from './forms';
export * as Charts from './charts';
`
	info := ParseJS(src)
	if !info.IsPureBarrel {
		t.Fatalf("expected IsPureBarrel=true")
	}
	if len(info.Imports) != 5 {
		t.Fatalf("got %d re-exports, want 5: %+v", len(info.Imports), info.Imports)
	}
	if !reflect.DeepEqual(info.Imports[0].ReExports, []ReExportBinding{{ExportedName: "Button", ImportedName: "default"}}) {
		t.Errorf("unexpected Button re-export: %+v", info.Imports[0])
	}
	if !reflect.DeepEqual(info.Imports[3].ReExports, []ReExportBinding{{ExportedName: "*", ImportedName: "*"}}) {
		t.Errorf("unexpected star re-export: %+v", info.Imports[3])
	}
	if !reflect.DeepEqual(info.Imports[4].ReExports, []ReExportBinding{{ExportedName: "Charts", ImportedName: "*"}}) {
		t.Errorf("unexpected ns re-export: %+v", info.Imports[4])
	}
}

func TestParseJS_PureBarrelImportThenExport(t *testing.T) {
	src := `
import Button from './Button.svelte';
import Modal from './Modal.svelte';
import * as Icons from './icons';

export { Button, Modal as Dialog, Icons };
`
	info := ParseJS(src)
	if !info.IsPureBarrel {
		t.Fatalf("expected IsPureBarrel=true for import+export barrel")
	}
	if len(info.Imports) != 3 {
		t.Fatalf("got %d imports, want 3: %+v", len(info.Imports), info.Imports)
	}
	for _, imp := range info.Imports {
		if imp.Kind != ImportReExport {
			t.Errorf("expected ImportReExport for %q, got %v", imp.Specifier, imp.Kind)
		}
	}
	if !reflect.DeepEqual(info.Imports[1].ReExports, []ReExportBinding{{ExportedName: "Dialog", ImportedName: "default"}}) {
		t.Errorf("unexpected Modal re-export: %+v", info.Imports[1])
	}
	if !reflect.DeepEqual(info.Imports[2].ReExports, []ReExportBinding{{ExportedName: "Icons", ImportedName: "*"}}) {
		t.Errorf("unexpected Icons re-export: %+v", info.Imports[2])
	}
}

func TestParseJS_NonPureBarrelWithRuntimeCode(t *testing.T) {
	src := `
import Button from './Button.svelte';
import Modal from './Modal.svelte';

const registry = { Button, Modal };
export { Button, Modal, registry };
`
	info := ParseJS(src)
	if info.IsPureBarrel {
		t.Fatalf("expected IsPureBarrel=false when file has runtime statements")
	}
}

func TestParseJS_RegexVsDivisionAndNestedTemplates(t *testing.T) {
	src := `
const x = a / b / c;
if (flag) /foo'bar"baz\/qux[a/b]/.test(s);
const nested = ` + "`outer ${`inner ${ { a: './NotImport.svelte' }.a }`} end`" + `;
const tricky = obj.return / 2;
import RealComp from './RealComp.svelte';
`
	info := ParseJS(src)
	if len(info.Imports) != 1 || info.Imports[0].Specifier != "./RealComp.svelte" {
		t.Fatalf("expected only ./RealComp.svelte, got %+v", info.Imports)
	}
}

func TestParseSvelte_MultipleScriptsGenericsAndComments(t *testing.T) {
	src := `<!--
<script>
  import CommentedOut from './CommentedOut.svelte';
</script>
-->
<script module lang="ts">
  import ModuleHelper from './ModuleHelper.svelte';
  export const version = 1;
</script>

<script lang="ts" generics="T extends Record<string, Array<number>>">
  import RealChild from './RealChild.svelte';
  let { items }: { items: T[] } = $props();
  const html = '<script>import FakeInStr from "./FakeInStr.svelte";</scr' + 'ipt>';
</script>

<svelte:head>
  <script>
    import FakeInHead from './FakeInHead.svelte';
  </script>
</svelte:head>

{#if items.length < 10}
  {@html '<script>import FakeInMustache from "./FakeInMustache.svelte";</script>'}
  <RealChild />
{/if}

<style>
  /* <script>import FakeInStyle from './FakeInStyle.svelte';</script> */
  div { color: red; }
</style>
`
	blocks := ExtractSvelteScripts(src, false)
	if len(blocks) != 2 {
		t.Fatalf("expected 2 script blocks, got %d: %+v", len(blocks), blocks)
	}
	if !blocks[0].IsModule || blocks[0].Lang != "ts" {
		t.Errorf("unexpected first script block metadata: %+v", blocks[0])
	}
	if blocks[1].IsModule || blocks[1].Lang != "ts" {
		t.Errorf("unexpected second script block metadata: %+v", blocks[1])
	}

	info := ParseSvelte(src)
	want := []string{"./ModuleHelper.svelte", "./RealChild.svelte"}
	var got []string
	for _, imp := range info.Imports {
		got = append(got, imp.Specifier)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got imports %v, want %v", got, want)
	}
}

func TestParseSVX_IgnoresFrontmatterAndFencedCodeBlocks(t *testing.T) {
	src := `---
title: Docs
example: "<script>import FakeFront from './FakeFront.svelte'</script>"
---

<script>
  import RealDemo from './RealDemo.svelte';
</script>

# Documentation

` + "```svelte\n<script>\n  import FakeCodeBlock from './FakeCodeBlock.svelte';\n</script>\n```" + `

<RealDemo />
`
	info := ParseSVX(src)
	if len(info.Imports) != 1 || info.Imports[0].Specifier != "./RealDemo.svelte" {
		t.Fatalf("expected only ./RealDemo.svelte, got %+v", info.Imports)
	}
}

func TestParseHTML_ViteIndexHTML(t *testing.T) {
	src := `<!doctype html>
<html lang="en">
  <head>
    <!-- <script type="module" src="/src/commented.ts"></script> -->
    <script src="https://cdn.example.com/analytics.js"></script>
  </head>
  <body>
    <div id="app"></div>
    <script type="module" src="/src/main.ts"></script>
    <script type="module">
      import './inline-init.ts';
    </script>
  </body>
</html>
`
	info := ParseHTML(src)
	want := []string{"/src/main.ts", "./inline-init.ts"}
	var got []string
	for _, imp := range info.Imports {
		got = append(got, imp.Specifier)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got HTML imports %v, want %v", got, want)
	}
}
