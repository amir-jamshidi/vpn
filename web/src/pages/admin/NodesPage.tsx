import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useForm } from "react-hook-form";
import { zodResolver } from "@hookform/resolvers/zod";
import { z } from "zod";
import {
  Activity,
  ArrowLeft,
  Check,
  Copy,
  Network,
  Pencil,
  Plus,
  Power,
  RefreshCw,
  RotateCcw,
  Save,
  Server,
  Terminal,
  Trash2,
  UploadCloud,
} from "lucide-react";
import { api } from "@/api/client";
import type { NodeItem, NodeRouteItem, TunnelFeatureFlags, TunnelLinkItem } from "@/types";
import { TunnelLinkFormModal } from "@/components/TunnelLinkFormModal";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle, ConfirmModal, Input, Modal, PageLoader, StatusDot, Switch } from "@/components/ui/primitives";
import { useToast } from "@/components/ui/toast";
import { copyToClipboard, formatBytes } from "@/lib/utils";

const nodeFormSchema = z.object({
  name: z.string().min(2, "نام سرور الزامی است"),
  role: z.enum(["iran_edge", "foreign_exit"]),
  region: z.string().min(2, "کد منطقه (مثلاً IR یا DE)"),
  public_ip: z.string().min(7, "آی‌پی معتبر وارد کنید"),
  domain: z.string().optional(),
  agent_port: z.coerce.number().int().min(1).max(65535),
  agent_token: z.string().optional(),
  xray_port: z.coerce.number().int().min(1).max(65535),
  traffic_multiplier: z.coerce.number().min(0.1).max(10),
  upstream_node_id: z.string().optional(),
  sni: z.string().min(3),
  is_active: z.boolean().optional(),
});

type NodeFormValues = z.infer<typeof nodeFormSchema>;

const routeFormSchema = z.object({
  name: z.string().min(2, "نام نمایشی مسیر الزامی است"),
  iran_node_id: z.string().min(1, "سرور ایران را انتخاب کنید"),
  foreign_node_id: z.string().min(1, "سرور خارج را انتخاب کنید"),
  listen_port: z.coerce.number().int().min(1).max(65535),
  link_id: z.string().optional(),
  traffic_multiplier: z.coerce.number().min(0.1).max(10),
  priority: z.coerce.number().int().min(0).max(999),
  is_active: z.boolean(),
});

type RouteFormValues = z.infer<typeof routeFormSchema>;

// Safe non-reserved listener ports (ensure extra ports are opened via EXTRA_ROUTE_PORTS in setup-ubuntu24.sh)
const SUGGESTED_PORTS = [443, 2053, 2083, 5443, 8445, 9443, 10443, 20443, 25443];

function regionToFlag(region?: string): string {
  if (!region) return "🌍";
  const match = region.toUpperCase().match(/[A-Z]{2}/);
  if (!match) return "🌍";
  const code = match[0] === "UK" ? "GB" : match[0];
  return String.fromCodePoint(
    0x1f1e6 + (code.charCodeAt(0) - 65),
    0x1f1e6 + (code.charCodeAt(1) - 65)
  );
}

function buildRouteDisplayName(iranRegion?: string, foreignRegion?: string): string {
  const ir = (iranRegion || "IR").toUpperCase().slice(0, 2);
  return `🌊 Atlas - ${ir} -> ${regionToFlag(foreignRegion)}`;
}

function nodeStatusDot(status?: NodeItem["status"]) {
  switch (status) {
    case "online":
      return <StatusDot tone="online" label="آنلاین" pulse />;
    case "degraded":
      return <StatusDot tone="warning" label="ناپایدار" />;
    case "killed":
      return <StatusDot tone="danger" label="خاموشی اضطراری" />;
    default:
      return <StatusDot tone="danger" label="آفلاین" />;
  }
}

export function NodesPage() {
  const qc = useQueryClient();
  const { toast } = useToast();
  const [openAdd, setOpenAdd] = useState(false);
  const [editingNode, setEditingNode] = useState<NodeItem | null>(null);
  const [setupNode, setSetupNode] = useState<NodeItem | null>(null);
  const [openRouteModal, setOpenRouteModal] = useState(false);
  const [editingRoute, setEditingRoute] = useState<NodeRouteItem | null>(null);
  const [openTunnelModal, setOpenTunnelModal] = useState(false);
  const [editingTunnelLink, setEditingTunnelLink] = useState<TunnelLinkItem | null>(null);
  const [copiedId, setCopiedId] = useState<string>("");
  const [checkingAll, setCheckingAll] = useState(false);
  const [confirmNodeAction, setConfirmNodeAction] = useState<{
    node: NodeItem;
    type: "delete" | "kill" | "restart";
  } | null>(null);
  const [confirmRouteAction, setConfirmRouteAction] = useState<{
    route: NodeRouteItem;
    type: "delete" | "disable";
  } | null>(null);
  const [busyActionKey, setBusyActionKey] = useState<string>("");

  const { data: nodes = [], isLoading } = useQuery<NodeItem[]>({
    queryKey: ["nodes"],
    queryFn: async () => (await api.get("/nodes")).data,
    refetchInterval: 15000,
  });

  const { data: routes = [] } = useQuery<NodeRouteItem[]>({
    queryKey: ["routes"],
    queryFn: async () => (await api.get("/routes")).data,
    refetchInterval: 15000,
  });

  const { data: tunnelData } = useQuery<{ flags: TunnelFeatureFlags; links: TunnelLinkItem[] }>({
    queryKey: ["tunnels"],
    queryFn: async () => (await api.get("/tunnels")).data,
    refetchInterval: 15000,
  });
  const tunnelLinks = tunnelData?.links || [];

  const iranNodes = nodes.filter((n) => n.role === "iran_edge");
  const foreignNodes = nodes.filter((n) => n.role === "foreign_exit");

  const handleCopy = async (text: string, id: string, message: string) => {
    const ok = await copyToClipboard(text);
    if (ok) {
      setCopiedId(id);
      toast(message, "success");
      setTimeout(() => setCopiedId((prev) => (prev === id ? "" : prev)), 2000);
    } else {
      toast("امکان کپی خودکار نبود", "error");
    }
  };

  const checkAllNodes = async () => {
    if (nodes.length === 0) return;
    setCheckingAll(true);
    try {
      await Promise.allSettled(nodes.map((n) => api.post(`/nodes/${n.id}/check`, {})));
      qc.invalidateQueries({ queryKey: ["nodes"] });
      qc.invalidateQueries({ queryKey: ["routes"] });
      toast("سلامت همه سرورها بررسی شد", "success");
    } finally {
      setCheckingAll(false);
    }
  };

  // --- Node Create / Edit Form ---
  const {
    register,
    handleSubmit,
    watch,
    setValue,
    reset,
    formState: { errors, isSubmitting },
  } = useForm<NodeFormValues>({
    resolver: zodResolver(nodeFormSchema),
    defaultValues: {
      role: "iran_edge",
      region: "IR",
      agent_port: 8443,
      xray_port: 443,
      traffic_multiplier: 1.0,
      sni: "www.microsoft.com",
      is_active: true,
    },
  });

  const selectedRole = watch("role");

  const openCreateNodeModal = () => {
    setEditingNode(null);
    reset({
      name: "",
      role: "foreign_exit",
      region: "DE",
      public_ip: "",
      domain: "",
      agent_port: 8443,
      agent_token: "",
      xray_port: 443,
      traffic_multiplier: 1.0,
      upstream_node_id: "",
      sni: "www.microsoft.com",
      is_active: true,
    });
    setOpenAdd(true);
  };

  const openEditNodeModal = (node: NodeItem) => {
    setEditingNode(node);
    reset({
      name: node.name,
      role: node.role,
      region: node.region,
      public_ip: node.public_ip,
      domain: node.domain || "",
      agent_port: node.agent_port,
      agent_token: node.agent_token || "",
      xray_port: node.xray_port,
      traffic_multiplier: node.traffic_multiplier,
      upstream_node_id: node.upstream_node_id || "",
      sni: node.protocol_config?.sni || "www.microsoft.com",
      is_active: node.is_active,
    });
    setOpenAdd(true);
  };

  const saveNodeMut = useMutation({
    mutationFn: async (form: NodeFormValues) => {
      if (editingNode) {
        const mergedProtocolConfig = {
          ...(editingNode.protocol_config || {}),
          sni: form.sni,
          dest: `${form.sni}:443`,
        };
        const payload = {
          name: form.name,
          region: form.region,
          public_ip: form.public_ip,
          domain: form.domain || "",
          agent_port: form.agent_port,
          agent_token: form.agent_token || "",
          xray_port: form.xray_port,
          traffic_multiplier: form.traffic_multiplier,
          upstream_node_id:
            editingNode.role === "iran_edge" && form.upstream_node_id ? form.upstream_node_id : null,
          is_active: form.is_active ?? true,
          protocol_config: mergedProtocolConfig,
        };
        const updated = (await api.put(`/nodes/${editingNode.id}`, payload)).data;
        try {
          await api.post(`/nodes/${editingNode.id}/sync`, {});
          return { updated, synced: true };
        } catch {
          return { updated, synced: false };
        }
      }

      const payload = {
        name: form.name,
        role: form.role,
        region: form.region,
        public_ip: form.public_ip,
        domain: form.domain || "",
        agent_port: form.agent_port,
        agent_token: form.agent_token || "",
        xray_port: form.xray_port,
        protocol: "vless_reality",
        traffic_multiplier: form.traffic_multiplier,
        upstream_node_id: form.role === "iran_edge" && form.upstream_node_id ? form.upstream_node_id : null,
        protocol_config: {
          sni: form.sni,
          dest: `${form.sni}:443`,
          fingerprint: "chrome",
          flow: "xtls-rprx-vision",
        },
      };
      return { updated: (await api.post("/nodes", payload)).data, synced: false };
    },
    onSuccess: (res) => {
      qc.invalidateQueries({ queryKey: ["nodes"] });
      qc.invalidateQueries({ queryKey: ["routes"] });
      setOpenAdd(false);
      const wasEdit = !!editingNode;
      setEditingNode(null);
      reset();
      if (wasEdit) {
        toast(
          res.synced ? "سرور ذخیره و خودکار سینک شد" : "سرور ذخیره شد (سینک دستی نیاز است)",
          res.synced ? "success" : "info"
        );
      } else {
        toast("سرور جدید ثبت شد", "success");
      }
    },
    onError: (err: any) => {
      toast(err.response?.data?.error || "خطا در ذخیره سرور", "error");
    },
  });

  // --- Route Create / Edit Form ---
  const routeForm = useForm<RouteFormValues>({
    resolver: zodResolver(routeFormSchema),
    defaultValues: {
      name: "",
      iran_node_id: "",
      foreign_node_id: "",
      listen_port: 2053,
      traffic_multiplier: 1.0,
      priority: 10,
      is_active: true,
    },
  });

  const pickNextFreePort = (iranId: string) => {
    const used = new Set(routes.filter((r) => r.iran_node_id === iranId).map((r) => r.listen_port));
    const free = SUGGESTED_PORTS.find((p) => !used.has(p));
    return free ?? 20000 + used.size;
  };

  const openCreateRouteModal = () => {
    const defaultIran = iranNodes[0];
    const defaultForeign = foreignNodes[0];
    setEditingRoute(null);
    routeForm.reset({
      name: buildRouteDisplayName(defaultIran?.region, defaultForeign?.region),
      iran_node_id: defaultIran?.id || "",
      foreign_node_id: defaultForeign?.id || "",
      listen_port: pickNextFreePort(defaultIran?.id || ""),
      traffic_multiplier: 1.0,
      priority: routes.length * 10,
      is_active: true,
    });
    setOpenRouteModal(true);
  };

  const openEditRouteModal = (rt: NodeRouteItem) => {
    setEditingRoute(rt);
    routeForm.reset({
      name: rt.name,
      iran_node_id: rt.iran_node_id,
      foreign_node_id: rt.foreign_node_id,
      listen_port: rt.listen_port,
      link_id: rt.link_id || "",
      traffic_multiplier: rt.traffic_multiplier,
      priority: rt.priority,
      is_active: rt.is_active,
    });
    setOpenRouteModal(true);
  };

  const saveRouteMut = useMutation({
    mutationFn: async (form: RouteFormValues) => {
      const payload = {
        ...form,
        link_id: form.link_id ? form.link_id : null,
        ...(editingRoute && { clear_link_id: !form.link_id }),
      };
      if (editingRoute) {
        return (await api.put(`/routes/${editingRoute.id}`, payload)).data;
      }
      return (await api.post("/routes", payload)).data;
    },
    onSuccess: (res) => {
      qc.invalidateQueries({ queryKey: ["routes"] });
      qc.invalidateQueries({ queryKey: ["nodes"] });
      setOpenRouteModal(false);
      setEditingRoute(null);
      toast(
        res.synced ? "مسیر ذخیره و سرور ایران سینک شد" : "مسیر ذخیره شد (سینک نیاز به بررسی دارد)",
        res.synced ? "success" : "info"
      );
    },
    onError: (err: any) => {
      toast(err.response?.data?.error || "خطا در ثبت مسیر (احتمالاً پورت تکراری است)", "error");
    },
  });

  const toggleRouteMut = useMutation({
    mutationFn: async (rt: NodeRouteItem) => {
      return (
        await api.put(`/routes/${rt.id}`, {
          name: rt.name,
          iran_node_id: rt.iran_node_id,
          foreign_node_id: rt.foreign_node_id,
          listen_port: rt.listen_port,
          traffic_multiplier: rt.traffic_multiplier,
          priority: rt.priority,
          is_active: !rt.is_active,
        })
      ).data;
    },
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["routes"] });
      setConfirmRouteAction(null);
      toast("وضعیت مسیر به‌روزرسانی شد", "success");
    },
    onError: (err: any) => {
      toast(err.response?.data?.error || "خطا در تغییر وضعیت مسیر", "error");
    },
  });

  const deleteRouteMut = useMutation({
    mutationFn: async (id: string) => (await api.delete(`/routes/${id}`)).data,
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["routes"] });
      setConfirmRouteAction(null);
      toast("مسیر حذف و سرور ایران سینک شد", "success");
    },
    onError: (err: any) => {
      toast(err.response?.data?.error || "خطا در حذف مسیر", "error");
    },
  });

  const actionMut = useMutation({
    mutationFn: async ({ id, action, body }: { id: string; action: string; body?: any }) => {
      setBusyActionKey(`${id}:${action}`);
      if (action === "delete") return api.delete(`/nodes/${id}`);
      return api.post(`/nodes/${id}/${action}`, body || {});
    },
    onSuccess: (_, vars) => {
      qc.invalidateQueries({ queryKey: ["nodes"] });
      qc.invalidateQueries({ queryKey: ["routes"] });
      setConfirmNodeAction(null);
      const labels: Record<string, string> = {
        check: "سلامت سرور بررسی شد",
        sync: "کانفیگ با موفقیت سینک شد",
        restart: "Xray ری‌استارت شد",
        kill: "وضعیت Kill Switch تغییر کرد",
        delete: "سرور حذف شد",
      };
      toast(labels[vars.action] || "عملیات انجام شد", "success");
    },
    onError: (err: any) => {
      toast(err.response?.data?.error || "خطا در ارتباط با Node Agent", "error");
    },
    onSettled: () => {
      setBusyActionKey("");
    },
  });

  const buildSetupSnippet = (node: NodeItem) => {
    const roleLabel = node.role === "iran_edge" ? "Iran Edge Relay" : "Foreign Exit";
    return [
      `# ${roleLabel}: ${node.name} (${node.public_ip})`,
      `# 1. آماده‌سازی اوبونتو 24 (Docker + BBR + MTU 1380):`,
      `bash /opt/atlasvpn/deploy/scripts/setup-ubuntu24.sh`,
      ``,
      `# 2. مقادیر فایل .env روی نود:`,
      `AGENT_PORT=${node.agent_port}`,
      `AGENT_TOKEN=${node.agent_token || "<AGENT_TOKEN>"}`,
      ``,
      `# 3. اجرای کانتینر Agent (پس از کپی گواهی‌های ca.crt / node.crt / node.key در ./certs):`,
      `docker compose up -d`,
    ].join("\n");
  };

  return (
    <div className="space-y-8">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h2 className="text-xl font-bold text-white">سرورها و مسیرهای تانل</h2>
          <p className="text-xs text-zinc-500 mt-1">
            مدیریت نودهای ایران و خارج و اتصال همزمان چند خروجی به یک سرور ایران
          </p>
        </div>
        <div className="flex flex-wrap gap-2">
          <Button variant="outline" size="sm" onClick={checkAllNodes} disabled={checkingAll || nodes.length === 0}>
            <Activity className={`h-3.5 w-3.5 ${checkingAll ? "animate-pulse text-sky-400" : ""}`} />
            تست همه
          </Button>
          <Button
            variant="outline"
            size="sm"
            onClick={openCreateRouteModal}
            disabled={iranNodes.length === 0 || foreignNodes.length === 0}
          >
            <Network className="h-3.5 w-3.5" />
            مسیر جدید
          </Button>
          <Button size="sm" onClick={openCreateNodeModal}>
            <Plus className="h-3.5 w-3.5" />
            افزودن سرور
          </Button>
        </div>
      </div>

      {/* Nodes Grid */}
      {isLoading ? (
        <PageLoader label="در حال دریافت لیست سرورها..." />
      ) : nodes.length === 0 ? (
        <Card>
          <CardContent className="py-12 text-center text-sm text-zinc-400">
            هنوز سروری ثبت نشده است. با دکمه «افزودن سرور» اولین سرور را اضافه کنید.
          </CardContent>
        </Card>
      ) : (
        <div className="grid gap-4 lg:grid-cols-2">
          {nodes.map((node) => {
            const metricBarColor = (val: number) =>
              val > 85 ? "bg-red-400" : val > 70 ? "bg-amber-400" : "bg-sky-400";
            return (
            <Card
              key={node.id}
              className={node.is_killed ? "border-red-500/35 bg-red-950/[0.08]" : "hover:border-white/[0.13]"}
            >
              <CardHeader className="flex flex-row items-start justify-between gap-3 pb-3">
                <div className="space-y-1 min-w-0">
                  <div className="flex items-center gap-2.5">
                    <span className="text-base leading-none">{regionToFlag(node.region)}</span>
                    <CardTitle className="text-base truncate">{node.name}</CardTitle>
                    {nodeStatusDot(node.status)}
                  </div>
                  <p className="text-xs text-zinc-500 flex flex-wrap items-center gap-x-2 gap-y-0.5">
                    <span>{node.role === "iran_edge" ? "ایران (Edge)" : "خارج (Exit)"}</span>
                    <span>•</span>
                    <span className="font-mono tabular" dir="ltr">
                      {node.public_ip}:{node.xray_port}
                    </span>
                    {node.traffic_multiplier !== 1 && (
                      <>
                        <span>•</span>
                        <span className="text-amber-400 font-mono tabular" dir="ltr">
                          {node.traffic_multiplier}x
                        </span>
                      </>
                    )}
                    {!node.is_active && <span className="text-amber-400">• غیرفعال</span>}
                  </p>
                  {node.upstream_node_name && (
                    <p className="text-[11px] text-sky-400/90">خروجی پیش‌فرض: {node.upstream_node_name}</p>
                  )}
                </div>

                <Button
                  size="icon"
                  variant="ghost"
                  title="دستور نصب Agent"
                  onClick={() => setSetupNode(node)}
                >
                  <Terminal className="h-4 w-4" />
                </Button>
              </CardHeader>

              <CardContent className="space-y-4">
                <div className="grid grid-cols-5 gap-2 rounded-xl bg-white/[0.025] p-3 text-center text-xs">
                  <div>
                    <div className="text-[11px] text-zinc-500">پینگ</div>
                    <div className="font-mono font-semibold mt-0.5 tabular text-zinc-100" dir="ltr">
                      {node.last_latency_ms} ms
                    </div>
                  </div>
                  <div>
                    <div className="text-[11px] text-zinc-500">مصرف کل</div>
                    <div className="font-mono font-semibold mt-0.5 tabular text-sky-400" dir="ltr">
                      {formatBytes(node.total_traffic_bytes)}
                    </div>
                  </div>
                  <div>
                    <div className="text-[11px] text-zinc-500">CPU</div>
                    <div className="font-mono font-semibold mt-0.5 tabular text-zinc-100" dir="ltr">
                      {node.cpu_percent.toFixed(0)}%
                    </div>
                    <div className="mx-auto mt-1.5 h-1 w-10 rounded-full bg-white/[0.07] overflow-hidden">
                      <div
                        className={`h-full rounded-full transition-all duration-500 ${metricBarColor(node.cpu_percent)}`}
                        style={{ width: `${Math.min(100, Math.max(0, node.cpu_percent))}%` }}
                      />
                    </div>
                  </div>
                  <div>
                    <div className="text-[11px] text-zinc-500">RAM</div>
                    <div className="font-mono font-semibold mt-0.5 tabular text-zinc-100" dir="ltr">
                      {node.ram_percent.toFixed(0)}%
                    </div>
                    <div className="mx-auto mt-1.5 h-1 w-10 rounded-full bg-white/[0.07] overflow-hidden">
                      <div
                        className={`h-full rounded-full transition-all duration-500 ${metricBarColor(node.ram_percent)}`}
                        style={{ width: `${Math.min(100, Math.max(0, node.ram_percent))}%` }}
                      />
                    </div>
                  </div>
                  <div>
                    <div className="text-[11px] text-zinc-500">دیسک</div>
                    <div
                      className={`font-mono font-semibold mt-0.5 tabular ${
                        node.disk_percent > 85 ? "text-amber-400" : "text-zinc-100"
                      }`}
                      dir="ltr"
                    >
                      {node.disk_percent.toFixed(0)}%
                    </div>
                    <div className="mx-auto mt-1.5 h-1 w-10 rounded-full bg-white/[0.07] overflow-hidden">
                      <div
                        className={`h-full rounded-full transition-all duration-500 ${metricBarColor(node.disk_percent)}`}
                        style={{ width: `${Math.min(100, Math.max(0, node.disk_percent))}%` }}
                      />
                    </div>
                  </div>
                </div>

                {node.agent_token && (
                  <div className="rounded-xl bg-zinc-950/60 px-3 py-2 text-[11px] text-zinc-500 flex items-center justify-between gap-2">
                    <span className="shrink-0">Token</span>
                    <code className="truncate font-mono text-zinc-400" dir="ltr">
                      {node.agent_token}
                    </code>
                    <button
                      onClick={() =>
                        handleCopy(node.agent_token!, `tok-${node.id}`, "توکن Agent کپی شد")
                      }
                      className="shrink-0 rounded-md p-1 text-zinc-400 hover:bg-white/[0.08] hover:text-white transition-colors cursor-pointer"
                      title="کپی توکن"
                    >
                      {copiedId === `tok-${node.id}` ? (
                        <Check className="h-3.5 w-3.5 text-emerald-400" />
                      ) : (
                        <Copy className="h-3.5 w-3.5" />
                      )}
                    </button>
                  </div>
                )}

                <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
                  <Button size="sm" variant="outline" onClick={() => openEditNodeModal(node)}>
                    <Pencil className="h-3.5 w-3.5" />
                    ویرایش
                  </Button>
                  <Button
                    size="sm"
                    variant="outline"
                    disabled={busyActionKey === `${node.id}:check`}
                    onClick={() => actionMut.mutate({ id: node.id, action: "check" })}
                  >
                    <Activity className={`h-3.5 w-3.5 ${busyActionKey === `${node.id}:check` ? "animate-pulse text-sky-400" : ""}`} />
                    سلامت
                  </Button>
                  <Button
                    size="sm"
                    variant="outline"
                    disabled={busyActionKey === `${node.id}:sync`}
                    onClick={() => actionMut.mutate({ id: node.id, action: "sync" })}
                  >
                    <UploadCloud className={`h-3.5 w-3.5 ${busyActionKey === `${node.id}:sync` ? "animate-pulse text-sky-400" : ""}`} />
                    سینک
                  </Button>
                  <Button
                    size="sm"
                    variant="ghost"
                    title="ری‌استارت Xray"
                    disabled={busyActionKey === `${node.id}:restart`}
                    onClick={() => setConfirmNodeAction({ node, type: "restart" })}
                  >
                    <RotateCcw className={`h-3.5 w-3.5 ${busyActionKey === `${node.id}:restart` ? "animate-spin text-sky-400" : ""}`} />
                  </Button>
                  <Button
                    size="sm"
                    variant={node.is_killed ? "default" : "destructive"}
                    disabled={busyActionKey === `${node.id}:kill`}
                    onClick={() => setConfirmNodeAction({ node, type: "kill" })}
                  >
                    <Power className="h-3.5 w-3.5" />
                    {node.is_killed ? "روشن کردن" : "توقف"}
                  </Button>
                  <Button
                    size="icon"
                    variant="ghost"
                    className="text-zinc-500 hover:text-red-400 mr-auto"
                    title="حذف سرور"
                    onClick={() => setConfirmNodeAction({ node, type: "delete" })}
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </Button>
                </div>
              </CardContent>
            </Card>
            );
          })}
        </div>
      )}

      {/* Multi-Route Section */}
      <Card>
        <CardHeader className="flex flex-row flex-wrap items-center justify-between gap-3">
          <div>
            <CardTitle className="flex items-center gap-2 text-base">
              <Network className="h-4 w-4 text-sky-400" />
              مسیرهای تانل (۱ سرور ایران ➔ چند سرور خارج)
            </CardTitle>
            <p className="text-xs text-zinc-500 mt-1">
              هر مسیر فعال به‌صورت خودکار یک لوکیشن جدا در اشتراک کاربران می‌سازد.
            </p>
          </div>
          <Button
            size="sm"
            variant="outline"
            onClick={openCreateRouteModal}
            disabled={iranNodes.length === 0 || foreignNodes.length === 0}
          >
            <Plus className="h-3.5 w-3.5" />
            افزودن مسیر
          </Button>
        </CardHeader>
        <CardContent>
          {routes.length === 0 ? (
            <div className="py-8 text-center text-xs text-zinc-500">
              هنوز مسیری ثبت نشده است.
            </div>
          ) : (
            <div className="divide-y divide-white/[0.05]">
              {routes.map((rt) => (
                <div
                  key={rt.id}
                  className="flex flex-wrap items-center justify-between gap-3 py-3.5 first:pt-1 last:pb-1"
                >
                  <div className="space-y-1">
                    <div className="flex flex-wrap items-center gap-2.5">
                      <span className="font-semibold text-sm text-zinc-100">{rt.name}</span>
                      <StatusDot
                        tone={rt.is_active && rt.foreign_status === "online" ? "online" : rt.is_active ? "warning" : "neutral"}
                        label={!rt.is_active ? "غیرفعال" : rt.foreign_status === "online" ? "فعال" : "خارج آفلاین"}
                      />
                      {rt.last_latency_ms > 0 && (
                        <span
                          className={`text-[11px] font-mono tabular ${
                            rt.last_latency_ms < 150
                              ? "text-emerald-400"
                              : rt.last_latency_ms < 300
                                ? "text-amber-400"
                                : "text-red-400"
                          }`}
                          dir="ltr"
                        >
                          {rt.last_latency_ms} ms
                        </span>
                      )}
                      {rt.traffic_multiplier !== 1 && (
                        <span className="text-[11px] font-mono text-amber-400" dir="ltr">
                          {rt.traffic_multiplier}x
                        </span>
                      )}
                    </div>
                    <div className="flex flex-wrap items-center gap-2 text-xs text-zinc-500 font-mono tabular" dir="ltr">
                      <span className="text-zinc-300">
                        {rt.iran_node_name} :{rt.listen_port}
                      </span>
                      <ArrowLeft className="h-3 w-3 rotate-180 text-zinc-600" />
                      <span className="text-sky-400">
                        {regionToFlag(rt.foreign_region)} {rt.foreign_node_name}
                      </span>
                    </div>
                  </div>

                  <div className="flex items-center gap-1.5">
                    <Button
                      size="sm"
                      variant="ghost"
                      onClick={() => {
                        if (rt.is_active) {
                          setConfirmRouteAction({ route: rt, type: "disable" });
                        } else {
                          toggleRouteMut.mutate(rt);
                        }
                      }}
                    >
                      {rt.is_active ? "غیرفعال" : "فعال"}
                    </Button>
                    <Button size="sm" variant="ghost" onClick={() => openEditRouteModal(rt)}>
                      <Pencil className="h-3.5 w-3.5" />
                    </Button>
                    <Button
                      size="icon"
                      variant="ghost"
                      className="text-zinc-500 hover:text-red-400"
                      onClick={() => setConfirmRouteAction({ route: rt, type: "delete" })}
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </Button>
                  </div>
                </div>
              ))}
            </div>
          )}
        </CardContent>
      </Card>

      {/* Setup Command Modal */}
      <Modal
        open={!!setupNode}
        onClose={() => setSetupNode(null)}
        title={`دستور راه‌اندازی: ${setupNode?.name || ""}`}
      >
        {setupNode && (
          <div className="space-y-4">
            <p className="text-xs text-zinc-400 leading-relaxed">
              این مقادیر و دستورات آماده برای نصب سریع Node Agent روی سرور{" "}
              <span className="font-mono text-zinc-200" dir="ltr">
                {setupNode.public_ip}
              </span>{" "}
              هستند:
            </p>
            <pre
              className="rounded-xl border border-white/10 bg-zinc-950 p-4 text-[11px] font-mono text-zinc-300 overflow-x-auto leading-relaxed"
              dir="ltr"
            >
              {buildSetupSnippet(setupNode)}
            </pre>
            <div className="flex justify-end gap-2">
              <Button variant="outline" onClick={() => setSetupNode(null)}>
                بستن
              </Button>
              <Button
                onClick={() =>
                  handleCopy(buildSetupSnippet(setupNode), `setup-${setupNode.id}`, "دستور نصب کپی شد")
                }
              >
                {copiedId === `setup-${setupNode.id}` ? (
                  <Check className="h-4 w-4" />
                ) : (
                  <Copy className="h-4 w-4" />
                )}
                کپی دستور نصب
              </Button>
            </div>
          </div>
        )}
      </Modal>

      {/* Add / Edit Node Modal */}
      <Modal
        open={openAdd}
        onClose={() => {
          setOpenAdd(false);
          setEditingNode(null);
        }}
        title={editingNode ? `ویرایش سرور: ${editingNode.name}` : "افزودن سرور جدید"}
      >
        <form onSubmit={handleSubmit((d) => saveNodeMut.mutate(d))} className="space-y-4">
          <div className="grid grid-cols-2 gap-3">
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">نام سرور</label>
              <Input {...register("name")} placeholder="مثلاً Germany-Exit-1" />
              {errors.name && <p className="text-xs text-red-400">{errors.name.message}</p>}
            </div>
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">نقش سرور</label>
              <select
                {...register("role")}
                disabled={!!editingNode}
                className="flex h-10 w-full rounded-xl border border-white/10 bg-zinc-950/75 px-3 text-sm text-zinc-100 disabled:opacity-60"
              >
                <option value="foreign_exit">سرور خارج (Foreign Exit)</option>
                <option value="iran_edge">سرور ایران (Iran Edge Relay)</option>
              </select>
            </div>
          </div>

          <div className="grid grid-cols-2 gap-3">
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">IP عمومی</label>
              <Input {...register("public_ip")} placeholder="1.2.3.4" dir="ltr" />
              {errors.public_ip && <p className="text-xs text-red-400">{errors.public_ip.message}</p>}
            </div>
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">کد کشور (۲ حرفی)</label>
              <Input {...register("region")} placeholder="DE / FR / NL / IR" dir="ltr" />
            </div>
          </div>

          <div className="space-y-1">
            <label className="text-xs text-zinc-400">دامنه (اختیاری)</label>
            <Input {...register("domain")} placeholder="خالی = استفاده از IP" dir="ltr" />
          </div>

          {(editingNode ? editingNode.role === "iran_edge" : selectedRole === "iran_edge") && (
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">سرور خروجی پیش‌فرض</label>
              <select
                {...register("upstream_node_id")}
                className="flex h-10 w-full rounded-xl border border-white/10 bg-zinc-950/75 px-3 text-sm text-zinc-100"
              >
                <option value="">-- انتخاب سرور خارج --</option>
                {foreignNodes.map((fn) => (
                  <option key={fn.id} value={fn.id}>
                    {regionToFlag(fn.region)} {fn.name} ({fn.public_ip})
                  </option>
                ))}
              </select>
            </div>
          )}

          <div className="grid grid-cols-3 gap-3">
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">پورت Xray</label>
              <Input type="number" {...register("xray_port")} dir="ltr" />
            </div>
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">پورت Agent</label>
              <Input type="number" {...register("agent_port")} dir="ltr" />
            </div>
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">ضریب حجم</label>
              <Input type="number" step="0.1" {...register("traffic_multiplier")} dir="ltr" />
            </div>
          </div>

          <div className="grid grid-cols-2 gap-3">
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">Reality SNI</label>
              <Input {...register("sni")} dir="ltr" />
            </div>
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">Agent Token</label>
              <Input {...register("agent_token")} placeholder="خالی = خودکار" dir="ltr" />
            </div>
          </div>

          {editingNode && (
            <div className="flex items-center justify-between rounded-xl border border-white/[0.06] bg-white/[0.02] px-3.5 py-2.5">
              <span className="text-xs font-medium text-zinc-200">سرور فعال باشد</span>
              <Switch
                checked={!!watch("is_active")}
                onCheckedChange={(v) => setValue("is_active", v)}
              />
            </div>
          )}

          <div className="flex justify-end gap-2 pt-2">
            <Button
              type="button"
              variant="outline"
              onClick={() => {
                setOpenAdd(false);
                setEditingNode(null);
              }}
            >
              انصراف
            </Button>
            <Button type="submit" disabled={isSubmitting || saveNodeMut.isPending}>
              {editingNode ? <Save className="h-4 w-4" /> : <RefreshCw className="h-4 w-4" />}
              {editingNode ? "ذخیره و سینک" : "ثبت سرور"}
            </Button>
          </div>
        </form>
      </Modal>

      {/* Add / Edit Route Modal */}
      <Modal
        open={openRouteModal}
        onClose={() => {
          setOpenRouteModal(false);
          setEditingRoute(null);
        }}
        title={editingRoute ? `ویرایش مسیر: ${editingRoute.name}` : "افزودن مسیر تانل جدید"}
      >
        <form onSubmit={routeForm.handleSubmit((d) => saveRouteMut.mutate(d))} className="space-y-4">
          <div className="space-y-1">
            <label className="text-xs text-zinc-400">نام نمایشی در اپلیکیشن کاربر</label>
            <Input {...routeForm.register("name")} placeholder="🌊 Atlas - IR -> 🇩🇪" />
            {routeForm.formState.errors.name && (
              <p className="text-xs text-red-400">{routeForm.formState.errors.name.message}</p>
            )}
          </div>

          <div className="grid grid-cols-2 gap-3">
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">سرور ایران</label>
              <select
                {...routeForm.register("iran_node_id", {
                  onChange: (e) => {
                    if (!editingRoute) {
                      const ir = iranNodes.find((n) => n.id === e.target.value);
                      const fg = foreignNodes.find((n) => n.id === routeForm.getValues("foreign_node_id"));
                      routeForm.setValue("name", buildRouteDisplayName(ir?.region, fg?.region));
                      routeForm.setValue("listen_port", pickNextFreePort(e.target.value));
                    }
                  },
                })}
                className="flex h-10 w-full rounded-xl border border-white/10 bg-zinc-950/75 px-3 text-sm text-zinc-100"
              >
                {iranNodes.map((n) => (
                  <option key={n.id} value={n.id}>
                    {regionToFlag(n.region)} {n.name}
                  </option>
                ))}
              </select>
            </div>
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">سرور خارج</label>
              <select
                {...routeForm.register("foreign_node_id", {
                  onChange: (e) => {
                    if (!editingRoute) {
                      const ir = iranNodes.find((n) => n.id === routeForm.getValues("iran_node_id"));
                      const fg = foreignNodes.find((n) => n.id === e.target.value);
                      routeForm.setValue("name", buildRouteDisplayName(ir?.region, fg?.region));
                    }
                  },
                })}
                className="flex h-10 w-full rounded-xl border border-white/10 bg-zinc-950/75 px-3 text-sm text-zinc-100"
              >
                {foreignNodes.map((n) => (
                  <option key={n.id} value={n.id}>
                    {regionToFlag(n.region)} {n.name}
                  </option>
                ))}
              </select>
            </div>
          </div>

          <div className="grid grid-cols-3 gap-3">
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">پورت روی ایران</label>
              <Input type="number" {...routeForm.register("listen_port")} dir="ltr" />
            </div>
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">ضریب حجم</label>
              <Input type="number" step="0.1" {...routeForm.register("traffic_multiplier")} dir="ltr" />
            </div>
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">اولویت</label>
              <Input type="number" {...routeForm.register("priority")} dir="ltr" />
            </div>
          </div>

          <div className="space-y-1.5">
            <div className="flex items-center justify-between">
              <label className="text-xs text-zinc-400">سیاست اتصال لینک (Direct / Reverse / Automatic یا پل مستقیم)</label>
              <button
                type="button"
                onClick={() => {
                  setEditingTunnelLink(null);
                  setOpenTunnelModal(true);
                }}
                className="text-[11px] text-sky-400 hover:text-sky-300 cursor-pointer"
              >
                + ساخت لینک تانل جدید
              </button>
            </div>
            <select
              {...routeForm.register("link_id")}
              className="flex h-10 w-full rounded-xl border border-white/10 bg-zinc-950/75 px-3 text-xs text-zinc-100"
            >
              <option value="">پل مستقیم کلاسیک (Direct Trojan/TLS 1.3 :2087)</option>
              {tunnelLinks
                .filter(
                  (lk) =>
                    lk.edge_node_id === routeForm.watch("iran_node_id") &&
                    lk.exit_node_id === routeForm.watch("foreign_node_id")
                )
                .map((lk) => (
                  <option key={lk.id} value={lk.id}>
                    {lk.name} — {lk.mode.toUpperCase()} ({lk.carrier_count} carriers • :{lk.loopback_port})
                  </option>
                ))}
            </select>
          </div>

          <div className="flex items-center justify-between rounded-xl border border-white/[0.06] bg-white/[0.02] px-3.5 py-2.5">
            <span className="text-xs font-medium text-zinc-200">مسیر فعال باشد</span>
            <Switch
              checked={!!routeForm.watch("is_active")}
              onCheckedChange={(v) => routeForm.setValue("is_active", v)}
            />
          </div>

          <div className="flex justify-end gap-2 pt-2">
            <Button
              type="button"
              variant="outline"
              onClick={() => {
                setOpenRouteModal(false);
                setEditingRoute(null);
              }}
            >
              انصراف
            </Button>
            <Button type="submit" disabled={routeForm.formState.isSubmitting || saveRouteMut.isPending}>
              <Save className="h-4 w-4" />
              {editingRoute ? "ذخیره و سینک" : "ساخت مسیر"}
            </Button>
          </div>
        </form>
      </Modal>

      {/* Shared Tunnel Link Form Modal (Direct / Reverse / Automatic / Kernel) */}
      <TunnelLinkFormModal
        open={openTunnelModal}
        onClose={() => setOpenTunnelModal(false)}
        nodes={nodes}
        flags={tunnelData?.flags}
        initialLink={editingTunnelLink}
        defaultEdgeId={routeForm.watch("iran_node_id") || iranNodes[0]?.id}
        defaultExitId={routeForm.watch("foreign_node_id") || foreignNodes[0]?.id}
      />

      {/* Node Action Confirm Modal */}
      <ConfirmModal
        open={!!confirmNodeAction}
        onClose={() => setConfirmNodeAction(null)}
        onConfirm={() => {
          if (!confirmNodeAction) return;
          const { node, type } = confirmNodeAction;
          if (type === "delete") {
            actionMut.mutate({ id: node.id, action: "delete" });
          } else if (type === "restart") {
            actionMut.mutate({ id: node.id, action: "restart" });
          } else {
            actionMut.mutate({ id: node.id, action: "kill", body: { kill: !node.is_killed } });
          }
        }}
        title={
          confirmNodeAction?.type === "delete"
            ? "حذف سرور"
            : confirmNodeAction?.type === "restart"
              ? "ری‌استارت هسته Xray"
              : confirmNodeAction?.node.is_killed
                ? "روشن کردن مجدد سرور"
                : "توقف اضطراری سرور"
        }
        description={
          confirmNodeAction?.type === "delete"
            ? "با حذف این سرور، تمام مسیرهای وابسته و تنظیمات آن از پنل پاک می‌شود. این عملیات قابل بازگشت نیست."
            : confirmNodeAction?.type === "restart"
              ? "هسته Xray روی این سرور ری‌استارت می‌شود و اتصال کاربران متصل برای چند ثانیه قطع خواهد شد."
              : confirmNodeAction?.node.is_killed
                ? "حالت توقف اضطراری این سرور برداشته شده و سرویس Xray دوباره فعال می‌شود."
                : "سرویس Xray روی این سرور بلافاصله متوقف و قفل می‌شود و تمام کاربران متصل قطع خواهند شد."
        }
        highlight={
          confirmNodeAction
            ? `${confirmNodeAction.node.name} (${confirmNodeAction.node.public_ip})`
            : undefined
        }
        confirmLabel={
          confirmNodeAction?.type === "delete"
            ? "حذف سرور"
            : confirmNodeAction?.type === "restart"
              ? "ری‌استارت Xray"
              : confirmNodeAction?.node.is_killed
                ? "روشن کردن سرور"
                : "توقف سرور"
        }
        tone={
          confirmNodeAction?.type === "delete"
            ? "danger"
            : confirmNodeAction?.type === "restart"
              ? "warning"
              : confirmNodeAction?.node.is_killed
                ? "success"
                : "danger"
        }
        loading={actionMut.isPending}
      />

      {/* Route Action Confirm Modal */}
      <ConfirmModal
        open={!!confirmRouteAction}
        onClose={() => setConfirmRouteAction(null)}
        onConfirm={() => {
          if (!confirmRouteAction) return;
          if (confirmRouteAction.type === "delete") {
            deleteRouteMut.mutate(confirmRouteAction.route.id);
          } else {
            toggleRouteMut.mutate(confirmRouteAction.route);
          }
        }}
        title={confirmRouteAction?.type === "delete" ? "حذف مسیر تانل" : "غیرفعال کردن مسیر"}
        description={
          confirmRouteAction?.type === "delete"
            ? "این مسیر از سرور ایران حذف و کانفیگ سینک می‌شود. کاربران دیگر به این لوکیشن دسترسی نخواهند داشت."
            : "با غیرفعال کردن این مسیر، لوکیشن مربوطه از اشتراک کاربران مخفی و اتصال روی آن قطع می‌شود."
        }
        highlight={confirmRouteAction?.route.name}
        confirmLabel={confirmRouteAction?.type === "delete" ? "حذف مسیر" : "غیرفعال کردن"}
        tone={confirmRouteAction?.type === "delete" ? "danger" : "warning"}
        loading={deleteRouteMut.isPending || toggleRouteMut.isPending}
      />
    </div>
  );
}
