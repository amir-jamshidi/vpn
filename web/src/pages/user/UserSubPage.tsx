import { useMemo, useState } from "react";
import { useParams } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { QRCodeSVG } from "qrcode.react";
import axios from "axios";
import {
  AlertTriangle,
  Check,
  Clock,
  Copy,
  ExternalLink,
  HelpCircle,
  Info,
  Laptop,
  QrCode,
  RefreshCw,
  ShieldAlert,
  Smartphone,
  Snowflake,
  Terminal,
} from "lucide-react";
import { publicApi } from "@/api/client";
import type { PublicSubInfo } from "@/types";
import { AtlasLogo } from "@/components/AtlasLogo";
import { Button } from "@/components/ui/button";
import { Card, CardContent, PageLoader, StatusDot } from "@/components/ui/primitives";
import { useToast } from "@/components/ui/toast";
import { copyToClipboard, formatBytes, formatRemainingDays } from "@/lib/utils";

type PlatformID = "windows" | "macos" | "linux" | "android" | "ios";
type AppID = "hiddify" | "v2rayn" | "flclash" | "clashverge" | "v2rayng" | "v2raytun";

interface AppGuide {
  id: AppID;
  name: string;
  feedFormat: "v2ray" | "mihomo";
  badge: string;
  deepLinkKey?: "hiddify_link" | "clash_link" | "v2raytun_link";
  deepLinkLabel?: string;
  steps: string[];
}

const PLATFORM_APPS: Record<PlatformID, AppGuide[]> = {
  windows: [
    {
      id: "hiddify",
      name: "Hiddify",
      feedFormat: "v2ray",
      badge: "پیشنهادی (Base64)",
      deepLinkKey: "hiddify_link",
      deepLinkLabel: "افزودن خودکار به Hiddify",
      steps: [
        "اپلیکیشن Hiddify را از مخزن رسمی نصب و اجرا کنید.",
        "روی دکمه «افزودن خودکار به Hiddify» بزنید یا لینک اشتراک را کپی کرده و در برنامه گزینه Add Profile from Clipboard را انتخاب کنید.",
        "برای دسترسی کامل برنامه‌ها حالت System Proxy یا VPN (TUN) را فعال کرده و دکمه اتصال را بزنید.",
      ],
    },
    {
      id: "v2rayn",
      name: "v2rayN (Xray Core)",
      feedFormat: "v2ray",
      badge: "Base64 • Xray",
      steps: [
        "برنامه v2rayN (با هسته Xray) را اجرا کنید.",
        "لینک اشتراک V2Ray را کپی کرده و از منوی Subscription Group گزینه Add را بزنید و لینک را جای‌گذاری کنید.",
        "گزینه Update subscription (without proxy) را بزنید و سپس System Proxy یا Enable Tun را فعال کنید.",
      ],
    },
    {
      id: "flclash",
      name: "FlClash",
      feedFormat: "mihomo",
      badge: "Mihomo YAML",
      deepLinkKey: "clash_link",
      deepLinkLabel: "افزودن خودکار به FlClash",
      steps: [
        "برنامه FlClash را باز کنید.",
        "لینک Mihomo YAML زیر را کپی کرده و در بخش Profiles گزینه افزودن از URL را انتخاب کنید (یا دکمه افزودن خودکار را بزنید).",
        "پروفایل را انتخاب کرده و در بخش Proxies سرور دلخواه را برگزینید و کلید اتصال را روشن کنید.",
      ],
    },
    {
      id: "clashverge",
      name: "Clash Verge Rev",
      feedFormat: "mihomo",
      badge: "Mihomo YAML",
      deepLinkKey: "clash_link",
      deepLinkLabel: "افزودن خودکار به Clash Verge Rev",
      steps: [
        "برنامه Clash Verge Rev را باز کنید.",
        "لینک Mihomo YAML را کپی کرده و در تب Profiles وارد کنید و دکمه Import را بزنید.",
        "پروفایل واردشده را فعال کرده و در تنظیمات System Proxy یا Tun Mode را روشن کنید.",
      ],
    },
  ],
  macos: [
    {
      id: "hiddify",
      name: "Hiddify",
      feedFormat: "v2ray",
      badge: "پیشنهادی (Base64)",
      deepLinkKey: "hiddify_link",
      deepLinkLabel: "افزودن خودکار به Hiddify",
      steps: [
        "اپلیکیشن Hiddify را روی مک (Intel یا Apple Silicon) نصب و اجرا کنید.",
        "روی «افزودن خودکار به Hiddify» بزنید یا لینک اشتراک را کپی و از کلیپ‌بورد وارد کنید.",
        "پروفایل را به‌روزرسانی کرده و دکمه اتصال را بزنید.",
      ],
    },
    {
      id: "clashverge",
      name: "Clash Verge Rev",
      feedFormat: "mihomo",
      badge: "Mihomo YAML",
      deepLinkKey: "clash_link",
      deepLinkLabel: "افزودن خودکار به Clash Verge Rev",
      steps: [
        "Clash Verge Rev را اجرا کنید و در بخش Profiles لینک Mihomo YAML را وارد و Import کنید.",
        "پروفایل را انتخاب کرده و System Proxy یا Tun Mode را فعال کنید.",
      ],
    },
    {
      id: "flclash",
      name: "FlClash",
      feedFormat: "mihomo",
      badge: "Mihomo YAML",
      deepLinkKey: "clash_link",
      deepLinkLabel: "افزودن خودکار به FlClash",
      steps: [
        "FlClash را باز کنید و لینک Mihomo YAML را در بخش Profiles از طریق URL اضافه کنید.",
        "پروفایل را فعال کرده و متصل شوید.",
      ],
    },
    {
      id: "v2rayn",
      name: "v2rayN",
      feedFormat: "v2ray",
      badge: "Base64 • Xray",
      steps: [
        "نسخه macOS برنامه v2rayN را اجرا کنید و لینک Base64 زیر را در بخش Subscription اضافه و آپدیت کنید.",
      ],
    },
  ],
  linux: [
    {
      id: "hiddify",
      name: "Hiddify",
      feedFormat: "v2ray",
      badge: "پیشنهادی (Base64)",
      steps: [
        "پکیج رسمی Hiddify (AppImage یا Deb) را روی Ubuntu/Debian اجرا کنید.",
        "لینک اشتراک V2Ray را کپی کرده و در برنامه از طریق Clipboard یا URL وارد کنید.",
        "حالت System Proxy یا VPN را انتخاب کرده و متصل شوید.",
      ],
    },
    {
      id: "v2rayn",
      name: "v2rayN",
      feedFormat: "v2ray",
      badge: "Base64 • Xray",
      steps: [
        "نسخه لینوکس v2rayN با هسته Xray را باز کرده و لینک V2Ray زیر را در Subscription وارد و آپدیت کنید.",
      ],
    },
    {
      id: "clashverge",
      name: "Clash Verge Rev",
      feedFormat: "mihomo",
      badge: "Mihomo YAML",
      steps: [
        "Clash Verge Rev را باز کرده و لینک Mihomo YAML زیر را در تب Profiles وارد و Import کنید.",
      ],
    },
    {
      id: "flclash",
      name: "FlClash",
      feedFormat: "mihomo",
      badge: "Mihomo YAML",
      steps: [
        "FlClash را باز کرده و لینک Mihomo YAML زیر را در بخش Profiles اضافه کنید.",
      ],
    },
  ],
  android: [
    {
      id: "hiddify",
      name: "Hiddify",
      feedFormat: "v2ray",
      badge: "پیشنهادی (Base64)",
      deepLinkKey: "hiddify_link",
      deepLinkLabel: "افزودن خودکار به Hiddify",
      steps: [
        "اپلیکیشن Hiddify را نصب و باز کنید.",
        "روی دکمه «افزودن خودکار» بزنید یا لینک V2Ray را کپی کرده و با گزینه Add from Clipboard وارد کنید.",
        "دکمه بزرگ اتصال را لمس کنید و مجوز VPN اندروید را تأیید نمایید.",
      ],
    },
    {
      id: "v2rayng",
      name: "v2rayNG",
      feedFormat: "v2ray",
      badge: "Base64 • Xray",
      steps: [
        "اپلیکیشن v2rayNG را باز کنید و از منوی کشویی وارد Subscription group setting شوید.",
        "علامت + را بزنید، نام دلخواه وارد کنید و لینک اشتراک V2Ray زیر را در فیلد Url قرار دهید و ذخیره کنید.",
        "به صفحه اصلی برگردید، از منوی سه‌نقطه Update subscription را بزنید و سپس متصل شوید.",
      ],
    },
    {
      id: "flclash",
      name: "FlClash",
      feedFormat: "mihomo",
      badge: "Mihomo YAML",
      deepLinkKey: "clash_link",
      deepLinkLabel: "افزودن خودکار به FlClash",
      steps: [
        "FlClash را باز کنید، لینک Mihomo YAML زیر را کپی و در بخش Profiles از طریق URL اضافه کنید.",
        "پروفایل را انتخاب کرده و دکمه اتصال را لمس کنید.",
      ],
    },
    {
      id: "v2raytun",
      name: "v2RayTun",
      feedFormat: "v2ray",
      badge: "Base64",
      deepLinkKey: "v2raytun_link",
      deepLinkLabel: "افزودن خودکار به v2RayTun",
      steps: [
        "برنامه v2RayTun را نصب کنید و دکمه «افزودن خودکار» را لمس کنید (یا لینک V2Ray را دستی با گزینه Import from Clipboard وارد کنید).",
      ],
    },
  ],
  ios: [
    {
      id: "v2raytun",
      name: "v2RayTun",
      feedFormat: "v2ray",
      badge: "Base64",
      deepLinkKey: "v2raytun_link",
      deepLinkLabel: "افزودن خودکار به v2RayTun",
      steps: [
        "اپلیکیشن v2RayTun را از App Store نصب کنید.",
        "دکمه «افزودن خودکار به v2RayTun» را بزنید (در صورت باز نشدن، لینک V2Ray را کپی کرده و داخل برنامه با + → Import from Clipboard وارد کنید).",
        "یکی از سرورها را انتخاب کرده و کلید اتصال را فعال کنید.",
      ],
    },
    {
      id: "hiddify",
      name: "Hiddify",
      feedFormat: "v2ray",
      badge: "Base64",
      deepLinkKey: "hiddify_link",
      deepLinkLabel: "افزودن خودکار به Hiddify",
      steps: [
        "اپلیکیشن Hiddify را از App Store نصب کنید.",
        "دکمه «افزودن خودکار» را بزنید یا لینک V2Ray زیر را کپی و در برنامه اضافه کنید.",
        "مجوز پیکربندی VPN آیفون را تأیید کرده و متصل شوید.",
      ],
    },
  ],
};

function formatTehranDateTime(iso: string | null | undefined): string {
  if (!iso) return "نامحدود";
  try {
    return new Intl.DateTimeFormat("fa-IR", {
      timeZone: "Asia/Tehran",
      year: "numeric",
      month: "2-digit",
      day: "2-digit",
      hour: "2-digit",
      minute: "2-digit",
    }).format(new Date(iso));
  } catch {
    return iso;
  }
}

export function UserSubPage() {
  const { token } = useParams<{ token: string }>();
  const { toast } = useToast();
  const [copiedKey, setCopiedKey] = useState<string>("");
  const [showQr, setShowQr] = useState(false);
  const [platform, setPlatform] = useState<PlatformID>("android");
  const [selectedAppId, setSelectedAppId] = useState<AppID>("hiddify");

  const { data, error, isLoading, isError, refetch, isFetching } = useQuery<PublicSubInfo>({
    queryKey: ["public-sub", token],
    queryFn: async () => (await publicApi.get(`/public/sub/${token}`)).data,
    enabled: !!token,
    retry: false,
  });

  const appsForPlatform = PLATFORM_APPS[platform];
  const activeApp = useMemo(
    () => appsForPlatform.find((a) => a.id === selectedAppId) || appsForPlatform[0],
    [appsForPlatform, selectedAppId]
  );

  const handlePlatformChange = (p: PlatformID) => {
    setPlatform(p);
    setSelectedAppId(PLATFORM_APPS[p][0].id);
  };

  const handleCopy = async (text: string, key: string, label: string) => {
    const ok = await copyToClipboard(text);
    if (ok) {
      setCopiedKey(key);
      toast(label, "success");
      setTimeout(() => setCopiedKey((prev) => (prev === key ? "" : prev)), 2000);
    } else {
      toast("امکان کپی خودکار نبود؛ متن را دستی انتخاب کنید", "error");
    }
  };

  if (isLoading) {
    return <PageLoader fullScreen label="در حال دریافت اطلاعات اشتراک..." />;
  }

  // P1-09: Distinguish 404 (invalid/revoked link) from 503/network outage!
  if (isError || !data) {
    const httpStatus = axios.isAxiosError(error) ? error.response?.status : undefined;
    const isNotFound = httpStatus === 404;

    return (
      <div className="flex min-h-screen items-center justify-center p-4">
        <Card className="max-w-md w-full text-center p-7 animate-fade-in space-y-4">
          <div className="mx-auto flex justify-center">
            <AtlasLogo size={44} />
          </div>
          {isNotFound ? (
            <>
              <h2 className="text-base font-bold text-zinc-100">لینک اشتراک معتبر نیست</h2>
              <p className="text-xs text-zinc-400 leading-relaxed">
                این لینک یافت نشد، منقضی یا لغو شده است. اگر لینک خود را چرخش (Rotate) داده‌اید، از لینک جدید استفاده کنید.
              </p>
            </>
          ) : (
            <>
              <div className="mx-auto flex h-10 w-10 items-center justify-center rounded-full bg-amber-500/15 text-amber-400">
                <AlertTriangle className="h-5 w-5" />
              </div>
              <h2 className="text-base font-bold text-zinc-100">اختلال موقت در دریافت اطلاعات</h2>
              <p className="text-xs text-zinc-300 leading-relaxed">
                دریافت اطلاعات اشتراک فعلاً ممکن نیست. تنظیمات فعلی را حذف نکنید و چند دقیقه دیگر دوباره تلاش کنید.
              </p>
              <div className="flex flex-wrap items-center justify-center gap-2 pt-2">
                <Button onClick={() => refetch()} disabled={isFetching}>
                  <RefreshCw className={`h-4 w-4 ${isFetching ? "animate-spin" : ""}`} />
                  تلاش مجدد
                </Button>
                <a
                  href="/status"
                  className="inline-flex h-9 items-center gap-1.5 rounded-xl border border-white/10 px-3.5 text-xs text-zinc-300 hover:bg-white/[0.05]"
                >
                  <HelpCircle className="h-4 w-4" />
                  صفحه وضعیت محلی
                </a>
              </div>
            </>
          )}
        </Card>
      </div>
    );
  }

  const canConnect =
    (data.status === "active" || data.status === "frozen" || data.status === "pending") &&
    data.configs.length > 0;
  const usedPct =
    data.data_limit_bytes > 0
      ? Math.min(100, Math.round((data.billed_used_bytes / data.data_limit_bytes) * 100))
      : 0;
  const remainingPct = data.data_limit_bytes > 0 ? Math.max(0, 100 - usedPct) : 100;

  const radius = 52;
  const circumference = 2 * Math.PI * radius;
  const strokeOffset = circumference * (1 - remainingPct / 100);
  const ringColor = usedPct > 88 ? "#f87171" : usedPct > 70 ? "#fbbf24" : "#38bdf8";

  const statusMeta: Record<PublicSubInfo["status"], { label: string; tone: "online" | "warning" | "danger"; banner?: string }> = {
    active: { label: "فعال", tone: "online" },
    frozen: {
      label: "فعال (توقف زمان)",
      tone: "online",
      banner: "زمان اشتراک‌ها به صورت سراسری متوقف شده است؛ مصرف حجم همچنان عادی محاسبه می‌شود.",
    },
    pending: {
      label: "در حال آماده‌سازی",
      tone: "warning",
      banner: "سفارش شما ثبت شده و در حال همگام‌سازی با سرورها است. لطفاً پس از ۱ تا ۲ دقیقه دوباره صفحه را تازه‌سازی کنید.",
    },
    limited: {
      label: "اتمام حجم",
      tone: "danger",
      banner: "حجم مجاز این اشتراک به پایان رسیده است. برای ادامه استفاده اشتراک خود را تمدید کنید.",
    },
    expired: {
      label: "منقضی شده",
      tone: "danger",
      banner: "مدت زمان اعتبار این اشتراک به پایان رسیده است. پس از تمدید، همین لینک مجدداً فعال می‌شود.",
    },
    disabled: {
      label: "غیرفعال",
      tone: "danger",
      banner: "این اشتراک در حال حاضر غیرفعال است. در صورت نیاز با کد پیگیری خود به پشتیبانی پیام دهید.",
    },
    revoked: {
      label: "لغو شده",
      tone: "danger",
      banner: "این اشتراک لغو شده است.",
    },
    unavailable: {
      label: "مسیر موقتاً در دسترس نیست",
      tone: "warning",
      banner: "دریافت مسیر سالم فعلاً ممکن نیست. تنظیمات فعلی را حذف نکنید و چند دقیقه دیگر دوباره تلاش کنید.",
    },
  };

  const st = statusMeta[data.status] || statusMeta.disabled;
  const activeFeedUrl =
    activeApp.feedFormat === "mihomo"
      ? data.mihomo_sub_url || `${data.sub_url}?format=mihomo`
      : data.v2ray_sub_url || `${data.sub_url}?format=v2ray`;
  const deepLinkHref = activeApp.deepLinkKey ? data[activeApp.deepLinkKey] : undefined;

  return (
    <div className="min-h-screen px-4 py-8 sm:py-12 text-zinc-100">
      <div className="mx-auto max-w-lg space-y-4 animate-fade-in">
        {/* Header */}
        <div className="flex items-center justify-between px-1">
          <div className="flex items-center gap-3 min-w-0">
            <div className="relative shrink-0">
              <div className="absolute -inset-1.5 rounded-full bg-sky-500/15 blur-md" />
              <AtlasLogo size={40} className="relative" />
            </div>
            <div className="min-w-0">
              <h1 className="text-base font-bold text-white leading-tight truncate">{data.brand_name}</h1>
              <p className="text-xs text-zinc-400 mt-0.5 truncate">{data.name}</p>
            </div>
          </div>
          <div className="flex items-center gap-2 shrink-0">
            <StatusDot tone={st.tone} label={st.label} pulse={data.status === "active"} />
            <button
              type="button"
              onClick={() => refetch()}
              className="flex h-8 w-8 items-center justify-center rounded-lg text-zinc-400 hover:bg-white/[0.06] hover:text-white transition-colors cursor-pointer"
              title="به‌روزرسانی"
              aria-label="به‌روزرسانی اطلاعات اشتراک"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${isFetching ? "animate-spin text-sky-400" : ""}`} />
            </button>
          </div>
        </div>

        {/* Status Banner when frozen / pending / limited / expired / unavailable */}
        {st.banner && (
          <div
            className={`flex items-start gap-2.5 rounded-xl border px-3.5 py-3 text-xs leading-relaxed ${
              st.tone === "danger"
                ? "border-red-500/25 bg-red-500/10 text-red-200"
                : st.tone === "warning"
                  ? "border-amber-500/25 bg-amber-500/10 text-amber-200"
                  : "border-sky-500/25 bg-sky-500/10 text-sky-200"
            }`}
          >
            {data.time_frozen ? (
              <Snowflake className="h-4 w-4 shrink-0 mt-0.5 text-sky-400" />
            ) : (
              <ShieldAlert className="h-4 w-4 shrink-0 mt-0.5" />
            )}
            <span>{st.banner}</span>
          </div>
        )}

        {/* Usage & Plan Summary Card */}
        <Card>
          <CardContent className="p-5 sm:p-6 space-y-4">
            <div className="flex items-center gap-5 sm:gap-6">
              <div className="relative flex h-28 w-28 sm:h-32 sm:w-32 shrink-0 items-center justify-center">
                <svg className="h-full w-full -rotate-90" viewBox="0 0 120 120">
                  <circle cx="60" cy="60" r={radius} fill="none" stroke="rgba(255,255,255,0.06)" strokeWidth="8" />
                  <circle
                    cx="60"
                    cy="60"
                    r={radius}
                    fill="none"
                    stroke={ringColor}
                    strokeWidth="8"
                    strokeLinecap="round"
                    strokeDasharray={circumference}
                    strokeDashoffset={strokeOffset}
                    className="transition-all duration-700 ease-out"
                  />
                </svg>
                <div className="absolute inset-0 flex flex-col items-center justify-center text-center">
                  <span className="text-lg sm:text-xl font-bold tabular text-white" dir="ltr">
                    {data.data_limit_bytes > 0 ? `${remainingPct}%` : "∞"}
                  </span>
                  <span className="text-[11px] text-zinc-400">باقی‌مانده</span>
                </div>
              </div>

              <div className="flex-1 space-y-3 min-w-0">
                <div>
                  <div className="text-[11px] text-zinc-500">حجم باقی‌مانده</div>
                  <div className="text-lg font-bold tabular text-zinc-100 mt-0.5" dir="ltr">
                    {data.data_limit_bytes > 0 ? formatBytes(data.remaining_bytes) : "نامحدود"}
                  </div>
                  <div className="text-[11px] text-zinc-400 tabular mt-0.5" dir="ltr">
                    {formatBytes(data.billed_used_bytes)} /{" "}
                    {data.data_limit_bytes > 0 ? formatBytes(data.data_limit_bytes) : "∞"}
                  </div>
                </div>

                <div className="border-t border-white/[0.06] pt-2.5 space-y-1.5 text-xs">
                  <div className="flex items-center justify-between gap-2">
                    <span className="flex items-center gap-1.5 text-zinc-400">
                      <Clock className="h-3.5 w-3.5 text-sky-400" />
                      باقی‌مانده
                    </span>
                    <span className="font-semibold text-zinc-100 tabular">
                      {formatRemainingDays(data.expires_at)}
                    </span>
                  </div>
                  <div className="flex items-center justify-between gap-2 text-[11px] text-zinc-400">
                    <span>انقضا (تهران)</span>
                    <span className="tabular text-zinc-300" dir="ltr">
                      {formatTehranDateTime(data.expires_at)}
                    </span>
                  </div>
                </div>
              </div>
            </div>

            <div className="grid grid-cols-2 gap-2 border-t border-white/[0.06] pt-3 text-[11px]">
              <div className="rounded-lg bg-white/[0.025] px-3 py-2">
                <div className="text-zinc-500">ظرفیت پروفایل ثبت‌شده</div>
                <div className="font-semibold text-zinc-200 mt-0.5 tabular">
                  {data.max_connections || 2} پروفایل
                </div>
              </div>
              <div className="rounded-lg bg-white/[0.025] px-3 py-2">
                <div className="text-zinc-500">آخرین همگام‌سازی سرور</div>
                <div className="font-semibold text-zinc-200 mt-0.5 tabular truncate" dir="ltr">
                  {data.last_synced_at ? formatTehranDateTime(data.last_synced_at) : "—"}
                </div>
              </div>
            </div>
          </CardContent>
        </Card>

        {/* Platform & App Setup Selector — Only shown when subscription can connect */}
        {canConnect && (
          <Card>
            <CardContent className="p-5 space-y-4">
              <div className="space-y-2">
                <div className="text-xs font-semibold text-zinc-300">۱. سیستم‌عامل دستگاه خود را انتخاب کنید</div>
                <div className="grid grid-cols-5 gap-1 rounded-xl bg-zinc-950/80 p-1" role="tablist">
                  {(
                    [
                      { id: "android", label: "اندروید", icon: Smartphone },
                      { id: "ios", label: "آیفون", icon: Smartphone },
                      { id: "windows", label: "ویندوز", icon: Laptop },
                      { id: "macos", label: "مک", icon: Laptop },
                      { id: "linux", label: "لینوکس", icon: Terminal },
                    ] as const
                  ).map((p) => (
                    <button
                      key={p.id}
                      type="button"
                      role="tab"
                      aria-selected={platform === p.id}
                      onClick={() => handlePlatformChange(p.id)}
                      className={`rounded-lg py-2 text-[11px] font-medium transition-colors cursor-pointer ${
                        platform === p.id
                          ? "bg-sky-500/20 text-sky-300 shadow-sm"
                          : "text-zinc-400 hover:text-zinc-200"
                      }`}
                    >
                      {p.label}
                    </button>
                  ))}
                </div>
              </div>

              <div className="space-y-2">
                <div className="text-xs font-semibold text-zinc-300">۲. اپلیکیشن مورد نظر را انتخاب کنید</div>
                <div className="grid grid-cols-2 gap-2">
                  {appsForPlatform.map((app) => (
                    <button
                      key={app.id}
                      type="button"
                      onClick={() => setSelectedAppId(app.id)}
                      className={`flex flex-col items-start rounded-xl border px-3 py-2.5 text-right transition-all cursor-pointer ${
                        activeApp.id === app.id
                          ? "border-sky-400/50 bg-sky-500/12 text-white"
                          : "border-white/[0.07] bg-white/[0.02] text-zinc-300 hover:bg-white/[0.05]"
                      }`}
                    >
                      <span className="text-xs font-bold" dir="ltr">{app.name}</span>
                      <span className="text-[10px] text-zinc-400 mt-0.5">{app.badge}</span>
                    </button>
                  ))}
                </div>
              </div>

              {/* Primary Import Action + Copyable Format-Specific URL + QR */}
              <div className="space-y-2.5 pt-1">
                {deepLinkHref && activeApp.deepLinkLabel && (
                  <a
                    href={deepLinkHref}
                    className="flex h-11 w-full items-center justify-center gap-2 rounded-xl bg-sky-500 text-xs sm:text-sm font-semibold text-zinc-950 hover:bg-sky-400 active:scale-[0.98] transition-all shadow-[0_1px_16px_rgba(14,165,233,0.3)]"
                  >
                    <ExternalLink className="h-4 w-4" />
                    {activeApp.deepLinkLabel}
                  </a>
                )}

                <div className="rounded-xl border border-white/[0.07] bg-zinc-950/70 px-3 py-2">
                  <div className="text-[10px] text-zinc-500 mb-1">
                    لینک اشتراک ({activeApp.feedFormat === "mihomo" ? "فرمت Mihomo YAML" : "فرمت V2Ray Base64"}) — جای‌گذاری دستی:
                  </div>
                  <div className="text-[11px] font-mono text-sky-300 break-all select-all" dir="ltr">
                    {activeFeedUrl}
                  </div>
                </div>

                <div className="grid grid-cols-2 gap-2.5">
                  <Button
                    variant="outline"
                    className="h-10"
                    onClick={() => handleCopy(activeFeedUrl, "feed", `لینک ${activeApp.name} کپی شد`)}
                  >
                    {copiedKey === "feed" ? <Check className="h-4 w-4 text-emerald-400" /> : <Copy className="h-4 w-4" />}
                    {copiedKey === "feed" ? "کپی شد" : "کپی لینک اشتراک"}
                  </Button>

                  <Button variant="outline" className="h-10" onClick={() => setShowQr((v) => !v)}>
                    <QrCode className="h-4 w-4" />
                    {showQr ? "بستن QR" : "نمایش QR Code"}
                  </Button>
                </div>

                {showQr && (
                  <div className="animate-fade-in flex flex-col items-center gap-2.5 pt-2">
                    <div className="rounded-2xl bg-white p-3.5 shadow-xl">
                      <QRCodeSVG value={activeFeedUrl} size={196} />
                    </div>
                    <p className="text-[11px] text-zinc-400 text-center">
                      این کد QR مخصوص <strong className="text-zinc-200" dir="ltr">{activeApp.name}</strong> است.
                    </p>
                  </div>
                )}
              </div>

              {/* Short Persian Setup Steps */}
              <div className="border-t border-white/[0.06] pt-3 space-y-2">
                <div className="text-xs font-semibold text-zinc-300">
                  مراحل نصب برای <span dir="ltr">{activeApp.name}</span>
                </div>
                <ol className="space-y-1.5 text-xs text-zinc-400 leading-relaxed pr-4 list-decimal">
                  {activeApp.steps.map((step, i) => (
                    <li key={i}>{step}</li>
                  ))}
                </ol>
              </div>
            </CardContent>
          </Card>
        )}

        {/* Active Routes List (with warning that single-server copy loses auto-updates) */}
        {canConnect && data.configs.length > 0 && (
          <Card>
            <CardContent className="p-4 space-y-2">
              <div className="flex items-center justify-between px-1">
                <h2 className="text-xs font-semibold text-zinc-300">مسیرهای مجاز شما</h2>
                <span className="text-[11px] text-zinc-500 tabular">{data.configs.length} مسیر</span>
              </div>
              <div className="flex items-start gap-2 rounded-lg bg-amber-500/8 border border-amber-500/15 px-3 py-2 text-[11px] text-amber-200/90 leading-relaxed">
                <Info className="h-3.5 w-3.5 shrink-0 mt-0.5 text-amber-400" />
                <span>
                  کپی کردن تک‌سرور باعث از دست رفتن به‌روزرسانی خودکار مسیرها می‌شود. برای پایداری بهتر همیشه از لینک اشتراک بالا استفاده کنید.
                </span>
              </div>
              {data.configs.map((cfg, idx) => {
                const key = `cfg-${idx}`;
                const isCopied = copiedKey === key;
                return (
                  <div
                    key={cfg.listener_id || idx}
                    className="flex items-center justify-between rounded-xl bg-white/[0.025] hover:bg-white/[0.05] px-3.5 py-2.5 transition-colors"
                  >
                    <span className="text-sm font-medium text-zinc-100 truncate">{cfg.node_name}</span>
                    <button
                      type="button"
                      onClick={() => handleCopy(cfg.uri, key, `تک‌کانفیگ «${cfg.node_name}» کپی شد`)}
                      className="flex h-8 items-center gap-1.5 rounded-lg px-2.5 text-xs text-zinc-400 hover:bg-white/[0.07] hover:text-white transition-colors cursor-pointer shrink-0"
                    >
                      {isCopied ? (
                        <>
                          <Check className="h-3.5 w-3.5 text-emerald-400" />
                          <span className="text-emerald-400">کپی شد</span>
                        </>
                      ) : (
                        <>
                          <Copy className="h-3.5 w-3.5" />
                          <span>کپی</span>
                        </>
                      )}
                    </button>
                  </div>
                );
              })}
            </CardContent>
          </Card>
        )}

        {/* Privacy, Support Reference & Independent Support Channel */}
        <Card>
          <CardContent className="p-4 space-y-2.5 text-xs text-zinc-400 leading-relaxed">
            <div className="flex items-center justify-between gap-2">
              <span className="font-semibold text-zinc-300">پشتیبانی و پیگیری</span>
              {data.support_ref && (
                <button
                  type="button"
                  onClick={() => handleCopy(data.support_ref!, "supref", "کد پیگیری پشتیبانی کپی شد")}
                  className="inline-flex items-center gap-1.5 rounded-lg bg-white/[0.04] px-2.5 py-1 text-[11px] font-mono text-sky-300 hover:bg-white/[0.08] cursor-pointer"
                  dir="ltr"
                >
                  {copiedKey === "supref" ? <Check className="h-3 w-3 text-emerald-400" /> : <Copy className="h-3 w-3" />}
                  {data.support_ref}
                </button>
              )}
            </div>
            <p className="text-[11px]">
              برای دریافت راهنمایی (بدون نیاز به اشتراک‌گذاری لینک خصوصی)، تنها <strong className="text-zinc-200">کد پیگیری</strong> بالا را به پشتیبانی ارسال کنید. هرگز لینک کامل اشتراک خود را برای کسی نفرستید.
            </p>
            {(data.support_contact?.url || data.support_contact?.email) && (
              <div className="flex flex-wrap gap-2 pt-1">
                {data.support_contact.url && (
                  <a
                    href={data.support_contact.url}
                    target="_blank"
                    rel="noreferrer"
                    className="inline-flex items-center gap-1.5 rounded-lg border border-white/10 px-3 py-1.5 text-[11px] text-sky-300 hover:bg-white/[0.05]"
                  >
                    <ExternalLink className="h-3.5 w-3.5" />
                    {data.support_contact.label || "پشتیبانی آنلاین"}
                  </a>
                )}
                {data.support_contact.email && (
                  <span className="inline-flex items-center rounded-lg border border-white/10 px-3 py-1.5 text-[11px] text-zinc-300" dir="ltr">
                    {data.support_contact.email}
                  </span>
                )}
              </div>
            )}
            <p className="text-[10px] text-zinc-500 border-t border-white/[0.06] pt-2">
              ترافیک شما از طریق سرور لبه ایران با پل رمزنگاری‌شده به سرور خروجی منتقل می‌شود.
              {data.iran_direct_enabled ? " مسیریابی مستقیم سایت‌های داخلی (.ir) برای این اشتراک فعال است." : ""}
            </p>
          </CardContent>
        </Card>
      </div>
    </div>
  );
}
