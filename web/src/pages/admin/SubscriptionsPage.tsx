import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useForm } from "react-hook-form";
import { zodResolver } from "@hookform/resolvers/zod";
import { z } from "zod";
import { QRCodeSVG } from "qrcode.react";
import {
  Copy,
  ExternalLink,
  Plus,
  Power,
  QrCode,
  RotateCcw,
  Trash2,
} from "lucide-react";
import { api } from "@/api/client";
import type { SubscriptionItem } from "@/types";
import { Button } from "@/components/ui/button";
import { Badge, Card, CardContent, Input, Modal } from "@/components/ui/primitives";
import { formatBytes, formatRemainingDays } from "@/lib/utils";

const createSubSchema = z.object({
  name: z.string().min(2, "نام اشتراک الزامی است"),
  new_user_name: z.string().optional(),
  data_limit_gb: z.coerce.number().min(0, "حجم نمی‌تواند منفی باشد"),
  duration_days: z.coerce.number().int().min(0),
  traffic_multiplier: z.coerce.number().min(0.1).max(10),
  max_connections: z.coerce.number().int().min(1).max(20),
  note: z.string().optional(),
});

type CreateSubForm = z.infer<typeof createSubSchema>;

export function SubscriptionsPage() {
  const qc = useQueryClient();
  const [openAdd, setOpenAdd] = useState(false);
  const [qrSub, setQrSub] = useState<SubscriptionItem | null>(null);
  const [copiedId, setCopiedId] = useState<string>("");

  const { data: subs = [], isLoading } = useQuery<SubscriptionItem[]>({
    queryKey: ["subscriptions"],
    queryFn: async () => (await api.get("/subscriptions")).data,
    refetchInterval: 20000,
  });

  const {
    register,
    handleSubmit,
    reset,
    formState: { errors },
  } = useForm<CreateSubForm>({
    resolver: zodResolver(createSubSchema),
    defaultValues: {
      data_limit_gb: 50,
      duration_days: 30,
      traffic_multiplier: 1.0,
      max_connections: 2,
    },
  });

  const createMut = useMutation({
    mutationFn: async (data: CreateSubForm) => (await api.post("/subscriptions", data)).data,
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["subscriptions"] });
      setOpenAdd(false);
      reset();
    },
  });

  const actionMut = useMutation({
    mutationFn: async ({ id, action, body }: { id: string; action: string; body?: any }) => {
      if (action === "delete") return api.delete(`/subscriptions/${id}`);
      return api.post(`/subscriptions/${id}/${action}`, body || {});
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: ["subscriptions"] }),
  });

  const copyLink = (sub: SubscriptionItem) => {
    navigator.clipboard.writeText(sub.sub_url);
    setCopiedId(sub.id);
    setTimeout(() => setCopiedId(""), 2000);
  };

  const statusBadge = (st: SubscriptionItem["status"]) => {
    const map: Record<string, { label: string; variant: "success" | "danger" | "warning" }> = {
      active: { label: "فعال", variant: "success" },
      disabled: { label: "غیرفعال", variant: "warning" },
      expired: { label: "منقضی", variant: "danger" },
      limited: { label: "اتمام حجم", variant: "danger" },
      revoked: { label: "لغو شده", variant: "danger" },
    };
    const item = map[st] || { label: st, variant: "warning" };
    return <Badge variant={item.variant}>{item.label}</Badge>;
  };

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h2 className="text-2xl font-bold">مدیریت اشتراک‌ها</h2>
          <p className="text-sm text-zinc-400 mt-1">
            ساخت اشتراک با حجم، زمان و ضریب مصرف دلخواه + لینک مستقیم سازگار با v2rayTun
          </p>
        </div>
        <Button onClick={() => setOpenAdd(true)}>
          <Plus className="h-4 w-4" />
          ساخت اشتراک جدید
        </Button>
      </div>

      <Card>
        <CardContent className="p-0 overflow-x-auto">
          {isLoading ? (
            <div className="py-12 text-center text-zinc-400">در حال بارگذاری اشتراک‌ها...</div>
          ) : subs.length === 0 ? (
            <div className="py-12 text-center text-zinc-500">هیچ اشتراکی وجود ندارد.</div>
          ) : (
            <table className="w-full text-right text-sm">
              <thead className="border-b border-zinc-800 bg-zinc-900/80 text-xs text-zinc-400">
                <tr>
                  <th className="px-4 py-3.5">نام اشتراک</th>
                  <th className="px-4 py-3.5">وضعیت</th>
                  <th className="px-4 py-3.5">مصرف (Billed / کل)</th>
                  <th className="px-4 py-3.5">ضریب</th>
                  <th className="px-4 py-3.5">زمان باقی‌مانده</th>
                  <th className="px-4 py-3.5 text-left">عملیات</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-zinc-800/70">
                {subs.map((sub) => {
                  const pct =
                    sub.data_limit_bytes > 0
                      ? Math.min(100, Math.round((sub.billed_used_bytes / sub.data_limit_bytes) * 100))
                      : 0;
                  return (
                    <tr key={sub.id} className="hover:bg-zinc-900/50">
                      <td className="px-4 py-3.5">
                        <div className="font-medium text-zinc-100">{sub.name}</div>
                        <div className="text-xs text-zinc-500">{sub.user_display_name}</div>
                      </td>
                      <td className="px-4 py-3.5">{statusBadge(sub.status)}</td>
                      <td className="px-4 py-3.5">
                        <div className="text-xs font-mono" dir="ltr">
                          {formatBytes(sub.billed_used_bytes)} /{" "}
                          {sub.data_limit_bytes > 0 ? formatBytes(sub.data_limit_bytes) : "∞"}
                        </div>
                        {sub.data_limit_bytes > 0 && (
                          <div className="mt-1.5 h-1.5 w-32 rounded-full bg-zinc-800 overflow-hidden">
                            <div
                              className="h-full rounded-full bg-emerald-500"
                              style={{ width: `${pct}%` }}
                            />
                          </div>
                        )}
                        <div className="text-[11px] text-zinc-500 mt-0.5" dir="ltr">
                          Raw: {formatBytes(sub.raw_used_bytes)}
                        </div>
                      </td>
                      <td className="px-4 py-3.5 font-mono text-xs text-amber-400" dir="ltr">
                        {sub.traffic_multiplier}x
                      </td>
                      <td className="px-4 py-3.5 text-xs text-zinc-300">
                        {formatRemainingDays(sub.expires_at)}
                      </td>
                      <td className="px-4 py-3.5">
                        <div className="flex items-center justify-end gap-1.5">
                          <Button size="icon" variant="ghost" title="کپی لینک اشتراک" onClick={() => copyLink(sub)}>
                            <Copy className="h-4 w-4 text-emerald-400" />
                          </Button>
                          <Button size="icon" variant="ghost" title="QR و جزئیات" onClick={() => setQrSub(sub)}>
                            <QrCode className="h-4 w-4 text-sky-400" />
                          </Button>
                          <a
                            href={`/u/${sub.sub_token}`}
                            target="_blank"
                            rel="noreferrer"
                            className="inline-flex h-9 w-9 items-center justify-center rounded-lg text-zinc-400 hover:bg-zinc-800 hover:text-white"
                            title="مشاهده پنل کاربر"
                          >
                            <ExternalLink className="h-4 w-4" />
                          </a>
                          <Button
                            size="icon"
                            variant="ghost"
                            title={sub.status === "active" ? "قطع اشتراک" : "فعال‌سازی"}
                            onClick={() => actionMut.mutate({ id: sub.id, action: "toggle" })}
                          >
                            <Power
                              className={sub.status === "active" ? "h-4 w-4 text-amber-400" : "h-4 w-4 text-emerald-400"}
                            />
                          </Button>
                          <Button
                            size="icon"
                            variant="ghost"
                            title="ریست مصرف حجم"
                            onClick={() => actionMut.mutate({ id: sub.id, action: "reset-traffic" })}
                          >
                            <RotateCcw className="h-4 w-4 text-zinc-400" />
                          </Button>
                          <Button
                            size="icon"
                            variant="ghost"
                            title="حذف اشتراک"
                            onClick={() => {
                              if (confirm(`اشتراک ${sub.name} حذف شود؟`)) {
                                actionMut.mutate({ id: sub.id, action: "delete" });
                              }
                            }}
                          >
                            <Trash2 className="h-4 w-4 text-red-400" />
                          </Button>
                        </div>
                        {copiedId === sub.id && (
                          <div className="text-[11px] text-emerald-400 text-left mt-1">لینک کپی شد!</div>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          )}
        </CardContent>
      </Card>

      <Modal open={openAdd} onClose={() => setOpenAdd(false)} title="ساخت اشتراک جدید">
        <form onSubmit={handleSubmit((d) => createMut.mutate(d))} className="space-y-4">
          <div className="grid grid-cols-2 gap-3">
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">نام اشتراک</label>
              <Input {...register("name")} placeholder="مثلاً Ali-iPhone" />
              {errors.name && <p className="text-xs text-red-400">{errors.name.message}</p>}
            </div>
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">نام کاربر (اختیاری)</label>
              <Input {...register("new_user_name")} placeholder="نام دوست/کاربر" />
            </div>
          </div>

          <div className="grid grid-cols-2 gap-3">
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">حجم (GB - صفر = نامحدود)</label>
              <Input type="number" step="1" {...register("data_limit_gb")} dir="ltr" />
            </div>
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">مدت اعتبار (روز - صفر = نامحدود)</label>
              <Input type="number" {...register("duration_days")} dir="ltr" />
            </div>
          </div>

          <div className="grid grid-cols-2 gap-3">
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">ضریب مصرف حجم (مثلاً 1 یا 2)</label>
              <Input type="number" step="0.1" {...register("traffic_multiplier")} dir="ltr" />
            </div>
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">حداکثر دستگاه همزمان</label>
              <Input type="number" {...register("max_connections")} dir="ltr" />
            </div>
          </div>

          <div className="space-y-1">
            <label className="text-xs text-zinc-400">یادداشت</label>
            <Input {...register("note")} placeholder="توضیحات اختیاری..." />
          </div>

          <div className="flex justify-end gap-2 pt-2">
            <Button type="button" variant="outline" onClick={() => setOpenAdd(false)}>
              انصراف
            </Button>
            <Button type="submit" disabled={createMut.isPending}>
              ساخت اشتراک
            </Button>
          </div>
        </form>
      </Modal>

      <Modal open={!!qrSub} onClose={() => setQrSub(null)} title={`لینک اشتراک: ${qrSub?.name || ""}`}>
        {qrSub && (
          <div className="flex flex-col items-center space-y-4">
            <div className="rounded-2xl bg-white p-4">
              <QRCodeSVG value={qrSub.sub_url} size={200} />
            </div>
            <div className="w-full rounded-lg bg-zinc-950 p-3 text-xs font-mono text-zinc-300 break-all" dir="ltr">
              {qrSub.sub_url}
            </div>
            <div className="flex w-full gap-2">
              <Button className="flex-1" onClick={() => copyLink(qrSub)}>
                <Copy className="h-4 w-4" />
                کپی لینک اشتراک
              </Button>
              <Button
                variant="outline"
                onClick={() => actionMut.mutate({ id: qrSub.id, action: "extend", body: { add_days: 30, add_gb: 0 } })}
              >
                +۳۰ روز تمدید
              </Button>
            </div>
          </div>
        )}
      </Modal>
    </div>
  );
}
