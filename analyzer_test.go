package main

import (
	"os"
	"path/filepath"
	"testing"
)

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFileLevelDSM_StateWrites_And_DiffGate(t *testing.T) {
	baseDir := t.TempDir()
	// Flat `package main` repo with clean one-way dependency (b.go -> a.go) and local state write only
	writeFile(t, baseDir, "a.go", `package main
import "sync"
var globalMu sync.Mutex
var sharedCounter int
type Store struct { items map[string]int }
func (s *Store) Add(k string) {
	globalMu.Lock()
	defer globalMu.Unlock()
	sharedCounter++
	s.items[k] = 1
}
func HelperA() int { return sharedCounter }
`)
	writeFile(t, baseDir, "b.go", `package main
func CallerB() int {
	return HelperA()
}
`)

	baseRep, err := AnalyzeRepo(baseDir, 0)
	if err != nil {
		t.Fatal(err)
	}
	if baseRep.Summary.TotalFiles != 2 {
		t.Fatalf("want 2 files, got %d", baseRep.Summary.TotalFiles)
	}
	if baseRep.Summary.BidirectionalCycles != 0 {
		t.Fatalf("want 0 cycles in clean base, got %d", baseRep.Summary.BidirectionalCycles)
	}
	if baseRep.Summary.CrossFileStateWrites != 0 {
		t.Fatalf("want 0 cross-file writes in clean base, got %d", baseRep.Summary.CrossFileStateWrites)
	}

	// Clean diff passes gate
	cleanGate := EvaluateDiffGate(baseRep, baseRep, GateConfig{MaxNewFuncCC: 10, MaxExistingCCDelta: 5})
	if !cleanGate.Passed {
		t.Fatalf("clean diff should pass gate, got %+v", cleanGate)
	}

	// Now inject ALL 3 structural regressions in a mutated copy:
	// 1. Bidirectional cycle (a.go calls CallerB)
	// 2. Unauthorized cross-file wild state write (b.go mutates sharedCounter & Store.items)
	// 3. Cyclomatic complexity blowup (CC=12 > limit 10)
	badDir := t.TempDir()
	writeFile(t, badDir, "a.go", `package main
import "sync"
var globalMu sync.Mutex
var sharedCounter int
type Store struct { items map[string]int }
func (s *Store) Add(k string) {
	globalMu.Lock()
	defer globalMu.Unlock()
	sharedCounter++
	s.items[k] = 1
}
func HelperA() int { return CallerB() }
`)
	writeFile(t, badDir, "b.go", `package main
func CallerB() int {
	sharedCounter = 99
	return HelperA()
}
func (s *Store) WildWrite(k string) {
	delete(s.items, k)
}
func ComplexMonster(x int) int {
	if x == 1 || x == 2 || x == 3 || x == 4 || x == 5 || x == 6 || x == 7 || x == 8 || x == 9 || x == 10 {
		return 1
	}
	return 0
}
`)

	badRep, err := AnalyzeRepo(badDir, 0)
	if err != nil {
		t.Fatal(err)
	}
	gate := EvaluateDiffGate(baseRep, badRep, GateConfig{MaxNewFuncCC: 10, MaxExistingCCDelta: 5})
	if gate.Passed {
		t.Fatalf("expected gate FAIL on injected regressions, got PASS")
	}
	if gate.NewCycles != 1 {
		t.Fatalf("want 1 new bidirectional cycle, got %d (%+v)", gate.NewCycles, gate.Violations)
	}
	if gate.NewCrossWrites != 2 {
		t.Fatalf("want 2 new cross-file state writes (sharedCounter + Store.items), got %d (%+v)", gate.NewCrossWrites, gate.Violations)
	}
	if gate.ComplexityBlowups != 1 {
		t.Fatalf("want 1 complexity blowup, got %d (%+v)", gate.ComplexityBlowups, gate.Violations)
	}

	// Verify HTML report writes cleanly
	htmlPath := filepath.Join(t.TempDir(), "xray_report.html")
	if err := WriteHTMLReport(htmlPath, badRep); err != nil {
		t.Fatalf("WriteHTMLReport failed: %v", err)
	}
	info, err := os.Stat(htmlPath)
	if err != nil || info.Size() < 4000 {
		t.Fatalf("unexpected HTML output: err=%v size=%d", err, info.Size())
	}
}

func TestPolyglotRecursive_Python_And_TypeScript(t *testing.T) {
	dir := t.TempDir()
	// Multi-directory Python package with bidirectional cycle + cross-file global mutation
	_ = os.MkdirAll(filepath.Join(dir, "pkg", "sub"), 0o755)
	writeFile(t, filepath.Join(dir, "pkg"), "__init__.py", "")
	writeFile(t, filepath.Join(dir, "pkg"), "state.py", `CACHE = {}
from .sub.worker import run_job
def helper(x):
    if x > 0 and x < 10:
        return run_job(x)
    return 0
`)
	writeFile(t, filepath.Join(dir, "pkg", "sub"), "worker.py", `from ..state import CACHE, helper
def run_job(x):
    CACHE["k"] = x
    if x == 1 or x == 2:
        return helper(x - 1)
    return x
`)

	// Multi-directory TypeScript project with bidirectional cycle
	_ = os.MkdirAll(filepath.Join(dir, "web", "lib"), 0o755)
	writeFile(t, filepath.Join(dir, "web"), "app.ts", `import { util } from './lib/util';
export function main(a: number) {
  if (a > 1 && a < 5) { return util(a); }
  return 0;
}
`)
	writeFile(t, filepath.Join(dir, "web", "lib"), "util.ts", `import { main } from '../app';
export const util = (n: number) => {
  if (n === 0 || n === 1) { return main(n); }
  return n + 1;
};
`)

	rep, err := AnalyzeRepo(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Summary.Languages["python"] != 3 || rep.Summary.Languages["ts"] != 2 {
		t.Fatalf("unexpected language counts: %+v", rep.Summary.Languages)
	}
	if rep.Summary.BidirectionalCycles != 2 {
		t.Fatalf("expected 2 bidirectional cycles (1 py + 1 ts), got %d (%+v)", rep.Summary.BidirectionalCycles, rep.BidirectionalPairs)
	}
	if rep.Summary.CrossFileStateWrites < 1 {
		t.Fatalf("expected >=1 cross-file Python state write on CACHE, got %d", rep.Summary.CrossFileStateWrites)
	}
}

func TestZeroChurnFloor_RatchetGate_And_SCCPeel(t *testing.T) {
	baseDir := t.TempDir()
	// 2-file cycle (a <-> b) + 1 outside file (c -> a) + a hot function (CC=26) + a cross-file mutex lock
	writeFile(t, baseDir, "a.go", `package main
import "sync"
var mu sync.Mutex
var shared int
func HotA(x int) int {
	if x==1||x==2||x==3||x==4||x==5||x==6||x==7||x==8||x==9||x==10||x==11||x==12||x==13||x==14||x==15||x==16||x==17||x==18||x==19||x==20||x==21||x==22||x==23||x==24||x==25 {
		return CallB()
	}
	return shared
}
`)
	writeFile(t, baseDir, "b.go", `package main
func CallB() int {
	mu.Lock()
	defer mu.Unlock()
	return HotA(0)
}
`)
	writeFile(t, baseDir, "c.go", `package main
func OuterC() int { return HotA(1) }
`)

	baseRep, err := AnalyzeRepo(baseDir, 0)
	if err != nil {
		t.Fatal(err)
	}
	// 1. Zero-churn trap fixed: with gitLimit=0 (Commits=0), StaticDebt and RotScore must be > 0 (not 0!)
	for _, fm := range baseRep.Files {
		if fm.File == "a.go" {
			if fm.StaticDebt <= 0 || fm.RotScore <= 0 {
				t.Fatalf("zero-churn file a.go must keep non-zero floor, got static=%v rot=%v", fm.StaticDebt, fm.RotScore)
			}
			if fm.LiveHeat != 0 {
				t.Fatalf("expected LiveHeat=0 when gitLimit=0, got %v", fm.LiveHeat)
			}
		}
	}
	// 2. Cross-file mutex lock must NOT inflate CrossFileStateWrites
	if baseRep.Summary.CrossFileStateWrites != 0 || baseRep.Summary.CrossFileLockAcquires != 1 {
		t.Fatalf("expected 0 real cross-file writes and 1 cross-file lock acquire, got writes=%d locks=%d",
			baseRep.Summary.CrossFileStateWrites, baseRep.Summary.CrossFileLockAcquires)
	}
	// 3. SCCPeel should list a.go and b.go with CutCost=1
	if len(baseRep.SCCPeel) != 2 || baseRep.SCCPeel[0].CutCost != 1 {
		t.Fatalf("expected 2 peel candidates with CutCost=1, got %+v", baseRep.SCCPeel)
	}

	// 4. Mutate: HotA grows +1 CC (26 -> 27) AND c.go gets sucked into the SCC (a calls OuterC)
	badDir := t.TempDir()
	writeFile(t, badDir, "a.go", `package main
import "sync"
var mu sync.Mutex
var shared int
func HotA(x int) int {
	if x==1||x==2||x==3||x==4||x==5||x==6||x==7||x==8||x==9||x==10||x==11||x==12||x==13||x==14||x==15||x==16||x==17||x==18||x==19||x==20||x==21||x==22||x==23||x==24||x==25||x==26 {
		return CallB() + OuterC()
	}
	return shared
}
`)
	writeFile(t, badDir, "b.go", `package main
func CallB() int {
	mu.Lock()
	defer mu.Unlock()
	return HotA(0)
}
`)
	writeFile(t, badDir, "c.go", `package main
func OuterC() int { return HotA(1) }
`)
	badRep, err := AnalyzeRepo(badDir, 0)
	if err != nil {
		t.Fatal(err)
	}
	gate := EvaluateDiffGate(baseRep, badRep, GateConfig{Ratchet: true, HotCC: 25, HotCCDelta: 0})
	if gate.Passed {
		t.Fatalf("expected ratchet FAIL, got PASS")
	}
	rules := map[string]bool{}
	for _, v := range gate.Violations {
		rules[v.Rule] = true
	}
	for _, want := range []string{"HOT_FUNC_CC_GROWTH", "NEW_FILE_JOINS_SCC", "RATCHET_REGRESSION"} {
		if !rules[want] {
			t.Fatalf("missing expected ratchet rule %s in violations: %+v", want, gate.Violations)
		}
	}
}

func TestExcludeFlag_And_PkgSingletonFieldMapWrite(t *testing.T) {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "dist-snapshot", "chunks"), 0o755)
	_ = os.MkdirAll(filepath.Join(dir, "audit_2026"), 0o755)
	writeFile(t, filepath.Join(dir, "dist-snapshot", "chunks"), "bundle.js", "function et(x){if(x==1||x==2){return 1}return 0}")
	writeFile(t, filepath.Join(dir, "audit_2026"), "scratch.py", "def main(x):\n    return x\n")
	writeFile(t, dir, "owner.go", `package main
type Engine struct {
	count int
	items map[string]int
}
var globalEngine = &Engine{items: map[string]int{}}
`)
	writeFile(t, dir, "mutator.go", `package main
func Mutate() {
	globalEngine.count = 1
	globalEngine.items["k"] = 2
}
`)

	rep, err := AnalyzeRepoWithExcludes(dir, 0, []string{"audit_*"})
	if err != nil {
		t.Fatal(err)
	}
	// dist-snapshot excluded by built-in skipDirs; audit_2026 excluded by --exclude audit_*
	if rep.Summary.TotalFiles != 2 {
		t.Fatalf("expected 2 files after built-in + --exclude filtering, got %d (%+v)", rep.Summary.TotalFiles, rep.Files)
	}
	// Both globalEngine.count = 1 AND globalEngine.items["k"] = 2 must count as cross-file state writes!
	if rep.Summary.CrossFileStateWrites != 2 {
		t.Fatalf("expected 2 cross-file writes on pkgSingleton fields/maps, got %d (%+v)", rep.Summary.CrossFileStateWrites, rep.StateWrites)
	}
}
