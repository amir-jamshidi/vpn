import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  ArrowDownLeft,
  BarChart3,
  CreditCard,
  Download,
  RefreshCw,
  Search,
  TrendingUp,
  Wallet,
} from "lucide-react";
import { api } from "@/api/client";
import { Button } from "@/components/ui/button";
import { Badge, Card, Input, PageLoader } from "@/components/ui/primitives";

type FinanceReport = {
  from: string;
  to: string;
  totals: {
    total_orders: number;
    total_amount: number;
    cash_in_orders: number;
    cash_in_amount: number;
    sub_orders: number;
    sub_amount: number;
    new_orders: number;
    new_amount: number;
    renewal_orders: number;
    renewal_amount: number;
    topup_orders: number;
    topup_amount: number;
    card_orders: number;
    card_amount: number;
    wallet_orders: number;
    wallet_amount: number;
    wallet_liability: number;
    pending_review: number;
    rejected_orders: number;
  };
  by_card: {
    card_number: string;
    card_holder: string;
    orders: number;
    sub_amount: number;
    topup_amount: number;
    amount: number;
  }[];
  by_day: { day: string; orders: number; amount: number }[];
  orders: {
    id: string;
    customer: string;
    customer_name: string;
    customer_username: string;
    days: number;
    gb: number;
    amount: number;
    renewal: boolean;
    order_kind: "subscription" | "topup" | string;
    payment_method: string;
    card_number: string;
    card_holder: string;
    paid_at: string;
  }[];
};

const fa = (n: number) => (n || 0).toLocaleString("fa-IR");
const money = (n: number) => fa(n) + " تومان";
const dateTime = (v: string) =>
  new Date(v).toLocaleString("fa-IR", {
    timeZone: "Asia/Tehran",
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
  });

const tehranYMD = (d: Date) =>
  new Intl.DateTimeFormat("en-CA", {
    timeZone: "Asia/Tehran",
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
  }).format(d);

function jalaliMonthRange(offsetMonths: number): { from: string; to: string } {
  const fmt = new Intl.DateTimeFormat("en-u-ca-persian", {
    timeZone: "Asia/Tehran",
    year: "numeric",
    month: "numeric",
    day: "numeric",
  });
  const parts = (d: Date) => {
    const p = fmt.formatToParts(d);
    return {
      y: Number(p.find((x) => x.type === "year")?.value || 0),
      m: Number(p.find((x) => x.type === "month")?.value || 0),
      day: Number(p.find((x) => x.type === "day")?.value || 1),
    };
  };
  const now = new Date();
  let cur = new Date(now.getTime() - (parts(now).day - 1) * 86400000);
  for (let i = 0; i < Math.abs(offsetMonths); i++) {
    if (offsetMonths < 0) {
      const prevEnd = new Date(cur.getTime() - 86400000);
      cur = new Date(prevEnd.getTime() - (parts(prevEnd).day - 1) * 86400000);
    }
  }
  const start = new Date(cur);
  const startMonth = parts(start).m;
  let end = new Date(start);
  while (parts(new Date(end.getTime() + 86400000)).m === startMonth) {
    end = new Date(end.getTime() + 86400000);
  }
  return { from: tehranYMD(start), to: tehranYMD(end) };
}

const methodLabel: Record<string, string> = {
  card: "کارت‌به‌کارت",
  wallet: "کیف پول",
};

function orderTypeLabel(o: FinanceReport["orders"][number]) {
  if (o.order_kind === "topup") return "شارژ کیف پول";
  return o.renewal ? "تمدید اشتراک" : "خرید جدید";
}

function downloadCSV(report: FinanceReport) {
  const esc = (v: string | number) => `"${String(v).replace(/"/g, '""')}"`;
  const headers = [
    "شماره سفارش",
    "تاریخ تأیید",
    "شناسه تلگرام",
    "نام کاربر",
    "نام کاربری",
    "نوع تراکنش",
    "مدت (روز)",
    "حجم (گیگابایت)",
    "روش پرداخت",
    "شماره کارت",
    "صاحب کارت",
    "مبلغ (تومان)",
  ];
  const lines = [
    headers.map(esc).join(","),
    ...report.orders.map((o) =>
      [
        o.id,
        dateTime(o.paid_at),
        o.customer,
        o.customer_name,
        o.customer_username ? "@" + o.customer_username : "",
        orderTypeLabel(o),
        o.order_kind === "topup" ? "-" : o.days,
        o.order_kind === "topup" ? "-" : o.gb,
        methodLabel[o.payment_method] || o.payment_method,
        o.card_number,
        o.card_holder,
        o.amount,
      ]
        .map(esc)
        .join(","),
    ),
  ];
  const blob = new Blob(["\uFEFF" + lines.join("\r\n")], { type: "text/csv;charset=utf-8;" });
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  const suffix = report.from || report.to ? `${report.from || "start"}_to_${report.to || "now"}` : "all";
  a.download = `atlasvpn-finance-${suffix}.csv`;
  a.click();
  URL.revokeObjectURL(url);
}

export function FinancePage() {
  const init = useMemo(() => jalaliMonthRange(0), []);
  const [from, setFrom] = useState(init.from);
  const [to, setTo] = useState(init.to);
  const [kindFilter, setKindFilter] = useState<"all" | "new" | "renewal" | "topup">("all");
  const [q, setQ] = useState("");

  const query = useQuery({
    queryKey: ["finance-report", from, to],
    queryFn: async (): Promise<FinanceReport> => {
      const { data } = await api.get("/telegram", { params: { section: "report", from, to } });
      return data.report;
    },
    gcTime: 0,
    retry: false,
  });

  if (query.isError) {
    return (
      <Card className="p-6 space-y-3">
        <p className="text-sm text-zinc-300">دریافت گزارش مالی ممکن نشد. دسترسی مدیر اصلی را بررسی کنید.</p>
        <Button size="sm" onClick={() => query.refetch()}>
          تلاش مجدد
        </Button>
      </Card>
    );
  }

  if (!query.data) return <PageLoader label="در حال محاسبه گزارش مالی..." />;

  const r = query.data;
  const t = r.totals;
  const aov = t.total_orders > 0 ? Math.round(t.total_amount / t.total_orders) : 0;
  const maxDayAmount = Math.max(1, ...r.by_day.map((d) => d.amount));

  const filteredOrders = r.orders.filter((o) => {
    if (kindFilter === "topup" && o.order_kind !== "topup") return false;
    if (kindFilter === "new" && (o.order_kind === "topup" || o.renewal)) return false;
    if (kindFilter === "renewal" && (o.order_kind === "topup" || !o.renewal)) return false;
    if (q.trim()) {
      const needle = q.trim().toLowerCase();
      const hay = `${o.id} ${o.customer} ${o.customer_name} ${o.customer_username} ${o.card_number} ${o.card_holder}`.toLowerCase();
      if (!hay.includes(needle)) return false;
    }
    return true;
  });

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div className="space-y-1">
          <h1 className="text-xl font-bold flex items-center gap-2">
            <BarChart3 className="h-5 w-5 text-emerald-400" />
            مالی و حسابداری
          </h1>
          <p className="text-xs text-zinc-400">
            گزارش دقیق ورودی نقدی کارت‌ها، فروش اشتراک‌ها، شارژ کیف پول و خروجی اکسل
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button size="icon" variant="outline" aria-label="تازه‌سازی" onClick={() => query.refetch()}>
            <RefreshCw className={`h-4 w-4 ${query.isFetching ? "animate-spin" : ""}`} />
          </Button>
          <Button size="sm" disabled={r.orders.length === 0} onClick={() => downloadCSV(r)}>
            <Download className="h-4 w-4" />
            دانلود اکسل (CSV)
          </Button>
        </div>
      </div>

      {/* Period Filter Bar */}
      <Card className="p-4">
        <div className="flex flex-wrap items-end justify-between gap-3">
          <div className="flex flex-wrap items-center gap-1.5">
            <Button
              size="sm"
              variant="outline"
              onClick={() => {
                const today = tehranYMD(new Date());
                setFrom(today);
                setTo(today);
              }}
            >
              امروز
            </Button>
            <Button
              size="sm"
              variant="outline"
              onClick={() => {
                const now = new Date();
                setFrom(tehranYMD(new Date(now.getTime() - 6 * 86400000)));
                setTo(tehranYMD(now));
              }}
            >
              ۷ روز اخیر
            </Button>
            <Button
              size="sm"
              variant="outline"
              onClick={() => {
                const m = jalaliMonthRange(0);
                setFrom(m.from);
                setTo(m.to);
              }}
            >
              ماه جاری
            </Button>
            <Button
              size="sm"
              variant="outline"
              onClick={() => {
                const m = jalaliMonthRange(-1);
                setFrom(m.from);
                setTo(m.to);
              }}
            >
              ماه گذشته
            </Button>
            <Button
              size="sm"
              variant="outline"
              onClick={() => {
                const now = new Date();
                setFrom(tehranYMD(new Date(now.getTime() - 29 * 86400000)));
                setTo(tehranYMD(now));
              }}
            >
              ۳۰ روز اخیر
            </Button>
            <Button
              size="sm"
              variant="outline"
              onClick={() => {
                setFrom("");
                setTo("");
              }}
            >
              کل دوره
            </Button>
          </div>

          <div className="flex flex-wrap items-end gap-2">
            <label className="space-y-1 text-[11px] text-zinc-400">
              <span className="block">از تاریخ (میلادی)</span>
              <Input
                type="date"
                dir="ltr"
                value={from}
                onChange={(e) => setFrom(e.target.value)}
                className="h-9 w-36 text-xs"
              />
            </label>
            <label className="space-y-1 text-[11px] text-zinc-400">
              <span className="block">تا تاریخ (میلادی)</span>
              <Input
                type="date"
                dir="ltr"
                value={to}
                onChange={(e) => setTo(e.target.value)}
                className="h-9 w-36 text-xs"
              />
            </label>
          </div>
        </div>
      </Card>

      {/* Primary KPI Grid */}
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
        <Card className="p-5 space-y-2">
          <div className="flex items-center justify-between text-xs text-zinc-400">
            <span>کل ورودی نقدی به کارت‌ها</span>
            <ArrowDownLeft className="h-4 w-4 text-emerald-400" />
          </div>
          <div className="text-xl font-bold text-emerald-400 tabular">{money(t.cash_in_amount)}</div>
          <p className="text-xs text-zinc-400">
            {fa(t.cash_in_orders)} واریز بانکی تأییدشده (خرید + تمدید + شارژ)
          </p>
        </Card>

        <Card className="p-5 space-y-2">
          <div className="flex items-center justify-between text-xs text-zinc-400">
            <span>فروش اشتراک‌ها</span>
            <TrendingUp className="h-4 w-4 text-sky-400" />
          </div>
          <div className="text-xl font-bold text-sky-400 tabular">{money(t.sub_amount)}</div>
          <p className="text-xs text-zinc-400">
            خرید جدید: {fa(t.new_orders)} • تمدید: {fa(t.renewal_orders)} (از کیف پول: {money(t.wallet_amount)})
          </p>
        </Card>

        <Card className="p-5 space-y-2">
          <div className="flex items-center justify-between text-xs text-zinc-400">
            <span>شارژ کیف پول و موجودی کاربران</span>
            <Wallet className="h-4 w-4 text-cyan-400" />
          </div>
          <div className="text-xl font-bold text-cyan-300 tabular">{money(t.topup_amount)}</div>
          <p className="text-xs text-zinc-400">
            {fa(t.topup_orders)} شارژ • کل موجودی فعلی کاربران: <strong className="text-zinc-200">{money(t.wallet_liability)}</strong>
          </p>
        </Card>

        <Card className="p-5 space-y-2">
          <div className="flex items-center justify-between text-xs text-zinc-400">
            <span>میانگین هر تراکنش</span>
            <CreditCard className="h-4 w-4 text-amber-400" />
          </div>
          <div className="text-xl font-bold text-zinc-100 tabular">{money(aov)}</div>
          <p className="text-xs text-zinc-400">
            در انتظار تأیید: {fa(t.pending_review)} • ردشده در بازه: {fa(t.rejected_orders)}
          </p>
        </Card>
      </div>

      {/* Per-Card Breakdown & Daily Chart */}
      <div className="grid grid-cols-1 gap-5 lg:grid-cols-2">
        <Card className="p-5 space-y-4">
          <h2 className="text-sm font-bold text-zinc-100 flex items-center gap-2">
            <CreditCard className="h-4 w-4 text-sky-400" />
            تفکیک واریزی به هر شماره کارت
          </h2>
          {r.by_card.length === 0 ? (
            <p className="py-8 text-center text-xs text-zinc-400">در این بازه واریز کارتی ثبت نشده است.</p>
          ) : (
            <div className="divide-y divide-white/[0.07]">
              {r.by_card.map((c) => {
                const denom = t.cash_in_amount || 1;
                const pct = Math.min(100, Math.round((c.amount / denom) * 100));
                return (
                  <div key={c.card_number + c.card_holder} className="py-3.5 first:pt-0 last:pb-0 space-y-2">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div>
                        <div className="font-semibold text-zinc-100 text-sm">{c.card_holder}</div>
                        <div dir="ltr" className="tabular text-xs text-zinc-400">
                          {c.card_number.length === 16
                            ? c.card_number.replace(/(.{4})/g, "$1 ").trim()
                            : c.card_number}
                        </div>
                      </div>
                      <div className="text-left">
                        <div className="font-bold text-emerald-400 tabular text-sm">{money(c.amount)}</div>
                        <div className="text-[11px] text-zinc-400">
                          {fa(c.orders)} واریز • سهم {fa(pct)}٪
                        </div>
                      </div>
                    </div>
                    <div className="flex flex-wrap gap-3 text-[11px] text-zinc-400">
                      <span>خرید/تمدید اشتراک: <strong className="text-zinc-200">{money(c.sub_amount)}</strong></span>
                      <span>شارژ کیف پول: <strong className="text-zinc-200">{money(c.topup_amount)}</strong></span>
                    </div>
                    <div className="h-1.5 w-full overflow-hidden rounded-full bg-white/[0.06]">
                      <div className="h-full rounded-full bg-sky-500/80" style={{ width: `${pct}%` }} />
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </Card>

        <Card className="p-5 space-y-4">
          <h2 className="text-sm font-bold text-zinc-100 flex items-center gap-2">
            <TrendingUp className="h-4 w-4 text-emerald-400" />
            عملکرد روزانه
          </h2>
          {r.by_day.length === 0 ? (
            <p className="py-8 text-center text-xs text-zinc-400">در این بازه فروشی ثبت نشده است.</p>
          ) : (
            <div className="max-h-80 overflow-y-auto space-y-3 pl-1">
              {r.by_day.map((d) => {
                const pct = Math.max(4, Math.round((d.amount / maxDayAmount) * 100));
                return (
                  <div key={d.day} className="space-y-1">
                    <div className="flex items-center justify-between text-xs">
                      <span className="text-zinc-300">
                        {new Date(d.day + "T12:00:00+03:30").toLocaleDateString("fa-IR", {
                          timeZone: "Asia/Tehran",
                          year: "numeric",
                          month: "long",
                          day: "numeric",
                        })}
                      </span>
                      <span className="text-zinc-400">
                        {fa(d.orders)} تراکنش • <strong className="text-zinc-100 tabular">{money(d.amount)}</strong>
                      </span>
                    </div>
                    <div className="h-1.5 w-full overflow-hidden rounded-full bg-white/[0.06]">
                      <div className="h-full rounded-full bg-emerald-500/75" style={{ width: `${pct}%` }} />
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </Card>
      </div>

      {/* Detailed Orders Table */}
      <Card className="p-5 space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <h2 className="text-sm font-bold text-zinc-100">
            ریز تراکنش‌های تأییدشده ({fa(filteredOrders.length)} مورد)
          </h2>
          <div className="flex flex-wrap items-center gap-2">
            <div className="relative">
              <Search className="pointer-events-none absolute right-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-zinc-500" />
              <Input
                value={q}
                onChange={(e) => setQ(e.target.value)}
                placeholder="جستجو کاربر، کارت یا شماره سفارش..."
                className="h-9 w-56 pr-8 text-xs"
              />
            </div>
            {(
              [
                ["all", "همه"],
                ["new", "خرید جدید"],
                ["renewal", "تمدید"],
                ["topup", "شارژ کیف پول"],
              ] as const
            ).map(([k, label]) => (
              <Button
                key={k}
                size="sm"
                variant={kindFilter === k ? "default" : "outline"}
                onClick={() => setKindFilter(k)}
              >
                {label}
              </Button>
            ))}
          </div>
        </div>

        {filteredOrders.length === 0 ? (
          <p className="py-8 text-center text-xs text-zinc-400">تراکنشی با این فیلتر پیدا نشد.</p>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full text-right text-xs">
              <thead>
                <tr className="border-b border-white/[0.08] text-zinc-400">
                  <th className="py-2.5 px-2 font-medium">#</th>
                  <th className="py-2.5 px-2 font-medium">تاریخ تأیید</th>
                  <th className="py-2.5 px-2 font-medium">کاربر</th>
                  <th className="py-2.5 px-2 font-medium">نوع / شرح</th>
                  <th className="py-2.5 px-2 font-medium">روش / کارت</th>
                  <th className="py-2.5 px-2 font-medium text-left">مبلغ</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-white/[0.05]">
                {filteredOrders.map((o) => (
                  <tr key={o.id} className="hover:bg-white/[0.02]">
                    <td className="py-3 px-2 tabular text-zinc-400" dir="ltr">
                      #{o.id}
                    </td>
                    <td className="py-3 px-2 text-zinc-300 whitespace-nowrap">{dateTime(o.paid_at)}</td>
                    <td className="py-3 px-2">
                      <div className="font-medium text-zinc-100">{o.customer_name || "—"}</div>
                      <div dir="ltr" className="tabular text-[11px] text-zinc-400">
                        {o.customer} {o.customer_username && `@${o.customer_username}`}
                      </div>
                    </td>
                    <td className="py-3 px-2">
                      <Badge variant={o.order_kind === "topup" ? "secondary" : o.renewal ? "warning" : "success"}>
                        {orderTypeLabel(o)}
                      </Badge>
                      {o.order_kind !== "topup" && (
                        <div className="mt-1 text-[11px] text-zinc-400">
                          {fa(o.days)} روز • {fa(o.gb)} گیگابایت
                        </div>
                      )}
                    </td>
                    <td className="py-3 px-2">
                      <div className="text-zinc-200">{methodLabel[o.payment_method] || o.payment_method}</div>
                      {o.card_number && (
                        <div className="text-[11px] text-zinc-400">
                          {o.card_holder}{" "}
                          <span dir="ltr" className="tabular">
                            (*{o.card_number.slice(-4)})
                          </span>
                        </div>
                      )}
                    </td>
                    <td className="py-3 px-2 text-left font-bold text-emerald-400 tabular whitespace-nowrap">
                      {money(o.amount)}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Card>
    </div>
  );
}
