package main

import (
	"bufio"
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type FuncMetric struct {
	File       string `json:"file"`
	Name       string `json:"name"`
	Receiver   string `json:"receiver,omitempty"`
	Line       int    `json:"line"`
	Lines      int    `json:"lines"`
	Complexity int    `json:"complexity"`
}

type FileMetric struct {
	File         string  `json:"file"`
	Language     string  `json:"language"` // "go" | "python" | "ts" | "dna"
	Package      string  `json:"package"`
	LOC          int     `json:"loc"`
	FuncCount    int     `json:"func_count"`
	MaxCC        int     `json:"max_cc"`
	AvgCC        float64 `json:"avg_cc"`
	OutDegree    int     `json:"out_degree"`
	InDegree     int     `json:"in_degree"`
	Commits      int     `json:"commits"`
	LinesAdded   int     `json:"lines_added"`
	LinesDeleted int     `json:"lines_deleted"`
	ChurnTotal   int     `json:"churn_total"`
	// DNA-IR module resource budget (`@budget(mem = ..., steps = ...)`); only set for .dna modules.
	BudgetMemBytes int64 `json:"budget_mem_bytes,omitempty"`
	BudgetSteps    int64 `json:"budget_steps,omitempty"`
	// RotScore = StaticDebt x (1 + log1p(churn + 10*commits)): static complexity keeps a non-zero floor even with 0 churn.
	RotScore float64 `json:"rot_score"`
	// StaticDebt = LOC x MaxCC / 100 (pure structural debt, churn-independent).
	StaticDebt float64 `json:"static_debt"`
	// LiveHeat = StaticDebt x log1p(churn + 10*commits) (legacy formula; 0 when file untouched in the Git window).
	LiveHeat     float64      `json:"live_heat"`
	InLargestSCC bool         `json:"in_largest_scc"`
	TopFuncs     []FuncMetric `json:"top_funcs"`
	ParseWarning string       `json:"parse_warning,omitempty"`
}

type FileEdge struct {
	From          string   `json:"from"`
	To            string   `json:"to"`
	Count         int      `json:"count"`
	Symbols       []string `json:"symbols"`
	Bidirectional bool     `json:"bidirectional"`
}

type StateWriteSite struct {
	StateKind  string `json:"state_kind"` // "pkg_var" | "struct_field" | "mutex_lock"
	StateName  string `json:"state_name"`
	OwnerFile  string `json:"owner_file"`
	WriterFile string `json:"writer_file"`
	WriterFunc string `json:"writer_func"`
	Line       int    `json:"line"`
	CrossFile  bool   `json:"cross_file"`
	WriteOp    string `json:"write_op"`
}

// PeelCandidate: a file inside the largest SCC that can be detached by cutting only `CutCost` intra-SCC edges.
// Sufficient condition: if all of a file's outgoing (or all incoming) edges to other SCC members are cut,
// that file can no longer lie on any cycle and leaves the SCC.
type PeelCandidate struct {
	File        string   `json:"file"`
	LOC         int      `json:"loc"`
	SCCOutEdges int      `json:"scc_out_edges"`
	SCCInEdges  int      `json:"scc_in_edges"`
	CutCost     int      `json:"cut_cost"`
	CutSide     string   `json:"cut_side"` // "out" | "in"
	CutEdges    []string `json:"cut_edges"`
}

// WildWriteTarget: one shared mutable state mutated from files other than its owner (mutex lock acquisitions excluded).
type WildWriteTarget struct {
	StateName   string   `json:"state_name"`
	StateKind   string   `json:"state_kind"`
	OwnerFile   string   `json:"owner_file"`
	WriteSites  int      `json:"write_sites"`
	WriterFiles []string `json:"writer_files"`
	Sites       []string `json:"sites"`
}

type CoChangePair struct {
	FileA      string  `json:"file_a"`
	FileB      string  `json:"file_b"`
	CoCommits  int     `json:"co_commits"`
	CommitsA   int     `json:"commits_a"`
	CommitsB   int     `json:"commits_b"`
	Jaccard    float64 `json:"jaccard"`
	HasASTEdge bool    `json:"has_ast_edge"`
}

type XraySummary struct {
	TotalFiles          int            `json:"total_files"`
	ParsedFiles         int            `json:"parsed_files"`
	SkippedParseFiles   int            `json:"skipped_parse_files"`
	Languages           map[string]int `json:"languages"`
	TotalLOC            int            `json:"total_loc"`
	TotalFunctions      int            `json:"total_functions"`
	TotalFileEdges      int            `json:"total_file_edges"`
	BidirectionalCycles int            `json:"bidirectional_cycles"`
	TarjanSCCCount      int            `json:"tarjan_scc_count"`
	LargestSCCSize      int            `json:"largest_scc_size"`
	MaxComplexity       int            `json:"max_complexity"`
	MaxComplexityFunc   string         `json:"max_complexity_func"`
	TotalStateWrites    int            `json:"total_state_writes"`
	// CrossFileStateWrites counts ONLY real mutations (pkg_var / struct_field) from a non-owner file.
	CrossFileStateWrites int `json:"cross_file_state_writes"`
	// CrossFileLockAcquires counts package-level mutex Lock()/RLock() calls from a non-owner file (NOT writes).
	CrossFileLockAcquires int `json:"cross_file_lock_acquires"`
	WildWriteStates       int `json:"wild_write_states"`
	SCCPeelableCost1      int `json:"scc_peelable_cost1"`
	HiddenCoChangePairs   int `json:"hidden_cochange_pairs"`
	// DNA-IR module totals across all parsed .dna files (0 when the repo has no .dna modules).
	DnaModules             int   `json:"dna_modules"`
	DnaBudgetMemBytesTotal int64 `json:"dna_budget_mem_bytes_total"`
	DnaBudgetStepsTotal    int64 `json:"dna_budget_steps_total"`
}

type XrayReport struct {
	RepoPath           string            `json:"repo_path"`
	GitHead            string            `json:"git_head"`
	Summary            XraySummary       `json:"summary"`
	Files              []FileMetric      `json:"files"`
	Edges              []FileEdge        `json:"edges"`
	BidirectionalPairs [][2]string       `json:"bidirectional_pairs"`
	TarjanSCCs         [][]string        `json:"tarjan_sccs"`
	StateWrites        []StateWriteSite  `json:"state_writes"`
	CoChanges          []CoChangePair    `json:"co_changes"`
	Functions          []FuncMetric      `json:"functions"`
	SCCPeel            []PeelCandidate   `json:"scc_peel"`
	WildWriteTargets   []WildWriteTarget `json:"wild_write_targets"`
}

var skipDirs = map[string]bool{
	".git": true, "node_modules": true, "venv": true, ".venv": true, "venv-rocm": true,
	"__pycache__": true, ".pytest_cache": true, ".mypy_cache": true, ".ruff_cache": true,
	"dist": true, "dist-snapshot": true, "dist_snapshot": true, "build": true, "target": true,
	"vendor": true, ".next": true, "out": true, "coverage": true,
	".tox": true, ".eggs": true, "results": true, "results_full": true, "results_smoke": true,
	"archive": true, "tmp": true, ".idea": true, ".vscode": true, ".cursor": true,
}

func shouldExcludeRelPath(rel string, extraExcludes []string) bool {
	norm := strings.TrimPrefix(strings.ReplaceAll(rel, "\\", "/"), "./")
	segs := strings.Split(norm, "/")
	for i, seg := range segs {
		if i < len(segs)-1 && seg != "." && (skipDirs[seg] || strings.HasPrefix(seg, ".")) {
			return true
		}
		if i == len(segs)-1 && skipDirs[seg] {
			return true
		}
	}
	for _, raw := range extraExcludes {
		pat := strings.Trim(strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/"), "/")
		if pat == "" {
			continue
		}
		// Match full relative path, path prefix, any single segment, or glob pattern
		if norm == pat || strings.HasPrefix(norm, pat+"/") {
			return true
		}
		if ok, _ := path.Match(pat, norm); ok {
			return true
		}
		for _, seg := range segs {
			if seg == pat {
				return true
			}
			if ok, _ := path.Match(pat, seg); ok {
				return true
			}
		}
	}
	return false
}

func classifySourceFile(relPath string) string {
	base := path.Base(relPath)
	lower := strings.ToLower(base)
	switch {
	case strings.HasSuffix(lower, ".go"):
		if strings.HasSuffix(lower, "_test.go") {
			return ""
		}
		return "go"
	case strings.HasSuffix(lower, ".py"):
		if strings.HasPrefix(lower, "test_") || strings.HasSuffix(lower, "_test.py") || lower == "conftest.py" {
			return ""
		}
		return "python"
	case strings.HasSuffix(lower, ".ts") || strings.HasSuffix(lower, ".tsx") ||
		strings.HasSuffix(lower, ".js") || strings.HasSuffix(lower, ".jsx") || strings.HasSuffix(lower, ".mjs"):
		if strings.HasSuffix(lower, ".d.ts") || strings.Contains(lower, ".test.") || strings.Contains(lower, ".spec.") {
			return ""
		}
		return "ts"
	case strings.HasSuffix(lower, ".dna"):
		return "dna"
	}
	return ""
}

func exprTypeName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return exprTypeName(t.X)
	case *ast.IndexExpr:
		return exprTypeName(t.X)
	case *ast.IndexListExpr:
		return exprTypeName(t.X)
	case *ast.SelectorExpr:
		return t.Sel.Name
	}
	return ""
}

func isMutexType(expr ast.Expr) bool {
	if sel, ok := expr.(*ast.SelectorExpr); ok {
		if id, ok2 := sel.X.(*ast.Ident); ok2 && id.Name == "sync" {
			return sel.Sel.Name == "Mutex" || sel.Sel.Name == "RWMutex"
		}
	}
	return false
}

func computeComplexity(body *ast.BlockStmt) int {
	if body == nil {
		return 1
	}
	cc := 1
	ast.Inspect(body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.IfStmt, *ast.ForStmt, *ast.RangeStmt:
			cc++
		case *ast.CaseClause:
			if len(x.List) > 0 {
				cc++
			}
		case *ast.CommClause:
			if x.Comm != nil {
				cc++
			}
		case *ast.BinaryExpr:
			if x.Op == token.LAND || x.Op == token.LOR {
				cc++
			}
		}
		return true
	})
	return cc
}

func tarjanSCC(nodes []string, adj map[string][]string) [][]string {
	index := 0
	indices := make(map[string]int, len(nodes))
	lowlink := make(map[string]int, len(nodes))
	onStack := make(map[string]bool, len(nodes))
	var stack []string
	var sccs [][]string

	var strongConnect func(v string)
	strongConnect = func(v string) {
		index++
		indices[v] = index
		lowlink[v] = index
		stack = append(stack, v)
		onStack[v] = true

		for _, w := range adj[v] {
			if indices[w] == 0 {
				strongConnect(w)
				if lowlink[w] < lowlink[v] {
					lowlink[v] = lowlink[w]
				}
			} else if onStack[w] {
				if indices[w] < lowlink[v] {
					lowlink[v] = indices[w]
				}
			}
		}

		if lowlink[v] == indices[v] {
			var comp []string
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack[w] = false
				comp = append(comp, w)
				if w == v {
					break
				}
			}
			if len(comp) >= 2 {
				sort.Strings(comp)
				sccs = append(sccs, comp)
			}
		}
	}

	sortedNodes := append([]string(nil), nodes...)
	sort.Strings(sortedNodes)
	for _, n := range sortedNodes {
		if indices[n] == 0 {
			strongConnect(n)
		}
	}
	sort.Slice(sccs, func(i, j int) bool {
		if len(sccs[i]) != len(sccs[j]) {
			return len(sccs[i]) > len(sccs[j])
		}
		return sccs[i][0] < sccs[j][0]
	})
	return sccs
}

type gitStats struct {
	head      string
	commits   map[string]int
	added     map[string]int
	deleted   map[string]int
	coCommits map[[2]string]int
}

func collectGitChurn(repoDir string, limit int, knownFiles map[string]bool) gitStats {
	st := gitStats{
		commits:   map[string]int{},
		added:     map[string]int{},
		deleted:   map[string]int{},
		coCommits: map[[2]string]int{},
	}
	if headOut, err := exec.Command("git", "-C", repoDir, "rev-parse", "--short", "HEAD").Output(); err == nil {
		st.head = strings.TrimSpace(string(headOut))
	}
	if limit <= 0 {
		return st
	}
	prefix := ""
	if pOut, err := exec.Command("git", "-C", repoDir, "rev-parse", "--show-prefix").Output(); err == nil {
		prefix = strings.TrimSpace(string(pOut))
	}
	cmd := exec.Command("git", "-C", repoDir, "log", fmt.Sprintf("-n%d", limit), "--numstat", "--format=COMMIT:%H", "--", ".")
	out, err := cmd.Output()
	if err != nil {
		return st
	}
	scanner := bufio.NewScanner(bytes.NewReader(out))
	buf := make([]byte, 0, 1024*1024)
	scanner.Buffer(buf, 8*1024*1024)

	var curFiles []string
	flushCommit := func() {
		if len(curFiles) == 0 {
			return
		}
		uniqMap := map[string]bool{}
		var uniq []string
		for _, f := range curFiles {
			if !uniqMap[f] {
				uniqMap[f] = true
				uniq = append(uniq, f)
			}
		}
		for _, f := range uniq {
			st.commits[f]++
		}
		if len(uniq) >= 2 && len(uniq) <= 15 {
			sort.Strings(uniq)
			for i := 0; i < len(uniq); i++ {
				for j := i + 1; j < len(uniq); j++ {
					st.coCommits[[2]string{uniq[i], uniq[j]}]++
				}
			}
		}
		curFiles = curFiles[:0]
	}

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "COMMIT:") {
			flushCommit()
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) != 3 {
			continue
		}
		rel := strings.ReplaceAll(fields[2], "\\", "/")
		if prefix != "" && strings.HasPrefix(rel, prefix) {
			rel = strings.TrimPrefix(rel, prefix)
		}
		if !knownFiles[rel] {
			continue
		}
		add, _ := strconv.Atoi(fields[0])
		del, _ := strconv.Atoi(fields[1])
		st.added[rel] += add
		st.deleted[rel] += del
		curFiles = append(curFiles, rel)
	}
	flushCommit()
	return st
}

type parsedGoFile struct {
	relPath string
	dirRel  string
	pkg     string
	loc     int
	astFile *ast.File
	warn    string
}

func analyzeGoDirectory(
	files []parsedGoFile,
	fset *token.FileSet,
	dirToFiles map[string][]string,
	addEdge func(from, to, sym string),
	addFunc func(fm FuncMetric),
	addWrite func(w StateWriteSite),
) {
	symOwner := map[string]string{}
	pkgVars := map[string]string{}
	pkgMutexes := map[string]string{}
	structOwner := map[string]string{}

	for _, pf := range files {
		if pf.astFile == nil {
			continue
		}
		for _, decl := range pf.astFile.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Recv == nil && d.Name != nil && d.Name.Name != "_" && d.Name.Name != "init" {
					symOwner[d.Name.Name] = pf.relPath
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch s := spec.(type) {
					case *ast.TypeSpec:
						if s.Name != nil && s.Name.Name != "_" {
							symOwner[s.Name.Name] = pf.relPath
							if _, ok := s.Type.(*ast.StructType); ok {
								structOwner[s.Name.Name] = pf.relPath
							}
						}
					case *ast.ValueSpec:
						for _, nm := range s.Names {
							if nm.Name == "_" {
								continue
							}
							symOwner[nm.Name] = pf.relPath
							if d.Tok == token.VAR {
								pkgVars[nm.Name] = pf.relPath
								if isMutexType(s.Type) {
									pkgMutexes[nm.Name] = pf.relPath
								}
							}
						}
					}
				}
			}
		}
	}

	// Cross-directory Go imports within the same repo
	for _, pf := range files {
		if pf.astFile == nil {
			continue
		}
		for _, imp := range pf.astFile.Imports {
			impPath := strings.Trim(imp.Path.Value, `"`)
			for otherDir, otherFiles := range dirToFiles {
				if otherDir == "." || otherDir == "" || otherDir == pf.dirRel {
					continue
				}
				if impPath == otherDir || strings.HasSuffix(impPath, "/"+otherDir) {
					if len(otherFiles) > 0 {
						addEdge(pf.relPath, otherFiles[0], "pkg:"+path.Base(otherDir))
					}
				}
			}
		}
	}

	for _, pf := range files {
		if pf.astFile == nil {
			continue
		}
		for _, decl := range pf.astFile.Decls {
			fd, ok := decl.(*ast.FuncDecl)
			if !ok || fd.Name == nil {
				continue
			}
			recvName := ""
			recvType := ""
			if fd.Recv != nil && len(fd.Recv.List) > 0 {
				f0 := fd.Recv.List[0]
				recvType = exprTypeName(f0.Type)
				if len(f0.Names) > 0 {
					recvName = f0.Names[0].Name
				}
				if recvType != "" {
					if owner, ok2 := symOwner[recvType]; ok2 {
						addEdge(pf.relPath, owner, recvType)
					}
				}
			}
			funcLabel := fd.Name.Name
			if recvType != "" {
				funcLabel = fmt.Sprintf("(%s).%s", recvType, fd.Name.Name)
			}
			startPos := fset.Position(fd.Pos())
			endPos := fset.Position(fd.End())
			addFunc(FuncMetric{
				File:       pf.relPath,
				Name:       fd.Name.Name,
				Receiver:   recvType,
				Line:       startPos.Line,
				Lines:      endPos.Line - startPos.Line + 1,
				Complexity: computeComplexity(fd.Body),
			})

			locals := map[string]bool{}
			if recvName != "" {
				locals[recvName] = true
			}
			if fd.Type.Params != nil {
				for _, p := range fd.Type.Params.List {
					for _, pn := range p.Names {
						locals[pn.Name] = true
					}
				}
			}
			if fd.Type.Results != nil {
				for _, p := range fd.Type.Results.List {
					for _, pn := range p.Names {
						locals[pn.Name] = true
					}
				}
			}
			if fd.Body == nil {
				continue
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.AssignStmt:
					if x.Tok == token.DEFINE {
						for _, lhs := range x.Lhs {
							if id, ok := lhs.(*ast.Ident); ok {
								locals[id.Name] = true
							}
						}
					}
				case *ast.DeclStmt:
					if gd, ok := x.Decl.(*ast.GenDecl); ok {
						for _, sp := range gd.Specs {
							if vs, ok2 := sp.(*ast.ValueSpec); ok2 {
								for _, nm := range vs.Names {
									locals[nm.Name] = true
								}
							}
						}
					}
				}
				return true
			})

			checkWriteTarget := func(lhs ast.Expr, op string) {
				pos := fset.Position(lhs.Pos())
				switch t := lhs.(type) {
				case *ast.Ident:
					if !locals[t.Name] {
						if owner, isPkgVar := pkgVars[t.Name]; isPkgVar {
							addWrite(StateWriteSite{
								StateKind: "pkg_var", StateName: t.Name, OwnerFile: owner,
								WriterFile: pf.relPath, WriterFunc: funcLabel, Line: pos.Line,
								CrossFile: owner != pf.relPath, WriteOp: op,
							})
						}
					}
				case *ast.IndexExpr:
					if id, ok := t.X.(*ast.Ident); ok && !locals[id.Name] {
						if owner, isPkgVar := pkgVars[id.Name]; isPkgVar {
							addWrite(StateWriteSite{
								StateKind: "pkg_var", StateName: id.Name, OwnerFile: owner,
								WriterFile: pf.relPath, WriterFunc: funcLabel, Line: pos.Line,
								CrossFile: owner != pf.relPath, WriteOp: "index_assign",
							})
						}
					} else if sel, ok := t.X.(*ast.SelectorExpr); ok {
						if rid, ok2 := sel.X.(*ast.Ident); ok2 {
							if recvName != "" && rid.Name == recvName && recvType != "" {
								if owner, ok3 := structOwner[recvType]; ok3 {
									addWrite(StateWriteSite{
										StateKind: "struct_field", StateName: recvType + "." + sel.Sel.Name, OwnerFile: owner,
										WriterFile: pf.relPath, WriterFunc: funcLabel, Line: pos.Line,
										CrossFile: owner != pf.relPath, WriteOp: "index_assign",
									})
								}
							} else if !locals[rid.Name] {
								if owner, isPkgVar := pkgVars[rid.Name]; isPkgVar {
									addWrite(StateWriteSite{
										StateKind: "pkg_var", StateName: rid.Name + "." + sel.Sel.Name, OwnerFile: owner,
										WriterFile: pf.relPath, WriterFunc: funcLabel, Line: pos.Line,
										CrossFile: owner != pf.relPath, WriteOp: "index_assign",
									})
								}
							}
						}
					}
				case *ast.SelectorExpr:
					if rid, ok := t.X.(*ast.Ident); ok {
						if recvName != "" && rid.Name == recvName && recvType != "" {
							if owner, ok2 := structOwner[recvType]; ok2 {
								addWrite(StateWriteSite{
									StateKind: "struct_field", StateName: recvType + "." + t.Sel.Name, OwnerFile: owner,
									WriterFile: pf.relPath, WriterFunc: funcLabel, Line: pos.Line,
									CrossFile: owner != pf.relPath, WriteOp: op,
								})
							}
						} else if !locals[rid.Name] {
							if owner, isPkgVar := pkgVars[rid.Name]; isPkgVar {
								addWrite(StateWriteSite{
									StateKind: "pkg_var", StateName: rid.Name + "." + t.Sel.Name, OwnerFile: owner,
									WriterFile: pf.relPath, WriterFunc: funcLabel, Line: pos.Line,
									CrossFile: owner != pf.relPath, WriteOp: op,
								})
							}
						}
					}
				}
			}

			ast.Inspect(fd.Body, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.Ident:
					if !locals[x.Name] {
						if owner, ok := symOwner[x.Name]; ok && owner != pf.relPath {
							addEdge(pf.relPath, owner, x.Name)
						}
					}
				case *ast.AssignStmt:
					if x.Tok != token.DEFINE {
						for _, lhs := range x.Lhs {
							checkWriteTarget(lhs, "assign")
						}
					}
				case *ast.IncDecStmt:
					checkWriteTarget(x.X, "incdec")
				case *ast.CallExpr:
					if id, ok := x.Fun.(*ast.Ident); ok && id.Name == "delete" && len(x.Args) >= 1 {
						checkWriteTarget(x.Args[0], "map_delete")
					} else if sel, ok := x.Fun.(*ast.SelectorExpr); ok {
						if sel.Sel.Name == "Lock" || sel.Sel.Name == "RLock" {
							if id, ok2 := sel.X.(*ast.Ident); ok2 && !locals[id.Name] {
								if owner, isMu := pkgMutexes[id.Name]; isMu {
									pos := fset.Position(sel.Pos())
									addWrite(StateWriteSite{
										StateKind: "mutex_lock", StateName: id.Name, OwnerFile: owner,
										WriterFile: pf.relPath, WriterFunc: funcLabel, Line: pos.Line,
										CrossFile: owner != pf.relPath, WriteOp: strings.ToLower(sel.Sel.Name),
									})
								}
							}
						}
					}
				}
				return true
			})
		}
	}
}

func AnalyzeRepo(repoDir string, gitLimit int) (*XrayReport, error) {
	return AnalyzeRepoWithExcludes(repoDir, gitLimit, nil)
}

func AnalyzeRepoWithExcludes(repoDir string, gitLimit int, extraExcludes []string) (*XrayReport, error) {
	fset := token.NewFileSet()
	type fileMeta struct {
		relPath string
		lang    string
		pkg     string
		loc     int
		parsed  bool
		warn    string
	}
	var allMeta []fileMeta
	knownFiles := map[string]bool{}
	langCounts := map[string]int{}

	goByDir := map[string][]parsedGoFile{}
	goDirFileList := map[string][]string{}
	var pyFiles []pyFileInfo
	var tsFiles []tsFileInfo
	var dnaFiles []dnaFileInfo

	// Prefer `git ls-files --cached --others --exclude-standard` inside Git repos so `.gitignore`
	// (browser dumps, build artifacts, temp workdirs) is 100% honored while untracked source files are still scanned!
	var candidateRelPaths []string
	usedGitLs := false
	if lsOut, gerr := exec.Command("git", "-C", repoDir, "ls-files", "--cached", "--others", "--exclude-standard", "--", ".").Output(); gerr == nil && len(bytes.TrimSpace(lsOut)) > 0 {
		usedGitLs = true
		seenRel := map[string]bool{}
		for _, ln := range strings.Split(string(lsOut), "\n") {
			rel := strings.TrimSpace(strings.ReplaceAll(ln, "\\", "/"))
			if rel == "" || seenRel[rel] {
				continue
			}
			seenRel[rel] = true
			if !shouldExcludeRelPath(rel, extraExcludes) {
				if st, serr := os.Stat(filepath.Join(repoDir, filepath.FromSlash(rel))); serr == nil && !st.IsDir() {
					candidateRelPaths = append(candidateRelPaths, rel)
				}
			}
		}
	}

	if !usedGitLs {
		err := filepath.WalkDir(repoDir, func(fullPath string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			relOS, err := filepath.Rel(repoDir, fullPath)
			if err != nil {
				return nil
			}
			relSlash := strings.ReplaceAll(relOS, "\\", "/")
			if d.IsDir() {
				if fullPath != repoDir && shouldExcludeRelPath(relSlash+"/x", extraExcludes) {
					return filepath.SkipDir
				}
				return nil
			}
			if !shouldExcludeRelPath(relSlash, extraExcludes) {
				candidateRelPaths = append(candidateRelPaths, relSlash)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	for _, rel := range candidateRelPaths {
		lang := classifySourceFile(rel)
		if lang == "" {
			continue
		}
		fullPath := filepath.Join(repoDir, filepath.FromSlash(rel))
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			continue
		}
		loc := bytes.Count(raw, []byte{'\n'}) + 1
		knownFiles[rel] = true
		langCounts[lang]++

		switch lang {
		case "go":
			af, perr := parser.ParseFile(fset, fullPath, raw, parser.AllErrors)
			warn := ""
			if perr != nil {
				warn = perr.Error()
				if len(warn) > 160 {
					warn = warn[:160]
				}
			}
			pkg := ""
			if af != nil && af.Name != nil {
				pkg = af.Name.Name
			}
			dirRel := path.Dir(rel)
			goByDir[dirRel] = append(goByDir[dirRel], parsedGoFile{
				relPath: rel, dirRel: dirRel, pkg: pkg, loc: loc, astFile: af, warn: warn,
			})
			goDirFileList[dirRel] = append(goDirFileList[dirRel], rel)
			allMeta = append(allMeta, fileMeta{
				relPath: rel, lang: "go", pkg: pkg, loc: loc, parsed: af != nil, warn: warn,
			})
		case "python":
			txt := string(raw)
			pyFiles = append(pyFiles, pyFileInfo{
				relPath: rel, raw: txt, lines: strings.Split(txt, "\n"), loc: loc,
			})
			allMeta = append(allMeta, fileMeta{
				relPath: rel, lang: "python", pkg: path.Dir(rel), loc: loc, parsed: true,
			})
		case "ts":
			txt := string(raw)
			tsFiles = append(tsFiles, tsFileInfo{
				relPath: rel, raw: txt, lines: strings.Split(txt, "\n"), loc: loc,
			})
			allMeta = append(allMeta, fileMeta{
				relPath: rel, lang: "ts", pkg: path.Dir(rel), loc: loc, parsed: true,
			})
		case "dna":
			txt := string(raw)
			di := parseDnaFile(rel, txt, loc)
			dnaFiles = append(dnaFiles, di)
			warn := di.warn
			if len(warn) > 160 {
				warn = warn[:160]
			}
			allMeta = append(allMeta, fileMeta{
				relPath: rel, lang: "dna", pkg: di.module, loc: loc, parsed: true, warn: warn,
			})
		}
	}
	sort.Slice(allMeta, func(i, j int) bool { return allMeta[i].relPath < allMeta[j].relPath })
	for d := range goDirFileList {
		sort.Strings(goDirFileList[d])
	}

	edgeSyms := map[[2]string]map[string]int{}
	var allFuncs []FuncMetric
	fileFuncs := map[string][]FuncMetric{}
	var allWrites []StateWriteSite
	writeDedup := map[string]bool{}

	addEdge := func(from, to, sym string) {
		if from == to || to == "" {
			return
		}
		k := [2]string{from, to}
		m := edgeSyms[k]
		if m == nil {
			m = map[string]int{}
			edgeSyms[k] = m
		}
		m[sym]++
	}
	addFunc := func(fm FuncMetric) {
		allFuncs = append(allFuncs, fm)
		fileFuncs[fm.File] = append(fileFuncs[fm.File], fm)
	}
	addWrite := func(w StateWriteSite) {
		key := fmt.Sprintf("%s|%s|%s|%s|%d", w.StateKind, w.StateName, w.WriterFile, w.WriterFunc, w.Line)
		if writeDedup[key] {
			return
		}
		writeDedup[key] = true
		allWrites = append(allWrites, w)
	}

	// Run language analyzers
	var goDirs []string
	for d := range goByDir {
		goDirs = append(goDirs, d)
	}
	sort.Strings(goDirs)
	for _, d := range goDirs {
		analyzeGoDirectory(goByDir[d], fset, goDirFileList, addEdge, addFunc, addWrite)
	}
	analyzePythonFiles(pyFiles, addEdge, addFunc, addWrite)
	analyzeTSFiles(tsFiles, addEdge, addFunc, addWrite)
	analyzeDnaFiles(dnaFiles, addFunc)

	// DNA-IR cross-language linkage: build the exported c_abi symbol index, then
	// attribute any Go / Python / TS / JS file referencing one of those symbols
	// as a consumer with a dependency edge onto the owning .dna module.
	if len(dnaFiles) > 0 {
		exportIndex := map[string]string{}
		for _, df := range dnaFiles {
			for _, sym := range df.exports {
				if _, taken := exportIndex[sym]; !taken {
					exportIndex[sym] = df.relPath
				}
			}
		}
		if len(exportIndex) > 0 {
			rawCache := map[string]string{}
			for _, pf := range pyFiles {
				rawCache[pf.relPath] = pf.raw
			}
			for _, tf := range tsFiles {
				rawCache[tf.relPath] = tf.raw
			}
			readFile := func(rel string) (string, bool) {
				if r, ok := rawCache[rel]; ok {
					return r, true
				}
				b, rerr := os.ReadFile(filepath.Join(repoDir, filepath.FromSlash(rel)))
				if rerr != nil {
					return "", false
				}
				return string(b), true
			}
			var nonDna []string
			for _, meta := range allMeta {
				if meta.lang != "dna" {
					nonDna = append(nonDna, meta.relPath)
				}
			}
			scanDnaExportRefs(nonDna, readFile, exportIndex, addEdge)
		}
	}

	// Build edges, degrees, bidirectional cycles, Tarjan SCCs
	var edges []FileEdge
	edgePresent := map[[2]string]bool{}
	for k := range edgeSyms {
		edgePresent[k] = true
	}
	adj := map[string][]string{}
	outDeg := map[string]int{}
	inDeg := map[string]int{}
	biPairSet := map[[2]string]bool{}
	var biPairs [][2]string

	for k, symMap := range edgeSyms {
		from, to := k[0], k[1]
		var syms []string
		totalRefs := 0
		for s, c := range symMap {
			syms = append(syms, s)
			totalRefs += c
		}
		sort.Strings(syms)
		if len(syms) > 12 {
			syms = syms[:12]
		}
		isBi := edgePresent[[2]string{to, from}]
		edges = append(edges, FileEdge{
			From: from, To: to, Count: totalRefs, Symbols: syms, Bidirectional: isBi,
		})
		adj[from] = append(adj[from], to)
		outDeg[from]++
		inDeg[to]++
		if isBi {
			a, b := from, to
			if a > b {
				a, b = b, a
			}
			pk := [2]string{a, b}
			if !biPairSet[pk] {
				biPairSet[pk] = true
				biPairs = append(biPairs, pk)
			}
		}
	}
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].From != edges[j].From {
			return edges[i].From < edges[j].From
		}
		return edges[i].To < edges[j].To
	})
	sort.Slice(biPairs, func(i, j int) bool {
		if biPairs[i][0] != biPairs[j][0] {
			return biPairs[i][0] < biPairs[j][0]
		}
		return biPairs[i][1] < biPairs[j][1]
	})

	var nodeNames []string
	for _, fm := range allMeta {
		nodeNames = append(nodeNames, fm.relPath)
	}
	sccs := tarjanSCC(nodeNames, adj)

	gStats := collectGitChurn(repoDir, gitLimit, knownFiles)

	dnaByFile := map[string]dnaFileInfo{}
	for _, df := range dnaFiles {
		dnaByFile[df.relPath] = df
	}
	dnaBudgetMemTotal := int64(0)
	dnaBudgetStepsTotal := int64(0)

	var fileMetrics []FileMetric
	totalLOC := 0
	parsedCount := 0
	skippedCount := 0
	maxCC := 0
	maxCCFunc := ""

	for _, meta := range allMeta {
		totalLOC += meta.loc
		if meta.parsed {
			parsedCount++
		} else {
			skippedCount++
		}
		flist := fileFuncs[meta.relPath]
		sort.Slice(flist, func(i, j int) bool {
			if flist[i].Complexity != flist[j].Complexity {
				return flist[i].Complexity > flist[j].Complexity
			}
			return flist[i].Lines > flist[j].Lines
		})
		fMaxCC := 0
		sumCC := 0
		for _, fm := range flist {
			sumCC += fm.Complexity
			if fm.Complexity > fMaxCC {
				fMaxCC = fm.Complexity
			}
			if fm.Complexity > maxCC {
				maxCC = fm.Complexity
				maxCCFunc = fmt.Sprintf("%s:%s", fm.File, fm.Name)
			}
		}
		avgCC := 0.0
		if len(flist) > 0 {
			avgCC = math.Round((float64(sumCC)/float64(len(flist)))*100) / 100
		}
		topF := flist
		if len(topF) > 5 {
			topF = topF[:5]
		}
		churn := gStats.added[meta.relPath] + gStats.deleted[meta.relPath]
		staticDebt := float64(meta.loc) * math.Max(1.0, float64(fMaxCC)) / 100.0
		heatLog := math.Log1p(float64(churn + gStats.commits[meta.relPath]*10))
		liveHeat := staticDebt * heatLog
		// Zero-churn trap fix: keep static debt as a floor so untouched CC bombs never render as "healthy green".
		rot := staticDebt * (1.0 + heatLog)
		var budgetMem, budgetSteps int64
		if df, isDna := dnaByFile[meta.relPath]; isDna && df.hasBudget {
			budgetMem = df.memBytes
			budgetSteps = df.steps
			dnaBudgetMemTotal += df.memBytes
			dnaBudgetStepsTotal += df.steps
		}
		fileMetrics = append(fileMetrics, FileMetric{
			File:           meta.relPath,
			Language:       meta.lang,
			Package:        meta.pkg,
			LOC:            meta.loc,
			FuncCount:      len(flist),
			MaxCC:          fMaxCC,
			AvgCC:          avgCC,
			OutDegree:      outDeg[meta.relPath],
			InDegree:       inDeg[meta.relPath],
			Commits:        gStats.commits[meta.relPath],
			LinesAdded:     gStats.added[meta.relPath],
			LinesDeleted:   gStats.deleted[meta.relPath],
			ChurnTotal:     churn,
			RotScore:       math.Round(rot*10) / 10,
			StaticDebt:     math.Round(staticDebt*10) / 10,
			LiveHeat:       math.Round(liveHeat*10) / 10,
			InLargestSCC:   len(sccs) > 0 && containsSorted(sccs[0], meta.relPath),
			TopFuncs:       topF,
			ParseWarning:   meta.warn,
			BudgetMemBytes: budgetMem,
			BudgetSteps:    budgetSteps,
		})
	}

	var coChanges []CoChangePair
	hiddenCo := 0
	for pk, co := range gStats.coCommits {
		if co < 3 {
			continue
		}
		ca := gStats.commits[pk[0]]
		cb := gStats.commits[pk[1]]
		denom := ca + cb - co
		jac := 0.0
		if denom > 0 {
			jac = math.Round((float64(co)/float64(denom))*1000) / 1000
		}
		hasAST := edgePresent[[2]string{pk[0], pk[1]}] || edgePresent[[2]string{pk[1], pk[0]}]
		if !hasAST {
			hiddenCo++
		}
		coChanges = append(coChanges, CoChangePair{
			FileA: pk[0], FileB: pk[1], CoCommits: co, CommitsA: ca, CommitsB: cb, Jaccard: jac, HasASTEdge: hasAST,
		})
	}
	sort.Slice(coChanges, func(i, j int) bool {
		if coChanges[i].CoCommits != coChanges[j].CoCommits {
			return coChanges[i].CoCommits > coChanges[j].CoCommits
		}
		return coChanges[i].Jaccard > coChanges[j].Jaccard
	})

	crossWrites := 0
	crossLocks := 0
	for _, w := range allWrites {
		if !w.CrossFile {
			continue
		}
		if w.StateKind == "mutex_lock" {
			crossLocks++
		} else {
			crossWrites++
		}
	}
	wildTargets := buildWildWriteTargets(allWrites)
	var peel []PeelCandidate
	if len(sccs) > 0 {
		locByFile := map[string]int{}
		for _, fm := range fileMetrics {
			locByFile[fm.File] = fm.LOC
		}
		peel = buildSCCPeel(sccs[0], edges, locByFile)
	}
	peelCost1 := 0
	for _, p := range peel {
		if p.CutCost == 1 {
			peelCost1++
		}
	}
	sort.Slice(allWrites, func(i, j int) bool {
		if allWrites[i].CrossFile != allWrites[j].CrossFile {
			return allWrites[i].CrossFile
		}
		if allWrites[i].StateName != allWrites[j].StateName {
			return allWrites[i].StateName < allWrites[j].StateName
		}
		return allWrites[i].WriterFile < allWrites[j].WriterFile
	})

	largestSCC := 0
	if len(sccs) > 0 {
		largestSCC = len(sccs[0])
	}

	return &XrayReport{
		RepoPath: repoDir,
		GitHead:  gStats.head,
		Summary: XraySummary{
			TotalFiles:             len(allMeta),
			ParsedFiles:            parsedCount,
			SkippedParseFiles:      skippedCount,
			Languages:              langCounts,
			TotalLOC:               totalLOC,
			TotalFunctions:         len(allFuncs),
			TotalFileEdges:         len(edges),
			BidirectionalCycles:    len(biPairs),
			TarjanSCCCount:         len(sccs),
			LargestSCCSize:         largestSCC,
			MaxComplexity:          maxCC,
			MaxComplexityFunc:      maxCCFunc,
			TotalStateWrites:       len(allWrites),
			CrossFileStateWrites:   crossWrites,
			CrossFileLockAcquires:  crossLocks,
			WildWriteStates:        len(wildTargets),
			SCCPeelableCost1:       peelCost1,
			HiddenCoChangePairs:    hiddenCo,
			DnaModules:             len(dnaFiles),
			DnaBudgetMemBytesTotal: dnaBudgetMemTotal,
			DnaBudgetStepsTotal:    dnaBudgetStepsTotal,
		},
		Files:              fileMetrics,
		Edges:              edges,
		BidirectionalPairs: biPairs,
		TarjanSCCs:         sccs,
		StateWrites:        allWrites,
		CoChanges:          coChanges,
		Functions:          allFuncs,
		SCCPeel:            peel,
		WildWriteTargets:   wildTargets,
	}, nil
}

func containsSorted(sorted []string, s string) bool {
	i := sort.SearchStrings(sorted, s)
	return i < len(sorted) && sorted[i] == s
}

func buildWildWriteTargets(writes []StateWriteSite) []WildWriteTarget {
	type agg struct {
		t       WildWriteTarget
		writers map[string]bool
	}
	by := map[string]*agg{}
	var order []string
	for _, w := range writes {
		if !w.CrossFile || w.StateKind == "mutex_lock" {
			continue
		}
		root := w.StateName
		if w.StateKind == "pkg_var" {
			if i := strings.Index(root, "."); i > 0 {
				root = root[:i]
			}
		}
		key := w.OwnerFile + "|" + root
		a, ok := by[key]
		if !ok {
			a = &agg{t: WildWriteTarget{StateName: root, StateKind: w.StateKind, OwnerFile: w.OwnerFile}, writers: map[string]bool{}}
			by[key] = a
			order = append(order, key)
		}
		a.t.WriteSites++
		a.writers[w.WriterFile] = true
		a.t.Sites = append(a.t.Sites, fmt.Sprintf("%s:%s:L%d(%s)", w.WriterFile, w.WriterFunc, w.Line, w.WriteOp))
	}
	out := make([]WildWriteTarget, 0, len(order))
	for _, k := range order {
		a := by[k]
		for f := range a.writers {
			a.t.WriterFiles = append(a.t.WriterFiles, f)
		}
		sort.Strings(a.t.WriterFiles)
		out = append(out, a.t)
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i].WriterFiles) != len(out[j].WriterFiles) {
			return len(out[i].WriterFiles) > len(out[j].WriterFiles)
		}
		if out[i].WriteSites != out[j].WriteSites {
			return out[i].WriteSites > out[j].WriteSites
		}
		return out[i].StateName < out[j].StateName
	})
	return out
}

func buildSCCPeel(scc []string, edges []FileEdge, locByFile map[string]int) []PeelCandidate {
	in := map[string]bool{}
	for _, f := range scc {
		in[f] = true
	}
	outE := map[string][]FileEdge{}
	inE := map[string][]FileEdge{}
	for _, e := range edges {
		if in[e.From] && in[e.To] && e.From != e.To {
			outE[e.From] = append(outE[e.From], e)
			inE[e.To] = append(inE[e.To], e)
		}
	}
	fmtEdge := func(e FileEdge) string {
		syms := e.Symbols
		if len(syms) > 4 {
			syms = append(append([]string(nil), syms[:4]...), "...")
		}
		return fmt.Sprintf("%s -> %s [%s]", e.From, e.To, strings.Join(syms, ","))
	}
	out := make([]PeelCandidate, 0, len(scc))
	for _, f := range scc {
		o, i := outE[f], inE[f]
		p := PeelCandidate{File: f, LOC: locByFile[f], SCCOutEdges: len(o), SCCInEdges: len(i)}
		chosen := o
		p.CutSide = "out"
		if len(i) < len(o) {
			chosen = i
			p.CutSide = "in"
		}
		p.CutCost = len(chosen)
		for _, e := range chosen {
			p.CutEdges = append(p.CutEdges, fmtEdge(e))
		}
		out = append(out, p)
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].CutCost != out[b].CutCost {
			return out[a].CutCost < out[b].CutCost
		}
		if out[a].LOC != out[b].LOC {
			return out[a].LOC < out[b].LOC
		}
		return out[a].File < out[b].File
	})
	return out
}
