package main

import (
	"testing"
)

const dnaLedgerModule = `@module ledger_sum;
@budget(mem = 1MB, steps = 1024);

@data LedgerBatch {
    amounts: vec<i64, 256>;
    count:   i32;
}

@exact sum_batch(b: LedgerBatch) -> exact<64> {
    assert 256 == 256;
    return sum(b.amounts);
}

@export c_abi sum_batch(b: LedgerBatch) -> i64;
`

// TestDnaModuleParsing_And_CrossLanguageEdges verifies that a .dna module node is
// extracted with its budget, that @exact/@solve bodies become function metrics,
// and that Go/Python consumers referencing the exported c_abi symbol gain
// cross-language dependency edges onto the .dna module.
func TestDnaModuleParsing_And_CrossLanguageEdges(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "ledger_sum.dna", dnaLedgerModule)
	writeFile(t, dir, "consumer.go", `package main

import "syscall"

// FFI consumer of the DNA-IR exported contract: the c_abi symbol appears
// as a standalone string literal, exactly like real purego/syscall FFI glue.
var (
	modLedger = syscall.NewLazyDLL("ledger_sum.dll")
	procSum   = modLedger.NewProc("sum_batch")
)

func RunBatch() int {
	r, _, _ := procSum.Call(0)
	return int(r)
}
`)
	writeFile(t, dir, "consumer.py", `import ctypes

lib = ctypes.CDLL("./ledger_sum.dll")
lib.sum_batch.restype = ctypes.c_int64

def run(batch):
    return lib.sum_batch(batch)
`)
	writeFile(t, dir, "unrelated.go", `package main

func Boring() int { return 1 }
`)

	rep, err := AnalyzeRepo(dir, 0)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Language classification + module node extraction
	if rep.Summary.Languages["dna"] != 1 {
		t.Fatalf("expected 1 dna file, got languages %+v", rep.Summary.Languages)
	}
	if rep.Summary.DnaModules != 1 {
		t.Fatalf("expected DnaModules=1, got %d", rep.Summary.DnaModules)
	}

	// 2. Budget metadata recorded into module metrics (1MB = 1048576 bytes)
	var dnaM *FileMetric
	for i := range rep.Files {
		if rep.Files[i].File == "ledger_sum.dna" {
			dnaM = &rep.Files[i]
		}
	}
	if dnaM == nil {
		t.Fatalf("ledger_sum.dna missing from file metrics")
	}
	if dnaM.Package != "ledger_sum" {
		t.Fatalf("expected module name ledger_sum, got %q", dnaM.Package)
	}
	if dnaM.BudgetMemBytes != 1048576 || dnaM.BudgetSteps != 1024 {
		t.Fatalf("unexpected budget: mem=%d steps=%d", dnaM.BudgetMemBytes, dnaM.BudgetSteps)
	}
	if rep.Summary.DnaBudgetMemBytesTotal != 1048576 || rep.Summary.DnaBudgetStepsTotal != 1024 {
		t.Fatalf("unexpected summary budget totals: %+v", rep.Summary)
	}

	// 3. @exact function extracted with complexity > 1 (assert 256 == 256 adds one comparison)
	foundFn := false
	for _, fm := range rep.Functions {
		if fm.File == "ledger_sum.dna" && fm.Name == "sum_batch" {
			foundFn = true
			if fm.Complexity < 2 {
				t.Fatalf("expected sum_batch CC >= 2 (one == comparison), got %d", fm.Complexity)
			}
		}
	}
	if !foundFn {
		t.Fatalf("@exact sum_batch not extracted as function metric: %+v", rep.Functions)
	}

	// 4. Cross-language edges: consumer.go and consumer.py both reference c_abi:sum_batch
	edgeSyms := map[string]bool{}
	for _, e := range rep.Edges {
		if e.To == "ledger_sum.dna" {
			for _, s := range e.Symbols {
				edgeSyms[e.From+"|"+s] = true
			}
		}
	}
	if !edgeSyms["consumer.go|c_abi:sum_batch"] {
		t.Fatalf("expected consumer.go -> ledger_sum.dna edge with c_abi:sum_batch, edges: %+v", rep.Edges)
	}
	if !edgeSyms["consumer.py|c_abi:sum_batch"] {
		t.Fatalf("expected consumer.py -> ledger_sum.dna edge with c_abi:sum_batch, edges: %+v", rep.Edges)
	}
	// unrelated.go must NOT gain an edge (no reference to the exported symbol)
	for _, e := range rep.Edges {
		if e.From == "unrelated.go" && e.To == "ledger_sum.dna" {
			t.Fatalf("unrelated.go must not depend on ledger_sum.dna")
		}
	}
}

// TestDnaBudgetInflationGate verifies that growing an existing module's
// @budget(mem/steps) is rejected in every gate mode, while stable or shrinking
// budgets pass. Also checks the ratchet water-line metrics expose dna budgets.
func TestDnaBudgetInflationGate(t *testing.T) {
	baseDir := t.TempDir()
	writeFile(t, baseDir, "ledger_sum.dna", dnaLedgerModule)
	baseRep, err := AnalyzeRepo(baseDir, 0)
	if err != nil {
		t.Fatal(err)
	}

	// Clean diff passes in strict mode
	clean := EvaluateDiffGate(baseRep, baseRep, GateConfig{})
	if !clean.Passed {
		t.Fatalf("clean diff must pass, got %+v", clean.Violations)
	}

	// Inflated budget (mem 1MB -> 8MB) must fail with DNA_BUDGET_INFLATION in strict mode
	inflatedDir := t.TempDir()
	inflated := `@module ledger_sum;
@budget(mem = 8MB, steps = 1024);

@data LedgerBatch {
    amounts: vec<i64, 256>;
    count:   i32;
}

@exact sum_batch(b: LedgerBatch) -> exact<64> {
    assert 256 == 256;
    return sum(b.amounts);
}

@export c_abi sum_batch(b: LedgerBatch) -> i64;
`
	writeFile(t, inflatedDir, "ledger_sum.dna", inflated)
	badRep, err := AnalyzeRepo(inflatedDir, 0)
	if err != nil {
		t.Fatal(err)
	}
	gate := EvaluateDiffGate(baseRep, badRep, GateConfig{})
	if gate.Passed {
		t.Fatalf("budget inflation must fail strict gate")
	}
	foundRule := false
	for _, v := range gate.Violations {
		if v.Rule == "DNA_BUDGET_INFLATION" {
			foundRule = true
		}
	}
	if !foundRule {
		t.Fatalf("expected DNA_BUDGET_INFLATION violation, got %+v", gate.Violations)
	}

	// Ratchet mode exposes dna_budget water-line metrics and also fails
	ratchetGate := EvaluateDiffGate(baseRep, badRep, GateConfig{Ratchet: true, HotCC: 25})
	if ratchetGate.Passed {
		t.Fatalf("budget inflation must fail ratchet gate")
	}
	foundMetric := false
	for _, m := range ratchetGate.RatchetMetrics {
		if m.Name == "dna_budget_mem_bytes" {
			foundMetric = true
			if m.Base != 1048576 || m.Head != 8388608 {
				t.Fatalf("unexpected dna_budget_mem_bytes metric %+v", m)
			}
			if m.Status != "regressed" {
				t.Fatalf("expected regressed status, got %+v", m)
			}
		}
	}
	if !foundMetric {
		t.Fatalf("expected dna_budget_mem_bytes ratchet metric, got %+v", ratchetGate.RatchetMetrics)
	}

	// Shrinking the budget is an improvement and must pass strict mode
	shrunkDir := t.TempDir()
	shrunk := `@module ledger_sum;
@budget(mem = 512KB, steps = 512);

@data LedgerBatch {
    amounts: vec<i64, 256>;
    count:   i32;
}

@exact sum_batch(b: LedgerBatch) -> exact<64> {
    assert 256 == 256;
    return sum(b.amounts);
}

@export c_abi sum_batch(b: LedgerBatch) -> i64;
`
	writeFile(t, shrunkDir, "ledger_sum.dna", shrunk)
	goodRep, err := AnalyzeRepo(shrunkDir, 0)
	if err != nil {
		t.Fatal(err)
	}
	shrunkGate := EvaluateDiffGate(baseRep, goodRep, GateConfig{})
	if !shrunkGate.Passed {
		t.Fatalf("shrinking budget must pass, got %+v", shrunkGate.Violations)
	}
}

// TestDnaSolveComplexity verifies @solve extraction with for/implies/comparison counting.
func TestDnaSolveComplexity(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "board12.dna", `@module board12;
@budget(mem = 4MB, steps = 200000);

@data Board12 {
    clues:   grid<u8, 12, 12>;
    blocked: grid<bool, 12, 12>;
}

@solve solve_board(b: Board12) {
    var cell: grid<u8, 12, 12> domain 0..4;

    for r in 0..12 {
        for c in 0..12 {
            implies(b.blocked[r, c] == true, cell[r, c] == 0);
            implies(b.clues[r, c] <= 4, cell[r, c] == b.clues[r, c]);
        }
    }
}

@export c_abi solve_board(b: Board12) -> i32;
`)
	rep, err := AnalyzeRepo(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	var cc int
	found := false
	for _, fm := range rep.Functions {
		if fm.Name == "solve_board" {
			found = true
			cc = fm.Complexity
		}
	}
	if !found {
		t.Fatalf("@solve solve_board not extracted")
	}
	// Documented heuristic: 1 + 2x`for` + 2x`implies` + comparisons (==x2 + ==x1 + <=x1 = 4) = 9.
	// The exact number matters less than monotonicity: constraint-dense bodies must
	// score strictly higher than trivial ones. Pin the current formula so changes are deliberate.
	if cc != 9 {
		t.Fatalf("expected solve_board CC=9 by documented heuristic, got %d", cc)
	}
	// mem budget: 4MB
	for _, fm := range rep.Files {
		if fm.File == "board12.dna" && fm.BudgetMemBytes != 4*1024*1024 {
			t.Fatalf("expected 4MB budget, got %d", fm.BudgetMemBytes)
		}
	}
}
