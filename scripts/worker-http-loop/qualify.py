"""Independently qualify pinned public web apps before freezing the worker cohort.

Run from this worktree with PRIVATE_CACHE as argv[1]. No worker binary, queue, host
ports, source mounts, or production credentials. HTTP checks use the prior gate.
"""

import fcntl
import json
from pathlib import Path
import re
import secrets
import subprocess as sp
import sys
import time

ROOT = Path(__file__).resolve().parents[2]
HIST = ROOT / "docs/compat-50-2026-11-25"
sys.path.insert(0, str(HIST))
import run as lab  # Same literal-marker and same-host redirect rules as the measured baseline.

IMAGES = {
    "node": "node:24-bookworm-slim",
    "bun": "oven/bun:1.2.14",
    "static": "python:3.12-slim",
    "go": "golang:1.25-bookworm",
}


def native_commands(r):
    method, pm = r["method"], r["manager"]
    if method == "static":
        return [], ["python", "-m", "http.server", "8080", "--bind", "0.0.0.0"], 8080
    if method == "go":
        return (
            [["go", "build", "-o", "/tmp/app-server", "."]],
            ["/tmp/app-server"],
            4000,
        )
    if pm == "npm":
        install = ["npm", "ci" if r["locked"] else "install", "--no-audit", "--no-fund"]
    elif pm == "bun":
        install = ["bun", "install", "--frozen-lockfile"]
    elif pm == "pnpm":
        install = ["corepack", "pnpm", "install", "--frozen-lockfile"]
    else:
        raise ValueError("Unsupported reference manager: " + pm)
    tool = ["corepack", "pnpm"] if pm == "pnpm" else [pm]
    if method == "vite":
        return (
            [install, tool + ["run", "build"]],
            [
                "./node_modules/.bin/vite",
                "preview",
                "--host",
                "0.0.0.0",
                "--port",
                "8080",
                "--strictPort",
            ],
            8080,
        )
    if method == "next":
        return (
            [install, tool + ["run", "build"]],
            [
                "./node_modules/.bin/next",
                "start",
                "--hostname",
                "0.0.0.0",
                "--port",
                "8080",
            ],
            8080,
        )
    if method == "node":
        return [install], tool + ["run", "start"], 8080
    if method == "node-index":
        return [install], ["node", "index.js"], 8080
    raise ValueError(method)


def restrict(container):
    state = json.loads(lab.docker("inspect", container))[0]
    cfg = state["HostConfig"]
    assert not cfg["PortBindings"] and not cfg["Privileged"] and not state["Mounts"]
    pid = state["State"]["Pid"]
    assert lab.run("sudo", "-n", "readlink", f"/proc/{pid}/ns/net") != lab.run(
        "readlink", "/proc/self/ns/net"
    )
    nft = ["sudo", "-n", "nsenter", "-t", str(pid), "-n", "nft"]
    lab.run(*nft, "-f", HIST / "egress.nft")
    return nft


def remove(container, ns):
    assert lab.label(container) == ns
    lab.docker("rm", "-fv", container, timeout=60)


def measure(cache, r, ns, probe, urls):
    key = cache / "references" / r["name"]
    key.mkdir(exist_ok=True, parents=True)
    result = key / "result.json"
    src = cache / "prospects" / r["repo"].lower()
    if result.exists():
        old = json.loads(result.read_text())
        assert all(old[k] == r[k] for k in ("sha", "tree", "path", "marker", "probe"))
        can_retry_ip = (
            r["method"] == "vite"
            and (old.get("local") or {}).get("ok")
            and (old.get("cross") or {}).get("status") == 403
            and not (key / "alias-attempt").exists()
        )
        if not can_retry_ip:
            return old
        prior = key / "alias-attempt"
        prior.mkdir()
        for filename in ("result.json", "build.log", "runtime.log"):
            (key / filename).rename(prior / filename)
    assert (
        re.fullmatch(r"[0-9a-f]{40}", r["sha"])
        and lab.run("git", "-C", src, "rev-parse", r["sha"] + "^{tree}")
        .decode()
        .strip()
        == r["tree"]
    )
    assert r["path"] == "." or all(
        s not in ("", ".", "..") for s in r["path"].split("/")
    )
    lab.guard()
    name = ns + "-app"
    local = ns + "-local"
    image = urls[
        r["method"]
        if r["method"] in ("go", "static")
        else ("bun" if r["manager"] == "bun" else "node")
    ]
    build, start, port = native_commands(r)
    rec = {
        **r,
        "image_toolchain": image,
        "build_commands": build,
        "start_command": start,
        "build_ok": False,
        "success": False,
        "local": None,
        "cross": None,
    }
    t = time.monotonic()
    print(lab.now(), "START", r["name"], flush=True)
    lab.docker(
        "run",
        "-d",
        "--name",
        name,
        "--network",
        ns,
        "--label",
        "zd.campaign=" + ns,
        "--user",
        "1000:1000",
        "--cap-drop",
        "ALL",
        "--security-opt",
        "no-new-privileges",
        "--memory",
        "3200m",
        "--memory-swap",
        "3200m",
        "--cpus",
        "1.6",
        "--pids-limit",
        "320",
        "-e",
        "HOME=/tmp",
        "-e",
        "PORT=" + str(port),
        "-e",
        "HOSTNAME=0.0.0.0",
        "-e",
        "NEXT_TELEMETRY_DISABLED=1",
        "-e",
        "GOPATH=/tmp/gopath",
        "--entrypoint",
        "sleep",
        image,
        "infinity",
    )
    try:
        nft = restrict(name)
        lab.docker("exec", name, "mkdir", "/tmp/src")
        cwd = "/tmp/src/" + r["path"]
        with sp.Popen(
            ["git", "-C", str(src), "archive", r["sha"]], stdout=sp.PIPE
        ) as gp:
            lab.docker(
                "exec",
                "-i",
                "-w",
                "/tmp/src",
                name,
                "tar",
                "--no-same-owner",
                "-xf",
                "-",
                stdin=gp.stdout,
                timeout=120,
            )
            gp.stdout.close()
            assert gp.wait() == 0
        rec["outcome"] = "reference-build-failed"
        with (key / "build.log").open("wb") as log:
            for cmd in build:
                proc = sp.run(
                    ["docker", "exec", "-w", cwd, name, *cmd],
                    stdout=log,
                    stderr=sp.STDOUT,
                    timeout=510,
                )
                if proc.returncode:
                    rec["exit"] = proc.returncode
                    break
            else:
                rec["build_ok"] = True
        rec["build_seconds"] = round(time.monotonic() - t, 3)
        if rec["build_ok"]:
            lab.run(
                *nft,
                "insert",
                "rule",
                "inet",
                "zd50",
                "output",
                "oifname",
                "!=",
                "lo",
                "ct",
                "state",
                "new",
                "reject",
            )
            lab.docker(
                "run",
                "-d",
                "--name",
                local,
                "--network",
                "container:" + name,
                "--label",
                "zd.campaign=" + ns,
                "--user",
                "build",
                "--read-only",
                "--cap-drop",
                "ALL",
                "--security-opt",
                "no-new-privileges",
                "--pids-limit",
                "24",
                "--memory",
                "64m",
                "--entrypoint",
                "sleep",
                lab.IMAGE,
                "infinity",
            )
            try:
                with (key / "runtime.log").open("wb") as log:
                    app = sp.Popen(
                        ["docker", "exec", "-w", cwd, name, *start],
                        stdout=log,
                        stderr=sp.STDOUT,
                    )
                    try:
                        until = time.monotonic() + 40
                        while app.poll() is None and time.monotonic() < until:
                            lo = lab.probe(local, "127.0.0.1", port, r)
                            cr = lab.probe(probe, name, port, r)
                            if (
                                r["method"] == "vite"
                                and lo["ok"]
                                and cr.get("status") == 403
                            ):
                                # Vite allows its container IP without weakening hostname checks or editing the project.
                                info = json.loads(lab.docker("inspect", name))[0]
                                ip = info["NetworkSettings"]["Networks"][ns][
                                    "IPAddress"
                                ]
                                rec.update(cross_alias=cr, cross_scope="container-ip")
                                cr = lab.probe(probe, ip, port, r)
                            rec.update(local=lo, cross=cr)
                            if lo["ok"] and cr["ok"]:
                                rec["success"] = True
                                break
                            if lo.get("status") and cr.get("status"):
                                break
                            time.sleep(0.3)
                    finally:
                        if app.poll() is None:
                            app.terminate()
                        app.wait(timeout=10)
            finally:
                remove(local, ns)
            rec["outcome"] = (
                "reference-pass" if rec["success"] else "reference-http-incomplete"
            )
    except sp.TimeoutExpired:
        rec["outcome"] = "reference-timeout"
    finally:
        remove(name, ns)
    lab.atomic(result, rec)
    print(lab.now(), "DONE", r["name"], rec["outcome"], flush=True)
    return rec


def main(cache):
    rows = json.loads((cache / "reference-pool.json").read_bytes())
    assert len({r["github_id"] for r in rows}) == len(rows) and all(
        r["fork"] is False for r in rows
    )
    (cache / "references").mkdir(exist_ok=True, mode=0o700)
    lock = (cache / "measure.lock").open("a")
    fcntl.flock(lock, fcntl.LOCK_EX)
    lab.guard()
    ns = "zdloop-ref-" + secrets.token_hex(5)
    p = ns + "-probe"
    urls = {
        k: lab.docker("image", "inspect", "--format", "{{.Id}}", v).decode().strip()
        for k, v in IMAGES.items()
    }
    lab.docker("network", "create", "--label", "zd.campaign=" + ns, ns)
    try:
        lab.docker(
            "run",
            "-d",
            "--name",
            p,
            "--network",
            ns,
            "--label",
            "zd.campaign=" + ns,
            "--user",
            "build",
            "--read-only",
            "--cap-drop",
            "ALL",
            "--security-opt",
            "no-new-privileges",
            "--pids-limit",
            "24",
            "--memory",
            "64m",
            "--entrypoint",
            "sleep",
            lab.IMAGE,
            "infinity",
        )
        try:
            for row in rows:
                measure(cache, row, ns, p, urls)
        finally:
            remove(p, ns)
    finally:
        network = json.loads(lab.docker("network", "inspect", ns))[0]
        assert network["Labels"].get("zd.campaign") == ns and not network["Containers"]
        lab.docker("network", "rm", ns)
    print(lab.now(), "COMPLETE", flush=True)


if __name__ == "__main__":
    main(Path(sys.argv[1]).resolve())
