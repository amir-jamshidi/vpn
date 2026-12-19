import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { AlertOctagon, CheckCircle2, DatabaseBackup, Download, Eye, EyeOff, KeyRound, Save, ShieldOff } from "lucide-react";
import { api } from "@/api/client";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle, ConfirmModal, Input, StatusDot, Switch } from "@/components/ui/primitives";
import { useToast } from "@/components/ui/toast";

export function SettingsPage() {
  const qc = useQueryClient();
  const { toast } = useToast();
  const [multiplier, setMultiplier] = useState("1.0");
  const [publicBaseUrl, setPublicBaseUrl] = useState("");
  const [brandName, setBrandName] = useState("Atlas");
  const [autoFailover, setAutoFailover] = useState(true);
  const [downloadingBackup, setDownloadingBackup] = useState(false);

  // Password Change state
  const [currentPassword, setCurrentPassword] = useState("");
  const [newPassword, setNewPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [showPasswords, setShowPasswords] = useState(false);

  // Kill Switch confirm modal state
  const [killConfirmMode, setKillConfirmMode] = useState<"kill" | "restore" | null>(null);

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
      setBrandName(settings.subscription_config.brand_name || "Atlas");
    }
    if (typeof settings.auto_failover?.enabled === "boolean") {
      setAutoFailover(settings.auto_failover.enabled);
    }
  }, [settings]);

  const saveMut = useMutation({
    mutationFn: async () => {
      await api.put("/settings", {
        global_traffic_multiplier: { multiplier: parseFloat(multiplier) || 1.0 },
        auto_failover: { enabled: autoFailover },
        subscription_config: {
          public_base_url: publicBaseUrl.trim(),
          brand_name: brandName.trim() || "Atlas",
          update_interval_hours: 12,
        },
      });
    },
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["settings"] });
      qc.invalidateQueries({ queryKey: ["dashboard-stats"] });
      toast("تنظیمات با موفقیت ذخیره شد", "success");
    },
    onError: (err: any) => toast(err.response?.data?.error || "خطا در ذخیره تنظیمات", "error"),
  });

  const downloadBackup = async () => {
    setDownloadingBackup(true);
    try {
      const res = await api.get("/system/backup", { responseType: "blob" });
      const blob = new Blob([res.data], { type: "application/json" });
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      const dateStr = new Date().toISOString().slice(0, 16).replace(/[:T]/g, "-");
      a.download = `atlas-backup-${dateStr}.json`;
      document.body.appendChild(a);
      a.click();
      document.body.removeChild(a);
      URL.revokeObjectURL(url);
      toast("فایل بکاپ دانلود شد", "success");
    } catch {
      toast("خطا در دریافت فایل بکاپ", "error");
    } finally {
      setDownloadingBackup(false);
    }
  };

  const changePwdMut = useMutation({
    mutationFn: async () => {
      if (newPassword.length < 8) {
        throw new Error("رمز عبور جدید باید حداقل ۸ کاراکتر باشد");
      }
      if (newPassword !== confirmPassword) {
        throw new Error("تکرار رمز عبور با رمز جدید مطابقت ندارد");
      }
      await api.post("/auth/change-password", {
        current_password: currentPassword,
        new_password: newPassword,
      });
    },
    onSuccess: () => {
      setCurrentPassword("");
      setNewPassword("");
      setConfirmPassword("");
      toast("رمز عبور ادمین با موفقیت تغییر کرد", "success");
    },
    onError: (err: any) => {
      toast(err.response?.data?.error || err.message || "خطا در تغییر رمز عبور", "error");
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
      setKillConfirmMode(null);
      toast(kill ? "خاموش‌سازی اضطراری کل شبکه اجرا شد" : "کل شبکه به حالت عادی بازگشت", kill ? "error" : "success");
    },
    onError: (err: any) => toast(err.response?.data?.error || "خطا در عملیات اضطراری", "error"),
  });

  const globalKilled = settings?.global_kill_switch?.enabled === true;

  return (
    <div className="space-y-6 w-full">
      <div>
        <h2 className="text-xl font-bold text-white">تنظیمات سیستم</h2>
        <p className="text-xs text-zinc-500 mt-1">
          برندینگ، ضریب ترافیک، امنیت حساب ادمین و کنترل اضطراری شبکه
        </p>
      </div>

      <div className="grid gap-6 lg:grid-cols-2">
        {/* Branding & Traffic Settings */}
        <Card>
        <CardHeader>
          <CardTitle>برندینگ، لینک اشتراک و ضریب حجم</CardTitle>
        </CardHeader>
        <CardContent className="space-y-4">
          <div className="grid sm:grid-cols-2 gap-3.5">
            <div className="space-y-1.5">
              <label className="text-xs text-zinc-400">نام برند (در پنل کاربر و v2rayTun)</label>
              <Input value={brandName} onChange={(e) => setBrandName(e.target.value)} />
            </div>
            <div className="space-y-1.5">
              <label className="text-xs text-zinc-400">ضریب مصرف حجم سراسری</label>
              <Input
                type="number"
                step="0.1"
                min="0.1"
                value={multiplier}
                onChange={(e) => setMultiplier(e.target.value)}
                dir="ltr"
              />
            </div>
          </div>

          <div className="space-y-1.5">
            <label className="text-xs text-zinc-400">
              آدرس عمومی لینک اشتراک (سرور ایران یا دامنه شما)
            </label>
            <Input
              value={publicBaseUrl}
              onChange={(e) => setPublicBaseUrl(e.target.value)}
              placeholder="http://37.202.232.18:2096 یا https://sub.yourdomain.com"
              dir="ltr"
            />
          </div>

          <div className="flex items-center justify-between gap-3 rounded-xl border border-white/[0.06] bg-white/[0.02] px-3.5 py-3">
            <div>
              <div className="text-xs font-medium text-zinc-200">Auto-Failover هوشمند مسیرها</div>
              <div className="text-[11px] text-zinc-500 mt-0.5">
                مخفی‌سازی خودکار سرورهای خارج آفلاین از لینک اشتراک کاربران
              </div>
            </div>
            <Switch checked={autoFailover} onCheckedChange={setAutoFailover} />
          </div>

          <Button onClick={() => saveMut.mutate()} disabled={saveMut.isPending}>
            <Save className="h-4 w-4" />
            ذخیره تنظیمات
          </Button>
        </CardContent>
      </Card>

      {/* Admin Security */}
      <Card>
        <CardHeader className="flex flex-row items-center justify-between space-y-0">
          <CardTitle className="flex items-center gap-2">
            <KeyRound className="h-4 w-4 text-sky-400" />
            تغییر رمز عبور ادمین
          </CardTitle>
          <button
            type="button"
            onClick={() => setShowPasswords((v) => !v)}
            className="inline-flex items-center gap-1.5 rounded-lg px-2 py-1 text-[11px] text-zinc-400 hover:bg-white/[0.06] hover:text-zinc-200 transition-colors cursor-pointer"
          >
            {showPasswords ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
            {showPasswords ? "مخفی" : "نمایش"}
          </button>
        </CardHeader>
        <CardContent className="space-y-3.5">
          <div className="space-y-1.5">
            <label className="text-xs text-zinc-400">رمز عبور فعلی</label>
            <Input
              type={showPasswords ? "text" : "password"}
              value={currentPassword}
              onChange={(e) => setCurrentPassword(e.target.value)}
              dir="ltr"
            />
          </div>
          <div className="grid sm:grid-cols-2 gap-3.5">
            <div className="space-y-1.5">
              <label className="text-xs text-zinc-400">رمز عبور جدید (حداقل ۸ کاراکتر)</label>
              <Input
                type={showPasswords ? "text" : "password"}
                value={newPassword}
                onChange={(e) => setNewPassword(e.target.value)}
                dir="ltr"
              />
            </div>
            <div className="space-y-1.5">
              <label className="text-xs text-zinc-400">تکرار رمز عبور جدید</label>
              <Input
                type={showPasswords ? "text" : "password"}
                value={confirmPassword}
                onChange={(e) => setConfirmPassword(e.target.value)}
                dir="ltr"
              />
            </div>
          </div>
          <Button
            variant="outline"
            onClick={() => changePwdMut.mutate()}
            disabled={changePwdMut.isPending || !currentPassword || !newPassword}
          >
            به‌روزرسانی رمز عبور
          </Button>
        </CardContent>
      </Card>
      </div>

      {/* Database Backup */}
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <DatabaseBackup className="h-4 w-4 text-sky-400" />
            بکاپ دیتابیس (خودکار + دستی)
          </CardTitle>
        </CardHeader>
        <CardContent className="flex flex-wrap items-center justify-between gap-4">
          <p className="text-xs text-zinc-400 leading-relaxed max-w-xl">
            بکاپ کامل PostgreSQL هر شب به‌صورت خودکار روی سرور ذخیره می‌شود (نگهداری ۱۴ روز اخیر). در هر لحظه
            می‌توانید یک نسخه کامل از نودها، مسیرها، کاربران، پلن‌ها و اشتراک‌ها دانلود کنید.
          </p>
          <Button variant="outline" onClick={downloadBackup} disabled={downloadingBackup}>
            <Download className="h-4 w-4" />
            {downloadingBackup ? "در حال آماده‌سازی..." : "دانلود بکاپ کامل"}
          </Button>
        </CardContent>
      </Card>

      {/* Global Kill Switch */}
      <Card className="border-red-500/25 bg-red-950/10">
        <CardHeader className="flex flex-row items-center justify-between space-y-0">
          <CardTitle className="flex items-center gap-2 text-red-400">
            <AlertOctagon className="h-4 w-4" />
            خاموش‌سازی اضطراری کل شبکه
          </CardTitle>
          <StatusDot
            tone={globalKilled ? "danger" : "online"}
            label={globalKilled ? "شبکه قفل است" : "وضعیت عادی"}
            pulse={globalKilled}
          />
        </CardHeader>
        <CardContent className="space-y-4">
          <p className="text-xs text-zinc-400 leading-relaxed">
            با فعال‌سازی این گزینه، سرویس Xray روی تمام سرورهای ایران و خارج فوراً متوقف و قفل می‌شود تا زمانی که
            دستی بازگردانی کنید.
          </p>
          <div className="flex flex-wrap gap-2.5">
            <Button
              variant="destructive"
              disabled={killAllMut.isPending}
              onClick={() => setKillConfirmMode("kill")}
            >
              <ShieldOff className="h-4 w-4" />
              خاموش کردن همه سرورها
            </Button>

            {globalKilled && (
              <Button disabled={killAllMut.isPending} onClick={() => setKillConfirmMode("restore")}>
                <CheckCircle2 className="h-4 w-4" />
                بازگردانی کل شبکه
              </Button>
            )}
          </div>
        </CardContent>
      </Card>

      <ConfirmModal
        open={!!killConfirmMode}
        onClose={() => setKillConfirmMode(null)}
        onConfirm={() => killAllMut.mutate(killConfirmMode === "kill")}
        title={killConfirmMode === "kill" ? "خاموش‌سازی اضطراری کل شبکه" : "بازگردانی کل شبکه"}
        description={
          killConfirmMode === "kill"
            ? "آیا مطمئن هستید که می‌خواهید سرویس Xray روی تمام سرورهای ایران و خارج را فوراً متوقف و قفل کنید؟ اتصال همه کاربران بلافاصله قطع خواهد شد."
            : "حالت خاموشی اضطراری برداشته شده و سرویس Xray روی تمام سرورهای شبکه دوباره فعال می‌شود."
        }
        confirmLabel={killConfirmMode === "kill" ? "بله، همه سرورها خاموش شوند" : "بازگردانی کل شبکه"}
        tone={killConfirmMode === "kill" ? "danger" : "success"}
        loading={killAllMut.isPending}
      />
    </div>
  );
}
