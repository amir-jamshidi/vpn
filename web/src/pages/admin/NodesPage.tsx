import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useForm } from "react-hook-form";
import { zodResolver } from "@hookform/resolvers/zod";
import { z } from "zod";
import {
  Activity,
  ArrowLeft,
  Network,
  Pencil,
  Plus,
  Power,
  RefreshCw,
  RotateCcw,
  Save,
  Server,
  Trash2,
  UploadCloud,
} from "lucide-react";
import { api } from "@/api/client";
import type { NodeItem, NodeRouteItem } from "@/types";
import { Button } from "@/components/ui/button";
import { Badge, Card, CardContent, CardHeader, CardTitle, Input, Modal } from "@/components/ui/primitives";

const nodeFormSchema = z.object({
  name: z.string().min(2, "نام سرور الزامی است"),
  role: z.enum(["iran_edge", "foreign_exit"]),
  region: z.string().min(2, "کد منطقه (مثلاً IR یا FR)"),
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
  traffic_multiplier: z.coerce.number().min(0.1).max(10),
  priority: z.coerce.number().int().min(0).max(999),
  is_active: z.boolean(),
});

type RouteFormValues = z.infer<typeof routeFormSchema>;

const SUGGESTED_PORTS = [443, 2053, 2083, 5443, 8444, 8445, 9443, 10443, 20443, 25443];

export function NodesPage() {
  const qc = useQueryClient();
  const [openAdd, setOpenAdd] = useState(false);
  const [editingNode, setEditingNode] = useState<NodeItem | null>(null);
  const [openRouteModal, setOpenRouteModal] = useState(false);
  const [editingRoute, setEditingRoute] = useState<NodeRouteItem | null>(null);
  const [msg, setMsg] = useState<string>("");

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

  const iranNodes = nodes.filter((n) => n.role === "iran_edge");
  const foreignNodes = nodes.filter((n) => n.role === "foreign_exit");

  // --- Node Create / Edit Form ---
  const {
    register,
    handleSubmit,
    watch,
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
      setEditingNode(null);
      reset();
      if (editingNode) {
        setMsg(
          res.synced
            ? "تغییرات سرور ذخیره شد و کانفیگ Xray به‌صورت خودکار سینک شد."
            : "تغییرات سرور ذخیره شد (برای اعمال روی نود، سینک کانفیگ را بزنید)."
        );
      } else {
        setMsg("سرور جدید با کلیدهای Reality اختصاصی ساخته شد.");
      }
    },
    onError: (err: any) => {
      setMsg(err.response?.data?.error || "خطا در ذخیره سرور");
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
    const defaultIran = iranNodes[0]?.id || "";
    const defaultForeign = foreignNodes[0];
    setEditingRoute(null);
    routeForm.reset({
      name: defaultForeign ? `🇮🇷➔🌍 ${defaultForeign.name}` : "",
      iran_node_id: defaultIran,
      foreign_node_id: defaultForeign?.id || "",
      listen_port: pickNextFreePort(defaultIran),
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
      traffic_multiplier: rt.traffic_multiplier,
      priority: rt.priority,
      is_active: rt.is_active,
    });
    setOpenRouteModal(true);
  };

  const saveRouteMut = useMutation({
    mutationFn: async (form: RouteFormValues) => {
      if (editingRoute) {
        return (await api.put(`/routes/${editingRoute.id}`, form)).data;
      }
      return (await api.post("/routes", form)).data;
    },
    onSuccess: (res) => {
      qc.invalidateQueries({ queryKey: ["routes"] });
      qc.invalidateQueries({ queryKey: ["nodes"] });
      setOpenRouteModal(false);
      setEditingRoute(null);
      setMsg(
        res.synced
          ? "مسیر تانل ذخیره شد و سرور ایران به‌صورت خودکار سینک شد."
          : `مسیر ذخیره شد اما سینک سرور ایران هشدار داد: ${res.sync_warning || "بررسی کنید"}`
      );
    },
    onError: (err: any) => {
      setMsg(err.response?.data?.error || "خطا در ثبت مسیر تانل (احتمالاً پورت روی سرور ایران تکراری است)");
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
      setMsg("وضعیت مسیر به‌روزرسانی و روی سرور ایران سینک شد.");
    },
    onError: (err: any) => {
      setMsg(err.response?.data?.error || "خطا در تغییر وضعیت مسیر");
    },
  });

  const deleteRouteMut = useMutation({
    mutationFn: async (id: string) => (await api.delete(`/routes/${id}`)).data,
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["routes"] });
      setMsg("مسیر حذف شد و سرور ایران سینک شد.");
    },
    onError: (err: any) => {
      setMsg(err.response?.data?.error || "خطا در حذف مسیر");
    },
  });

  const actionMut = useMutation({
    mutationFn: async ({ id, action, body }: { id: string; action: string; body?: any }) => {
      if (action === "delete") return api.delete(`/nodes/${id}`);
      return api.post(`/nodes/${id}/${action}`, body || {});
    },
    onSuccess: (_, vars) => {
      qc.invalidateQueries({ queryKey: ["nodes"] });
      qc.invalidateQueries({ queryKey: ["routes"] });
      setMsg(`عملیات ${vars.action} با موفقیت انجام شد.`);
    },
    onError: (err: any) => {
      setMsg(err.response?.data?.error || "خطا در ارتباط با Node Agent");
    },
  });

  const statusBadge = (status?: NodeItem["status"]) => {
    switch (status) {
      case "online":
        return <Badge variant="success">آنلاین</Badge>;
      case "degraded":
        return <Badge variant="warning">ناپایدار</Badge>;
      case "killed":
        return <Badge variant="danger">Kill Switch</Badge>;
      default:
        return <Badge variant="danger">آفلاین</Badge>;
    }
  };

  return (
    <div className="space-y-8">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h2 className="text-2xl font-bold">مدیریت سرورها و مسیرهای تانل</h2>
          <p className="text-sm text-zinc-400 mt-1">
            سرورهای ایران (Edge Relay) می‌توانند همزمان روی پورت‌های مختلف به چندین سرور خارج (Exit) متصل شوند.
          </p>
        </div>
        <div className="flex flex-wrap gap-2">
          <Button variant="outline" onClick={openCreateRouteModal} disabled={iranNodes.length === 0 || foreignNodes.length === 0}>
            <Network className="h-4 w-4" />
            افزودن مسیر جدید
          </Button>
          <Button onClick={openCreateNodeModal}>
            <Plus className="h-4 w-4" />
            افزودن سرور جدید
          </Button>
        </div>
      </div>

      {msg && (
        <div className="rounded-xl border border-zinc-800 bg-zinc-900 px-4 py-3 text-xs text-emerald-400 flex justify-between">
          <span>{msg}</span>
          <button onClick={() => setMsg("")} className="text-zinc-500 hover:text-white cursor-pointer">
            بستن
          </button>
        </div>
      )}

      {/* Nodes Grid */}
      {isLoading ? (
        <div className="py-12 text-center text-zinc-400">در حال دریافت لیست سرورها...</div>
      ) : nodes.length === 0 ? (
        <Card>
          <CardContent className="py-12 text-center text-zinc-400">
            هنوز سروری ثبت نشده است. ابتدا سرور <strong>خارج (Foreign Exit)</strong> و سپس سرور{" "}
            <strong>ایران (Iran Edge)</strong> را اضافه کنید.
          </CardContent>
        </Card>
      ) : (
        <div className="grid gap-4 lg:grid-cols-2">
          {nodes.map((node) => (
            <Card key={node.id} className={node.is_killed ? "border-red-500/40" : ""}>
              <CardHeader className="flex flex-row items-start justify-between pb-3">
                <div className="space-y-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <Server className="h-4 w-4 text-emerald-400" />
                    <CardTitle>{node.name}</CardTitle>
                    <Badge variant={node.role === "iran_edge" ? "secondary" : "default"}>
                      {node.role === "iran_edge" ? "ایران (Edge)" : "خارج (Exit)"}
                    </Badge>
                    {statusBadge(node.status)}
                    {!node.is_active && <Badge variant="warning">غیرفعال</Badge>}
                  </div>
                  <p className="text-xs text-zinc-400 font-mono" dir="ltr">
                    {node.public_ip}:{node.xray_port} • Agent :{node.agent_port} • {node.region}
                  </p>
                  {node.upstream_node_name && (
                    <p className="text-xs text-sky-400">مسیر پیش‌فرض به: {node.upstream_node_name}</p>
                  )}
                </div>
                <Badge variant="warning" className="font-mono" dir="ltr">
                  {node.traffic_multiplier}x
                </Badge>
              </CardHeader>

              <CardContent className="space-y-4">
                <div className="grid grid-cols-4 gap-2 rounded-lg bg-zinc-950/80 p-3 text-center text-xs">
                  <div>
                    <div className="text-zinc-500">پینگ/تونل</div>
                    <div className="font-mono font-semibold mt-0.5" dir="ltr">
                      {node.last_latency_ms} ms
                    </div>
                  </div>
                  <div>
                    <div className="text-zinc-500">CPU</div>
                    <div className="font-mono font-semibold mt-0.5" dir="ltr">
                      {node.cpu_percent.toFixed(1)}%
                    </div>
                  </div>
                  <div>
                    <div className="text-zinc-500">RAM</div>
                    <div className="font-mono font-semibold mt-0.5" dir="ltr">
                      {node.ram_percent.toFixed(1)}%
                    </div>
                  </div>
                  <div>
                    <div className="text-zinc-500">دیسک</div>
                    <div className="font-mono font-semibold mt-0.5" dir="ltr">
                      {node.disk_percent.toFixed(1)}%
                    </div>
                  </div>
                </div>

                {node.agent_token && (
                  <div className="rounded-lg bg-zinc-950/60 px-3 py-2 text-[11px] text-zinc-400 flex items-center justify-between gap-2">
                    <span className="shrink-0">Agent Token:</span>
                    <code className="truncate font-mono text-zinc-300" dir="ltr">
                      {node.agent_token}
                    </code>
                  </div>
                )}

                <div className="flex flex-wrap gap-2">
                  <Button size="sm" variant="outline" onClick={() => openEditNodeModal(node)}>
                    <Pencil className="h-3.5 w-3.5" />
                    ویرایش
                  </Button>
                  <Button
                    size="sm"
                    variant="outline"
                    onClick={() => actionMut.mutate({ id: node.id, action: "check" })}
                  >
                    <Activity className="h-3.5 w-3.5" />
                    تست سلامت
                  </Button>
                  <Button
                    size="sm"
                    variant="outline"
                    onClick={() => actionMut.mutate({ id: node.id, action: "sync" })}
                  >
                    <UploadCloud className="h-3.5 w-3.5" />
                    سینک کانفیگ
                  </Button>
                  <Button
                    size="sm"
                    variant="outline"
                    onClick={() => actionMut.mutate({ id: node.id, action: "restart" })}
                  >
                    <RotateCcw className="h-3.5 w-3.5" />
                    ری‌استارت Xray
                  </Button>
                  <Button
                    size="sm"
                    variant={node.is_killed ? "default" : "destructive"}
                    onClick={() =>
                      actionMut.mutate({ id: node.id, action: "kill", body: { kill: !node.is_killed } })
                    }
                  >
                    <Power className="h-3.5 w-3.5" />
                    {node.is_killed ? "رفع Kill Switch" : "خاموشی اضطراری"}
                  </Button>
                  <Button
                    size="sm"
                    variant="ghost"
                    className="text-red-400 hover:text-red-300 mr-auto"
                    onClick={() => {
                      if (confirm(`سرور ${node.name} حذف شود؟`)) {
                        actionMut.mutate({ id: node.id, action: "delete" });
                      }
                    }}
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </Button>
                </div>
              </CardContent>
            </Card>
          ))}
        </div>
      )}

      {/* Multi-Route Section (1 Iran Edge -> N Foreign Exits) */}
      <Card>
        <CardHeader className="flex flex-row flex-wrap items-center justify-between gap-3">
          <div>
            <CardTitle className="flex items-center gap-2 text-lg">
              <Network className="h-5 w-5 text-sky-400" />
              مسیرهای چندگانه (Multi-Route: ۱ سرور ایران ➔ چند سرور خارج)
            </CardTitle>
            <p className="text-xs text-zinc-400 mt-1">
              هر مسیر فعال به‌صورت خودکار یک لینک جدا در اشتراک <code className="text-zinc-300">v2rayTun</code> کاربر
              می‌سازد و روی پورت اختصاصی سرور ایران گوش می‌دهد.
            </p>
          </div>
          <Button
            size="sm"
            onClick={openCreateRouteModal}
            disabled={iranNodes.length === 0 || foreignNodes.length === 0}
          >
            <Plus className="h-4 w-4" />
            افزودن مسیر جدید
          </Button>
        </CardHeader>
        <CardContent>
          {routes.length === 0 ? (
            <div className="py-8 text-center text-sm text-zinc-400">
              هنوز مسیر اختصاصی ثبت نشده است. با دکمه «افزودن مسیر جدید» می‌توانید یک سرور ایران را همزمان به چندین سرور
              خارج متصل کنید.
            </div>
          ) : (
            <div className="space-y-2.5">
              {routes.map((rt) => (
                <div
                  key={rt.id}
                  className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-zinc-800 bg-zinc-950/70 px-4 py-3"
                >
                  <div className="space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-semibold text-sm text-zinc-100">{rt.name}</span>
                      <Badge variant={rt.is_active ? "success" : "warning"}>
                        {rt.is_active ? "فعال" : "غیرفعال"}
                      </Badge>
                      {statusBadge(rt.foreign_status)}
                      <Badge variant="secondary" className="font-mono" dir="ltr">
                        {rt.traffic_multiplier}x
                      </Badge>
                    </div>
                    <div className="flex flex-wrap items-center gap-2 text-xs text-zinc-400 font-mono" dir="ltr">
                      <span className="text-emerald-400">
                        {rt.iran_node_name} ({rt.iran_public_ip}:{rt.listen_port})
                      </span>
                      <ArrowLeft className="h-3.5 w-3.5 rotate-180 text-zinc-500" />
                      <span className="text-sky-400">
                        {rt.foreign_node_name} ({rt.foreign_region})
                      </span>
                    </div>
                  </div>

                  <div className="flex items-center gap-2">
                    <Button size="sm" variant="outline" onClick={() => toggleRouteMut.mutate(rt)}>
                      {rt.is_active ? "غیرفعال‌سازی" : "فعال‌سازی"}
                    </Button>
                    <Button size="sm" variant="outline" onClick={() => openEditRouteModal(rt)}>
                      <Pencil className="h-3.5 w-3.5" />
                      ویرایش
                    </Button>
                    <Button
                      size="sm"
                      variant="ghost"
                      className="text-red-400 hover:text-red-300"
                      onClick={() => {
                        if (confirm(`مسیر «${rt.name}» حذف شود؟`)) {
                          deleteRouteMut.mutate(rt.id);
                        }
                      }}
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
                className="flex h-10 w-full rounded-lg border border-zinc-700 bg-zinc-950 px-3 text-sm text-zinc-100 disabled:opacity-60"
              >
                <option value="foreign_exit">سرور خارج (Foreign Exit)</option>
                <option value="iran_edge">سرور ایران (Iran Edge Relay)</option>
              </select>
            </div>
          </div>

          <div className="grid grid-cols-2 gap-3">
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">IP عمومی سرور</label>
              <Input {...register("public_ip")} placeholder="1.2.3.4" dir="ltr" />
              {errors.public_ip && <p className="text-xs text-red-400">{errors.public_ip.message}</p>}
            </div>
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">کد منطقه</label>
              <Input {...register("region")} placeholder="IR / FR / DE / NL" dir="ltr" />
            </div>
          </div>

          <div className="space-y-1">
            <label className="text-xs text-zinc-400">دامنه (اختیاری)</label>
            <Input {...register("domain")} placeholder="مثلاً ir1.example.com (خالی = استفاده از IP)" dir="ltr" />
          </div>

          {(editingNode ? editingNode.role === "iran_edge" : selectedRole === "iran_edge") && (
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">سرور خروجی پیش‌فرض (Upstream Foreign Exit)</label>
              <select
                {...register("upstream_node_id")}
                className="flex h-10 w-full rounded-lg border border-zinc-700 bg-zinc-950 px-3 text-sm text-zinc-100"
              >
                <option value="">-- انتخاب سرور خارج --</option>
                {foreignNodes.map((fn) => (
                  <option key={fn.id} value={fn.id}>
                    {fn.name} ({fn.public_ip})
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
              <Input {...register("agent_token")} placeholder="خالی = بدون تغییر / خودکار" dir="ltr" />
            </div>
          </div>

          {editingNode && (
            <label className="flex items-center gap-2 text-xs text-zinc-300 cursor-pointer">
              <input type="checkbox" {...register("is_active")} className="rounded border-zinc-700" />
              سرور فعال باشد (در لیست اشتراک کاربران نمایش داده شود)
            </label>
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
        title={editingRoute ? `ویرایش مسیر: ${editingRoute.name}` : "افزودن مسیر تانل جدید (ایران ➔ خارج)"}
      >
        <form onSubmit={routeForm.handleSubmit((d) => saveRouteMut.mutate(d))} className="space-y-4">
          <div className="space-y-1">
            <label className="text-xs text-zinc-400">نام نمایشی در اپلیکیشن کاربر (v2rayTun)</label>
            <Input {...routeForm.register("name")} placeholder="مثلاً 🇮🇷➔🇩🇪 آلمان ۱" />
            {routeForm.formState.errors.name && (
              <p className="text-xs text-red-400">{routeForm.formState.errors.name.message}</p>
            )}
          </div>

          <div className="grid grid-cols-2 gap-3">
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">سرور ایران (ورودی کاربر)</label>
              <select
                {...routeForm.register("iran_node_id")}
                className="flex h-10 w-full rounded-lg border border-zinc-700 bg-zinc-950 px-3 text-sm text-zinc-100"
              >
                {iranNodes.map((n) => (
                  <option key={n.id} value={n.id}>
                    {n.name} ({n.public_ip})
                  </option>
                ))}
              </select>
            </div>
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">سرور خارج (خروجی اینترنت)</label>
              <select
                {...routeForm.register("foreign_node_id")}
                className="flex h-10 w-full rounded-lg border border-zinc-700 bg-zinc-950 px-3 text-sm text-zinc-100"
              >
                {foreignNodes.map((n) => (
                  <option key={n.id} value={n.id}>
                    {n.name} ({n.region})
                  </option>
                ))}
              </select>
            </div>
          </div>

          <div className="grid grid-cols-3 gap-3">
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">پورت روی سرور ایران</label>
              <Input type="number" {...routeForm.register("listen_port")} dir="ltr" />
            </div>
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">ضریب حجم</label>
              <Input type="number" step="0.1" {...routeForm.register("traffic_multiplier")} dir="ltr" />
            </div>
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">اولویت نمایش</label>
              <Input type="number" {...routeForm.register("priority")} dir="ltr" />
            </div>
          </div>

          <label className="flex items-center gap-2 text-xs text-zinc-300 cursor-pointer">
            <input type="checkbox" {...routeForm.register("is_active")} className="rounded border-zinc-700" />
            مسیر فعال باشد
          </label>

          <p className="rounded-lg bg-zinc-950/80 border border-zinc-800 px-3 py-2 text-[11px] text-zinc-400">
            نکته: هر پورت جدیدی که برای مسیر روی سرور ایران انتخاب می‌کنید (غیر از 443)، مطمئن شوید در فایروال سرور
            ایران باز باشد (مثلاً <code dir="ltr">ufw allow 2053/tcp</code>).
          </p>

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
              {editingRoute ? "ذخیره و سینک" : "ساخت مسیر و سینک"}
            </Button>
          </div>
        </form>
      </Modal>
    </div>
  );
}
