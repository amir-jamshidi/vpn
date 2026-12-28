# AtlasVPN Production Rollout, Rollback & Operations Runbook (P1-10, P1-11, P1-12)

## 1. Release Gates & Launch Checklist

Before any **external pilot**, complete and verify:
- [x] **Code & automated unit/vet gates (01–09)** — verified in repo (`docs/PRODUCTION_HANDOFF.md`).
- [ ] **CI PostgreSQL 17 + pgcrypto integration suite** — run `.github/workflows/ci.yml` on GitHub Actions with `REQUIRE_DB_TESTS=true` (zero skipped DB tests).
- [ ] **Trusted IP-HTTPS issuance (02)** — run `deploy/scripts/setup-ip-https.sh <IRAN_IP> --staging`, then production cert, verify `check-tls-cert.sh` through two renewals, reboot, and simulated failure.
- [ ] **Firewall & isolated mTLS verification (03)** — run `deploy/scripts/setup-ubuntu24.sh` with explicit `CONTROL_PLANE_IP`, `EDGE_NODE_IPS`, `ADMIN_ALLOW_CIDR`, verify `ss -tulpn`, `ufw status verbose`, and `iptables -L DOCKER-USER -n -v`.
- [ ] **Backup & isolated restore drill (11)** — run `deploy/scripts/backup-db.sh` and `deploy/scripts/restore-drill.sh` (target RPO ≤ 15 min, RTO ≤ 2 h).
- [ ] **Real device/GUI matrix (08–09)** — populate `docs/client-results.md` on real Windows, macOS, Linux, Android, and iOS devices.

Before **paid rollout**, additionally complete:
- [ ] **7-day Iranian ISP pilot (10)** — consent-based test accounts across MCI, Irancell, Rightel, and ≥2 fixed ISPs (e.g. TCI, Shatel) across ≥2 regions and peak/off-peak periods, ≥100 attempts per provider/path via `deploy/scripts/synthetic-e2e-probe.sh`.
  - Pilot gate under reachable international connectivity: ≥98% cold start success, ≥99% feed refresh success, p95 first usable HTTPS ≤ 8 s, zero unintended Iranian egress, zero credential disclosures.
- [ ] **Billing mode verification (07)** — keep Telegram bot in `support_only` until Telegram Stars (`live_stars`) or approved external checkout is verified end-to-end.

---

## 2. Staged Rollout Sequence (P1-12)

1. **Stage 0 — Additive Schema & Shadow Mode**
   - Deploy updated `backend`, `agent`, and `web` with `TELEGRAM_BOT_MODE=disabled` (or `support_only`).
   - Migrations `014`–`016` run serialized via PostgreSQL advisory lock (`721980001`).
   - Verify old columns remain intact and zero regressions on existing active subscriptions.
2. **Stage 1 — Staff-Only Staging**
   - Test two Iran Edges + two Foreign Exits with restricted trial subscription, forced exit loss (confirm fail-closed with zero Iranian egress), forced reboot during kill switch, and credential rotation.
3. **Stage 2 — Consenting Pilot & Gradual Expansion**
   - Expand eligibility: Staff → Consenting Pilot → 5% → 25% → 100%, observing at least one evening peak period at each stage.
   - Keep both `?format=v2ray` and `?format=mihomo` and known-good alternates available throughout migration.

---

## 3. Immediate Stop & Rollback Procedure (P1-12)

**Stop rollout immediately** on any of:
- Wrong egress (external traffic exiting via Iran IP or bypassing assigned exit).
- Access surviving after confirmed revocation / kill switch.
- Duplicate billing or wallet debit on failed fulfillment.
- Secret leakage in logs, headers, or list views.
- Widespread subscription refresh failure.

**Safe Rollback Rules:**
1. Freeze sales immediately (`TELEGRAM_BOT_MODE=support_only` or stop `telegram` service).
2. Isolate affected route or trigger per-node Kill Switch.
3. **NEVER** roll back to cleartext HTTP links, previously exposed keys/tokens, or a database snapshot that resurrects revoked subscriptions or drops ledger entries!
4. Revert only compatible container images/configs, preserve `financial_ledger` and `subscription_tombstones`, and re-run `synthetic-e2e-probe.sh` before resuming.

---

## 4. Quarterly Operational Drills (P1-11)

Schedule and record quarterly rehearsals for:
1. **Isolated Backup Restore:** `deploy/scripts/restore-drill.sh` (verify balances, orders, tombstones, and paused bot queues).
2. **Zero-Downtime Internal CA Rotation:** `deploy/scripts/gen-certs.sh <FRANCE_IP> <IRAN_IP> --rotate` (distribute overlapping CA bundle first, reload agents/origin/control-plane, then issue clean single-CA bundle after cutover).
3. **Lost France Host / Lost Subscription IP Recovery:** Pre-provision standby IP with Certbot short-lived IP cert, notify active users via portal/support while the primary IP works, overlap service, and rotate old credentials.

---

## 5. Persian User Disclosure, Privacy & Outage Credit Policy (P1-12)

- **شفافیت مسیر و حریم خصوصی:** ترافیک کاربر از سرور لبه ایران با پل رمزنگاری‌شده به سرور خروج خارج هدایت می‌شود؛ سرور لبه متادیتای اتصال را می‌بیند و هیچ سابقه مرور وب (Browsing History) به حساب کاربری متصل یا ذخیره نمی‌شود.
- **استفاده منصفانه و پروفایل‌ها:** سهمیه حجم بین پروفایل‌های ثبت‌شده زیر یک اشتراک مشترک است. مسدودسازی خودکار IP جهت جلوگیری از اختلال برای کاربران پشت CGNAT غیرفعال است.
- **پشتیبانی بدون لینک خصوصی:** در پیگیری پشتیبانی (حتی خارج از تلگرام) تنها کد پیگیری تصادفی (`SUP-XXXXXXXX`) ارسال شود؛ هرگز لینک اشتراک ارسال نشود.
- **جبران قطعی بین‌الملل:** در صورت قطعی سراسری اینترنت بین‌الملل، از کاربران خواسته می‌شود تنظیمات اپلیکیشن خود را حذف نکنند؛ زمان اشتراک‌ها با ابزار تراکنشی `Time Freeze` متوقف شده و تنها بازه هم‌پوشان قطعی به صورت یک‌بارمصرف جبران می‌شود.
