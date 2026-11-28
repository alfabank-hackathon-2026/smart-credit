"""Run the local pre-push checks against disposable test services."""

import os
from pathlib import Path
import shlex
import shutil
import socket
import subprocess
import tempfile
from urllib.parse import quote
import uuid


ROOT = Path(__file__).resolve().parents[1]


def run(*args, env=None, cwd=ROOT, capture=False, check=True):
    return subprocess.run(
        args, cwd=cwd, env=env, text=True, stdout=subprocess.PIPE if capture else None, check=check,
    ).stdout


def web_checks(temporary):
    web = ROOT / "web"
    run("npm", "ci", "--no-audit", "--no-fund", cwd=web)

    # Generate into a temporary tree so a mismatch cannot overwrite local edits.
    generated_web = temporary / "web"
    generated = Path("src/api/generated")
    (generated_web / generated).mkdir(parents=True)
    shutil.copyfile(web / "package.json", generated_web / "package.json")
    (temporary / "api").symlink_to(ROOT / "api", target_is_directory=True)
    (generated_web / "node_modules").symlink_to(web / "node_modules", target_is_directory=True)
    run("npm", "run", "gen", cwd=generated_web)
    run("diff", "-r", str(web / generated), str(generated_web / generated))

    for target in ("typecheck", "test", "build", "bundle:report"):
        run("npm", "run", target, cwd=web)
    run("npm", "run", "e2e", cwd=web, env={**os.environ, "CI": "1"})


def service_checks(temporary, env_file, env):
    # Kafka clients follow the advertised port, so choose it before starting Compose.
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        kafka_port = listener.getsockname()[1]
    env["KAFKA_PORT"] = str(kafka_port)
    brokers = f"127.0.0.1:{kafka_port}"
    env.update(AGENT_TEST_KAFKA_BROKERS=brokers, BANK_TEST_KAFKA_BROKERS=brokers,
               CLIENT_TEST_KAFKA_BROKERS=brokers)

    override = temporary / "compose.test.yml"
    override.write_text(
        "services:\n"
        '  postgres:\n    ports: !override ["127.0.0.1::5432"]\n'
        '  scoring:\n    ports: !override ["127.0.0.1::50051"]\n'
        "  assistant:\n    ports: !reset []\n",
        encoding="utf-8",
    )
    compose = ("docker", "compose", "--env-file", str(env_file),
               "--project-name", env["COMPOSE_PROJECT_NAME"],
               "-f", "deploy/docker-compose.yml", "-f", str(override))

    def published_port(service, port):
        return run(*compose, "port", service, str(port), env=env, capture=True).strip().rsplit(":", 1)[1]

    try:
        run("make", f"ENV_FILE={env_file}", f"COMPOSE={shlex.join(compose)}", f"KAFKA_PORT={kafka_port}",
            "infra-up", env=env)
        postgres_port = published_port("postgres", 5432)
        for service in ("auth", "client", "agent", "bank"):
            key = f"{service.upper()}_DB_PASSWORD"
            database_url = (f"postgres://{service}_user:{quote(env[key], safe='')}"
                            f"@127.0.0.1:{postgres_port}/{service}_db?sslmode=disable")
            variable = "BANK_DATABASE_URL" if service == "bank" else f"{service.upper()}_TEST_DATABASE_URL"
            env[variable] = database_url

        run("make", f"ENV_FILE={env_file}", f"BANK_DATABASE_URL={env['BANK_DATABASE_URL']}", "bank-db-up", env=env)
        # The fallback probe verifies the assistant directly with its model offline.
        run(*compose, "up", "-d", "--build", "assistant", env=env)
        run(*compose, "up", "-d", "--build", "--wait", "scoring", env=env)
        env["BANK_SCORING_TARGET"] = f"127.0.0.1:{published_port('scoring', 50051)}"
        run("go", "build", "-o", str(temporary / "agent-service"), "./services/agent-service/cmd/service", env=env)
        # Keep application defaults under test while supplying the integration endpoints.
        go_env = {key: value for key, value in os.environ.items()
                  if not key.startswith(("AGENT_", "AUTH_", "BANK_", "BUREAU_", "CLIENT_"))}
        for key in ("AGENT_TEST_DATABASE_URL", "AUTH_TEST_DATABASE_URL", "CLIENT_TEST_DATABASE_URL",
                    "BANK_DATABASE_URL", "AGENT_TEST_KAFKA_BROKERS", "BANK_TEST_KAFKA_BROKERS",
                    "CLIENT_TEST_KAFKA_BROKERS", "BANK_SCORING_TARGET"):
            go_env[key] = env[key]
        run("go", "test", "-race", "-count=1", "-timeout=10m",
            "-skip", "^TestDockerAuthClientIntegration$", "./...", env=go_env)
        run("make", f"ENV_FILE={env_file}", f"SCORING_TARGET={env['BANK_SCORING_TARGET']}",
            "scoring-smoke", "scoring-smoke-go", env=env)
        run(*compose, "exec", "-T", "assistant", ".venv/bin/python", "/app/scripts/assistant_smoke.py",
            "--expect-version", "template", env=env)
    except (subprocess.CalledProcessError, KeyboardInterrupt):
        run(*compose, "logs", "--no-color", "--tail=100", env=env, check=False)
        raise
    finally:
        run(*compose, "down", "--volumes", "--remove-orphans", env=env)


def main():
    for command in ("docker", "go", "npm", "openssl", "uv"):
        if shutil.which(command) is None:
            raise SystemExit(f"Required command is missing: {command}")
    run("docker", "info", "--format", "Docker Engine {{.ServerVersion}}")

    with tempfile.TemporaryDirectory(prefix="smart-credit-all-test-") as directory:
        temporary = Path(directory)
        env_file = temporary / "test.env"
        project = f"smart-credit-all-test-{uuid.uuid4().hex[:12]}"
        configuration = (ROOT / ".env.example").read_text(encoding="utf-8")
        settings = dict(line.split("=", 1) for line in configuration.splitlines()
                        if line and not line.lstrip().startswith("#") and "=" in line)
        settings.update(COMPOSE_PROJECT_NAME=project, OLLAMA_URL="http://127.0.0.1:1")
        env_file.write_text("".join(f"{key}={value}\n" for key, value in settings.items()), encoding="utf-8")
        env = {**os.environ, **settings}
        for key in ("COMPOSE_FILE", "COMPOSE_PROFILES", "AUTH_DOCKER_TEST_URL"):
            env.pop(key, None)

        run("make", f"ENV_FILE={env_file}", "lint", "gen-proto-check", "scoring-lint", "scoring-test",
            "observability-config", env=env)
        # Unit tests configure the model transport themselves and rely on service defaults.
        assistant_env = {key: value for key, value in os.environ.items()
                         if not key.startswith(("ASSISTANT_", "LLM_", "OLLAMA_"))}
        run("uv", "run", "--project", "ml/assistant", "--locked", "python", "-m", "unittest", "discover",
            "-s", "ml/assistant/tests", env={**assistant_env, "PYTHONPATH": "proto/gen/python"})
        run("uv", "run", "--no-project", "--python", "3.12.12", "python", "-m", "unittest", "discover",
            "-s", "deploy/server", env=env)
        web_checks(temporary)
        service_checks(temporary, env_file, env)
        run("make", f"ENV_FILE={env_file}", "gateway-smoke-test", "auth-smoke-test", env=env)
        run("python3", "scripts/assessment_docker_smoke.py", env=env)


if __name__ == "__main__":
    main()
