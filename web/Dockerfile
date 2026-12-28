# Pinned container image versions for repeatable builds (P1-11)
FROM node:22.14.0-alpine3.21 AS builder
WORKDIR /app
COPY package.json package-lock.json* ./
RUN npm ci --ignore-scripts --no-audit --no-fund
COPY . .
RUN npm run build

FROM caddy:2.9.1-alpine
COPY --from=builder /app/dist /srv/web
EXPOSE 80 443 8444
