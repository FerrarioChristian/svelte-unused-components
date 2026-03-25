package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/FerrarioChristian/svelte-unused-components/internal/analyzer"
)

// Version is set at build time via `-ldflags "-X github.com/FerrarioChristian/svelte-unused-components/internal/cli.Version=..."`.
var Version = "dev"

// Process exit codes.
const (
	ExitOK          = 0
	ExitUnusedFound = 1
	ExitError       = 2
)

type stringSliceFlag []string

func (s *stringSliceFlag) String() string {
	return strings.Join(*s, ",")
}

func (s *stringSliceFlag) Set(val string) error {
	for _, part := range strings.Split(val, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			*s = append(*s, part)
		}
	}
	return nil
}

type cliOptions struct {
	dir            string
	projectRoot    string
	mode           string
	recursive      bool
	directOnly     bool
	includeTests   bool
	includeStories bool
	noGitIgnore    bool
	entries        stringSliceFlag
	ignores        stringSliceFlag
	ignoreFile     string
	format         string
	output         string
	failOnUnused   bool
	verbose        bool
	noColor        bool
	workers        int
	showVersion    bool
}

// Run executes the CLI with the provided arguments and streams, returning a process exit code.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts, err := parseFlags(args, stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return ExitOK
		}
		fmt.Fprintf(stderr, "error: %v\n", err)
		return ExitError
	}

	if opts.showVersion {
		fmt.Fprintf(stdout, "suc %s\n", Version)
		return ExitOK
	}

	mode, err := parseMode(opts.mode)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return ExitError
	}

	format, err := parseFormat(opts.format)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return ExitError
	}

	res, err := analyzer.Analyze(ctx, analyzer.Options{
		TargetDir:      opts.dir,
		ProjectRoot:    opts.projectRoot,
		Mode:           mode,
		Recursive:      opts.recursive,
		DirectOnly:     opts.directOnly,
		IncludeTests:   opts.includeTests,
		IncludeStories: opts.includeStories,
		EntryPatterns:  opts.entries,
		IgnorePatterns: opts.ignores,
		IgnoreFile:     opts.ignoreFile,
		UseGitIgnore:   !opts.noGitIgnore,
		Workers:        opts.workers,
	})
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return ExitError
	}

	if opts.verbose {
		writeVerboseDiagnostics(stderr, res, shouldUseColor(stderr, opts.noColor))
	}

	if opts.output != "" {
		if err := writeResultToFile(opts.output, res, format); err != nil {
			fmt.Fprintf(stderr, "error: write output file %q: %v\n", opts.output, err)
			return ExitError
		}
		fmt.Fprintf(stderr, "Wrote %d unused component(s) to %s\n", len(res.Unused), opts.output)
	} else {
		useColor := format == FormatText && shouldUseColor(stdout, opts.noColor)
		if err := formatResult(stdout, res, format, useColor); err != nil {
			fmt.Fprintf(stderr, "error: render output: %v\n", err)
			return ExitError
		}
	}

	if opts.failOnUnused && len(res.Unused) > 0 {
		return ExitUnusedFound
	}
	return ExitOK
}

func parseFlags(args []string, stderr io.Writer) (*cliOptions, error) {
	opts := &cliOptions{}
	fs := flag.NewFlagSet("suc", flag.ContinueOnError)
	fs.SetOutput(stderr)

	fs.StringVar(&opts.dir, "d", "", "target directory to scan")
	fs.StringVar(&opts.dir, "dir", "", "target directory to scan")
	fs.StringVar(&opts.projectRoot, "project-root", "", "explicit project root directory")
	fs.StringVar(&opts.mode, "mode", string(analyzer.ModeAuto), "analysis mode: auto, reachability, unreferenced")
	fs.BoolVar(&opts.recursive, "r", false, "recursively prune unused chains in unreferenced mode")
	fs.BoolVar(&opts.recursive, "recursive", false, "recursively prune unused chains in unreferenced mode")
	fs.BoolVar(&opts.directOnly, "direct-only", false, "only report components with zero importers anywhere")
	fs.BoolVar(&opts.includeTests, "include-tests", false, "treat test files as entry points / active consumers")
	fs.BoolVar(&opts.includeStories, "include-stories", false, "include Storybook story files as components / entry points")
	fs.BoolVar(&opts.noGitIgnore, "no-gitignore", false, "do not load root .gitignore rules")
	fs.Var(&opts.entries, "entry", "extra entry point file or glob pattern (repeatable)")
	fs.Var(&opts.ignores, "ignore", "ignore file or glob pattern (repeatable)")
	fs.StringVar(&opts.ignoreFile, "i", "", "path to file with ignore patterns")
	fs.StringVar(&opts.ignoreFile, "ignore-file", "", "path to file with ignore patterns")
	fs.StringVar(&opts.format, "f", string(FormatText), "output format: text, plain, json")
	fs.StringVar(&opts.format, "format", string(FormatText), "output format: text, plain, json")
	fs.StringVar(&opts.output, "o", "", "write report to file instead of stdout")
	fs.StringVar(&opts.output, "output", "", "write report to file instead of stdout")
	fs.BoolVar(&opts.failOnUnused, "fail-on-unused", false, "exit with code 1 when unused components are found")
	fs.BoolVar(&opts.verbose, "v", false, "print verbose diagnostics to stderr")
	fs.BoolVar(&opts.verbose, "verbose", false, "print verbose diagnostics to stderr")
	fs.BoolVar(&opts.noColor, "no-color", false, "disable ANSI color output")
	fs.IntVar(&opts.workers, "workers", 0, "number of parallel parser workers (default: GOMAXPROCS)")
	fs.BoolVar(&opts.showVersion, "version", false, "print version and exit")

	fs.Usage = func() {
		printUsage(stderr)
	}

	// Support flags both before and after a positional directory argument
	// (e.g. both `suc --format json ./src` and `suc ./src --format json`).
	var positional []string
	remaining := args
	for len(remaining) > 0 {
		if err := fs.Parse(remaining); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			break
		}
		// If `--` was explicitly passed, treat all remaining items as positional.
		if hasDoubleDashBefore(remaining, rest[0]) {
			positional = append(positional, rest...)
			break
		}
		positional = append(positional, rest[0])
		remaining = rest[1:]
	}

	if len(positional) > 1 {
		return nil, fmt.Errorf("expected at most one target directory, got %d (%s)", len(positional), strings.Join(positional, ", "))
	}
	if len(positional) == 1 {
		if opts.dir != "" {
			return nil, fmt.Errorf("target directory specified both via -d/--dir (%q) and positional argument (%q)", opts.dir, positional[0])
		}
		opts.dir = positional[0]
	}
	if opts.dir == "" {
		opts.dir = "."
	}

	return opts, nil
}

func hasDoubleDashBefore(original []string, firstRest string) bool {
	for _, a := range original {
		if a == "--" {
			return true
		}
		if a == firstRest {
			return false
		}
	}
	return false
}

func parseMode(raw string) (analyzer.Mode, error) {
	switch analyzer.Mode(strings.ToLower(strings.TrimSpace(raw))) {
	case analyzer.ModeAuto:
		return analyzer.ModeAuto, nil
	case analyzer.ModeReachability:
		return analyzer.ModeReachability, nil
	case analyzer.ModeUnreferenced:
		return analyzer.ModeUnreferenced, nil
	default:
		return "", fmt.Errorf("invalid --mode %q (expected: auto, reachability, unreferenced)", raw)
	}
}

func parseFormat(raw string) (Format, error) {
	switch Format(strings.ToLower(strings.TrimSpace(raw))) {
	case FormatText:
		return FormatText, nil
	case FormatPlain:
		return FormatPlain, nil
	case FormatJSON:
		return FormatJSON, nil
	default:
		return "", fmt.Errorf("invalid --format %q (expected: text, plain, json)", raw)
	}
}

func writeResultToFile(filePath string, res *analyzer.Result, format Format) (retErr error) {
	f, err := os.Create(filePath)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil && retErr == nil {
			retErr = closeErr
		}
	}()
	return formatResult(f, res, format, false)
}

func printUsage(w io.Writer) {
	fmt.Fprint(w, `suc - Svelte Unused Components analyzer

Usage:
  suc [flags] [directory]

Analyzes a Svelte / SvelteKit / Vite codebase to detect dead .svelte components
that are never imported or are unreachable from application entry points.

Flags:
  -d, --dir <path>           Target directory to scan (default: ".")
      --project-root <path>  Override auto-detected project root
      --mode <mode>          Analysis mode: auto, reachability, unreferenced (default: "auto")
  -r, --recursive            Recursively prune unused chains in unreferenced mode
      --direct-only          Only report components with zero importers anywhere
      --entry <glob>         Additional entry point path or glob (repeatable)
      --ignore <glob>        Ignore path or glob pattern (repeatable)
  -i, --ignore-file <path>   File containing ignore patterns (also auto-loads .sucignore)
      --no-gitignore         Do not automatically apply root .gitignore rules
      --include-tests        Treat test files as entry points / active consumers
      --include-stories      Include Storybook story files as components / entry points
  -f, --format <fmt>         Output format: text, plain, json (default: "text")
  -o, --output <path>        Write report to a file instead of stdout
      --fail-on-unused       Exit with status code 1 if unused components are found (for CI)
  -v, --verbose              Print detected configs, aliases, and entry points to stderr
      --no-color             Disable ANSI color output (also respects NO_COLOR)
      --workers <n>          Concurrent parser workers (default: GOMAXPROCS)
      --version              Print version and exit
  -h, --help                 Show this help message

Exit Codes:
  0  Success (or unused components found without --fail-on-unused)
  1  Unused components found (when --fail-on-unused is set)
  2  Configuration, flag, or runtime error
`)
}
