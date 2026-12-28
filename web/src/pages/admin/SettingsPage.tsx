import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { AlertOctagon, CheckCircle2, DatabaseBackup, Eye, EyeOff, KeyRound, Lock, Save, ShieldCheck, ShieldOff, Sliders } from "lucide-react";
import { api } from "@/api/client";
import { Button } from "@/components/ui/button";
import { Badge, Card, CardContent, CardHeader, CardTitle, ConfirmModal, Input, StatusDot, Switch } from "@/components/ui/primitives";
import { useToast } from "@/components/ui/toast";
import type { CertStatusItem, TunnelFeatureFlags } from "@/types";

export function SettingsPage() {
  const qc = useQueryClient();
  const { toast } = useToast();
  const [multiplier, setMultiplier] = useState("1.0");
  const [publicBaseUrl, setPublicBaseUrl] = useState("");
  const [brandName, setBrandName] = useState("Atlas");
  const [autoFailover, setAutoFailover] = useState(true);

  // Password Change state
  const [currentPassword, setCurrentPassword] = useState("");
  const [newPassword, setNewPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [showPasswords, setShowPasswords] = useState(false);

  // Kill Switch confirm modal state
  const [killConfirmMode, setKillConfirmMode] = useState<"kill" | "restore" | null>(null);

  // Disabled-by-default Tunnel Feature Flags
  const [tunnelFlags, setTunnelFlags] = useState<TunnelFeatureFlags>({
    tunnels_enabled: false,
    automatic_mode_enabled: false,
    experimental_transports_enabled: false,
    kernel_links_enabled: false,
    proxy_protocol_v2_enabled: false,
  });

  // Private admin access & optional ACME settings
  const [acmeEnabled, setAcmeEnabled] = useState(false);
  const [acmeDomain, setAcmeDomain] = useState("");
  const [loginChallenge, setLoginChallenge] = useState(false);
  const [privatePanelPath, setPrivatePanelPath] = useState("/");

  const { data: settings } = useQuery({
    queryKey: ["settings"],
    queryFn: async () => (await api.get("/settings")).data,
  });

  const { data: certInfo } = useQuery<{ certificates: CertStatusItem[]; rotation_command: string; acme_script: string }>({
    queryKey: ["settings-certs"],
    queryFn: async () => (await api.get("/settings/certs")).data,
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
    if (settings.tunnel_feature_flags) {
      setTunnelFlags((prev) => ({ ...prev, ...settings.tunnel_feature_flags }));
    }
    if (settings.admin_panel_security) {
      setAcmeEnabled(Boolean(settings.admin_panel_security.acme_enabled));
      setAcmeDomain(settings.admin_panel_security.acme_domain || "");
      setLoginChallenge(Boolean(settings.admin_panel_security.login_challenge_enabled));
      setPrivatePanelPath(settings.admin_panel_security.private_panel_path || "/");
    }
  }, [settings]);

  const saveTunnelFlagsMut = useMutation({
    mutationFn: async () => {
      await api.put("/settings", {
        tunnel_feature_flags: tunnelFlags,
        admin_panel_security: {
          acme_enabled: acmeEnabled,
          acme_domain: acmeDomain.trim(),
          login_challenge_enabled: loginChallenge,
          private_panel_path: privatePanelPath.trim() || "/",
        },
      });
    },
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["settings"] });
      qc.invalidateQueries({ queryKey: ["tunnels"] });
      toast("فلگ‌های تانل و تنظیمات امنیتی پنل ذخیره شد", "success");
    },
    onError: (err: any) => toast(err.response?.data?.error || "خطا در ذخیره فلگ‌ها", "error"),
  });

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

  const changePwdMut = useMutation({
    mutationFn: async () => {
      if (newPassword.length < 12) {
        throw new Error("رمز عبور جدید باید حداقل ۱۲ کاراکتر باشد");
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
              <label className="text-xs text-zinc-400">رمز عبور جدید (حداقل ۱۲ کاراکتر)</label>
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

      {/* Tunnel Feature Flags & Certificates / Private Access */}
      <div className="grid gap-6 lg:grid-cols-2">
        <Card>
          <CardHeader>
            <CardTitle className="flex items-center gap-2">
              <Sliders className="h-4 w-4 text-sky-400" />
              فلگ‌های قابلیت تانل (پیش‌فرض خاموش) و دسترسی خصوصی پنل
            </CardTitle>
          </CardHeader>
          <CardContent className="space-y-3 text-xs">
            {(
              [
                { key: "tunnels_enabled", label: "لینک‌های تانل (Forward / Reverse Pooled)" },
                { key: "automatic_mode_enabled", label: "حالت Automatic دوطرفه با سوئیچ محلی" },
                { key: "kernel_links_enabled", label: "لینک‌های کرنل لینوکس (GRE / IPsec / FOU)" },
                { key: "experimental_transports_enabled", label: "ترنسپورت‌های آزمایشگاهی (Lab Only: TCP / Stealth / DNS / ICMP)" },
                { key: "proxy_protocol_v2_enabled", label: "PROXY protocol v2 (صرفاً برای سرویس‌های تاییدشده، هرگز روی Trojan)" },
              ] as const
            ).map((item) => (
              <div key={item.key} className="flex items-center justify-between rounded-xl border border-white/[0.06] bg-white/[0.02] px-3 py-2.5">
                <span className="text-zinc-200">{item.label}</span>
                <Switch
                  checked={tunnelFlags[item.key]}
                  onCheckedChange={(v) => setTunnelFlags((prev) => ({ ...prev, [item.key]: v }))}
                />
              </div>
            ))}

            <div className="border-t border-white/[0.06] pt-3 space-y-2.5">
              <div className="flex items-center justify-between">
                <span className="text-zinc-300 flex items-center gap-1.5">
                  <Lock className="h-3.5 w-3.5 text-amber-400" />
                  چالش ورود اختیاری پنل مدیریت
                </span>
                <Switch checked={loginChallenge} onCheckedChange={setLoginChallenge} />
              </div>
              <div className="flex items-center justify-between">
                <span className="text-zinc-300">گواهی دامنه ACME اختیاری (در کنار IP-HTTPS)</span>
                <Switch checked={acmeEnabled} onCheckedChange={setAcmeEnabled} />
              </div>
              <div className="grid sm:grid-cols-2 gap-2.5">
                <Input placeholder="دامنه ACME (اختیاری)" value={acmeDomain} onChange={(e) => setAcmeDomain(e.target.value)} dir="ltr" />
                <Input placeholder="مسیر خصوصی پنل (مثلاً /)" value={privatePanelPath} onChange={(e) => setPrivatePanelPath(e.target.value)} dir="ltr" />
              </div>
            </div>

            <Button onClick={() => saveTunnelFlagsMut.mutate()} disabled={saveTunnelFlagsMut.isPending}>
              <Save className="h-4 w-4" />
              ذخیره فلگ‌ها و امنیت پنل
            </Button>
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle className="flex items-center gap-2">
              <ShieldCheck className="h-4 w-4 text-emerald-400" />
              وضعیت گواهی‌های mTLS، انقضا و چرخش کلید
            </CardTitle>
          </CardHeader>
          <CardContent className="space-y-3 text-xs">
            {(certInfo?.certificates || []).length === 0 ? (
              <div className="text-zinc-500">مسیر گواهی mTLS در این محیط تنظیم نشده است (حالت توسعه محلی).</div>
            ) : (
              certInfo?.certificates.map((c) => (
                <div key={c.name} className="flex items-center justify-between rounded-xl border border-white/[0.06] bg-zinc-950/60 p-3">
                  <div>
                    <div className="font-semibold text-zinc-100">{c.name}</div>
                    <div className="text-[11px] text-zinc-500" dir="ltr">{c.subject || c.path}</div>
                  </div>
                  <Badge variant={!c.present ? "danger" : c.days_remaining < 15 ? "warning" : "success"}>
                    {c.present ? `${c.days_remaining}d left` : "Missing"}
                  </Badge>
                </div>
              ))
            )}
            <div className="rounded-xl border border-white/[0.06] bg-zinc-950/70 p-3 font-mono text-[11px] text-sky-300 space-y-1" dir="ltr">
              <div># Zero-downtime overlapping CA & leaf rotation:</div>
              <div>{certInfo?.rotation_command || "./deploy/scripts/gen-certs.sh <FRANCE_IP> <IRAN_IP> --rotate"}</div>
              <div>{certInfo?.acme_script || "./deploy/scripts/setup-ip-https.sh"}</div>
            </div>
          </CardContent>
        </Card>
      </div>

      {/* Database Backup */}
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <DatabaseBackup className="h-4 w-4 text-sky-400" />
            بکاپ رمزنگاری‌شده PostgreSQL
          </CardTitle>
        </CardHeader>
        <CardContent className="space-y-2.5">
          <p className="text-xs text-zinc-400 leading-relaxed max-w-2xl">
            خروجی JSON قدیمی مرورگر (که کلیدها را آشکار می‌کرد و جداول مالی/سفارش‌ها را پوشش نمی‌داد) غیرفعال شده است.
            برای بکاپ کامل و قابل بازیابی (همراه با رمزنگاری خارج از سرور و تمرین Restore)، از اسکریپت‌های عملیاتی زیر استفاده کنید:
          </p>
          <div className="rounded-xl border border-white/[0.06] bg-zinc-950/70 px-3.5 py-2.5 font-mono text-[11px] text-sky-300 space-y-1" dir="ltr">
            <div>bash deploy/scripts/backup-db.sh</div>
            <div>bash deploy/scripts/restore-drill.sh &lt;encrypted-backup.sql.gz.enc&gt;</div>
          </div>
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
