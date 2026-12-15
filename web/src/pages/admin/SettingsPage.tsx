import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { AlertOctagon, CheckCircle2, Save, ShieldOff } from "lucide-react";
import { api } from "@/api/client";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle, Input } from "@/components/ui/primitives";

export function SettingsPage() {
  const qc = useQueryClient();
  const [multiplier, setMultiplier] = useState("1.0");
  const [publicBaseUrl, setPublicBaseUrl] = useState("");
  const [brandName, setBrandName] = useState("AtlasVPN");
  const [statusMsg, setStatusMsg] = useState("");

  const { data: settings } = useQuery({
    queryKey: ["settings"],
    queryFn: async () => (await api.get("/settings")).data,
  });

  useEffect(() => {
    if (!settings) return;
    if (settings.global_traffic_multiplier?.multiplier) {
      setMultiplier(String(settings.global_traffic_multiplier.multiplier));
    }
    if (settings.subscription_config) {
      setPublicBaseUrl(settings.subscription_config.public_base_url || "");
      setBrandName(settings.subscription_config.brand_name || "AtlasVPN");
    }
  }, [settings]);

  const saveMut = useMutation({
    mutationFn: async () => {
      await api.put("/settings", {
        global_traffic_multiplier: { multiplier: parseFloat(multiplier) || 1.0 },
        subscription_config: {
          public_base_url: publicBaseUrl.trim(),
          brand_name: brandName.trim() || "AtlasVPN",
          update_interval_hours: 12,
        },
      });
    },
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["settings"] });
      qc.invalidateQueries({ queryKey: ["dashboard-stats"] });
      setStatusMsg("تنظیمات با موفقیت ذخیره شد.");
    },
  });

  const killAllMut = useMutation({
    mutationFn: async (kill: boolean) => {
      if (kill) {
        return api.post("/emergency/kill-all", { reason: "فعال‌سازی دستی توسط ادمین" });
      }
      return api.post("/emergency/restore-all");
    },
    onSuccess: (_, kill) => {
      qc.invalidateQueries({ queryKey: ["settings"] });
      qc.invalidateQueries({ queryKey: ["nodes"] });
      qc.invalidateQueries({ queryKey: ["dashboard-stats"] });
      setStatusMsg(kill ? "خاموش‌سازی اضطراری کل شبکه اجرا شد!" : "کل شبکه به حالت عادی بازگشت.");
    },
  });

  const globalKilled = settings?.global_kill_switch?.enabled === true;

  return (
    <div className="space-y-6 max-w-3xl">
      <div>
        <h2 className="text-2xl font-bold">تنظیمات سیستم و کنترل اضطراری</h2>
        <p className="text-sm text-zinc-400 mt-1">
          ضریب ترافیک سراسری، آدرس عمومی لینک اشتراک و دکمه خاموشی اضطراری کل سرورها
        </p>
      </div>

      {statusMsg && (
        <div className="rounded-xl border border-emerald-500/30 bg-emerald-500/10 px-4 py-3 text-xs text-emerald-400">
          {statusMsg}
        </div>
      )}

      <Card>
        <CardHeader>
          <CardTitle>تنظیمات ضریب حجم و لینک اشتراک</CardTitle>
        </CardHeader>
        <CardContent className="space-y-4">
          <div className="space-y-1.5">
            <label className="text-xs text-zinc-400">
              ضریب مصرف حجم سراسری (مثلاً 2.0 برای ۲ برابر محاسبه کردن کل ترافیک)
            </label>
            <Input
              type="number"
              step="0.1"
              min="0.1"
              value={multiplier}
              onChange={(e) => setMultiplier(e.target.value)}
              dir="ltr"
            />
          </div>

          <div className="space-y-1.5">
            <label className="text-xs text-zinc-400">نام برند در پنل یوزر و v2rayTun</label>
            <Input value={brandName} onChange={(e) => setBrandName(e.target.value)} />
          </div>

          <div className="space-y-1.5">
            <label className="text-xs text-zinc-400">
              آدرس عمومی لینک اشتراک (پیشنهاد: آی‌پی یا دامنه سرور ایران تا بدون VPN هم باز شود)
            </label>
            <Input
              value={publicBaseUrl}
              onChange={(e) => setPublicBaseUrl(e.target.value)}
              placeholder="http://IRAN_SERVER_IP:8080 یا https://sub.yourdomain.com"
              dir="ltr"
            />
          </div>

          <Button onClick={() => saveMut.mutate()} disabled={saveMut.isPending}>
            <Save className="h-4 w-4" />
            ذخیره تنظیمات
          </Button>
        </CardContent>
      </Card>

      <Card className="border-red-500/30 bg-red-950/15">
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-red-400">
            <AlertOctagon className="h-5 w-5" />
            خاموش‌سازی اضطراری کل شبکه (Global Emergency Kill Switch)
          </CardTitle>
        </CardHeader>
        <CardContent className="space-y-4">
          <p className="text-sm text-zinc-300 leading-relaxed">
            با زدن این دکمه، دستور توقف فوری به تمام سرورهای ایران و خارج ارسال می‌شود، سرویس Xray روی همه
            نودها فوراً متوقف و قفل می‌شود و هیچ اتصالی تا زمان بازیابی دستی برقرار نخواهد شد.
          </p>
          <div className="flex flex-wrap gap-3">
            <Button
              variant="destructive"
              disabled={killAllMut.isPending}
              onClick={() => {
                if (confirm("آیا مطمئن هستید می‌خواهید کل سرورهای شبکه را فوراً خاموش کنید؟")) {
                  killAllMut.mutate(true);
                }
              }}
            >
              <ShieldOff className="h-4 w-4" />
              خاموش کردن اضطراری همه سرورها
            </Button>

            {globalKilled && (
              <Button
                variant="default"
                disabled={killAllMut.isPending}
                onClick={() => killAllMut.mutate(false)}
              >
                <CheckCircle2 className="h-4 w-4" />
                بازگردانی و روشن کردن کل شبکه
              </Button>
            )}
          </div>
        </CardContent>
      </Card>
    </div>
  );
}
