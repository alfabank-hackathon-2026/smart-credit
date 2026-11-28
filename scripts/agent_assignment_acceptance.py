"""Exercise an explicitly selected synthetic draft over the same HTTPS entry as the cabinets.

Set AGENT_TEST_DRAFT_ID, CLIENT_TEST_TOKEN and AGENT_TEST_TOKENS (JSON list of
distinct agent access tokens). Supply PUBLIC_CA_FILE for a private CA.
"""
import json
import os
import ssl
from urllib.error import HTTPError
from urllib.parse import urlencode
from urllib.request import HTTPSHandler, HTTPRedirectHandler, ProxyHandler, Request, build_opener
from uuid import UUID

if __package__:
    from .client_servicing_smoke import headers, wait
else:
    from client_servicing_smoke import headers, wait


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, hdrs, newurl):
        return None


def main():
    base = os.environ.get("PUBLIC_URL", "https://localhost:8443").rstrip("/")
    if not base.startswith("https://"):
        raise ValueError("PUBLIC_URL must use HTTPS")
    client = os.environ["CLIENT_TEST_TOKEN"]
    agents = json.loads(os.environ["AGENT_TEST_TOKENS"])
    draft_id = str(UUID(os.environ["AGENT_TEST_DRAFT_ID"]))
    opener = build_opener(NoRedirect(), ProxyHandler({}), HTTPSHandler(
        context=ssl.create_default_context(cafile=os.environ.get("PUBLIC_CA_FILE"))))

    def api(method, path, token, body=None, version=None, expected=200):
        extra = headers(version) if method == "POST" else {}
        req = Request(base + path, method=method, data=json.dumps(body).encode() if body is not None else None,
                      headers={**extra, "Content-Type": "application/json", "Authorization": "Bearer " + token})
        try:
            res = opener.open(req, timeout=10)
        except HTTPError as error:
            res = error
        with res:
            if res.status != expected:
                raise RuntimeError(f"{method} {path.split('?')[0]} returned {res.status}, expected {expected}")
            return json.load(res) if expected < 400 else None

    identities = [api("GET", "/api/auth/me", token) for token in agents]
    if len({user["id"] for user in identities}) < 2 or any(user["role"] != "AGENT" for user in identities):
        raise ValueError("At least two distinct authenticated agents are required")
    draft = api("GET", "/api/client/applications/" + draft_id, client)
    if draft["status"] != "DRAFT":
        raise ValueError("Select a synthetic draft")
    request = api("POST", "/api/client/assistance-requests", client, {
        "application_id": draft_id, "expected_application_version": draft["version"], "consent_version": 1,
    }, expected=201)
    assistance = request["assistance_id"]
    client_path = "/api/client/assistances/" + assistance

    def find_offer():
        for token in agents:
            query = {"limit": 50, "skip_revoked": "true"}
            while True:
                page = api("GET", "/api/agent/assignments?" + urlencode(query), token)
                for item in page["items"]:
                    if item["assistance_id"] == assistance and item["status"] == "OFFERED":
                        return token, item
                if not page.get("next_cursor"):
                    break
                query["cursor"] = page["next_cursor"]
        return None

    try:
        token, assignment = wait(find_offer, bool, "offer to one of the configured agents")
        path = "/api/agent/assignments/" + assignment["assignment_id"]
        api("POST", path + "/accept", token, version=assignment["assignment_version"], expected=202)
        wait(lambda: api("GET", path, token), lambda value: value["status"] == "ACTIVE", "grant activation")
        workspace = api("GET", path + "/workspace", token)
        if workspace["application"]["id"] != draft_id or workspace["assistance"]["assistance_id"] != assistance:
            raise AssertionError("Workspace scope mismatch")
        for other, who in zip(agents, identities):
            if who["id"] != assignment["agent_id"]:
                api("GET", path + "/workspace", other, expected=404)
        amount = {"amount_kopecks": 160_000_000, "currency": "RUB"}
        package = api("POST", path + "/workspace/packages", token, {
            "base_application_version": draft["version"], "context": "SUBMISSION",
            "patch": {"amount": amount}, "document_ids": [],
        }, version=draft["version"])
        note = "Уточните предложенную сумму"
        api("POST", client_path + "/workspace/package-review", client, {
            "action": "REJECT", "comment": note, "change_set_id": package["id"],
            "change_set_version": package["version"], "application_version": draft["version"],
        }, version=package["version"])
        returned = api("GET", path + "/workspace", token)["change_set"]
        if returned["id"] != package["id"] or returned["status"] != "REJECTED" or returned["comment"] != note:
            raise AssertionError("Agent did not receive the returned package and client comment")
        actual = api("GET", "/api/client/applications/" + draft_id, client)
        if actual["version"] != draft["version"]:
            raise AssertionError("Unapproved package changed the draft")
    finally:
        current = api("GET", client_path, client)
        api("POST", client_path + "/cancel", client, version=current["request_version"])
    api("GET", path + "/workspace", token, expected=404)
    print(f"PASS draft={draft_id} assistance={assistance} assignment={assignment['assignment_id']}")


if __name__ == "__main__":
    main()
