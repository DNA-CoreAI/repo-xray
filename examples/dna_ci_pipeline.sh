#!/bin/sh
# Combined DNA-IR + architecture gate for local use or non-GitHub CI systems.
#
# The closed loop:
#   write-time : dnac check constrains every .dna module (grammar + resource budget)
#   post-write : repo-xray --diff-gate --ratchet rejects structural regressions
#
# Usage:
#   chmod +x examples/dna_ci_pipeline.sh
#   ./examples/dna_ci_pipeline.sh [src-dir] [repo-dir]
#
# Prerequisites:
#   dnac      - build once from https://github.com/DNA-CoreAI/dna-llm-lang
#               (g++ -std=c++17 -O2 -o dnac compiler/dnac.cpp)
#   repo-xray - go install github.com/DNA-CoreAI/repo-xray@latest
set -eu

SRC_DIR="${1:-./src}"
REPO_DIR="${2:-.}"
BASELINE="${XRAY_BASELINE:-xray_baseline.json}"

echo "== stage 1: dnac check (per-module grammar + budget gate) =="
found=0
# dnac check accepts exactly one .dna file per invocation, so loop over the tree.
find "$SRC_DIR" -name '*.dna' -type f | while IFS= read -r f; do
    found=1
    echo "  dnac check $f"
    dnac check "$f"
done

echo "== stage 2: repo-xray diff-gate with ratchet =="
if [ ! -f "$BASELINE" ]; then
    echo "  no $BASELINE yet - freezing initial water-line baseline"
    repo-xray --repo "$REPO_DIR" --json "$BASELINE" --html xray_report.html
    echo "  baseline written; commit $BASELINE and re-run this script to enforce the gate"
    exit 0
fi
repo-xray --repo "$REPO_DIR" --diff-gate "$BASELINE" --ratchet --git-commits 0
echo "== all gates passed =="
