"""Exercise both real services and both JWT identities; no contract server is used."""
import json
import uuid
from urllib.request import Request, urlopen

from client_servicing_smoke import headers, wait


def upload_agent(base, token, assignment_id, requirement):
    boundary = "agent" + uuid.uuid4().hex
    fields = {"document_type": requirement["accepted_document_types"][0], "requirement_id": requirement["id"],
              "coverage_from": requirement["period"]["from"], "coverage_to": requirement["period"]["to"]}
    pieces = [f'--{boundary}\r\nContent-Disposition: form-data; name="{key}"\r\n\r\n{value}\r\n'.encode()
              for key, value in fields.items()]
    pieces.append(f'--{boundary}\r\nContent-Disposition: form-data; name="file"; filename="agent.txt"\r\nContent-Type: text/plain\r\n\r\nSynthetic agent document\r\n--{boundary}--\r\n'.encode())
    req = Request(base + f"/api/agent/assignments/{assignment_id}/workspace/documents", data=b"".join(pieces), method="POST",
                  headers={"Authorization":"Bearer " + token, "Idempotency-Key":str(uuid.uuid4()), "Content-Type":f"multipart/form-data; boundary={boundary}"})
    with urlopen(req, timeout=30) as response:
        return json.load(response)


def run_agent_workflow(api, base, agent_base, client, login, sql, original_id):
    agent_id = str(uuid.uuid4())
    sql("auth_db", f"INSERT INTO users(id,email,full_name,password_hash,role) SELECT '{agent_id}','workflow-agent@smart-credit.test','Workflow Agent',password_hash,'AGENT' FROM users WHERE email='analyst@smart-credit.test';")
    sql("agent_db", f"INSERT INTO agents(id,is_active) VALUES('{agent_id}',true);")
    agent = login("workflow-agent@smart-credit.test")
    original = api("GET", f"/api/client/applications/{original_id}", client)
    form = original["form"]
    need = api("POST", "/api/client/needs", client, {"purpose":form["purpose"], "requested_amount_kopecks":form["amount"]["amount_kopecks"], "requested_term_months":form["term_months"]}, headers(), 201)
    a = api("POST", "/api/client/assistance-requests", client, {"need_id":need["need_id"], "expected_need_version":need["need_version"], "consent_version":1}, headers(), 201)
    assistance_id = a["assistance_id"]
    page = wait(lambda: api("GET", "/api/agent/assignments", agent), lambda p:any(i["assistance_id"]==assistance_id for i in p["items"]), "real agent assignment")
    assignment = next(i for i in page["items"] if i["assistance_id"] == assistance_id)
    assignment_id = assignment["assignment_id"]
    agent_path = f"/api/agent/assignments/{assignment_id}"
    api("POST", agent_path + "/accept", agent, headers=headers(assignment["assignment_version"]), want=202)
    wait(lambda: api("GET", agent_path, agent), lambda i:i["status"]=="ACTIVE", "real grant activation")
    workspace_path = agent_path + "/workspace"
    client_path = f"/api/client/assistances/{assistance_id}/workspace"
    workspace = api("GET", workspace_path, agent)
    product = next(p for p in workspace["products"] if p["id"] == original["product_id"])
    recommendation = api("POST", workspace_path + "/recommendations", agent,
                         {"need_version":workspace["need"]["need_version"], "profile_version":workspace["profile_version"], "kind":"PRODUCTS",
                          "options":[{"product_id":product["id"], "product_version":product["version"]}], "selected_product_id":product["id"], "reason":"Сумма, срок и цель соответствуют каталогу; решение принимает банк."}, headers(workspace["need"]["need_version"]))
    body = {"recommendation_id":recommendation["id"], "recommendation_version":recommendation["version"], "need_version":workspace["need"]["need_version"], "product_id":product["id"]}
    review_headers = headers(recommendation["version"])
    confirmed = api("POST", client_path + "/recommendation-review", client, body, review_headers)
    replay = api("POST", client_path + "/recommendation-review", client, body, review_headers)
    app_id = confirmed["application"]["id"]
    if replay["application"]["id"] != app_id:
        raise AssertionError("recommendation replay created a second application")
    wait(lambda: sql("agent_db", f"SELECT application_id FROM assignments WHERE id='{assignment_id}';"), lambda value:value==app_id, "agent scope transfer through Kafka")
    workspace = api("GET", workspace_path, agent)
    requirements = [r for r in workspace["application"]["requirements_plan"]["items"] if r["kind"]=="DOCUMENT"]
    document = upload_agent(agent_base, agent, assignment_id, requirements[0])
    before = api("GET", f"/api/client/applications/{app_id}", client)
    if before["documents"]:
        raise AssertionError("staged agent document changed the application before approval")
    package = api("POST", workspace_path + "/packages", agent, {"base_application_version":before["version"], "context":"SUBMISSION", "document_ids":[document["id"]]}, headers(before["version"]))
    body = {"change_set_id":package["id"], "change_set_version":package["version"], "application_version":before["version"], "action":"SUBMIT"}
    sql("auth_db", "UPDATE users SET can_submit=false WHERE email='client@smart-credit.test';")
    cannot_submit = login("client@smart-credit.test")
    denied = api("POST", client_path + "/package-review", cannot_submit, body, headers(package["version"]), 403)
    if denied["code"] != "SUBMIT_NOT_ALLOWED":
        raise AssertionError("combined package submit did not check can_submit")
    sql("auth_db", "UPDATE users SET can_submit=true WHERE email='client@smart-credit.test';")
    after = api("GET", f"/api/client/applications/{app_id}", client)
    if after["version"]!=before["version"] or after["documents"]:
        raise AssertionError("forbidden combined submit partially applied the package")
    body["action"]="APPLY"
    approved = api("POST", client_path + "/package-review", client, body, headers(package["version"]))
    if approved["application"]["status"]!="DRAFT" or len(approved["application"]["documents"])!=1:
        raise AssertionError("confirmation must apply documents without sending the application")
    if sql("client_db", f"SELECT count(*) FROM outbox WHERE aggregate_id='{app_id}';")!="0":
        raise AssertionError("local package confirmation sent a bank event")
    body.update(change_set_version=approved["change_set"]["version"], application_version=approved["application"]["version"], action="SUBMIT")
    api("POST", client_path + "/package-review", client, body, headers(body["change_set_version"]))
    current = wait(lambda: api("GET", f"/api/client/applications/{app_id}", client), lambda value:value["status"]=="NEEDS_INFO", "bank request for remaining agent documents")
    workspace = api("GET", workspace_path, agent)
    docs = [upload_agent(agent_base,agent,assignment_id,req)["id"] for req in current["info_request"]["requirements"] if req["kind"]=="DOCUMENT"]
    package = api("POST", workspace_path + "/packages", agent,
                  {"base_application_version":current["version"], "context":"INFO_RESPONSE", "request_id":current["info_request"]["id"], "document_ids":docs}, headers(current["version"]))
    api("POST", client_path + "/package-review", client,
        {"change_set_id":package["id"], "change_set_version":package["version"], "application_version":current["version"], "action":"ANSWER"}, headers(package["version"]))
    latest = api("GET", f"/api/client/assistances/{assistance_id}", client)
    api("POST", f"/api/client/assistances/{assistance_id}/cancel", client, headers=headers(latest["request_version"]))
    api("GET", workspace_path, agent, want=404)
    wait(lambda:sql("agent_db",f"SELECT status FROM assignments WHERE id='{assignment_id}';"),lambda value:value=="CLOSED","agent closure through Kafka")
    closed=api("GET",agent_path,agent)
    if not closed.get("history"):
        raise AssertionError("closed assignment lost its minimal work history")
    print("Real client/agent workflow passed: recommendation, scope transfer, S3 documents, package review, can_submit, bank response and access revocation", flush=True)
