"""Prepare the local web demo's login credentials outside the static document root."""
import json
import os
from pathlib import Path
from tempfile import NamedTemporaryFile


def main():
    identity = Path(".data/demo-agent-identity")
    accounts = {}
    for catalogue in ("companies.json", "servicing.json"):
        profiles = json.loads((Path("pkg/demodata") / catalogue).read_text())
        accounts.update({profile["email"]: os.environ["AUTH_DEV_CLIENT_PASSWORD"] for profile in profiles})
    accounts["analyst@smart-credit.test"] = os.environ["AUTH_DEV_ANALYST_PASSWORD"]
    accounts["admin@smart-credit.test"] = os.environ["AUTH_DEV_ADMIN_PASSWORD"]
    accounts["agent@smart-credit.test"] = (
        os.environ.get("AUTH_DEV_AGENT_PASSWORD") or (identity / "password").read_text().rstrip("\n")
    )
    for email in ("colleague@smart-credit.test", "other-agency@smart-credit.test"):
        accounts[email] = accounts["agent@smart-credit.test"]
    directory = identity / "web-login"
    directory.mkdir(mode=0o700, exist_ok=True)
    with NamedTemporaryFile(mode="w", dir=directory, delete=False) as tmp:
        json.dump(accounts, tmp)
    os.replace(tmp.name, directory / "accounts.json")


if __name__ == "__main__":
    main()
