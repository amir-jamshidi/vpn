import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useForm } from "react-hook-form";
import { zodResolver } from "@hookform/resolvers/zod";
import { z } from "zod";
import {
  Activity,
  Plus,
  Power,
  RefreshCw,
  RotateCcw,
  Server,
  Trash2,
  UploadCloud,
} from "lucide-react";
import { api } from "@/api/client";
import type { NodeItem } from "@/types";
import { Button } from "@/components/ui/button";
import { Badge, Card, CardContent, CardHeader, CardTitle, Input, Modal } from "@/components/ui/primitives";

const createNodeSchema = z.object({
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
});

type CreateNodeForm = z.infer<typeof createNodeSchema>;

export function NodesPage() {
  const qc = useQueryClient();
  const [openAdd, setOpenAdd] = useState(false);
  const [msg, setMsg] = useState<string>("");

  const { data: nodes = [], isLoading } = useQuery<NodeItem[]>({
    queryKey: ["nodes"],
    queryFn: async () => (await api.get("/nodes")).data,
    refetchInterval: 15000,
  });

  const foreignNodes = nodes.filter((n) => n.role === "foreign_exit");

  const {
    register,
    handleSubmit,
    watch,
    reset,
    formState: { errors, isSubmitting },
  } = useForm<CreateNodeForm>({
    resolver: zodResolver(createNodeSchema),
    defaultValues: {
      role: "iran_edge",
      region: "IR",
      agent_port: 8443,
      xray_port: 443,
      traffic_multiplier: 1.0,
      sni: "www.microsoft.com",
    },
  });

  const selectedRole = watch("role");

  const createMut = useMutation({
    mutationFn: async (form: CreateNodeForm) => {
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
      return (await api.post("/nodes", payload)).data;
    },
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["nodes"] });
      setOpenAdd(false);
      reset();
      setMsg("سرور جدید با کلیدهای Reality اختصاصی ساخته شد.");
    },
  });

  const actionMut = useMutation({
    mutationFn: async ({ id, action, body }: { id: string; action: string; body?: any }) => {
      if (action === "delete") return api.delete(`/nodes/${id}`);
      return api.post(`/nodes/${id}/${action}`, body || {});
    },
    onSuccess: (_, vars) => {
      qc.invalidateQueries({ queryKey: ["nodes"] });
      setMsg(`عملیات ${vars.action} با موفقیت انجام شد.`);
    },
    onError: (err: any) => {
      setMsg(err.response?.data?.error || "خطا در ارتباط با Node Agent");
    },
  });

  const statusBadge = (status: NodeItem["status"]) => {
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
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h2 className="text-2xl font-bold">مدیریت سرورها (ایران و خارج)</h2>
          <p className="text-sm text-zinc-400 mt-1">
            سرورهای ایران (Edge Relay) ترافیک کاربران را به سرورهای خارج (Exit) تونل می‌کنند.
          </p>
        </div>
        <Button onClick={() => setOpenAdd(true)}>
          <Plus className="h-4 w-4" />
          افزودن سرور جدید
        </Button>
      </div>

      {msg && (
        <div className="rounded-xl border border-zinc-800 bg-zinc-900 px-4 py-3 text-xs text-emerald-400 flex justify-between">
          <span>{msg}</span>
          <button onClick={() => setMsg("")} className="text-zinc-500 hover:text-white cursor-pointer">
            بستن
          </button>
        </div>
      )}

      {isLoading ? (
        <div className="py-12 text-center text-zinc-400">در حال دریافت لیست سرورها...</div>
      ) : nodes.length === 0 ? (
        <Card>
          <CardContent className="py-12 text-center text-zinc-400">
            هنوز سروری ثبت نشده است. ابتدا سرور <strong>فرانسه (Foreign Exit)</strong> و سپس سرور{" "}
            <strong>ایران (Iran Edge)</strong> را اضافه کنید.
          </CardContent>
        </Card>
      ) : (
        <div className="grid gap-4 lg:grid-cols-2">
          {nodes.map((node) => (
            <Card key={node.id} className={node.is_killed ? "border-red-500/40" : ""}>
              <CardHeader className="flex flex-row items-start justify-between pb-3">
                <div className="space-y-1">
                  <div className="flex items-center gap-2">
                    <Server className="h-4 w-4 text-emerald-400" />
                    <CardTitle>{node.name}</CardTitle>
                    <Badge variant={node.role === "iran_edge" ? "secondary" : "default"}>
                      {node.role === "iran_edge" ? "ایران (Edge)" : "خارج (Exit)"}
                    </Badge>
                    {statusBadge(node.status)}
                  </div>
                  <p className="text-xs text-zinc-400 font-mono" dir="ltr">
                    {node.public_ip}:{node.xray_port} • Agent :{node.agent_port} • {node.region}
                  </p>
                  {node.upstream_node_name && (
                    <p className="text-xs text-sky-400">تونل خروجی به: {node.upstream_node_name}</p>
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

      <Modal open={openAdd} onClose={() => setOpenAdd(false)} title="افزودن سرور جدید">
        <form onSubmit={handleSubmit((d) => createMut.mutate(d))} className="space-y-4">
          <div className="grid grid-cols-2 gap-3">
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">نام سرور</label>
              <Input {...register("name")} placeholder="مثلاً Iran-Tehran-1" />
              {errors.name && <p className="text-xs text-red-400">{errors.name.message}</p>}
            </div>
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">نقش سرور</label>
              <select
                {...register("role")}
                className="flex h-10 w-full rounded-lg border border-zinc-700 bg-zinc-950 px-3 text-sm text-zinc-100"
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
              <Input {...register("region")} placeholder="IR / FR / DE" dir="ltr" />
            </div>
          </div>

          {selectedRole === "iran_edge" && (
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">سرور خروجی مقصد (Upstream Foreign Exit)</label>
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
              <label className="text-xs text-zinc-400">Agent Token (اختیاری - تولید خودکار)</label>
              <Input {...register("agent_token")} placeholder="خالی = تولید خودکار" dir="ltr" />
            </div>
          </div>

          <div className="flex justify-end gap-2 pt-2">
            <Button type="button" variant="outline" onClick={() => setOpenAdd(false)}>
              انصراف
            </Button>
            <Button type="submit" disabled={isSubmitting || createMut.isPending}>
              <RefreshCw className="h-4 w-4" />
              ثبت سرور
            </Button>
          </div>
        </form>
      </Modal>
    </div>
  );
}
