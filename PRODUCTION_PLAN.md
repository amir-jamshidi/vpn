# AtlasVPN production readiness and implementation plan

Reviewed 2026-12-28 at `5fd2b1e` • Scope covers the checked-in defaults, application code and upstream documentation. No production hosts, live accounts, payments or subscriber traffic were inspected.

**Launch decision — hold paid rollout.** First protect the subscription URL, make access survive restarts correctly, and ensure the advertised route and billed service match. A customer who paid must either receive a working profile or see a pending order with a recovery path. Never silently send their external traffic out through an Iranian IP.

## Start here

- Keep the existing Go, PostgreSQL, Xray and React architecture for the first release. Use IP addresses for infrastructure. Keep Telegram optional. Design for a customer whose VPN is disconnected and who cannot open Telegram.
- Start with **01**. Work in small, independently reviewable changes. Each checkbox needs a regression test, changed files, a rollback note and recorded results before marking it complete. Do not mark a skipped test as passed.
- Use isolated test nodes, dummy identities and synthetic traffic. Commit no production credentials, real subscription URLs, card images, customer IPs or raw traces. Never send links to online converters or public speed-test services.
- Apply additive migrations after `013_telegram_inactive_alert.sql`. Test both a fresh database and an upgrade from 013. Backfill, compare old/new results, then switch reads. Keep old columns until rollback has been rehearsed. Serialize migrations before launching workers.
- **Before any external pilot** complete 01–07, the backup drill in 11, and the relevant import and connectivity checks in 08–10. **Before billing** complete 08–12 for the offered plans, apps and networks. Features that cannot pass stay disabled. Numbers below are proposed targets, not observed performance.

## What exists today

```text
Admin browser -> France Caddy :8080 -> React or Go /api/v1
Telegram <-> Go long poller -> PostgreSQL <- Go API + background workers
User /sub, /u, public JSON -> Iran Caddy :2096 -> France Caddy -> web/API
Go control plane -> token + mTLS :8443 -> Go agent -> local Xray API :10085
Client -> VLESS / TCP / REALITY (Vision by default) -> Iran edge
       -> Trojan / TCP / TLS :2087 -> foreign exit -> Internet
```

| Area | Implementation and behavior |
|---|---|
| Control plane | `backend/cmd/server/main.go` runs migrations, seeds the initial admin, starts Chi, JWT auth and four worker loops. PostgreSQL holds state. Redis is optional at startup. Every API replica starts workers. |
| Network | `backend/internal/xray/config.go` generates REALITY keys, listeners, routing and URIs. An edge can have one upstream or several route ports. The optional per-subscription Iran Direct policy routes matching local destinations locally. `agent/internal/xray/manager.go` validates configs with Xray, restarts on full apply and changes users live via CLI. |
| Customers | `handlers/users_subs.go` and `services/subscriptions.go` under `backend/internal/` handle users, plans, create, extend, bulk changes, disable, reset, rotate token **and** UUID, delete and freeze. One user can own many subscriptions. Each currently shares one Xray UUID across its installed copies. Zero quota means unlimited and null expiry means no time limit. |
| Delivery | `handlers/public_sub.go` and `services/vpn.go` serve a Base64-encoded list of newline-separated VLESS URIs at `/sub/{token}`. Browser detection redirects to `/u/{token}`. `?raw=1` forces **Base64**. The React page fetches `/api/v1/public/sub/{token}`. Possession of this URL grants access to the profile. |
| Bot | `backend/cmd/telegram`, `internal/telegram`, migrations 006–013. Private chats upsert by numeric Telegram ID. Advisory lock, update deduplication, order review, wallet, top-ups, discounts, referrals, one-time trials, QR, support, queued messages and admin controls exist. Default trial is 24 hours, 500 MiB and one connection. New paid bot subscriptions hard-code two connections and multiplier 1. |
| Operations | `internal/worker/worker.go` normally polls health and traffic every 30 s, online IPs every 2 min, and reminders every 15 min. Alerts cover 15% remaining, three days to expiry and three days inactive. `web/src/pages/admin/` covers servers, routes, subscriptions, finance, settings and the bot. User UI is Persian RTL. |
| Deployment | `deploy/france` combines control plane, storage, web and exit on one host. `deploy/iran` combines relay and public reverse proxy. Loss of France can break both the tunnel and subscription refresh. The Iran proxy has no independent status store. |

The customer never imports the Trojan bridge password. A Trojan-only client cannot use this feed. REALITY still uses an external TLS target and server name. Owning a domain is unnecessary, but the default target in `models/models.go` is an operational dependency. The Iran edge terminates the client tunnel and initiates a separate connection. Treat it as trusted infrastructure with visibility into connection metadata. Describe this explicitly to users.

## P0 — contain the immediate risks

### 01 • Establish a safe baseline and stop accidental sales

- [ ] In `cmd/telegram/main.go`, `telegram/poll.go`, `conversation.go`, `changes.go`, Compose and `.env.example`, implement explicit disabled, support-only and isolated sandbox modes. Default to no purchases, top-ups or trial grants. Gate commands, callbacks, pending approvals and web actions server-side. Preserve existing customers' read access. Enforce a nonempty ID allowlist before sandbox account creation.
- [ ] Rewrite `README.md` and `TELEGRAM.md` with the actual startup modes. Today `TELEGRAM_BOT_ENABLED` starts the process, but the poller writes `payment_mode='card'` and the advertised `TELEGRAM_PAYMENT_MODE` and `TELEGRAM_TEST_USER_IDS` do not isolate users. A bot pause consumes incoming updates. Stopping the process leaves VPN access in place.
- [ ] Create a CI job with disposable PostgreSQL 17 and pgcrypto. Update `TestStore` to cover the real menu rows and review flow. It still expects a test purchase after pressing a quote button. Keep replay, ownership and superadmin checks. Run baseline commands below.
- [ ] Quarantine `deploy/cloudflare/worker.js` and reject `CFWorkerHost` in production configuration. The edge sends VLESS over WebSocket to the Worker. It connects to the requested destination itself, while the exit branch expects VMess. This bypasses the intended exit policy and changes the trust boundary. Remove public diagnostics, retire any deployed copy, rotate any reused committed bridge value, and remove misleading encryption claims. Check for affected routes before switching them off.

**Pass** when a fresh installation cannot sell, mint trials or call real agents in sandbox mode, old callbacks cannot change balances, both database suites actually execute, and only the documented path can be published.

### 02 • Deliver trusted HTTPS without buying a domain

**Evidence.** Both Caddyfiles listen on HTTP. The documented proxy upstream also uses HTTP. Agent mTLS does not protect the website. Chi's [versioned logger](https://github.com/go-chi/chi/blob/v5.2.1/middleware/logger.go) writes the request URI, including bearer tokens. `requestBaseURL` trusts request headers, and the profile web-page header can disagree with the configured URL.

- [ ] Assign a stable public subscription IP. Prefer a separate listener address or host for HTTPS on TCP 443. A single-IP pilot can use `https://<public-IP>:2096` while REALITY keeps 443. Change the Caddy listener and Compose mapping together. Xray currently binds `0.0.0.0`, so a second IP on the same host also requires explicit bind addresses. Reserve ports and reject collisions in API and UI.
- [ ] Use a publicly trusted IP SAN certificate. [Let's Encrypt IP certificates](https://letsencrypt.org/2026/01/15/6day-and-ip-general-availability) last 160 hours. Use [Certbot 5.4+ webroot guidance](https://letsencrypt.org/2026/03/11/shorter-certs-certbot) with the shortlived profile and IP address option. First prove staging issuance. Serve only the ACME challenge directory over [TCP 80](https://letsencrypt.org/docs/challenge-types/). Verify external validation reaches this IP before promising service. Never distribute a staging cert.
- [ ] Persist ACME state, mount only required key material read-only and load the chain/key using [Caddy TLS](https://caddyserver.com/docs/caddyfile/directives/tls). Configure a default IP certificate for clients that omit SNI. Check renewal at least twice daily, reload on success, probe the certificate actually served, alert below 72 h and page below 24 h. Exercise two renewals, a failed renewal, reboot and a blocked validation path. If validation is unreliable, move the public endpoint to a reachable, independently validated IP. Never ask customers to trust the internal CA or skip verification.
- [ ] Keep the public proxy limited to subscription, portal, required assets and public API paths. Secure its France origin with verified private mTLS and IP SAN checks, restrict it to public routes too. Use one validated HTTPS origin for headers, JSON, QR, bot and panel, with explicit port when needed. Reject arbitrary forwarded hosts. Replace raw request logging with route templates and status codes. Use `Cache-Control: no-store`, `Referrer-Policy: no-referrer` and no third-party page assets, previews or analytics on secret paths.
- [ ] Stage HTTPS alongside any existing deployment on a distinct socket. Issue new URLs through a verified channel and rotate credentials previously exposed to HTTP or logs. Never rely on redirecting a secret sent in cleartext. For IP changes, pre-provision a second trusted IP, notify users while the first works, overlap service, and provide recovery instructions. A hard-coded IP cannot follow a DNS update.

**Pass** when stock desktop and mobile clients fetch directly with the VPN off, the chain verifies by IP through a reload, the old credentials fail after rotation, public requests cannot reach admin routes, and a synthetic secret appears nowhere in logs, cache, error reports or referrers.

### 03 • Isolate administration and secrets

- [ ] Bind the France panel privately, require protected admin access and MFA, restrict 8443 to the control plane and 2087 to authorized edges. Keep 10085 loopback-only. Remove broad openings from `deploy/scripts/setup-ubuntu24.sh`. Verify effective policy including [Docker's interaction with UFW](https://docs.docker.com/engine/network/packet-filtering-firewalls/). Check every proposed route port against actual listeners and firewall policy before publishing. The UI suggests extra ports the setup script never opens.
- [ ] In `internal/config`, `agentclient` and `agent/cmd/agent`, reject placeholder secrets, HTTP agent mode and disabled verification in production. Split certificate mounts by service. The France cert directory currently exposes the control-plane key to the exit container. Replace the disposable CA key and ten-year leaves in `gen-certs.sh` with a protected issuer, scoped identities and rehearsed overlapping rotation. Separate bridge and management keys. Require a dedicated bridge secret, remove the node-ID fallback, validate the negotiated TLS version and IP SAN. The TLS 1.3 comment alone sets no minimum.
- [ ] In `auth`, `handlers` and `web/src/api/client.ts`, enforce current role and active status on each privileged operation as TelegramConsole already does. Revoke sessions on password or role change. Separate admin and public clients, replace long-lived localStorage tokens with short revocable sessions and CSRF protection, restrict CORS and trusted proxies, bound login and link request rates. Redact node tokens, private keys, subscription credentials and receipt data from list views and exports. Audit explicit reveal, rotate, refund and kill actions.

**Pass** when a disabled admin loses access immediately, agent startup fails on missing trust material, certificate rotation preserves healthy routes and public or support roles cannot retrieve infrastructure secrets.

### 04 • Make the selected exit and access policy authoritative

- [ ] Add one entitlement evaluator under `backend/internal/services` that accepts a consistent snapshot and clock. Return reason, effective expiry, quota, permitted listener IDs and routing policy. Use it in the public API, bot, full config, live changes and workers. A failed restriction lookup must never widen access. Preserve empty-list semantics for intentionally unrestricted legacy rows. Reject malformed or deleted restricted targets.
- [ ] Fix `SyncNodeConfig` and `BuildNodeConfig`. An edge with neither usable routes nor upstream currently enters the exit branch with a direct outbound. Missing route data, inactive/killed upstream or incomplete resolution must fail closed. Explicitly block unmatched traffic and withdraw the affected profile. Preserve a last known good route only if still authorized. Keep Iran Direct off by default, disclose it and test its boundaries. Preserve the existing admin toggle while recording policy changes.
- [ ] Filter credentials **per inbound** in full configs and live add/remove. `BuildPublicSubInfo` filters trial links but `ListActiveSubscriptions`, broadcasts and agent `vlessInboundTags` can install the same UUID everywhere. Define allowed edge and exit combinations explicitly. Default to bridge-only exits. Remove implicit direct-exit publication when all edges are killed. If direct service is later approved, isolate and meter it as its own product.
- [ ] Validate nonempty REALITY short IDs, key pairs, configured target availability, version-compatible fields and clock synchronization. The generator currently also accepts an empty short ID. Validate against the [upstream REALITY example](https://github.com/XTLS/REALITY) and the pinned binary before tightening existing profiles. Test private, loopback and link-local destination denial for IPv4, IPv6 and resolved names.

**Pass** with two edges and two exits when a restricted trial works on exactly its assigned listener, other listeners reject it after both live and full sync, and loss of all exits causes zero unintended local egress. Also test a killed edge, database error and a user who opted into local routing.

### 05 • Make provisioning, revocation and emergency stops durable

- [ ] Consolidate the poller's `sync` and worker's `drainBotSync`. Both currently select the same due rows without claiming them. Make the backend the sole provisioning owner and remove unnecessary bot access to agent keys. Replace best-effort admin goroutines with a transaction that stores the business change and a durable desired revision together. Include deletes, bans, expiry, reset, rotation, route changes and bulk operations. Preserve tombstones until every affected node acknowledges.
- [ ] Extend `bot_sync` or migrate it into a shared queue with leases, bounded retries, jitter, error state and operator retry. Serialize mutations per node, reject stale revisions, and record desired/applied revision and last successful check. Reconcile after reconnect, on startup and periodically. Detect partial multi-listener updates. Avoid restarting every user's session on a duplicate add.
- [ ] In `agent/internal/xray/manager.go`, live changes currently leave the saved config stale. The kill flag is memory-only and a process exit only logs a warning. Persist the desired state atomically, distinguish routine shutdown from administrative kill, and check it before starting a saved config. Validate candidates with a timeout, wait for listeners and an authenticated test, then acknowledge. Use one process waiter, bounded crash recovery and a verified rollback that cannot reinstate revoked credentials.
- [ ] Define a bounded offline lease for previously authorized service. Enforce local expiry and revocation when known. After lease expiry stop accepting stale access. Never claim immediate revocation on disconnected nodes. Expose pending stops and existing-session behavior. `SetGlobalKillSwitch` currently discards node failures. Require explicit restore, fresh state and health before republishing.
- [ ] Track payment, provisioning and access separately. Notify “ready” only after at least one authorized usable route acknowledges. Delay the start of paid time until readiness or automatically credit the delay. Return pending and support options if no route is ready.

**Pass** when a crash after DB commit, duplicate delivery, offline node, full resync, forced reboot during kill and rejected config all converge correctly. Test old and new credentials on new connections and measure when established sessions actually stop. Proposed online revocation target is 60 s.

### 06 • Make time, traffic and device limits fair

- [ ] Use 04's evaluator for the subscription header, portal, bot and agent. Freeze currently shifts the portal expiry but headers, bot and full sync still use the stored time. Make freeze/resume transactional and idempotent. Credit only overlapping paused time, including subscriptions created or renewed mid-freeze. Continue quota enforcement. Preserve an unlimited plan on extension unless the customer explicitly changes plans. Re-evaluate both limits after every reset or renewal.
- [ ] Replace destructive `PullStats` polling. Current [Xray reset](https://github.com/XTLS/Xray-core/blob/v26.12.22/main/commands/all/api/stats_query.go) precedes delivery and database commit. Parse failures can look like zero usage. Use non-reset cumulative counters per process epoch, persistent checkpoints and a sequence. Atomically deduplicate, record deltas, ledger entries, applied rate and totals. Flush before planned restart, measure possible loss on crash and flag unknown intervals without estimating charges. Keep node totals separate from billable ingress.
- [ ] Charge exactly one ingress. The worker currently skips all exit billing if any active edge exists, even when a direct profile is served. Billing uses global × node × subscription, ignoring the route field. Hide route pricing until usage can be attributed per listener. Define fixed-point rounding and show raw and billed units clearly. Keep multipliers at 1 for the pilot.
- [ ] Disable automatic node-wide source-IP blocking. The current two-minute loop counts addresses per edge and submits unscoped IP rules. Shared carrier NAT, roaming and IPv6 changes can affect unrelated users. Start with warnings. For individual removal add named installation credentials with separate UUIDs and refresh tokens under one subscription, one shared quota, a visible slot count and self-service replacement. Credentials may be copied, so describe this as registered profiles. Keep IP observations ephemeral.

**Pass** when replaying a batch never adds usage twice, an interrupted commit is retried, a parser error raises an alert, and two customers behind the same NAT remain independent. Compare all views at expiry, exact quota, freeze, unfreeze, reset and renewal. Show unknown telemetry as unknown.

### 07 • Fix payment integrity and bot recovery

- [ ] Keep support, status, renewal reminders and setup help usable independently of sales. For digital service sales inside Telegram, [Telegram requires Stars](https://core.telegram.org/bots/payments-stars). The existing card receipt and wallet checkout should remain disabled there. If Stars availability or settlement is unsuitable for the intended users, launch a support-only bot. Review local payment availability and applicable requirements before offering any separate checkout.
- [ ] If enabling Stars, add XTR prices independent of toman records, invoice payload binding, pre-checkout validation within Telegram's deadline, and processing of `successful_payment` with a unique Telegram charge ID. Update the poller's allowed updates and structs. Reconcile missing events, implement `/paysupport`, refunds and reversals. Never grant service from a pre-checkout acknowledgment, screenshot or button alone.
- [ ] Repair legacy accounting before migrating balances. `changes.go` accepts pending or submitted approvals. `walletPay` deducts before `fulfillOrder` validates a renewal, and a bot `invalid()` can enqueue a message without making the transaction fail. Prove with a test that disabling a renewal target after quote cannot cost the buyer money. Validate ownership, order kind, quote validity, amount, ban and target under lock before any debit. Roll back every failed fulfillment, then enqueue the explanation separately.
- [ ] Record one immutable ledger event per charge, refund or adjustment. Distinguish deposits, wallet consumption, earned revenue, test data and referral grants. Preserve historical balances. Use server-side idempotency keys and bounded order-code collision retries. Snapshot price, quota, slot count, permitted routes and multiplier at purchase. Define trial-to-paid conversion so paid users lose trial restrictions. Grant referral rewards only on the first qualifying settled subscription.
- [ ] Minimize stored card snapshots, Telegram file IDs, chat payloads and identifiers. Set deletion periods and restrict receipt access. Recheck ownership and ban status before sending delayed sensitive messages. Keep existing private-chat checks, update deduplication and retry-after handling. Prioritize payment/support over broadcasts. Make reminders idempotent, optional and quiet during outages. Never request a full subscription link in support.

**Pass** with simultaneous reviewers, duplicated payment updates, stale callbacks, order-code collision, refund replay, concurrent trial claims, queue outage and missed Telegram delivery. Each successful charge funds one entitlement, each failed purchase leaves balances intact, and no trial or stale message reveals another user's profile.

## P1 — make the subscription work across clients

### 08 • Implement two reliable feed formats

**Current answer to “how many apps?”** Zero app/version/OS combinations were verified end to end in this review. Four reasonable candidates for the current feed are v2rayN, Hiddify, v2rayNG and v2RayTun. Add a complete Mihomo YAML profile to target FlClash and Clash Verge Rev as well. This gives six initial app families, four of them desktop priorities. The number of apps that understand a format is independent of the number of registered profiles a plan permits.

| App and target systems | First feed to try | Reproducible test builds, newer then older | Evidence and limits |
|---|---|---|---|
| v2rayN · Windows, Linux, macOS | Base64, Xray core first | [7.25.6](https://github.com/2dust/v2rayN/releases/tag/7.25.6) / [6.60](https://github.com/2dust/v2rayN/releases/tag/6.60) on Windows only for the older test | [VLESS subscriptions](https://github.com/2dust/v2rayN/wiki/Description-of-subscription). Record the selected core separately. [8.x packaging notes](https://github.com/2dust/v2rayN/wiki/Release-files-introduction) list Windows 10+, macOS 13.6+, Debian 12+, Ubuntu 24.04+, Fedora 36+ and RHEL 9+. Do not apply those floors retroactively. |
| Hiddify · all three desktops, Android, iOS | Base64, then YAML | [5.9.15](https://github.com/hiddify/hiddify-app/releases/tag/v5.9.15) / [2.5.7](https://github.com/hiddify/hiddify-app/releases/tag/v2.5.7) | [Upstream](https://github.com/hiddify/hiddify-app/blob/main/README.md) explicitly lists REALITY, V2Ray Base64/plain, Clash Meta and automatic updates. Best first cross-platform candidate. |
| FlClash · all three desktops, Android | Mihomo YAML | [0.9.7](https://github.com/chen08209/FlClash/releases/tag/v0.9.7) / [0.8.92](https://github.com/chen08209/FlClash/releases/tag/v0.8.92) | [Platform and import notes](https://github.com/chen08209/FlClash) list Windows 10+, macOS 12+ and Linux packages. [Historical Base64 request](https://github.com/chen08209/FlClash/issues/1264) makes universal raw import a poor assumption. Retest each build. |
| Clash Verge Rev · all three desktops | Mihomo YAML | [2.6.0](https://github.com/clash-verge-rev/clash-verge-rev/releases/tag/v2.6.0) / [2.2.3](https://github.com/clash-verge-rev/clash-verge-rev/releases/tag/v2.2.3) | [Platform list](https://github.com/clash-verge-rev/clash-verge-rev) includes macOS 11+. A [maintainer describes the YAML requirement](https://github.com/clash-verge-rev/clash-verge-rev/issues/7557). |
| v2rayNG · Android | Base64 | [2.3.15](https://github.com/2dust/v2rayNG/releases/tag/2.3.15) / [1.9.33](https://github.com/2dust/v2rayNG/releases/tag/1.9.33) | [Android client](https://github.com/2dust/v2rayNG) with multiple core options. Test the packaged Xray build. |
| v2RayTun · mobile first | Base64 | Record current store build and prior available build per OS | The portal already offers its [deep link](https://docs.v2raytun.com/deep-link). Test URL encoding, [usage headers](https://docs.v2raytun.com/overview/supported-headers) and manual paste separately. |

These are fixture versions, not minimum safe versions or download recommendations. Add the current stable release at test time. Test old binaries only in an isolated lab with synthetic credentials. [Xray 1.8.0](https://github.com/XTLS/Xray-core/releases/tag/v1.8.0) introduced REALITY. Earlier Xray cores and clients lacking REALITY or Vision support are outside this profile's support boundary. A different subscription encoding cannot add missing protocol support. Keep Shadowrocket, Streisand, other forks and native sing-box JSON unverified until separately tested.

- [ ] Preserve `/sub/{token}`, its browser redirect and `?raw=1`. Add deterministic `?format=v2ray` and `?format=mihomo` that override browser detection. Reject unknown formats. Keep one subscription with app-specific copy buttons and QR codes. Opening `/u/{token}` should always show the portal. Do not rely on User-Agent to select YAML.
- [ ] Build a single authorized route model in `services/vpn.go`. Encode VLESS using proper host/port joining, escaping and stable names. Build YAML with a serializer using [Mihomo VLESS fields](https://wiki.metacubex.one/en/config/proxies/vless/), including server, port, UUID, TCP, TLS, servername, flow, client-fingerprint, reality-opts.public-key and quoted short-id. Include unique proxy names, a selectable group and final MATCH rule to that group. No direct fallback, external conversion, remote rule downloads or insecure TLS. Validate DNS, IPv6 and UDP behavior per core before enabling related claims.
- [ ] Preserve profile title, update interval, usage and web-page headers. Today usage reports upload zero and combined billed bytes as download. Explain that convention or publish accurate totals consistently. Distinguish a missing/revoked token from database failure. Avoid empty successful feeds on temporary outages. Return a retryable 503 with Retry-After and check each app preserves its last working routes. Enforce expiry on the server even when clients cache profiles.

**Pass** with Go HTTP fixtures covering browser, ambiguous UA, raw, explicit formats, Persian names, duplicate remarks, leading-zero IDs, IPv6, no usable route, expired and revoked subscriptions. Parse golden outputs with pinned cores and compare normalized endpoints, key fields and access policy. Then run the real GUI tests below.

### 09 • Reduce failed setup and avoid support dead ends

- [ ] In `web/src/pages/user/UserSubPage.tsx`, `web/src/App.tsx` and `backend/internal/telegram/orders.go`, replace the single prominent v2RayTun action with platform and app selection, a verified import action, copyable URL, QR and short Persian steps. Add macOS and Linux. Preserve manual paste if an app does not open. Explain that copying a single server loses subscription updates. Display URLs and numbers left-to-right. Make keyboard navigation and small screens work.
- [ ] Show when access is pending, active, frozen, limited, expired or unavailable. Current portal treats all fetch errors as invalid links and always shows connection actions. Provide distinct recovery actions, last successful sync, remaining volume, exact Tehran expiry, total plan volume, renewal terms and a random support reference. Example for a transient failure — «دریافت اطلاعات اشتراک فعلاً ممکن نیست. تنظیمات فعلی را حذف نکنید و چند دقیقه دیگر دوباره تلاش کنید.»
- [ ] Split the public portal bundle from admin pages. Serve a small, locally hosted Persian help/status page from the Iran proxy even if France is unavailable. The page must contain no tokens or cached subscriber data. Include a verified support channel independent of Telegram. For account recovery, require separate proof of ownership such as a single-use recovery code issued during enrollment. A feed URL alone must never permit changing ownership, rotating credentials or spending funds.
- [ ] Test Windows 11 and supported Windows 10 environments, macOS Intel and Apple Silicon, Ubuntu 24.04 and Debian 12 or later, then older systems where packages exist. Include package trust and OS warnings, first launch, missing runtime, system proxy versus full TUN, DNS, IPv6, sleep/wake, Wi-Fi to mobile hotspot, captive portal, reconnect, removal and restoring system settings. Never instruct customers to disable device protections.
- [ ] On each offered combination, require fresh IP-HTTPS import with VPN off, correct server count, a real HTTPS request through the expected exit, refresh after route change, renewal on the same link, interrupted refresh, and rejection of the old credentials after rotation. Exercise proxy and TUN separately. An app opening or reporting ping is insufficient.

Record test rows in `docs/client-results.md` during implementation. Use PASS, FAIL, BLOCKED or UNTESTED for each cell. Only advertise combinations that passed the required capabilities. Repeat after any core, certificate chain or format change.

| Date | OS and CPU | App and core builds | Feed and mode | Import | Exit and DNS | Refresh and outage | Renew and revoke | Evidence or workaround |
|---|---|---|---|---|---|---|---|---|
| pending | Windows 11 x64 | v2rayN + Xray | Base64, TUN | UNTESTED | UNTESTED | UNTESTED | UNTESTED | Start here |

## Iran connectivity and availability

### 10 • Validate each network path with real users' conditions

[OONI's Iran findings](https://explorer.ooni.org/findings/2025-iran-blocked-whatsapp-amid-war-with-israel) show that TCP can succeed while TLS fails. [IRBlock measurements](https://irblock.org/blog-2026-10-two-years) document DNS interference and UDP loss, with explicit limitations on what external measurements can establish. [Cloudflare Radar's Q2 2026 report](https://blog.cloudflare.com/q2-2026-internet-disruption-summary) describes prolonged loss of international connectivity and partial restoration. These sources justify testing different networks. They do not establish that any particular VPN works today on a given Iranian ISP.

| Priority | Candidate | Decision rule |
|---|---|---|
| First pilot | Existing VLESS/TCP/REALITY + Vision, with the verified Trojan/TLS bridge | Smallest change to the deployed clients. Measure domestic access and cross-border bridge separately. Do not promise universal availability. |
| First redundancy investment | Two independently hosted edges and two exits with distinct failure domains | Prefer paths already stored in the user's app. Two ports on one host do not help during a host outage. Admit a second provider only after verifying its route, privacy and billing. |
| Conditional experiment | [Xray XHTTP](https://github.com/XTLS/Xray-core/discussions/4113) with a compatible core | Lab only if measurements isolate a transport problem. Separate opt-in profile, same access checks, compare against TCP on the same provider. Keep it out of legacy feeds. |
| Conditional experiment | [Hysteria 2](https://v2.hysteria.network/docs/developers/Protocol/) or [WireGuard](https://www.wireguard.com/protocol/) | Both depend on UDP. Consider only where measured UDP reliability and actual app support justify another transport. Never the sole path. |
| International connectivity unavailable | Local static help, clear degraded status, existing authorized profiles and time credits | If there is no reachable international path, a different client or certificate cannot create one. Pause affected sales, avoid reinstall advice, record outage boundaries and credit affected paid time once. |

- [ ] Replace the TCP-only `ProbeIranRoutes` verdict with a synthetic subscribed client on authorized test infrastructure. Check public profile retrieval, REALITY authentication, bridge TLS/auth, DNS and a small HTTPS response from a controlled endpoint confirming intended egress. Distinguish stale telemetry, local ISP problems, exit failure and control-plane failure. Check both the single-upstream and multi-route paths.
- [ ] Current failover filters some offline exits only at refresh and can keep all candidates when none are healthy. The default update hint is 12 hours. Track recent end-to-end success per route, require consecutive failures and recoveries, and apply cooldowns. Include already-tested alternates on first import. Show manual alternate selection where automatic switching has not been verified. Distinguish an unavailable refresh server from an unusable data path.
- [ ] Run a consent-based seven-day pilot on MCI, Irancell, Rightel and at least two fixed services such as TCI and Shatel, across two regions and peak/off-peak periods. Use test accounts, a reachable control endpoint and at least 100 attempts per provider/path spread over the week. Avoid collecting user browsing history. Report aggregate success counts and denominators, p50/p95 connect time, first byte, transfer completion, reconnect time, 30-minute disconnect rate and refresh failure. Report blackouts separately and in overall availability.
- [ ] Model loss and latency in a staging network. Compare the bootstrap script's forced MTU 1380 with measured path MTU and defaults before applying host-wide changes. Check small browsing requests, large downloads/uploads, messaging, calls, video, DNS and IPv6. Distinguish full tunnel from app proxy coverage. Never infer a user's DNS privacy from server configuration alone.

**Proposed pilot gate** per advertised network under reachable conditions — at least 98% successful cold starts and 99% feed refreshes, p95 first usable HTTPS response within 8 s, alternate recovery within 30 s if sold as automatic, and zero unexpected egress or credential disclosures. Publish limitations for failing combinations and repeat after major network changes. Use this small sample to decide whether to expand the pilot, not to promise an SLA.

### 11 • Make deployment repeatable and prove recovery

- [ ] Pin Xray, geodata and container images by reviewed version and digest. `agent/Dockerfile` currently copies `latest`. Build both Go binaries and the bot in Linux CI. Run real pinned Xray config validation, user add/remove, stats parsing, bridge certificate rejection, crash/restart and an end-to-end traffic fixture. Include both roles, multi-route and Iran Direct data files. Record image and data checksums. Stage upgrades on a single node.
- [ ] Keep one active worker owner or implement distributed leases for every loop before adding replicas. Bound node polling concurrency and deadlines. Batch usage writes, count failures and monitor oldest unprocessed job. Load test at twice forecast peak including a refresh burst after an outage. Track saturation, DB pool waits, poll duration, provision delay, traffic gaps, certificate expiry and delivery failures. Keep tokens, Telegram IDs, client IPs and destinations out of metrics labels.
- [ ] Move storage and admin services out of the public exit's failure domain as capacity grows. Give services separate DB permissions. Keep management access private. Use encrypted off-host PostgreSQL backups and WAL archiving, with recovery keys stored separately. `deploy/scripts/backup-db.sh` uses a fixed container name and local gzip. `DownloadBackup` exports secret-bearing tables, omits orders and transactions, and returns empty arrays on query failure. Restrict or remove that export. It cannot restore the business.
- [ ] Restore to an isolated host with outbound delivery and agent sync disabled. Reconcile balances, orders, trial history, revocations and queue offsets before resuming. Verify that old grants and messages do not replay. Proposed targets are at most 15 minutes of lost data and recovery within two hours. Rehearse quarterly, including a lost France host, CA rotation and lost subscription IP.

### 12 • Roll out and roll back

1. Deploy additive schema and readers first, with sales and experimental transports off. Preserve a tested image and config rollback. Compare access decisions and billing in shadow mode using sanitized data.
2. Run staff-only staging, then consenting pilot accounts. Check the client results and network report. Expand to 5%, 25% and 100% of eligible users with at least one peak period at each stage. Keep the prior feed contract and known-good routes available throughout migration.
3. Stop immediately for wrong egress, access after confirmed revocation, duplicate billing, secret leakage or widespread refresh loss. Freeze sales, isolate affected routes, preserve the current ledger and latest revocations, revert only compatible binaries/configs and retest. Never roll back to exposed keys, HTTP links or a database snapshot that resurrects access.
4. Publish Persian setup, privacy, fair-use, support and outage-credit instructions. Track time to first working connection, failed setup by app, paid-but-pending orders, renewal success, refunds and support resolution time. Review weekly without linking browsing activity to accounts.

## Reproduce the baseline

Run from the repo root in PowerShell. Use a disposable PostgreSQL instance only. The integration tests create and drop schemas. CI must fail if the required database tests skip.

```powershell
Push-Location backend
go test -count=1 -v ./...
go vet ./...
# Set TEST_DATABASE_URL in the test environment before the integration run.
go test -p 1 -count=1 -v ./internal/telegram ./internal/handlers
Pop-Location

Push-Location agent
go test -count=1 -v ./...
go vet ./...
Pop-Location

Push-Location web
npm.cmd ci --ignore-scripts --no-audit --no-fund
npm.cmd run build
Pop-Location
```

**Review baseline.** Windows, Go 1.27.2 and Node 22.18.0. Both Go modules passed `go vet ./...` and compiled during `go test -count=1 -v ./...`. Only `TestPricing` executed assertions. `TestStore` and `TestTelegramConsole` skipped without `TEST_DATABASE_URL`. The agent has no tests. Docker Desktop's engine was unavailable. TypeScript and Vite built successfully with a 715.38 kB minified JavaScript chunk (211.30 kB gzip). No database, live Xray, certificate issuance, app import, payment or Iranian ISP results are claimed.

**Handoff for each change** — record task number, files and migrations, newly passing regression test, commands and actual results, operational risk, rollback procedure and remaining unverified behavior. Keep the status of each release gate explicit.
