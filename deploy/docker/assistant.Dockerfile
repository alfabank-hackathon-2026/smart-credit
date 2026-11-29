FROM ghcr.io/astral-sh/uv:0.12.3@sha256:2d890623d310b57771ce840f0da5eed5fc6d657da05ffaa45d82797b53fa3abc AS uv
FROM python:3.12.12-slim-bookworm@sha256:593bd06efe90efa80dc4eee3948be7c0fde4134606dd40d8dd8dbcade98e669c

COPY --from=uv /uv /usr/local/bin/uv
ENV UV_PYTHON_DOWNLOADS=never \
    UV_LINK_MODE=copy \
    PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    PYTHONPATH=/app/proto/gen/python
WORKDIR /app/ml/assistant
COPY ml/assistant/pyproject.toml ml/assistant/uv.lock ml/assistant/.python-version ./
COPY ml/telemetry /app/ml/telemetry
RUN uv sync --locked --no-dev --no-editable --no-cache
COPY ml/assistant/server.py ml/assistant/readiness.py ml/assistant/document_parser.py ./
COPY ml/assistant/help ./help
COPY pkg/assistanthelp/catalog.json pkg/assistanthelp/composition-policy.json pkg/assistanthelp/question-policy.json /app/pkg/assistanthelp/
COPY ml/assistant/scenarios.json ./scenarios.json
COPY scripts/assistant_smoke.py /app/scripts/assistant_smoke.py
COPY proto/gen/python /app/proto/gen/python
RUN install -d -m 0750 -o 10001 -g 10001 /run/smart-credit-assistant/bank /run/smart-credit-assistant/client
USER 10001:10001
STOPSIGNAL SIGTERM
HEALTHCHECK --interval=5s --timeout=3s --start-period=120s --retries=6 \
    CMD [".venv/bin/python", "readiness.py"]
CMD [".venv/bin/python", "server.py"]
