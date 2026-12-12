# syntax=docker/dockerfile:1

FROM node:22-bookworm-slim AS frontend-builder
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
# --legacy-peer-deps bypasses npm 10's optional peerDependency mismatch on fdir/picomatch in web/package-lock.json.
RUN npm ci --no-audit --no-fund --legacy-peer-deps
COPY web/ ./
RUN npm run build

FROM golang:1.26-bookworm AS go-builder
WORKDIR /src
COPY go.mod go.sum ./
ARG GOPROXY=""
RUN set -eu; \
    if [ -z "$GOPROXY" ]; then \
        if curl -fsSI --max-time 3 https://proxy.golang.org >/dev/null 2>&1; then \
            export GOPROXY="https://proxy.golang.org,direct"; \
        else \
            export GOPROXY="https://goproxy.cn,direct"; \
        fi; \
    else \
        export GOPROXY; \
    fi; \
    go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY web/ ./web/
COPY --from=frontend-builder /src/web/build ./web/build
ARG VERSET_VERSION=v0.1.0-rc1
ARG VERSET_COMMIT=unknown
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath \
    -ldflags="-s -w -X main.Version=${VERSET_VERSION} -X main.Commit=${VERSET_COMMIT}" \
    -o /out/verset ./cmd/verset

# Runtime requires git >= 2.42.0 for jjengine; debian:trixie-slim ships git >= 2.47
# whereas bookworm only provides git 2.39.5.
FROM debian:trixie-slim AS runtime
RUN apt-get update && apt-get install -y --no-install-recommends \
        ca-certificates \
        curl \
        git \
        openssh-client \
        tini \
    && rm -rf /var/lib/apt/lists/*

COPY scripts/fetch-jj-binary.sh /tmp/fetch-jj-binary.sh
RUN chmod 0755 /tmp/fetch-jj-binary.sh \
    && INSTALL_DIR=/usr/local/bin /tmp/fetch-jj-binary.sh \
    && rm -f /tmp/fetch-jj-binary.sh

COPY --from=go-builder /out/verset /usr/local/bin/verset
RUN chmod 0755 /usr/local/bin/verset
COPY LICENSE /usr/share/doc/verset/LICENSE

RUN git --version && jj --version && /usr/local/bin/verset version

# Create non-root user and initialize $VERSET_DATA_DIR BEFORE declaring VOLUME.
RUN groupadd --gid 10001 verset \
    && useradd --uid 10001 --gid 10001 --home-dir /var/lib/verset --shell /usr/sbin/nologin --no-create-home verset \
    && mkdir -p /var/lib/verset \
    && chown -R 10001:10001 /var/lib/verset

ENV VERSET_DATA_DIR=/var/lib/verset \
    VERSET_HTTP_ADDR=:8080 \
    VERSET_SSH_ADDR=:2222 \
    VERSET_BASE_URL=http://localhost:8080

USER 10001:10001
WORKDIR /var/lib/verset
VOLUME ["/var/lib/verset"]
EXPOSE 8080 2222

HEALTHCHECK --interval=15s --timeout=3s --start-period=10s --retries=3 \
    CMD curl -fsS http://127.0.0.1:8080/api/v1/healthz >/dev/null || exit 1

ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/verset"]
CMD ["serve"]
