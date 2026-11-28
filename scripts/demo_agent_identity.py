"""Prepare persistent credentials for the local Compose demo."""
import fcntl
import os
from pathlib import Path
import secrets
import sys
from tempfile import NamedTemporaryFile

from deploy.server.deploy import ensure_agent_identity


def prepare(directory):
    directory.parent.mkdir(parents=True, exist_ok=True)
    lock = os.open(directory.parent, os.O_RDONLY)
    try:
        fcntl.flock(lock, fcntl.LOCK_EX)
        ensure_agent_identity(directory)
        ensure_agent_identity(directory / "client-service")
        password = directory / "password"
        if not os.environ.get("AUTH_DEV_AGENT_PASSWORD") and not password.exists():
            with NamedTemporaryFile(mode="w", dir=directory, delete=False) as tmp:
                tmp.write(secrets.token_urlsafe(32) + "\n")
            os.replace(tmp.name, password)
    finally:
        os.close(lock)


if __name__ == "__main__":
    prepare(Path(sys.argv[1]))
