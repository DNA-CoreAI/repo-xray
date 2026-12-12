# repo-xray

**Polyglot whole-repo architecture X-ray + `--diff-gate` change gate + `--ratchet` water-line baseline — zero AI, zero third-party dependencies, one static binary, seconds per scan.**

English | [中文摘要](#中文摘要)

`repo-xray` recursively scans mixed **Go + Python + TypeScript/JavaScript + [DNA-IR](https://github.com/DNA-CoreAI/dna-llm-lang) (`.dna`)** repositories (fully `.gitignore`-aware inside Git repos) and answers the questions that unit tests cannot:

- Which files form **bidirectional dependency cycles** and Tarjan strong-connected-components — and which single edges peel them apart?
- Which **shared mutable states are written across file boundaries** ("wild writes"), strictly separated from mutex lock acquisitions?
- Which functions are **complexity bombs** — including the zero-churn static bombs that churn-only hotspots render deceptively green?
- Which file pairs keep being **co-committed without any static dependency** (hidden coupling)?
- Did this diff **inflate any `.dna` module's `@budget` resource contract**, grow a hot function, or suck a new file into the giant cycle? → then the merge is **rejected with exit code 2**.

It exists because large polyglot codebases rot silently — especially when AI coding assistants patch locally-optimal but globally-tangled changes. `repo-xray` is the gate that both humans and AI agents must pass.

---

## Install

Requires Go 1.22+ (the tool itself is pure stdlib, no third-party modules):

```bash
go install github.com/DNA-CoreAI/repo-xray@latest
```

or build from source:

```bash
git clone https://github.com/DNA-CoreAI/repo-xray.git
cd repo-xray
go build -o repo-xray .
```

---

## Quickstart — reproducible in 30 seconds

This repository ships a tiny 4-file polyglot example (one `.dna` module + Go / Python / TypeScript FFI consumers). Scan it:

```bash
cd examples/quickstart
repo-xray --repo . --json xray_baseline.json --html xray_report.html --git-commits 0
```

Real output (verbatim, trimmed only in the file list tail):

```json
{
  "repo_path": ".",
  "summary": {
    "total_files": 4,
    "parsed_files": 4,
    "skipped_parse_files": 0,
    "languages": { "dna": 1, "go": 1, "python": 1, "ts": 1 },
    "total_loc": 82,
    "total_functions": 5,
    "total_file_edges": 3,
    "bidirectional_cycles": 0,
    "tarjan_scc_count": 0,
    "largest_scc_size": 0,
    "max_complexity": 1,
    "max_complexity_func": "dna/ledger_sum.dna:sum_batch",
    "cross_file_state_writes": 0,
    "dna_modules": 1,
    "dna_budget_mem_bytes_total": 1048576,
    "dna_budget_steps_total": 4096
  },
  ...
}
```

All three consumers are correctly linked to the DNA-IR module through the exported `c_abi` contract symbol:

```
goffi/main.go        -> dna/ledger_sum.dna   [c_abi:sum_batch]
pyrunner/runner.py   -> dna/ledger_sum.dna   [c_abi:sum_batch]
webclient/client.ts  -> dna/ledger_sum.dna   [c_abi:sum_batch]
```

Open `xray_report.html` — a single-file, offline, zero-CDN interactive report with five views:

1. **Rot-hotspot treemap** with three switchable color modes: composite rot `LOC × MaxCC × (1 + log(1+GitChurn))` (zero-churn static bombs keep a non-zero floor instead of washing out green), pure static debt `LOC × MaxCC`, and live churn heat;
2. **File-level DSM matrix** — rows are callers, columns are dependencies, **red cells are bidirectional cycles**, hover for exact cross-file symbols;
3. **Shared-state write sites & lock inventory** — real cross-file wild writes (`pkg_var` / `struct_field`) strictly separated from cross-file mutex lock acquisitions, so lock discipline is never misreported as wild mutation;
4. **Git co-change hidden coupling** — file pairs co-committed ≥ 3 times in the recent window with no AST edge between them;
5. **Tarjan SCCs + onion-peel detachment list + wild-write targets** — per-file minimum cut cost (`CutCost = 1` first) with the exact dependency edges to sever.

---

## The gate: `--diff-gate`, `--ratchet`, `--refactor`

Even with 100% green unit tests, a diff can still introduce new bidirectional cycles, new cross-file wild writes, complexity blowups, hot-function growth, or `.dna` budget inflation. `--diff-gate` compares the current tree against a frozen JSON baseline **or any Git ref** (streamed through a single `git archive | archive/tar` pipe — even multi-thousand-file repos diff in seconds with zero working-tree mutation) and exits with code **2** on regression.

### Round-trip self-test (run it yourself)

```bash
cd examples/quickstart

# round 1 — freeze the water-line baseline
repo-xray --repo . --json xray_baseline.json --git-commits 0

# round 2 — unchanged tree must PASS the ratchet (exit code 0)
repo-xray --repo . --diff-gate xray_baseline.json --ratchet --git-commits 0
```

Real round-2 output (trimmed):

```json
{
  "passed": true,
  "mode": "ratchet",
  "violation_count": 0,
  "ratchet_metrics": [
    { "name": "largest_scc_size",        "base": 0,       "head": 0,       "status": "same" },
    { "name": "bidirectional_cycles",    "base": 0,       "head": 0,       "status": "same" },
    { "name": "cross_file_state_writes", "base": 0,       "head": 0,       "status": "same" },
    { "name": "max_complexity",          "base": 1,       "head": 1,       "status": "same" },
    { "name": "hot_cc_excess_over_25",   "base": 0,       "head": 0,       "status": "same" },
    { "name": "dna_budget_mem_bytes",    "base": 1048576, "head": 1048576, "status": "same" },
    { "name": "dna_budget_steps",        "base": 4096,    "head": 4096,    "status": "same" }
  ]
}
```

Now simulate an AI agent silently inflating the solver's memory budget — change `@budget(mem = 1MB, ...)` to `8MB` in `dna/ledger_sum.dna` and re-run the same gate:

```
exit code 2
```

```json
{
  "passed": false,
  "violation_count": 2,
  "violations": [
    {
      "rule": "DNA_BUDGET_INFLATION",
      "target": "dna/ledger_sum.dna",
      "details": "@budget grew mem 1048576 -> 8388608 bytes, steps 4096 -> 4096; resource budgets are contracts and may only shrink ..."
    },
    {
      "rule": "RATCHET_REGRESSION",
      "target": "dna_budget_mem_bytes",
      "details": "Water-line rose 1048576 -> 8388608 (ratchet only allows <=)"
    }
  ]
}
```

### The three gate modes

| Mode | Flag | Semantics |
| :--- | :--- | :--- |
| **Strict** (default) | `--diff-gate <baseline>` | Rejects: new bidirectional cycles, new unauthorized cross-file wild writes, new functions with `CC > --max-cc`, existing hot functions growing more than `--max-cc-delta`, `.dna` budget inflation. Writer *moves* across files are tolerated. |
| **Ratchet** | `--ratchet` | Strict rules **plus** aggregate water-line: largest-SCC size, cycle count, wild-write count, max CC and hot-function excess (`CC > --hot-cc`) may only go **down**; new files may never join the largest SCC. |
| **Refactor** | `--refactor` | Move-aware aggregate-only mode for de-tangling work: no ratchet metric may regress **and at least one must strictly improve**; per-pair rules are suspended so functions can move between sibling files. |

Baseline can also be a Git ref — no JSON file needed:

```bash
repo-xray --repo . --diff-gate HEAD~1 --ratchet --max-cc 35 --max-cc-delta 8
```

GitHub Actions one-liner:

```yaml
- name: Architecture diff gate
  run: repo-xray --repo . --diff-gate origin/main --ratchet
```

---

## DNA-IR (`.dna`) support

`repo-xray` ships a lightweight zero-dependency lexer for [DNA-IR v0.1](https://github.com/DNA-CoreAI/dna-llm-lang) modules. Per `.dna` file it extracts:

| Directive | Extracted as |
| :--- | :--- |
| `@module <name>;` | module node name (`package` field of the file metric) |
| `@budget(mem = 4MB, steps = 200000);` | `budget_mem_bytes` / `budget_steps` in the file metric + `dna_budget_*` totals in the summary + ratchet water-line metrics; **any increase on an existing module fails every gate mode** with `DNA_BUDGET_INFLATION` |
| `@export c_abi <symbol>(...) -> T;` | public contract symbols: any Go / Python / TS / JS file whose text references the symbol gains a **cross-language dependency edge** onto the owning `.dna` module (`c_abi:<symbol>`) |
| `@exact name(...) -> T { ... }` / `@solve name(...) { ... }` | function metrics with documented complexity heuristic: `CC = 1 + count(for) + count(implies(...)) + count(==, !=, <=, >=)` (bare `<`/`>` are not counted — ambiguous with `grid<u8, 12, 12>` type brackets) |

Honest limitations of the cross-language linkage: it is a deliberately **lexical word-boundary match** (ctypes `lib.sum_batch(...)`, cgo `C.sum_batch(...)`, ffi-napi and plain wrapper calls all match). A same-named unrelated local function can produce a spurious edge — which is arguably still a coupling smell worth surfacing.

---

## The DNA-LLM closed loop: repo-xray × dna-llm-lang

`repo-xray` is the post-write enforcement third of a three-stage AI-coding closed loop together with **[dna-llm-lang](https://github.com/DNA-CoreAI/dna-llm-lang)**:

```
        ┌─────────────────────────── write time ───────────────────────────┐
        │                                                                  │
  BEFORE: feed the AI a compact             DURING: dnac check constrains   AFTER: repo-xray --diff-gate --ratchet
  repo topology (xray JSON instead          every .dna module at compile    rejects structural regressions with
  of raw source dumps — the model           time: grammar, typing and the   exit code 2: new cycles, new wild
  sees exact dependency edges, hot          static @budget(mem, steps)      writes, complexity blowups, hot-function
  functions and wild-write targets,         contract — invalid or over-     growth, SCC absorption and silent
  so it plans patches against the           budget modules never reach      @budget inflation are all sent back
  real architecture, not a guess)           code generation                 before they can be merged
        │                                                                  │
        └────────────────────────────── loop back ─────────────────────────┘
```

1. **Before writing** — run `repo-xray --repo . --json xray_snapshot.json` and feed the AI the compact topology (edges, hot functions, wild-write targets) instead of raw file dumps. The DSM + SCC peel list tells the model exactly which edges it may not create.
2. **While writing `.dna`** — [`dnac check`](https://github.com/DNA-CoreAI/dna-llm-lang) is the authoritative compile-time gate: grammar-constrained decoding keeps the model inside the language surface, and `dnac` rejects over-budget modules before any C++/Rust is generated:

   ```bash
   $ dnac check examples/quickstart/dna/ledger_sum.dna
   [dnac] parse/type check ok: module ledger_sum
   [dnac] static resource report:
     data layout bytes   : 1088
     ...
     budget mem          : 1048576 bytes
     budget steps        : 4096 (runtime-enforced)
   [dnac] budget check: PASS
   ```

3. **After writing** — `repo-xray --diff-gate xray_baseline.json --ratchet` is the merge gate. Since `.dna` budgets are first-class metrics, a model cannot sneak a memory-budget increase past review by editing one line of a `.dna` header; since exported `c_abi` symbols are cross-language edges, new unexpected consumers of a solver contract show up as dependency-graph diffs.

Ready-made pipeline examples:

- [`examples/dna_ci_pipeline.yml`](examples/dna_ci_pipeline.yml) — GitHub Actions workflow running `dnac check` over every `.dna` file followed by the repo-xray ratchet gate;
- [`examples/dna_ci_pipeline.sh`](examples/dna_ci_pipeline.sh) — the same two-stage pipeline as a portable shell script (`dnac check` per module, then `repo-xray --diff-gate --ratchet`).

---

## CLI reference

Real `repo-xray --help` output:

```
  -diff-gate string
        Baseline JSON path or Git ref (e.g. HEAD~1) for structural regression gate
  -exclude value
        Comma-separated or repeatable path/segment/glob patterns to exclude (e.g. --exclude dist-snapshot,audit_*)
  -git-commits int
        Recent Git commits to scan for churn & co-change coupling (default 300)
  -hot-cc int
        Hot function complexity threshold for --ratchet / --refactor (default 25)
  -hot-cc-delta int
        Max allowed CC net growth on hot functions (>hot-cc) in --ratchet / --refactor
  -html string
        Output path for single-file interactive xray_report.html
  -json string
        Output path for JSON structural snapshot
  -max-cc int
        Max cyclomatic complexity for newly added functions in --diff-gate (default 35)
  -max-cc-delta int
        Max cyclomatic complexity delta for existing functions (>20 CC) in --diff-gate (default 8)
  -ratchet
        Enable aggregate ratchet gate (SCC, cycles, wild writes, max CC may only go down; hot CC>25 cannot grow; new files cannot join SCC)
  -refactor
        Refactor mode: move-aware aggregate ratchet requiring >=1 structural metric strictly improved
  -repo string
        Target repository directory (Go / Python / TS-JS / .dna) (default ".")
```

Notes:

- Inside Git repositories the scanner uses `git ls-files --cached --others --exclude-standard`, so `.gitignore` is honored exactly (build artifacts, browser dumps and caches are excluded) while still covering newly created uncommitted source. Outside Git it falls back to `filepath.WalkDir` with built-in noise-directory skipping (`node_modules`, `dist`, `build`, `__pycache__`, `.venv`, ...) plus whatever `--exclude` patterns you pass.
- Test files (`*_test.go`, `test_*.py` / `*_test.py` / `conftest.py`, `*.test.*` / `*.spec.*` / `*.d.ts`) are never counted as production source.
- Exit codes: `0` pass / scan done, `1` operational error, `2` diff-gate violations.

## Using repo-xray with AI coding agents

Add one line to your agent's pre-commit checklist (works for any agent that can run shell commands):

```bash
repo-xray --repo . --diff-gate xray_baseline.json --ratchet && echo ARCH-GATE-PASS
```

The agent physically cannot land a patch that introduces a new cycle or a cross-file wild write without the gate exiting nonzero — regardless of how confident its prose sounds. For refactor tasks, switch to `--refactor` so the agent is rewarded for strictly improving at least one water-line metric.

## Known limitations (honest list)

- Python / TypeScript / `.dna` analysis is zero-dependency lexical scanning (no `python`/`node` runtime needed) — dynamic `importlib` tricks, TS `tsconfig.json` `paths` aliases (e.g. `@/*`) and macro-generated code are resolved conservatively.
- Go analysis uses the real `go/parser` AST but is package-directory scoped; cross-module symbols outside the scanned tree are invisible by design.
- The `c_abi` cross-language linkage is a word-boundary lexical heuristic (see the DNA-IR section).
- Complexity counting for `.dna` constraint bodies is a documented heuristic, not a full control-flow analysis — DNA-IR is declarative, so treat the number as a relative density measure.

## Development

```bash
go test -v ./...   # 7 tests: DSM/wild-write/diff-gate, polyglot cycles, ratchet+SCC peel,
                   # exclude flags, DNA-IR module parsing + cross-language edges,
                   # budget inflation gate, .dna complexity heuristic
go vet ./...
```

CI runs the tests and then dogfoods the ratchet on this very repository (round 1 freezes the baseline, round 2 must pass) — see [`.github/workflows/ci.yml`](.github/workflows/ci.yml).

## License

MIT — see [LICENSE](LICENSE). Copyright (c) 2026 DNA-CoreAI and contributors.

---

## 中文摘要

`repo-xray` 是一个**零 AI、零第三方依赖、单二进制**的多语言全仓架构透视工具，秒级扫透 Go + Python + TypeScript/JS + DNA-IR (`.dna`) 混合仓库（Git 仓内严格遵循 `.gitignore`），专治中大型多语言工程随迭代腐化、AI 歪着打补丁、跨文件循环依赖与全局状态野写失控的问题。

**三大核心能力：**

1. **架构 X 光片**（给人看）：`repo-xray --repo . --html xray_report.html --json xray_snapshot.json` 生成单文件离线交互报告——腐化热点 Treemap（三模式切换，零变更静态炸弹不漂绿）、文件级 DSM 依赖矩阵（红格=双向循环）、共享状态写入口与锁清单（严格区分真实野写与 mutex 加锁）、Git 共改暗耦合、Tarjan SCC + 洋葱外皮拆环清单。
2. **变更门禁 `--diff-gate`**（拦人也拦 AI）：对比 JSON 基线或任意 Git ref（`git archive` 单流零工作区触碰），新增双向循环 / 新增跨文件野写 / 复杂度爆表 / `.dna` 预算膨胀直接退出码 `2` 打回。
3. **棘轮基线 `--ratchet`**（水位只降不升）：最大 SCC、循环数、野写数、最大圈复杂度、热点函数（`CC>25`）复杂度只许净减不许净增，新文件严禁被吸进最大环；`--refactor` 模式用于拆环重构（允许跨文件搬函数，要求至少一项指标严格改善）。

**`.dna` 语言支持**：提取 `@module` 模块节点、`@export c_abi` 契约符号（自动关联 Go/Python/TS/JS 跨语言调用边）、`@budget(mem, steps)` 资源预算（记入模块指标，任何膨胀在所有门禁模式下都会触发 `DNA_BUDGET_INFLATION`）。

**与 [dna-llm-lang](https://github.com/DNA-CoreAI/dna-llm-lang) 的完整闭环**：写前给 AI 喂精简拓扑快照 → 写时由 `dnac check` 在编译期约束 `.dna` 文法与预算 → 写后由 `repo-xray --diff-gate --ratchet` 门禁打回结构腐化。即拿即用的流水线见 [`examples/dna_ci_pipeline.yml`](examples/dna_ci_pipeline.yml) 与 [`examples/dna_ci_pipeline.sh`](examples/dna_ci_pipeline.sh)。

**快速自测**（30 秒可复现）：

```bash
cd examples/quickstart
repo-xray --repo . --json xray_baseline.json --git-commits 0            # 第一轮：冻结基线
repo-xray --repo . --diff-gate xray_baseline.json --ratchet --git-commits 0   # 第二轮：PASS
```

许可证：MIT。

## Ecosystem & Maintainers

Built and maintained by **DNA-CoreAI** (谛纳科技).

- **[`repo-xray`](https://github.com/DNA-CoreAI/repo-xray)** — Multi-language architecture X-ray with `--diff-gate`, `--ratchet`, and `--refactor`.
- **[`dna-llm-lang`](https://github.com/DNA-CoreAI/dna-llm-lang)** — Minimal AI-native language (`.dna`) & deterministic C++/Rust/C translator.
- **DNA-Seed** — Local-CPU deterministic dual-core engine & benchmarks · Website: `dinadna.com` · Contact: `dina@dinadna.com`
