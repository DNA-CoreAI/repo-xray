package main

import (
	"fmt"
	"path"
	"sort"
)

type GateConfig struct {
	MaxNewFuncCC       int
	MaxExistingCCDelta int
	AllowCrossWrites   map[string]bool // optional allowlist: "stateName|writerFile"

	// Ratchet mode: aggregate structural water-line may only go DOWN.
	Ratchet    bool
	HotCC      int // functions above this CC are "hot" (default 25)
	HotCCDelta int // max CC net increase allowed on a hot function (default 0)

	// RefactorMode: replaces per-pair / per-key rules (which punish legitimate file splits & function moves)
	// with aggregate ratchets: no metric may regress AND at least one must strictly improve.
	RefactorMode bool
}

type GateViolation struct {
	Rule    string `json:"rule"`
	Target  string `json:"target"`
	Details string `json:"details"`
}

type RatchetMetric struct {
	Name   string `json:"name"`
	Base   int    `json:"base"`
	Head   int    `json:"head"`
	Status string `json:"status"` // improved | same | regressed
}

type GateResult struct {
	Passed            bool            `json:"passed"`
	Mode              string          `json:"mode"`
	BaseHead          string          `json:"base_head"`
	TargetHead        string          `json:"target_head"`
	ViolationCount    int             `json:"violation_count"`
	NewCycles         int             `json:"new_cycles"`
	NewCrossWrites    int             `json:"new_cross_writes"`
	ComplexityBlowups int             `json:"complexity_blowups"`
	RatchetMetrics    []RatchetMetric `json:"ratchet_metrics,omitempty"`
	Improved          bool            `json:"improved"`
	Violations        []GateViolation `json:"violations"`
}

func largestSCCSet(rep *XrayReport) map[string]bool {
	out := map[string]bool{}
	best := -1
	for i, c := range rep.TarjanSCCs {
		if best < 0 || len(c) > len(rep.TarjanSCCs[best]) {
			best = i
		}
	}
	if best >= 0 {
		for _, f := range rep.TarjanSCCs[best] {
			out[f] = true
		}
	}
	return out
}

func realCrossWriteCount(rep *XrayReport) int {
	n := 0
	for _, w := range rep.StateWrites {
		if w.CrossFile && w.StateKind != "mutex_lock" {
			n++
		}
	}
	return n
}

func maxCC(rep *XrayReport) int {
	m := 0
	for _, f := range rep.Functions {
		if f.Complexity > m {
			m = f.Complexity
		}
	}
	return m
}

func hotExcess(rep *XrayReport, hot int) int {
	s := 0
	for _, f := range rep.Functions {
		if f.Complexity > hot {
			s += f.Complexity - hot
		}
	}
	return s
}

func funcKey(fm FuncMetric) string { return fmt.Sprintf("%s|%s|%s", fm.File, fm.Receiver, fm.Name) }

// moveKey identifies a function independent of which file in the same directory it lives in,
// so moving a function between sibling files (exactly what de-tangling needs) is not "a new function".
func moveKey(fm FuncMetric) string {
	return fmt.Sprintf("%s|%s|%s", path.Dir(fm.File), fm.Receiver, fm.Name)
}

func EvaluateDiffGate(base, head *XrayReport, cfg GateConfig) GateResult {
	if cfg.MaxNewFuncCC <= 0 {
		cfg.MaxNewFuncCC = 35
	}
	if cfg.MaxExistingCCDelta <= 0 {
		cfg.MaxExistingCCDelta = 8
	}
	if cfg.HotCC <= 0 {
		cfg.HotCC = 25
	}
	if cfg.HotCCDelta < 0 {
		cfg.HotCCDelta = 0
	}

	mode := "strict"
	if cfg.RefactorMode {
		mode = "refactor"
	} else if cfg.Ratchet {
		mode = "ratchet"
	}
	res := GateResult{Passed: true, Mode: mode, BaseHead: base.GitHead, TargetHead: head.GitHead}

	// --- Function baselines (exact key + move-aware fallback when unique) ---
	baseCC := map[string]int{}
	baseMove := map[string][]int{}
	for _, fm := range base.Functions {
		k := funcKey(fm)
		if fm.Complexity > baseCC[k] {
			baseCC[k] = fm.Complexity
		}
		mk := moveKey(fm)
		baseMove[mk] = append(baseMove[mk], fm.Complexity)
	}
	lookupOld := func(fm FuncMetric) (int, bool) {
		if v, ok := baseCC[funcKey(fm)]; ok {
			return v, true
		}
		if lst := baseMove[moveKey(fm)]; len(lst) == 1 {
			return lst[0], true
		}
		return 0, false
	}

	if !cfg.RefactorMode {
		// 1. NEW bidirectional file-coupling cycles
		baseBi := map[[2]string]bool{}
		for _, p := range base.BidirectionalPairs {
			baseBi[p] = true
		}
		for _, p := range head.BidirectionalPairs {
			if !baseBi[p] {
				res.NewCycles++
				res.Violations = append(res.Violations, GateViolation{
					Rule:    "NEW_BIDIRECTIONAL_CYCLE",
					Target:  fmt.Sprintf("%s <-> %s", p[0], p[1]),
					Details: "Introduced new bidirectional file-level symbol dependency cycle",
				})
			}
		}

		// 2. NEW unauthorized cross-file mutable state writes (mutex locks excluded; writer moves tolerated)
		baseCross := map[string]bool{}
		baseCrossByFunc := map[string]bool{}
		for _, w := range base.StateWrites {
			if w.CrossFile && w.StateKind != "mutex_lock" {
				baseCross[w.StateName+"|"+w.WriterFile] = true
				baseCrossByFunc[w.StateName+"|"+w.WriterFunc] = true
			}
		}
		seenNewCross := map[string]bool{}
		for _, w := range head.StateWrites {
			if !w.CrossFile || w.StateKind == "mutex_lock" {
				continue
			}
			key := w.StateName + "|" + w.WriterFile
			if baseCross[key] || baseCrossByFunc[w.StateName+"|"+w.WriterFunc] || seenNewCross[key] ||
				(cfg.AllowCrossWrites != nil && cfg.AllowCrossWrites[key]) {
				continue
			}
			seenNewCross[key] = true
			res.NewCrossWrites++
			res.Violations = append(res.Violations, GateViolation{
				Rule:    "NEW_CROSS_FILE_STATE_WRITE",
				Target:  fmt.Sprintf("%s written by %s (%s:%d)", w.StateName, w.WriterFile, w.WriterFunc, w.Line),
				Details: fmt.Sprintf("Unauthorized cross-file mutation (%s) of state owned by %s", w.WriteOp, w.OwnerFile),
			})
		}
	}

	// 3. Cyclomatic complexity (applies in every mode; move-aware)
	for _, fm := range head.Functions {
		oldCC, existed := lookupOld(fm)
		if !existed {
			if fm.Complexity > cfg.MaxNewFuncCC {
				res.ComplexityBlowups++
				res.Violations = append(res.Violations, GateViolation{
					Rule:    "COMPLEXITY_BLOWUP",
					Target:  fmt.Sprintf("%s:%s (L%d)", fm.File, fm.Name, fm.Line),
					Details: fmt.Sprintf("New function cyclomatic complexity %d exceeds gate limit %d", fm.Complexity, cfg.MaxNewFuncCC),
				})
			}
			continue
		}
		delta := fm.Complexity - oldCC
		if delta > cfg.MaxExistingCCDelta && fm.Complexity > 20 {
			res.ComplexityBlowups++
			res.Violations = append(res.Violations, GateViolation{
				Rule:    "COMPLEXITY_BLOWUP",
				Target:  fmt.Sprintf("%s:%s (L%d)", fm.File, fm.Name, fm.Line),
				Details: fmt.Sprintf("Function complexity spiked %d -> %d (+%d > +%d limit)", oldCC, fm.Complexity, delta, cfg.MaxExistingCCDelta),
			})
		} else if (cfg.Ratchet || cfg.RefactorMode) && oldCC > cfg.HotCC && delta > cfg.HotCCDelta {
			res.ComplexityBlowups++
			res.Violations = append(res.Violations, GateViolation{
				Rule:    "HOT_FUNC_CC_GROWTH",
				Target:  fmt.Sprintf("%s:%s (L%d)", fm.File, fm.Name, fm.Line),
				Details: fmt.Sprintf("Hot function (base CC %d > %d) grew %d -> %d (+%d > +%d); extract a helper instead", oldCC, cfg.HotCC, oldCC, fm.Complexity, delta, cfg.HotCCDelta),
			})
		}
	}

	// 3.5 DNA-IR resource-budget inflation (applies in every mode): a `.dna` module's
	// `@budget(mem = ..., steps = ...)` is a compile-time contract, so an existing
	// module's memory or step budget may never silently grow. Brand-new modules are
	// additive by nature and are not flagged here; shrinking a budget is an improvement.
	baseBudget := map[string][2]int64{}
	for _, f := range base.Files {
		baseBudget[f.File] = [2]int64{f.BudgetMemBytes, f.BudgetSteps}
	}
	for _, f := range head.Files {
		if f.BudgetMemBytes == 0 && f.BudgetSteps == 0 {
			continue
		}
		old, existed := baseBudget[f.File]
		if !existed || (old[0] == 0 && old[1] == 0) {
			continue
		}
		if f.BudgetMemBytes > old[0] || f.BudgetSteps > old[1] {
			res.Violations = append(res.Violations, GateViolation{
				Rule:   "DNA_BUDGET_INFLATION",
				Target: f.File,
				Details: fmt.Sprintf("@budget grew mem %d -> %d bytes, steps %d -> %d; resource budgets are contracts and may only shrink (update the baseline deliberately if intentional)",
					old[0], f.BudgetMemBytes, old[1], f.BudgetSteps),
			})
		}
	}

	// 4. Aggregate ratchets (water-line may only go down)
	if cfg.Ratchet || cfg.RefactorMode {
		baseSCC := largestSCCSet(base)
		headSCC := largestSCCSet(head)
		// DNA budget water-line is summed over modules present in BOTH baseline and
		// head so that legitimately added new modules do not count as a regression
		// (per-module inflation is already flagged in every mode by rule 3.5).
		dnaBudgetSums := func(rep *XrayReport) (int64, int64) {
			other := map[string]bool{}
			var otherRep *XrayReport
			if rep == base {
				otherRep = head
			} else {
				otherRep = base
			}
			for _, f := range otherRep.Files {
				other[f.File] = true
			}
			mem, steps := int64(0), int64(0)
			for _, f := range rep.Files {
				if !other[f.File] {
					continue
				}
				mem += f.BudgetMemBytes
				steps += f.BudgetSteps
			}
			return mem, steps
		}
		baseDnaMem, baseDnaSteps := dnaBudgetSums(base)
		headDnaMem, headDnaSteps := dnaBudgetSums(head)
		metrics := []RatchetMetric{
			{Name: "largest_scc_size", Base: len(baseSCC), Head: len(headSCC)},
			{Name: "bidirectional_cycles", Base: len(base.BidirectionalPairs), Head: len(head.BidirectionalPairs)},
			{Name: "cross_file_state_writes", Base: realCrossWriteCount(base), Head: realCrossWriteCount(head)},
			{Name: "max_complexity", Base: maxCC(base), Head: maxCC(head)},
			{Name: fmt.Sprintf("hot_cc_excess_over_%d", cfg.HotCC), Base: hotExcess(base, cfg.HotCC), Head: hotExcess(head, cfg.HotCC)},
		}
		if baseDnaMem > 0 || headDnaMem > 0 || baseDnaSteps > 0 || headDnaSteps > 0 {
			metrics = append(metrics,
				RatchetMetric{Name: "dna_budget_mem_bytes", Base: int(baseDnaMem), Head: int(headDnaMem)},
				RatchetMetric{Name: "dna_budget_steps", Base: int(baseDnaSteps), Head: int(headDnaSteps)},
			)
		}
		anyImproved := false
		for i := range metrics {
			m := &metrics[i]
			switch {
			case m.Head < m.Base:
				m.Status = "improved"
				anyImproved = true
			case m.Head == m.Base:
				m.Status = "same"
			default:
				m.Status = "regressed"
				res.Violations = append(res.Violations, GateViolation{
					Rule:    "RATCHET_REGRESSION",
					Target:  m.Name,
					Details: fmt.Sprintf("Water-line rose %d -> %d (ratchet only allows <=)", m.Base, m.Head),
				})
			}
		}
		res.RatchetMetrics = metrics
		res.Improved = anyImproved

		// New files (or previously-outside files) must never be sucked into the giant SCC.
		overlap := 0
		for f := range headSCC {
			if baseSCC[f] {
				overlap++
			}
		}
		if overlap > 0 && !cfg.RefactorMode {
			var joined []string
			for f := range headSCC {
				if !baseSCC[f] {
					joined = append(joined, f)
				}
			}
			sort.Strings(joined)
			for _, f := range joined {
				res.Violations = append(res.Violations, GateViolation{
					Rule:    "NEW_FILE_JOINS_SCC",
					Target:  f,
					Details: fmt.Sprintf("File was absorbed into the largest SCC (%d files); keep new code acyclic", len(headSCC)),
				})
			}
		}
		if cfg.RefactorMode && !anyImproved {
			res.Violations = append(res.Violations, GateViolation{
				Rule:    "REFACTOR_NO_IMPROVEMENT",
				Target:  "aggregate",
				Details: "Refactor mode requires at least one ratchet metric to strictly improve",
			})
		}
	}

	sort.SliceStable(res.Violations, func(i, j int) bool {
		if res.Violations[i].Rule != res.Violations[j].Rule {
			return res.Violations[i].Rule < res.Violations[j].Rule
		}
		return res.Violations[i].Target < res.Violations[j].Target
	})
	res.ViolationCount = len(res.Violations)
	res.Passed = res.ViolationCount == 0
	return res
}
