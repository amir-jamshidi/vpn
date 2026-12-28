# Pinned container image versions for repeatable builds (P1-11)
FROM golang:1.24.2-alpine3.21 AS builder
WORKDIR /app
RUN apk add --no-cache git ca-certificates
COPY go.mod go.sum* ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /atlasvpn-server ./cmd/server
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /atlasvpn-telegram ./cmd/telegram

FROM alpine:3.21.3
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=builder /atlasvpn-server /app/atlasvpn-server
COPY --from=builder /atlasvpn-telegram /app/atlasvpn-telegram
COPY migrations /app/migrations
ENV MIGRATIONS_DIR=/app/migrations
EXPOSE 8080
ENTRYPOINT ["/app/atlasvpn-server"]
