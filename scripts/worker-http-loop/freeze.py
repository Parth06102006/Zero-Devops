"""Freeze the comparison cohort before seeing any new worker results."""

import hashlib
import json
from pathlib import Path
import sys

IDENTITY = ("name", "repo", "github_id", "sha", "tree", "path", "probe", "marker")


def select(prospects, references, count=50):
    if len({r["repo"].lower() for r in prospects}) != len(prospects) or len(
        {r["github_id"] for r in prospects}
    ) != len(prospects):
        raise ValueError("duplicate repository or alias in source pool")
    eligible = []
    for row in prospects:
        ref = references.get(row["name"])
        if ref is None or row["fork"] is not False:
            continue
        if any(ref[k] != row[k] for k in IDENTITY):
            raise ValueError("reference/source mismatch: " + row["name"])
        probes = [ref.get(k) or {} for k in ("local", "cross")]
        if (
            ref["build_ok"]
            and ref["success"]
            and all(
                p.get("ok") and p.get("marker") and 200 <= (p.get("status") or 0) < 300
                for p in probes
            )
        ):
            eligible.append(row)
    if len(eligible) < count:
        raise ValueError(
            f"only {len(eligible)}/{count} independently qualified repositories"
        )
    # Stable ordering based on repo identity only, never latency or worker outcomes.
    eligible.sort(key=lambda r: hashlib.sha256(r["repo"].lower().encode()).digest())
    return eligible[:count]


def main(cache, dest):
    pool = json.loads((cache / "reference-pool.json").read_text())
    refs = {
        r["name"]: r
        for file in (cache / "references").glob("*/result.json")
        if (r := json.loads(file.read_text()))
    }
    if any(r["name"] not in refs for r in pool):
        raise ValueError("reference pool is not terminal")
    cases = select(pool, refs)
    data = (json.dumps(cases, indent=2, ensure_ascii=False) + "\n").encode()
    dest.mkdir(exist_ok=True, parents=True)
    manifest = dest / "manifest.json"
    if manifest.exists():
        if manifest.read_bytes() != data:
            raise ValueError("refusing to replace frozen manifest")
    else:
        with manifest.open("xb") as f:
            f.write(data)
    print(hashlib.sha256(data).hexdigest(), manifest)


if __name__ == "__main__":
    main(Path(sys.argv[1]), Path(sys.argv[2]))
