FROM golang:1.27.1-alpine AS builder

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

ARG SERVICE_PATH
ARG COMMAND_PATH=cmd/service
RUN --mount=type=cache,target=/root/.cache/go-build test -n "${SERVICE_PATH}" && \
    CGO_ENABLED=0 GOOS=linux go build \
      -trimpath \
      -ldflags="-s -w" \
      -o /out/service \
      "./${SERVICE_PATH}/${COMMAND_PATH}"

FROM builder AS auth-keygen-builder

RUN --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=0 GOOS=linux go build \
      -trimpath \
      -ldflags="-s -w" \
      -o /out/keygen \
      ./services/auth/cmd/keygen

FROM alpine:3.22 AS runtime-base

RUN apk add --no-cache ca-certificates && \
    addgroup -S app && \
    adduser -S -G app app && \
    mkdir -p /var/lib/smart-credit/documents && \
    chown -R app:app /var/lib/smart-credit

# A new Docker volume inherits directory ownership from its first image mount.
RUN mkdir -p /run/smart-credit-assistant/bank /run/smart-credit-assistant/client && \
    chown 10001:10001 /run/smart-credit-assistant/bank /run/smart-credit-assistant/client && \
    chmod 0750 /run/smart-credit-assistant/bank /run/smart-credit-assistant/client

FROM runtime-base AS auth

RUN mkdir -p /var/lib/smart-credit/auth && \
    chown app:app /var/lib/smart-credit/auth

COPY --from=builder /out/service /usr/local/bin/service
COPY --from=auth-keygen-builder /out/keygen /usr/local/bin/keygen

USER app

EXPOSE 8080

ENTRYPOINT ["/usr/local/bin/service"]

FROM runtime-base AS client

RUN apk add --no-cache poppler-utils

COPY --from=builder /out/service /usr/local/bin/service

USER app

EXPOSE 8080

ENTRYPOINT ["/usr/local/bin/service"]

FROM runtime-base AS service

COPY --from=builder /out/service /usr/local/bin/service

USER app

EXPOSE 8080

ENTRYPOINT ["/usr/local/bin/service"]
