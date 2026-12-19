import { useState } from "react";
import { Link } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { Activity, AlertTriangle, HardDrive, KeyRound, PauseCircle, Server, TrendingUp, Zap } from "lucide-react";
import { api } from "@/api/client";
import type { DashboardStats, TrafficChartPoint } from "@/types";
import { Card, CardContent, CardHeader, CardTitle, PageLoader, StatusDot } from "@/components/ui/primitives";
import { formatBytes } from "@/lib/utils";

function TrafficAreaChart({ points }: { points: TrafficChartPoint[] }) {
  const [hovered, setHovered] = useState<number | null>(null);
  const w = 640;
  const h = 180;
  const padX = 16;
  const padY = 20;

  const maxVal = Math.max(...points.map((p) => p.billed_bytes), 1);
  const coords = points.map((p, idx) => {
    const x =
      points.length === 1
        ? w / 2
        : padX + (idx / (points.length - 1)) * (w - padX * 2);
    const y = h - padY - (p.billed_bytes / maxVal) * (h - padY * 2);
    return { x, y, point: p };
  });

  const linePath = coords
    .map((c, i) => `${i === 0 ? "M" : "L"} ${c.x.toFixed(1)} ${c.y.toFixed(1)}`)
    .join(" ");

  const areaPath =
    coords.length > 0
      ? `${linePath} L ${coords[coords.length - 1].x.toFixed(1)} ${h - padY} L ${coords[0].x.toFixed(1)} ${h - padY} Z`
      : "";

  const activePoint = hovered !== null ? coords[hovered] : null;

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between text-xs text-zinc-400">
        <span>
          {activePoint ? (
            <>
              تاریخ <strong className="text-zinc-200 tabular" dir="ltr">{activePoint.point.date}</strong>:{" "}
              <strong className="text-sky-400 tabular" dir="ltr">{formatBytes(activePoint.point.billed_bytes)}</strong>{" "}
              <span className="text-zinc-500">(خام: {formatBytes(activePoint.point.raw_bytes)})</span>
            </>
          ) : (
            "مجموع ترافیک ۷ روز اخیر (برای جزئیات روی نقاط بروید)"
          )}
        </span>
        <span className="text-zinc-500 tabular" dir="ltr">
          حداکثر: {formatBytes(maxVal)}
        </span>
      </div>

      <div className="relative w-full">
        <svg viewBox={`0 0 ${w} ${h}`} className="w-full h-44 overflow-visible">
          <defs>
            <linearGradient id="trafficFill" x1="0" y1="0" x2="0" y2="1">
              <stop offset="0%" stopColor="#38bdf8" stopOpacity="0.28" />
              <stop offset="100%" stopColor="#38bdf8" stopOpacity="0.0" />
            </linearGradient>
          </defs>

          {[0.25, 0.5, 0.75, 1].map((g) => {
            const y = h - padY - g * (h - padY * 2);
            return (
              <line
                key={g}
                x1={padX}
                y1={y}
                x2={w - padX}
                y2={y}
                stroke="rgba(255,255,255,0.04)"
                strokeDasharray="4 4"
              />
            );
          })}

          {areaPath && <path d={areaPath} fill="url(#trafficFill)" />}
          {linePath && (
            <path
              d={linePath}
              fill="none"
              stroke="#38bdf8"
              strokeWidth="2.5"
              strokeLinecap="round"
              strokeLinejoin="round"
            />
          )}

          {activePoint && (
            <line
              x1={activePoint.x}
              y1={padY}
              x2={activePoint.x}
              y2={h - padY}
              stroke="rgba(56, 189, 248, 0.35)"
              strokeDasharray="3 3"
            />
          )}

          {coords.map((c, idx) => (
            <g
              key={c.point.date}
              onMouseEnter={() => setHovered(idx)}
              onMouseLeave={() => setHovered(null)}
              className="cursor-pointer"
            >
              <circle cx={c.x} cy={c.y} r="16" fill="transparent" />
              {hovered === idx && (
                <circle cx={c.x} cy={c.y} r="9" fill="rgba(56, 189, 248, 0.16)" />
              )}
              <circle
                cx={c.x}
                cy={c.y}
                r={hovered === idx ? 5 : 3.2}
                fill={hovered === idx ? "#38bdf8" : "#09090b"}
                stroke="#38bdf8"
                strokeWidth="2"
                className="transition-all duration-150"
              />
            </g>
          ))}
        </svg>

        <div className="mt-1 flex justify-between px-2 text-[11px] text-zinc-500 tabular" dir="ltr">
          {points.map((p) => (
            <span key={p.date}>{p.date.slice(5)}</span>
          ))}
        </div>
      </div>
    </div>
  );
}

export function DashboardPage() {
  const { data, isLoading } = useQuery<DashboardStats>({
    queryKey: ["dashboard-stats"],
    queryFn: async () => (await api.get("/dashboard/stats")).data,
    refetchInterval: 15000,
  });

  const { data: chartPoints = [] } = useQuery<TrafficChartPoint[]>({
    queryKey: ["dashboard-traffic-chart"],
    queryFn: async () => (await api.get("/dashboard/traffic-chart")).data,
    refetchInterval: 60000,
  });

  if (isLoading || !data) {
    return <PageLoader label="در حال بارگذاری داشبورد..." />;
  }

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h2 className="text-xl font-bold text-white">داشبورد وضعیت شبکه</h2>
          <p className="text-xs text-zinc-500 mt-1">به‌روزرسانی خودکار هر ۱۵ ثانیه</p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {data.global_kill_switch && (
            <Link
              to="/settings"
              className="flex items-center gap-2 rounded-xl border border-red-500/30 bg-red-500/10 px-4 py-2 text-xs font-semibold text-red-400 hover:bg-red-500/15 transition-colors"
            >
              <AlertTriangle className="h-4 w-4" />
              خاموش‌سازی اضطراری کل شبکه فعال است
            </Link>
          )}
          {data.time_frozen && (
            <Link
              to="/subscriptions"
              className="flex items-center gap-2 rounded-xl border border-amber-500/30 bg-amber-500/10 px-4 py-2 text-xs font-semibold text-amber-300 hover:bg-amber-500/15 transition-colors"
            >
              <PauseCircle className="h-4 w-4 text-amber-400" />
              زمان اشتراک‌ها در حالت توقف (Freeze) است
            </Link>
          )}
        </div>
      </div>

      {/* Minimal KPI Grid */}
      <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
        <Card className="hover:border-white/[0.13]">
          <CardContent className="p-5">
            <div className="flex items-center justify-between text-xs text-zinc-400">
              <span>سرورهای آنلاین</span>
              <span className="flex h-7 w-7 items-center justify-center rounded-lg bg-emerald-500/10">
                <Server className="h-4 w-4 text-emerald-400" />
              </span>
            </div>
            <div className="mt-3 text-2xl font-bold tabular text-white">
              {data.online_nodes} <span className="text-sm font-normal text-zinc-500">/ {data.total_nodes}</span>
            </div>
            <p className="text-[11px] text-zinc-500 mt-1.5">
              {data.killed_nodes > 0 ? `${data.killed_nodes} سرور در حالت اضطراری` : "همه سرویس‌ها آماده"}
            </p>
          </CardContent>
        </Card>

        <Card className="hover:border-white/[0.13]">
          <CardContent className="p-5">
            <div className="flex items-center justify-between text-xs text-zinc-400">
              <span>اشتراک‌های فعال</span>
              <span className="flex h-7 w-7 items-center justify-center rounded-lg bg-sky-500/10">
                <KeyRound className="h-4 w-4 text-sky-400" />
              </span>
            </div>
            <div className="mt-3 text-2xl font-bold tabular text-white">
              {data.active_subscriptions}{" "}
              <span className="text-sm font-normal text-zinc-500">/ {data.total_subscriptions}</span>
            </div>
            <p className="text-[11px] text-zinc-500 mt-1.5">تعداد کاربران: {data.total_users}</p>
          </CardContent>
        </Card>

        <Card className="hover:border-white/[0.13]">
          <CardContent className="p-5">
            <div className="flex items-center justify-between text-xs text-zinc-400">
              <span>ترافیک سرورها (غیرقابل ریست)</span>
              <span className="flex h-7 w-7 items-center justify-center rounded-lg bg-cyan-500/10">
                <HardDrive className="h-4 w-4 text-cyan-400" />
              </span>
            </div>
            <div className="mt-3 text-2xl font-bold tabular text-white" dir="ltr">
              {formatBytes(data.iran_total_traffic_bytes || data.total_raw_traffic_bytes)}
            </div>
            <p className="text-[11px] text-zinc-500 mt-1.5 flex items-center gap-2">
              <span>ایران: <strong className="text-zinc-300 tabular" dir="ltr">{formatBytes(data.iran_total_traffic_bytes)}</strong></span>
              <span>•</span>
              <span>خارج: <strong className="text-sky-400 tabular" dir="ltr">{formatBytes(data.foreign_total_traffic_bytes)}</strong></span>
            </p>
          </CardContent>
        </Card>

        <Card className="hover:border-white/[0.13]">
          <CardContent className="p-5">
            <div className="flex items-center justify-between text-xs text-zinc-400">
              <span>ضریب ترافیک سراسری</span>
              <span className="flex h-7 w-7 items-center justify-center rounded-lg bg-amber-500/10">
                <Zap className="h-4 w-4 text-amber-400" />
              </span>
            </div>
            <div className="mt-3 text-2xl font-bold tabular text-white" dir="ltr">
              {data.global_multiplier}x
            </div>
            <p className="text-[11px] text-zinc-500 mt-1.5">قابل تغییر از بخش تنظیمات</p>
          </CardContent>
        </Card>
      </div>

      {/* 7-Day Traffic Chart */}
      <Card>
        <CardHeader className="pb-2">
          <CardTitle className="flex items-center gap-2">
            <TrendingUp className="h-4 w-4 text-sky-400" />
            نمودار مصرف ۷ روز اخیر
          </CardTitle>
        </CardHeader>
        <CardContent>
          {chartPoints.length > 0 ? (
            <TrafficAreaChart points={chartPoints} />
          ) : (
            <p className="py-10 text-center text-xs text-zinc-500">هنوز دیتای ترافیکی ثبت نشده است.</p>
          )}
        </CardContent>
      </Card>

      {/* Clean Health Check & Alerts Timeline */}
      <Card>
        <CardHeader className="pb-2">
          <CardTitle className="flex items-center gap-2">
            <Activity className="h-4 w-4 text-emerald-400" />
            رویدادها و هشدارهای سیستم
          </CardTitle>
        </CardHeader>
        <CardContent>
          {data.recent_alerts.length === 0 ? (
            <p className="py-8 text-center text-xs text-zinc-500">هیچ هشداری ثبت نشده است.</p>
          ) : (
            <div className="divide-y divide-white/[0.05]">
              {data.recent_alerts.map((alert) => (
                <div
                  key={alert.id}
                  className="flex items-center justify-between rounded-lg px-2 py-3 gap-4 hover:bg-white/[0.025] transition-colors"
                >
                  <div className="flex items-center gap-3 min-w-0">
                    <StatusDot
                      tone={
                        alert.severity === "critical"
                          ? "danger"
                          : alert.severity === "warning"
                            ? "warning"
                            : "online"
                      }
                    />
                    <span className="text-xs sm:text-sm text-zinc-200 truncate">{alert.message}</span>
                  </div>
                  <span className="text-[11px] text-zinc-500 shrink-0 tabular" dir="ltr">
                    {new Date(alert.created_at).toLocaleString("fa-IR")}
                  </span>
                </div>
              ))}
            </div>
          )}
        </CardContent>
      </Card>
    </div>
  );
}
