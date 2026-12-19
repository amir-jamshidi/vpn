# AtlasVPN — Project Guide

## Overview & Structure
Scalable Iran -> Foreign multi-location VPN platform (VLESS + Reality over Xray-core):
- `backend/` — Go 1.24 Control Plane API + PostgreSQL 17 + Redis 7 + mTLS node communication.
  - Entry: `cmd/server/main.go`
  - Key packages: `internal/{handlers,services,models,worker,xray,agentclient,auth,database,config}`
  - Migrations: `backend/migrations/*.sql`
- `agent/` — Go Node Agent + Xray-core live supervisor (`cmd/agent/main.go`, `internal/xray/manager.go`).
- `web/` — React 19 + Vite 6 + TypeScript + Tailwind CSS v4 + TanStack Query + React Hook Form + Zod + Axios.
  - Shared UI: `src/components/ui/{primitives.tsx,button.tsx,toast.tsx}`, `src/components/{AdminLayout.tsx,AtlasLogo.tsx}`
  - Pages: `src/pages/admin/{DashboardPage,NodesPage,SubscriptionsPage,SettingsPage,LoginPage}.tsx`, `src/pages/user/UserSubPage.tsx`
  - API & Types: `src/api/client.ts`, `src/types/index.ts`, `src/lib/utils.ts`
- `deploy/` — Docker Compose + Caddy + Ubuntu scripts for `france/` (Control Plane + Web + Exit) and `iran/` (Edge Relay + Sub Proxy).

## UI / UX Conventions (`web/`)
- **Language & Direction:** Persian (`fa`), RTL (`dir="rtl"`), `Peyda` font (`tabular` class + `dir="ltr"` for numbers, IPs, ports, URLs, and tokens).
- **Theme:** Dark glassmorphism (`#09090b` base, `zinc-900/55` cards, `border-white/[0.07]`, `sky`/`cyan`/`emerald` accents). Preserve this aesthetic.
- **Primitives:**
  - Always use `ConfirmModal` (never browser `confirm()`) for destructive or disruptive admin actions (delete, kill/stop, restart, disable, logout).
  - Use `Switch` instead of raw `<input type="checkbox">` for toggles.
  - Keep dropdown menu items uniform in height (fixed height + single-line `truncate` text).
- **Important:** Preserve the hidden 10-click row toggle for `iran_direct` in `SubscriptionsPage.tsx`.

## Local Verification
- Frontend: `cd web && npm run build` (`tsc --noEmit && vite build`)
- Backend: `cd backend && go build ./...`
- Agent: `cd agent && go build ./...`

## Deployment Reference
- Server repo path: `/opt/atlasvpn`
- France (Control Plane + Web + Exit): `cd /opt/atlasvpn/deploy/france && docker compose up -d --build <service>` (`web`, `backend`, `exit-agent`)
- Iran (Edge Relay + Sub Proxy): `cd /opt/atlasvpn/deploy/iran && docker compose up -d --build`
- Never commit `.env`, certs, or SSH passwords to the repository.

## Communication
- Reply concisely in Persian unless asked otherwise.
