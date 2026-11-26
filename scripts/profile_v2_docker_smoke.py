"""Exercise the v2 profile across auth, client, Kafka, and bank in disposable Compose."""

import hashlib
import json
import os
from argparse import ArgumentParser
from datetime import date, timedelta
from pathlib import Path
import subprocess
import tempfile
import time
from urllib.error import HTTPError
from urllib.parse import quote, urlencode
from urllib.request import Request, urlopen
import uuid


ROOT = Path(__file__).resolve().parents[1]
PRODUCT_ID = "10000000-0000-4000-8000-000000000021"


def company_fixture(name, reference_date):
    profile = json.loads((ROOT / "seed/profile-requirements" / name).read_text())
    period_end = reference_date.replace(day=1) - timedelta(days=1)
    period_start = date(period_end.year - 1, period_end.month, 1) + timedelta(days=period_end.day)
    profile["financial_period"] = {"from": period_start.isoformat(), "to": period_end.isoformat()}
    profile["obligations_as_of"] = reference_date.isoformat()
    return profile


def save_load_metrics(report_dir, prometheus, started, finished):
    queries = {
        "http_rps": 'sum by (service_name) (rate(http_server_requests_total[1m]))',
        "http_p95_seconds": 'histogram_quantile(0.95, sum by(service_name,le)(rate(http_server_request_duration_seconds_bucket[1m])))',
        "http_5xx_rps": 'sum by(service_name)(rate(http_server_requests_total{http_response_status_code=~"5.."}[1m]))',
        "cpu_cores": 'sum by(service_name)(rate(smartcredit_process_cpu_time_seconds_total[1m]))',
        "rss_bytes": 'max by(service_name)(smartcredit_process_memory_rss_bytes)',
        "outbox_pending": 'sum by(service_name)(smartcredit_outbox_pending)',
        "outbox_oldest_seconds": 'max by(service_name)(smartcredit_outbox_oldest_age_seconds)',
        "kafka_lag": 'kafka_consumer_group_lag_sum_ratio',
        "kafka_offsets": 'sum by(topic)(kafka_partition_current_offset_ratio)',
        "database_errors_rps": 'sum by(service_name)(rate(smartcredit_operations_total{operation_kind="db.query",outcome="error"}[1m]))',
    }
    report = {"start": started, "end": finished, "step_seconds": 10, "metrics": {}}
    for name, query in queries.items():
        params = urlencode({"query": query, "start": started, "end": finished, "step": 10})
        try:
            with urlopen(f"{prometheus}/api/v1/query_range?{params}", timeout=8) as result:
                report["metrics"][name] = json.load(result)["data"]["result"]
        except (OSError, KeyError, ValueError) as error:
            print(f"Could not export {name}: {error}", flush=True)
    (report_dir / "prometheus.json").write_text(json.dumps(report, indent=2))


def main():
    parser = ArgumentParser(description=__doc__)
    parser.add_argument("--quality", action="store_true", help="also verify access, telemetry outage, Kafka recovery and PostgreSQL comments")
    parser.add_argument("--recovery", choices=("postgres", "bureau", "kafka"),
                        help="verify recovery from one dependency outage on this disposable project")
    parser.add_argument("--ui-check", action="store_true", help="pause after successful checks for a local browser check; Enter tears down this disposable project")
    parser.add_argument("--rebuild-workflows", action="store_true", help="rebuild client and agent while reusing the other isolated images")
    parser.add_argument("--agent-workflow", action="store_true", help="also exercise recommendations and packages through the real agent service")
    parser.add_argument("--servicing", action="store_true", help="also exercise real client/bank loan servicing")
    parser.add_argument("--images-from", help="reuse images built by an existing Compose project")
    parser.add_argument("--k6-smoke", action="store_true", help="run the k6 smoke profile against this disposable project")
    parser.add_argument("--k6-flow", choices=("smoke", "normal", "step", "spike", "soak"),
                        help="run only the selected credit-flow load profile against this disposable project")
    parser.add_argument("--k6-contract", action="store_true", help="also accept, sign and wait for demo disbursement")
    parser.add_argument("--k6-report-dir", type=Path, help="save k6 and Prometheus results and expose a temporary Grafana")
    parser.add_argument("--agent-telemetry", action="store_true", help="verify agent PostgreSQL integration, live telemetry export and Collector outage on disposable stack")
    args = parser.parse_args()
    if args.agent_telemetry:
        args.agent_workflow = True
    if args.k6_contract and not args.k6_flow:
        parser.error("--k6-contract requires --k6-flow")
    if args.k6_report_dir and not args.k6_flow:
        parser.error("--k6-report-dir requires --k6-flow")
    if args.recovery and (args.quality or args.k6_smoke or args.k6_flow):
        parser.error("--recovery is a separate scenario from --quality and k6")
    report_dir = args.k6_report_dir.resolve() if args.k6_report_dir else None
    if report_dir:
        try:
            report_dir.mkdir(parents=True, exist_ok=False)
        except FileExistsError:
            parser.error(f"--k6-report-dir already exists: {report_dir}. Choose a new report directory for each run.")
    settings = dict(line.split("=", 1) for line in (ROOT / ".env.example").read_text().splitlines()
                    if line and not line.startswith("#") and "=" in line)
    project = "smart-credit-v2-smoke-" + uuid.uuid4().hex[:12]
    settings["COMPOSE_PROJECT_NAME"] = project
    secret = "v2-smoke-" + uuid.uuid4().hex
    settings.update(AUTH_DEV_ANALYST_PASSWORD=secret, AUTH_DEV_ADMIN_PASSWORD=secret,
                    AUTH_DEV_CLIENT_PASSWORD=secret)
    env = os.environ.copy()
    env.update(settings)
    for key in ("COMPOSE_FILE", "COMPOSE_PROFILES"):
        env.pop(key, None)

    def run(args, input_data=None, timeout=600, stream=False):
        result = subprocess.run(args, cwd=ROOT, env=env, input=input_data, text=True,
                                capture_output=not stream, timeout=timeout)
        if result.returncode:
            raise RuntimeError(
                f"isolated command failed ({result.returncode}): {args[0]} {args[-1]}\n"
                f"{(result.stdout or '')[-3000:]}\n{(result.stderr or '')[-3000:]}"
            )
        return (result.stdout or "").strip()

    with tempfile.TemporaryDirectory(prefix="smart-credit-v2-smoke-") as directory:
        temp = Path(directory)
        env_file = temp / "smoke.env"
        env_file.write_text("".join(f"{key}={value}\n" for key, value in settings.items()))
        compose = ["docker", "compose", "--env-file", str(env_file), "--project-name", project]
        base = compose + ["-f", str(ROOT / "deploy/docker-compose.yml")]
        if args.quality or args.k6_flow or args.agent_telemetry:
            base += ["-f", str(ROOT / "deploy/compose.observability.yml")]
        config = json.loads(run(base + ["config", "--format", "json"]))
        services = config["services"]
        if args.servicing:
            services["bank-service"]["environment"]["BANK_LOAN_EVENTS_ENABLED"]="true"
            services["client-service"]["environment"]["CLIENT_LOAN_EVENTS_ENABLED"]="true"
        applications = ("auth", "client-service", "bank-service", "scoring", "bureau-mocks", "assistant")
        if args.agent_workflow:
            key = temp / "agent-private.pem"
            public = temp / "agent-public.pem"
            run(["openssl", "genpkey", "-algorithm", "RSA", "-pkeyopt", "rsa_keygen_bits:2048", "-out", str(key)])
            run(["openssl", "pkey", "-in", str(key), "-pubout", "-out", str(public)])
            key.chmod(0o644)  # Synthetic, disposable key readable by the unprivileged test container.
            services["client-service"]["environment"].update(CLIENT_AGENT_SERVICE_JWT_PUBLIC_KEY_PATH="/etc/workflow-agent-public.pem", CLIENT_AGENT_SERVICE_JWT_KEY_ID="workflow-smoke")
            services["client-service"].setdefault("volumes", []).append({"type":"bind", "source":str(public), "target":"/etc/workflow-agent-public.pem", "read_only":True})
            services["agent-service"] = {
                "build":{"context":str(ROOT), "dockerfile":"deploy/docker/go-service.Dockerfile", "args":{"SERVICE_PATH":"services/agent-service"}},
                "environment":{"AGENT_DATABASE_URL":f"postgres://agent_user:{settings['AGENT_DB_PASSWORD']}@postgres:5432/agent_db?sslmode=disable", "AGENT_KAFKA_BROKERS":"kafka:19092", "AGENT_CLIENT_SERVICE_URL":"http://client-service:8080", "AGENT_JWKS_URL":"http://auth:8080/.well-known/jwks.json", "AGENT_SERVICE_JWT_PRIVATE_KEY_PATH":"/etc/workflow-agent-private.pem", "AGENT_SERVICE_JWT_KEY_ID":"workflow-smoke", "AGENT_SERVICE_JWT_ISSUER":"agent-service"},
                "volumes":[{"type":"bind", "source":str(key), "target":"/etc/workflow-agent-private.pem", "read_only":True}],
                "depends_on":{"client-service":{"condition":"service_healthy"}},
                "healthcheck":{"test":["CMD-SHELL","wget -q -O /dev/null http://127.0.0.1:8084/readyz"],"interval":"2s","timeout":"2s","retries":30}}
            agent_nginx = temp / "agent-nginx.conf"
            agent_nginx.write_text((ROOT/"deploy/nginx/agent-container.conf").read_text())
            for volume in services["agent-gateway"]["volumes"]:
                if volume["target"] == "/etc/nginx/nginx.conf": volume["source"] = str(agent_nginx)
            applications += ("agent-service",)

        if args.agent_telemetry:
            services["agent-service"]["environment"].update(
                OTEL_EXPORTER_OTLP_ENDPOINT="http://otel-collector:4317", APP_VERSION="agent-telemetry-check",
                APP_ENVIRONMENT="test", OTEL_TRACES_SAMPLER_ARG="1", LOG_LEVEL="DEBUG")
            services["otel-collector"]["command"] = ["--config=/etc/smart-credit/collector.yml", "--config=/etc/smart-credit/collector.agent.yml"]
            services["otel-collector"]["volumes"].append({"type":"bind", "source":str(ROOT/"deploy/observability/collector.agent.yml"), "target":"/etc/smart-credit/collector.agent.yml", "read_only":True})
        for service in services.values():
            service.pop("ports", None)
        for name, port in (("postgres", 5432), ("client-gateway", 8080), ("backoffice-gateway",8080)) + ((("agent-gateway",8080),) if args.agent_workflow else ()):
            services[name]["ports"] = [f"127.0.0.1::{port}"]
        if args.agent_telemetry:
            for name, port in (("prometheus",9090),("jaeger",16686),("loki",3100),("agent-service",8084)):
                services[name]["ports"] = [f"127.0.0.1::{port}"]
        if report_dir:
            for name, port in (("grafana", 3000), ("prometheus", 9090)):
                services[name]["ports"] = [f"127.0.0.1::{port}"]
        kafka = services["kafka"]
        kafka["environment"].update(KAFKA_HEAP_OPTS="-Xms256m -Xmx512m", JDK_JAVA_OPTIONS="-XX:ActiveProcessorCount=2")
        kafka["healthcheck"]["test"] = ["CMD", "bash", "-ec", "exec 3<>/dev/tcp/127.0.0.1/19092"]
        if args.images_from:
            for name in applications:
                if args.rebuild_workflows and name in ("client-service","agent-service"): continue
                services[name].pop("build")
                services[name]["image"] = f"{args.images_from}-{name}:latest"
                services[name]["pull_policy"] = "never"
        if args.agent_telemetry and args.images_from:
            for name in ("minio", "document-storage-init"):
                services[name].pop("build", None)
                services[name]["image"] = f"{args.images_from}-{name}:latest"
                services[name]["pull_policy"] = "never"
        if args.quality:
            services["otel-collector"]["restart"] = "no"
        isolated = temp / "compose.json"
        isolated.write_text(json.dumps(config))
        compose += ["-f", str(isolated)]

        def sql(database, statement):
            return run(compose + ["exec", "-T", "postgres", "psql", "-XAt", "-v", "ON_ERROR_STOP=1",
                                  "-U", "postgres", "-d", database], statement)

        try:
            print(f"Preparing isolated project {project}", flush=True)
            run(compose + ["config", "--quiet"])
            if not args.images_from or args.rebuild_workflows:
                build_targets=[name for name in applications if not args.images_from or name in ("client-service","agent-service")]
                run(compose + ["build", *build_targets], stream=True)
            run(compose + ["run", "--rm", "--no-deps", "--entrypoint", "/usr/local/bin/keygen",
                           "auth", "-out", "/var/lib/smart-credit/auth/private.pem"])
            print("Starting PostgreSQL and Kafka", flush=True)
            run(compose + ["up", "-d", "--wait", "postgres", "kafka", "swagger-ui"])
            postgres_port = int(run(compose + ["port", "postgres", "5432"]).rsplit(":", 1)[1])
            def dsn(role, password, database):
                return f"postgres://{role}:{quote(password, safe='')}@127.0.0.1:{postgres_port}/{database}?sslmode=disable"
            db_urls = {"AUTH_DATABASE_URL": dsn("auth_user", settings["AUTH_DB_PASSWORD"], "auth_db"),
                       "CLIENT_DATABASE_URL": dsn("client_user", settings["CLIENT_DB_PASSWORD"], "client_db"),
                       "BANK_DATABASE_URL": dsn("bank_user", settings["BANK_DB_PASSWORD"], "bank_db")}
            if args.agent_workflow: db_urls["AGENT_DATABASE_URL"]=dsn("agent_user",settings["AGENT_DB_PASSWORD"],"agent_db")
            env.update(db_urls)
            print("Applying migrations and isolated fixtures", flush=True)
            run(["make", f"ENV_FILE={env_file}", *[f"{key}={value}" for key, value in db_urls.items()],
                 "auth-db-up", "client-db-up", "bank-db-up", "auth-dev-seed", *(["agent-db-up"] if args.agent_workflow else [])])
            if args.agent_telemetry:
                env["AGENT_TEST_DATABASE_URL"] = db_urls["AGENT_DATABASE_URL"]
                print(run(["go","test","-race","-count=1","-timeout=3m","./services/agent-service/..."]), flush=True)
            if args.quality:
                verify_comments = (ROOT / "scripts/quality/check_table_comments.sql").read_text()
                for database in ("auth_db", "client_db", "bank_db"):
                    sql(database, verify_comments)
                print("PostgreSQL table comments checked in all three databases", flush=True)
                print(run(["go", "test", "-count=1", "-v", "-run",
                           "^Test(ApplyCommitsOneCaseAndAuditPerEvent|ApplyInfoProvidedUpdatesCaseAndDeduplicates|RelayClaimsInAggregateOrderAndRecoversLease)$",
                           "./services/bank-service/internal/repository/receive",
                           "./services/bank-service/internal/repository/outbox"]), flush=True)
            product_policy = "sme-profile-v2" if args.k6_contract else "sme-profile-v1"
            seed_sql = f"""
                INSERT INTO products (id,version,code,name,description,purpose_tags,required_document_types,
                  min_amount_kopecks,max_amount_kopecks,min_term_months,max_term_months,indicative_rate_bps,
                  is_active,requirements_policy_version) VALUES
                ('10000000-0000-4000-8000-000000000021',1,'SME_PROFILE_V2','Демо: профиль ИП/ООО',
                 'Изолированный тест',ARRAY['WORKING_CAPITAL'],ARRAY[]::text[],10000000,500000000,6,36,
                 1800,true,'{product_policy}');
                INSERT INTO product_rules (product_id,product_version,min_company_age_months,
                  max_amount_to_revenue_bps,max_overdue_days,rate_grade_a_bps,rate_grade_b_bps,offer_ttl_hours)
                VALUES ('10000000-0000-4000-8000-000000000021',1,12,5000,30,1600,1800,72);
            """
            sql("bank_db", seed_sql)
            if args.servicing:
                sql("bank_db", "UPDATE products SET financing_modes=ARRAY['SINGLE','NON_REVOLVING_LINE'];")
            for topic in ("client.events", "bank.events", "client.assistance.events", "agent.events"):
                run(compose + ["exec", "-T", "kafka", "/opt/kafka/bin/kafka-topics.sh", "--bootstrap-server",
                               "kafka:19092", "--create", "--if-not-exists", "--topic", topic,
                               "--partitions", "1", "--replication-factor", "1"])
            print("Starting auth, client, and bank", flush=True)
            if args.quality or args.k6_flow or args.agent_telemetry:
                run(compose + ["up", "-d", "otel-collector", "jaeger", "loki", "prometheus"])
            if report_dir:
                run(compose + ["up", "-d", "grafana"])
                grafana_port = run(compose + ["port", "grafana", "3000"]).rsplit(":", 1)[1]
                prometheus_port = run(compose + ["port", "prometheus", "9090"]).rsplit(":", 1)[1]
                print(f"Grafana for this load test: http://localhost:{grafana_port}", flush=True)
            run(compose + ["up", "-d", "--wait", *applications])
            run(compose + ["up", "-d", "--wait", "client-gateway", "backoffice-gateway", *(["agent-gateway"] if args.agent_workflow else [])])
            port = int(run(compose + ["port", "client-gateway", "8080"]).rsplit(":", 1)[1])
            base = f"http://127.0.0.1:{port}"
            bank_port=int(run(compose+["port","backoffice-gateway","8080"]).rsplit(":",1)[1])
            bank_base=f"http://127.0.0.1:{bank_port}"
            agent_base=f'http://127.0.0.1:{run(compose+["port","agent-gateway","8080"]).rsplit(":",1)[1]}' if args.agent_workflow else base

            def api(method, path, token=None, body=None, headers=None, want=200):
                data = None if body is None else json.dumps(body).encode()
                h = dict(headers or {})
                if token:
                    h["Authorization"] = "Bearer " + token
                if data is not None and "Content-Type" not in h:
                    h["Content-Type"] = "application/json"
                for attempt in range(10):
                    req = Request((bank_base if path.startswith("/api/backoffice/") else agent_base if path.startswith("/api/agent/") else base) + path, data=data, headers=h, method=method)
                    try:
                        response = urlopen(req, timeout=15)
                    except HTTPError as error:
                        response = error
                    with response:
                        status = response.status
                        raw = response.read()
                    if status not in (502, 503, 504) or attempt == 9:
                        break
                    time.sleep(1)
                if status != want:
                    raise AssertionError(f"{method} {path}: HTTP {status}, expected {want}: {raw[:700]!r}")
                return json.loads(raw) if raw else None

            def login(email):
                return api("POST", "/api/auth/login", body={"email": email, "password": secret})["access_token"]

            client = login("client@smart-credit.test")
            analyst = login("analyst@smart-credit.test")
            reference_date = date.fromisoformat(sql("client_db", "SELECT CURRENT_DATE;"))
            profile = company_fixture("company-llc-usn.json", reference_date)
            profile["inn"] = "7707083893"
            if args.k6_contract:
                companies = json.loads((ROOT / "pkg/demodata/companies.json").read_text())
                for company in companies:
                    if company["email"] not in ("client@smart-credit.test", "warehouse@smart-credit.test"):
                        continue
                    assessment_profile = dict(profile)
                    for key in ("inn", "name", "registered_at", "okved"):
                        assessment_profile[key] = company[key]
                    assessment_profile["revenue_12m"] = {"amount_kopecks": company["monthly_receipts_kopecks"] * 12, "currency": "RUB"}
                    assessment_profile["obligations"] = {"amount_kopecks": company["debt_kopecks"], "currency": "RUB"}
                    assessment_profile["tax_periods"] = [
                        {"from": company["registered_at"], "regimes": [company["tax_regime"]], "vat_status": "EXEMPT"}
                    ]
                    if company["email"] == "warehouse@smart-credit.test":
                        assessment_profile.pop("profit_12m", None)
                    api("PUT", "/api/client/company", login(company["email"]), assessment_profile)
            else:
                api("PUT", "/api/client/company", client, profile)
                if args.quality or args.recovery == "kafka" or args.k6_smoke or args.k6_flow:
                    other_client = login("ip@smart-credit.test")
                if args.k6_smoke or args.k6_flow:
                    ip_profile = company_fixture("company-ip-psn.json", reference_date)
                    api("PUT", "/api/client/company", other_client, ip_profile)
            deadline = time.monotonic() + 90
            while True:
                products = api("GET", "/api/client/products", client)
                if PRODUCT_ID in json.dumps(products):
                    break
                if time.monotonic() > deadline:
                    raise AssertionError("v2 product was not published through Kafka")
                time.sleep(1)
            if args.k6_smoke or args.k6_flow:
                load_env = {
                    "BASE_URL": "http://gateway:8080",
                    "LOAD_PROFILE": args.k6_flow or "smoke",
                    "K6_CLIENT_PASSWORD": secret,
                    "K6_PRODUCT_ID": PRODUCT_ID,
                }
                if "K6_HTTP_TIMEOUT" in env:
                    load_env["K6_HTTP_TIMEOUT"] = env["K6_HTTP_TIMEOUT"]
                if args.k6_flow:
                    load_env.update(K6_CREDIT_FLOW="1", K6_ANALYST_PASSWORD=secret)
                    if args.k6_contract:
                        load_env["K6_CREDIT_FINISH"] = "contract"
                        load_env["K6_CLIENT_EMAILS"] = "client@smart-credit.test,warehouse@smart-credit.test"
                    for key in ("K6_ACTIVE_USERS", "Q1_LOAD_DURATION", "K6_THINK_TIME", "K6_CREDIT_VUS"):
                        if key in env:
                            load_env[key] = env[key]
                env.update(load_env)
                env_flags = [flag for key in load_env for flag in ("-e", key)]
                report_mount = ["-v", f"{report_dir}:/report"] if report_dir else []
                summary = ["--summary-export=/report/k6-summary.json"] if report_dir else []
                if report_dir:
                    summary_path = report_dir / "k6-summary.json"
                    summary_path.touch(exist_ok=False)
                    summary_path.chmod(0o666)
                started = int(time.time())
                try:
                    run(["docker", "run", "--rm", "--name", f"{project}-k6", "--network", f"{project}_default",
                         *env_flags, "-v", f"{ROOT / 'scripts/quality'}:/qa:ro", *report_mount,
                         "grafana/k6:1.4.0", "run", *summary, "/qa/client-load.js"], timeout=2100, stream=True)
                finally:
                    if report_dir:
                        summary_path.chmod(0o644)
                        finished = int(time.time())
                        time.sleep(20)
                        save_load_metrics(report_dir, f"http://127.0.0.1:{prometheus_port}", started - 30, finished + 15)
                if args.k6_flow:
                    return
            draft = api("POST", "/api/client/applications", client, {"product_id": PRODUCT_ID},
                        {"Idempotency-Key": str(uuid.uuid4())}, 201)
            application_id = draft["id"]
            form = {"amount": {"amount_kopecks": 100000000, "currency": "RUB"},
                    "term_months": 12, "purpose": "WORKING_CAPITAL"}
            updated = api("PATCH", f"/api/client/applications/{application_id}", client, form,
                          {"If-Match": f'"{draft["version"]}"', "Content-Type": "application/merge-patch+json"})
            if not updated.get("requirements_plan", {}).get("can_submit"):
                raise AssertionError("complete v2 draft cannot submit")
            application_id = str(uuid.UUID(application_id))
            application_path = f"/api/client/applications/{application_id}"
            case_path = f"/api/backoffice/applications/{application_id}"
            submit_headers = {"Idempotency-Key": str(uuid.uuid4())}
            outbox = f"""SELECT count(*) FROM outbox WHERE aggregate_id = '{application_id}'
                AND event_type = 'ApplicationSubmitted'"""
            if args.quality or args.recovery == "kafka":
                api("GET", application_path, other_client, want=404)
                api("POST", f"{application_path}/submit", other_client, {},
                    {"Idempotency-Key": str(uuid.uuid4())}, 404)
                api("GET", case_path, client, want=403)
                print("Access isolation checked for both organizations and the bank API", flush=True)
                run(compose + ["stop", *(["otel-collector", "jaeger"] if args.quality else []), "kafka"])
            if args.recovery == "postgres":
                print("Stopping PostgreSQL before submitting the draft", flush=True)
                run(compose + ["stop", "postgres"])
                problem = api("POST", f"{application_path}/submit", client, {}, submit_headers, want=500)
                if problem.get("code") != "INTERNAL_ERROR":
                    raise AssertionError(f"unexpected submit error during PostgreSQL outage: {problem}")
                run(compose + ["up", "-d", "--wait", "postgres"])
                recovered = api("GET", application_path, client)
                if (recovered["status"] != "DRAFT" or recovered["version"] != updated["version"]
                        or sql("client_db", outbox + ";") != "0"):
                    raise AssertionError("failed submit must leave the draft unchanged and create no submission event")
            submitted = api("POST", f"{application_path}/submit", client, {}, submit_headers)
            if args.quality or args.recovery == "kafka":
                if sql("client_db", outbox + " AND published_at IS NULL;") != "1":
                    raise AssertionError("submit during Kafka outage must leave one pending event")
                api("GET", case_path, analyst, want=404)
                run(compose + ["restart", "client-service", "bank-service"])
                run(compose + ["up", "-d", "--wait", "kafka", "client-service", "bank-service"])
            deadline = time.monotonic() + 90
            while True:
                app = api("GET", f"/api/client/applications/{application_id}", client)
                if app["status"] == "NEEDS_INFO" and app.get("info_request", {}).get("requirements"):
                    break
                if time.monotonic() > deadline:
                    raise AssertionError(f"bank NEEDS_INFO did not reach client through Kafka: {app['status']}")
                time.sleep(1)
            bank_case = api("GET", f"/api/backoffice/applications/{application_id}", analyst)
            if bank_case.get("status") != "NEEDS_INFO" or not bank_case.get("requirements_plan"):
                raise AssertionError("bank case lost requirements plan")
            if args.quality or args.recovery in ("postgres", "kafka"):
                replay = api("POST", f"{application_path}/submit", client, {}, submit_headers)
                if replay["id"] != submitted["id"] or replay["version"] != submitted["version"]:
                    raise AssertionError("submit replay did not return the original response after restart")
                if sql("client_db", outbox + " AND published_at IS NOT NULL;") != "1" or sql("client_db", outbox + ";") != "1":
                    raise AssertionError("recovery and replay must publish one client outbox entry")
                audit = f"""SELECT count(*) FROM audit_log WHERE case_id = '{application_id}'
                    AND action = 'APPLICATION_SUBMITTED';"""
                if sql("bank_db", audit) != "1":
                    raise AssertionError("bank must record a single application submission")
                if args.quality or args.recovery == "kafka":
                    print("Cross-organization access, Kafka outage, restart and replay passed" + ("; telemetry outage passed" if args.quality else ""), flush=True)
                else:
                    print("PostgreSQL recovery passed: the same submit key produced one event and one bank audit entry", flush=True)
            document_ids = []
            original_content = "Демо документ".encode()
            for requirement in app["info_request"]["requirements"]:
                if requirement["kind"] != "DOCUMENT":
                    raise AssertionError("unexpected field in complete submitted profile")
                boundary = "v2smoke" + uuid.uuid4().hex
                fields = {"document_type": requirement["accepted_document_types"][0],
                          "requirement_id": requirement["id"],
                          "coverage_from": requirement["period"]["from"],
                          "coverage_to": requirement["period"]["to"]}
                parts = []
                for key, value in fields.items():
                    parts.append(f"--{boundary}\r\nContent-Disposition: form-data; name=\"{key}\"\r\n\r\n{value}\r\n".encode())
                parts.append(f"--{boundary}\r\nContent-Disposition: form-data; name=\"file\"; filename=\"demo.txt\"\r\nContent-Type: text/plain\r\n\r\n".encode() + original_content + b"\r\n")
                parts.append(f"--{boundary}--\r\n".encode())
                req = Request(base + f"/api/client/applications/{application_id}/documents",
                              data=b"".join(parts), method="POST",
                              headers={"Authorization": "Bearer " + client,
                                       "Idempotency-Key": str(uuid.uuid4()),
                                       "Content-Type": f"multipart/form-data; boundary={boundary}"})
                try:
                    response = urlopen(req, timeout=15)
                except HTTPError as error:
                    response = error
                raw = response.read()
                if response.status != 201:
                    raise AssertionError(f"document upload: HTTP {response.status}: {raw[:700]!r}")
                document_ids.append(json.loads(raw)["id"])
            if args.recovery == "bureau":
                print("Stopping bureau before the bank receives the requested documents", flush=True)
                run(compose + ["stop", "bureau-mocks"])
            api("POST", f"/api/client/applications/{application_id}/info", client,
                {"request_id": app["info_request"]["id"], "document_ids": document_ids},
                {"Idempotency-Key": str(uuid.uuid4())}, 202)

            def wait_for_bank_outcome(action):
                outcomes = ("OFFER", "COUNTER_OFFER", "MANUAL_REVIEW", "REJECTED")
                deadline = time.monotonic() + 120
                while True:
                    bank_case = api("GET", case_path, analyst)
                    app = api("GET", application_path, client)
                    if bank_case["status"] in outcomes and app["status"] != "NEEDS_INFO":
                        return bank_case
                    if time.monotonic() > deadline:
                        raise AssertionError(
                            f"{action} did not finish: bank={bank_case['status']}, client={app['status']}"
                        )
                    time.sleep(1)

            bank_case = wait_for_bank_outcome("InfoProvided")
            uploaded = set(document_ids)
            received = {d["id"]: d for d in bank_case["documents"] if d["id"] in uploaded}
            if not received or received.keys() != uploaded:
                raise AssertionError("InfoProvided did not carry the uploaded documents into the bank case")
            for document in received.values():
                if (document.get("content_type", "").split(";")[0] != "text/plain"
                        or document.get("size_bytes") != len(original_content)
                        or document["sha256"] != hashlib.sha256(original_content).hexdigest()):
                    raise AssertionError("The bank case lost the original file metadata after InfoProvided")
            suffix = f"/documents/{document_ids[0]}/content"
            for url, token in ((base + application_path, client), (bank_base + case_path, analyst)):
                req = Request(url + suffix, headers={"Authorization": "Bearer " + token})
                with urlopen(req, timeout=15) as response:
                    if response.read() != original_content:
                        raise AssertionError("Download content differs from the uploaded original")
            if args.recovery == "bureau":
                failed_sources = sql("bank_db", f"""
                    SELECT source FROM enrichment_results WHERE case_id = '{application_id}'
                    AND outcome = 'ERROR' AND error_code IN ('BUREAU_UNAVAILABLE', 'BUREAU_TIMEOUT')
                    ORDER BY source;
                """).splitlines()
                if bank_case["status"] != "MANUAL_REVIEW" or failed_sources != ["COMPANY", "CREDIT_HISTORY"]:
                    raise AssertionError(f"expected manual review with bureau errors, got {bank_case['status']}: {failed_sources}")
                previous_generation = int(sql("bank_db", f"SELECT assessment_generation FROM cases WHERE id = '{application_id}';"))
                run(compose + ["up", "-d", "--wait", "bureau-mocks"])
                taken = api("POST", f"{case_path}/take", analyst, headers={
                    "If-Match": f'"{bank_case["version"]}"',
                    "Idempotency-Key": str(uuid.uuid4()),
                })
                recheck_headers = {"If-Match": f'"{taken["version"]}"', "Idempotency-Key": str(uuid.uuid4())}
                recheck = api("POST", f"{case_path}/recheck", analyst, headers=recheck_headers, want=202)
                replay = api("POST", f"{case_path}/recheck", analyst, headers=recheck_headers, want=202)
                generation = int(recheck["assessment_generation"])
                if generation != previous_generation + 1 or recheck != replay:
                    raise AssertionError("retrying bureau recheck must return the same new assessment generation")
                bank_case = wait_for_bank_outcome("Bureau recheck")
                recovered_sources = sql("bank_db", f"""
                    SELECT source, outcome FROM enrichment_results WHERE case_id = '{application_id}'
                    AND assessment_generation = {generation} ORDER BY source;
                """).splitlines()
                if recovered_sources != ["COMPANY|SUCCESS", "CREDIT_HISTORY|SUCCESS"]:
                    raise AssertionError(f"expected successful bureau enrichment after restart, got {recovered_sources}")
                recheck_count = sql("bank_db", f"""
                    SELECT count(*) FROM audit_log WHERE case_id = '{application_id}' AND action = 'ASSESSMENT_RECHECK';
                """)
                if recheck_count != "1":
                    raise AssertionError(f"expected one assessment recheck in the audit log, got {recheck_count}")
                print(f"Bureau recovery passed: both sources succeeded after recheck (generation {generation})", flush=True)
            if args.agent_workflow:
                from client_agent_smoke import run_agent_workflow
                if args.agent_telemetry:
                    run(compose+["stop","otel-collector"])
                run_agent_workflow(api,base,agent_base,client,analyst,login,sql,application_id)
                if args.agent_telemetry:
                    print("Full agent business workflow passed with Collector stopped",flush=True)
                    run(compose+["start","otel-collector"])
                    from agent_telemetry_smoke import verify
                    def endpoint(service, port):
                        return "http://127.0.0.1:"+run(compose+["port",service,str(port)]).rsplit(":",1)[1]
                    verify(api,login,endpoint, control=lambda *command: run(compose+list(command)), agent_base=agent_base)
            if args.servicing:
                from client_servicing_smoke import run_servicing
                run_servicing(api, base, client, analyst, application_id)
            print(f"E2E v2 catalog → submit → NEEDS_INFO → InfoProvided → {bank_case['status']} passed ({application_id})", flush=True)
            if args.ui_check:
                print(f"Browser check: client={base} bank={bank_base} agent={agent_base}", flush=True)
                print(f"Disposable client login: client@smart-credit.test / {secret}", flush=True)
                input("Press Enter after the browser check to remove the isolated project: ")
        except Exception:
            logs = compose + ["logs", "--no-color", "--timestamps"]
            if not report_dir:
                logs.append("--tail=20")
            try:
                diagnostics = subprocess.run(logs + ["client-gateway", "client-service", "bank-service", *(["agent-service", "otel-collector"] if args.agent_telemetry else [])],
                                             cwd=ROOT, env=env, text=True, capture_output=True, timeout=30)
                if report_dir:
                    log_path = report_dir / "service-logs.txt"
                    log_path.write_text(diagnostics.stdout + diagnostics.stderr)
                    print(f"Service logs for failed run: {log_path}", flush=True)
                print(diagnostics.stdout[-5000:], flush=True)
            except (OSError, subprocess.TimeoutExpired) as error:
                print(f"Could not collect service logs: {error}", flush=True)
            raise
        finally:
            print("Removing isolated Compose project", flush=True)
            if args.k6_smoke or args.k6_flow:
                subprocess.run(["docker", "stop", f"{project}-k6"], capture_output=True)
            subprocess.run(compose + ["down", "--volumes", "--remove-orphans"], cwd=ROOT, env=env,
                           stdout=subprocess.PIPE, stderr=subprocess.PIPE)


if __name__ == "__main__":
    main()
