"""Cold sequential builds from a frozen manifest. Launch the worker-built image's actual Docker defaults."""

import fcntl
import hashlib
from ipaddress import IPv4Address
import json
import os
from pathlib import Path
import re
import secrets
import subprocess as sp
import sys
import time

from qualify import HIST, ROOT, lab, remove

HERE = Path(__file__).resolve().parent


def compile_overlay(cache, sha):
    if lab.run("git", "-C", ROOT, "rev-parse", "HEAD").decode().strip() != sha:
        raise ValueError("worker commit does not match freeze")
    lab.run(
        "git", "-C", ROOT, "diff", "--exit-code", sha, "--", "worker-server", "schemas"
    )
    overlay = cache / "go-overlay.json"
    source = ROOT / "worker-server/internal/deployments/http_loop_test.go"
    overlay.write_text(
        json.dumps({"Replace": {str(source): str(HERE / "worker_overlay.go")}})
    )
    binary = cache / "measure-loop"
    lab.run(
        "go",
        "test",
        "-vet=off",
        "-overlay",
        overlay,
        "-c",
        "./internal/deployments",
        "-o",
        binary,
        cwd=ROOT / "worker-server",
        env={**os.environ, "CGO_ENABLED": "0"},
        timeout=180,
    )
    return binary


def configure_builder(binary, ns, src, row):
    lab.owned()
    inspect = json.loads(lab.docker("inspect", lab.W))[0]
    h = inspect["HostConfig"]
    assert (
        not h["Privileged"]
        and not h["PortBindings"]
        and all(m["Type"] == "volume" for m in inspect["Mounts"])
        and list(inspect["NetworkSettings"]["Networks"]) == [ns]
    )
    # Curl follows redirects. Restrict its separate namespace before any project runs.
    probe = json.loads(lab.docker("inspect", lab.P))[0]
    probe_pid = probe["State"]["Pid"]
    assert list(probe["NetworkSettings"]["Networks"]) == [ns]
    assert lab.run("sudo", "-n", "readlink", f"/proc/{probe_pid}/ns/net") != lab.run(
        "readlink", "/proc/self/ns/net"
    )
    ctl = ["sudo", "-n", "nsenter", "-t", str(probe_pid), "-n", "nft"]
    target = IPv4Address(inspect["NetworkSettings"]["Networks"][ns]["IPAddress"])
    table = "table inet zdloop_probe"
    reset = (
        f"delete {table}\n"
        if table.encode() in lab.run(*ctl, "list", "tables").splitlines()
        else ""
    )
    rules = f"{reset}{table} {{ chain output {{ type filter hook output priority filter; policy drop; ct state established,related accept; ip daddr 127.0.0.11 accept; ip daddr {target} meta l4proto tcp accept; }}; }}\n"
    lab.run(*ctl, "-f", "-", input=rules.encode())
    assert b"policy drop" in lab.run(
        *ctl, "list", "chain", "inet", "zdloop_probe", "output"
    )
    # Docker's embedded resolver replies inside this namespace; abort rather than count a DNS failure.
    resolved = lab.docker("exec", lab.P, "timeout", "3", "getent", "ahostsv4", lab.W)
    assert {line.split()[0] for line in resolved.splitlines()} == {str(target).encode()}
    pid = inspect["State"]["Pid"]
    assert lab.run("sudo", "-n", "readlink", f"/proc/{pid}/ns/net") != lab.run(
        "readlink", "/proc/self/ns/net"
    )
    nft = ["sudo", "-n", "nsenter", "-t", str(pid), "-n", "nft"]
    lab.run(*nft, "-f", HIST / "egress.nft")
    for f, to in [
        (binary, "/tmp/measure"),
        (ROOT / "worker-server/templates", "/tmp/templates"),
        (HIST / "storage.conf", "/home/build/.config/containers/storage.conf"),
    ]:
        lab.docker("cp", f, lab.W + ":" + to)
    assert json.loads(lab.inside("buildah", "info"))["host"]["rootless"]
    lab.inside("mkdir", "/tmp/src")
    assert (
        lab.run("git", "-C", src, "rev-parse", row["sha"] + "^{tree}").decode().strip()
        == row["tree"]
    )
    with sp.Popen(["git", "-C", str(src), "archive", row["sha"]], stdout=sp.PIPE) as p:
        lab.docker(
            "exec",
            "-i",
            "-w",
            "/tmp/src",
            lab.W,
            "tar",
            "--no-same-owner",
            "-xf",
            "-",
            stdin=p.stdout,
            timeout=180,
        )
        p.stdout.close()
        assert p.wait() == 0
    return nft


def load_built_image(tag, archive):
    assert not lab.docker("images", "-q", tag).strip()
    orig = json.loads(lab.inside("tar", "xfO", archive, "manifest.json"))
    assert len(orig) == 1
    config = json.loads(lab.inside("tar", "xfO", archive, orig[0]["Config"]))
    # Give Docker a unique name, not the ambiguous or unnamed tag of the transport archive.
    lab.docker(
        "exec",
        lab.W,
        "buildah",
        "push",
        tag,
        "docker-archive:/tmp/named.tar:" + tag,
        timeout=240,
    )
    manifest = json.loads(lab.inside("tar", "xfO", "/tmp/named.tar", "manifest.json"))
    assert len(manifest) == 1 and manifest[0]["RepoTags"] == [tag]
    files = lab.inside("tar", "tf", "/tmp/named.tar").decode().splitlines()
    assert "index.json" not in files and "oci-layout" not in files
    with sp.Popen(
        ["docker", "exec", lab.W, "cat", "/tmp/named.tar"], stdout=sp.PIPE
    ) as p:
        lab.docker("load", stdin=p.stdout, timeout=240)
        p.stdout.close()
        assert p.wait() == 0
    image = json.loads(lab.docker("image", "inspect", tag))[0]
    assert image["RootFS"]["Layers"] == config["rootfs"]["diff_ids"] and all(
        image["Config"].get(k) == config["config"].get(k) for k in ("Entrypoint", "Cmd")
    )
    return image


def native_smoke(r, row, image, tag, ns, dest):
    if not r["image_cmd"]:
        r["outcome"] = "startup-no-command"
        (dest / "runtime.log").write_text(
            "Image specifies neither Entrypoint nor Cmd.\n"
        )
        return
    name = ns + "-app"
    baseline = lab.ports()
    preferred = {
        int(k.split("/")[0])
        for k in (image["Config"].get("ExposedPorts") or {})
        if k.split("/")[0].isdigit()
    }
    cid = (
        lab.docker(
            "create",
            "--name",
            name,
            "--label",
            "zd.campaign=" + ns,
            "--network",
            "container:" + lab.W,
            "--memory",
            "1g",
            "--memory-swap",
            "1g",
            "--cpus",
            "1.5",
            "--pids-limit",
            "240",
            "--cap-drop",
            "ALL",
            "--security-opt",
            "no-new-privileges",
            tag,
        )
        .decode()
        .strip()
    )
    try:
        started = sp.run(["docker", "start", cid], capture_output=True, timeout=30)
        if started.returncode:
            state = json.loads(lab.docker("inspect", cid))[0]["State"]
            detail = state.get("Error", "")
            if not any(
                msg in detail.lower()
                for msg in (
                    "executable file not found",
                    "no such file or directory",
                    "exec format error",
                )
            ):
                raise RuntimeError("Docker runtime could not start the case: " + detail)
            (dest / "startup-error.log").write_text(detail)
            r["outcome"] = "startup-error"
            return
        until = time.monotonic() + 65
        listeners = set()
        while time.monotonic() < until:
            listeners = lab.ports() - baseline
            for port in sorted(listeners, key=lambda x: (x not in preferred, x))[:12]:
                lo = lab.probe(lab.W, "127.0.0.1", port, row)
                cr = lab.probe(lab.P, lab.W, port, row)
                if lo["status"] or cr["status"]:
                    r.update(local=lo, cross=cr, port=port)
                if lo["ok"] and cr["ok"]:
                    r["success"] = True
                    break
            if (
                r["success"]
                or lab.docker("inspect", "--format", "{{.State.Running}}", cid).strip()
                != b"true"
            ):
                break
            time.sleep(0.5)
        r["listeners"] = sorted(listeners)
        r["outcome"] = (
            "http-pass"
            if r["success"]
            else ("http-failed" if r["listeners"] else "startup-no-listener")
        )
    finally:
        with (dest / "runtime.log").open("wb") as f:
            sp.run(
                ["docker", "logs", cid],
                stdout=f,
                stderr=sp.STDOUT,
                check=True,
                timeout=20,
            )
        remove(name, ns)


def case(row, cache, binary, ns, dest, sha):
    dest.mkdir(exist_ok=False, parents=True)
    lab.guard()
    r = {k: row[k] for k in ("name", "repo", "sha", "tree", "path", "probe", "marker")}
    r.update(worker=sha, started=lab.now(), success=False, local=None, cross=None)
    src = cache / "prospects" / row["repo"].lower()
    tag = "localhost/" + ns + "/" + row["name"] + ":case"
    print(lab.now(), "START", row["name"], flush=True)
    lab.docker(
        "run",
        "-d",
        "--name",
        lab.W,
        "--label",
        "zd.campaign=" + ns,
        "--network",
        ns,
        "--user",
        "build",
        "--device",
        "/dev/fuse",
        "--security-opt",
        "seccomp=unconfined",
        "--security-opt",
        "apparmor=unconfined",
        "--memory",
        "4g",
        "--memory-swap",
        "4g",
        "--cpus",
        "1.75",
        "--pids-limit",
        "512",
        "--entrypoint",
        "sleep",
        lab.IMAGE,
        "infinity",
    )
    try:
        nft = configure_builder(binary, ns, src, row)
        before = lab.traffic()
        t = time.monotonic()
        with (dest / "build.log").open("wb") as f:
            proc = sp.Popen(
                [
                    "docker",
                    "exec",
                    "-w",
                    "/tmp",
                    "-e",
                    "APP_DIR=" + row["path"],
                    "-e",
                    "IMAGE_TAG=" + tag,
                    lab.W,
                    "/tmp/measure",
                    "-test.run",
                    "^TestLoopMeasurement$",
                    "-test.timeout",
                    "16m",
                    "-test.v",
                ],
                stdout=f,
                stderr=sp.STDOUT,
            )
            while proc.poll() is None:
                try:
                    proc.wait(3)
                except sp.TimeoutExpired:
                    lab.guard()
                    assert time.monotonic() - t < 1000
        after = lab.traffic()
        r.update(
            worker_seconds=time.monotonic() - t,
            rx_bytes=after[0] - before[0],
            tx_bytes=after[1] - before[1],
        )
        r.update(json.loads(lab.inside("cat", "/tmp/case-result.json")))
        if proc.returncode:
            assert r.get("error")
            r["outcome"] = (
                "prepare-failed" if r["stage"] == "prepare" else "build-failed"
            )
        else:
            assert r["stage"] == "built" and r["archive_bytes"] > 0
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
            image = load_built_image(tag, r["archive"])
            r["image_bytes"] = image["Size"]
            r["image_cmd"] = (image["Config"].get("Entrypoint") or []) + (
                image["Config"].get("Cmd") or []
            )
            try:
                native_smoke(r, row, image, tag, ns, dest)
            finally:
                if (
                    lab.docker("image", "inspect", "--format", "{{.Id}}", tag)
                    .decode()
                    .strip()
                    == image["Id"]
                ):
                    lab.docker("image", "rm", tag, timeout=60)
        r["finished"] = lab.now()
        lab.atomic(dest / "result.json", r)
        print(lab.now(), "DONE", row["name"], r["outcome"], flush=True)
    finally:
        remove(lab.W, ns)


def main(cache, manifest, digest, sha, output):
    if not __debug__:
        raise RuntimeError("safety assertions require normal Python")
    assert re.fullmatch(r"[0-9a-f]{40}", sha) and lab.digest(manifest) == digest
    rows = json.loads(manifest.read_bytes())
    assert (
        len(rows)
        == len({r["repo"].lower() for r in rows})
        == len({r["github_id"] for r in rows})
        == 50
    )
    assert all(
        re.fullmatch(r"[a-z0-9_.-]+--[a-z0-9_.-]+", r["name"]) and r["fork"] is False
        for r in rows
    )
    output.mkdir(exist_ok=False, parents=True)
    lock = (cache / "measure.lock").open("a")
    fcntl.flock(lock, fcntl.LOCK_EX)
    binary = compile_overlay(output, sha)
    lab.atomic(
        output / "identity.json",
        dict(worker=sha, manifest=digest, binary=lab.digest(binary)),
    )
    ns = "zdloop-worker-" + secrets.token_hex(5)
    lab.NS = ns
    lab.W = ns + "-case"
    lab.P = ns + "-probe"
    lab.docker("network", "create", "--label", "zd.campaign=" + ns, ns)
    try:
        lab.docker(
            "run",
            "-d",
            "--name",
            lab.P,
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
            "32",
            "--memory",
            "64m",
            "--entrypoint",
            "sleep",
            lab.IMAGE,
            "infinity",
        )
        try:
            for row in rows:
                case(row, cache, binary, ns, output / row["name"], sha)
        finally:
            remove(lab.P, ns)
    finally:
        net = json.loads(lab.docker("network", "inspect", ns))[0]
        assert net["Labels"].get("zd.campaign") == ns and not net["Containers"]
        lab.docker("network", "rm", ns)
    print(lab.now(), "COMPLETE", flush=True)


if __name__ == "__main__":
    main(
        Path(sys.argv[1]).resolve(),
        Path(sys.argv[2]).resolve(),
        sys.argv[3],
        sys.argv[4],
        Path(sys.argv[5]).resolve(),
    )
