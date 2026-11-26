#!/usr/bin/env python3
"""Exercise the same auth/session endpoints used by the browser, without logging secrets."""
import http.cookiejar
import json
import os
from pathlib import Path
import ssl
import time
from urllib.error import HTTPError
from urllib.request import HTTPCookieProcessor, HTTPSHandler, ProxyHandler, Request, build_opener

ROOT = Path(os.environ.get("DEPLOY_ROOT", "/opt/smart-credit"))
BASE = os.environ.get("PUBLIC_URL", "https://185.149.147.246")


class SmokeCheckError(RuntimeError):
    pass


class GatewayUnavailable(SmokeCheckError):
    pass


def open_checked(opener, request, label, expected=200):
    try:
        response = opener.open(request, timeout=30)
    except HTTPError as error:
        response = error
    if response.status == expected:
        return response
    status = response.status
    response.close()
    error_type = GatewayUnavailable if status in (502, 503, 504) else SmokeCheckError
    raise error_type(f"{label}: HTTP {status}, expected {expected}")


def run():
    settings = dict(line.split("=", 1) for line in (ROOT / "shared/runtime.env").read_text().splitlines()
                    if line and not line.startswith("#") and "=" in line)
    handlers = []
    if ca_file := os.environ.get("PUBLIC_CA_FILE"):
        handlers = [ProxyHandler({}), HTTPSHandler(context=ssl.create_default_context(cafile=ca_file))]
        with open_checked(build_opener(*handlers), BASE + "/api/agent/assignments", "agent gateway", 401):
            pass
        with open_checked(build_opener(*handlers), BASE + "/cabinet", "GET /cabinet") as response:
            if response.headers.get_content_type() != "text/html":
                raise SmokeCheckError("GET /cabinet did not return HTML")
    accounts = [("client", "CLIENT"), ("analyst", "ANALYST"), ("admin", "ADMIN"),
                ("ip", "CLIENT"), ("closing", "CLIENT")]
    for name, role in accounts:
        jar = http.cookiejar.CookieJar()
        opener = build_opener(*handlers, HTTPCookieProcessor(jar))

        def api(method, path, body=None, token=None, expected=200):
            headers = {"Content-Type": "application/json"}
            if token:
                headers["Authorization"] = "Bearer " + token
            request = Request(BASE + path, method=method, headers=headers,
                              data=None if body is None else json.dumps(body).encode())
            with open_checked(opener, request, f"{name}: {method} {path}", expected) as response:
                data = response.read()
            return json.loads(data) if data else None

        token = api("POST", "/api/auth/login", {"email": name + "@smart-credit.test",
                    "password": settings["AUTH_DEV_" + role + "_PASSWORD"]})["access_token"]
        assert api("GET", "/api/auth/me", token=token)["role"] == role
        cookies = list(jar)
        assert cookies and all(c.secure and c.has_nonstandard_attr("HttpOnly") for c in cookies)
        assert all(c.get_nonstandard_attr("SameSite", "").lower() in ("lax", "strict") for c in cookies)
        token = api("POST", "/api/auth/refresh")["access_token"]
        assert api("GET", "/api/auth/me", token=token)["role"] == role
        path = "/api/client/products" if role == "CLIENT" else "/api/backoffice/applications"
        api("GET", path, token=token)
        api("POST", "/api/auth/logout", expected=204)
        api("POST", "/api/auth/refresh", expected=401)
        print(f"{name}: login, role, secure cookie, refresh, protected API, logout PASS", flush=True)
    print("Authorization smoke: PASS", flush=True)


def run_with_retries():
    for attempt in range(1, 4):
        try:
            run()
            return
        except GatewayUnavailable as error:
            if attempt == 3:
                raise
            print(f"Authorization smoke: {error}; retrying", flush=True)
            time.sleep(2)


if __name__ == "__main__":
    try:
        run_with_retries()
    except SmokeCheckError as error:
        print(f"Authorization smoke: FAIL ({error})", flush=True)
        raise SystemExit(1)
    except Exception as error:
        print(f"Authorization smoke: FAIL ({type(error).__name__})", flush=True)
        raise SystemExit(1)
