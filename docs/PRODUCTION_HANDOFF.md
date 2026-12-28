# AtlasVPN Production Readiness Implementation — Handoff & Verification Log

Date: 2026-12-28 • Branch: `feature/production-plan`

> **Honesty & Gate Policy:** No skipped database test, unexecuted live-host ACME run, unexecuted GUI import test, or Iranian ISP pilot is marked as passed. Automated code/unit/build checks verified locally are separated explicitly from live-environment gates that still require running on isolated staging/pilot infrastructure.

---

## Release Gate Status

| Gate | Status | Notes |
|---|---|---|
| Local Go `vet`, unit tests, and builds (`backend/`, `agent/`) | **PASS** | All packages build cleanly; 26 backend unit tests/subtests + 4 agent unit tests pass. |
| Local Web TypeScript + Vite production build (`web/`) | **PASS** | `tsc --noEmit && vite build` passed; admin chunks split from public portal (main chunk 715.38 kB → 436.94 kB). |
| PostgreSQL 17 + `pgcrypto` integration suite (`TestStore`, `TestTelegramConsole`) | **UNTESTED LOCALLY** | Docker engine and `psql` are unavailable in this Windows dev environment; CI workflow `.github/workflows/ci.yml` enforces `REQUIRE_DB_TESTS=true` and fails if any DB test skips. |
| Live IP-HTTPS Certbot 5.4+ issuance & renewal (02) | **UNTESTED (REQUIRES LIVE HOST)** | Scripts and Caddyfiles are implemented (`deploy/scripts/setup-ip-https.sh`, `deploy/scripts/check-tls-cert.sh`). Must execute staging + production issuance and two renewals on Iran host. |
| Live Xray binary validation & E2E traffic fixture (04/05/11) | **UNTESTED (REQUIRES LINUX/XRAY HOST)** | Unit tests verify JSON config output, per-inbound filtering, fail-closed errors, and agent persistence; live pinned Xray run required on staging host. |
| Real OS/App GUI compatibility matrix (08/09) | **UNTESTED (REQUIRES DEVICES)** | Matrix initialized in `docs/client-results.md` with all device rows marked `UNTESTED`. |
| 7-day Iranian ISP pilot & backup restore drill (10/11) | **UNTESTED (REQUIRES PILOT INFRA)** | Synthetic probe (`deploy/scripts/synthetic-e2e-probe.sh`) and restore drill (`deploy/scripts/restore-drill.sh`) ready to execute. |

---

## Task-by-Task Handoff Summary

### 01 • Safe Baseline & Stop Accidental Sales
- **Files & Migrations:** `backend/migrations/016_telegram_modes_and_payments.sql`, `backend/cmd/telegram/main.go`, `backend/internal/telegram/{mode.go,mode_test.go,poll.go,conversation.go,changes.go,console.go,bot_test.go}`, `backend/internal/handlers/telegram_test.go`, `backend/internal/database/database.go`, `deploy/cloudflare/worker.js`, `.github/workflows/ci.yml`, `README.md`, `TELEGRAM.md`.
- **Changes:** Explicit `TELEGRAM_BOT_MODE` (`disabled` default, `support_only`, `sandbox`, `live_stars`, `live_card`), mandatory non-empty `TELEGRAM_SANDBOX_USER_IDS` allowlist before sandbox account creation, server-side gating on callbacks/commands/approvals/web console, quarantined `deploy/cloudflare/worker.js` & rejected `CFWorkerHost`, serialized migrations via PostgreSQL advisory lock, CI job with PostgreSQL 17 + `pgcrypto` failing on skipped DB tests, updated `TestStore` for real menu rows and receipt review flow.
- **Newly Passing Regression Tests:** `TestBotModeDefaultsAndGating`, `TestBuildNodeConfigRejectsCFWorkerAndMissingBridgeSecret`.
- **Rollback:** Set `TELEGRAM_BOT_ENABLED=false` and `TELEGRAM_BOT_MODE=disabled` (leaves VPN access intact).

### 02 • Trusted HTTPS Without Buying a Domain
- **Files:** `deploy/iran/{Caddyfile,docker-compose.yml,.env.example}`, `deploy/france/{Caddyfile,docker-compose.yml}`, `deploy/scripts/{setup-ip-https.sh,check-tls-cert.sh}`, `backend/internal/handlers/{middleware.go,middleware_test.go,helpers.go,public_sub_test.go}`, `backend/cmd/server/main.go`.
- **Changes:** Iran proxy serves ACME HTTP-01 only on TCP 80 and HTTPS on `:2096` with Certbot 5.4+ short-lived IP SAN cert + twice-daily renewal + TLS expiry probe (`<72h` warn, `<24h` page); France origin secured via TLS 1.3 private mTLS on `:8444` limited to public routes; Chi raw logger replaced by `RedactingRequestLogger` (route templates only); `Cache-Control: no-store` & `Referrer-Policy: no-referrer` on secret paths; canonical validated HTTPS origin ignoring arbitrary `X-Forwarded-Host`; reserved system ports rejected in API & UI.
- **Newly Passing Regression Tests:** `TestRedactingRequestLoggerNeverLogsSecretTokens`, `TestCanonicalPublicBaseURLIgnoresSpoofedForwardedHost`.
- **Rollback:** Stage HTTPS on a distinct socket alongside existing listeners; never redirect cleartext secret URLs and never revert to exposed tokens.

### 03 • Isolate Administration and Secrets
- **Files & Migrations:** `backend/migrations/014_security_and_audit.sql`, `backend/internal/config/{config.go,config_test.go}`, `backend/internal/agentclient/{client.go,client_test.go}`, `backend/internal/auth/{auth.go,totp.go,auth_test.go}`, `backend/internal/handlers/{auth.go,middleware.go,nodes.go,users_subs.go,dashboard.go}`, `agent/cmd/agent/main.go`, `deploy/scripts/{gen-certs.sh,setup-ubuntu24.sh}`, `web/src/api/client.ts`, `web/src/pages/admin/LoginPage.tsx`, `web/src/components/AdminLayout.tsx`.
- **Changes:** France panel bound privately (`127.0.0.1:8080`); UFW + `DOCKER-USER` source-IP firewalling; production startup rejects placeholder secrets, wildcard CORS, HTTP agent mode, and disabled TLS verification; TLS 1.3 minimum on agent & bridge; split certificate mounts per service + `--rotate` overlapping CA rotation + dedicated `bridge_secret` (no node-ID fallback); live DB role/active/session/token_version verification on every request; HttpOnly revocable cookie sessions + CSRF header + TOTP MFA + password-change session revocation; separated `publicApi` and `api`; redacted secrets from list views + audited reveal/rotate/kill/policy logs.
- **Newly Passing Regression Tests:** `TestValidateProductionRejectsInsecureConfig`, `TestValidateProductionAcceptsHardenedConfig`, `TestNewRejectsProductionWithoutMTLS`, `TestDisabledAdminAndRevokedSessionLoseAccessImmediately`, `TestTOTPGenerateAndVerify`, `TestRateLimiterEnforcesLimit`, `TestTrustedClientIPIgnoresSpoofedHeaderFromUntrustedSource`.
- **Rollback:** Rotate compromised certs via `gen-certs.sh --rotate` and revoke admin sessions via `POST /api/v1/auth/logout-all`.

### 04 • Authoritative Exit and Access Policy
- **Files:** `backend/internal/services/{entitlement.go,entitlement_test.go,vpn.go}`, `backend/internal/xray/{config.go,config_test.go}`.
- **Changes:** Single authoritative `EvaluateEntitlement` evaluator used across feeds, portal, full config, and live sync; fail-closed on missing restriction lookup, malformed/deleted targets, or Iran edge with no usable active exit; per-inbound client filtering; bridge-only foreign exits by default (no implicit direct-exit publication); strict REALITY keypair/non-empty shortId validation; IPv4/IPv6/hostname private/loopback/link-local denial; preserved hidden 10-click `iran_direct` toggle with audit logging.
- **Newly Passing Regression Tests:** `TestEvaluateEntitlementTwoEdgesTwoExitsRestrictedTrial`, `TestEvaluateEntitlementNoImplicitDirectExitWhenEdgesKilled`, `TestBuildNodeConfigFailClosedOnEdgeWithoutExit`, `TestBuildNodeConfigPerInboundFilteringAndBridgeOnlyExit`.
- **Rollback:** Re-sync affected nodes after correcting route/upstream definitions; never fall back to `direct` outbound on an edge.

### 05 • Durable Provisioning, Revocation, and Emergency Stops
- **Files & Migrations:** `backend/migrations/015_durable_sync_and_metering.sql`, `backend/internal/services/{subscriptions.go,vpn.go}`, `backend/internal/worker/worker.go`, `backend/internal/handlers/{users_subs.go,routes.go,dashboard.go}`, `agent/internal/xray/{manager.go,manager_test.go}`, `agent/cmd/agent/main.go`.
- **Changes:** Removed Telegram poller's duplicate `sync` loop and agent cert mounts; Control Plane backend is sole provisioning owner draining leased `node_sync_jobs` (`FOR UPDATE SKIP LOCKED`, bounded retries + jitter, revision gating, tombstones, operator retry endpoint); persisted `agent-state.json` (kill flag, applied revision, bounded offline lease); distinguished routine `Shutdown()` from administrative `SetKillSwitch(true)`; live `AddUser`/`RemoveUser` update saved `config.json` atomically and invalidate rollback backup on revocation; `SetGlobalKillSwitch` surfaces per-node failures and queues convergence jobs; payment/provisioning/access states tracked separately.
- **Newly Passing Regression Tests:** `TestPersistedKillSwitchSurvivesRestartAndBlocksStart`, `TestStaleRevisionAndInvalidJSONRejected`, `TestPersistUserMutationUpdatesSavedConfigPerInbound`, `TestOfflineLeaseExpiryBlocksBootAndParseStatsErrorsPropagate`.
- **Rollback:** Drain or retry `node_sync_jobs` via `POST /api/v1/system/sync-queue/{id}/retry`; never delete unacknowledged `subscription_tombstones`.

### 06 • Fair Time, Traffic, and Device Limits
- **Files:** `backend/internal/services/{entitlement.go,subscriptions.go}`, `backend/internal/worker/worker.go`, `backend/internal/handlers/users_subs.go`, `agent/internal/xray/manager.go`.
- **Changes:** Consistent freeze-aware effective expiry across portal, headers, bot, and full sync; transactional/idempotent `SetTimeFreeze` crediting only overlapping paused time; unlimited quota preserved on extension and both limits re-evaluated on reset/renewal; non-destructive cumulative stats per process epoch + `traffic_batches` deduplication + `node_stats_checkpoints` + explicit parse error propagation; single-ingress fixed-point billing (`CalculateBilledBytes`); automatic node-wide source-IP blocking disabled (warnings only); named installation profiles (`subscription_profiles`) with separate UUIDs & tokens sharing one quota.
- **Newly Passing Regression Tests:** `TestEvaluateEntitlementTimeFreezeAndQuota`, `TestCalculateBilledBytesFixedPoint`, `TestOfflineLeaseExpiryBlocksBootAndParseStatsErrorsPropagate`.
- **Rollback:** Reset `time_freeze` via transactional unfreeze; cumulative checkpoints remain idempotent across restarts.

### 07 • Payment Integrity and Bot Recovery
- **Files:** `backend/migrations/016_telegram_modes_and_payments.sql`, `backend/internal/telegram/{poll.go,conversation.go,orders.go,changes.go,console.go,bot_test.go,mode_test.go}`.
- **Changes:** Support-only independence from sales; Telegram Stars (XTR) invoice/pre-checkout/unique-charge-ID/refund/`/paysupport` flow behind `live_stars`; `walletPay` validates renewal target under lock before debit and rolls back completely on failure before enqueuing explanation; `approve` requires `status='submitted'`; immutable `financial_ledger` + order snapshots + bounded order-code retries + trial-to-paid conversion removing trial restrictions + referral reward on first settled paid sub; receipt retention expiry (`receipt_expires_at`), message priorities, and ownership/ban recheck before delayed sensitive delivery.
- **Newly Passing Regression Tests:** `TestStarsPayloadRoundTripAndCardParser`, `TestBotModeDefaultsAndGating`, plus updated DB regression test in `TestStore` (disabled renewal target preserves wallet balance).
- **Rollback:** Switch `TELEGRAM_BOT_MODE=support_only` while keeping `financial_ledger` immutable.

### 08 & 09 • Dual Feed Formats, Portal UX, and Offline Help
- **Files:** `backend/internal/xray/mihomo.go`, `backend/internal/handlers/{public_sub.go,public_sub_test.go}`, `web/src/{App.tsx,vite.config.ts,types/index.ts}`, `web/src/pages/user/UserSubPage.tsx`, `deploy/iran/static/status.html`, `docs/client-results.md`.
- **Changes:** Deterministic `?format=v2ray` and `?format=mihomo` overriding browser detection, `400` on unknown format, `503 Retry-After` on DB/route outage (never empty `200 OK`); complete Mihomo YAML serializer with quoted `short-id`, unique proxy names, `select` group, `MATCH` rule, no `DIRECT` fallback; split public portal vs lazy admin chunks; rebuilt `UserSubPage` with 5 platforms (Android, iOS, Windows, macOS, Linux) and 6 app families (Hiddify, v2rayN, FlClash, Clash Verge Rev, v2rayNG, v2RayTun), clear status banners (`active`/`pending`/`frozen`/`limited`/`expired`/`unavailable`), exact Tehran expiry, `support_ref`, and locally hosted Persian offline status page `/status` on Iran Caddy.
- **Newly Passing Regression Tests:** `TestSelectFeedFormatMatrix`, `TestMihomoYAMLAndIPv6VLESSURI`.

### 10, 11 & 12 • Network Probing, Pinned Deployment, Backups & Rollout
- **Files:** `agent/Dockerfile`, `backend/Dockerfile`, `web/Dockerfile`, `deploy/france/docker-compose.yml`, `deploy/iran/docker-compose.yml`, `deploy/scripts/{backup-db.sh,restore-drill.sh,synthetic-e2e-probe.sh}`, `backend/internal/worker/worker.go`, `backend/internal/services/vpn.go`, `backend/internal/handlers/dashboard.go`, `web/src/pages/admin/SettingsPage.tsx`, `docs/rollout-and-runbooks.md`.
- **Changes:** Pinned container and Xray versions (removed `:latest`); distributed worker leases (`worker_leases`) + bounded poll concurrency; failover consecutive failure/recovery hysteresis & cooldowns; retired insecure JSON `DownloadBackup` (`410 Gone`); encrypted off-host `backup-db.sh` and isolated `restore-drill.sh`; synthetic E2E route probe script; full rollout/rollback runbook.

---

## Verification Commands & Actual Results (2026-12-28)

```powershell
# 1. Backend vet, unit tests, and build
cd backend
go vet ./...            # PASS (exit 0)
go test -count=1 -v ./... # PASS (26 unit tests/subtests passed; 2 DB tests skipped without TEST_DATABASE_URL)
go build ./...          # PASS (exit 0)

# 2. Agent vet, unit tests, and build
cd agent
go vet ./...            # PASS (exit 0)
go test -count=1 -v ./... # PASS (4 unit tests passed)
go build ./...          # PASS (exit 0)

# 3. Web TypeScript check and Vite split build
cd web
npm.cmd run build       # PASS (exit 0; main chunk 437.79 kB / 139.20 kB gzip; admin pages lazy-split)
```

---

## Midos Tunnel Feature Adoption (Phases 1–7) — Implementation Handoff

Date: 2026-12-28 • Branch: `feature/production-plan`
All new tunnel, automatic-mode, kernel, experimental-transport, and PROXY protocol v2 capabilities ship **disabled by default** via feature flags (`tunnel_feature_flags` & `ENABLE_TUNNEL_ENGINE=false`) so existing direct Trojan/TLS routes run unchanged. Zero Midos source code, scripts, binaries, or artwork were copied; all implementations are independent AtlasVPN code using maintained Go dependencies.

### Rollout limits after code review

- Apply migrations `017` and `018` in order. A deleted link retains its history and releases its loopback reservation after both agents acknowledge removal.
- Update both agents before the backend starts requesting revision-specific probes. Set `ENABLE_TUNNEL_ENGINE=true` only with the dedicated link trust bundle installed. Forward and reverse each require a verified path. Automatic requires both directions at cutover and can serve on one verified direction after a failure.
- Staging opens separate listeners. For a live edit use free ports or drain the current link before reusing its ports. To change either peer, create a replacement link, verify it, move the routes, then drain the original. A budget reset clears accounting only. Drain and reapply a stopped link to verify both peers before resuming.
- If a successful agent poll shows a missing active revision, the control plane marks the link and its job failed. Retry that job to prepare and verify both peers again. An offline peer, a poll that predates activation, or a reported stop does not trigger this repair.
- For synthetic reports set `LINK_REVISION` and `LINK_DIRECTION` to the current linked path. Direct routes use revision zero. Successful reports must match the configured exit public IP. Sites with separate NAT egress need an explicit expected-egress setting before using this check.
- Fleet grants issue a single-use token for the enrollment API. The setup script accepts only `iran` and `france`. There is no fleet installation job executor. Readdress verification checks the management leaf certificate over verified TLS without sending the agent token. Refresh node health after upgrading to obtain the fingerprint of the DER certificate.
- The standalone Linux helper can plan all five modes. Only bare GRE and FOU have apply code. The panel cannot provision kernel links. Multi-exit selection has unit tests but no production routing caller. The webhook sender requires `ALLOWED_WEBHOOK_HOSTS` and still needs an alert dispatch integration.
- Local review covered the Go tests, vet, native builds, Linux amd64 and arm64 cross-builds, ten agent test runs, PostgreSQL 17 integration tests, the web production build and shell syntax. The Windows host lacked a CGO compiler for the race detector. Live Xray, kernel networking and browser workflows remain unverified.

### Dependency License Tracking (`agent/go.mod`, Go 1.24)
| Dependency | Pinned Version | License | Purpose |
|---|---|---|---|
| `github.com/xtaci/smux` | `v1.5.57` | MIT | Protocol v2 stream multiplexing with lossless half-close framing wrapper |
| `github.com/gorilla/websocket` | `v1.5.3` | BSD-2-Clause | WSS binary-framed carrier adapter |
| `github.com/quic-go/quic-go` | `v0.50.1` | MIT | Mutual-TLS 1.3 QUIC carrier adapter |
| `github.com/xtaci/kcp-go/v5` | `v5.6.18` | MIT | KCP + Reed-Solomon FEC and lab DNS-UDP/ICMP framing |
| `golang.org/x/crypto` | `v0.37.0` | BSD-3-Clause | Pinned-host SSH adapter + RFC 7748/5869/8439 lab Stealth AEAD |
| `golang.org/x/net` | `v0.39.0` | BSD-3-Clause | Bidirectional HTTP/2 gRPC carrier + Linux scoped ICMP |

### Adapter, Kernel & Workflow Compatibility Matrix

| Feature / Component | Classification | Local Verification Status | Live / Staging Gate Status |
|---|---|---|---|
| `tls` (mTLS 1.3 + ClientHello fragment + padding + renewal) | Implemented (Production) | **PASS** (`TestReverseLinkEndToEndAndIdentityRejection`, `TestForwardLinkBlockedReaderIsolation`, `TestAllTenTransportAdaptersRegisteredAndRoundTrip/tls`) | `UNTESTED` (live Xray/ISP pilot) |
| `automatic` (Direct + Reverse dual-pool local failover) | Implemented (Opt-in) | **PASS** (30/30 stress runs of `TestAutomaticModeLocalFailoverAndDegradedRedundancy`) | `UNTESTED` (live 7-day pilot) |
| `ws` (WSS binary frames + origin check + ping/pong) | Implemented (Production) | **PASS** (`.../ws`) | `UNTESTED` (live proxy/ISP) |
| `grpc` (Bidirectional HTTP/2 gRPC framing + limits) | Implemented (Production) | **PASS** (`.../grpc`) | `UNTESTED` (live proxy/ISP) |
| `quic` (QUIC over mTLS 1.3) | Implemented (Production) | **PASS** (`.../quic`) | `UNTESTED` (live UDP loss/MTU) |
| `kcp` (KCP + bounded FEC + mTLS 1.3) | Implemented (Production) | **PASS** (`.../kcp`) | `UNTESTED` (live UDP loss/CPU) |
| `ssh` (Pinned host key + restricted `atlas-tunnel` channel) | Implemented (Production) | **PASS** (`.../ssh`) | `UNTESTED` (live host) |
| `tcp` (Raw synthetic stream) | Lab-Only (`lab_mode=true`) | **PASS** (`.../tcp`) | `UNTESTED` (isolated lab) |
| `stealth` (X25519 + HKDF + ChaCha20-Poly1305 + HTTP fallback) | Lab-Only (`lab_mode=true`) | **PASS** (`.../stealth` + benign 200 OK probe test) | `UNTESTED` (isolated lab) |
| `dns_udp` (DNS-shaped UDP over KCP, refuses port 53) | Lab-Only (`lab_mode=true`) | **PASS** (`.../dns_udp` + port 53 rejection) | `UNTESTED` (isolated lab) |
| `icmp` (Linux scoped ICMP, rate-limited ≤1000 pkt/s) | Linux Lab-Only (`lab_mode=true`) | **PASS** (non-lab & non-Linux rejection tested; Linux `amd64`/`arm64` compiled) | `UNTESTED` (Linux VM/namespace) |
| Linux Kernel Helper (`gre_ipsec`, `esp`, `esp_udp`, `gre`, `fou`) | Standalone helper, IPsec and ESP preview only | **PASS** (`TestKernelPlanValidationAndHub32Peers`, 32-peer hub plan, Linux `amd64`/`arm64` build) | `UNTESTED` (disposable Linux VM + strongSwan) |
| Multi-Exit Policies (`pinned`, `failover`, `weighted`, hot spares) | Policy functions only | **PASS** (`TestEvaluateGroupPolicyRestrictionAndFailoverAndWeights`) | `UNTESTED` (live load test) |
| Pooled Xray Outbounds & Centralized Route Ordering | Implemented | **PASS** (`TestBuildNodeConfigPooledLinksAndFailClosedMissingLink`, `TestCentralizedRouteOrderingAndDisabledFirstRoute`) | `UNTESTED` (pinned Xray container) |
| Visual Isometric Topology Editor + Bilingual (`fa`/`en`) + Diagnostics/Fleet UI | Implemented | **PASS** (`tsc --noEmit && vite build`, lazy split chunks, public bundle isolated) | `UNTESTED` (Playwright/browser E2E) |
| PostgreSQL 17 migrations `017` and `018` | CI and local disposable database | **PASS** (`TestTunnelLifecyclePostgres` and required DB suites) | `UNTESTED` (staging DB) |
| Go race detector | Agent CI | `UNTESTED LOCALLY` (CGO unavailable) | Check CI result before rollout |

### Phase-by-Phase Files & Rollback Summary
- **Phase 1 (Schema, Validation, Two-Peer API & Worker):** `backend/migrations/017_tunnels_fleet_ops.sql`, `backend/migrations/018_tunnel_listener_release.sql`, `backend/internal/models/{models.go,tunnel.go}`, `backend/internal/services/{tunnel_validation.go,tunnel_validation_test.go,tunnels.go,entitlement.go,vpn.go}`, `backend/internal/xray/{config.go,config_test.go}`, `backend/internal/handlers/{tunnels.go,routes.go}`, `backend/internal/worker/{worker.go,tunnels.go,tunnels_test.go}`, `backend/internal/agentclient/client.go`, `backend/cmd/server/main.go`.
- **Phase 2 & 3 (Agent Tunnel Engine, Automatic Mode, 10 Adapters & Forwarding):** `agent/internal/tunnel/{types.go,handshake.go,adapter.go,relay.go,pool.go,supervisor.go,adapter_ws.go,adapter_grpc.go,adapter_tcp.go,adapter_quic.go,adapter_kcp.go,adapter_ssh.go,adapter_stealth.go,adapter_dns_icmp.go,tunnel_test.go,adapters_test.go}`, `agent/internal/xray/manager.go`, `agent/cmd/agent/main.go`. Note: lossless half-close framing in `relay.go` prevents a `smux@v1.5.57` `tryHalfCloseCleanup()` buffer-truncation race during simultaneous half-close.
- **Phase 4 (Linux Kernel Helper & Multi-Exit Policies):** `agent/internal/kernel/{manager.go,manager_test.go}`, `agent/cmd/kernel-helper/main.go`, `backend/internal/services/{route_groups.go,route_groups_test.go}`.
- **Phase 5, 6 & 7 (Fleet, Visual Topology, Bilingual Admin, Diagnostics, Scripts):** `backend/internal/handlers/{fleet.go,topology.go,diagnostics.go}`, `web/src/lib/i18n.tsx`, `web/src/components/TunnelLinkFormModal.tsx`, `web/src/pages/admin/{TopologyPage.tsx,DiagnosticsPage.tsx,NodesPage.tsx,SettingsPage.tsx}`, `web/src/components/AdminLayout.tsx`, `web/src/App.tsx`, `web/src/types/index.ts`, `deploy/scripts/{gen-certs.sh,setup-ubuntu24.sh,synthetic-e2e-probe.sh,restore-drill.sh}`, `deploy/{iran,france}/docker-compose.yml`, `.github/workflows/ci.yml`.
- **Rollback Procedure:** Freeze new tunnel applies, detach `node_routes.link_id` back to direct bridge (or keep blocked if previous exit is unauthorized/unreachable), sync edge Xray at a newer revision, verify egress, drain and remove links on both peers, and disable `tunnel_feature_flags` / `ENABLE_TUNNEL_ENGINE=false`. Additive DB tables remain intact for diagnosis.
