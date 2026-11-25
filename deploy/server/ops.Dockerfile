FROM golang:1.27.1-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
RUN CGO_ENABLED=0 GOBIN=/out go install github.com/pressly/goose/v3/cmd/goose@v3.24.1
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/dev-seed ./services/auth/cmd/dev-seed

FROM alpine:3.22
COPY --from=builder /out/ /usr/local/bin/
