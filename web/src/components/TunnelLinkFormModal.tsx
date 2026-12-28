import { useEffect, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import {
  Activity,
  AlertTriangle,
  ArrowLeftRight,
  ArrowRight,
  ArrowLeft,
  Cpu,
  Layers,
  Play,
  Shield,
} from "lucide-react";
import { api } from "@/api/client";
import { Button } from "@/components/ui/button";
import { Badge, ConfirmModal, Input, Modal, Switch } from "@/components/ui/primitives";
import { useToast } from "@/components/ui/toast";
import { useI18n } from "@/lib/i18n";
import type {
  NodeItem,
  TunnelEndpointItem,
  TunnelFeatureFlags,
  TunnelLinkItem,
  TunnelMode,
  TunnelPlanPreview,
  TunnelTransport,
} from "@/types";

const TRANSPORTS: { id: TunnelTransport; label: string; proto: string; experimental?: boolean }[] = [
  { id: "tls", label: "TLS 1.3 (mTLS)", proto: "TCP" },
  { id: "ws", label: "WebSocket (WSS)", proto: "TCP" },
  { id: "grpc", label: "gRPC (HTTP/2)", proto: "TCP" },
  { id: "quic", label: "QUIC (UDP/TLS 1.3)", proto: "UDP" },
  { id: "kcp", label: "KCP + FEC", proto: "UDP" },
  { id: "ssh", label: "SSH Pinned Channel", proto: "TCP" },
  { id: "tcp", label: "TCP Raw (Lab Only)", proto: "TCP", experimental: true },
  { id: "stealth", label: "Stealth AEAD (Lab)", proto: "TCP", experimental: true },
  { id: "dns_udp", label: "DNS-Shaped UDP (Lab)", proto: "UDP", experimental: true },
  { id: "icmp", label: "ICMP Linux (Lab)", proto: "ICMP", experimental: true },
];

const KERNEL_MODES = [
  { id: "gre_ipsec", label: "GRE + IPsec/IKEv2 (Encrypted)" },
  { id: "esp", label: "Native IPsec ESP (Encrypted)" },
  { id: "esp_udp", label: "ESP-in-UDP NAT-T (Encrypted)" },
  { id: "gre", label: "Bare GRE (Inner TLS Only)" },
  { id: "fou", label: "FOU GRE-over-UDP (Inner TLS Only)" },
];

export function TunnelLinkFormModal({
  open,
  onClose,
  nodes,
  flags,
  initialLink,
  defaultEdgeId,
  defaultExitId,
}: {
  open: boolean;
  onClose: () => void;
  nodes: NodeItem[];
  flags?: TunnelFeatureFlags;
  initialLink?: TunnelLinkItem | null;
  defaultEdgeId?: string;
  defaultExitId?: string;
}) {
  const qc = useQueryClient();
  const { toast } = useToast();
  const { locale, t } = useI18n();

  const edges = nodes.filter((n) => n.role === "iran_edge");
  const exits = nodes.filter((n) => n.role === "foreign_exit");

  const [name, setName] = useState("");
  const [edgeId, setEdgeId] = useState("");
  const [exitId, setExitId] = useState("");
  const [linkClass, setLinkClass] = useState<"pooled" | "kernel">("pooled");
  const [directionMode, setDirectionMode] = useState<"forward" | "reverse" | "automatic">("reverse");
  const [kernelMode, setKernelMode] = useState("gre_ipsec");
  const [transport, setTransport] = useState<TunnelTransport>("tls");
  const [preset, setPreset] = useState<"balanced" | "low_latency" | "high_concurrency" | "throughput">("balanced");
  const [carrierCount, setCarrierCount] = useState(2);
  const [loopbackPort, setLoopbackPort] = useState(18101);
  const [fwdPort, setFwdPort] = useState(19443);
  const [revPort, setRevPort] = useState(19444);
  const [tlsCompatEnabled, setTlsCompatEnabled] = useState(false);
  const [fragLen, setFragLen] = useState(40);
  const [labMode, setLabMode] = useState(false);
  const [monthlyBudgetGB, setMonthlyBudgetGB] = useState(0);
  const [stopOnCap, setStopOnCap] = useState(false);
  const [enabled, setEnabled] = useState(true);

  const [planned, setPlanned] = useState<{ preview: TunnelPlanPreview; payload: string } | null>(null);
  const [confirmApplyOpen, setConfirmApplyOpen] = useState(false);

  useEffect(() => {
    if (!open) return;
    setPlanned(null);
    setConfirmApplyOpen(false);
    setFwdPort(19443);
    setRevPort(19444);
    setFragLen(initialLink?.config_options?.tls_compat?.fragment_length ?? 40);
    setLabMode(Boolean(initialLink?.config_options?.lab_mode));
    setTlsCompatEnabled(Boolean(initialLink?.config_options?.tls_compat?.enabled));
    if (initialLink) {
      setName(initialLink.name);
      setEdgeId(initialLink.edge_node_id);
      setExitId(initialLink.exit_node_id);
      if (initialLink.mode === "kernel") {
        setLinkClass("kernel");
        setKernelMode(initialLink.kernel_mode || "gre_ipsec");
      } else {
        setLinkClass("pooled");
        setDirectionMode(initialLink.mode);
      }
      setPreset(initialLink.preset || "balanced");
      setCarrierCount(initialLink.carrier_count || 2);
      setLoopbackPort(initialLink.loopback_port || 18101);
      setMonthlyBudgetGB((initialLink.monthly_budget_bytes || 0) / (1024 ** 3));
      setStopOnCap(Boolean(initialLink.budget_stop_on_cap));
      setEnabled(initialLink.enabled);
      const fep = initialLink.endpoints?.find((e) => e.direction === "forward");
      const rep = initialLink.endpoints?.find((e) => e.direction === "reverse");
      if (fep) {
        setFwdPort(fep.port);
        setTransport(fep.transport);
      }
      if (rep) {
        setRevPort(rep.port);
        if (!fep) setTransport(rep.transport);
      }
    } else {
      const e0 = defaultEdgeId || edges[0]?.id || "";
      const x0 = defaultExitId || exits[0]?.id || "";
      setEdgeId(e0);
      setExitId(x0);
      setName(`link-${Math.floor(100 + Math.random() * 899)}`);
      setLinkClass("pooled");
      setDirectionMode("reverse");
      setTransport("tls");
      setPreset("balanced");
      setCarrierCount(2);
      setLoopbackPort(18100 + Math.floor(Math.random() * 500));
      setFwdPort(19443);
      setRevPort(19444);
      setTlsCompatEnabled(false);
      setLabMode(false);
      setMonthlyBudgetGB(0);
      setStopOnCap(false);
      setEnabled(true);
    }
  }, [open, initialLink, defaultEdgeId, defaultExitId]);

  const selectedEdge = edges.find((n) => n.id === edgeId);
  const selectedExit = exits.find((n) => n.id === exitId);
  const effectiveMode: TunnelMode = linkClass === "kernel" ? "kernel" : directionMode;
  const revSlots = effectiveMode === "automatic" ? Math.floor(carrierCount / 2) : effectiveMode === "reverse" ? carrierCount : 0;
  const fwdSlots = effectiveMode === "automatic" ? carrierCount - revSlots : effectiveMode === "forward" ? carrierCount : 0;

  const selectedTransportInfo = TRANSPORTS.find((x) => x.id === transport);
  const unavailableReasons: string[] = [];
  if (flags && !flags.tunnels_enabled) {
    unavailableReasons.push(locale === "fa" ? "فلگ tunnels_enabled در تنظیمات غیرفعال است." : "Feature flag tunnels_enabled is disabled in Settings.");
  }
  if (effectiveMode === "automatic" && flags && !flags.automatic_mode_enabled) {
    unavailableReasons.push(locale === "fa" ? "حالت Automatic در تنظیمات غیرفعال است." : "Automatic mode feature flag is disabled.");
  }
  if (effectiveMode === "kernel") {
    unavailableReasons.push(locale === "fa" ? "راه‌اندازی لینک کرنل از پنل هنوز پشتیبانی نمی‌شود." : "Kernel provisioning is unavailable in the control panel.");
  }
  if (selectedTransportInfo?.experimental && (!flags?.experimental_transports_enabled || !labMode)) {
    unavailableReasons.push(
      locale === "fa"
        ? "ترنسپورت آزمایشگاهی نیازمند فلگ experimental_transports_enabled و فعال‌سازی حالت Lab است."
        : "Experimental transport requires experimental_transports_enabled flag and Lab Mode."
    );
  }

  const buildPayload = () => {
    const endpoints: TunnelEndpointItem[] = [];
    if (effectiveMode === "forward" || effectiveMode === "automatic") {
      endpoints.push({
        direction: "forward",
        position: 0,
        peer_address: selectedExit?.public_ip || "",
        port: Number(fwdPort),
        transport,
      });
    }
    if (effectiveMode === "reverse" || effectiveMode === "automatic") {
      endpoints.push({
        direction: "reverse",
        position: 0,
        peer_address: selectedEdge?.public_ip || "",
        port: Number(revPort),
        transport,
      });
    }
    // Preserve advanced options and fallback endpoints the simple form doesn't edit.
    for (const ep of initialLink?.endpoints ?? []) {
      const first = endpoints.find((candidate) => candidate.direction === ep.direction);
      if (!first) continue;
      if (ep.position === 0) {
        if (ep.transport === first.transport) {
          first.options = ep.options;
          first.credential_ref = ep.credential_ref;
        }
      } else {
        endpoints.push(ep);
      }
    }
    const compat = initialLink?.config_options?.tls_compat;
    return {
      link_id: initialLink?.id,
      action: initialLink ? "update" : "create",
      name: name.trim(),
      edge_node_id: edgeId,
      exit_node_id: exitId,
      mode: effectiveMode,
      preset,
      carrier_count: Number(carrierCount),
      kernel_mode: effectiveMode === "kernel" ? kernelMode : null,
      loopback_port: Number(loopbackPort),
      enabled,
      monthly_budget_bytes: Math.round(Math.max(0, Number(monthlyBudgetGB)) * 1024 ** 3),
      budget_stop_on_cap: stopOnCap,
      budget_warn_percent: initialLink?.budget_warn_percent ?? 80,
      budget_reset_day: initialLink?.budget_reset_day ?? 1,
      config_options: {
        ...initialLink?.config_options,
        lab_mode: labMode,
        tls_compat: tlsCompatEnabled
          ? {
              ...compat,
              enabled: true,
              preset_name: compat?.preset_name ?? "browser_like",
              client_hello_fragment: compat?.client_hello_fragment ?? true,
              fragment_length: Number(fragLen),
              fragment_delay_ms: compat?.fragment_delay_ms ?? 5,
            }
          : { ...compat, enabled: false },
      },
      endpoints,
    };
  };

  const payload = buildPayload();
  const preview = planned?.payload === JSON.stringify(payload) ? planned.preview : null;
  const planMut = useMutation({
    mutationFn: async (request: typeof payload) => (await api.post<TunnelPlanPreview>("/tunnels/plan", request)).data,
    onSuccess: (data, request) => {
      setPlanned({ preview: data, payload: JSON.stringify(request) });
      toast(locale === "fa" ? "پیش‌نمایش پلن آماده شد" : "Plan preview ready", "success");
    },
    onError: (err: any) => toast(err.response?.data?.error || "Plan validation failed", "error"),
  });

  const applyMut = useMutation({
    mutationFn: async () => {
      if (!preview) throw new Error("Plan preview is stale");
      return (
        await api.post("/tunnels/apply", {
          plan_id: preview.plan_id,
          expected_revision: preview.base_revision,
          idempotency_key: `ui-${preview.plan_id}`,
        })
      ).data;
    },
    onSuccess: () => {
      setConfirmApplyOpen(false);
      qc.invalidateQueries({ queryKey: ["tunnels"] });
      qc.invalidateQueries({ queryKey: ["tunnel-jobs"] });
      qc.invalidateQueries({ queryKey: ["routes"] });
      toast(
        locale === "fa"
          ? "پلن در صف اجرای دوطرفه قرار گرفت (وضعیت نهایی پس از تایید هر دو سرور سبز می‌شود)"
          : "Plan queued for two-peer reconciliation (awaiting edge + exit verification)",
        "info"
      );
      onClose();
    },
    onError: (err: any) => toast(err.response?.data?.error || "Apply failed (check revision conflict)", "error"),
  });

  const testBothMut = useMutation({
    mutationFn: async () => {
      if (!initialLink) return;
      return (await api.post(`/tunnels/${initialLink.id}/action`, { action: "test" })).data;
    },
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["tunnels"] });
      toast(locale === "fa" ? "تست مسیرها انجام شد" : "Direction probe completed", "success");
    },
    onError: (err: any) => toast(err.response?.data?.error || "Probe failed", "error"),
  });

  return (
    <>
      <Modal
        open={open}
        onClose={onClose}
        title={initialLink ? (locale === "fa" ? `ویرایش لینک تانل: ${initialLink.name}` : `Edit Tunnel Link: ${initialLink.name}`) : t("topology.newLink")}
        size="lg"
      >
        <div className="space-y-4 max-h-[75vh] overflow-y-auto px-1">
          {unavailableReasons.length > 0 && (
            <div className="rounded-xl border border-amber-500/30 bg-amber-500/10 p-3 text-xs text-amber-300 space-y-1">
              <div className="flex items-center gap-1.5 font-semibold">
                <AlertTriangle className="h-4 w-4" />
                {locale === "fa" ? "محدودیت‌های پیکربندی فعلی:" : "Unavailable combination notice:"}
              </div>
              {unavailableReasons.map((r, i) => (
                <div key={i}>• {r}</div>
              ))}
            </div>
          )}

          {/* Basic identity & peers */}
          <div className="grid sm:grid-cols-3 gap-3">
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">{locale === "fa" ? "نام لینک" : "Link Name"}</label>
              <Input value={name} onChange={(e) => setName(e.target.value)} />
            </div>
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">{locale === "fa" ? "سرور ایران (Edge)" : "Iran Edge"}</label>
              <select
                value={edgeId}
                disabled={!!initialLink}
                onChange={(e) => setEdgeId(e.target.value)}
                className="h-10 w-full rounded-xl border border-white/10 bg-zinc-950/80 px-3 text-xs text-zinc-100"
              >
                {edges.map((n) => (
                  <option key={n.id} value={n.id}>
                    {n.name} ({n.public_ip})
                  </option>
                ))}
              </select>
            </div>
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">{locale === "fa" ? "سرور خارج (Exit)" : "Foreign Exit"}</label>
              <select
                value={exitId}
                disabled={!!initialLink}
                onChange={(e) => setExitId(e.target.value)}
                className="h-10 w-full rounded-xl border border-white/10 bg-zinc-950/80 px-3 text-xs text-zinc-100"
              >
                {exits.map((n) => (
                  <option key={n.id} value={n.id}>
                    {n.name} ({n.region} • {n.public_ip})
                  </option>
                ))}
              </select>
            </div>
          </div>

          {/* Separate Pooled (Direct/Reverse/Automatic) vs Linux Kernel selector */}
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={() => setLinkClass("pooled")}
              className={`flex items-center gap-1.5 rounded-xl px-3 py-2 text-xs font-medium border cursor-pointer transition ${
                linkClass === "pooled" ? "border-sky-500/40 bg-sky-500/15 text-sky-300" : "border-white/10 bg-zinc-900/60 text-zinc-400"
              }`}
            >
              <Layers className="h-3.5 w-3.5" />
              {locale === "fa" ? "لینک Pooled (Direct / Reverse / Automatic)" : "Pooled Link (Direct / Reverse / Automatic)"}
            </button>
            <button
              type="button"
              onClick={() => setLinkClass("kernel")}
              className={`flex items-center gap-1.5 rounded-xl px-3 py-2 text-xs font-medium border cursor-pointer transition ${
                linkClass === "kernel" ? "border-emerald-500/40 bg-emerald-500/15 text-emerald-300" : "border-white/10 bg-zinc-900/60 text-zinc-400"
              }`}
            >
              <Cpu className="h-3.5 w-3.5" />
              {locale === "fa" ? "لینک کرنل لینوکس (جداگانه)" : "Linux Kernel Link (Separate)"}
            </button>
          </div>

          {linkClass === "pooled" ? (
            <>
              {/* Direction Selector (independent of transport) */}
              <div className="space-y-1.5">
                <label className="text-xs text-zinc-400">
                  {locale === "fa" ? "جهت اتصال (مستقل از ترنسپورت)" : "Connection Direction Policy (Independent of Transport)"}
                </label>
                <div className="grid sm:grid-cols-3 gap-2.5">
                  {(
                    [
                      { id: "forward", icon: ArrowRight, title: t("tunnel.mode.forward"), desc: locale === "fa" ? "ایران به خارج متصل می‌شود" : "Edge dials Exit" },
                      { id: "reverse", icon: ArrowLeft, title: t("tunnel.mode.reverse"), desc: locale === "fa" ? "خارج به ایران متصل می‌شود" : "Exit dials Edge" },
                      { id: "automatic", icon: ArrowLeftRight, title: t("tunnel.mode.automatic"), desc: locale === "fa" ? "هر دو جهت فعال + سوئیچ محلی" : "Both ready + local failover" },
                    ] as const
                  ).map((opt) => {
                    const Icon = opt.icon;
                    const active = directionMode === opt.id;
                    return (
                      <button
                        key={opt.id}
                        type="button"
                        onClick={() => {
                          setDirectionMode(opt.id);
                          if (opt.id === "automatic" && carrierCount < 2) setCarrierCount(2);
                        }}
                        className={`rounded-xl border p-3 text-start transition cursor-pointer ${
                          active ? "border-sky-400/50 bg-sky-500/12 text-white" : "border-white/[0.07] bg-zinc-950/60 text-zinc-400 hover:border-white/15"
                        }`}
                      >
                        <div className="flex items-center gap-1.5 text-xs font-semibold">
                          <Icon className="h-3.5 w-3.5 text-sky-400" />
                          {opt.title}
                        </div>
                        <div className="text-[11px] text-zinc-500 mt-1">{opt.desc}</div>
                      </button>
                    );
                  })}
                </div>
              </div>

              {/* Transport Picker + Preset + Carrier Count */}
              <div className="grid sm:grid-cols-3 gap-3">
                <div className="space-y-1">
                  <label className="text-xs text-zinc-400">{locale === "fa" ? "ترنسپورت (۱۰ گزینه)" : "Transport (10 Choices)"}</label>
                  <select
                    value={transport}
                    onChange={(e) => setTransport(e.target.value as TunnelTransport)}
                    className="h-10 w-full rounded-xl border border-white/10 bg-zinc-950/80 px-3 text-xs text-zinc-100"
                    dir="ltr"
                  >
                    {TRANSPORTS.map((tr) => (
                      <option key={tr.id} value={tr.id}>
                        {tr.label} [{tr.proto}]
                      </option>
                    ))}
                  </select>
                </div>
                <div className="space-y-1">
                  <label className="text-xs text-zinc-400">{locale === "fa" ? "پریسِت بار کاری" : "Workload Preset"}</label>
                  <select
                    value={preset}
                    onChange={(e) => setPreset(e.target.value as any)}
                    className="h-10 w-full rounded-xl border border-white/10 bg-zinc-950/80 px-3 text-xs text-zinc-100"
                  >
                    <option value="balanced">Balanced (متعادل)</option>
                    <option value="low_latency">Low Latency (پینگ پایین)</option>
                    <option value="high_concurrency">High Concurrency (همزمانی بالا)</option>
                    <option value="throughput">Throughput (پهنای باند بالا)</option>
                  </select>
                </div>
                <div className="space-y-1">
                  <label className="text-xs text-zinc-400">
                    {locale === "fa" ? `تعداد کریرها (${directionMode === "automatic" ? "۲ تا ۸" : "۱ تا ۸"})` : `Total Carriers (${directionMode === "automatic" ? "2-8" : "1-8"})`}
                  </label>
                  <Input
                    type="number"
                    min={directionMode === "automatic" ? 2 : 1}
                    max={8}
                    value={carrierCount}
                    onChange={(e) => setCarrierCount(Number(e.target.value))}
                    dir="ltr"
                    className="tabular"
                  />
                </div>
              </div>

              {/* Endpoint ports & Automatic slot allocation preview */}
              <div className="rounded-xl border border-white/[0.07] bg-zinc-950/60 p-3.5 space-y-3">
                <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                  <span className="font-medium text-zinc-200">
                    {locale === "fa" ? "تخصیص اسلات‌ها و پورت‌ها" : "Slot Allocation & Directional Ports"}
                  </span>
                  <div className="flex items-center gap-2 tabular" dir="ltr">
                    <Badge variant="secondary">Forward: {fwdSlots}</Badge>
                    <Badge variant="warning">Reverse: {revSlots}</Badge>
                    <Badge>Loopback: 127.0.0.1:{loopbackPort}</Badge>
                  </div>
                </div>
                <div className="grid sm:grid-cols-3 gap-3">
                  <div className="space-y-1">
                    <label className="text-[11px] text-zinc-400">Loopback Port (Edge)</label>
                    <Input type="number" value={loopbackPort} onChange={(e) => setLoopbackPort(Number(e.target.value))} dir="ltr" className="tabular" />
                  </div>
                  {(directionMode === "forward" || directionMode === "automatic") && (
                    <div className="space-y-1">
                      <label className="text-[11px] text-zinc-400">Forward Port (Exit Listener)</label>
                      <Input type="number" value={fwdPort} onChange={(e) => setFwdPort(Number(e.target.value))} dir="ltr" className="tabular" />
                    </div>
                  )}
                  {(directionMode === "reverse" || directionMode === "automatic") && (
                    <div className="space-y-1">
                      <label className="text-[11px] text-zinc-400">Reverse Port (Edge Listener)</label>
                      <Input type="number" value={revPort} onChange={(e) => setRevPort(Number(e.target.value))} dir="ltr" className="tabular" />
                    </div>
                  )}
                </div>

                {/* Live Automatic status + Test both directions button */}
                {initialLink && (
                  <div className="border-t border-white/[0.06] pt-3 space-y-2">
                    <div className="flex items-center justify-between">
                      <div className="text-xs text-zinc-300 flex items-center gap-2">
                        <Activity className="h-3.5 w-3.5 text-sky-400" />
                        <span>
                          {locale === "fa" ? "جهت فعال مشاهده‌شده:" : "Observed Active:"}{" "}
                          <strong dir="ltr">{initialLink.observed_active_direction || "—"}</strong>
                        </span>
                        {initialLink.last_switch_reason && (
                          <span className="text-[11px] text-zinc-500">({initialLink.last_switch_reason})</span>
                        )}
                      </div>
                      <Button size="sm" variant="outline" onClick={() => testBothMut.mutate()} disabled={testBothMut.isPending}>
                        <Play className="h-3.5 w-3.5" />
                        {t("tunnel.testBoth")}
                      </Button>
                    </div>
                    {initialLink.last_health?.directions && initialLink.last_health.directions.length > 0 && (
                      <div className="grid sm:grid-cols-2 gap-2">
                        {initialLink.last_health.directions.map((d) => (
                          <div key={d.direction} className="rounded-lg border border-white/[0.06] bg-zinc-900/60 p-2.5 text-[11px] flex items-center justify-between">
                            <div>
                              <div className="font-semibold text-zinc-200 uppercase">{d.direction}</div>
                              <div className="text-zinc-500 tabular" dir="ltr">
                                {d.live_carriers}/{d.desired_carriers} carriers • {d.latency_ms}ms
                              </div>
                            </div>
                            <Badge variant={d.healthy ? "success" : "danger"}>{d.healthy ? "Healthy" : d.failure_class || "Down"}</Badge>
                          </div>
                        ))}
                      </div>
                    )}
                  </div>
                )}
              </div>

              {/* Opt-in TLS Compatibility Profile & Lab flag */}
              <div className="grid sm:grid-cols-2 gap-3">
                <div className="flex items-center justify-between rounded-xl border border-white/[0.06] bg-zinc-950/50 px-3 py-2.5">
                  <div>
                    <div className="text-xs text-zinc-200">{locale === "fa" ? "پروفایل سازگاری TLS (Fragment)" : "TLS Compatibility Profile"}</div>
                    <div className="text-[11px] text-zinc-500">ClientHello fragment ({fragLen}B)</div>
                  </div>
                  <Switch checked={tlsCompatEnabled} onCheckedChange={setTlsCompatEnabled} />
                </div>
                <div className="flex items-center justify-between rounded-xl border border-white/[0.06] bg-zinc-950/50 px-3 py-2.5">
                  <div>
                    <div className="text-xs text-zinc-200">{locale === "fa" ? "حالت آزمایشگاهی (Lab Mode)" : "Isolated Lab Mode"}</div>
                    <div className="text-[11px] text-zinc-500">{locale === "fa" ? "برای ترنسپورت‌های آزمایشی" : "Required for experimental adapters"}</div>
                  </div>
                  <Switch checked={labMode} onCheckedChange={setLabMode} />
                </div>
              </div>
              {tlsCompatEnabled && (
                <div className="space-y-1">
                  <label className="text-[11px] text-zinc-400">ClientHello Fragment Length (Bytes)</label>
                  <Input type="number" min={8} max={512} value={fragLen} onChange={(e) => setFragLen(Number(e.target.value))} dir="ltr" className="tabular" />
                </div>
              )}
            </>
          ) : (
            <div className="grid sm:grid-cols-2 gap-3">
              <div className="space-y-1">
                <label className="text-xs text-zinc-400">{locale === "fa" ? "نوع کپسوله‌سازی کرنل" : "Kernel Encapsulation Mode"}</label>
                <select
                  value={kernelMode}
                  onChange={(e) => setKernelMode(e.target.value)}
                  className="h-10 w-full rounded-xl border border-white/10 bg-zinc-950/80 px-3 text-xs text-zinc-100"
                >
                  {KERNEL_MODES.map((km) => (
                    <option key={km.id} value={km.id}>
                      {km.label}
                    </option>
                  ))}
                </select>
              </div>
              <div className="space-y-1">
                <label className="text-xs text-zinc-400">Loopback / Tunnel Port Reference</label>
                <Input type="number" value={loopbackPort} onChange={(e) => setLoopbackPort(Number(e.target.value))} dir="ltr" className="tabular" />
              </div>
            </div>
          )}

          <div className="flex items-center justify-between">
            <span>{locale === "fa" ? "فعال‌سازی لینک" : "Enable link"}</span>
            <Switch checked={enabled} onCheckedChange={setEnabled} />
          </div>

          {/* Monthly Budget Cap */}
          <div className="grid sm:grid-cols-2 gap-3">
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">{locale === "fa" ? "بودجه ماهانه لینک (GB، صفر = نامحدود)" : "Monthly Link Budget (GB, 0 = unlimited)"}</label>
              <Input type="number" min={0} value={monthlyBudgetGB} onChange={(e) => setMonthlyBudgetGB(Number(e.target.value))} dir="ltr" className="tabular" />
            </div>
            <div className="flex items-center justify-between rounded-xl border border-white/[0.06] bg-zinc-950/50 px-3 py-2.5 mt-5">
              <span className="text-xs text-zinc-300">{locale === "fa" ? "توقف خودکار در اتمام بودجه" : "Stop link automatically at cap"}</span>
              <Switch checked={stopOnCap} onCheckedChange={setStopOnCap} />
            </div>
          </div>

          {/* Plan Preview Box */}
          {preview && (
            <div className="rounded-xl border border-sky-500/30 bg-sky-500/8 p-4 space-y-2.5 text-xs">
              <div className="flex items-center justify-between">
                <span className="font-semibold text-sky-300 flex items-center gap-1.5">
                  <Shield className="h-4 w-4" />
                  {locale === "fa" ? `پیش‌نمایش پلن (Rev ${preview.base_revision} → ${preview.target_revision})` : `Plan Preview (Rev ${preview.base_revision} → ${preview.target_revision})`}
                </span>
                <Badge variant="secondary" dir="ltr">
                  {preview.loopback_target}
                </Badge>
              </div>
              <div className="text-[11px] text-zinc-300" dir="ltr">
                {preview.edge_host} ⇄ {preview.exit_host} ({preview.mode})
              </div>
              <div className="grid sm:grid-cols-2 gap-2 text-[11px]">
                <div className="rounded-lg bg-zinc-950/70 p-2.5 space-y-1">
                  <div className="font-semibold text-zinc-300">{locale === "fa" ? "تغییرات پورت و فایروال" : "Port & Firewall Changes"}</div>
                  {preview.port_changes.map((c, i) => (
                    <div key={i} className="text-zinc-400" dir="ltr">• {c}</div>
                  ))}
                  {preview.firewall_changes?.map((c, i) => (
                    <div key={i} className="text-amber-300/90" dir="ltr">• {c}</div>
                  ))}
                </div>
                <div className="rounded-lg bg-zinc-950/70 p-2.5 space-y-1">
                  <div className="font-semibold text-zinc-300">{locale === "fa" ? "قطعی مورد انتظار و بازگشت" : "Interruption & Rollback"}</div>
                  <div className="text-zinc-400">{preview.expected_interruption}</div>
                  {preview.rollback_steps.map((s, i) => (
                    <div key={i} className="text-zinc-500">↺ {s}</div>
                  ))}
                </div>
              </div>
            </div>
          )}

          {/* Actions */}
          <div className="flex items-center justify-end gap-2 pt-2 border-t border-white/[0.06]">
            <Button variant="ghost" onClick={onClose}>
              {locale === "fa" ? "بستن" : "Close"}
            </Button>
            <Button variant="outline" onClick={() => planMut.mutate(payload)} disabled={planMut.isPending || unavailableReasons.length > 0}>
              {t("tunnel.preview")}
            </Button>
            <Button onClick={() => setConfirmApplyOpen(true)} disabled={!preview || applyMut.isPending || planMut.isPending || unavailableReasons.length > 0}>
              {t("tunnel.apply")}
            </Button>
          </div>
        </div>
      </Modal>

      <ConfirmModal
        open={confirmApplyOpen && !!preview}
        onClose={() => setConfirmApplyOpen(false)}
        onConfirm={() => applyMut.mutate()}
        title={locale === "fa" ? "اعمال تغییرات دوطرفه لینک تانل" : "Apply Two-Peer Tunnel Plan"}
        description={
          locale === "fa"
            ? "این عملیات ابتدا روی سرور شنونده و سپس روی سرور شماره‌گیر آماده‌سازی و تست می‌شود. آیا از اعمال پلن پیش‌نمایش‌شده مطمئن هستید؟"
            : "This stages the listener first, then the dialer, verifies connectivity, and switches routes only after verification. Proceed?"
        }
        confirmLabel={t("tunnel.apply")}
        tone="warning"
      />
    </>
  );
}
