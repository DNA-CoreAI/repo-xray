package main

// Lightweight, zero-dependency lexer for DNA-IR v0.1 `.dna` modules
// (see https://github.com/DNA-CoreAI/dna-llm-lang for the language spec).
//
// Extracted per module:
//   - `@module <name>;`                              -> module node name (FileMetric.Package)
//   - `@budget(mem = 4MB, steps = 200000);`          -> resource budget recorded in FileMetric
//     (BudgetMemBytes / BudgetSteps) so --diff-gate / --ratchet can reject budget inflation
//   - `@export c_abi <symbol>(...) -> <type>;`       -> public contract symbols; any Go / Python /
//     TS / JS file referencing one of these symbols gets a cross-language dependency edge
//     onto the owning .dna module (lexical word-boundary match, documented heuristic)
//   - `@exact name(...) -> T { ... }` / `@solve name(...) { ... }` -> function metrics.
//
// Cyclomatic-complexity heuristic for constraint bodies (documented, intentionally simple):
// CC = 1 + count(`for`) + count(`implies(`) + count(`==`/`!=`/`<=`/`>=` comparisons).
// Bare `<`/`>` are NOT counted because they are ambiguous with type-parameter angle
// brackets (`grid<u8, 12, 12>`, `exact<64>`) in this grammar.

import (
	"path"
	"regexp"
	"strconv"
	"strings"
)

var (
	dnaModuleRe  = regexp.MustCompile(`^\s*@module\s+([A-Za-z_][A-Za-z0-9_]*)\s*;`)
	dnaBudgetRe  = regexp.MustCompile(`^\s*@budget\s*\(\s*mem\s*=\s*(\d+)\s*([KkMm][Bb])?\s*,\s*steps\s*=\s*(\d+)\s*\)\s*;`)
	dnaExportRe  = regexp.MustCompile(`^\s*@export\s+c_abi\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	dnaFnRe      = regexp.MustCompile(`^(\s*)@(exact|solve)\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	dnaForRe     = regexp.MustCompile(`\bfor\b`)
	dnaImpliesRe = regexp.MustCompile(`\bimplies\s*\(`)
	dnaCmpRe     = regexp.MustCompile(`==|!=|<=|>=`)
)

type dnaFileInfo struct {
	relPath   string
	raw       string
	loc       int
	module    string
	hasBudget bool
	memBytes  int64
	steps     int64
	exports   []string
	warn      string
}

// parseDnaFile extracts module metadata, the resource budget and export symbols
// from one `.dna` source. All extraction is line-oriented and forgiving: a
// partially-valid module still contributes whatever declarations are present.
func parseDnaFile(relPath, raw string, loc int) dnaFileInfo {
	info := dnaFileInfo{relPath: relPath, raw: raw, loc: loc}
	foundHeader := false
	for _, ln := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(ln)
		if strings.HasPrefix(trimmed, "//") || trimmed == "" {
			continue
		}
		if m := dnaModuleRe.FindStringSubmatch(ln); m != nil {
			info.module = m[1]
			foundHeader = true
			continue
		}
		if m := dnaBudgetRe.FindStringSubmatch(ln); m != nil {
			mem, _ := strconv.ParseInt(m[1], 10, 64)
			switch strings.ToUpper(m[2]) {
			case "KB":
				mem *= 1024
			case "MB":
				mem *= 1024 * 1024
			}
			steps, _ := strconv.ParseInt(m[3], 10, 64)
			info.memBytes = mem
			info.steps = steps
			info.hasBudget = true
			foundHeader = true
			continue
		}
		if m := dnaExportRe.FindStringSubmatch(ln); m != nil {
			info.exports = append(info.exports, m[1])
			foundHeader = true
			continue
		}
	}
	if !foundHeader {
		info.warn = "no @module/@budget/@export header directives found"
	}
	if info.module == "" {
		// Fall back to the file name so the module node is still addressable.
		base := path.Base(relPath)
		info.module = strings.TrimSuffix(base, path.Ext(base))
	}
	return info
}

// analyzeDnaFiles extracts @exact / @solve function spans with a brace-depth
// scanner and reports them as function metrics.
func analyzeDnaFiles(
	dnaFiles []dnaFileInfo,
	addFunc func(fm FuncMetric),
) {
	for _, df := range dnaFiles {
		lines := strings.Split(df.raw, "\n")
		type fnCtx struct {
			name      string
			startLine int
			started   bool
			cc        int
		}
		var active *fnCtx
		braceDepth := 0
		for idx, rawLine := range lines {
			lineNum := idx + 1
			codePart := rawLine
			if ci := strings.Index(codePart, "//"); ci >= 0 {
				codePart = codePart[:ci]
			}
			if active == nil {
				if m := dnaFnRe.FindStringSubmatch(codePart); m != nil {
					active = &fnCtx{name: m[3], startLine: lineNum, cc: 1}
				}
			}
			opens := strings.Count(codePart, "{")
			closes := strings.Count(codePart, "}")
			if active != nil {
				if opens > 0 {
					active.started = true
				}
				if active.started {
					active.cc += len(dnaForRe.FindAllString(codePart, -1))
					active.cc += len(dnaImpliesRe.FindAllString(codePart, -1))
					active.cc += len(dnaCmpRe.FindAllString(codePart, -1))
				}
			}
			braceDepth += opens - closes
			if active != nil && active.started && braceDepth <= 0 {
				addFunc(FuncMetric{
					File:       df.relPath,
					Name:       active.name,
					Line:       active.startLine,
					Lines:      lineNum - active.startLine + 1,
					Complexity: active.cc,
				})
				active = nil
			}
		}
		// Unterminated function (broken module): still report what we saw.
		if active != nil {
			addFunc(FuncMetric{
				File:       df.relPath,
				Name:       active.name,
				Line:       active.startLine,
				Lines:      len(lines) - active.startLine + 1,
				Complexity: active.cc,
			})
		}
	}
}

// scanDnaExportRefs performs the cross-language linkage pass: any non-.dna
// source file whose text contains a word-boundary match of an exported
// `c_abi` symbol is treated as a consumer of that contract and gains a
// dependency edge onto the owning .dna module.
//
// This is a deliberately lexical heuristic (no FFI-semantics modelling):
// ctypes `lib.solve_board(...)`, cgo `C.solve_board(...)`, ffi-napi
// `lib.solve_board(...)` and plain wrapper calls all match. A same-named
// local function can produce a spurious edge, which is still a coupling
// smell worth surfacing. Documented in the README.
func scanDnaExportRefs(
	nonDnaFiles []string,
	readFile func(rel string) (string, bool),
	exportIndex map[string]string, // symbol -> owning .dna relPath
	addEdge func(from, to, sym string),
) {
	if len(exportIndex) == 0 {
		return
	}
	type symRe struct {
		sym   string
		owner string
		re    *regexp.Regexp
	}
	var matchers []symRe
	for sym, owner := range exportIndex {
		matchers = append(matchers, symRe{
			sym:   sym,
			owner: owner,
			re:    regexp.MustCompile(`\b` + regexp.QuoteMeta(sym) + `\b`),
		})
	}
	for _, rel := range nonDnaFiles {
		raw, ok := readFile(rel)
		if !ok {
			continue
		}
		for _, m := range matchers {
			if m.owner == rel {
				continue
			}
			if m.re.MatchString(raw) {
				addEdge(rel, m.owner, "c_abi:"+m.sym)
			}
		}
	}
}
