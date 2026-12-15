# `suc` — Svelte Unused Components Analyzer

A fast, zero-dependency, pure-Go static analyzer that detects dead `.svelte` components across Svelte 3/4/5, SvelteKit, Vite, and component library codebases.

## Features

- **Real Lexer & Parser (Zero Regex Fragility)**: Tokenizes `.svelte`, `.svx` (mdsvex), `.ts`, `.js`, `.svelte.ts`, `.svelte.js`, `.mjs`, `.cjs`, `.mts`, `.cts`, `.jsx`, `.tsx`, and `index.html` files. Properly handles comments, strings, nested template literals, regex literals vs. division, multiple `<script>` blocks (`<script module>` / `<script context="module">` + instance `<script>`), TypeScript `import type`, and Svelte 5 `<script generics="T extends Array<string>">`.
- **Full Module & Alias Resolution**: Automatically loads `$lib`, `svelte.config.{js,ts,mjs,cjs}` (`kit.alias` and `kit.files`), `vite.config.{ts,js,mts,mjs}` (`resolve.alias` and `build.rollupOptions.input`), `tsconfig.json` / `jsconfig.json` (JSONC comments, trailing commas, `extends` chains including `.svelte-kit/tsconfig.json`, `baseUrl`, `paths`), `package.json` (`exports`, `imports`, `svelte`, `main`, `module`), TypeScript `.js`→`.ts` remapping, directory indexes, and Vite query suffixes (`?raw`, `?component`).
- **Dynamic Imports & Vite Globs**: Resolves `import('./Lazy.svelte')`, conditional ternaries, template literals (`` import(`./icons/${name}.svelte`) ``), `import.meta.glob(...)` (including `!negated` patterns), and surfaces warnings for opaque dynamic imports (`import(variable)`) for transparency.
- **Symbol-Aware Dependency Graph & Reachability**:
  - Automatically detects entry points (SvelteKit `+page`/`+layout`/`+error`/`+server`/named layout resets `+page@foo.svelte`/hooks/params/service worker, Vite `index.html`, `package.json` exports, or custom `--entry` globs).
  - Detects direct orphans, transitively unused subtrees, **dead component cycles** (`A <-> B`), self-importing dead components, unused exports in pure barrel files (`index.ts`), and components referenced only by tests/stories.
  - Subdirectory targeting (e.g., `suc ./src/lib/components`) resolves the project root automatically so imports from `src/routes` are never missed.
- **CI-Ready Output**: Human-readable colored text (respecting TTY & `NO_COLOR`), `plain` path list, structured `json`, optional `-o` file export, `.gitignore` + `.sucignore` support, and `--fail-on-unused` exit code `1`.

## Installation

### `npx` / `bunx` (no Go required)

```sh
npx svelte-unused-components
# or with Bun
bunx svelte-unused-components
```

Or install as a dev dependency in your Svelte/SvelteKit project:

```sh
npm install -D svelte-unused-components
# or
bun add -D svelte-unused-components
```

### `go install`

```sh
go install github.com/FerrarioChristian/svelte-unused-components/cmd/suc@latest
```

### Precompiled Binaries

Download the archive for macOS, Linux, or Windows from the [GitHub Releases](https://github.com/FerrarioChristian/svelte-unused-components/releases) page.

### Build from Source

```sh
git clone https://github.com/FerrarioChristian/svelte-unused-components.git
cd svelte-unused-components
go build -o suc ./cmd/suc
```

## Usage

```sh
# Analyze the current Svelte / SvelteKit / Vite project
suc

# Analyze only components under src/lib/components (while still scanning the full project graph)
suc ./src/lib/components

# CI gate: fail with exit code 1 if unused components exist
suc --fail-on-unused

# Machine-readable JSON output with verbose config/entrypoint diagnostics on stderr
suc --format json --verbose

# Export plain list to a file
suc --format plain -o unused_files.txt

# Add custom entry points or ignore patterns
suc --entry "src/widgets/*.svelte" --ignore "src/legacy/**"
```

### Flags

| Flag | Description |
| --- | --- |
| `-d, --dir <path>` | Target directory to scan (default: `.`, also accepted as positional argument) |
| `--project-root <path>` | Override auto-detected project root |
| `--mode <mode>` | Analysis mode: `auto` (default), `reachability`, or `unreferenced` |
| `-r, --recursive` | Recursively prune unused chains in `unreferenced` mode |
| `--direct-only` | Only report components with zero importers anywhere |
| `--entry <glob>` | Additional entry point file or glob pattern (repeatable) |
| `--ignore <glob>` | Ignore file or glob pattern (repeatable) |
| `-i, --ignore-file <path>` | File with gitignore-style patterns (`.sucignore` at project root is also auto-loaded) |
| `--no-gitignore` | Do not automatically apply root `.gitignore` rules |
| `--include-tests` | Treat test files (`*.test.*`, `*.spec.*`, `__tests__/`) as active consumers |
| `--include-stories` | Include Storybook `*.stories.svelte` files as analyzed components / entry points |
| `-f, --format <fmt>` | Output format: `text` (default), `plain`, or `json` |
| `-o, --output <path>` | Write formatted report to a file instead of stdout |
| `--fail-on-unused` | Exit with code `1` when unused components are found |
| `-v, --verbose` | Print detected project root, configs, aliases, and entry points to stderr |
| `--no-color` | Disable ANSI colors (also respects `NO_COLOR` and non-TTY streams) |
| `--workers <n>` | Concurrent parser worker count (default: `GOMAXPROCS`) |
| `--version` | Print version and exit |

### Exit Codes

- `0`: Success (no unused components found, or unused found without `--fail-on-unused`)
- `1`: Unused components found (with `--fail-on-unused`)
- `2`: Invalid flags, configuration, or I/O error

## Project Layout

```text
cmd/suc/            Thin CLI entrypoint (signal handling + exit codes)
internal/
  analyzer/         Concurrent file discovery, entry-point detection, orchestration, benchmarks
  cli/              Flag parsing, exit codes, text/plain/JSON formatters
  config/           Project root discovery, JSONC/JS config loaders, glob & ignore matching
  graph/            Symbol-aware dependency graph, reachability traversal, reason classification
  parser/           Pure-Go JS/TS lexer/parser, Svelte/SVX <script> scanner, HTML extractor
  resolver/         In-memory specifier, alias, TS extension remap, and glob resolver
```

## Development & Benchmarks

```sh
# Run full test suite with race detector
go test -race ./...

# Static analysis
go vet ./...

# Run Go benchmarks
go test -bench=. -benchmem ./internal/analyzer/...
```

## License

Distributed under the MIT License. See [LICENSE](LICENSE) for details.
