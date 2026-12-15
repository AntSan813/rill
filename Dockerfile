# syntax=docker/dockerfile:1

# Stage 1: Build the React 19 / TypeScript web bundle
FROM node:22-bookworm-slim AS frontend-builder
WORKDIR /src
COPY package.json package-lock.json ./
COPY frontend/package.json ./frontend/
RUN npm ci
COPY frontend ./frontend
COPY scripts/release-vite.mjs ./scripts/release-vite.mjs
COPY internal/api/public_content.json ./internal/api/public_content.json
RUN npm run typecheck && node scripts/release-vite.mjs

# Stage 2: Compile Go binaries with CGO (SQLite3 + libopus)
FROM golang:1.26-bookworm AS go-builder
RUN apt-get update && apt-get install -y --no-install-recommends \
      build-essential \
      pkg-config \
      libopus-dev \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=1 go build -trimpath -o /out/rill ./cmd/rill \
 && CGO_ENABLED=1 go build -trimpath -o /out/rill-access ./cmd/rill-access

# Stage 3: Minimal runtime image
FROM debian:bookworm-slim AS runtime
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates \
      libopus0 \
      tzdata \
    && rm -rf /var/lib/apt/lists/* \
    && useradd --system --uid 10001 --home-dir /app --shell /usr/sbin/nologin rill

WORKDIR /app
COPY --from=go-builder /out/rill /usr/local/bin/rill
COPY --from=go-builder /out/rill-access /usr/local/bin/rill-access
COPY --from=frontend-builder /src/frontend/dist /app/web
COPY LICENSE /app/LICENSE
COPY frontend/src/fonts/OFL.txt /app/licenses/OFL.txt
RUN mkdir -p /data && chown -R rill:rill /app /data

USER rill
EXPOSE 8768
VOLUME ["/data"]

ENV FINALFM_TEXT_PROVIDER=auto \
    FINALFM_SPEECH_PROVIDER=auto

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD ["/usr/local/bin/rill", "-healthcheck"]

ENTRYPOINT ["/usr/local/bin/rill"]
CMD ["-addr", "0.0.0.0:8768", "-data", "/data", "-web", "/app/web", "-env", "", "-production-controls"]
