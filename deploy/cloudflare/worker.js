// QUARANTINED — DO NOT DEPLOY TO PRODUCTION.
//
// This Cloudflare Worker prototype has been disabled per PRODUCTION_PLAN.md (P0-01):
// 1. It previously accepted VLESS-over-WebSocket and connected directly to destinations,
//    bypassing the intended Foreign Exit trust boundary (which expected VMess).
// 2. It previously exposed a public /diag TCP probing endpoint and a hardcoded bridge UUID.
//
// Any previously deployed copy MUST be deleted from Cloudflare, any reused bridge secret
// MUST be rotated, and CFWorkerHost is rejected by the AtlasVPN Control Plane.

export default {
  async fetch() {
    return new Response("Gone", { status: 410 });
  },
};
