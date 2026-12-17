FROM golang:1.27.4-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS web
WORKDIR /src/build/web
COPY build/web/go.mod build/web/go.sum ./
RUN go mod download
COPY build/web/ ./
COPY web/ /src/web/
RUN go test -mod=readonly ./... && go build -mod=readonly -o /tmp/agentbot-web . && /tmp/agentbot-web -web /src/web

FROM golang:1.27.4-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY internal/ ./internal/
COPY cmd/ ./cmd/
COPY web/public/openapi.json web/public/llms.txt ./web/public/
RUN go test ./...
RUN CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/agentbot ./cmd/bot

FROM alpine:3.23@sha256:469c9ea410b9215eaee7976ba6c0639039b444be8e5d638f7abbada189971eb2 AS python
# CPython 3.12 WASI build for the run_python sandbox, pinned by SHA-256 (also
# verified again by the runtime before compilation).
ARG PYTHON_WASM_URL=https://github.com/vmware-labs/webassembly-language-runtimes/releases/download/python%2F3.12.0%2B20231211-040d5a6/python-3.12.0.wasm
ARG PYTHON_WASM_SHA256=e5dc5a398b07b54ea8fdb503bf68fb583d533f10ec3f930963e02b9505f7a763
RUN apk add --no-cache curl && curl -fsSL --retry 3 -o /python.wasm "$PYTHON_WASM_URL" && echo "$PYTHON_WASM_SHA256  /python.wasm" | sha256sum -c -

FROM alpine:3.23@sha256:469c9ea410b9215eaee7976ba6c0639039b444be8e5d638f7abbada189971eb2
RUN apk add --no-cache ca-certificates curl && addgroup -g 10001 -S bot && adduser -u 10001 -S bot -G bot
WORKDIR /app
COPY --from=build /out/agentbot ./agentbot
COPY --from=web /src/web/dist ./web/dist
COPY --from=python /python.wasm ./runtime/python.wasm
RUN chown -R root:root /app/runtime && chmod 0755 /app/runtime && chmod 0444 /app/runtime/python.wasm
USER bot
ENV PORT=:3100 ENVIRONMENT=production
EXPOSE 3100
HEALTHCHECK --interval=10s --timeout=3s --start-period=15s --retries=3 CMD wget -qO- http://127.0.0.1:3100/health/ready || exit 1
ENTRYPOINT ["/app/agentbot"]
