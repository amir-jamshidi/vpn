# Client Compatibility & End-to-End Verification Matrix (P1-08 / P1-09)

> **Policy:** Record actual end-to-end lab results using `PASS`, `FAIL`, `BLOCKED`, or `UNTESTED`.
> Only advertise OS + app combinations that have `PASS` across all required columns:
> fresh IP-HTTPS import with VPN off, correct server count, real HTTPS request through the expected exit,
> refresh after route change, renewal on the same link, interrupted refresh (503 Retry-After preserving last working routes),
> and rejection of old credentials after rotation. Repeat after any Xray/Mihomo core, TLS chain, or feed format change.

## Feed Format & Automated Fixture Verification

- Automated Go HTTP & serialization fixtures (`backend/internal/handlers/public_sub_test.go`, `backend/internal/xray/config_test.go`):
  - `?format=v2ray` and `?format=mihomo` override browser detection; unknown `?format=` returns `400`.
  - Leading-zero hex `short-id`, Persian remarks, duplicate route names, and IPv6 endpoints serialized cleanly.
  - Mihomo YAML contains no `DIRECT` fallback, no external converters, and no `skip-cert-verify`.
  - Temporary outages return `503 Service Unavailable` with `Retry-After` instead of an empty `200 OK`.

## Real Device / GUI Matrix

| Date | OS and CPU | App and core builds | Feed and mode | Import | Exit and DNS | Refresh and outage | Renew and revoke | Evidence or workaround |
|---|---|---|---|---|---|---|---|---|
| pending | Windows 11 x64 | v2rayN 7.25.6 + Xray | Base64 (`?format=v2ray`), System Proxy | UNTESTED | UNTESTED | UNTESTED | UNTESTED | Requires live IP-HTTPS staging host |
| pending | Windows 11 x64 | v2rayN 7.25.6 + Xray | Base64 (`?format=v2ray`), TUN | UNTESTED | UNTESTED | UNTESTED | UNTESTED | Requires live IP-HTTPS staging host |
| pending | Windows 10 x64 | v2rayN 6.60 + Xray | Base64 (`?format=v2ray`), System Proxy | UNTESTED | UNTESTED | UNTESTED | UNTESTED | Older Windows fixture |
| pending | Windows 11 x64 | Hiddify 5.9.15 | Base64 (`?format=v2ray`), TUN | UNTESTED | UNTESTED | UNTESTED | UNTESTED | Cross-platform desktop primary |
| pending | Windows 11 x64 | FlClash 0.9.7 | Mihomo YAML (`?format=mihomo`), TUN | UNTESTED | UNTESTED | UNTESTED | UNTESTED | Verify YAML import & TUN |
| pending | Windows 11 x64 | Clash Verge Rev 2.6.0 | Mihomo YAML (`?format=mihomo`), TUN | UNTESTED | UNTESTED | UNTESTED | UNTESTED | Verify YAML import & TUN |
| pending | macOS Apple Silicon | Hiddify 5.9.15 | Base64 (`?format=v2ray`), TUN | UNTESTED | UNTESTED | UNTESTED | UNTESTED | Check macOS Gatekeeper / system proxy restore |
| pending | macOS Intel | Clash Verge Rev 2.6.0 | Mihomo YAML (`?format=mihomo`), TUN | UNTESTED | UNTESTED | UNTESTED | UNTESTED | Check macOS 11+ compatibility |
| pending | Ubuntu 24.04 x64 | Hiddify 5.9.15 | Base64 (`?format=v2ray`), TUN | UNTESTED | UNTESTED | UNTESTED | UNTESTED | Verify DNS & IPv6 leak behavior |
| pending | Debian 12 x64 | v2rayN 7.25.6 + Xray | Base64 (`?format=v2ray`), System Proxy | UNTESTED | UNTESTED | UNTESTED | UNTESTED | Verify desktop runtime deps |
| pending | Android 14 arm64 | Hiddify 5.9.15 | Base64 (`?format=v2ray`), VPN | UNTESTED | UNTESTED | UNTESTED | UNTESTED | Wi-Fi to mobile handoff & captive portal |
| pending | Android 14 arm64 | v2rayNG 2.3.15 + Xray | Base64 (`?format=v2ray`), VPN | UNTESTED | UNTESTED | UNTESTED | UNTESTED | Packaged Xray build |
| pending | Android 14 arm64 | FlClash 0.9.7 | Mihomo YAML (`?format=mihomo`), VPN | UNTESTED | UNTESTED | UNTESTED | UNTESTED | Verify YAML import |
| pending | iOS 18 arm64 | v2RayTun (store build) | Base64 (`?format=v2ray`), VPN | UNTESTED | UNTESTED | UNTESTED | UNTESTED | Test deep link + manual paste + usage headers |
| pending | iOS 18 arm64 | Hiddify (store build) | Base64 (`?format=v2ray`), VPN | UNTESTED | UNTESTED | UNTESTED | UNTESTED | Test deep link + manual paste |
