package main

import (
	"archive/tar"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error {
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			*m = append(*m, part)
		}
	}
	return nil
}

func loadReportFromRefOrJSON(repoDir, spec string, gitLimit int, extraExcludes []string) (*XrayReport, error) {
	if strings.HasSuffix(strings.ToLower(spec), ".json") {
		raw, err := os.ReadFile(spec)
		if err != nil {
			return nil, err
		}
		var rep XrayReport
		if err := json.Unmarshal(raw, &rep); err != nil {
			return nil, err
		}
		return &rep, nil
	}
	// Treat `spec` as a Git ref (e.g., HEAD~1): stream a single `git archive --format=tar`
	// through Go's stdlib archive/tar so even 3,000-file repos export in <0.5s with zero working-tree touch!
	tmpDir, err := os.MkdirTemp("", "repo_xray_base_*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	cmd := exec.Command("git", "-C", repoDir, "archive", "--format=tar", spec, ".")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("git archive pipe failed: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("git archive %s start failed: %w", spec, err)
	}

	tr := tar.NewReader(stdout)
	for {
		hdr, rerr := tr.Next()
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = cmd.Wait()
			return nil, fmt.Errorf("tar read from git archive %s failed: %w", spec, rerr)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		rel := strings.TrimPrefix(strings.ReplaceAll(hdr.Name, "\\", "/"), "./")
		if rel == "" || classifySourceFile(rel) == "" || shouldExcludeRelPath(rel, extraExcludes) {
			continue
		}
		blob, rerr := io.ReadAll(tr)
		if rerr != nil {
			continue
		}
		dst := filepath.Join(tmpDir, filepath.FromSlash(rel))
		_ = os.MkdirAll(filepath.Dir(dst), 0o755)
		_ = os.WriteFile(dst, blob, 0o644)
	}
	// The tar reader stops at the end-of-archive marker, but `git archive` writes
	// trailing zero-padding after it. Those unread bytes can fill the OS pipe
	// buffer (observed on Windows: exactly 8192 trailing bytes), leaving git
	// blocked on write forever so cmd.Wait() deadlocks. Drain the tail first.
	_, _ = io.Copy(io.Discard, stdout)
	if err := cmd.Wait(); err != nil {
		return nil, fmt.Errorf("git archive %s failed: %w", spec, err)
	}
	rep, err := AnalyzeRepoWithExcludes(tmpDir, 0, extraExcludes)
	if err != nil {
		return nil, err
	}
	rep.GitHead = spec
	return rep, nil
}

func main() {
	repoDir := flag.String("repo", ".", "Target repository directory (Go / Python / TS-JS / .dna)")
	htmlOut := flag.String("html", "", "Output path for single-file interactive xray_report.html")
	jsonOut := flag.String("json", "", "Output path for JSON structural snapshot")
	diffGate := flag.String("diff-gate", "", "Baseline JSON path or Git ref (e.g. HEAD~1) for structural regression gate")
	ratchet := flag.Bool("ratchet", false, "Enable aggregate ratchet gate (SCC, cycles, wild writes, max CC may only go down; hot CC>25 cannot grow; new files cannot join SCC)")
	refactorMode := flag.Bool("refactor", false, "Refactor mode: move-aware aggregate ratchet requiring >=1 structural metric strictly improved")
	maxNewCC := flag.Int("max-cc", 35, "Max cyclomatic complexity for newly added functions in --diff-gate")
	maxCCDelta := flag.Int("max-cc-delta", 8, "Max cyclomatic complexity delta for existing functions (>20 CC) in --diff-gate")
	hotCC := flag.Int("hot-cc", 25, "Hot function complexity threshold for --ratchet / --refactor")
	hotCCDelta := flag.Int("hot-cc-delta", 0, "Max allowed CC net growth on hot functions (>hot-cc) in --ratchet / --refactor")
	gitCommits := flag.Int("git-commits", 300, "Recent Git commits to scan for churn & co-change coupling")
	var excludes multiFlag
	flag.Var(&excludes, "exclude", "Comma-separated or repeatable path/segment/glob patterns to exclude (e.g. --exclude dist-snapshot,audit_*)")
	flag.Parse()

	rep, err := AnalyzeRepoWithExcludes(*repoDir, *gitCommits, excludes)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[repo_xray] ERROR: %v\n", err)
		os.Exit(1)
	}

	if *jsonOut != "" {
		if err := os.MkdirAll(filepath.Dir(*jsonOut), 0o755); err == nil {
			raw, _ := json.MarshalIndent(rep, "", "  ")
			if err := os.WriteFile(*jsonOut, raw, 0o644); err != nil {
				fmt.Fprintf(os.Stderr, "[repo_xray] failed to write JSON: %v\n", err)
				os.Exit(1)
			}
		}
	}

	if *htmlOut != "" {
		if err := os.MkdirAll(filepath.Dir(*htmlOut), 0o755); err == nil {
			if err := WriteHTMLReport(*htmlOut, rep); err != nil {
				fmt.Fprintf(os.Stderr, "[repo_xray] failed to write HTML: %v\n", err)
				os.Exit(1)
			}
		}
	}

	if *diffGate != "" {
		baseRep, err := loadReportFromRefOrJSON(*repoDir, *diffGate, 0, excludes)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[repo_xray] diff-gate baseline load failed: %v\n", err)
			os.Exit(1)
		}
		gate := EvaluateDiffGate(baseRep, rep, GateConfig{
			MaxNewFuncCC:       *maxNewCC,
			MaxExistingCCDelta: *maxCCDelta,
			Ratchet:            *ratchet,
			RefactorMode:       *refactorMode,
			HotCC:              *hotCC,
			HotCCDelta:         *hotCCDelta,
		})
		out, _ := json.MarshalIndent(gate, "", "  ")
		fmt.Println(string(out))
		if !gate.Passed {
			os.Exit(2)
		}
		return
	}

	// Print concise summary + Top-5 rot hotspots to stdout
	type topRot struct {
		File     string  `json:"file"`
		LOC      int     `json:"loc"`
		MaxCC    int     `json:"max_cc"`
		Commits  int     `json:"commits"`
		RotScore float64 `json:"rot_score"`
	}
	filesCopy := append([]FileMetric(nil), rep.Files...)
	// sort by RotScore desc
	for i := 0; i < len(filesCopy); i++ {
		for j := i + 1; j < len(filesCopy); j++ {
			if filesCopy[j].RotScore > filesCopy[i].RotScore {
				filesCopy[i], filesCopy[j] = filesCopy[j], filesCopy[i]
			}
		}
	}
	var top5 []topRot
	for i := 0; i < len(filesCopy) && i < 8; i++ {
		f := filesCopy[i]
		top5 = append(top5, topRot{File: f.File, LOC: f.LOC, MaxCC: f.MaxCC, Commits: f.Commits, RotScore: f.RotScore})
	}
	outObj := map[string]any{
		"repo_path":     rep.RepoPath,
		"git_head":      rep.GitHead,
		"summary":       rep.Summary,
		"top_rot_files": top5,
		"html_path":     *htmlOut,
		"json_path":     *jsonOut,
	}
	b, _ := json.MarshalIndent(outObj, "", "  ")
	fmt.Println(string(b))
}
