#!/usr/bin/env python3
import csv
import json
import math
import statistics
import sys
from collections import defaultdict
from pathlib import Path


def percentile(values, pct):
    if not values:
        return None
    ordered = sorted(values)
    if len(ordered) == 1:
        return ordered[0]
    rank = (len(ordered) - 1) * (pct / 100.0)
    lower = math.floor(rank)
    upper = math.ceil(rank)
    if lower == upper:
        return ordered[int(rank)]
    weight = rank - lower
    return ordered[lower] * (1 - weight) + ordered[upper] * weight


def stats(values):
    values = [float(v) for v in values]
    if not values:
        return {"n": 0}
    mean = statistics.fmean(values)
    stddev = statistics.stdev(values) if len(values) > 1 else 0.0
    ci_half = 1.96 * stddev / math.sqrt(len(values)) if len(values) > 1 else 0.0
    return {
        "n": len(values),
        "min_ms": min(values),
        "mean_ms": mean,
        "stddev_ms": stddev,
        "ci95_low_ms": mean - ci_half,
        "ci95_high_ms": mean + ci_half,
        "p50_ms": percentile(values, 50),
        "p90_ms": percentile(values, 90),
        "p95_ms": percentile(values, 95),
        "p99_ms": percentile(values, 99),
        "max_ms": max(values),
    }


def read_timings(path):
    rows = []
    if not path.exists():
        return rows
    with path.open(newline="") as f:
        reader = csv.DictReader(f, delimiter="\t")
        for row in reader:
            try:
                row["duration_ms"] = float(row.get("duration_ms", ""))
            except ValueError:
                continue
            rows.append(row)
    return rows


def read_events(path):
    rows = []
    if not path.exists():
        return rows
    with path.open() as f:
        for line in f:
            line = line.strip()
            if not line:
                continue
            try:
                event = json.loads(line)
            except json.JSONDecodeError:
                continue
            if "duration_ms" not in event:
                continue
            rows.append(event)
    return rows


def summarize(rows, phase_key="phase"):
    durations = defaultdict(list)
    results = defaultdict(lambda: defaultdict(int))
    field_counts = defaultdict(lambda: defaultdict(lambda: defaultdict(int)))
    for row in rows:
        phase = row.get(phase_key) or "unknown"
        durations[phase].append(float(row["duration_ms"]))
        results[phase][row.get("result") or "UNKNOWN"] += 1
        for key in ("rootfs_backend", "rootfs_method", "runtime_backend"):
            if key in row and row.get(key):
                field_counts[phase][key][str(row[key])] += 1
        fields = row.get("fields") or {}
        if isinstance(fields, dict):
            for key in ("score_result", "error_class", "exit_code"):
                if key in fields:
                    field_counts[phase][key][str(fields[key])] += 1
    return {
        phase: {
            **stats(values),
            "results": dict(results[phase]),
            **(
                {"field_counts": {
                    key: dict(values)
                    for key, values in sorted(field_counts[phase].items())
                }}
                if field_counts[phase]
                else {}
            ),
        }
        for phase, values in sorted(durations.items())
    }


def main():
    if len(sys.argv) != 2:
        print("usage: analyze-benchmark.py <benchmark-run-dir>", file=sys.stderr)
        return 2
    run_dir = Path(sys.argv[1])
    timings = read_timings(run_dir / "timings.tsv")
    events = read_events(run_dir / "events.jsonl")

    summary = {
        "run_dir": str(run_dir),
        "timings_count": len(timings),
        "events_count": len(events),
        "timings_by_phase": summarize(timings),
        "events_by_phase": summarize(events),
    }

    environment = run_dir / "environment.json"
    if environment.exists():
        try:
            summary["environment"] = json.loads(environment.read_text())
        except json.JSONDecodeError:
            pass

    out = run_dir / "summary.json"
    out.write_text(json.dumps(summary, ensure_ascii=False, indent=2) + "\n")
    print(json.dumps(summary, ensure_ascii=False, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
