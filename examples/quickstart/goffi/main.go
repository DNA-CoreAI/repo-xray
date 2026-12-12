//go:build ignore

// Package main is a tiny Go FFI consumer of the DNA-IR ledger_sum contract.
// repo-xray links the "sum_batch" c_abi symbol reference in this file back to
// examples/quickstart/dna/ledger_sum.dna as a cross-language dependency edge.
//
// The `ignore` build tag keeps this scan fixture out of the parent module's
// `go build ./...` / `go vet ./...` package list (the DLL it references is a
// DNA-IR build artifact, not part of this repository).
package main

import (
	"fmt"
	"syscall"
)

var (
	modLedger = syscall.NewLazyDLL("ledger_sum.dll")
	procSum   = modLedger.NewProc("sum_batch")
)

// SumBatch calls the exported c_abi symbol through the shared library.
func SumBatch() int {
	r, _, _ := procSum.Call(0)
	return int(r)
}

func main() {
	fmt.Println(SumBatch())
}
