package main

import (
	"path"
	"regexp"
	"strings"
)

var (
	tsImportFromRe = regexp.MustCompile(`(?:import|export)\s+(?:type\s+)?(?:[\s\S]*?\s+from\s+)?['"](\.[^'"]+)['"]`)
	tsRequireRe    = regexp.MustCompile(`require\(\s*['"](\.[^'"]+)['"]\s*\)`)
	tsFuncDeclRe   = regexp.MustCompile(`^\s*(?:export\s+)?(?:default\s+)?(?:async\s+)?function\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*\(`)
	tsArrowFnRe    = regexp.MustCompile(`^\s*(?:export\s+)?(?:const|let|var)\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*(?::[^=]+)?=\s*(?:async\s+)?(?:\([^)]*\)|[A-Za-z_$][A-Za-z0-9_$]*)\s*(?::[^=]+)?=>\s*\{`)
	tsMethodRe     = regexp.MustCompile(`^\s*(?:public\s+|private\s+|protected\s+|static\s+|async\s+)*([A-Za-z_$][A-Za-z0-9_$]*)\s*\([^;]*\)\s*(?::[^{;]+)?\{\s*$`)
	tsClassRe      = regexp.MustCompile(`^\s*(?:export\s+)?(?:abstract\s+)?class\s+([A-Za-z_$][A-Za-z0-9_$]*)\b`)
	tsBranchRe     = regexp.MustCompile(`\b(?:if|for|while|case|catch)\b|&&|\|\||\?\?`)
	tsTopLetRe     = regexp.MustCompile(`^(?:export\s+)?let\s+([A-Za-z_$][A-Za-z0-9_$]*)\b`)
	tsAssignRe     = regexp.MustCompile(`^\s*([A-Za-z_$][A-Za-z0-9_$]*(?:\.[A-Za-z_$][A-Za-z0-9_$]*|\[[^\]]+\])?)\s*(?:\+|-|\*|/|%|&|\||\^)?=(?:[^=]|$)`)
)

type tsFileInfo struct {
	relPath string
	raw     string
	lines   []string
	loc     int
	topLets map[string]bool
}

func resolveTSImport(fromFile, spec string, knownTS map[string]bool) string {
	dir := path.Dir(fromFile)
	joined := path.Clean(path.Join(dir, spec))
	// Strip .js/.mjs extension sometimes used in ESM TS imports (`import './foo.js'` -> `foo.ts`)
	noExt := joined
	for _, ext := range []string{".js", ".mjs", ".cjs", ".jsx", ".ts", ".tsx"} {
		if strings.HasSuffix(joined, ext) {
			noExt = strings.TrimSuffix(joined, ext)
			break
		}
	}
	candidates := []string{
		joined,
		noExt + ".ts",
		noExt + ".tsx",
		noExt + ".js",
		noExt + ".jsx",
		noExt + ".mjs",
		noExt + "/index.ts",
		noExt + "/index.tsx",
		noExt + "/index.js",
	}
	for _, c := range candidates {
		if knownTS[c] && c != fromFile {
			return c
		}
	}
	return ""
}

func analyzeTSFiles(
	tsFiles []tsFileInfo,
	addEdge func(from, to, sym string),
	addFunc func(fm FuncMetric),
	addWrite func(w StateWriteSite),
) {
	if len(tsFiles) == 0 {
		return
	}
	knownTS := map[string]bool{}
	for i := range tsFiles {
		knownTS[tsFiles[i].relPath] = true
		tsFiles[i].topLets = map[string]bool{}
		for _, ln := range tsFiles[i].lines {
			if m := tsTopLetRe.FindStringSubmatch(ln); m != nil {
				tsFiles[i].topLets[m[1]] = true
			}
		}
	}

	reservedMethodNames := map[string]bool{
		"if": true, "for": true, "while": true, "switch": true, "catch": true, "return": true, "else": true,
	}

	for _, tf := range tsFiles {
		// 1. Imports across whole file (handles multiline import blocks cleanly)
		for _, m := range tsImportFromRe.FindAllStringSubmatch(tf.raw, -1) {
			if target := resolveTSImport(tf.relPath, m[1], knownTS); target != "" {
				addEdge(tf.relPath, target, path.Base(target))
			}
		}
		for _, m := range tsRequireRe.FindAllStringSubmatch(tf.raw, -1) {
			if target := resolveTSImport(tf.relPath, m[1], knownTS); target != "" {
				addEdge(tf.relPath, target, path.Base(target))
			}
		}

		// 2. Brace-depth tracking for functions, classes, complexity, and mutable state writes
		type fnCtx struct {
			name       string
			recv       string
			startLine  int
			entryDepth int
			cc         int
		}
		var activeFn *fnCtx
		curClass := ""
		classDepth := -1
		braceDepth := 0

		for idx, rawLine := range tf.lines {
			lineNum := idx + 1
			trimmed := strings.TrimSpace(rawLine)
			if trimmed == "" || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "*") || strings.HasPrefix(trimmed, "/*") {
				continue
			}
			codePart := rawLine
			if ci := strings.Index(codePart, "//"); ci >= 0 {
				codePart = codePart[:ci]
			}

			if m := tsClassRe.FindStringSubmatch(codePart); m != nil {
				curClass = m[1]
				classDepth = braceDepth
			}

			if activeFn == nil {
				var fnName, recv string
				if m := tsFuncDeclRe.FindStringSubmatch(codePart); m != nil {
					fnName = m[1]
				} else if m := tsArrowFnRe.FindStringSubmatch(codePart); m != nil {
					fnName = m[1]
				} else if curClass != "" && braceDepth == classDepth+1 {
					if m := tsMethodRe.FindStringSubmatch(codePart); m != nil && !reservedMethodNames[m[1]] {
						fnName = m[1]
						recv = curClass
					}
				}
				if fnName != "" && strings.Contains(codePart, "{") {
					activeFn = &fnCtx{
						name:       fnName,
						recv:       recv,
						startLine:  lineNum,
						entryDepth: braceDepth,
						cc:         1,
					}
				}
			}

			if activeFn != nil {
				activeFn.cc += len(tsBranchRe.FindAllString(codePart, -1))
				if m := tsAssignRe.FindStringSubmatch(codePart); m != nil {
					lhs := m[1]
					root := strings.Split(strings.Split(lhs, ".")[0], "[")[0]
					if tf.topLets[root] {
						fnLabel := activeFn.name
						if activeFn.recv != "" {
							fnLabel = activeFn.recv + "." + activeFn.name
						}
						addWrite(StateWriteSite{
							StateKind:  "pkg_var",
							StateName:  root,
							OwnerFile:  tf.relPath,
							WriterFile: tf.relPath,
							WriterFunc: fnLabel,
							Line:       lineNum,
							CrossFile:  false,
							WriteOp:    "assign",
						})
					}
				}
			}

			opens := strings.Count(codePart, "{")
			closes := strings.Count(codePart, "}")
			braceDepth += opens - closes
			if braceDepth < 0 {
				braceDepth = 0
			}
			if activeFn != nil && braceDepth <= activeFn.entryDepth {
				addFunc(FuncMetric{
					File:       tf.relPath,
					Name:       activeFn.name,
					Receiver:   activeFn.recv,
					Line:       activeFn.startLine,
					Lines:      lineNum - activeFn.startLine + 1,
					Complexity: activeFn.cc,
				})
				activeFn = nil
			}
			if curClass != "" && braceDepth <= classDepth {
				curClass = ""
				classDepth = -1
			}
		}
	}
}
