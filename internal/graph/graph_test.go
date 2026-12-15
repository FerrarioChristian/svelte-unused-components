package graph

import (
	"reflect"
	"testing"
)

func TestAnalyzeReachability_BarrelsCyclesAndTests(t *testing.T) {
	g := New()

	// Entry point
	g.AddNode(&Node{Path: "src/routes/+page.svelte", IsComponent: true, IsEntryPoint: true, InScope: true})

	// Internal pure barrel + nested pure barrel
	g.AddNode(&Node{Path: "src/lib/components/index.ts", IsPureBarrel: true, InScope: true})
	g.AddNode(&Node{Path: "src/lib/components/forms/index.ts", IsPureBarrel: true, InScope: true})

	// Components
	g.AddNode(&Node{Path: "src/lib/components/Button.svelte", IsComponent: true, InScope: true})
	g.AddNode(&Node{Path: "src/lib/components/forms/Input.svelte", IsComponent: true, InScope: true})
	g.AddNode(&Node{Path: "src/lib/components/DeadBarrelComp.svelte", IsComponent: true, InScope: true})
	g.AddNode(&Node{Path: "src/lib/components/DeadOrphan.svelte", IsComponent: true, InScope: true})
	g.AddNode(&Node{Path: "src/lib/components/DeadCycleA.svelte", IsComponent: true, InScope: true})
	g.AddNode(&Node{Path: "src/lib/components/DeadCycleB.svelte", IsComponent: true, InScope: true})
	g.AddNode(&Node{Path: "src/lib/components/DeadSelfTree.svelte", IsComponent: true, InScope: true})
	g.AddNode(&Node{Path: "src/lib/components/OnlyTested.svelte", IsComponent: true, InScope: true})
	g.AddNode(&Node{Path: "src/lib/components/OnlyTested.test.ts", IsTest: true, InScope: true})
	g.AddNode(&Node{Path: "src/lib/components/Button.stories.svelte", IsComponent: true, IsStory: true, InScope: true})

	// +page.svelte imports { Button, Input } from barrel
	g.AddSymbolDep("src/routes/+page.svelte", "src/lib/components/index.ts", []string{"Button", "Input"})

	// Barrel re-exports Button, DeadBarrelComp, and `export * from './forms'`
	g.AddReExport("src/lib/components/index.ts", "src/lib/components/Button.svelte", "Button", "default")
	g.AddReExport("src/lib/components/index.ts", "src/lib/components/DeadBarrelComp.svelte", "DeadBarrelComp", "default")
	g.AddReExport("src/lib/components/index.ts", "src/lib/components/forms/index.ts", "*", "*")
	g.AddReExport("src/lib/components/forms/index.ts", "src/lib/components/forms/Input.svelte", "Input", "default")

	// Dead cycle A <-> B
	g.AddWholeDep("src/lib/components/DeadCycleA.svelte", "src/lib/components/DeadCycleB.svelte")
	g.AddWholeDep("src/lib/components/DeadCycleB.svelte", "src/lib/components/DeadCycleA.svelte")

	// Self-importing dead tree
	g.AddWholeDep("src/lib/components/DeadSelfTree.svelte", "src/lib/components/DeadSelfTree.svelte")

	// Test importing OnlyTested
	g.AddWholeDep("src/lib/components/OnlyTested.test.ts", "src/lib/components/OnlyTested.svelte")

	got := g.AnalyzeReachability(ReachabilityOptions{})

	want := []UnusedComponent{
		{
			Path:       "src/lib/components/DeadBarrelComp.svelte",
			Reason:     ReasonOnlyInBarrels,
			ImportedBy: []string{"src/lib/components/index.ts"},
		},
		{
			Path:       "src/lib/components/DeadCycleA.svelte",
			Reason:     ReasonUnreachable,
			ImportedBy: []string{"src/lib/components/DeadCycleB.svelte"},
		},
		{
			Path:       "src/lib/components/DeadCycleB.svelte",
			Reason:     ReasonUnreachable,
			ImportedBy: []string{"src/lib/components/DeadCycleA.svelte"},
		},
		{
			Path:   "src/lib/components/DeadOrphan.svelte",
			Reason: ReasonUnreferenced,
		},
		{
			Path:   "src/lib/components/DeadSelfTree.svelte",
			Reason: ReasonUnreferenced,
		},
		{
			Path:       "src/lib/components/OnlyTested.svelte",
			Reason:     ReasonOnlyInTests,
			ImportedBy: []string{"src/lib/components/OnlyTested.test.ts"},
		},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("AnalyzeReachability mismatch:\ngot:  %+v\nwant: %+v", got, want)
	}
}

func TestAnalyzeReachability_PublicLibraryBarrelMarksAllExportsUsed(t *testing.T) {
	g := New()
	g.AddNode(&Node{Path: "src/lib/index.ts", IsPureBarrel: true, IsEntryPoint: true, InScope: true})
	g.AddNode(&Node{Path: "src/lib/Button.svelte", IsComponent: true, InScope: true})
	g.AddNode(&Node{Path: "src/lib/Modal.svelte", IsComponent: true, InScope: true})
	g.AddNode(&Node{Path: "src/lib/InternalDead.svelte", IsComponent: true, InScope: true})

	g.AddReExport("src/lib/index.ts", "src/lib/Button.svelte", "Button", "default")
	g.AddReExport("src/lib/index.ts", "src/lib/Modal.svelte", "Modal", "default")

	got := g.AnalyzeReachability(ReachabilityOptions{})
	want := []UnusedComponent{
		{Path: "src/lib/InternalDead.svelte", Reason: ReasonUnreferenced},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestAnalyzeUnreferenced_RecursiveAndNonRecursive(t *testing.T) {
	g := New()
	g.AddNode(&Node{Path: "src/A.svelte", IsComponent: true, InScope: true})
	g.AddNode(&Node{Path: "src/B.svelte", IsComponent: true, InScope: true})
	g.AddNode(&Node{Path: "src/C.svelte", IsComponent: true, InScope: true})

	// A imports B, B imports C; A has no importers.
	g.AddWholeDep("src/A.svelte", "src/B.svelte")
	g.AddWholeDep("src/B.svelte", "src/C.svelte")

	nonRec := g.AnalyzeUnreferenced(UnreferencedOptions{Recursive: false})
	if len(nonRec) != 1 || nonRec[0].Path != "src/A.svelte" {
		t.Fatalf("non-recursive got %+v, want only src/A.svelte", nonRec)
	}

	rec := g.AnalyzeUnreferenced(UnreferencedOptions{Recursive: true})
	if len(rec) != 3 {
		t.Fatalf("recursive got %+v, want all 3 components", rec)
	}
}
