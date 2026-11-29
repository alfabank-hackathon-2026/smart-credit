#!/usr/bin/env python3
"""Single-host main deployment. Infrastructure and secrets live outside Git."""
import fcntl
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import secrets
import shlex
import shutil
import subprocess
import sys
import tarfile
import tempfile
import time

ROOT = Path(os.environ.get("DEPLOY_ROOT", "/opt/smart-credit"))
SHARED = ROOT / "shared"
INSTALL = ROOT / "deployer"
STATE = ROOT / "deploy-state.json"
DATABASES = ("auth", "client", "bank")
FINAL_PROJECT = "smart-credit-final"
FINAL_URL = "https://localhost:8443"
settings = {}
logfile = None


def atomic(path, data, mode=0o600):
    temp = path.with_name(path.name + ".tmp")
    temp.write_text(data)
    temp.chmod(mode)
    temp.replace(path)


def read_env(path):
    result = {}
    for line in path.read_text().splitlines():
        if not line.strip() or line.lstrip().startswith("#"):
            continue
        key, value = line.split("=", 1)
        if not re.fullmatch(r"[A-Z][A-Z0-9_]*", key):
            raise RuntimeError("Unsupported environment syntax")
        result[key] = value
    return result


def redact(value):
    for key, secret in settings.items():
        if secret and any(word in key for word in ("PASSWORD", "TOKEN", "SECRET", "API_KEY", "ACCESS_KEY", "DATABASE_URL")):
            value = value.replace(secret, "[REDACTED]")
    return value


def run(args, cwd=None, env=None, timeout=1200, quiet=False, stdin=None):
    result = subprocess.run([str(a) for a in args], cwd=cwd, env=env, text=True,
                            stdin=stdin, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=timeout)
    output = redact(result.stdout)
    if logfile and not quiet:
        with logfile.open("a") as stream:
            stream.write(output)
    if result.returncode:
        log_location = f"; see {logfile}" if logfile else ""
        raise RuntimeError(f"{Path(str(args[0])).name} exited with code {result.returncode}{log_location}")
    return result.stdout.strip()


def phase(message):
    print(message, flush=True)
    if logfile:
        with logfile.open("a") as stream:
            stream.write(message + "\n")


def extract_source(archive, release, sha):
    with tarfile.open(archive) as source:
        if source.pax_headers.get("comment") != sha:
            raise RuntimeError("Archive revision does not match deployment revision")
        previous_mask = os.umask(0o022)
        try:
            source.extractall(release, filter="data")
        finally:
            os.umask(previous_mask)


def apply_patches(release, patches):
    previous_mask = os.umask(0o022)
    try:
        for patch in sorted(patches):
            reverse = subprocess.run(["git", "apply", "--reverse", "--check", str(patch)], cwd=release,
                                     stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            if reverse.returncode == 0:
                continue
            run(["git", "apply", "--check", patch], cwd=release)
            run(["git", "apply", patch], cwd=release)
    finally:
        os.umask(previous_mask)


def ensure_agent_identity(directory):
    # Only the individual files are bind-mounted. The host directory stays root-only.
    if not directory.exists():
        with tempfile.TemporaryDirectory(dir=directory.parent) as temporary:
            pair = Path(temporary) / "pair"
            pair.mkdir(mode=0o700)
            private, public = pair / "private.pem", pair / "public.pem"
            run(["openssl", "genpkey", "-algorithm", "RSA", "-pkeyopt", "rsa_keygen_bits:3072",
                 "-out", private], quiet=True)
            run(["openssl", "pkey", "-in", private, "-pubout", "-out", public], quiet=True)
            for path in (private, public):
                path.chmod(0o444)
            pair.rename(directory)
    public = directory / "public.pem"
    derived = run(["openssl", "pkey", "-in", directory / "private.pem", "-pubout"], quiet=True)
    if derived != public.read_text().strip():
        raise RuntimeError("Agent delegation keys do not match")


def merge_env(release, final=False):
    global settings
    existing = read_env(SHARED / "runtime.env")
    defaults = read_env(release / ".env.example")
    settings = defaults | existing
    if "CLIENT_S3_ACCESS_KEY" in defaults:
        settings.update(s3_credentials(defaults, existing))
    required = ["POSTGRES_SUPERUSER_PASSWORD", "AUTH_DB_PASSWORD", "CLIENT_DB_PASSWORD", "BANK_DB_PASSWORD",
                "AUTH_DEV_CLIENT_PASSWORD", "AUTH_DEV_ANALYST_PASSWORD", "AUTH_DEV_ADMIN_PASSWORD"]
    if final:
        ensure_agent_identity(SHARED / "agent-identity")
        ensure_agent_identity(SHARED / "client-partner-identity")
        signing_path = settings.get("AGENT_SERVICE_JWT_PRIVATE_KEY_PATH")
        verification_path = settings.get("CLIENT_AGENT_SERVICE_JWT_PUBLIC_KEY_PATH")
        if not signing_path and not verification_path:
            settings.update(AGENT_SERVICE_JWT_PRIVATE_KEY_PATH="/run/agent-delegation-private.pem",
                            CLIENT_AGENT_SERVICE_JWT_PUBLIC_KEY_PATH="/run/agent-delegation-public.pem",
                            AGENT_SERVICE_JWT_KEY_ID="agent-final",
                            CLIENT_AGENT_SERVICE_JWT_KEY_ID="agent-final")
        elif not signing_path or not verification_path:
            raise RuntimeError("Incomplete agent delegation configuration")
        required.extend(("AGENT_DB_PASSWORD", "OBS_GRAFANA_PASSWORD"))
    for key in required:
        if not existing.get(key) or existing[key] == defaults.get(key):
            raise RuntimeError(f"Missing or unsafe server secret: {key}")
    if settings.get("AUTH_REFRESH_COOKIE_SECURE") != "true":
        raise RuntimeError("HTTPS requires AUTH_REFRESH_COOKIE_SECURE=true")
    if settings.get("OLLAMA_MODEL") != "qwen2.5:7b":
        raise RuntimeError("This deployment requires qwen2.5:7b")
    for database in (*DATABASES, "agent") if final else DATABASES:
        prefix = database.upper()
        settings[prefix + "_DATABASE_URL"] = (
            f"postgres://{database}_user:{settings[prefix + '_DB_PASSWORD']}@postgres:5432/{database}_db?sslmode=disable")
    atomic(SHARED / "runtime.env", "".join(f"{key}={value}\n" for key, value in settings.items()))


def s3_credentials(defaults, existing):
    keys = ("CLIENT_S3_ACCESS_KEY", "CLIENT_S3_SECRET_KEY")
    default_endpoint = defaults.get("CLIENT_S3_ENDPOINT", "http://minio:9000")
    endpoint = existing.get("CLIENT_S3_ENDPOINT", default_endpoint)
    if not any(existing.get(key) for key in keys):
        if endpoint != default_endpoint:
            raise RuntimeError("External S3 requires explicit credentials")
        return {keys[0]: "sc-" + secrets.token_hex(8), keys[1]: secrets.token_hex(32)}
    if any(not existing.get(key) or existing[key] == defaults.get(key) for key in keys):
        raise RuntimeError("Incomplete or unsafe S3 credentials in runtime.env")
    return {key: existing[key] for key in keys}


def initialize_final():
    marker = ROOT / "final-project"
    if not marker.exists():
        if (ROOT / "current").is_symlink() or STATE.exists() or (SHARED / "runtime.env").exists():
            raise RuntimeError("Final deployment requires its own unused deployment root")
        label = "label=com.docker.compose.project=" + FINAL_PROJECT
        if run(["docker", "ps", "-aq", "--filter", label]) or run(["docker", "volume", "ls", "-q", "--filter", label]):
            raise RuntimeError("An existing final Compose project requires its original deployment root")
        atomic(marker, FINAL_PROJECT + "\n")
    SHARED.mkdir(exist_ok=True, mode=0o700)
    (ROOT / "releases").mkdir(exist_ok=True, mode=0o700)
    (ROOT / "backups").mkdir(exist_ok=True, mode=0o700)
    if not (SHARED / "runtime.env").exists():
        passwords = ("POSTGRES_SUPERUSER_PASSWORD", "AUTH_DB_PASSWORD", "CLIENT_DB_PASSWORD", "BANK_DB_PASSWORD",
                     "AGENT_DB_PASSWORD", "AUTH_DEV_CLIENT_PASSWORD", "AUTH_DEV_ANALYST_PASSWORD",
                     "AUTH_DEV_ADMIN_PASSWORD", "OBS_GRAFANA_PASSWORD")
        values = {name: secrets.token_hex(24) for name in passwords}
        values.update(AUTH_REFRESH_COOKIE_SECURE="true", OLLAMA_URL="http://ollama:11434",
                      BANK_ASSISTANT_TIMEOUT="70s", ASSISTANT_HELP_TIMEOUT="70s",
                      BANK_HTTP_WRITE_TIMEOUT="90s", CLIENT_HTTP_WRITE_TIMEOUT="90s",
                      APP_ENVIRONMENT="final", OTEL_TRACES_SAMPLER_ARG="0.1")
        atomic(SHARED / "runtime.env", "".join(f"{key}={value}\n" for key, value in values.items()))
    if not (SHARED / "edge.final.conf").exists():
        atomic(SHARED / "edge.final.conf", (INSTALL / "edge.final.conf").read_text(), 0o644)
    if not (SHARED / "tls").exists():
        with tempfile.TemporaryDirectory(dir=SHARED) as temp:
            tls = Path(temp) / "tls"
            tls.mkdir(mode=0o700)
            run(["openssl", "req", "-x509", "-newkey", "rsa:3072", "-nodes", "-days", "365",
                 "-subj", "/CN=localhost", "-addext", "subjectAltName=DNS:localhost,IP:127.0.0.1",
                 "-keyout", tls / "key.pem", "-out", tls / "cert.pem"], quiet=True)
            tls.rename(SHARED / "tls")


def prepare(release, tag, final=False):
    server = release / ".server"
    server.mkdir(mode=0o700)
    apply_patches(release, (SHARED / "qwen-patches").glob("*.patch"))
    merge_env(release, final)
    overlays = [release / "deploy/docker-compose.yml"]
    server_overlays = [("compose.server.yml", "compose.yml")]
    if final:
        overlays.append(release / "deploy/compose.observability.yml")
        server_overlays.append(("compose.final.yml", "final.yml"))
    for source, name in server_overlays:
        overlay = (INSTALL / source).read_text()
        overlay = overlay.replace("${RELEASE_DIR}", str(release)).replace("${RELEASE_TAG}", tag)
        overlay = overlay.replace("${DEPLOY_ROOT}", str(ROOT))
        atomic(server / name, overlay)
        overlays.append(server / name)
    for name, source in (("web", "web.conf"), ("client-gateway", "client.conf"),
                         ("backoffice-gateway", "backoffice.conf")):
        content = (release / "deploy/nginx" / source).read_text()
        content = content.replace("proxy_read_timeout 30s;", "proxy_read_timeout 95s;")
        content = content.replace("proxy_send_timeout 30s;", "proxy_send_timeout 95s;")
        if name == "web":
            content = content.replace("proxy_set_header X-Real-IP $remote_addr;",
                                      "proxy_set_header X-Real-IP $http_x_real_ip;")
            content = content.replace("proxy_set_header X-Forwarded-Proto $scheme;",
                                      "proxy_set_header X-Forwarded-Proto https;")
        atomic(server / (name + ".conf"), content, 0o644)
    project = FINAL_PROJECT if final else "smart-credit"
    command = ["docker", "compose", "--env-file", str(SHARED / "runtime.env"), "-p", project]
    for overlay in overlays:
        command.extend(("-f", str(overlay)))
    version = "export RELEASE_TAG=" + shlex.quote(tag) + "\n"
    if final:
        version += 'export APP_VERSION="$RELEASE_TAG"\n'
    wrapper = "#!/bin/sh\nset -eu\n" + version + "exec " + shlex.join(command) + ' "$@"\n'
    atomic(server / "compose", wrapper, 0o700)
    return server / "compose"


def backup(old_compose, tag, databases=DATABASES, final=False):
    destination = ROOT / "backups" / (time.strftime("%Y%m%dT%H%M%SZ", time.gmtime()) + "-" + tag)
    destination.mkdir(mode=0o700)
    for name in databases:
        database = name + "_db"
        with (destination / (database + ".dump")).open("wb") as stream:
            result = subprocess.run([str(old_compose), "exec", "-T", "postgres", "pg_dump", "-U", "postgres",
                                     "-Fc", database], stdout=stream, stderr=subprocess.PIPE, timeout=120)
        if result.returncode:
            raise RuntimeError("Database backup failed")
        with (destination / (database + ".dump")).open("rb") as stream:
            subprocess.run([str(old_compose), "exec", "-T", "postgres", "pg_restore", "--list"],
                           stdin=stream, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                           check=True, timeout=60)
    shutil.copy2(SHARED / "runtime.env", destination / "runtime.env")
    if final:
        shutil.copytree(SHARED / "agent-identity", destination / "agent-identity")
        shutil.copytree(SHARED / "client-partner-identity", destination / "client-partner-identity")
        for service, name, directory in (("auth", "auth-keys", "auth"), ("client-service", "documents", "documents")):
            archive = destination / (name + ".tar.gz")
            with archive.open("wb") as stream:
                subprocess.run([old_compose, "exec", "-T", service, "tar", "-czf", "-", "-C",
                                "/var/lib/smart-credit/" + directory, "."], stdout=stream,
                               stderr=subprocess.DEVNULL, check=True, timeout=180)
            with tarfile.open(archive) as contents:
                contents.getmembers()
    return str(destination)


def activate(release):
    wrapper = shlex.quote(str(ROOT / "current/.server/compose"))
    atomic(ROOT / "compose", f'#!/bin/sh\nset -eu\nexec {wrapper} "$@"\n', 0o700)
    temporary = ROOT / "current.next"
    temporary.unlink(missing_ok=True)
    temporary.symlink_to(release)
    temporary.replace(ROOT / "current")


def prepare_final_infra(compose, bootstrap):
    if bootstrap:
        phase("Starting PostgreSQL, Kafka and Ollama")
        run([compose, "up", "-d", "--wait", "--wait-timeout", "180", "postgres", "kafka", "ollama"], timeout=300)
    phase("Creating Kafka topics")
    for topic in ("client.events", "bank.events", "client.assistance.events", "agent.events"):
        run([compose, "exec", "-T", "kafka", "/opt/kafka/bin/kafka-topics.sh", "--bootstrap-server", "kafka:19092",
             "--create", "--if-not-exists", "--topic", topic, "--partitions", "1", "--replication-factor", "1"])
    if bootstrap:
        phase("Downloading the Qwen model")
        run([compose, "exec", "-T", "ollama", "ollama", "pull", "qwen2.5:7b"])
        phase("Preparing the JWT signing key")
        run([compose, "run", "--rm", "--no-deps", "-T", "--entrypoint", "sh", "auth", "-ec",
             'test -f "$AUTH_JWT_PRIVATE_KEY_PATH" || exec /usr/local/bin/keygen -out "$AUTH_JWT_PRIVATE_KEY_PATH"'])


def seed_final_demo(compose, release):
    run([compose, "run", "--rm", "--no-deps", "-T", "ops", "dev-seed"])
    with (release / "services/bank-service/seeds/demo.sql").open() as seed:
        run([compose, "exec", "-T", "postgres", "sh", "-ec",
             'PGPASSWORD="$BANK_DB_PASSWORD" exec psql -h 127.0.0.1 -U bank_user -d bank_db -v ON_ERROR_STOP=1'],
            stdin=seed)


def deploy(archive_source, sha, final=False):
    os.umask(0o077)
    with (ROOT / "deploy.lock").open("w") as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError as error:
            raise RuntimeError("Another deployment is running; retry after it completes") from error
        deploy_locked(archive_source, sha, final)


def deploy_locked(archive_source, sha, final):
    global logfile, settings
    if not re.fullmatch(r"[0-9a-f]{40}", sha):
        raise RuntimeError("Invalid source revision")
    if final:
        initialize_final()
    elif (ROOT / "final-project").exists():
        raise RuntimeError("Use --final with the final deployment root")
    settings = read_env(SHARED / "runtime.env")
    logs = ROOT / "deploy-logs"
    logs.mkdir(exist_ok=True, mode=0o700)
    logfile = logs / (time.strftime("%Y%m%dT%H%M%SZ", time.gmtime()) + ".log")
    os.environ["COMPOSE_PARALLEL_LIMIT"] = "2"
    digest = hashlib.sha256()
    if final:
        for name in ("deploy.py", "smoke.py", "compose.server.yml", "compose.final.yml", "ops.Dockerfile"):
            digest.update((INSTALL / name).read_bytes())
    for path in sorted((SHARED / "qwen-patches").glob("*.patch")):
        digest.update(path.read_bytes())
    patch_id = digest.hexdigest()[:8]
    target = sha + ":" + patch_id
    state = json.loads(STATE.read_text()) if STATE.exists() else {}
    if state.get("active_target") == target:
        phase("main unchanged: " + sha[:12])
        return
    if state.get("failed_target") == target and "--retry" not in sys.argv:
        phase("Failed revision held; waiting for new main or manual --retry: " + sha[:12])
        return
    release = ROOT / "releases" / ("main-" + sha[:12] + "-" + str(time.time_ns()))
    release.mkdir(mode=0o700)
    bootstrap = final and not (ROOT / "current").is_symlink()
    databases = (*DATABASES, "agent") if final else DATABASES
    previous = (ROOT / "current").resolve() if not bootstrap else None
    previous_compose = previous / ".server/compose" if previous else None
    if previous_compose and not previous_compose.exists():
        previous_compose = ROOT / "compose-before-autodeploy"
        shutil.copy2(ROOT / "compose", previous_compose)
    changed = False
    state.update(last_attempt=sha, last_attempt_at=time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
                 log=str(logfile), status="deploying")
    atomic(STATE, json.dumps(state, indent=2) + "\n")
    try:
        phase("Preparing main " + sha[:12])
        extract_source(archive_source, release, sha)
        tag = sha[:12] + "-" + patch_id
        compose = prepare(release, tag, final)
        run([compose, "config", "--quiet"])
        if shutil.disk_usage(ROOT).free < 12 * 1024**3:
            raise RuntimeError("Less than 12 GiB disk free; deployment held")
        phase("Building release images; existing services remain available")
        run([compose, "--profile", "tools", "build"])
        phase("Checking Python imports as the images' non-root users")
        run(["docker", "run", "--rm", "--network", "none", "--entrypoint", ".venv/bin/python",
             "smart-credit-scoring:" + tag, "-c", "import smart_credit_scoring.grpc_service"])
        run(["docker", "run", "--rm", "--network", "none", "--entrypoint", ".venv/bin/python",
             "smart-credit-assistant:" + tag, "-c", "import server; import help.service"])
        if previous_compose:
            phase("Backing up the previous release")
            state["backup"] = backup(previous_compose, tag, databases, final)
        if final:
            prepare_final_infra(compose, bootstrap)
        phase("Applying forward migrations")
        for name in databases:
            run([compose, "run", "--rm", "--no-deps", "-T", "ops", "sh", "-ec",
                 f'exec goose -dir /migrations/{name} postgres "${name.upper()}_DATABASE_URL" up'])
        if bootstrap:
            phase("Loading synthetic demo accounts and bank data")
            seed_final_demo(compose, release)
        phase("Switching services and waiting for health checks")
        changed = True
        run([compose, "up", "-d", "--no-build", "--wait", "--wait-timeout", "180"], timeout=300)
        run([compose, "exec", "-T", "edge", "nginx", "-t"])
        smoke_env = None
        if final:
            smoke_env = {**os.environ, "DEPLOY_ROOT": str(ROOT), "PUBLIC_URL": FINAL_URL,
                         "PUBLIC_CA_FILE": str(SHARED / "tls/cert.pem")}
        phase("Checking HTTPS and demo account sessions")
        run(["python3", INSTALL / "smoke.py"], env=smoke_env, timeout=180)
        run([compose, "exec", "-T", "ollama", "ollama", "show", "qwen2.5:7b"], timeout=30)
        if bootstrap:
            phase("Backing up the initial verified release")
            state["backup"] = backup(compose, tag, databases, final)
        activate(release)
        state.update(status="healthy", active_sha=sha, active_target=target, active_release=str(release),
                     previous_release=str(previous) if previous else None, failed_target=None, error=None, rollback=None,
                     completed_at=time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()))
        atomic(STATE, json.dumps(state, indent=2) + "\n")
        phase("Deployed and verified main " + sha[:12])
    except Exception as error:
        if changed and previous_compose:
            phase("Release failed checks; restoring previous service images (no database downgrade)")
            try:
                run([previous_compose, "up", "-d", "--no-build", "--wait", "--wait-timeout", "180"], timeout=300)
                if final and (ROOT / "current").resolve() == release.resolve():
                    activate(previous)
                state["rollback"] = "previous images healthy; forward migrations retained"
            except Exception:
                state["rollback"] = "FAILED: operator intervention required"
        state.update(status="failed", failed_target=target, error=redact(str(error)))
        atomic(STATE, json.dumps(state, indent=2) + "\n")
        raise


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--archive", type=Path, required=True)
    parser.add_argument("--sha", required=True)
    parser.add_argument("--retry", action="store_true")
    parser.add_argument("--final", action="store_true", help="Deploy the isolated final Compose project")
    arguments = parser.parse_args()
    try:
        deploy(arguments.archive, arguments.sha, arguments.final)
    except Exception as error:
        print("Deploy failed: " + redact(str(error)), flush=True)
        raise SystemExit(1)
