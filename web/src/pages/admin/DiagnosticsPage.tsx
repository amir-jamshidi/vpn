import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Activity,
  Bell,
  CheckCircle2,
  Copy,
  Gauge,
  Plus,
  RefreshCw,
  ShieldCheck,
  Terminal,
  Trash2,
  Wrench,
} from "lucide-react";
import { api } from "@/api/client";
import { Button } from "@/components/ui/button";
import { Badge, Card, CardContent, CardHeader, CardTitle, ConfirmModal, Input, Switch } from "@/components/ui/primitives";
import { useToast } from "@/components/ui/toast";
import { useI18n } from "@/lib/i18n";
import type {
  AlertWebhookItem,
  DiagnosticFinding,
  FleetGrantItem,
  NodeItem,
  PathBenchmarkItem,
  TunnelLinkItem,
} from "@/types";

export function DiagnosticsPage() {
  const qc = useQueryClient();
  const { toast } = useToast();
  const { locale, t } = useI18n();

  const { data: report, refetch: refetchReport, isFetching } = useQuery<{
    generated_at: string;
    finding_count: number;
    findings: DiagnosticFinding[];
  }>({
    queryKey: ["diagnostics-report"],
    queryFn: async () => (await api.get("/diagnostics/report")).data,
  });

  const { data: nodes = [] } = useQuery<NodeItem[]>({
    queryKey: ["nodes"],
    queryFn: async () => (await api.get("/nodes")).data,
  });
  const { data: tunnelResp } = useQuery<{ links: TunnelLinkItem[] }>({
    queryKey: ["tunnels"],
    queryFn: async () => (await api.get("/tunnels")).data,
  });
  const { data: grants = [] } = useQuery<FleetGrantItem[]>({
    queryKey: ["fleet-grants"],
    queryFn: async () => (await api.get("/fleet/grants")).data,
  });
  const { data: benchmarks = [] } = useQuery<PathBenchmarkItem[]>({
    queryKey: ["fleet-benchmarks"],
    queryFn: async () => (await api.get("/fleet/benchmarks")).data,
  });
  const { data: webhooks = [] } = useQuery<AlertWebhookItem[]>({
    queryKey: ["alert-webhooks"],
    queryFn: async () => (await api.get("/diagnostics/webhooks")).data,
  });

  // Scoped repair preview + confirmation
  const [repairTarget, setRepairTarget] = useState<DiagnosticFinding | null>(null);
  const [repairPreview, setRepairPreview] = useState("");

  // Enrollment Grant state
  const [grantHost, setGrantHost] = useState("");
  const [grantName, setGrantName] = useState("");
  const [grantRole, setGrantRole] = useState<"iran_edge" | "foreign_exit">("iran_edge");
  const [grantRegion, setGrantRegion] = useState("IR");
  const [enrollmentToken, setEnrollmentToken] = useState("");

  // Webhook state
  const [whName, setWhName] = useState("");
  const [whUrl, setWhUrl] = useState("");
  const [whSev, setWhSev] = useState<"info" | "warning" | "critical">("warning");
  const [whEnabled, setWhEnabled] = useState(true);

  // Benchmark state
  const [benchSource, setBenchSource] = useState("");
  const [benchTarget, setBenchTarget] = useState("");
  const [benchKind, setBenchKind] = useState<"host" | "path">("host");

  // Budget reset confirm
  const [budgetResetLink, setBudgetResetLink] = useState<TunnelLinkItem | null>(null);

  const previewRepairMut = useMutation({
    mutationFn: async (f: DiagnosticFinding) => {
      const { data } = await api.post("/diagnostics/repair", {
        repair_kind: f.repair_kind,
        target_id: f.target_id,
        dry_run: true,
      });
      return { finding: f, preview: data.preview as string };
    },
    onSuccess: ({ finding, preview }) => {
      setRepairTarget(finding);
      setRepairPreview(preview);
    },
    onError: (err: any) => toast(err.response?.data?.error || "Repair blocked", "error"),
  });

  const applyRepairMut = useMutation({
    mutationFn: async () => {
      if (!repairTarget) return;
      return (
        await api.post("/diagnostics/repair", {
          repair_kind: repairTarget.repair_kind,
          target_id: repairTarget.target_id,
          dry_run: false,
        })
      ).data;
    },
    onSuccess: () => {
      setRepairTarget(null);
      refetchReport();
      toast(locale === "fa" ? "تعمیر محدود با موفقیت انجام و ثبت شد" : "Scoped repair applied and audited", "success");
    },
    onError: (err: any) => toast(err.response?.data?.error || "Repair failed", "error"),
  });

  const createGrantMut = useMutation({
    mutationFn: async () =>
      (
        await api.post("/fleet/grants", {
          expected_host: grantHost.trim(),
          node_name: grantName.trim(),
          role: grantRole,
          region: grantRegion.trim(),
          ttl_minutes: 15,
        })
      ).data,
    onSuccess: (data) => {
      setEnrollmentToken(data.enrollment_token || "");
      setGrantHost("");
      setGrantName("");
      qc.invalidateQueries({ queryKey: ["fleet-grants"] });
      toast(locale === "fa" ? "توکن ثبت‌نام یک‌بارمصرف صادر شد (اعتبار ۱۵ دقیقه)" : "Single-use enrollment token issued (valid for 15 minutes)", "success");
    },
    onError: (err: any) => toast(err.response?.data?.error || "Grant creation failed", "error"),
  });

  const runBenchMut = useMutation({
    mutationFn: async () =>
      (
        await api.post("/fleet/benchmarks", {
          source_node_id: benchSource || nodes[0]?.id,
          target_node_id: benchKind === "path" ? benchTarget || nodes[1]?.id : undefined,
          kind: benchKind,
          samples: 3,
        })
      ).data,
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["fleet-benchmarks"] });
      toast(locale === "fa" ? "بنچمارک اجرا شد" : "Benchmark completed", "success");
    },
    onError: (err: any) => toast(err.response?.data?.error || "Benchmark failed", "error"),
  });

  const createWebhookMut = useMutation({
    mutationFn: async () =>
      (
        await api.post("/diagnostics/webhooks", {
          name: whName.trim(),
          url: whUrl.trim(),
          min_severity: whSev,
          enabled: whEnabled,
        })
      ).data,
    onSuccess: () => {
      setWhName("");
      setWhUrl("");
      qc.invalidateQueries({ queryKey: ["alert-webhooks"] });
      toast(locale === "fa" ? "وب‌هوک HTTPS اضافه شد" : "HTTPS webhook added", "success");
    },
    onError: (err: any) => toast(err.response?.data?.error || "Invalid webhook URL", "error"),
  });

  const deleteWebhookMut = useMutation({
    mutationFn: async (id: string) => (await api.delete(`/diagnostics/webhooks/${id}`)).data,
    onSuccess: () => qc.invalidateQueries({ queryKey: ["alert-webhooks"] }),
  });

  const resetBudgetMut = useMutation({
    mutationFn: async (id: string) => (await api.post(`/tunnels/${id}/budget-reset`)).data,
    onSuccess: () => {
      setBudgetResetLink(null);
      qc.invalidateQueries({ queryKey: ["tunnels"] });
      toast(locale === "fa" ? "بودجه ماهانه لینک بازنشانی شد" : "Monthly link budget reset", "success");
    },
  });

  const links = tunnelResp?.links || [];
  const findings = report?.findings || [];

  return (
    <div className="space-y-6 w-full">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="text-xl font-bold text-white flex items-center gap-2">
            <ShieldCheck className="h-5 w-5 text-emerald-400" />
            {t("diag.title")}
          </h2>
          <p className="text-xs text-zinc-500 mt-1">{t("diag.subtitle")}</p>
        </div>
        <Button variant="outline" size="sm" onClick={() => refetchReport()} disabled={isFetching}>
          <RefreshCw className={`h-4 w-4 ${isFetching ? "animate-spin" : ""}`} />
          {locale === "fa" ? "بررسی مجدد" : "Run Check"}
        </Button>
      </div>

      {/* 1. Read-Only Diagnostics + Scoped Idempotent Repairs */}
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center justify-between">
            <span className="flex items-center gap-2">
              <Wrench className="h-4 w-4 text-sky-400" />
              {locale === "fa" ? "گزارش سلامت ناوگان و تانل‌ها (فقط‌خواندنی)" : "Read-Only Fleet & Tunnel Diagnostics"}
            </span>
            <Badge variant={findings.length === 0 ? "success" : "warning"}>
              {findings.length === 0 ? (locale === "fa" ? "سالم" : "All Clear") : `${findings.length} findings`}
            </Badge>
          </CardTitle>
        </CardHeader>
        <CardContent className="space-y-2.5">
          {findings.length === 0 ? (
            <div className="flex items-center gap-2 text-xs text-emerald-400 py-2">
              <CheckCircle2 className="h-4 w-4" />
              {locale === "fa" ? "هیچ خطای نسخه، گواهی منقضی، صف متوقف یا بودجه تمام‌شده مشاهده نشد." : "No version drift, cert expiry, stuck jobs, or budget caps detected."}
            </div>
          ) : (
            findings.map((f) => (
              <div key={f.id} className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-white/[0.06] bg-zinc-950/60 p-3 text-xs">
                <div className="space-y-0.5">
                  <div className="flex items-center gap-2">
                    <Badge variant={f.severity === "critical" ? "danger" : f.severity === "warning" ? "warning" : "default"}>
                      {f.category}
                    </Badge>
                    <span className="font-semibold text-zinc-100">{f.target_name}</span>
                  </div>
                  <div className="text-zinc-400">{f.summary}</div>
                </div>
                {f.repairable && (
                  <Button size="sm" variant="outline" onClick={() => previewRepairMut.mutate(f)} disabled={previewRepairMut.isPending}>
                    <Wrench className="h-3.5 w-3.5" />
                    {locale === "fa" ? "پیش‌نمایش تعمیر" : "Preview Repair"}
                  </Button>
                )}
              </div>
            ))
          )}
        </CardContent>
      </Card>

      <div className="grid gap-6 lg:grid-cols-2">
        {/* 2. Fleet enrollment */}
        <Card>
          <CardHeader>
            <CardTitle className="flex items-center gap-2">
              <Terminal className="h-4 w-4 text-cyan-400" />
              {locale === "fa" ? "ثبت‌نام هدایت‌شده سرور جدید (Single-Use Grant)" : "Guided Fleet Enrollment (Single-Use Grant)"}
            </CardTitle>
          </CardHeader>
          <CardContent className="space-y-3 text-xs">
            <div className="grid sm:grid-cols-2 gap-2.5">
              <Input placeholder={locale === "fa" ? "نام سرور (مثلاً IR-Edge-2)" : "Node Name"} value={grantName} onChange={(e) => setGrantName(e.target.value)} />
              <Input placeholder={locale === "fa" ? "IP مورد انتظار سرور" : "Expected Host IP"} value={grantHost} onChange={(e) => setGrantHost(e.target.value)} dir="ltr" className="tabular" />
              <select
                value={grantRole}
                onChange={(e) => setGrantRole(e.target.value as any)}
                className="h-10 rounded-xl border border-white/10 bg-zinc-950/80 px-3 text-xs text-zinc-100"
              >
                <option value="iran_edge">Iran Edge</option>
                <option value="foreign_exit">Foreign Exit</option>
              </select>
              <Input placeholder="Region (IR / FR / DE)" value={grantRegion} onChange={(e) => setGrantRegion(e.target.value)} dir="ltr" />
            </div>
            <Button size="sm" onClick={() => createGrantMut.mutate()} disabled={createGrantMut.isPending}>
              <Plus className="h-3.5 w-3.5" />
              {locale === "fa" ? "صدور توکن یک‌بارمصرف" : "Issue Single-Use Grant"}
            </Button>
            {enrollmentToken && (
              <div className="rounded-xl border border-sky-500/30 bg-zinc-950 p-3 space-y-2">
                <div className="flex items-center justify-between text-[11px] text-sky-300">
                  <span>{locale === "fa" ? "توکن ثبت‌نام یک‌بارمصرف (فقط همین‌جا نمایش داده می‌شود)" : "Single-use enrollment token (shown once)"}</span>
                  <Button
                    size="sm"
                    variant="ghost"
                    aria-label={locale === "fa" ? "کپی توکن" : "Copy token"}
                    onClick={async () => {
                      try {
                        await navigator.clipboard.writeText(enrollmentToken);
                        toast(locale === "fa" ? "کپی شد" : "Token copied", "success");
                      } catch {
                        toast(locale === "fa" ? "کپی توکن ناموفق بود" : "Could not copy token", "error");
                      }
                    }}
                  >
                    <Copy className="h-3.5 w-3.5" />
                  </Button>
                </div>
                <pre className="text-[10px] text-zinc-300 overflow-x-auto" dir="ltr">{enrollmentToken}</pre>
                <Button size="sm" variant="ghost" onClick={() => setEnrollmentToken("")}>
                  {locale === "fa" ? "پنهان کردن توکن" : "Dismiss token"}
                </Button>
              </div>
            )}
            <div className="text-[11px] text-zinc-500">
              {locale === "fa" ? `گرنت‌های صادرشده اخیر: ${grants.length}` : `Recent grants issued: ${grants.length}`}
            </div>
          </CardContent>
        </Card>

        {/* 3. On-Demand Host & Path Benchmarks */}
        <Card>
          <CardHeader>
            <CardTitle className="flex items-center gap-2">
              <Gauge className="h-4 w-4 text-sky-400" />
              {locale === "fa" ? "بنچمارک مسیر و سخت‌افزار سرورها" : "On-Demand Host & Path Benchmarks"}
            </CardTitle>
          </CardHeader>
          <CardContent className="space-y-3 text-xs">
            <div className="grid sm:grid-cols-3 gap-2">
              <select
                value={benchKind}
                onChange={(e) => setBenchKind(e.target.value as any)}
                className="h-10 rounded-xl border border-white/10 bg-zinc-950/80 px-3 text-xs text-zinc-100"
              >
                <option value="host">Host Benchmark</option>
                <option value="path">Peer Path Probe</option>
              </select>
              <select
                value={benchSource}
                onChange={(e) => setBenchSource(e.target.value)}
                className="h-10 rounded-xl border border-white/10 bg-zinc-950/80 px-3 text-xs text-zinc-100"
              >
                <option value="">{locale === "fa" ? "سرور مبدا..." : "Source Node..."}</option>
                {nodes.map((n) => (
                  <option key={n.id} value={n.id}>{n.name}</option>
                ))}
              </select>
              {benchKind === "path" && (
                <select
                  value={benchTarget}
                  onChange={(e) => setBenchTarget(e.target.value)}
                  className="h-10 rounded-xl border border-white/10 bg-zinc-950/80 px-3 text-xs text-zinc-100"
                >
                  <option value="">{locale === "fa" ? "سرور مقصد..." : "Target Peer..."}</option>
                  {nodes.map((n) => (
                    <option key={n.id} value={n.id}>{n.name}</option>
                  ))}
                </select>
              )}
            </div>
            <Button size="sm" onClick={() => runBenchMut.mutate()} disabled={runBenchMut.isPending || nodes.length === 0}>
              <Activity className="h-3.5 w-3.5" />
              {locale === "fa" ? "اجرای تست" : "Run Benchmark"}
            </Button>
            <div className="space-y-1.5 max-h-40 overflow-y-auto">
              {benchmarks.slice(0, 6).map((b) => (
                <div key={b.id} className="flex items-center justify-between rounded-lg border border-white/[0.06] bg-zinc-950/60 px-2.5 py-1.5 text-[11px]" dir="ltr">
                  <span className="text-zinc-300 uppercase">{b.kind} ({b.region || "—"})</span>
                  <span className="text-zinc-400 tabular">
                    {b.kind === "host" ? `CPU ${b.cpu_percent.toFixed(1)}% • RAM ${Math.round(b.mem_mb)}MB` : `TTFB ${b.ttfb_ms}ms • Loss ${b.loss_percent.toFixed(0)}%`}
                  </span>
                  <Badge variant={b.status === "completed" ? "success" : "danger"}>{b.status}</Badge>
                </div>
              ))}
            </div>
          </CardContent>
        </Card>
      </div>

      {/* 4. Monthly Tunnel Infrastructure Budgets + Allowlisted HTTPS Webhooks */}
      <div className="grid gap-6 lg:grid-cols-2">
        <Card>
          <CardHeader>
            <CardTitle>{locale === "fa" ? "بودجه ماهانه لینک‌های تانل (زیرساخت)" : "Monthly Tunnel Infrastructure Budgets"}</CardTitle>
          </CardHeader>
          <CardContent className="space-y-2.5 text-xs">
            {links.length === 0 ? (
              <div className="text-zinc-500">{locale === "fa" ? "لینک تانلی ثبت نشده است." : "No tunnel links configured."}</div>
            ) : (
              links.map((lk) => {
                const usedGB = (lk.monthly_used_bytes / 1024 ** 3).toFixed(2);
                const capGB = lk.monthly_budget_bytes > 0 ? (lk.monthly_budget_bytes / 1024 ** 3).toFixed(0) + " GB" : "∞";
                return (
                  <div key={lk.id} className="flex items-center justify-between rounded-xl border border-white/[0.06] bg-zinc-950/60 p-3">
                    <div>
                      <div className="font-semibold text-zinc-100">{lk.name}</div>
                      <div className="text-[11px] text-zinc-400 tabular" dir="ltr">
                        {usedGB} GB / {capGB} {lk.budget_stopped_at ? "• CAPPED" : ""}
                      </div>
                    </div>
                    <Button size="sm" variant="outline" onClick={() => setBudgetResetLink(lk)}>
                      {locale === "fa" ? "بازنشانی بودجه" : "Reset Budget"}
                    </Button>
                  </div>
                );
              })
            )}
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle className="flex items-center gap-2">
              <Bell className="h-4 w-4 text-amber-400" />
              {locale === "fa" ? "وب‌هوک‌های هشدار HTTPS (Allowlisted)" : "Allowlisted HTTPS Alert Webhooks"}
            </CardTitle>
          </CardHeader>
          <CardContent className="space-y-3 text-xs">
            <div className="grid sm:grid-cols-2 gap-2">
              <Input placeholder={locale === "fa" ? "نام وب‌هوک" : "Webhook Name"} value={whName} onChange={(e) => setWhName(e.target.value)} />
              <Input placeholder="https://alerts.yourdomain.com/hook" value={whUrl} onChange={(e) => setWhUrl(e.target.value)} dir="ltr" />
            </div>
            <div className="flex items-center justify-between gap-2">
              <select
                value={whSev}
                onChange={(e) => setWhSev(e.target.value as any)}
                className="h-9 rounded-xl border border-white/10 bg-zinc-950/80 px-3 text-xs text-zinc-100"
              >
                <option value="info">Info+</option>
                <option value="warning">Warning+</option>
                <option value="critical">Critical Only</option>
              </select>
              <div className="flex items-center gap-2">
                <Switch checked={whEnabled} onCheckedChange={setWhEnabled} />
                <Button size="sm" onClick={() => createWebhookMut.mutate()} disabled={createWebhookMut.isPending}>
                  <Plus className="h-3.5 w-3.5" />
                  {locale === "fa" ? "افزودن" : "Add"}
                </Button>
              </div>
            </div>
            <div className="space-y-1.5">
              {webhooks.map((wh) => (
                <div key={wh.id} className="flex items-center justify-between rounded-lg border border-white/[0.06] bg-zinc-950/60 px-3 py-2 text-[11px]">
                  <div className="min-w-0">
                    <div className="font-medium text-zinc-200">{wh.name} <Badge>{wh.min_severity}</Badge></div>
                    <div className="text-zinc-500 truncate" dir="ltr">{wh.url}</div>
                  </div>
                  <Button size="icon" variant="ghost" onClick={() => deleteWebhookMut.mutate(wh.id)}>
                    <Trash2 className="h-3.5 w-3.5 text-red-400" />
                  </Button>
                </div>
              ))}
            </div>
          </CardContent>
        </Card>
      </div>

      <ConfirmModal
        open={Boolean(repairTarget)}
        onClose={() => setRepairTarget(null)}
        onConfirm={() => applyRepairMut.mutate()}
        title={locale === "fa" ? "تایید تعمیر محدود" : "Confirm Scoped Repair"}
        description={repairPreview}
        confirmLabel={locale === "fa" ? "اجرای تعمیر" : "Execute Repair"}
        tone="warning"
      />

      <ConfirmModal
        open={Boolean(budgetResetLink)}
        onClose={() => setBudgetResetLink(null)}
        onConfirm={() => budgetResetLink && resetBudgetMut.mutate(budgetResetLink.id)}
        title={locale === "fa" ? "بازنشانی بودجه ماهانه لینک" : "Reset Monthly Link Budget"}
        description={
          locale === "fa"
            ? `شمارنده مصرف ماهانه لینک «${budgetResetLink?.name}» صفر شده و در لاگ ممیزی ثبت می‌شود.`
            : `Reset monthly infrastructure usage counter for "${budgetResetLink?.name}" (audited)?`
        }
        confirmLabel={locale === "fa" ? "بازنشانی" : "Reset"}
        tone="warning"
      />
    </div>
  );
}
