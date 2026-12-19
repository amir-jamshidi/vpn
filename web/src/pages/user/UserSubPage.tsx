import { useState } from "react";
import { useParams } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { QRCodeSVG } from "qrcode.react";
import {
  Check,
  Clock,
  Copy,
  ExternalLink,
  Laptop,
  QrCode,
  RefreshCw,
  Smartphone,
} from "lucide-react";
import { api } from "@/api/client";
import type { PublicSubInfo } from "@/types";
import { AtlasLogo } from "@/components/AtlasLogo";
import { Button } from "@/components/ui/button";
import { Card, CardContent, PageLoader, StatusDot } from "@/components/ui/primitives";
import { useToast } from "@/components/ui/toast";
import { copyToClipboard, formatBytes, formatRemainingDays } from "@/lib/utils";

type GuideTab = "ios" | "android" | "windows";

export function UserSubPage() {
  const { token } = useParams<{ token: string }>();
  const { toast } = useToast();
  const [copiedKey, setCopiedKey] = useState<string>("");
  const [showQr, setShowQr] = useState(false);
  const [guideTab, setGuideTab] = useState<GuideTab>("ios");

  const { data, isLoading, isError, refetch, isFetching } = useQuery<PublicSubInfo>({
    queryKey: ["public-sub", token],
    queryFn: async () => (await api.get(`/public/sub/${token}`)).data,
    enabled: !!token,
    retry: false,
  });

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

  if (isError || !data) {
    return (
      <div className="flex min-h-screen items-center justify-center p-4">
        <Card className="max-w-sm w-full text-center p-8 animate-fade-in">
          <div className="mx-auto mb-4 flex justify-center">
            <AtlasLogo size={44} />
          </div>
          <h2 className="text-base font-bold text-zinc-100">لینک اشتراک معتبر نیست</h2>
          <p className="text-xs text-zinc-400 mt-2 leading-relaxed">
            این لینک یافت نشد یا توسط مدیر سرویس لغو شده است.
          </p>
        </Card>
      </div>
    );
  }

  const isActive = data.status === "active";
  const usedPct =
    data.data_limit_bytes > 0
      ? Math.min(100, Math.round((data.billed_used_bytes / data.data_limit_bytes) * 100))
      : 0;
  const remainingPct = data.data_limit_bytes > 0 ? Math.max(0, 100 - usedPct) : 100;

  // SVG Ring metrics
  const radius = 52;
  const circumference = 2 * Math.PI * radius;
  const strokeOffset = circumference * (1 - remainingPct / 100);
  const ringColor = usedPct > 88 ? "#f87171" : usedPct > 70 ? "#fbbf24" : "#38bdf8";

  const statusText =
    data.status === "active"
      ? "فعال"
      : data.status === "expired"
        ? "منقضی شده"
        : data.status === "limited"
          ? "اتمام حجم"
          : "غیرفعال";

  return (
    <div className="min-h-screen px-4 py-8 sm:py-12 text-zinc-100">
      <div className="mx-auto max-w-md space-y-4 animate-fade-in">
        {/* Clean Minimal Header */}
        <div className="flex items-center justify-between px-1">
          <div className="flex items-center gap-3">
            <div className="relative">
              <div className="absolute -inset-1.5 rounded-full bg-sky-500/15 blur-md" />
              <AtlasLogo size={40} className="relative" />
            </div>
            <div>
              <h1 className="text-base font-bold text-white leading-tight">{data.brand_name}</h1>
              <p className="text-xs text-zinc-400 mt-0.5">{data.name}</p>
            </div>
          </div>
          <div className="flex items-center gap-2.5">
            <StatusDot
              tone={isActive ? "online" : "danger"}
              label={statusText}
              pulse={isActive}
            />
            <button
              onClick={() => refetch()}
              className="flex h-8 w-8 items-center justify-center rounded-lg text-zinc-400 hover:bg-white/[0.06] hover:text-white transition-colors cursor-pointer"
              title="به‌روزرسانی"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${isFetching ? "animate-spin text-sky-400" : ""}`} />
            </button>
          </div>
        </div>

        {/* Hero Usage Card */}
        <Card>
          <CardContent className="p-6">
            <div className="flex items-center gap-6">
              {/* Animated Ring */}
              <div className="relative flex h-32 w-32 shrink-0 items-center justify-center">
                <svg className="h-32 w-32 -rotate-90" viewBox="0 0 120 120">
                  <circle
                    cx="60"
                    cy="60"
                    r={radius}
                    fill="none"
                    stroke="rgba(255,255,255,0.06)"
                    strokeWidth="8"
                  />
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
                  <span className="text-xl font-bold tabular text-white" dir="ltr">
                    {data.data_limit_bytes > 0 ? `${remainingPct}%` : "∞"}
                  </span>
                  <span className="text-[11px] text-zinc-400">باقی‌مانده</span>
                </div>
              </div>

              {/* Clean Stats */}
              <div className="flex-1 space-y-3.5 min-w-0">
                <div>
                  <div className="text-[11px] text-zinc-500">حجم باقی‌مانده</div>
                  <div className="text-lg font-bold tabular text-zinc-100 mt-0.5" dir="ltr">
                    {data.data_limit_bytes > 0 ? formatBytes(data.remaining_bytes) : "نامحدود"}
                  </div>
                  <div className="text-[11px] text-zinc-500 tabular mt-0.5" dir="ltr">
                    {formatBytes(data.billed_used_bytes)} از{" "}
                    {data.data_limit_bytes > 0 ? formatBytes(data.data_limit_bytes) : "∞"} مصرف شده
                  </div>
                </div>

                <div className="border-t border-white/[0.06] pt-3 flex items-center justify-between text-xs">
                  <span className="flex items-center gap-1.5 text-zinc-400">
                    <Clock className="h-3.5 w-3.5 text-sky-400" />
                    اعتبار
                  </span>
                  <span className="font-semibold text-zinc-100 tabular">
                    {formatRemainingDays(data.expires_at)}
                  </span>
                </div>
              </div>
            </div>
          </CardContent>
        </Card>

        {/* Primary Connect Actions */}
        <Card>
          <CardContent className="p-5 space-y-3">
            <a
              href={data.v2raytun_link}
              className="flex h-12 w-full items-center justify-center gap-2 rounded-xl bg-sky-500 text-sm font-semibold text-zinc-950 hover:bg-sky-400 active:scale-[0.98] transition-all shadow-[0_1px_16px_rgba(14,165,233,0.3)]"
            >
              <ExternalLink className="h-4 w-4" />
              اتصال خودکار در v2rayTun
            </a>

            <div className="grid grid-cols-2 gap-2.5">
              <Button
                variant="outline"
                className="h-10"
                onClick={() => handleCopy(data.sub_url, "sub", "لینک اشتراک کپی شد")}
              >
                {copiedKey === "sub" ? (
                  <Check className="h-4 w-4 text-emerald-400" />
                ) : (
                  <Copy className="h-4 w-4" />
                )}
                {copiedKey === "sub" ? "کپی شد" : "کپی لینک اشتراک"}
              </Button>

              <Button variant="outline" className="h-10" onClick={() => setShowQr((v) => !v)}>
                <QrCode className="h-4 w-4" />
                {showQr ? "بستن QR" : "نمایش QR Code"}
              </Button>
            </div>

            {showQr && (
              <div className="animate-fade-in flex flex-col items-center gap-3 pt-3">
                <div className="rounded-2xl bg-white p-3.5 shadow-xl">
                  <QRCodeSVG value={data.sub_url} size={196} />
                </div>
                <p className="text-[11px] text-zinc-500">
                  این کد را داخل اپلیکیشن v2rayTun یا Hiddify اسکن کنید
                </p>
              </div>
            )}
          </CardContent>
        </Card>

        {/* Active Locations List */}
        {data.configs.length > 0 && (
          <Card>
            <CardContent className="p-4 space-y-1.5">
              <div className="flex items-center justify-between px-1 pb-1.5">
                <h2 className="text-xs font-semibold text-zinc-400">سرورهای فعال شما</h2>
                <span className="text-[11px] text-zinc-500 tabular">{data.configs.length} لوکیشن</span>
              </div>
              {data.configs.map((cfg, idx) => {
                const key = `cfg-${idx}`;
                const isCopied = copiedKey === key;
                return (
                  <div
                    key={idx}
                    className="flex items-center justify-between rounded-xl bg-white/[0.025] hover:bg-white/[0.05] px-3.5 py-2.5 transition-colors"
                  >
                    <span className="text-sm font-medium text-zinc-100 truncate">{cfg.node_name}</span>
                    <button
                      onClick={() => handleCopy(cfg.uri, key, `کانفیگ «${cfg.node_name}» کپی شد`)}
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

        {/* Compact Quick Guide */}
        <Card>
          <CardContent className="p-4 space-y-3">
            <div className="flex items-center justify-between">
              <h2 className="text-xs font-semibold text-zinc-400">راهنمای سریع اتصال</h2>
              <div className="flex gap-1 rounded-lg bg-zinc-950/80 p-1">
                {(
                  [
                    { id: "ios", label: "آیفون", icon: Smartphone },
                    { id: "android", label: "اندروید", icon: Smartphone },
                    { id: "windows", label: "ویندوز", icon: Laptop },
                  ] as const
                ).map((t) => (
                  <button
                    key={t.id}
                    type="button"
                    onClick={() => setGuideTab(t.id)}
                    className={`rounded-md px-2.5 py-1 text-[11px] font-medium transition-all duration-150 cursor-pointer ${
                      guideTab === t.id
                        ? "bg-white/10 text-white shadow-sm"
                        : "text-zinc-500 hover:text-zinc-300"
                    }`}
                  >
                    {t.label}
                  </button>
                ))}
              </div>
            </div>

            <ol className="space-y-1.5 text-xs text-zinc-400 leading-relaxed pr-4 list-decimal">
              {guideTab === "ios" && (
                <>
                  <li>اپلیکیشن <strong className="text-zinc-200">v2rayTun</strong> را از App Store نصب کنید.</li>
                  <li>دکمه <strong className="text-sky-400">اتصال خودکار در v2rayTun</strong> را در بالا بزنید.</li>
                  <li>یکی از لوکیشن‌ها را انتخاب کرده و دکمه اتصال را لمس کنید.</li>
                </>
              )}
              {guideTab === "android" && (
                <>
                  <li>اپلیکیشن <strong className="text-zinc-200">v2rayTun</strong> یا <strong className="text-zinc-200">Hiddify</strong> را نصب کنید.</li>
                  <li>روی <strong className="text-sky-400">کپی لینک اشتراک</strong> بزنید و در برنامه گزینه Import from Clipboard را انتخاب کنید.</li>
                  <li>سرور دلخواه را انتخاب کرده و متصل شوید.</li>
                </>
              )}
              {guideTab === "windows" && (
                <>
                  <li>برنامه <strong className="text-zinc-200">Hiddify</strong> یا <strong className="text-zinc-200">v2rayN</strong> را نصب کنید.</li>
                  <li>لینک اشتراک را کپی کرده و در بخش Subscription (افزودن پروفایل جدید) وارد کنید.</li>
                  <li>آپدیت اشتراک را بزنید و حالت System Proxy یا TUN را فعال کنید.</li>
                </>
              )}
            </ol>
          </CardContent>
        </Card>
      </div>
    </div>
  );
}
