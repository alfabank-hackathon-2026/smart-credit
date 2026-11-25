"""Verify actual nginx routing in a disposable Compose project, without business databases."""

import json
from http.client import HTTPException
from pathlib import Path
import subprocess
import tempfile
import time
from urllib.error import HTTPError, URLError
from urllib.request import Request, urlopen
import uuid


ROOT = Path(__file__).resolve().parents[1]
IMAGE = "nginx:1.30.6-alpine"


def main():
    project = "smart-credit-gateway-smoke-" + uuid.uuid4().hex[:12]
    with tempfile.TemporaryDirectory(prefix=project) as directory:
        temporary = Path(directory)
        services = {}
        for name in ("auth", "client-service", "bank-service", "agent-service", "swagger-ui"):
            config = temporary / (name + ".conf")
            config.write_text(
                "events {}\nhttp { server { listen 8080;\n"
                'add_header X-Received-Authorization $http_authorization always;\n'
                'add_header X-Received-Idempotency-Key $http_idempotency_key always;\n'
                'add_header Set-Cookie "refresh=smoke; Path=/api/auth; HttpOnly; SameSite=Strict" always;\n'
                'location / { default_type application/json; return 200 '
                + "'{\"service\":\"" + name + '\",\"path\":\"$uri\",'
                + '\"method\":\"$request_method\",\"query\":\"$args\"}' + "'; }\n} }\n"
            )
            services[name] = {"image": IMAGE, "volumes": [f"{config}:/etc/nginx/nginx.conf:ro"]}
        for name, source in (("client-gateway", "client.conf"), ("backoffice-gateway", "backoffice.conf"), ("agent-gateway", "agent.conf")):
            config = ROOT / "deploy/nginx" / source
            if name == "agent-gateway":
                replacement = temporary / "agent.conf"
                replacement.write_text(config.read_text().replace("host.docker.internal:8084", "agent-service:8080 resolve"))
                config = replacement
            services[name] = {
                "image": IMAGE, "ports": ["127.0.0.1::8080"],
                "volumes": [f"{config}:/etc/nginx/nginx.conf:ro"],
            }
        index = temporary / "index.html"
        index.write_text("gateway smoke application")
        services["web"] = {
            "image": IMAGE, "ports": ["127.0.0.1::8080"],
            "volumes": [f"{ROOT / 'deploy/nginx/web.conf'}:/etc/nginx/nginx.conf:ro",
                        f"{index}:/usr/share/nginx/html/index.html:ro"],
        }
        swagger_config = ROOT / "deploy/nginx/swagger.conf"
        services["docs"] = {
            "image": "docker.swagger.io/swaggerapi/swagger-ui:v5.33.1",
            "ports": ["127.0.0.1::8080"],
            "volumes": [f"{swagger_config}:/etc/nginx/nginx.conf:ro",
                        f"{ROOT / 'api'}:/usr/share/nginx/html/api:ro"],
        }
        compose_file = temporary / "compose.json"
        compose_file.write_text(json.dumps({"services": services}))
        compose = ["docker", "compose", "--project-name", project, "-f", str(compose_file)]

        def run(args):
            result = subprocess.run(args, text=True, capture_output=True, timeout=120)
            if result.returncode:
                raise RuntimeError(result.stderr[-3000:])
            return result.stdout.strip()

        def request(base, path, want, method="GET"):
            headers = {"Authorization": "Bearer smoke-token"}
            if method == "POST":
                headers["Idempotency-Key"] = "smoke-operation"
            req = Request(base + path, method=method, headers=headers)
            try:
                response = urlopen(req, timeout=5)
            except HTTPError as error:
                response = error
            body = response.read()
            assert response.status == want, f"{base}{path}: {response.status}, want {want}"
            return body, response.headers

        def routes(base, actor):
            prefix = actor
            backend = {"client": "client-service", "backoffice": "bank-service", "agent": "agent-service"}[actor]
            resource = "assignments" if actor == "agent" else "applications"
            body, headers = request(base, f"/api/{prefix}/{resource}?limit=3", 200)
            assert json.loads(body) == {"service": backend, "path": f"/{prefix}/{resource}",
                                        "method": "GET", "query": "limit=3"}
            assert headers["X-Received-Authorization"] == "Bearer smoke-token"
            body, headers = request(base, "/api/auth/refresh", 200, "POST")
            assert json.loads(body)["path"] == "/auth/refresh"
            assert headers["X-Received-Idempotency-Key"] == "smoke-operation"
            assert headers["Set-Cookie"] == "refresh=smoke; Path=/api/auth; HttpOnly; SameSite=Strict"
            body, _ = request(base, "/api/.well-known/jwks.json", 200)
            assert json.loads(body)["service"] == "auth"
            for path in ("/internal/auth/readyz", "/internal/client/applications/a/documents/b/content",
                         "/internal/bank/healthz", "/healthz", "/readyz", "/docs/",
                         "/api/auth/admin", "/api/.well-known/unknown", "/api/unknown"):
                request(base, path, 404)
            for other in ("client", "backoffice", "agent"):
                if other != actor:
                    request(base, f"/api/{other}/applications", 404)

        try:
            run(compose + ["up", "-d"])
            bases = {}
            for name in ("client-gateway", "backoffice-gateway", "agent-gateway", "web"):
                port = run(compose + ["port", name, "8080"]).rsplit(":", 1)[1]
                bases[name] = "http://127.0.0.1:" + port
                for attempt in range(50):
                    try:
                        request(bases[name], "/gateway/healthz" if name != "web" else "/healthz", 204)
                        break
                    except (URLError, HTTPException, OSError, AssertionError):
                        if attempt == 49:
                            raise
                        time.sleep(0.1)
                run(compose + ["exec", "-T", name, "nginx", "-t"])
                probes = (["/api/.well-known/jwks.json", "/api/client/products"] if name == "client-gateway"
                          else ["/api/.well-known/jwks.json", "/api/backoffice/products"]
                          if name == "backoffice-gateway" else [])
                for path in probes:
                    for attempt in range(50):
                        try:
                            request(bases[name], path, 200)
                            break
                        except (URLError, HTTPException, OSError, AssertionError):
                            if attempt == 49:
                                raise
                            time.sleep(0.1)
            routes(bases["client-gateway"], "client")
            routes(bases["backoffice-gateway"], "backoffice")
            routes(bases["agent-gateway"], "agent")
            request(bases["agent-gateway"], "/internal/client/assistances/a/check-access", 404, "POST")
            port = run(compose + ["port", "docs", "8080"]).rsplit(":", 1)[1]
            bases["docs"] = "http://127.0.0.1:" + port
            run(compose + ["exec", "-T", "docs", "nginx", "-t"])
            for prefix, backend in (("client", "client-service"), ("backoffice", "bank-service")):
                for name in ("web", "docs"):
                    body, _ = request(bases[name], f"/api/{prefix}/applications", 200)
                    assert json.loads(body)["service"] == backend
            for name in ("web", "docs"):
                for path in ("/internal/auth/readyz", "/api/internal/client/readyz", "/api/auth/admin"):
                    request(bases[name], path, 404)
            body, headers = request(bases["docs"], "/api/agent/assignments?status=OFFERED&limit=1", 200)
            agent = json.loads(body)
            assert agent["service"] == "agent-service" and agent["path"] == "/agent/assignments"
            assert agent["query"] == "status=OFFERED&limit=1"
            assert headers.get("X-Received-Authorization") == "Bearer smoke-token"
            body, _ = request(bases["docs"], "/api/agent.yaml", 200)
            assert b"listAgentAssignments" in body
            body, _ = request(bases["docs"], "/api/assistance-common.yaml", 200)
            assert b"AccessDecision:" in body
            body, _ = request(bases["docs"], "/api/client.yaml", 200)
            assert b"openapi:" in body
            body, _ = request(bases["web"], "/bank/cases/example", 200)
            assert body == b"gateway smoke application"
            print("PASS: nginx configuration, actor boundaries, internal paths, auth/JWKS, cookies, headers, web/Swagger routing")
        finally:
            subprocess.run(compose + ["down", "--volumes", "--remove-orphans"],
                           check=True, capture_output=True, timeout=60)


if __name__ == "__main__":
    main()
