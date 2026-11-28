"""Read native Ollama streaming privately; never expose unvalidated fragments."""
import http.client
import json
import time
from urllib.parse import urlsplit

from .observability import first_model_token, note_model_usage


def read_ollama_stream(request, timeout):
    started = time.monotonic()
    deadline = started + timeout
    url = urlsplit(request.full_url)
    connection_type = http.client.HTTPSConnection if url.scheme == "https" else http.client.HTTPConnection
    if url.scheme not in ("http", "https") or not url.hostname:
        raise ValueError("Invalid model endpoint")
    connection = connection_type(url.hostname, url.port, timeout=timeout)
    try:
        path = url.path or "/"
        if url.query:
            path += "?" + url.query
        connection.request("POST", path, body=request.data, headers=dict(request.header_items()))
        transport_socket = connection.sock
        def remaining(configure_socket=True):
            budget = deadline - time.monotonic()
            if budget <= 0:
                raise TimeoutError("Model stream deadline")
            if configure_socket and transport_socket is not None and transport_socket.fileno() >= 0:
                transport_socket.settimeout(budget)
        remaining()
        with connection.getresponse() as response:
            if response.status != 200:
                raise OSError("Model stream unavailable")
            pieces = []
            size = 0
            observed = False
            for _ in range(4096):
                remaining()
                raw = response.readline(65537)
                remaining(False)
                if not raw or len(raw) > 65536:
                    raise ValueError("Incomplete or oversized model stream")
                if not raw.strip():
                    continue
                chunk = json.loads(raw)
                if not isinstance(chunk, dict):
                    raise ValueError("Invalid model stream")
                if "error" in chunk:
                    raise OSError("Model stream unavailable")
                message = chunk.get("message", {})
                if not isinstance(message,dict):
                    raise ValueError("Invalid model message")
                piece = message.get("content",chunk.get("response",""))
                if not isinstance(piece, str):
                    raise ValueError("Invalid model content")
                if piece and not observed:
                    first_model_token(time.monotonic()-started)
                    observed = True
                size += len(piece.encode("utf-8"))
                if size > 65536:
                    raise ValueError("Model content too large")
                pieces.append(piece)
                if chunk.get("done") is True:
                    if chunk.get("done_reason") == "length":
                        note_model_usage(chunk)
                        raise ValueError("Model generation truncated")
                    return {**chunk, "response":"".join(pieces)}
            raise ValueError("Too many stream chunks")
    finally:
        connection.close()
