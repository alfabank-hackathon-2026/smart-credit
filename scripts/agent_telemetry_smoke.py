"""Assertions for --agent-telemetry; exclusively uses disposable fixture accounts."""
import json
import time
import uuid
from urllib.parse import urlencode
from urllib.request import Request, urlopen
from urllib.error import HTTPError

from client_servicing_smoke import headers, wait


def verify(api, login, endpoint, control=None, agent_base=None):
    client = login("client@smart-credit.test")
    agent = login("workflow-agent@smart-credit.test")
    need = api("POST", "/api/client/needs", client, {"purpose":"WORKING_CAPITAL", "requested_amount_kopecks":10000000, "requested_term_months":12}, headers(), 201)
    assistance = api("POST", "/api/client/assistance-requests", client, {"need_id":need["need_id"], "expected_need_version":need["need_version"], "consent_version":1}, headers(), 201)
    page = wait(lambda: api("GET","/api/agent/assignments",agent),lambda p:any(i["assistance_id"]==assistance["assistance_id"] for i in p["items"]),"telemetry assignment")
    assignment = next(i for i in page["items"] if i["assistance_id"]==assistance["assistance_id"])
    path = "/api/agent/assignments/"+assignment["assignment_id"]
    accept_trace, read_trace = uuid.uuid4().hex, uuid.uuid4().hex
    def traced(h, trace_id):
        return {**h,"traceparent":f"00-{trace_id}-{uuid.uuid4().hex[:16]}-01"}
    api("POST",path+"/accept",agent,headers=traced(headers(assignment["assignment_version"]),accept_trace),want=202)
    wait(lambda:api("GET",path,agent),lambda a:a["status"]=="ACTIVE","telemetry activation")
    api("GET",path+"/workspace",agent,headers=traced({},read_trace))

    def get(url):
        with urlopen(url, timeout=10) as response:
            return json.load(response)
    def eventually(probe, label):
        deadline=time.monotonic()+100
        while time.monotonic()<deadline:
            try:
                result=probe()
                if result:
                    print(label+": PASS",flush=True)
                    return result
            except (OSError,KeyError,ValueError):
                pass
            time.sleep(2)
        raise AssertionError(label+": timed out")
    def trace(trace_id):
        data=get(endpoint("jaeger",16686)+"/api/traces/"+trace_id).get("data",[])
        return data[0] if data else None
    def read_hops():
        data=trace(read_trace)
        if not data:return False
        spans=data["spans"]
        operations={s["operationName"] for s in spans}
        services={p["serviceName"] for p in data["processes"].values()}
        assert not any(assignment["assignment_id"] in name for name in operations), operations
        return {"agent-service","client-service"} <= services and any(n.startswith("postgresql ") for n in operations)
    eventually(read_hops,"HTTP agent → client-service → PostgreSQL trace")
    eventually(lambda: (d:=trace(accept_trace)) and {"agent.events publish","agent.events process"}<={s["operationName"] for s in d["spans"]},"accept → outbox → Kafka trace")
    def metric(query):
        return get(endpoint("prometheus",9090)+"/api/v1/query?"+urlencode({"query":query}))["data"]["result"]
    for name, query in {
        "HTTP metrics":'http_server_requests_total{service_name="agent-service",http_route="/agent/assignments/{assignment_id}/workspace"}',
        "SQL metrics":'smartcredit_operations_total{service_name="agent-service",operation_kind="db.query"}',
        "Kafka metrics":'smartcredit_operations_total{service_name="agent-service",operation_kind="kafka.process"}',
        "pool metrics":'smartcredit_db_pool_connections{service_name="agent-service"}',
        "process metrics":'smartcredit_process_memory_rss_bytes{service_name="agent-service"}',
        "outbox metrics":'smartcredit_outbox_pending{service_name="agent-service"}',
        "readyz probe":'httpcheck_status{http_url="http://agent-service:8084/readyz",http_status_class="2xx"} == 1',
    }.items():
        eventually(lambda q=query:metric(q),name)
    query=urlencode({"query":f'{{service_name="agent-service"}} | trace_id = "{read_trace}"',"start":str(time.time_ns()-300_000_000_000),"limit":20})
    eventually(lambda:get(endpoint("loki",3100)+"/loki/api/v1/query_range?"+query)["data"]["result"],"Loki log linked to HTTP trace")
    correlated_query = urlencode({"query": f'{{service_name="agent-service"}} | assistance_id = "{assistance["assistance_id"]}"', "start": str(time.time_ns()-300_000_000_000), "limit":20})
    eventually(lambda:get(endpoint("loki",3100)+"/loki/api/v1/query_range?"+correlated_query)["data"]["result"], "Loki assistance correlation fields")
    print("Agent telemetry verified: logs, metrics, traces, PostgreSQL, Kafka, readiness and Collector outage",flush=True)

    if control is not None:
        verify_failures(api, client, agent, path, assistance, endpoint, control, agent_base, eventually, metric)


def verify_failures(api, client, agent, path, assistance, endpoint, control, agent_base, eventually, metric):
    def raw(url, token=None):
        request = Request(url, headers={"Authorization": "Bearer " + token} if token else {})
        try:
            response = urlopen(request, timeout=12)
        except HTTPError as error:
            response = error
        with response:
            return response.status, response.read()

    def ready(status):
        return raw(endpoint("agent-service", 8084) + "/readyz")[0] == status

    assert raw(agent_base + path)[0] == 401
    assert raw(agent_base + path, "invalid-token")[0] == 401
    assert raw(agent_base + "/api/agent/assignments/not-a-uuid", agent)[0] == 400
    eventually(lambda: metric('http_server_requests_total{service_name="agent-service",http_response_status_code="401"}'), "unauthorized request metrics")
    series = metric('http_server_requests_total{service_name="agent-service"}')
    for entry in series:
        route = entry["metric"].get("http_route", "")
        assert assistance["assistance_id"] not in route and path.rsplit("/", 1)[-1] not in route, route
    print("Authorization failures and bounded route labels: PASS", flush=True)

    control("stop", "client-service")
    try:
        status, body = raw(agent_base + path + "/workspace", agent)
        assert status == 503 and b'profile' not in body, (status, body)
    finally:
        control("up", "-d", "--wait", "client-service")
    eventually(lambda: raw(agent_base + path + "/workspace", agent)[0] == 200, "client-service outage recovery")
    eventually(lambda: metric('http_server_requests_total{service_name="agent-service",http_response_status_code="503"}'), "dependency error metrics")

    control("stop", "kafka")
    try:
        eventually(lambda: ready(503), "Kafka outage readiness")
        assert raw(endpoint("agent-service", 8084) + "/healthz")[0] == 204
        need = api("POST", "/api/client/needs", client, {"purpose":"WORKING_CAPITAL", "requested_amount_kopecks":10000000, "requested_term_months":12}, headers(), 201)
        queued = api("POST", "/api/client/assistance-requests", client, {"need_id":need["need_id"], "expected_need_version":need["need_version"], "consent_version":1}, headers(), 201)
    finally:
        control("up", "-d", "--wait", "kafka")
    eventually(lambda: ready(204), "Kafka recovery readiness")
    def queued_assignment():
        page = api("GET", "/api/agent/assignments", agent)
        found = [item for item in page["items"] if item["assistance_id"] == queued["assistance_id"]]
        assert len(found) <= 1, "duplicate assignment after Kafka recovery"
        return len(found) == 1
    eventually(queued_assignment, "durable assistance delivery after Kafka outage")

    sql_errors = 'smartcredit_operations_total{service_name="agent-service",operation_kind=~"db.query|db.pool",outcome="error"}'
    previous_errors = sum(float(item["value"][1]) for item in metric(sql_errors))
    control("stop", "postgres")
    try:
        eventually(lambda: ready(503), "PostgreSQL outage readiness")
        assert raw(endpoint("agent-service", 8084) + "/healthz")[0] == 204
        status, body = raw(agent_base + "/api/agent/assignments", agent)
        assert status in (500, 503) and b'items' not in body, (status, body)
    finally:
        control("up", "-d", "--wait", "postgres")
    eventually(lambda: ready(204), "PostgreSQL recovery readiness")
    eventually(lambda: raw(agent_base + path + "/workspace", agent)[0] == 200, "database pool recovery")
    eventually(lambda: sum(float(item["value"][1]) for item in metric(sql_errors)) > previous_errors, "SQL failure metrics increase")

    control("restart", "agent-service")
    eventually(lambda: ready(204), "agent restart readiness")
    eventually(lambda: raw(agent_base + path + "/workspace", agent)[0] == 200, "agent restart access recovery")
    print("Dependency failures, readiness/liveness and agent restart: PASS", flush=True)
