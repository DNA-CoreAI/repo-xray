package main

import (
	"path"
	"regexp"
	"strings"
)

var (
	pyDefRe        = regexp.MustCompile(`^(\s*)(?:async\s+)?def\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	pyClassRe      = regexp.MustCompile(`^(\s*)class\s+([A-Za-z_][A-Za-z0-9_]*)\b`)
	pyFromImpRe    = regexp.MustCompile(`^\s*from\s+(\.+[A-Za-z0-9_\.]*|[A-Za-z_][A-Za-z0-9_\.]*)\s+import\s+(.+)$`)
	pyImpRe        = regexp.MustCompile(`^\s*import\s+(.+)$`)
	pyBranchRe     = regexp.MustCompile(`\b(?:if|elif|for|while|except|and|or)\b`)
	pyGlobalStmtRe = regexp.MustCompile(`^\s*global\s+(.+)$`)
	pyTopAssignRe  = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)\s*(?::[^=]+)?=\s*(.+)$`)
	pyAssignRe     = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*|\[[^\]]+\])?)\s*(?:\+|-|\*|/|%|&|\||\^)?=(?:[^=]|$)`)
	pyMutCallRe    = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)?)\.(?:append|extend|update|pop|clear|add|remove|discard|setdefault)\s*\(`)
)

type pyFileInfo struct {
	relPath    string
	raw        string
	lines      []string
	loc        int
	topGlobals map[string]bool // module-level vars/dicts/lists defined at indent 0
}

func buildPyModuleIndex(files []pyFileInfo) map[string]string {
	// Map dotted module path (and suffix variants) -> repo-relative .py file path
	idx := map[string]string{}
	for _, f := range files {
		noExt := strings.TrimSuffix(f.relPath, ".py")
		mod := strings.ReplaceAll(noExt, "/", ".")
		if strings.HasSuffix(mod, ".__init__") {
			pkgMod := strings.TrimSuffix(mod, ".__init__")
			idx[pkgMod] = f.relPath
		}
		idx[mod] = f.relPath
		// Also register suffix without top src/ prefix if present
		if strings.HasPrefix(mod, "src.") {
			idx[strings.TrimPrefix(mod, "src.")] = f.relPath
		}
	}
	return idx
}

func resolvePyImport(fromFile, modSpec string, importedSyms []string, modIndex map[string]string) []struct{ target, sym string } {
	var hits []struct{ target, sym string }
	curDir := path.Dir(fromFile)
	if curDir == "." {
		curDir = ""
	}

	resolveDotted := func(dotted string) string {
		dotted = strings.Trim(dotted, ".")
		if dotted == "" {
			return ""
		}
		if t, ok := modIndex[dotted]; ok {
			return t
		}
		return ""
	}

	var baseDotted string
	if strings.HasPrefix(modSpec, ".") {
		dots := 0
		for dots < len(modSpec) && modSpec[dots] == '.' {
			dots++
		}
		rest := modSpec[dots:]
		dirParts := []string{}
		if curDir != "" {
			dirParts = strings.Split(curDir, "/")
		}
		up := dots - 1
		if up > len(dirParts) {
			return nil
		}
		baseParts := dirParts[:len(dirParts)-up]
		if rest != "" {
			baseParts = append(baseParts, strings.Split(rest, ".")...)
		}
		baseDotted = strings.Join(baseParts, ".")
	} else {
		baseDotted = modSpec
	}

	if target := resolveDotted(baseDotted); target != "" && target != fromFile {
		if len(importedSyms) == 0 {
			hits = append(hits, struct{ target, sym string }{target, path.Base(target)})
		} else {
			for _, s := range importedSyms {
				// If `from pkg import submod`, prefer `pkg.submod` if it is itself a module file!
				if subT := resolveDotted(baseDotted + "." + s); subT != "" && subT != fromFile {
					hits = append(hits, struct{ target, sym string }{subT, s})
				} else {
					hits = append(hits, struct{ target, sym string }{target, s})
				}
			}
		}
		return hits
	}

	// Fallback: `from pkg import submod` where `pkg` has no __init__.py
	for _, s := range importedSyms {
		cand := s
		if baseDotted != "" {
			cand = baseDotted + "." + s
		}
		if subT := resolveDotted(cand); subT != "" && subT != fromFile {
			hits = append(hits, struct{ target, sym string }{subT, s})
		}
	}
	return hits
}

func analyzePythonFiles(
	pyFiles []pyFileInfo,
	addEdge func(from, to, sym string),
	addFunc func(fm FuncMetric),
	addWrite func(w StateWriteSite),
) {
	if len(pyFiles) == 0 {
		return
	}
	modIndex := buildPyModuleIndex(pyFiles)

	// Pass 1: collect module-level globals per file
	for i := range pyFiles {
		pyFiles[i].topGlobals = map[string]bool{}
		for _, ln := range pyFiles[i].lines {
			if m := pyTopAssignRe.FindStringSubmatch(ln); m != nil {
				name := m[1]
				if name != "__all__" && name != "__version__" && !strings.HasPrefix(name, "__") {
					pyFiles[i].topGlobals[name] = true
				}
			}
		}
	}
	globalOwner := map[string]string{}
	for _, pf := range pyFiles {
		for g := range pf.topGlobals {
			if _, exists := globalOwner[g]; !exists {
				globalOwner[g] = pf.relPath
			}
		}
	}

	// Pass 2: imports, function spans & complexity, mutable state writes
	for _, pf := range pyFiles {
		importedTargets := map[string]string{} // local alias -> target file
		type fnCtx struct {
			name   string
			recv   string
			indent int
			start  int
			cc     int
		}
		var activeFn *fnCtx
		curClass := ""
		curClassIndent := -1

		flushFn := func(endLine int) {
			if activeFn == nil {
				return
			}
			addFunc(FuncMetric{
				File:       pf.relPath,
				Name:       activeFn.name,
				Receiver:   activeFn.recv,
				Line:       activeFn.start,
				Lines:      endLine - activeFn.start + 1,
				Complexity: activeFn.cc,
			})
			activeFn = nil
		}

		for idx, rawLine := range pf.lines {
			lineNum := idx + 1
			trimmed := strings.TrimSpace(rawLine)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			// Strip inline comment naively outside strings for branch counting
			codePart := rawLine
			if ci := strings.Index(codePart, " #"); ci >= 0 {
				codePart = codePart[:ci]
			}
			indent := len(rawLine) - len(strings.TrimLeft(rawLine, " \t"))

			if activeFn != nil && indent <= activeFn.indent {
				flushFn(lineNum - 1)
			}
			if curClass != "" && indent <= curClassIndent {
				curClass = ""
				curClassIndent = -1
			}

			// Imports
			if m := pyFromImpRe.FindStringSubmatch(codePart); m != nil {
				modSpec := strings.TrimSpace(m[1])
				rawSyms := strings.Trim(strings.TrimSpace(m[2]), "()")
				var syms []string
				for _, part := range strings.Split(rawSyms, ",") {
					p := strings.TrimSpace(part)
					if p == "" || p == "\\" || p == "*" {
						continue
					}
					alias := p
					if ap := strings.Split(p, " as "); len(ap) == 2 {
						p = strings.TrimSpace(ap[0])
						alias = strings.TrimSpace(ap[1])
					}
					syms = append(syms, p)
					_ = alias
				}
				for _, h := range resolvePyImport(pf.relPath, modSpec, syms, modIndex) {
					addEdge(pf.relPath, h.target, h.sym)
					importedTargets[h.sym] = h.target
				}
				continue
			}
			if m := pyImpRe.FindStringSubmatch(codePart); m != nil {
				for _, part := range strings.Split(m[1], ",") {
					p := strings.TrimSpace(part)
					if p == "" {
						continue
					}
					alias := p
					if ap := strings.Split(p, " as "); len(ap) == 2 {
						p = strings.TrimSpace(ap[0])
						alias = strings.TrimSpace(ap[1])
					}
					for _, h := range resolvePyImport(pf.relPath, p, nil, modIndex) {
						addEdge(pf.relPath, h.target, p)
						importedTargets[alias] = h.target
					}
				}
				continue
			}

			if m := pyClassRe.FindStringSubmatch(codePart); m != nil {
				curClass = m[2]
				curClassIndent = len(m[1])
				continue
			}
			if m := pyDefRe.FindStringSubmatch(codePart); m != nil {
				flushFn(lineNum - 1)
				recv := ""
				if curClass != "" && len(m[1]) > curClassIndent {
					recv = curClass
				}
				activeFn = &fnCtx{
					name:   m[2],
					recv:   recv,
					indent: len(m[1]),
					start:  lineNum,
					cc:     1,
				}
				continue
			}

			if activeFn != nil {
				branches := len(pyBranchRe.FindAllString(codePart, -1))
				activeFn.cc += branches

				fnLabel := activeFn.name
				if activeFn.recv != "" {
					fnLabel = activeFn.recv + "." + activeFn.name
				}
				// Detect explicit `global X` writes or cross-module `imported_mod.X = ...` / `imported_dict[k] = ...`
				if m := pyGlobalStmtRe.FindStringSubmatch(codePart); m != nil {
					for _, g := range strings.Split(m[1], ",") {
						gn := strings.TrimSpace(g)
						if gn == "" {
							continue
						}
						owner := pf.relPath
						if o, ok := importedTargets[gn]; ok {
							owner = o
						}
						addWrite(StateWriteSite{
							StateKind:  "pkg_var",
							StateName:  gn,
							OwnerFile:  owner,
							WriterFile: pf.relPath,
							WriterFunc: fnLabel,
							Line:       lineNum,
							CrossFile:  owner != pf.relPath,
							WriteOp:    "global_assign",
						})
					}
				}
				if m := pyAssignRe.FindStringSubmatch(codePart); m != nil {
					lhs := m[1]
					root := strings.Split(strings.Split(lhs, ".")[0], "[")[0]
					if targetFile, isImp := importedTargets[root]; isImp && targetFile != pf.relPath {
						addWrite(StateWriteSite{
							StateKind:  "pkg_var",
							StateName:  lhs,
							OwnerFile:  targetFile,
							WriterFile: pf.relPath,
							WriterFunc: fnLabel,
							Line:       lineNum,
							CrossFile:  true,
							WriteOp:    "assign",
						})
					} else if pf.topGlobals[root] && strings.Contains(lhs, "[") {
						addWrite(StateWriteSite{
							StateKind:  "pkg_var",
							StateName:  root,
							OwnerFile:  pf.relPath,
							WriterFile: pf.relPath,
							WriterFunc: fnLabel,
							Line:       lineNum,
							CrossFile:  false,
							WriteOp:    "index_assign",
						})
					}
				} else if m := pyMutCallRe.FindStringSubmatch(codePart); m != nil {
					lhs := m[1]
					root := strings.Split(lhs, ".")[0]
					if targetFile, isImp := importedTargets[root]; isImp && targetFile != pf.relPath {
						addWrite(StateWriteSite{
							StateKind:  "pkg_var",
							StateName:  lhs,
							OwnerFile:  targetFile,
							WriterFile: pf.relPath,
							WriterFunc: fnLabel,
							Line:       lineNum,
							CrossFile:  true,
							WriteOp:    "mutate_call",
						})
					} else if pf.topGlobals[root] {
						addWrite(StateWriteSite{
							StateKind:  "pkg_var",
							StateName:  root,
							OwnerFile:  pf.relPath,
							WriterFile: pf.relPath,
							WriterFunc: fnLabel,
							Line:       lineNum,
							CrossFile:  false,
							WriteOp:    "mutate_call",
						})
					}
				}
			}
		}
		flushFn(len(pf.lines))
	}
}
