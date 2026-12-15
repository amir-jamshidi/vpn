import { useQuery } from "@tanstack/react-query";
import { Activity, AlertTriangle, HardDrive, KeyRound, Server, Zap } from "lucide-react";
import { api } from "@/api/client";
import type { DashboardStats } from "@/types";
import { Badge, Card, CardContent, CardHeader, CardTitle } from "@/components/ui/primitives";
import { formatBytes } from "@/lib/utils";

export function DashboardPage() {
  const { data, isLoading } = useQuery<DashboardStats>({
    queryKey: ["dashboard-stats"],
    queryFn: async () => (await api.get("/dashboard/stats")).data,
    refetchInterval: 15000,
  });

  if (isLoading || !data) {
    return <div className="py-12 text-center text-zinc-400">در حال بارگذاری داشبورد...</div>;
  }

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h2 className="text-2xl font-bold">داشبورد وضعیت شبکه</h2>
          <p className="text-sm text-zinc-400 mt-1">
            مانیتورینگ لحظه‌ای سرورها، مصرف ترافیک و سلامت تونل‌ها (به‌روزرسانی خودکار هر ۱۵ ثانیه)
          </p>
        </div>
        {data.global_kill_switch && (
          <Badge variant="danger" className="px-4 py-1.5 text-sm">
            <AlertTriangle className="h-4 w-4" />
            خاموش‌سازی اضطراری کل شبکه فعال است!
          </Badge>
        )}
      </div>

      <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
        <Card>
          <CardHeader className="flex flex-row items-center justify-between pb-2">
            <CardTitle className="text-xs font-medium text-zinc-400">سرورهای آنلاین</CardTitle>
            <Server className="h-4 w-4 text-emerald-400" />
          </CardHeader>
          <CardContent>
            <div className="text-2xl font-bold">
              {data.online_nodes} / {data.total_nodes}
            </div>
            <p className="text-xs text-zinc-500 mt-1">
              {data.killed_nodes > 0 ? `${data.killed_nodes} سرور در حالت Kill Switch` : "همه سرویس‌ها آماده"}
            </p>
          </CardContent>
        </Card>

        <Card>
          <CardHeader className="flex flex-row items-center justify-between pb-2">
            <CardTitle className="text-xs font-medium text-zinc-400">اشتراک‌های فعال</CardTitle>
            <KeyRound className="h-4 w-4 text-sky-400" />
          </CardHeader>
          <CardContent>
            <div className="text-2xl font-bold">
              {data.active_subscriptions} / {data.total_subscriptions}
            </div>
            <p className="text-xs text-zinc-500 mt-1">تعداد کل کاربران: {data.total_users}</p>
          </CardContent>
        </Card>

        <Card>
          <CardHeader className="flex flex-row items-center justify-between pb-2">
            <CardTitle className="text-xs font-medium text-zinc-400">ترافیک محاسبه‌شده (Billed)</CardTitle>
            <HardDrive className="h-4 w-4 text-violet-400" />
          </CardHeader>
          <CardContent>
            <div className="text-2xl font-bold" dir="ltr">
              {formatBytes(data.total_billed_bytes)}
            </div>
            <p className="text-xs text-zinc-500 mt-1">
              مصرف واقعی (Raw): <span dir="ltr">{formatBytes(data.total_raw_traffic_bytes)}</span>
            </p>
          </CardContent>
        </Card>

        <Card>
          <CardHeader className="flex flex-row items-center justify-between pb-2">
            <CardTitle className="text-xs font-medium text-zinc-400">ضریب ترافیک سراسری</CardTitle>
            <Zap className="h-4 w-4 text-amber-400" />
          </CardHeader>
          <CardContent>
            <div className="text-2xl font-bold" dir="ltr">
              {data.global_multiplier}x
            </div>
            <p className="text-xs text-zinc-500 mt-1">قابل تنظیم در بخش تنظیمات</p>
          </CardContent>
        </Card>
      </div>

      <Card>
        <CardHeader className="flex flex-row items-center justify-between">
          <CardTitle className="flex items-center gap-2">
            <Activity className="h-4 w-4 text-emerald-400" />
            رویدادها و هشدارهای Health Check (آماده اتصال به تلگرام)
          </CardTitle>
        </CardHeader>
        <CardContent>
          {data.recent_alerts.length === 0 ? (
            <p className="py-6 text-center text-sm text-zinc-500">هیچ هشداری ثبت نشده است.</p>
          ) : (
            <div className="divide-y divide-zinc-800/80">
              {data.recent_alerts.map((alert) => (
                <div key={alert.id} className="flex items-center justify-between py-3 gap-4">
                  <div className="flex items-center gap-3">
                    <Badge
                      variant={
                        alert.severity === "critical"
                          ? "danger"
                          : alert.severity === "warning"
                            ? "warning"
                            : "success"
                      }
                    >
                      {alert.severity}
                    </Badge>
                    <span className="text-sm text-zinc-200">{alert.message}</span>
                  </div>
                  <span className="text-xs text-zinc-500 shrink-0" dir="ltr">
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
