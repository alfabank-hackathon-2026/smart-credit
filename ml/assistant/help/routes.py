"""Deployment allowlist for inference, applied after normal request routing."""

import os

from proto.assistant import help_pb2


GENERATION_ROUTES = frozenset({"compose", "selector", "finance-compose", "finance-selector", "guide", "summary", "style", "document"})


def configured_routes(value):
    if value is None:
        return GENERATION_ROUTES
    routes = frozenset(part.strip() for part in value.split(","))
    return routes if routes <= GENERATION_ROUTES else frozenset()


ENABLED_ROUTES = configured_routes(os.getenv("ASSISTANT_GENERATION_ROUTES"))


def help_route(request, composing):
    financial = (request.mode == help_pb2.HELP_MODE_COMPARE_OPTIONS
                 or any(s.topic in (help_pb2.STATEMENT_TOPIC_AFFORDABILITY, help_pb2.STATEMENT_TOPIC_OPTION)
                        or s.id == "s:current-offer" or s.id.startswith("s:advice:offer-") for s in request.context.statements)
                 or any(e.kind in (help_pb2.EVIDENCE_KIND_FINANCIAL, help_pb2.EVIDENCE_KIND_CALCULATION)
                        for e in request.context.evidence))
    kind = "compose" if composing else "selector"
    return "finance-" + kind if financial else kind
