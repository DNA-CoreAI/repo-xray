"""Tiny Python ctypes consumer of the DNA-IR ledger_sum contract.

repo-xray links the ``sum_batch`` attribute reference in this file back to
examples/quickstart/dna/ledger_sum.dna as a cross-language dependency edge.
"""

import ctypes

lib = ctypes.CDLL("./ledger_sum.dll")
lib.sum_batch.restype = ctypes.c_int64


def sum_batch(batch) -> int:
    """Call the exported c_abi symbol through ctypes."""
    return lib.sum_batch(batch)


if __name__ == "__main__":
    print(sum_batch(None))
