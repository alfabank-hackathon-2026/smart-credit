#!/usr/bin/env python3
"""Forced SSH command for GitHub Actions: accepts one bounded source archive."""
import argparse
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile

parser = argparse.ArgumentParser()
parser.add_argument("--final", action="store_true", help="Deploy the isolated final Compose project")
final = parser.parse_args().final
root = Path("/opt/smart-credit-final" if final else "/opt/smart-credit")
os.umask(0o077)
match = re.fullmatch(r"deploy ([0-9a-f]{40})", os.environ.get("SSH_ORIGINAL_COMMAND", ""))
if not match:
    print("Only 'deploy <commit SHA>' is permitted.")
    raise SystemExit(1)
sha = match.group(1)
if final:
    current = root / "current"
    if not ((root / "final-project").is_file() and current.is_symlink() and current.is_dir()):
        raise SystemExit("Complete the first final deployment before enabling GitHub Actions.")

incoming = root / "incoming"
incoming.mkdir(mode=0o700, exist_ok=True)
archive = tempfile.NamedTemporaryFile(prefix=sha + "-", suffix=".tar", dir=incoming, delete=False)
archive_path = Path(archive.name)
try:
    with archive:
        size = 0
        while chunk := sys.stdin.buffer.read(1024 * 1024):
            size += len(chunk)
            if size > 100 * 1024 * 1024:
                raise SystemExit("Source archive exceeds 100 MiB.")
            archive.write(chunk)

    deploy = ["/usr/bin/python3", str(root / "deployer/deploy.py"),
              "--archive", str(archive_path), "--sha", sha, "--retry"]
    unit = [
        "systemd-run", "--quiet", "--wait", "--collect",
        "--unit=" + root.name + "-deploy-" + sha[:12] + "-" + str(os.getpid()),
        "--property=UMask=0077",
        "--property=RuntimeMaxSec=" + ("60min" if final else "30min"),
    ]
    if final:
        unit += ["--setenv=DEPLOY_ROOT=" + str(root), "/usr/bin/flock", "-n", str(root / "publish.lock")]
        deploy.append("--final")

    result = subprocess.run(unit + deploy)
    state_file = root / "deploy-state.json"
    if state_file.exists():
        state = json.loads(state_file.read_text())
        print("Deployment status: " + state.get("status", "unknown"), flush=True)
        print("Active revision: " + state.get("active_sha", "unknown"), flush=True)
        print("Server log: " + state.get("log", "unknown"), flush=True)
    raise SystemExit(result.returncode)
finally:
    archive_path.unlink(missing_ok=True)
