import { useState } from "react";
import { useParams } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { QRCodeSVG } from "qrcode.react";
import { Check, Clock, Copy, Database, ExternalLink, ShieldCheck } from "lucide-react";
import { api } from "@/api/client";
import type { PublicSubInfo } from "@/types";
import { Button } from "@/components/ui/button";
import { Badge, Card, CardContent } from "@/components/ui/primitives";
import { formatBytes, formatRemainingDays } from "@/lib/utils";

export function UserSubPage() {
  const { token } = useParams<{ token: string }>();
  const [copied, setCopied] = useState(false);

  const { data, isLoading, isError } = useQuery<PublicSubInfo>({
    queryKey: ["public-sub", token],
    queryFn: async () => (await api.get(`/public/sub/${token}`)).data,
    enabled: !!token,
    retry: false,
  });

  const copySub = () => {
    if (!data) return;
    navigator.clipboard.writeText(data.sub_url);
    setCopied(true);
    setTimeout(() => setCopied(false), 2000);
  };

  if (isLoading) {
    return (
      <div className="flex min-h-screen items-center justify-center bg-zinc-950 text-zinc-400">
        در حال بارگذاری اطلاعات اشتراک...
      </div>
    );
  }

  if (isError || !data) {
    return (
      <div className="flex min-h-screen items-center justify-center bg-zinc-950 p-4">
        <Card className="max-w-md w-full text-center p-8">
          <h2 className="text-lg font-bold text-red-400">لینک اشتراک یافت نشد</h2>
          <p className="text-sm text-zinc-400 mt-2">
            لینک وارد شده معتبر نیست یا توسط مدیر سیستم لغو شده است.
          </p>
        </Card>
      </div>
    );
  }

  const pct =
    data.data_limit_bytes > 0
      ? Math.min(100, Math.round((data.billed_used_bytes / data.data_limit_bytes) * 100))
      : 0;

  const isActive = data.status === "active";

  return (
    <div className="min-h-screen bg-zinc-950 px-4 py-10 text-zinc-100">
      <div className="mx-auto max-w-lg space-y-5">
        <div className="flex items-center justify-between">
          <div className="flex items-center gap-3">
            <div className="flex h-11 w-11 items-center justify-center rounded-2xl bg-emerald-500/15 text-emerald-400 border border-emerald-500/30">
              <ShieldCheck className="h-6 w-6" />
            </div>
            <div>
              <h1 className="text-lg font-bold">{data.brand_name}</h1>
              <p className="text-xs text-zinc-400">{data.name}</p>
            </div>
          </div>
          <Badge variant={isActive ? "success" : "danger"}>
            {isActive ? "فعال" : data.status === "expired" ? "منقضی شده" : data.status === "limited" ? "اتمام حجم" : "غیرفعال"}
          </Badge>
        </div>

        <Card>
          <CardContent className="p-5 space-y-5">
            <div className="space-y-2">
              <div className="flex items-center justify-between text-sm">
                <span className="flex items-center gap-1.5 text-zinc-400">
                  <Database className="h-4 w-4 text-emerald-400" />
                  حجم مصرفی
                </span>
                <span className="font-mono font-semibold" dir="ltr">
                  {formatBytes(data.billed_used_bytes)} /{" "}
                  {data.data_limit_bytes > 0 ? formatBytes(data.data_limit_bytes) : "نامحدود"}
                </span>
              </div>
              {data.data_limit_bytes > 0 && (
                <>
                  <div className="h-2.5 w-full rounded-full bg-zinc-800 overflow-hidden">
                    <div
                      className={`h-full rounded-full transition-all ${pct > 85 ? "bg-red-500" : "bg-emerald-500"}`}
                      style={{ width: `${pct}%` }}
                    />
                  </div>
                  <div className="flex justify-between text-xs text-zinc-500">
                    <span>{pct}% مصرف شده</span>
                    <span>
                      باقی‌مانده: <strong className="text-zinc-300" dir="ltr">{formatBytes(data.remaining_bytes)}</strong>
                    </span>
                  </div>
                </>
              )}
            </div>

            <div className="flex items-center justify-between rounded-xl bg-zinc-950/70 px-4 py-3 text-sm">
              <span className="flex items-center gap-2 text-zinc-400">
                <Clock className="h-4 w-4 text-sky-400" />
                زمان باقی‌مانده
              </span>
              <span className="font-semibold text-zinc-100">{formatRemainingDays(data.expires_at)}</span>
            </div>
          </CardContent>
        </Card>

        <Card>
          <CardContent className="p-6 flex flex-col items-center space-y-5">
            <div className="rounded-2xl bg-white p-4 shadow-lg">
              <QRCodeSVG value={data.sub_url} size={210} />
            </div>

            <div className="w-full space-y-2.5">
              <a
                href={data.v2raytun_link}
                className="flex h-11 w-full items-center justify-center gap-2 rounded-xl bg-emerald-600 text-sm font-semibold text-white hover:bg-emerald-500 transition-colors"
              >
                <ExternalLink className="h-4 w-4" />
                افزودن خودکار به v2rayTun
              </a>

              <Button variant="outline" className="w-full h-11" onClick={copySub}>
                {copied ? <Check className="h-4 w-4 text-emerald-400" /> : <Copy className="h-4 w-4" />}
                {copied ? "لینک اشتراک کپی شد!" : "کپی لینک اشتراک (Subscription URL)"}
              </Button>
            </div>

            <div className="w-full rounded-xl bg-zinc-950 p-3 text-[11px] font-mono text-zinc-400 break-all" dir="ltr">
              {data.sub_url}
            </div>
          </CardContent>
        </Card>

        {data.configs.length > 0 && (
          <Card>
            <CardContent className="p-4 space-y-2">
              <h3 className="text-xs font-semibold text-zinc-400 mb-2">سرورهای فعال در اشتراک شما</h3>
              {data.configs.map((cfg, idx) => (
                <div
                  key={idx}
                  className="flex items-center justify-between rounded-lg bg-zinc-950/70 px-3 py-2.5 text-xs"
                >
                  <div>
                    <span className="font-medium text-zinc-200">{cfg.node_name}</span>
                    <span className="mr-2 text-zinc-500">({cfg.region})</span>
                  </div>
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={() => navigator.clipboard.writeText(cfg.uri)}
                  >
                    <Copy className="h-3.5 w-3.5" />
                    کپی کانفیگ
                  </Button>
                </div>
              ))}
            </CardContent>
          </Card>
        )}
      </div>
    </div>
  );
}
