"""Emit a redacted per-case worker report. Raw source, environment, logs and bodies stay in private cache."""

import json
from pathlib import Path
import statistics
import sys


def display(value, digits=2):
    return "—" if value is None else f"{value:.{digits}f}"


def write_report(manifest, raw, out):
    rows = json.loads(manifest.read_bytes())
    totals = {}
    records = []
    lines = []
    durations = []
    sizes = []
    latencies = []
    for row in rows:
        f = raw / row["name"] / "result.json"
        if not f.exists():
            continue
        r = json.loads(f.read_bytes())
        assert all(r[k] == row[k] for k in ("sha", "tree", "path", "marker", "probe"))
        lo = r.get("local") or {}
        cr = r.get("cross") or {}
        ok = bool(lo.get("ok") and cr.get("ok") and r.get("image_bytes", 0) > 0)
        assert ok == r["success"]
        totals[r["outcome"]] = totals.get(r["outcome"], 0) + 1
        safe = {
            k: r.get(k)
            for k in (
                "name",
                "repo",
                "sha",
                "worker",
                "path",
                "probe",
                "marker",
                "template",
                "framework",
                "stage",
                "outcome",
                "success",
                "worker_seconds",
                "build_export_seconds",
                "image_bytes",
                "archive_bytes",
                "rx_bytes",
                "tx_bytes",
            )
        }
        for label, probe in [("local", lo), ("cross", cr)]:
            safe[label] = {
                k: probe.get(k)
                for k in ("status", "ok", "marker", "seconds", "ttfb_seconds", "bytes")
            }
        records.append(safe)
        durations.append(r["worker_seconds"])
        size = r.get("image_bytes")
        sizes.extend([size / 2**20] if size else [])
        latencies.extend([cr["seconds"] * 1000] if ok else [])
        lines.append(
            "| "
            + " | ".join(
                [
                    row["repo"],
                    r["outcome"],
                    r.get("template") or "—",
                    display(r["worker_seconds"]),
                    display(size / 2**20 if size is not None else None),
                    str(lo.get("status") or "—"),
                    str(cr.get("status") or "—"),
                    display(
                        1000 * cr["seconds"] if cr.get("seconds") is not None else None
                    ),
                ]
            )
            + " |"
        )
    out.mkdir(exist_ok=True, parents=True)
    n = len(records)
    success = totals.get("http-pass", 0)
    pending = len(rows) - n
    report = [
        "# Worker HTTP campaign",
        "",
        f"{n}/{len(rows)} terminal records; {pending} not measured. **{success} dual HTTP successes**. "
        + (
            f"Final rate: {success / len(rows):.1%}."
            if pending == 0
            else "No final success rate yet."
        ),
        "",
        "Only an unchanged image command returning final 2xx plus the declared marker locally and from a separate container counts. Source acquisition, pushes and load testing are outside scope. Worker times include preparation/build/archive export; image size is Docker inspect size, separate from exported archive bytes. All verification is queue-free and non-production.",
        "",
        "Stages: " + json.dumps(totals, sort_keys=True) + ".",
        "",
        "| Repository | Outcome | Template | Worker s | Image MiB | Local HTTP | Cross HTTP | Cross ms |",
        "|---|---|---|---:|---:|---:|---:|---:|",
        *lines,
        "",
    ]
    for title, seq in [
        ("worker duration (s)", durations),
        ("built image (MiB)", sizes),
        ("successful cross probe (ms)", latencies),
    ]:
        if seq:
            report.append(
                f"Median {title}: {statistics.median(seq):.2f} (n={len(seq)})."
            )
    (out / "REPORT.md").write_text("\n".join(report) + "\n")
    (out / "results.json").write_text(
        json.dumps(records, indent=2, ensure_ascii=False) + "\n"
    )
    print(n, totals)


if __name__ == "__main__":
    write_report(*(Path(x) for x in sys.argv[1:]))
