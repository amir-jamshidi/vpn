# AtlasVPN implementation brief for Midos Tunnel features

**Assignment for the coding agent** — Implement the full roadmap below in AtlasVPN. Start with one working reverse link between two agents. Continue through the transport matrix, kernel networking, fleet automation, visual designer and operations tools. Each phase should leave a working system that can run with all new features off. This document records a source review and proposed design. No runtime capability or live performance result is implied.

Reviewed AtlasVPN at `4a9f0e2` and [Midos Tunnel 2.6.9 at ed4da6a][midos]. Recheck the current branch before editing. Follow [the production plan](../PRODUCTION_PLAN.md), [existing verification gates](PRODUCTION_HANDOFF.md) and [operating procedures](rollout-and-runbooks.md). Record each phase's changes, tests, limitations and rollback instructions in the handoff. Keep untested combinations explicitly marked `UNTESTED`.

## What we gain

| Area | Atlas today | Midos capability worth adopting |
|---|---|---|
| Between servers | An edge opens Trojan over TCP/TLS 1.3 to an exit on port 2087. | Either end can initiate a persistent connection. The edge can still open logical streams when the exit dials first. [Client pool][pool] · [Exit][exit] |
| Unreliable links | The feed can omit unhealthy routes. Existing clients may need a refresh or a manual change. | Multiple parallel connections, retries from the last working endpoint, per-stream flow control, stalled-write timeouts and connection replacement. [Dialer][transport] · [Stall tests][stall] |
| Transport choice | Fixed server-to-server TCP bridge. REALITY is on the subscriber side. | Ten carrier types, tunable presets, TCP and UDP port maps, and optional source-address forwarding. [Config][config] · [UDP relay][udp] |
| Kernel and routing | Multiple exits on distinct edge ports with priority and entitlement checks. | Linux GRE-based links, five encapsulation choices, up to 32 peers per hub in the script, hot spares and weighted distribution of new connections. [Kernel manager][kernel] |
| Fleet | Manual deployment, mTLS node API, Xray supervisor, durable jobs and node health. | Guided enrollment, background installation, benchmarks, host identity checks on address changes, two-ended edits and repair. [Fleet][fleet] · [Doctor][doctor] |
| Designer | React node and route forms. | An isometric SVG editor, saved layouts, one-to-many creation and port previews. The 3D appearance requires no WebGL engine. [Renderer][renderer] · [Topology][topology] |
| Operations | Node metrics, subscription metering, audit, Telegram, backup scripts and an external synthetic check. | Live connection statistics, per-tunnel budgets, remote path tests, watchdog webhooks, integrated restore and version rollback. [Stats][stats] · [Usage][usage] · [Panel routes][panel] |

**Adoption choice.** Build independent Atlas implementations using maintained libraries. The [Midos source-available license][license] requires preservation of notices and imposes a visible sponsor banner with its original content source for distribution and public or multi-user deployments. It describes a private single-operator exception. Do not copy their code, scripts, artwork or UI, bundle their binary, or assume a headless integration avoids those terms. Obtain appropriate permission or a licensing review before changing this approach. Track dependency licenses separately. Midos's [Go module][mod] targets Go 1.26. Atlas currently builds with Go 1.24.

## Architecture and invariants

A **route** is the subscriber-facing listener and authorization policy. A **link** connects one edge and one exit. A **carrier** is a persistent connection inside a link. A **stream** carries one bridge connection. A new endpoint for the same peer and a new exit country have different authorization consequences.

```text
Current route
  app -- VLESS/REALITY --> edge Xray -- Trojan/TLS --> exit Xray:2087 --> destination

Proposed pooled route (data flows both ways)
  app -- VLESS/REALITY --> edge Xray -- Trojan/TLS to loopback --> edge agent
                       edge agent == authenticated carriers == exit agent
                       exit agent -- same Trojan/TLS bytes --> exit Xray:2087 --> destination

  Forward carrier opens    edge agent --> exit agent
  Reverse carrier opens    exit agent --> edge agent
  Automatic mode           both directions stay connected to the same peer
  Logical streams open     edge agent --> exit agent in either case
```

In reverse mode the new carrier listener belongs on the edge. Restrict its firewall rule to authorized exits. The exit needs no public inbound **bridge** port for reverse-only links. Inventory direct links before restricting 2087. Management, public subscription origin and explicitly enabled direct clients have separate requirements. The edge still terminates VLESS and remains trusted. Reversing the dial direction cannot restore a disconnected international path.

- Preserve Xray's inner Trojan credentials, CA validation, TLS 1.3 and expected exit IP SAN even when Xray dials loopback or a tunnel address. Prove this with the pinned Xray binary. Keep agent management keys, link identities, subscription credentials and bridge secrets separate.
- Preserve `EvaluateEntitlement`, per-inbound clients, revocations, quotas, freeze, node/global kill, offline leases, private destination blocks and default blackhole. Never insert an implicit direct exit, change `iran_direct`, or re-enable the quarantined Worker fields. A failed link must never cause local Internet egress or an unapproved exit.
- Keep existing subscriptions, links, QR codes, VLESS and Mihomo formats valid. A carrier change stays internal. Keep infrastructure controls behind the existing superadmin group, session checks, CSRF and audit. No secrets, subscriber IPs, destinations or raw configuration in telemetry, browser state or job logs.
- Use disabled-by-default feature flags plus agent capability negotiation. Reject unsupported combinations before mutating either host. No silent protocol downgrade. Use owned or explicitly authorized peers and test endpoints. Never apply host changes to production as part of coding or CI.

## 1. Model links and coordinate both agents

- [ ] Add an additive migration after `016` in [backend/migrations](../backend/migrations/). Use `tunnel_links` with UUID, edge/exit foreign keys, mode (`forward`, `reverse`, `automatic`, `kernel`), preset, total carrier count, optional kernel mode, loopback port, enabled state and revision. Add `tunnel_endpoints` with dial direction (`forward` or `reverse`), ordered position within that direction, peer address reference, port, transport and validated options. Store references to locally provisioned credentials. Add nullable `node_routes.link_id`. Null preserves the existing direct bridge, including single-upstream deployments. Disallow dangling references and implicit conversion to null on deletion.
- [ ] Expose the same mode and directional endpoints in the plan, apply and status APIs. For `automatic`, require both agents to advertise support, at least one approved endpoint per direction for the same edge/exit pair, and 2–8 carriers total. Split slots evenly, giving an odd extra slot to forward. Keep one stable loopback address and link ID across automatic switches. Store the configured mode separately from the observed active direction.
- [ ] Enforce matching active roles, route/link node pairs, peer address ownership, valid port ranges and bounded counts in the database where possible and again in the service and agent. Reserve local sockets per node, protocol and bind scope including wildcard and IPv6 conflicts. Check system ports, existing route listeners, Xray, agent, Caddy and other links. The predefined exit backbone target is the only permitted use of 2087 in the first relay.
- [ ] Extend [models](../backend/internal/models/models.go), [route handlers](../backend/internal/handlers/routes.go), [VPN service](../backend/internal/services/vpn.go), [agent client](../backend/internal/agentclient/client.go) and [server routes](../backend/cmd/server/main.go). Add superadmin list, detail, plan, apply, status, drain, rollback and delete operations under `/api/v1/tunnels`. Preview both hosts, port and firewall changes, credentials needed, affected routes, expected interruption and rollback. Apply the exact plan with a revision precondition and idempotency key. Return a job ID. Reject stale plans with HTTP 409.
- [ ] Extend the [worker](../backend/internal/worker/worker.go) with durable per-link jobs and per-node acknowledgments. The existing route mutation primarily schedules edge sync. Both peers, including former peers after edits, need reconciliation. Keep link revisions distinct from Xray config revisions. Persist a bounded state machine such as `planned → prepared → verifying → active → draining → removed`, plus `failed` and rollback. Serialize conflicting node changes. Retry with backoff and jitter. Resume safely after worker or agent restarts.
- [ ] Add authenticated, versioned agent capabilities and prepare/activate/status/remove operations in [agent main](../agent/cmd/agent/main.go). Validate node identity and monotonically increasing revisions. Identical retries succeed, different payloads at the same revision fail. Prepare the listener, then the dialer, verify the path, switch the route, then retire the old link. A failed edit leaves the previous authorized configuration in place. A revocation or kill always wins over rollback. Never acknowledge subscription tombstones on a link-only success.

Use these recovery rules for every link change, including edits from the visual designer.

| Interruption | Required action |
|---|---|
| Listener prepared, dialer failed | Keep the serving route unchanged. Expire the pending listener reservation on a short lease and retry the same plan within its validity window. |
| Both peers ready, bridge verification failed | Do not publish the candidate. Remove only staged resources and retain the failing check in the job history. |
| Xray switched, acknowledgment lost | Query both applied generations and Xray state before retrying. Finalize only after a successful path check. Otherwise reconcile at a newer revision. |
| Request to remove a link while a peer is offline | Withdraw routing, stop the reachable end, persist cleanup work and retain the resource reservation until the offline peer acknowledges deletion. |
| Kill or policy revocation during any step | Invalidate the plan and stop affected access. Recompute authorization before resuming. |

**First gate** — Migrate a database with existing routes, compare public feeds and generated direct configs, then test a failed second peer, duplicate jobs, stale edits, node reassignment and deletion while offline. No orphaned listeners or unintended routing changes.

## 2. Ship the first reverse link, then forward pooling and recovery

- [ ] Create `agent/internal/tunnel/` with a supervisor, transport adapters, session pool, stream relay and metrics. Start with Go TLS 1.3 mutual authentication and a reviewed, pinned release of [smux with protocol v2][smux]. Verify the peer certificate chain, identity, role, intended link and generation before accepting streams. Bind each session to one approved link. Use a dedicated link trust domain and certificate rotation via [gen-certs.sh](../deploy/scripts/gen-certs.sh). Mount only the relevant leaves and public trust bundles in the [edge](../deploy/iran/docker-compose.yml) and [exit](../deploy/france/docker-compose.yml) services. Keep CA private keys offline.
- [ ] First build one reverse connection and a fixed destination. Edge Xray dials a unique agent-owned `127.0.0.1` port. The edge opens a stream on the authenticated session. The exit connects only to its local Xray backbone socket. Check `ListenBindIP` explicitly. A specific non-loopback bind may need a dedicated local listener. Refuse remote target selection. Keep the stream transparent to inner TLS. Never expose a general-purpose forwarding proxy.
- [ ] In [Xray config generation](../backend/internal/xray/config.go) pass an explicit, validated dial target into `buildForeignOutbound`. Preserve the real exit identity in `tlsSettings.serverName`. Existing outbounds are deduplicated by exit ID. Key pooled outbounds by exit **and link** so two routes to one exit can use different links. Keep direct tags compatible. Missing linked state must block that route, never fall through to the legacy upstream. Continue applying unrelated revocations during a link outage.
- [ ] Centralize route ordering and inbound-tag assignment. `ListRoutes` currently breaks priority ties by creation time while [entitlement evaluation](../backend/internal/services/entitlement.go) uses listen port. The first route receives `vless-in`. Use the same ordered set and tag map for entitlements, rendering, incremental updates and probes. Regression-test equal priorities, different permissions and a disabled first route.
- [ ] Add forward dialing with the same stream roles. Start with two carriers per link, allow 1–8 as an initial Atlas limit, and select among healthy sessions. One dial attempt per slot at a time. Bound pending opens, memory per stream, per link and per node. Set handshake, open, idle and shutdown deadlines. Start with a 120-second blocked-write timeout, refreshed on progress. Preserve half-close. A slow reader should only lose its own stream. Add adjustable presets for balanced, low-latency, high-concurrency and throughput workloads with explicit resource budgets.
- [ ] On failed dials try approved endpoints for that **same peer**, beginning with the last authenticated success. Never skip identity checks. Replace a carrier before planned retirement, stop assigning it work and drain with a deadline. An unexpected loss can drop its existing streams. Send new connections to survivors. Never replay application bytes. Test with one carrier down and with all endpoints down.
- [ ] Couple startup, persisted state, kill, offline expiry and shutdown to the [Xray manager](../agent/internal/xray/manager.go). A disconnected carrier must not renew the control-plane lease. Stop listeners, reconnect loops and live streams on kill or lease expiry even when Xray is already stopped. Discard stale generations on restart. Update [firewall setup](../deploy/scripts/setup-ubuntu24.sh) and the firewall audit for both directions.

**Gate** — With direct access to exit 2087 denied from the edge, a synthetic subscriber reaches the expected exit through a reverse link. A second direct route remains independently configurable. Confirm concurrent progress with a blocked reader, bounded memory, recovery on a surviving carrier, no duplicate payload and no unintended egress on complete loss. Repeat with forward mode. Compare CPU, memory, bandwidth and time to first byte against the existing bridge. The extra encryption and multiplexing can cost more than they save.

### 2.1. Automatic mode for Direct and Reverse TLS

Implement this Atlas extension as part of phase 2. The administrator chooses a direction policy per route independently of transport. Start with mutually authenticated TLS 1.3 in both directions. Enable other combinations only after both agents advertise support and the same tests pass.

| Admin selector | API mode | Connections kept ready | Behavior on loss |
|---|---|---|---|
| Direct | `forward` | Edge dials the exit | Retry forward endpoints only |
| Reverse | `reverse` | Exit dials the edge | Retry reverse endpoints only |
| Automatic | `automatic` | Both agents dial and accept concurrently | Move new streams to the surviving direction and rebuild the failed pool |

Direct here means the pooled forward link. Existing routes with no link retain their original Trojan/TLS bridge. Automatic is opt-in. It never switches exit, enables Iran Direct or falls back to the legacy bridge.

- [ ] **Prepare both directions.** Stage a peer-restricted carrier listener on each host before either dialer starts. Verify both TLS client and server identities for each role. Bind sessions to link ID, revision and dial direction. Require a successful bridge test over each direction before first cutover. If either fails, leave the prior route intact and report which check failed. On restart of an already approved link, resume with one verified direction if necessary and report degraded redundancy.
- [ ] **Keep a warm standby.** Maintain two independent pools concurrently, one carrier each by default. The edge agent alone chooses the pool for each new stream. Probe both paths through their respective pools, including the idle one. At startup choose the healthy direction with lower measured bridge latency, preferring forward on a tie. Keep the current choice while healthy to avoid switching on small latency changes.
- [ ] **Switch locally.** Immediately exclude closed or unauthenticated carriers. If the active pool has no usable carriers, switch immediately to a verified standby. For silent failures, start with a probe every five seconds, a two-second timeout and two consecutive failures. Expire health evidence after 15 seconds. If neither direction qualifies, block new streams and keep retrying within the valid lease. Never depend on a backend round trip, Xray restart or subscription refresh to switch.
- [ ] **Recover safely.** Reconnect in the background with per-direction backoff and jitter. Require three consecutive successful checks before returning a failed pool to standby. Do not force a switch back while the active direction is healthy. Preserve live streams on working carriers. Lost streams may need client reconnection. Never copy or replay an established stream into the other pool. A kill, revocation or expired lease overrides both pools.
- [ ] **Support manual changes.** Preview the affected route and both firewall rules. Prepare and verify the requested direction before changing the selector. Drain the retired pool, cancel its dialers and remove unused listener rules. If a link is shared, create a separate link for a route-only edit so sibling routes keep their policy. Rollback restores the last authorized policy at a newer revision.

**Automatic mode acceptance tests**

1. Establish both TLS pools and prove traffic can traverse each one independently. With a cached subscriber profile, interrupt the active direction, including established carriers, while leaving its peer direction reachable. Repeat in the opposite direction and simulate a silent traffic drop. Measure from fault injection to the first successful new HTTPS request through the expected exit. Target recovery within 30 seconds in each case.
2. Verify a standby outage reports degraded redundancy without breaking the active path. Restore it, introduce intermittent failures and confirm no repeated switching. Check the same exit IP, unchanged subscription and Xray revision, no replay and no duplicate billing.
3. Disable both directions, then restore only one. Verify blocked egress followed by recovery. Repeat with an expired lease or kill in effect and verify both directions stay stopped. Test manual changes between all three modes, failed preparation, agent restart, stale telemetry and rejection of unsupported agents.

## 3. Add all ten transport choices and forwarding features

Implement a common adapter contract for dialing, listening, cancellation, peer authentication, capability reporting, metrics and teardown. Keep the same link policy and stream API across adapters. The table gives **Atlas release targets**. Experimental profiles require an explicit lab flag, isolated peers and their own evidence before promotion. A selectable placeholder does not count as implementation.

| Midos option | Atlas implementation and distinct test |
|---|---|
| TLS | Baseline mutual TLS over TCP. Test rotation, expired credentials and the wrong node under a trusted CA. |
| WebSocket | WSS with bounded binary frames, validated origin configuration, keepalives and backpressure. Use end-to-end peer authentication even across an approved HTTP intermediary. Test abrupt proxy closure. |
| gRPC | Bidirectional HTTP/2 streaming with message limits, cancellation and flow control. Test proxy timeouts and clean reconnect. |
| TCP | Provide a raw stream adapter for isolated testing with synthetic traffic. Enforce authenticated protection for any deployed link. Never negotiate plaintext fallback. |
| QUIC | Use a maintained Go implementation with authenticated peers. Compare one ordered stream per carrier, as in Midos, with independent native streams under loss. Do not stack two multiplexers in the native variant. |
| KCP with FEC | Use a supported library, an authenticated channel and bounded forward error correction presets. Measure goodput, extra bytes, CPU, MTU and behavior when UDP is unavailable. |
| SSH | Use pinned host identity and a dedicated restricted forwarding account with scoped keys. Test key change, denied target and channel loss. Keep provisioning credentials separate. |
| Stealth | Evaluate an independently maintained authenticated encrypted-stream implementation in the lab. Keep the feature unavailable if there is no suitable dependency. Do not design a custom cipher or promise Midos wire compatibility. |
| DNS-shaped UDP | Separate experimental packet adapter for two controlled test hosts. Midos uses KCP over shaped datagrams. Test packet size, loss, port conflicts and isolation from real resolvers. No public DNS infrastructure. |
| ICMP | Isolated Linux test adapter with narrowly scoped socket permissions and bounded rates. Validate cleanup, packet loss and unsupported hosts. Never alter host-wide ping handling or grant raw sockets to the main agent. |

Reference the [transport switch][transport], [configuration][config], [encrypted stream][stealth], [packet adapter][dns] and [ICMP adapter][icmp] for feature scope. The goal is Atlas-to-Atlas functionality. Do not claim compatibility with upstream clients or that any mode is undetectable.

- [ ] Provide opt-in TLS compatibility profiles for browser-style handshakes, ClientHello fragmentation, padding, connection renewal and an operator-owned landing site for unauthenticated requests. Implement a one-click profile with a preview of every setting. Restrict combinations by adapter and certificate support. No third-party impersonation, unrestricted redirect, disabled certificate checks or automatic takeover of port 443. Measure handshake success, latency and bandwidth with each option on and off. [Upstream controls][profiles]
- [ ] Add typed TCP and UDP service maps, ranges and local-to-remote port remapping for explicitly registered services. Distinguish UDP traffic carried inside a stream from a carrier that itself needs UDP. Preserve datagram boundaries, cap flow count and packet size, expire idle flows and test reordered or dropped traffic. Never let a peer supply an arbitrary destination. Exclude management, metadata, databases and private services except specifically registered local targets. Keep the fixed Xray path separate.
- [ ] Support PROXY protocol v2 only for individually approved destinations that understand it, with explicit privacy disclosure and trusted source validation. Default off. Never prepend it to the existing Trojan/TLS socket. Test that subscriber addresses stay absent from logs and default forwarded traffic. [Upstream PROXY support][proxy]

## 4. Add Linux kernel links and multi-exit policies

Midos's script uses Linux GRE devices under its MOI label. Its [panel provisioning code][kernelui] offers five choices. Keep direction, encapsulation and routing policy separate. Kernel links connect peer addresses directly and do not have a reverse carrier pool.

- [ ] Build a Linux-only helper separate from the main agent with a narrow local API. Implement plan, preflight, apply, status, reconcile and remove. Discover supported modules, privileges, address conflicts, existing routes, firewall ownership and path MTU. Use a dedicated network namespace or scoped interfaces, routes and firewall chains. Track every owned resource by link ID. No arbitrary shell input, host-wide rule flushes, replacement of default routes or blanket privileged agent containers.
- [ ] Implement and test GRE with IPsec/IKEv2 managed by a maintained daemon first. Add native ESP and ESP-in-UDP profiles with managed key lifecycles, then GRE and FOU (GRE over UDP) as encapsulation choices. Bare GRE and FOU add no confidentiality. Preserve the verified inner bridge and require a protected path for other services. Keep keys out of plans and logs. Verify rekeying, NAT behavior, MTU, fragmentation and peer loss for each supported profile.
- [ ] Assign unique per-peer interface, subnet and policy resources. Connect Xray to the authorized tunnel address while validating the exit's original certificate identity. Support a hub with up to 32 peers as a test target. Confirm port maps and teardown with two peers before scaling. Reconcile after reboot. Remove only owned state on rollback. Test in disposable Linux VMs or namespaces with management access independent of the test links.
- [ ] Add per-port pinning, priority failover and weighted **new connection** balancing. Model groups as references to links with explicit exit membership, weights and priorities. Keep a single-exit route pinned by default. For grouped listeners compute permitted exits per subscription before routing. Use separate Xray policy groups or split listeners if eligible sets differ. Never balance opaque inner Trojan bytes among exits with different credentials. Choose the correct exit-specific outbound before its TLS handshake.
- [ ] Require every candidate to satisfy node restrictions, region promises, pricing, health, kill state and active policy. Keep multiplier 1.0 until attribution is proven. Drain healthy old sessions on planned changes. Suppress flapping with consecutive failures, recovery thresholds and cooldown. No eligible peer means blocked. Preserve the existing feed-level failover behavior independently.

**Gate** — Test pinned, weighted and spare paths under load. A user restricted to exit A never reaches B, including during failure. Verify observed egress, session continuity on surviving paths, weighted distribution over many new connections, accurate counters, reboot recovery and a clean before/after comparison of routes and firewall rules.

## 5. Fleet enrollment, maintenance and address changes

- [ ] Use the existing backend as fleet controller. Extend [node handlers](../backend/internal/handlers/nodes.go) and [NodesPage](../web/src/pages/admin/NodesPage.tsx) with enrollment, installation progress, capabilities, versions, live CPU/RAM/disk/network, connected links and last benchmark. Keep manual registration working.
- [ ] Provide a one-command bootstrap using a pinned, verified Atlas installer and a short-lived single-use enrollment grant bound to the expected host and role. Generate host keys locally, approve the identity, issue scoped certificates and switch to agent mTLS. For assisted SSH bootstrap, verify host fingerprints out of band and use short-lived credentials with limited privileges. Avoid collecting root passwords in the web panel. Never store credentials in job output, shell history or the database as plaintext.
- [ ] Make installation resumable across short connections. Persist step IDs for inventory, prerequisites, artifact fetch, verification, installation, enrollment, health check and benchmark. Permit node-side downloads from approved mirrors with the same signed manifest. Add retry, cancellation, dry-run, progress and scoped uninstall. Test amd64 and arm64 on supported Linux targets. Never update unrelated packages without an explicit plan.
- [ ] For address changes verify the existing node identity at the proposed address, stage replacement SANs and source rules, preview every affected link, rebuild both ends and verify egress before retiring the old address. Reject identity mismatches. Test an interrupted change, rollback and deliberate decommissioning with certificate revocation. [Upstream readdress tests][readdress]
- [ ] Add release check, signed artifact and digest verification, staged canary update, health gate and rollback to the recorded previous artifact and compatible state. Pin versions for Atlas, agents, helpers and Xray. Corrupt artifacts, untrusted manifests or failed post-update probes must leave a usable previous release. [Upstream updater][updates]

## 6. Visual network designer and bilingual admin

- [ ] Add a **Direct / Reverse / Automatic** selector to the route editor in NodesPage and the topology editor, separate from the transport picker. For Automatic, show both endpoint lists, total carriers and the allocation per direction. Provide **Test both directions** and show each direction's health, latency, live/desired carriers and last check, plus the active direction and last switch reason. Identify unavailable combinations and explain why. Keep kernel links outside this selector.
- [ ] Add a lazy-loaded protected `/topology` route in [App.tsx](../web/src/App.tsx) and [AdminLayout](../web/src/components/AdminLayout.tsx). Put the editor in `web/src/pages/admin/TopologyPage.tsx` with reusable React SVG components. Extend [shared types](../web/src/types/index.ts) and use the authenticated [API client](../web/src/api/client.ts). Keep the public user bundle independent.
- [ ] Render control plane, edges and exits as labeled isometric server cards. Support pan, zoom, snap, drag, keyboard movement, selection and connect. Show mode, dial direction, active transport, health, latency and throughput on selection. Distinguish modes and outages with icons, line styles and text as well as color. Offer a synchronized table and form for touch, keyboard and small screens.
- [ ] Store layout coordinates and viewport separately from authoritative node and link state. Version layout updates. Saving positions must never deploy changes. Fetch live data by ID, preserve server-owned identity and applied state, and surface conflicts instead of overwriting newer edits. Keep drafts visibly distinct from active links.
- [ ] Share the same validated form and preview API with NodesPage. Allow one-to-one and one-edge-to-many-exit creation, multi-location port maps, editing, disconnecting, retrying failed peers and undoing drafts. Preview edge port → link → exit → target, direction, firewall and resource changes. Confirm apply with `ConfirmModal`. Show each peer's progress and partial failures. Never display green just because a job was queued.
- [ ] Keep Persian RTL and Peyda as the default. Add English LTR with saved preference, translation keys and locale-aware formatting across the admin panel. Keep addresses, ports and IDs LTR. Use existing primitives, including `Switch`. Preserve the hidden Iran Direct control. Test keyboard operation, narrow screens, reconnects and both locales.
- [ ] In [SettingsPage](../web/src/pages/admin/SettingsPage.tsx) add certificate status, expiry, rotation, optional domain ACME and private admin access settings. Preserve the current IP HTTPS workflow, private admin binding, TOTP and rate limits. Support optional login challenges and configurable private panel path/port without weakening authentication or conflicting with public routes. Never expose a second admin panel.

**Gate** — Create two links in one draft, move cards, reload, detect a duplicate port, apply, simulate a failed peer and recover it. The graph and list must agree after refresh. Test concurrent operators, forged server-owned fields and unauthorized API calls. Confirm the public portal neither loads the editor nor sees fleet metadata.

## 7. Diagnostics, budgets and recovery tools

- [ ] For Automatic mode, key probe results by link revision and direction. Report the edge's active direction, switch timestamp, reason and switch count. Audit changes without rewriting the configured mode. Distinguish both paths healthy, one usable path with degraded redundancy, and neither path usable. A failed standby alone must not suppress a working route in subscription feeds. Keep full subscriber egress checks separate from directional probes.
- [ ] Extend agent health and [worker polling](../backend/internal/worker/worker.go) with per-link revision, desired/live carriers, active streams, endpoint ID, transport, age, reconnects, stalls, bytes, optional RTT and retransmission counters, last successful check and sanitized failure class. Label unavailable metrics as unknown. Implement time-bounded, redacted logs and link actions for start, stop, drain, restart and test.
- [ ] Separate control-plane reachability, carrier authentication, inner bridge validation and full client egress. `ProbeIranRoutes` currently groups by exit address and probes TCP 2087. `CheckNodeHealth` can also probe the legacy upstream. Do not mark reverse-only routes down because that port is closed, or healthy because a loopback port accepts. Key evidence by route, link generation and test time. Ignore stale generations. TCP success must not erase a failing end-to-end verdict.
- [ ] Extend [the synthetic probe](../deploy/scripts/synthetic-e2e-probe.sh) beyond the first URI. Select the intended route by entry and port, use a dedicated synthetic account and an operator-controlled HTTPS egress check. Test subscription refresh separately from a cached profile. Provide a private probe configuration for recovery tests even when failover hides a route. Report authenticated, replay-safe results to the worker. Use `RecordRouteProbeResult` with true end-to-end evidence and ensure its counters and `LastE2EOK` agree with the intended recovery threshold. Test stale samples and delayed events.
- [ ] Add on-demand tests from managed nodes to approved peers and region-specific test endpoints. Measure authentication time, first byte, upload/download completion, loss where measurable and resource cost. Store sample count, time, direction, transport and region. Cap duration, traffic and concurrency. Keep route probes, node hardware benchmarks and actual client egress tests separate. [Path tests][bench] · [Host benchmarks][hostbench]
- [ ] Track monthly link budgets separately from user quotas. Sample one authoritative side with durable checkpoints keyed by link and counter epoch. Handle retries, restarts, resets, month boundaries and missing data. Include overhead in clearly labeled infrastructure totals only. Keep Xray subscription accounting authoritative. Implement warning, optional stop at cap, audited reset and recovery. No double billing from counting both agents or both protocol layers.
- [ ] Add a read-only diagnostic page for version drift, failed credentials, expiring certificates, closed listeners, exhausted budgets, lease state, missing modules and stuck jobs. Offer only scoped, idempotent repairs with preview, confirmation, audit and post-check. A watchdog must respect operator stops, caps and kill switches. Rate-limit retries. Extend existing Telegram alerts with optional allowlisted HTTPS webhooks, redaction, deduplication, bounded retries and recovery messages. Do not change bot sales modes.
- [ ] Extend [backup](../deploy/scripts/backup-db.sh) and [restore drills](../deploy/scripts/restore-drill.sh) to cover link plans, layout, budgets, fleet identities and version metadata. Back up sensitive material separately under encryption. Provide restore preview and isolated validation. Invalidate spent enrollment grants and reconcile current revocations and kill state before resuming traffic. Never blindly replay saved jobs.

**Gate** — Inject a live TCP listener with broken bridge authentication, stale telemetry, an unreachable control plane, a budget exhaustion event, failing webhook, interrupted upgrade and an isolated restore. Verify the panel identifies each failure, keeps counters consistent and never auto-repairs a deliberate shutdown.

## Verification, rollout and definition of done

1. **Regression suite.** Add Go unit, race and integration tests alongside each change. Exercise both supported and rejected combinations. Use a disposable PostgreSQL 17 database with `pgcrypto`, `TEST_DATABASE_URL` and `REQUIRE_DB_TESTS=true`. Extend [CI](../.github/workflows/ci.yml) to cover new database packages and fail on skipped required tests. Add browser tests for graph editing, bilingual layouts, access control, status and rollback.
2. **Local checks.** Run the commands below from the repository root in a POSIX shell. Use a race-capable runner. Record missing prerequisites separately.

   ```sh
   (cd backend && go vet ./... && go test -count=1 ./... && go build ./...)
   (cd agent && go vet ./... && go test -race -count=1 ./... && go build ./...)
   (cd web && npm ci --ignore-scripts --no-audit --no-fund && npm run build)
   ```

3. **Isolated network tests.** Use the [pinned Xray image](../agent/Dockerfile) and at least one edge plus two exits. Validate configs with real Xray and pass test traffic through them. Exercise asymmetric reachability, packet loss, high latency, unavailable UDP, failed authentication, blocked readers, endpoint loss, expired leases, kill during apply, recovery and teardown. Compare current direct, forward pooled, reverse pooled and every additional profile under the same conditions. Record mode, versions, success fraction, p50/p95, CPU, peak memory, goodput and extra bytes. Keep synthetic data separate from real pilot results.
4. **Canary.** Deploy additive readers and disabled capabilities first. Prepare one test link without changing the existing route. Verify actual egress before a controlled switch. Follow the seven-day pilot in production plan §10. Its proposed gates are ≥98% cold starts, ≥99% feed refreshes, p95 first usable HTTPS response within 8 seconds, recovery within 30 seconds if advertised as automatic, and zero unexpected egress or credential disclosures. Report by provider and path with sample counts. Do not promote untested adapters, unsupported hosts or failed paths.
5. **Rollback.** Freeze new applies. Validate the previously authorized bridge and any required source rules, restore its route at a newer revision, verify egress and counters, then drain the new pool and remove its owned resources on both hosts. If the previous route is no longer authorized or reachable, leave traffic blocked. Retain additive data for diagnosis. Disable flags only after reconciliation. Verify no reconnect loops, stale rules or extra listeners survive restart.
6. **Delivery.** Update the runbook, configuration examples, API contracts, migration notes, dependency notices, compatibility matrix and handoff. Provide a status row per adapter, kernel mode and admin workflow with tests run, evidence, remaining gates and rollback result. Distinguish implemented, lab-only, unsupported and untested. A working reverse link completes the first milestone. The remaining phases stay in scope.

## Review scope

The [reviewed source][midos] includes the Go relay and panel, Vue editor, tests and Linux shell manager. Source inspection established the feature inventory. No Midos software was installed or run, and the proposed Atlas adaptations have no measured performance results yet.

[midos]: https://github.com/1Rootzen/midos-tunnel/tree/ed4da6ad4e4998aed641d988f31d0405bef536af
[license]: https://github.com/1Rootzen/midos-tunnel/blob/ed4da6ad4e4998aed641d988f31d0405bef536af/LICENSE
[mod]: https://github.com/1Rootzen/midos-tunnel/blob/ed4da6ad4e4998aed641d988f31d0405bef536af/core/go.mod
[pool]: https://github.com/1Rootzen/midos-tunnel/blob/ed4da6ad4e4998aed641d988f31d0405bef536af/core/client.go
[exit]: https://github.com/1Rootzen/midos-tunnel/blob/ed4da6ad4e4998aed641d988f31d0405bef536af/core/server.go
[transport]: https://github.com/1Rootzen/midos-tunnel/blob/ed4da6ad4e4998aed641d988f31d0405bef536af/core/transport.go
[stall]: https://github.com/1Rootzen/midos-tunnel/blob/ed4da6ad4e4998aed641d988f31d0405bef536af/core/stall_test.go
[config]: https://github.com/1Rootzen/midos-tunnel/blob/ed4da6ad4e4998aed641d988f31d0405bef536af/core/config.go
[udp]: https://github.com/1Rootzen/midos-tunnel/blob/ed4da6ad4e4998aed641d988f31d0405bef536af/core/udp.go
[kernel]: https://github.com/1Rootzen/midos-tunnel/blob/ed4da6ad4e4998aed641d988f31d0405bef536af/Midos-tunnel.sh
[fleet]: https://github.com/1Rootzen/midos-tunnel/blob/ed4da6ad4e4998aed641d988f31d0405bef536af/core/panel_fleet.go
[doctor]: https://github.com/1Rootzen/midos-tunnel/blob/ed4da6ad4e4998aed641d988f31d0405bef536af/core/panel_doctor.go
[renderer]: https://github.com/1Rootzen/midos-tunnel/blob/ed4da6ad4e4998aed641d988f31d0405bef536af/core/web/src/topology/engine.js
[topology]: https://github.com/1Rootzen/midos-tunnel/blob/ed4da6ad4e4998aed641d988f31d0405bef536af/core/panel_topology.go
[stats]: https://github.com/1Rootzen/midos-tunnel/blob/ed4da6ad4e4998aed641d988f31d0405bef536af/core/stats.go
[usage]: https://github.com/1Rootzen/midos-tunnel/blob/ed4da6ad4e4998aed641d988f31d0405bef536af/core/panel_usage.go
[panel]: https://github.com/1Rootzen/midos-tunnel/blob/ed4da6ad4e4998aed641d988f31d0405bef536af/core/panel.go
[stealth]: https://github.com/1Rootzen/midos-tunnel/blob/ed4da6ad4e4998aed641d988f31d0405bef536af/core/stealth.go
[dns]: https://github.com/1Rootzen/midos-tunnel/blob/ed4da6ad4e4998aed641d988f31d0405bef536af/core/dnspkt.go
[icmp]: https://github.com/1Rootzen/midos-tunnel/blob/ed4da6ad4e4998aed641d988f31d0405bef536af/core/icmp.go
[profiles]: https://github.com/1Rootzen/midos-tunnel/blob/ed4da6ad4e4998aed641d988f31d0405bef536af/core/web/src/components/StealthFields.vue
[proxy]: https://github.com/1Rootzen/midos-tunnel/blob/ed4da6ad4e4998aed641d988f31d0405bef536af/core/proxyproto.go
[kernelui]: https://github.com/1Rootzen/midos-tunnel/blob/ed4da6ad4e4998aed641d988f31d0405bef536af/core/panel_kernel_create.go
[readdress]: https://github.com/1Rootzen/midos-tunnel/blob/ed4da6ad4e4998aed641d988f31d0405bef536af/core/panel_fleet_readdress_test.go
[updates]: https://github.com/1Rootzen/midos-tunnel/blob/ed4da6ad4e4998aed641d988f31d0405bef536af/core/panel_update.go
[bench]: https://github.com/1Rootzen/midos-tunnel/blob/ed4da6ad4e4998aed641d988f31d0405bef536af/core/panel_benchmark.go
[hostbench]: https://github.com/1Rootzen/midos-tunnel/blob/ed4da6ad4e4998aed641d988f31d0405bef536af/core/panel_bench.go
[smux]: https://pkg.go.dev/github.com/xtaci/smux@v1.5.57
