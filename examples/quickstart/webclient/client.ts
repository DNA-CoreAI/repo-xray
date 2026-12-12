// Tiny TypeScript FFI consumer of the DNA-IR ledger_sum contract.
// repo-xray links the "sum_batch" reference in this file back to
// examples/quickstart/dna/ledger_sum.dna as a cross-language dependency edge.

declare const ffi: { Library(path: string, symbols: Record<string, [string, string[]]>): { sum_batch(): number } };

const lib = ffi.Library("./ledger_sum", {
  sum_batch: ["int64", ["pointer"]],
});

export function sumBatch(): number {
  return lib.sum_batch();
}
