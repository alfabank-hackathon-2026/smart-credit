"""Model-aware health probe; no requests, prompts or credentials in output."""
from help.rpc_access import socket_target
import grpc

_METHOD = "/smartcredit.assistant.Readiness/Check"


def register_readiness(server, ready):
    def check(_request, context):
        if not ready():
            context.abort(grpc.StatusCode.UNAVAILABLE,"MODEL_NOT_READY")
        return b"ready"
    server.add_generic_rpc_handlers((grpc.method_handlers_generic_handler(
        "smartcredit.assistant.Readiness", {"Check":grpc.unary_unary_rpc_method_handler(check)}),))


def check_ready(target, timeout=2):
    target=target.replace("0.0.0.0:","127.0.0.1:").replace("[::]:","127.0.0.1:")
    try:
        with grpc.insecure_channel(target) as channel:
            return channel.unary_unary(_METHOD)(b"",timeout=timeout)==b"ready"
    except grpc.RpcError:
        return False


if __name__=="__main__":
    raise SystemExit(0 if all(check_ready(socket_target(role)) for role in ("bank", "client")) else 1)
