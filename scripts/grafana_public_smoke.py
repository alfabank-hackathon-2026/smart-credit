"""Check the public Grafana route without credentials or state changes."""

import argparse
import json
import re
import ssl
from urllib.error import HTTPError
from urllib.parse import urljoin, urlsplit
from urllib.request import Request, urlopen


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--url", required=True, help="Public Grafana URL, including its subpath")
    parser.add_argument("--insecure", action="store_true", help="Accept the demo server's self-signed certificate")
    args = parser.parse_args()
    base = args.url.rstrip("/") + "/"
    if urlsplit(base).scheme != "https":
        parser.error("Use the public HTTPS URL")
    context = ssl._create_unverified_context() if args.insecure else ssl.create_default_context()

    def get(path):
        request = Request(urljoin(base, path), headers={"User-Agent": "smart-credit-grafana-smoke"})
        try:
            response = urlopen(request, context=context, timeout=15)
        except HTTPError as error:
            response = error
        with response:
            return response.status, response.headers, response.read(1024 * 1024)

    status, _, body = get("api/health")
    if status != 200:
        raise SystemExit(f"Grafana health returned HTTP {status}")
    try:
        health = json.loads(body)
    except ValueError:
        raise SystemExit("The public health URL did not return Grafana JSON") from None
    if health.get("database") != "ok" or not health.get("version"):
        raise SystemExit("Grafana is not ready")

    status, _, body = get("login")
    html = body.decode("utf-8")
    subpath = urlsplit(base).path
    if status != 200 or "grafanaBootData" not in html or f'<base href="{subpath}"' not in html:
        raise SystemExit("Grafana login page or its public base path is incorrect")
    scripts = re.findall(r'<script\b[^>]*\bsrc="([^"]+)"', html)
    asset = next((src for src in scripts if "public/build/" in src), None)
    if not asset or urlsplit(urljoin(base, asset)).netloc != urlsplit(base).netloc:
        raise SystemExit("No same-origin Grafana JavaScript asset found")
    status, headers, _ = get(asset)
    if status != 200 or "javascript" not in headers.get("Content-Type", ""):
        raise SystemExit("Grafana JavaScript is not served through the public subpath")

    status, _, _ = get("api/search")
    if status != 401:
        raise SystemExit(f"Unauthenticated dashboard search must return 401, received {status}")
    print(json.dumps({"url": base, "version": health["version"], "health": "ok",
                      "login": "ok", "assets": "ok", "authentication": "required"}))


if __name__ == "__main__":
    main()
