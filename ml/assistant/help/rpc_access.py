"""Each service owns a distinct, privately mounted Unix socket."""
import os
from pathlib import Path

import grpc

from proto.assistant import help_pb2


def socket_target(role):
    path = Path(os.environ.get(f"ASSISTANT_{role.upper()}_SOCKET",
                               f"/run/smart-credit-assistant/{role}/rpc.sock"))
    if not path.is_absolute():
        raise ValueError("Assistant sockets must use absolute paths")
    return "unix:" + str(path)


class CallerAccess(grpc.ServerInterceptor):
    def __init__(self, role):
        self.role = role

    def intercept_service(self, continuation, details):
        handler = continuation(details)
        if handler is None or not handler.unary_unary:
            return handler

        def authorized(request, context):
            if details.method == "/smartcredit.assistant.Readiness/Check":
                allowed = True
            elif details.method in ("/smartcredit.assistant.AssistantService/ParseDocument",
                                      "/smartcredit.assistant.AssistantService/ReadDocumentPage"):
                allowed = self.role == "client"
            elif isinstance(request, help_pb2.HelpRequest):
                expected = help_pb2.AUDIENCE_CLIENT if self.role == "client" else help_pb2.AUDIENCE_ANALYST
                allowed = request.context.audience == expected
            elif isinstance(request, help_pb2.ParseQuestionRequest):
                roles = {"client": help_pb2.AUDIENCE_CLIENT, "bank": help_pb2.AUDIENCE_ANALYST}
                allowed = self.role in roles and roles[self.role] == request.audience
            elif isinstance(request, help_pb2.GuideRequest):
                tasks = ("purchase_description", "purchase_fragments") if self.role == "client" else ("options",)
                allowed = request.WhichOneof("task") in tasks
            else:
                allowed = self.role == "bank" and details.method in (
                    "/smartcredit.assistant.AssistantService/ExplainDecision",
                    "/smartcredit.assistant.AssistantService/SummarizeCase",
                )
            if not allowed:
                context.abort(grpc.StatusCode.PERMISSION_DENIED, "RPC unavailable for caller")
            return handler.unary_unary(request, context)

        return grpc.unary_unary_rpc_method_handler(
            authorized, request_deserializer=handler.request_deserializer,
            response_serializer=handler.response_serializer,
        )
