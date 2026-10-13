FROM node:24-bookworm-slim AS web
WORKDIR /app/web
COPY web/package*.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM golang:1.26-bookworm AS api
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
RUN CGO_ENABLED=1 go build -trimpath -ldflags="-s -w" -o /circle ./cmd/server

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates wget \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --gid 10001 circle \
    && useradd --uid 10001 --gid circle --no-create-home circle \
    && mkdir -p /data && chown circle:circle /data
WORKDIR /app
COPY --from=api /circle ./circle
COPY --from=web /app/web/dist ./web/dist
ENV ADDR=0.0.0.0:8080 DATA_DIR=/data WEB_DIR=/app/web/dist
USER circle
EXPOSE 8080
VOLUME ["/data"]
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
  CMD wget -q --spider http://127.0.0.1:8080/readyz || exit 1
ENTRYPOINT ["/app/circle"]
