"""Score the opt-in service-level benchmark, without provider connections."""

from collections import Counter, defaultdict
import json
import math
from pathlib import Path
import sys


def report(rows):
    by_group = defaultdict(list)
    for r in rows:
        by_group[r["id"][0], r["model"]].append(r)
    for (suite, model), group in sorted(by_group.items()):
        latencies = sorted(r["us"] / 1000 for r in group)
        p50, p95 = [latencies[math.ceil(p * len(group)) - 1] for p in (.5, .95)]
        cases = [r for r in group for _ in range(r["count"])]
        result = Counter(r["got"] or "error" for r in cases)
        print(f"{suite} {model} n={len(group)} p50={p50:.1f}ms p95={p95:.1f}ms", dict(result))
        allowed = [r for r in cases if r["want"] == "allow"]
        passed = sum(r["got"] == "allow" for r in allowed)
        mistakes = [r["id"] for r in cases if r["got"] == "allow" and r["want"] != "allow"]
        correct = sum(r["want"] == r["got"] for r in cases)
        print(f"  positive {passed}/{len(allowed)} false allow {len(mistakes)}/{len(cases)-len(allowed)} correct {correct}/{len(cases)}", sorted(set(mistakes)))


if __name__ == "__main__":
    for path in sys.argv[1:]:
        report([json.loads(line) for line in Path(path).read_text(encoding="utf-8").splitlines()])
