# Pinned versions for repeatable builds (P1-11). Update digests after reviewing upstream releases.
ARG XRAY_IMAGE=ghcr.io/xtls/xray-core:25.12.8

FROM golang:1.24.2-alpine3.21 AS builder
WORKDIR /app
RUN apk add --no-cache git ca-certificates
COPY go.mod go.sum* ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /atlasvpn-agent ./cmd/agent

FROM ${XRAY_IMAGE} AS xray-src

FROM alpine:3.21.3
RUN apk add --no-cache ca-certificates tzdata
COPY --from=xray-src /usr/local/bin/xray /usr/local/bin/xray
COPY --from=xray-src /usr/local/share/xray /usr/local/share/xray
COPY --from=builder /atlasvpn-agent /usr/local/bin/atlasvpn-agent
RUN mkdir -p /etc/xray /etc/atlasvpn/certs/ca /etc/atlasvpn/certs/node /etc/atlasvpn/certs/bridge
ENV XRAY_BIN=/usr/local/bin/xray
ENV XRAY_CONFIG_PATH=/etc/xray/config.json
EXPOSE 443 8443
ENTRYPOINT ["/usr/local/bin/atlasvpn-agent"]
