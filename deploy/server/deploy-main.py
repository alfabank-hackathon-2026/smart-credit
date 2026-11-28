#!/usr/bin/python3 -I
"""Deploy a verified main revision using a short-lived GitHub Actions token."""

import base64
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import urllib.request


REPO = "alfabank-hackathon-2026/smart-credit"
ROOT = Path("/opt/smart-credit-final")
CI_WORKFLOWS = {
    f".github/workflows/{name}.yml"
    for name in ("agent", "assistant", "auth", "bank", "client", "scoring", "web")
}


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def deploy(sha, token):
    client = urllib.request.build_opener(NoRedirect())

    def github(path):
        request = urllib.request.Request(
            f"https://api.github.com/repos/{REPO}/{path}",
            headers={"Authorization": f"Bearer {token}", "Accept": "application/vnd.github+json"},
        )
        with client.open(request, timeout=15) as response:
            return json.load(response)

    def main_sha():
        return github("git/ref/heads/main")["object"]["sha"]

    if main_sha() != sha:
        print("A newer revision is on main.")
        return
    state = json.loads((ROOT / "deploy-state.json").read_text())
    if state.get("active_sha") == sha and state.get("status") == "healthy":
        print("This revision is already active and healthy.")
        return

    data = github(f"actions/runs?branch=main&event=push&head_sha={sha}&per_page=100")
    checks = {}
    for run in sorted(data["workflow_runs"], key=lambda run: run["id"], reverse=True):
        if run["path"] in CI_WORKFLOWS:
            checks.setdefault(run["path"], run["conclusion"])
    if data["total_count"] > 100 or not checks or any(value != "success" for value in checks.values()):
        print("Waiting for successful CI checks on main.")
        return

    env = {"PATH": "/usr/bin:/bin", "HOME": "/root", "GIT_CONFIG_NOSYSTEM": "1",
           "GIT_CONFIG_GLOBAL": "/dev/null", "GIT_TERMINAL_PROMPT": "0"}
    basic_auth = base64.b64encode(f"x-access-token:{token}".encode()).decode()
    git_env = {**env, "GIT_CONFIG_COUNT": "2",
               "GIT_CONFIG_KEY_0": "http.extraHeader", "GIT_CONFIG_VALUE_0": f"Authorization: Basic {basic_auth}",
               "GIT_CONFIG_KEY_1": "http.followRedirects", "GIT_CONFIG_VALUE_1": "false"}
    with tempfile.TemporaryDirectory(prefix="smart-credit-git-", dir=ROOT) as git_dir:
        git = ["/usr/bin/git", "-C", git_dir]
        subprocess.run(git + ["init", "--bare", "--quiet"], env=env, check=True, timeout=15)
        subprocess.run(
            git + ["fetch", "--quiet", "--depth=1", "--no-tags", "--no-recurse-submodules",
                   f"https://github.com/{REPO}.git", "refs/heads/main"],
            env=git_env, check=True, timeout=120,
        )
        fetched = subprocess.check_output(git + ["rev-parse", "FETCH_HEAD"], env=env, text=True, timeout=15).strip()
        if fetched != sha or main_sha() != sha:
            print("A newer revision is on main.")
            return

        with tempfile.TemporaryFile(dir=ROOT) as archive:
            subprocess.run(git + ["archive", "--format=tar", sha], env=env, stdout=archive, check=True, timeout=60)
            archive.seek(0)
            subprocess.run(
                ["/usr/bin/python3", str(ROOT / "deployer/receive.py"), "--final"],
                env={**env, "SSH_ORIGINAL_COMMAND": f"deploy {sha}"}, stdin=archive, check=True,
            )
    state = json.loads((ROOT / "deploy-state.json").read_text())
    if state.get("active_sha") != sha or state.get("status") != "healthy":
        raise RuntimeError("The requested revision did not become active and healthy.")


def main():
    os.umask(0o077)
    sha = sys.stdin.readline(42).strip()
    token = sys.stdin.readline(513).strip()
    if not re.fullmatch(r"[0-9a-f]{40}", sha) or not re.fullmatch(r"[A-Za-z0-9_.-]{20,512}", token):
        raise SystemExit("Expected a commit SHA and GitHub Actions token.")
    deploy(sha, token)


if __name__ == "__main__":
    main()
