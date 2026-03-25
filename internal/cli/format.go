package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/FerrarioChristian/svelte-unused-components/internal/analyzer"
	"github.com/FerrarioChristian/svelte-unused-components/internal/graph"
)

// Format controls how analysis results are rendered.
type Format string

const (
	FormatText  Format = "text"
	FormatPlain Format = "plain"
	FormatJSON  Format = "json"
)

type ansiPalette struct {
	reset  string
	bold   string
	dim    string
	red    string
	green  string
	yellow string
	cyan   string
}

func newPalette(useColor bool) ansiPalette {
	if !useColor {
		return ansiPalette{}
	}
	return ansiPalette{
		reset:  "\033[0m",
		bold:   "\033[1m",
		dim:    "\033[2m",
		red:    "\033[31m",
		green:  "\033[32m",
		yellow: "\033[33m",
		cyan:   "\033[36m",
	}
}

func shouldUseColor(w io.Writer, noColorFlag bool) bool {
	if noColorFlag {
		return false
	}
	if _, ok := os.LookupEnv("NO_COLOR"); ok {
		return false
	}
	if strings.EqualFold(os.Getenv("TERM"), "dumb") {
		return false
	}
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return (info.Mode() & os.ModeCharDevice) != 0
}

type jsonOutput struct {
	ProjectRoot       string                    `json:"project_root"`
	TargetDir         string                    `json:"target_dir"`
	Framework         string                    `json:"framework"`
	ModeUsed          string                    `json:"mode_used"`
	TotalFilesScanned int                       `json:"total_files_scanned"`
	TotalComponents   int                       `json:"total_components"`
	UnusedCount       int                       `json:"unused_count"`
	EntryPoints       []analyzer.EntryPointInfo `json:"entry_points"`
	LoadedConfigs     []string                  `json:"loaded_configs,omitempty"`
	Unused            []graph.UnusedComponent   `json:"unused"`
	Warnings          []analyzer.Warning        `json:"warnings,omitempty"`
	DurationMS        float64                   `json:"duration_ms"`
}

func formatResult(w io.Writer, res *analyzer.Result, format Format, useColor bool) error {
	switch format {
	case FormatJSON:
		payload := jsonOutput{
			ProjectRoot:       res.ProjectRoot,
			TargetDir:         res.TargetDir,
			Framework:         string(res.Framework),
			ModeUsed:          string(res.ModeUsed),
			TotalFilesScanned: res.TotalFilesScanned,
			TotalComponents:   res.TotalComponents,
			UnusedCount:       len(res.Unused),
			EntryPoints:       res.EntryPoints,
			LoadedConfigs:     res.LoadedConfigs,
			Unused:            res.Unused,
			Warnings:          res.Warnings,
			DurationMS:        float64(res.Duration.Microseconds()) / 1000.0,
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		return enc.Encode(payload)

	case FormatPlain:
		for _, u := range res.Unused {
			if _, err := fmt.Fprintln(w, u.Path); err != nil {
				return err
			}
		}
		return nil

	case FormatText:
		return formatText(w, res, newPalette(useColor))

	default:
		return fmt.Errorf("unsupported output format %q", format)
	}
}

func formatText(w io.Writer, res *analyzer.Result, p ansiPalette) error {
	durStr := res.Duration.Round(time.Millisecond)
	if durStr == 0 {
		durStr = res.Duration.Round(time.Microsecond)
	}

	if len(res.Unused) == 0 {
		if _, err := fmt.Fprintf(w, "%sNo unused Svelte components found%s (%d components scanned across %d files in %s).\n",
			p.green+p.bold, p.reset, res.TotalComponents, res.TotalFilesScanned, durStr); err != nil {
			return err
		}
	} else {
		if _, err := fmt.Fprintf(w, "%sFound %d unused Svelte component(s)%s (%d components scanned across %d files in %s):\n\n",
			p.red+p.bold, len(res.Unused), p.reset, res.TotalComponents, res.TotalFilesScanned, durStr); err != nil {
			return err
		}

		for _, u := range res.Unused {
			detail := formatReasonDetail(u, p)
			if _, err := fmt.Fprintf(w, "  %s%s%s  %s\n", p.bold, u.Path, p.reset, detail); err != nil {
				return err
			}
		}
	}

	if len(res.Warnings) > 0 {
		if _, err := fmt.Fprintf(w, "\n%sWarnings (%d):%s\n", p.yellow+p.bold, len(res.Warnings), p.reset); err != nil {
			return err
		}
		for _, warn := range res.Warnings {
			loc := ""
			if warn.File != "" {
				loc = warn.File
				if warn.Line > 0 {
					loc = fmt.Sprintf("%s:%d", warn.File, warn.Line)
				}
				loc += ": "
			}
			if _, err := fmt.Fprintf(w, "  %s!%s %s%s\n", p.yellow, p.reset, loc, warn.Message); err != nil {
				return err
			}
		}
	}

	return nil
}

func formatReasonDetail(u graph.UnusedComponent, p ansiPalette) string {
	switch u.Reason {
	case graph.ReasonUnreferenced:
		return fmt.Sprintf("%s(never imported)%s", p.dim, p.reset)
	case graph.ReasonOnlyInBarrels:
		return fmt.Sprintf("%s(only re-exported by unused barrel: %s)%s", p.yellow, strings.Join(u.ImportedBy, ", "), p.reset)
	case graph.ReasonOnlyInTests:
		return fmt.Sprintf("%s(only imported by tests/stories: %s)%s", p.cyan, strings.Join(u.ImportedBy, ", "), p.reset)
	case graph.ReasonUnreachable:
		return fmt.Sprintf("%s(only imported by unused files: %s)%s", p.dim, strings.Join(u.ImportedBy, ", "), p.reset)
	default:
		return fmt.Sprintf("%s(%s)%s", p.dim, u.Reason, p.reset)
	}
}

func writeVerboseDiagnostics(w io.Writer, res *analyzer.Result, useColor bool) {
	p := newPalette(useColor)
	fmt.Fprintf(w, "%s[suc]%s project root: %s\n", p.cyan, p.reset, res.ProjectRoot)
	fmt.Fprintf(w, "%s[suc]%s target dir:   %s\n", p.cyan, p.reset, res.TargetDir)
	fmt.Fprintf(w, "%s[suc]%s framework:    %s\n", p.cyan, p.reset, res.Framework)
	fmt.Fprintf(w, "%s[suc]%s mode:         %s\n", p.cyan, p.reset, res.ModeUsed)
	if len(res.LoadedConfigs) > 0 {
		fmt.Fprintf(w, "%s[suc]%s configs:      %s\n", p.cyan, p.reset, strings.Join(res.LoadedConfigs, ", "))
	}
	if len(res.Aliases) > 0 {
		fmt.Fprintf(w, "%s[suc]%s aliases (%d):\n", p.cyan, p.reset, len(res.Aliases))
		for _, a := range res.Aliases {
			suffix := ""
			if a.Wildcard {
				suffix = "*"
			}
			fmt.Fprintf(w, "        %s%s -> %s (%s)\n", a.Find, suffix, strings.Join(a.Replacements, ", "), a.Source)
		}
	}
	fmt.Fprintf(w, "%s[suc]%s entry points (%d):\n", p.cyan, p.reset, len(res.EntryPoints))
	for _, ep := range res.EntryPoints {
		fmt.Fprintf(w, "        %s (%s)\n", ep.Path, ep.Reason)
	}
}
