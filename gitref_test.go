package main

import (
	"os"
	"os/exec"
	"testing"
)

// TestDiffGateGitRefNoDeadlock is a regression test for a real Windows pipe
// deadlock: the tar reader stops at the end-of-archive marker while `git
// archive` keeps writing trailing padding; if those trailing bytes fill the OS
// pipe buffer, git blocks on write forever and cmd.Wait() never returns.
// The fix drains the pipe tail before waiting. This test exercises the exact
// streaming path against a real temporary git repository.
func TestDiffGateGitRefNoDeadlock(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	run("init", "-q", "-b", "main")
	writeFile(t, dir, "a.go", `package main

func HelperA() int { return 1 }
`)
	writeFile(t, dir, "b.go", `package main

func CallerB() int { return HelperA() }
`)
	// Pad the repo enough that the archive exceeds one pipe buffer chunk; the
	// trailing tar padding deadlock is size-independent, but a larger archive
	// makes the regression test exercise real backpressure as well.
	for i := 0; i < 40; i++ {
		body := "package main\n\n// Padding file to bulk up the archive stream for pipe backpressure coverage.\nfunc Pad" +
			string(rune('A'+i%26)) + string(rune('A'+(i/26)%26)) + "() int {\n\tx := 0\n\tfor j := 0; j < 200; j++ {\n\t\tx += j\n\t}\n\treturn x\n}\n"
		name := "pad" + string(rune('a'+i%26)) + string(rune('a'+(i/26)%26)) + ".go"
		writeFile(t, dir, name, body)
	}
	run("add", "-A")
	run("commit", "-q", "-m", "init")

	rep, err := loadReportFromRefOrJSON(dir, "HEAD", 0, nil)
	if err != nil {
		t.Fatalf("loadReportFromRefOrJSON failed: %v", err)
	}
	if rep.Summary.TotalFiles < 3 {
		t.Fatalf("expected >= 3 files from git archive stream, got %d", rep.Summary.TotalFiles)
	}

	// Same-tree diff must pass in strict and ratchet modes.
	headRep, err := AnalyzeRepo(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	gate := EvaluateDiffGate(rep, headRep, GateConfig{Ratchet: true, HotCC: 25})
	if !gate.Passed {
		t.Fatalf("same-tree ratchet gate must pass, got %+v", gate.Violations)
	}
}
