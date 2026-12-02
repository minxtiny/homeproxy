# Stage 1: Build React + Vite frontend
FROM node:22-alpine AS frontend-builder
WORKDIR /app/frontend
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci
COPY frontend/ ./
RUN npm run build

# Stage 2: Build Go control-plane binary
FROM golang:1.22-alpine AS backend-builder
WORKDIR /app/backend
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ ./
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/homeproxy ./cmd/homeproxy

# Stage 3: Runtime image with sing-box + homeproxy + static assets
FROM ghcr.io/sagernet/sing-box:v1.14.6 AS singbox-bin

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata \
    && mkdir -p /data /app/static

COPY --from=singbox-bin /usr/local/bin/sing-box /usr/local/bin/sing-box
COPY --from=backend-builder /out/homeproxy /app/homeproxy
COPY --from=frontend-builder /app/frontend/dist /app/static

ENV HOMEPROXY_LISTEN=":8080" \
    HOMEPROXY_DB_PATH="/data/homeproxy.db" \
    HOMEPROXY_SINGBOX_BIN="/usr/local/bin/sing-box" \
    HOMEPROXY_SINGBOX_CONFIG="/data/singbox.json" \
    HOMEPROXY_STATIC_DIR="/app/static"

VOLUME ["/data"]
EXPOSE 8080

ENTRYPOINT ["/app/homeproxy"]
