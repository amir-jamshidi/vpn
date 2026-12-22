import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  BarChart3,
  Bell,
  CheckCircle2,
  Clock,
  CreditCard,
  Download,
  Gift,
  History,
  Image as ImageIcon,
  MessageSquare,
  Package,
  Plus,
  Power,
  RefreshCw,
  RotateCcw,
  Search,
  Send,
  Settings2,
  Shield,
  Trash2,
  Users,
  Wallet,
  XCircle,
  Zap,
} from "lucide-react";
import { api } from "@/api/client";
import { Button } from "@/components/ui/button";
import { Badge, Card, ConfirmModal, Input, Modal, PageLoader, StatusDot, Switch } from "@/components/ui/primitives";
import { JalaliDatePicker } from "@/components/ui/JalaliDatePicker";
import { useToast } from "@/components/ui/toast";

const sections = {
  orders: "سفارش‌ها",
  report: "گزارش مالی",
  settings: "تنظیمات",
  plans: "طرح‌ها",
  users: "کاربران",
  cards: "کارت‌ها",
  rewards: "هدایا و دعوت‌ها",
  messages: "اطلاع‌رسانی",
  admins: "مدیران",
  audit: "گزارش عملیات",
} as const;

type Section = keyof typeof sections;

type TrialConfig = {
  enabled: boolean;
  hours: number;
  mb: number;
  max_connections: number;
  node_ids: string[];
};

type BotNode = {
  id: string;
  name: string;
  role: string;
  region: string;
  is_active: boolean;
};

type Summary = {
  enabled: boolean;
  online: boolean;
  payment_mode: "card" | "test" | string;
  username?: string;
  owner?: string;
  support: string;
  rate: number;
  custom: boolean;
  refs: boolean;
  reward: number;
  admin_alerts: boolean;
  expiry_alerts: boolean;
  trial: TrialConfig;
  nodes: BotNode[];
  users: number;
  active: number;
  sales: number;
  amount: number;
  pending_review: number;
  invites: number;
  pending: number;
  failed: number;
};

type Subscription = { id: string; name: string; status: string; gb: number };

type Records = {
  plans: { id: string; days: number; gb: number; enabled: boolean };
  cards: { id: string; number: string; holder: string; enabled: boolean };
  users: {
    id: string;
    name: string;
    username: string;
    banned: boolean;
    wallet_balance: number;
    discount: number;
    pending_gb: number;
    trial_claimed?: boolean;
    subs: Subscription[];
  };
  orders: {
    id: string;
    code?: string;
    customer: string;
    customer_name: string;
    customer_username: string;
    days: number;
    gb: number;
    amount: number;
    status: string;
    status_code: "pending" | "submitted" | "approved" | "rejected" | "cancelled" | "expired";
    payment_method: string;
    receipt_text: string;
    has_receipt_photo: boolean;
    reject_reason: string;
    card_number: string;
    card_holder: string;
    ordered: string;
    renewal: boolean;
    order_kind?: "subscription" | "topup" | string;
  };
  rewards: { id: string; customer: string; friend?: string; days: number; gb: number; ordered: string };
  admins: { id: string };
  audit: { id: string; tg_actor: string; web_actor: string; action: string; created_at: string };
};

type ReportData = {
  from: string;
  to: string;
  totals: {
    total_orders: number;
    total_amount: number;
    new_orders: number;
    new_amount: number;
    renewal_orders: number;
    renewal_amount: number;
    card_orders: number;
    card_amount: number;
    wallet_orders: number;
    wallet_amount: number;
    test_orders: number;
    test_amount: number;
  };
  by_card: { card_number: string; card_holder: string; orders: number; amount: number }[];
  by_day: { day: string; orders: number; amount: number }[];
  orders: {
    id: string;
    code?: string;
    customer: string;
    customer_name: string;
    customer_username: string;
    days: number;
    gb: number;
    amount: number;
    renewal: boolean;
    payment_method: string;
    card_number: string;
    card_holder: string;
    paid_at: string;
  }[];
};

type ConsoleData = { summary: Summary; more: boolean; report?: ReportData } & (
  | { [K in keyof Records]: { section: K; items: Records[K][] } }[keyof Records]
  | { section: "settings" | "messages" | "report"; items: [] }
);

type Field = [label: string, initial?: string | number, placeholder?: string];

type FormAction = {
  kind: string;
  title: string;
  target?: string;
  fields: Field[];
  note?: string;
};

type ConfirmAction = {
  kind: string;
  target?: string;
  value?: string;
  title: string;
  description: string;
  highlight?: string;
  confirmLabel?: string;
  tone?: "danger" | "warning" | "info" | "success";
};

const fa = (n: number) => n.toLocaleString("fa-IR");
const dateTime = (v: string) =>
  new Date(v).toLocaleString("fa-IR", {
    timeZone: "Asia/Tehran",
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
  });
const money = (n: number) => fa(n) + " تومان";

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
  // Adjust back/forward by months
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

function downloadReportCSV(report: ReportData) {
  const esc = (v: string | number) => `"${String(v).replace(/"/g, '""')}"`;
  const headers = [
    "شماره سفارش",
    "تاریخ تأیید",
    "شناسه تلگرام",
    "نام کاربر",
    "نام کاربری",
    "نوع",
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
        o.renewal ? "تمدید" : "خرید جدید",
        o.days,
        o.gb,
        paymentMethodLabel[o.payment_method] || o.payment_method,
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
  a.download = `atlasvpn-sales-${suffix}.csv`;
  a.click();
  URL.revokeObjectURL(url);
}

const subStatusLabel: Record<string, string> = {
  active: "فعال",
  limited: "پایان حجم",
  expired: "منقضی",
  revoked: "لغو شده",
  disabled: "غیرفعال",
};

const subStatusVariant: Record<string, "success" | "warning" | "danger" | "default"> = {
  active: "success",
  limited: "warning",
  expired: "danger",
  revoked: "danger",
  disabled: "default",
};

const orderStatusVariant: Record<string, "success" | "warning" | "danger" | "secondary" | "default"> = {
  approved: "success",
  submitted: "warning",
  rejected: "danger",
  pending: "secondary",
  cancelled: "default",
  expired: "default",
};

const paymentMethodLabel: Record<string, string> = {
  card: "کارت‌به‌کارت",
  wallet: "کیف پول",
};

const rowCls = "flex flex-wrap items-center justify-between gap-3 border-b border-white/[0.07] py-4 last:border-0";

export function TelegramPage() {
  const [section, setSection] = useState<Section>("orders");
  const [page, setPage] = useState(0);
  const [search, setSearch] = useState("");
  const defaultRange = jalaliMonthRange(0);
  const [reportFrom, setReportFrom] = useState(defaultRange.from);
  const [reportTo, setReportTo] = useState(defaultRange.to);
  const [formAction, setFormAction] = useState<FormAction>();
  const [confirmAction, setConfirmAction] = useState<ConfirmAction>();
  const [receiptOrder, setReceiptOrder] = useState<Records["orders"]>();
  const { toast } = useToast();
  const client = useQueryClient();

  const query = useQuery({
    queryKey: ["telegram", section, page, search, section === "report" ? reportFrom : "", section === "report" ? reportTo : ""],
    queryFn: async (): Promise<ConsoleData> => {
      const params =
        section === "report"
          ? { section, from: reportFrom, to: reportTo }
          : { section, page, search };
      const { data } = await api.get("/telegram", { params });
      return { ...data, section };
    },
    gcTime: 0,
    retry: false,
    refetchInterval: 20000,
  });

  const change = useMutation({
    mutationFn: async (payload: { kind: string; target?: string; value?: string }) =>
      api.post("/telegram", { kind: payload.kind, target: payload.target ?? "", value: payload.value ?? "" }),
    onSuccess: () => {
      setFormAction(undefined);
      setConfirmAction(undefined);
      client.invalidateQueries({ queryKey: ["telegram"] });
      client.invalidateQueries({ queryKey: ["subscriptions"] });
      client.invalidateQueries({ queryKey: ["plans"] });
      toast("عملیات با موفقیت ثبت شد", "success");
    },
    onError: (e: { response?: { data?: { error?: string } } }) =>
      toast(e.response?.data?.error || "عملیات ثبت نشد", "error"),
  });

  if (query.isError) {
    return (
      <Card className="p-6 space-y-3">
        <p className="text-sm text-zinc-300">
          دریافت اطلاعات ربات ممکن نشد. دسترسی مدیر اصلی (superadmin) و اتصال سرور را بررسی کنید.
        </p>
        <Button size="sm" onClick={() => query.refetch()}>
          تلاش مجدد
        </Button>
      </Card>
    );
  }

  if (!query.data) return <PageLoader label="در حال دریافت اطلاعات ربات..." />;

  const data = query.data;
  const s = data.summary;
  const paused = !s.enabled || !s.online;

  const openForm = (title: string, kind: string, fields: Field[], target?: string, note?: string) =>
    setFormAction({ title, kind, fields, target, note });

  const planFields = (d?: number, g?: number): Field[] => [
    ["مدت (۱ تا ۹۰ روز)", d, "مثلاً 30"],
    ["حجم کل (۱ تا ۳۰۰ گیگابایت)", g, "مثلاً 50"],
  ];

  const cardFields = (n?: string, h?: string): Field[] => [
    ["شماره کارت (۱۶ رقم بدون خط تیره)", n, "6037991234567890"],
    ["نام صاحب کارت", h, "نام و نام خانوادگی"],
  ];

  return (
    <div className="space-y-5">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div className="space-y-1">
          <div className="flex flex-wrap items-center gap-2.5">
            <h1 className="text-xl font-bold flex items-center gap-2">
              <Send className="h-5 w-5 text-sky-400" />
              ربات تلگرام
            </h1>
            <Badge variant="success">کارت‌به‌کارت + کیف پول</Badge>
          </div>
          <p className="text-xs text-zinc-400">
            مدیریت فروش، تأیید رسیدهای واریزی، کیف پول، کاربران و هشدارهای خودکار ربات
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <Button size="icon" variant="outline" aria-label="تازه‌سازی" onClick={() => query.refetch()}>
            <RefreshCw className={`h-4 w-4 ${query.isFetching ? "animate-spin" : ""}`} />
          </Button>
          <Button
            variant={s.enabled ? "destructive" : "default"}
            onClick={() =>
              setConfirmAction({
                kind: "enabled",
                value: String(!s.enabled),
                title: s.enabled ? "غیرفعال کردن ربات تلگرام" : "فعال کردن ربات تلگرام",
                description: s.enabled
                  ? "سفارش‌های پرداخت‌نشده لغو می‌شوند. پیام‌های ورودی نادیده گرفته می‌شوند و پیام‌های خروجی تا فعال‌سازی مجدد در صف می‌مانند. اشتراک‌های فعلی قطع نمی‌شوند."
                  : "پاسخ‌گویی به کاربران و ارسال پیام‌های در صف از سر گرفته می‌شود.",
                confirmLabel: s.enabled ? "غیرفعال کن" : "فعال کن",
                tone: s.enabled ? "danger" : "success",
              })
            }
          >
            <Power className="h-4 w-4" />
            {s.enabled ? "توقف ربات" : "فعال‌سازی ربات"}
          </Button>
        </div>
      </div>

      {/* Pending Review Alert Banner */}
      {s.pending_review > 0 && (
        <Card className="border-amber-500/30 bg-amber-500/[0.07] p-4">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="flex items-center gap-3">
              <div className="flex h-9 w-9 items-center justify-center rounded-xl bg-amber-500/15 text-amber-400">
                <Clock className="h-5 w-5" />
              </div>
              <div>
                <p className="text-sm font-semibold text-amber-200">
                  {fa(s.pending_review)} سفارش در انتظار بررسی و تأیید پرداخت است
                </p>
                <p className="text-xs text-amber-300/75">
                  کاربران رسید خود را ارسال کرده‌اند؛ می‌توانید از تب «سفارش‌ها» یا مستقیم از تلگرام تأیید کنید.
                </p>
              </div>
            </div>
            {section !== "orders" && (
              <Button
                size="sm"
                onClick={() => {
                  setSection("orders");
                  setPage(0);
                }}
              >
                مشاهده سفارش‌ها
              </Button>
            )}
          </div>
        </Card>
      )}

      {/* Status & KPI Overview */}
      <Card className="p-5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex flex-wrap items-center gap-4">
            <StatusDot
              tone={s.enabled && s.online ? "online" : s.enabled ? "warning" : "danger"}
              pulse={s.enabled && s.online}
              label={
                s.enabled && s.online
                  ? "متصل و فعال"
                  : s.enabled
                    ? "فعال (در انتظار اتصال سرویس)"
                    : "متوقف شده"
              }
            />
            {s.username && (
              <span dir="ltr" className="tabular rounded-lg bg-sky-500/10 px-2.5 py-0.5 text-xs font-medium text-sky-300">
                @{s.username}
              </span>
            )}
            {s.owner && (
              <span className="text-xs text-zinc-400">
                مالک: <span dir="ltr" className="tabular text-zinc-300">{s.owner}</span>
              </span>
            )}
          </div>
          {!s.online && (
            <p className="text-xs text-amber-300/90">
              برای اتصال، سرویس تلگرام را با <code className="rounded bg-white/10 px-1">TELEGRAM_BOT_ENABLED=true</code> اجرا کنید.
            </p>
          )}
        </div>

        <div className="mt-4 grid grid-cols-2 gap-4 border-t border-white/[0.07] pt-4 sm:grid-cols-3 lg:grid-cols-5">
          {[
            ["کاربران ربات", fa(s.users)],
            ["اشتراک فعال", fa(s.active)],
            ["در انتظار تأیید", fa(s.pending_review)],
            ["فروش موفق", fa(s.sales)],
            ["مجموع فروش", money(s.amount)],
          ].map(([k, v]) => (
            <div key={k} className="space-y-0.5">
              <div className="text-xs text-zinc-400">{k}</div>
              <div className="text-base font-bold text-zinc-100 tabular">{v}</div>
            </div>
          ))}
        </div>
      </Card>

      {/* Navigation Tabs */}
      <nav className="flex flex-wrap items-center gap-1.5" aria-label="بخش‌های مدیریت ربات">
        {(Object.keys(sections) as Section[]).filter((k) => k !== "admins").map((k) => {
          const active = k === section;
          return (
            <Button
              key={k}
              size="sm"
              variant={active ? "default" : "outline"}
              aria-pressed={active}
              onClick={() => {
                setSection(k);
                setPage(0);
                setSearch("");
              }}
              className="gap-1.5"
            >
              {k === "orders" && <CreditCard className="h-3.5 w-3.5" />}
              {k === "report" && <BarChart3 className="h-3.5 w-3.5" />}
              {k === "settings" && <Settings2 className="h-3.5 w-3.5" />}
              {k === "plans" && <Package className="h-3.5 w-3.5" />}
              {k === "users" && <Users className="h-3.5 w-3.5" />}
              {k === "cards" && <CreditCard className="h-3.5 w-3.5" />}
              {k === "rewards" && <Gift className="h-3.5 w-3.5" />}
              {k === "messages" && <MessageSquare className="h-3.5 w-3.5" />}
              {k === "audit" && <History className="h-3.5 w-3.5" />}
              {sections[k]}
              {k === "orders" && s.pending_review > 0 && (
                <span className="rounded-full bg-amber-500 px-1.5 py-0.2 text-[10px] font-bold text-zinc-950">
                  {fa(s.pending_review)}
                </span>
              )}
            </Button>
          );
        })}
      </nav>

      {/* Active Section Card */}
      <Card className="px-5 py-2 text-sm">
        {/* ORDERS */}
        {data.section === "orders" &&
          data.items.map((o) => (
            <div key={o.id} className={rowCls}>
              <div className="space-y-1.5 min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-semibold text-zinc-100">
                    {o.order_kind === "topup" ? "شارژ کیف پول" : o.renewal ? "تمدید" : "خرید"}{" "}
                    <span dir="ltr" className="tabular">#{o.code || o.id}</span>
                  </span>
                  <Badge variant={orderStatusVariant[o.status_code] ?? "default"}>{o.status}</Badge>
                  <Badge variant="default">{paymentMethodLabel[o.payment_method] || o.payment_method}</Badge>
                  {o.has_receipt_photo && (
                    <Button
                      size="sm"
                      variant="outline"
                      className="h-6 px-2 text-[11px] border-sky-500/30 bg-sky-500/10 text-sky-300 hover:bg-sky-500/20"
                      onClick={() => setReceiptOrder(o)}
                    >
                      <ImageIcon className="h-3 w-3" />
                      مشاهده عکس رسید
                    </Button>
                  )}
                </div>

                <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-zinc-400">
                  <span>
                    کاربر: <strong className="text-zinc-200">{o.customer_name || "—"}</strong>{" "}
                    <span dir="ltr" className="tabular">({o.customer})</span>
                    {o.customer_username && (
                      <span dir="ltr" className="mr-1 text-sky-400">@{o.customer_username}</span>
                    )}
                  </span>
                  {o.order_kind !== "topup" && (
                    <>
                      <span>•</span>
                      <span>{fa(o.days)} روز • {fa(o.gb)} گیگابایت</span>
                    </>
                  )}
                  {o.card_number && (
                    <>
                      <span>•</span>
                      <span>
                        کارت: {o.card_holder}{" "}
                        <span dir="ltr" className="tabular text-zinc-300">
                          (*{o.card_number.slice(-4)})
                        </span>
                      </span>
                    </>
                  )}
                  <span>•</span>
                  <span>{dateTime(o.ordered)}</span>
                </div>

                {o.receipt_text && (
                  <p className="rounded-lg border border-sky-500/20 bg-sky-500/[0.06] px-3 py-1.5 text-xs text-sky-200 break-words">
                    توضیح / کد پیگیری کاربر: {o.receipt_text}
                  </p>
                )}
                {o.reject_reason && (
                  <p className="rounded-lg border border-red-500/20 bg-red-500/[0.06] px-3 py-1.5 text-xs text-red-300 break-words">
                    دلیل رد: {o.reject_reason}
                  </p>
                )}
              </div>

              <div className="flex flex-wrap items-center gap-3">
                <div className="text-left">
                  <div className="font-bold text-zinc-100 tabular">{money(o.amount)}</div>
                </div>
                {(o.status_code === "submitted" || o.status_code === "pending") && (
                  <div className="flex items-center gap-1.5">
                    <Button
                      size="sm"
                      onClick={() =>
                        setConfirmAction({
                          kind: "approve",
                          target: o.id,
                          title: `تأیید و فعال‌سازی سفارش #${o.code || o.id}`,
                          description:
                            o.order_kind === "topup"
                              ? "مبلغ به صورت خودکار به کیف پول کاربر اضافه شده و در تلگرام اطلاع‌رسانی می‌شود."
                              : "اشتراک کاربر به صورت خودکار ساخته/تمدید، روی سرورها همگام‌سازی و در تلگرام ارسال می‌شود.",
                          highlight: `${o.customer_name} (${o.customer}) — ${
                            o.order_kind === "topup" ? "شارژ کیف پول" : `${fa(o.days)} روز • ${fa(o.gb)} گیگابایت`
                          } — ${money(o.amount)}`,
                          confirmLabel: "تأیید و فعال‌سازی",
                          tone: "success",
                        })
                      }
                    >
                      <CheckCircle2 className="h-3.5 w-3.5" />
                      تأیید
                    </Button>
                    <Button
                      size="sm"
                      variant="destructive"
                      onClick={() =>
                        openForm(
                          `رد سفارش #${o.code || o.id}`,
                          "reject",
                          [["دلیل رد سفارش (برای کاربر ارسال می‌شود)", "", "مثلاً: مبلغ واریزی در حساب یافت نشد"]],
                          o.id,
                        )
                      }
                    >
                      <XCircle className="h-3.5 w-3.5" />
                      رد
                    </Button>
                  </div>
                )}
              </div>
            </div>
          ))}

        {/* FINANCIAL REPORT */}
        {data.section === "report" && data.report && (
          <div className="space-y-6 py-4">
            {/* Filters & Export */}
            <div className="flex flex-wrap items-end justify-between gap-3 border-b border-white/[0.07] pb-4">
              <div className="flex flex-wrap items-center gap-2">
                <Button
                  size="sm"
                  variant="outline"
                  onClick={() => {
                    const r = jalaliMonthRange(0);
                    setReportFrom(r.from);
                    setReportTo(r.to);
                  }}
                >
                  ماه جاری
                </Button>
                <Button
                  size="sm"
                  variant="outline"
                  onClick={() => {
                    const r = jalaliMonthRange(-1);
                    setReportFrom(r.from);
                    setReportTo(r.to);
                  }}
                >
                  ماه گذشته
                </Button>
                <Button
                  size="sm"
                  variant="outline"
                  onClick={() => {
                    const now = new Date();
                    setReportFrom(tehranYMD(new Date(now.getTime() - 29 * 86400000)));
                    setReportTo(tehranYMD(now));
                  }}
                >
                  ۳۰ روز اخیر
                </Button>
                <Button
                  size="sm"
                  variant="outline"
                  onClick={() => {
                    setReportFrom("");
                    setReportTo("");
                  }}
                >
                  کل دوره
                </Button>
              </div>

              <div className="flex flex-wrap items-end gap-2">
                <div className="space-y-1 text-[11px] text-zinc-400">
                  <span className="block">از تاریخ (شمسی)</span>
                  <JalaliDatePicker value={reportFrom} onChange={setReportFrom} placeholder="از تاریخ" />
                </div>
                <div className="space-y-1 text-[11px] text-zinc-400">
                  <span className="block">تا تاریخ (شمسی)</span>
                  <JalaliDatePicker value={reportTo} onChange={setReportTo} placeholder="تا تاریخ" />
                </div>
                <Button
                  size="sm"
                  disabled={data.report.orders.length === 0}
                  onClick={() => downloadReportCSV(data.report!)}
                >
                  <Download className="h-4 w-4" />
                  خروجی اکسل (CSV)
                </Button>
              </div>
            </div>

            {/* Totals KPI */}
            <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
              <div className="rounded-xl border border-white/[0.07] bg-zinc-950/60 p-4 space-y-1">
                <div className="text-xs text-zinc-400">جمع کل فروش دوره</div>
                <div className="text-lg font-bold text-emerald-400 tabular">
                  {money(data.report.totals.total_amount)}
                </div>
                <div className="text-[11px] text-zinc-400">
                  {fa(data.report.totals.total_orders)} سفارش موفق
                </div>
              </div>
              <div className="rounded-xl border border-white/[0.07] bg-zinc-950/60 p-4 space-y-1">
                <div className="text-xs text-zinc-400">فروش کارت‌به‌کارت</div>
                <div className="text-lg font-bold text-sky-400 tabular">
                  {money(data.report.totals.card_amount)}
                </div>
                <div className="text-[11px] text-zinc-400">
                  {fa(data.report.totals.card_orders)} واریز کارتی
                </div>
              </div>
              <div className="rounded-xl border border-white/[0.07] bg-zinc-950/60 p-4 space-y-1">
                <div className="text-xs text-zinc-400">فروش کیف پول</div>
                <div className="text-lg font-bold text-cyan-300 tabular">
                  {money(data.report.totals.wallet_amount)}
                </div>
                <div className="text-[11px] text-zinc-400">
                  {fa(data.report.totals.wallet_orders)} پرداخت از کیف پول
                </div>
              </div>
              <div className="rounded-xl border border-white/[0.07] bg-zinc-950/60 p-4 space-y-1">
                <div className="text-xs text-zinc-400">خرید جدید / تمدید</div>
                <div className="text-sm font-semibold text-zinc-100 tabular">
                  خرید: {fa(data.report.totals.new_orders)} ({money(data.report.totals.new_amount)})
                </div>
                <div className="text-xs text-zinc-400 tabular">
                  تمدید: {fa(data.report.totals.renewal_orders)} ({money(data.report.totals.renewal_amount)})
                </div>
              </div>
            </div>

            {/* Per-Card Breakdown */}
            <div className="space-y-3">
              <h3 className="text-sm font-semibold text-zinc-100 flex items-center gap-2">
                <CreditCard className="h-4 w-4 text-sky-400" />
                تفکیک واریزی به هر شماره کارت
              </h3>
              {data.report.by_card.length === 0 ? (
                <p className="rounded-xl border border-white/[0.06] bg-zinc-950/40 py-6 text-center text-xs text-zinc-400">
                  در این بازه زمانی واریز کارتی ثبت نشده است.
                </p>
              ) : (
                <div className="divide-y divide-white/[0.06] rounded-xl border border-white/[0.07] bg-zinc-950/40">
                  {data.report.by_card.map((c) => {
                    const denom = data.report!.totals.card_amount + data.report!.totals.test_amount || 1;
                    const pct = Math.min(100, Math.round((c.amount / denom) * 100));
                    return (
                      <div key={c.card_number + c.card_holder} className="p-4 space-y-2">
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <div>
                            <div className="font-semibold text-zinc-100">{c.card_holder}</div>
                            <div dir="ltr" className="tabular text-xs text-zinc-400">
                              {c.card_number.length === 16
                                ? c.card_number.replace(/(.{4})/g, "$1 ").trim()
                                : c.card_number}
                            </div>
                          </div>
                          <div className="text-left">
                            <div className="font-bold text-emerald-400 tabular">{money(c.amount)}</div>
                            <div className="text-xs text-zinc-400">
                              {fa(c.orders)} واریز ({fa(pct)}٪)
                            </div>
                          </div>
                        </div>
                        <div className="h-1.5 w-full overflow-hidden rounded-full bg-white/[0.06]">
                          <div className="h-full rounded-full bg-sky-500/80" style={{ width: `${pct}%` }} />
                        </div>
                      </div>
                    );
                  })}
                </div>
              )}
            </div>

            {/* Daily Summary */}
            {data.report.by_day.length > 0 && (
              <div className="space-y-3">
                <h3 className="text-sm font-semibold text-zinc-100">خلاصه فروش روزانه</h3>
                <div className="max-h-72 overflow-y-auto divide-y divide-white/[0.06] rounded-xl border border-white/[0.07] bg-zinc-950/40">
                  {data.report.by_day.map((d) => (
                    <div key={d.day} className="flex items-center justify-between px-4 py-2.5 text-xs">
                      <span className="text-zinc-200">
                        {new Date(d.day + "T12:00:00+03:30").toLocaleDateString("fa-IR", {
                          timeZone: "Asia/Tehran",
                          year: "numeric",
                          month: "long",
                          day: "numeric",
                        })}
                      </span>
                      <div className="flex items-center gap-4">
                        <span className="text-zinc-400">{fa(d.orders)} سفارش</span>
                        <span className="font-semibold text-zinc-100 tabular">{money(d.amount)}</span>
                      </div>
                    </div>
                  ))}
                </div>
              </div>
            )}
          </div>
        )}

        {/* SETTINGS */}
        {data.section === "settings" && (
          <>
            <div className={rowCls}>
              <div>
                <div className="font-medium text-zinc-100">قیمت هر گیگابایت</div>
                <p className="text-xs text-zinc-400">فعلی: {money(s.rate)} — قیمت پلن‌های ربات با تغییر این عدد به‌روز می‌شود.</p>
              </div>
              <Button
                size="sm"
                variant="outline"
                onClick={() =>
                  openForm(
                    "تغییر قیمت هر گیگابایت",
                    "rate",
                    [["قیمت به تومان", s.rate]],
                    undefined,
                    "قیمت سفارش‌های باز تا ۳۰ دقیقه محفوظ می‌ماند.",
                  )
                }
              >
                ویرایش
              </Button>
            </div>

            <div className={rowCls}>
              <div>
                <div className="font-medium text-zinc-100">اشتراک دلخواه (Custom)</div>
                <p className="text-xs text-zinc-400">اجازه انتخاب مدت (۱ تا ۹۰ روز) و حجم دلخواه (۱ تا ۳۰۰ گیگابایت)</p>
              </div>
              <Switch
                checked={s.custom}
                disabled={change.isPending}
                onCheckedChange={(next) => change.mutate({ kind: "custom", value: String(next) })}
              />
            </div>

            <div className={rowCls}>
              <div>
                <div className="font-medium text-zinc-100">دعوت دوستان (Referral)</div>
                <p className="text-xs text-zinc-400">{fa(s.invites)} دعوت موفق ثبت شده است.</p>
              </div>
              <Switch
                checked={s.refs}
                disabled={change.isPending}
                onCheckedChange={(next) => change.mutate({ kind: "refs", value: String(next) })}
              />
            </div>

            <div className={rowCls}>
              <div>
                <div className="font-medium text-zinc-100">پاداش هر دعوت موفق</div>
                <p className="text-xs text-zinc-400">فعلی: {fa(s.reward)} گیگابایت هدیه به دعوت‌کننده</p>
              </div>
              <Button
                size="sm"
                variant="outline"
                onClick={() => openForm("تغییر پاداش دعوت", "reward", [["حجم هدیه (۱ تا ۳۰۰ گیگابایت)", s.reward]])}
              >
                ویرایش
              </Button>
            </div>

            <div className={rowCls}>
              <div>
                <div className="font-medium text-zinc-100">نام کاربری پشتیبانی</div>
                <p className="text-xs text-zinc-400">
                  {s.support ? (
                    <span dir="ltr" className="text-sky-400">@{s.support}</span>
                  ) : (
                    "تنظیم نشده"
                  )}
                </p>
              </div>
              <Button
                size="sm"
                variant="outline"
                onClick={() => openForm("تنظیم پشتیبانی", "support", [["نام کاربری تلگرام (بدون @)", s.support]])}
              >
                ویرایش
              </Button>
            </div>

            <div className={rowCls}>
              <div className="flex items-start gap-2.5">
                <Bell className="mt-0.5 h-4 w-4 text-sky-400 shrink-0" />
                <div>
                  <div className="font-medium text-zinc-100">هشدارهای سیستمی به ادمین‌ها</div>
                  <p className="text-xs text-zinc-400">ارسال فوری هشدار قطعی/بازگشت سرورها و Kill Switch به مالک و مدیران در تلگرام</p>
                </div>
              </div>
              <Switch
                checked={s.admin_alerts}
                disabled={change.isPending}
                onCheckedChange={(next) => change.mutate({ kind: "admin_alerts", value: String(next) })}
              />
            </div>

            <div className={rowCls}>
              <div className="flex items-start gap-2.5">
                <Bell className="mt-0.5 h-4 w-4 text-amber-400 shrink-0" />
                <div>
                  <div className="font-medium text-zinc-100">هشدار اتمام حجم، انقضا و عدم اتصال به کاربران</div>
                  <p className="text-xs text-zinc-400">اطلاع‌رسانی خودکار در تلگرام هنگام رسیدن به ۱۵٪ حجم باقی‌مانده، ۳ روز مانده به انقضا، یا ۳ روز عدم اتصال به اشتراک معتبر</p>
                </div>
              </div>
              <Switch
                checked={s.expiry_alerts}
                disabled={change.isPending}
                onCheckedChange={(next) => change.mutate({ kind: "expiry_alerts", value: String(next) })}
              />
            </div>

            <TrialSettingsBlock
              trial={s.trial}
              nodes={s.nodes || []}
              saving={change.isPending}
              onSave={(cfg) => change.mutate({ kind: "trial", value: JSON.stringify(cfg) })}
            />
          </>
        )}

        {/* PLANS */}
        {data.section === "plans" && (
          <>
            <div className={rowCls}>
              <span className="text-xs text-zinc-400">حجم کل دوره مبنای محاسبه قیمت بر اساس نرخ هر گیگابایت است.</span>
              <Button size="sm" onClick={() => openForm("افزودن طرح جدید", "plan", planFields())}>
                <Plus className="h-4 w-4" />
                افزودن طرح
              </Button>
            </div>
            {data.items.map((p) => (
              <div key={p.id} className={rowCls}>
                <div>
                  <div className="flex items-center gap-2">
                    <span className="font-medium text-zinc-100">
                      {fa(p.days)} روز • {fa(p.gb)} گیگابایت
                    </span>
                    {!p.enabled && <Badge variant="default">غیرفعال</Badge>}
                  </div>
                  <p className="text-xs text-zinc-400 tabular">{money(p.gb * s.rate)}</p>
                </div>
                <div className="flex items-center gap-3">
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() => openForm("ویرایش طرح", "plan", planFields(p.days, p.gb), p.id)}
                  >
                    ویرایش
                  </Button>
                  <Switch
                    checked={p.enabled}
                    disabled={change.isPending}
                    onCheckedChange={(next) => change.mutate({ kind: "plan", target: p.id, value: String(next) })}
                  />
                </div>
              </div>
            ))}
          </>
        )}

        {/* CARDS */}
        {data.section === "cards" && (
          <>
            <div className={rowCls}>
              <span className="text-xs text-zinc-400">
                همه کارت‌های فعال (تا ۴ کارت) همزمان به کاربر نمایش داده می‌شوند تا به هر کدام مایل بود واریز کند.
              </span>
              <Button size="sm" onClick={() => openForm("افزودن کارت بانکی", "card", cardFields())}>
                <Plus className="h-4 w-4" />
                افزودن کارت
              </Button>
            </div>
            {data.items.map((c) => (
              <div key={c.id} className={rowCls}>
                <div>
                  <div className="flex items-center gap-2">
                    <span className="font-medium text-zinc-100">{c.holder}</span>
                    {!c.enabled && <Badge variant="default">غیرفعال</Badge>}
                  </div>
                  <p dir="ltr" className="tabular text-xs text-zinc-400">
                    {c.number.replace(/(.{4})/g, "$1 ").trim()}
                  </p>
                </div>
                <div className="flex items-center gap-2.5">
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() =>
                      openForm(
                        "ویرایش کارت",
                        "card",
                        cardFields(c.number, c.holder),
                        c.id,
                        "سفارش‌های پرداخت‌نشده این کارت لغو می‌شوند.",
                      )
                    }
                  >
                    ویرایش
                  </Button>
                  <Switch
                    checked={c.enabled}
                    disabled={change.isPending}
                    onCheckedChange={(next) => change.mutate({ kind: "card", target: c.id, value: String(next) })}
                  />
                  <Button
                    size="sm"
                    variant="destructive"
                    onClick={() =>
                      setConfirmAction({
                        kind: "delete",
                        target: c.id,
                        title: `حذف کارت ${c.number.slice(-4)}`,
                        description: "آیا از حذف دائمی این کارت اطمینان دارید؟",
                        highlight: `${c.holder} — ${c.number}`,
                        confirmLabel: "حذف کارت",
                        tone: "danger",
                      })
                    }
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </Button>
                </div>
              </div>
            ))}
          </>
        )}

        {/* ADMINS */}
        {data.section === "admins" && (
          <>
            <div className={rowCls}>
              <div className="text-xs text-zinc-400">
                مالک تلگرام:{" "}
                <span dir="ltr" className="tabular font-medium text-zinc-200">
                  {s.owner || "هنوز متصل نشده"}
                </span>
              </div>
              <Button
                size="sm"
                onClick={() =>
                  openForm(
                    "افزودن مدیر تلگرام",
                    "add",
                    [["شناسه عددی تلگرام", "", "مثلاً 123456789"]],
                    undefined,
                    "مدیران تلگرام می‌توانند رسیدها را تأیید و کاربران را در ربات مدیریت کنند (شامل دسترسی پنل وب نمی‌شود).",
                  )
                }
              >
                <Plus className="h-4 w-4" />
                افزودن مدیر
              </Button>
            </div>
            {data.items.map((a) => (
              <div className={rowCls} key={a.id}>
                <span dir="ltr" className="tabular font-medium text-zinc-200">
                  {a.id}
                </span>
                <Button
                  variant="destructive"
                  size="sm"
                  onClick={() =>
                    setConfirmAction({
                      kind: "remove",
                      target: a.id,
                      title: `حذف مدیر ${a.id}`,
                      description: "دسترسی مدیریتی این حساب در ربات تلگرام لغو خواهد شد.",
                      confirmLabel: "حذف مدیر",
                      tone: "danger",
                    })
                  }
                >
                  حذف مدیر
                </Button>
              </div>
            ))}
          </>
        )}

        {/* MESSAGES */}
        {data.section === "messages" && (
          <div className={rowCls}>
            <div className="space-y-1">
              <div className="flex items-center gap-3">
                <span>در صف ارسال: <strong className="tabular text-sky-300">{fa(s.pending)}</strong></span>
                <span>ناموفق: <strong className="tabular text-red-400">{fa(s.failed)}</strong></span>
              </div>
              <p className="text-xs text-zinc-400">
                {paused
                  ? "ارسال پیام‌ها تا فعال و آنلاین شدن سرویس ربات متوقف است."
                  : "برای ارسال پیام خصوصی به یک کاربر خاص، از بخش «کاربران» استفاده کنید."}
              </p>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              {s.failed > 0 && (
                <>
                  <Button
                    size="sm"
                    variant="outline"
                    disabled={change.isPending}
                    onClick={() => change.mutate({ kind: "retry_messages" })}
                  >
                    <RotateCcw className="h-3.5 w-3.5" />
                    تلاش مجدد ناموفق‌ها
                  </Button>
                  <Button
                    size="sm"
                    variant="destructive"
                    onClick={() =>
                      setConfirmAction({
                        kind: "clear_failed",
                        title: "پاکسازی پیام‌های ناموفق",
                        description: `تمام ${fa(s.failed)} پیام ناموفق از صف حذف می‌شوند.`,
                        confirmLabel: "پاکسازی",
                        tone: "danger",
                      })
                    }
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                    پاکسازی ناموفق‌ها
                  </Button>
                </>
              )}
              <Button
                size="sm"
                onClick={() => openForm("ارسال پیام همگانی به همه کاربران فعال", "broadcast", [["متن پیام"]])}
              >
                <Send className="h-3.5 w-3.5" />
                پیام همگانی
              </Button>
            </div>
          </div>
        )}

        {/* REWARDS */}
        {data.section === "rewards" &&
          data.items.map((r) => (
            <div className={rowCls} key={r.id}>
              <div>
                <div className="font-medium text-zinc-100">
                  <span dir="ltr" className="tabular">{r.customer || "حذف شده"}</span>{" "}
                  • {r.friend ? `پاداش دعوت از ${r.friend}` : "هدیه مستقیم مدیر"}
                </div>
                <p className="text-xs text-zinc-400">{dateTime(r.ordered)}</p>
              </div>
              <Badge variant="success">{r.gb ? fa(r.gb) + " گیگابایت" : fa(r.days) + " روز"}</Badge>
            </div>
          ))}

        {/* USERS */}
        {data.section === "users" && (
          <>
            <form
              className={rowCls}
              onSubmit={(e) => {
                e.preventDefault();
                setPage(0);
                setSearch(String(new FormData(e.currentTarget).get("q") || ""));
              }}
            >
              <Input
                name="q"
                defaultValue={search}
                className="flex-1 min-w-44"
                placeholder="جستجو با نام، نام کاربری یا شناسه عددی تلگرام..."
              />
              <Button size="sm">
                <Search className="h-4 w-4" />
                جستجو
              </Button>
            </form>
            {data.items.map((u) => (
              <details className="border-b border-white/[0.07] py-4 last:border-0" key={u.id}>
                <summary className="flex flex-wrap items-center justify-between gap-2 cursor-pointer list-none">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="font-semibold text-zinc-100">{u.name || "کاربر"}</span>
                    <span dir="ltr" className="tabular text-xs text-zinc-400">{u.id}</span>
                    {u.username && (
                      <span dir="ltr" className="text-xs text-sky-400">@{u.username}</span>
                    )}
                    {u.banned && <Badge variant="danger">مسدود</Badge>}
                  </div>
                  <div className="flex flex-wrap items-center gap-2 text-xs text-zinc-400">
                    <Badge variant="secondary" className="tabular">
                      کیف پول: {money(u.wallet_balance || 0)}
                    </Badge>
                    {u.discount > 0 && <Badge variant="warning">تخفیف {fa(u.discount)}٪</Badge>}
                    {u.pending_gb > 0 && <Badge variant="success">هدیه {fa(u.pending_gb)} GB</Badge>}
                    <span>{fa(u.subs.length)} اشتراک</span>
                  </div>
                </summary>

                <div className="mt-3 space-y-3 rounded-xl border border-white/[0.06] bg-zinc-950/50 p-3.5">
                  <div className="flex flex-wrap items-center gap-2">
                    <Button
                      size="sm"
                      variant={u.banned ? "outline" : "destructive"}
                      onClick={() =>
                        setConfirmAction({
                          kind: u.banned ? "restore" : "ban",
                          target: u.id,
                          title: (u.banned ? "رفع مسدودی " : "مسدود کردن ") + u.id,
                          description: "این تغییر هم روی دسترسی ربات و هم روی اشتراک‌های کاربر در سرورها اعمال می‌شود.",
                          confirmLabel: u.banned ? "رفع مسدودی" : "مسدود کردن",
                          tone: u.banned ? "info" : "danger",
                        })
                      }
                    >
                      {u.banned ? "رفع مسدودی" : "مسدود کردن"}
                    </Button>
                    {!u.banned && (
                      <>
                        <Button
                          size="sm"
                          variant="outline"
                          onClick={() =>
                            openForm(
                              `تغییر کیف پول ${u.name || u.id}`,
                              "wallet",
                              [["مبلغ به تومان (عدد مثبت برای شارژ، منفی برای کسر)", "", "مثلاً 500000 یا -50000"]],
                              u.id,
                              `موجودی فعلی: ${money(u.wallet_balance || 0)}`,
                            )
                          }
                        >
                          <Wallet className="h-3.5 w-3.5" />
                          کیف پول
                        </Button>
                        <Button
                          size="sm"
                          variant="outline"
                          onClick={() => openForm("پیام خصوصی به " + u.id, "dm", [["متن پیام"]], u.id)}
                        >
                          پیام خصوصی
                        </Button>
                        <Button
                          size="sm"
                          variant="outline"
                          onClick={() =>
                            openForm("تخفیف سفارش بعدی برای " + u.id, "discount", [["درصد تخفیف (۱ تا ۹۹)"]], u.id)
                          }
                        >
                          تخفیف
                        </Button>
                        {u.trial_claimed && (
                          <Button
                            size="sm"
                            variant="outline"
                            onClick={() =>
                              setConfirmAction({
                                kind: "reset_trial",
                                target: u.id,
                                title: `ریست اشتراک تست برای ${u.name || u.id}`,
                                description: "با این کار کاربر می‌تواند یک بار دیگر اشتراک تست رایگان دریافت کند.",
                                confirmLabel: "ریست کن",
                                tone: "info",
                              })
                            }
                          >
                            <Zap className="h-3.5 w-3.5 text-amber-400" />
                            ریست تست
                          </Button>
                        )}
                      </>
                    )}
                  </div>

                  {u.subs.length > 0 && (
                    <div className="divide-y divide-white/[0.06] border-t border-white/[0.06] pt-2">
                      {u.subs.map((sub) => (
                        <div className="flex flex-wrap items-center justify-between gap-2 py-2" key={sub.id}>
                          <div className="flex flex-wrap items-center gap-2 text-xs">
                            <span className="font-medium text-zinc-200">{sub.name}</span>
                            <Badge variant={subStatusVariant[sub.status] ?? "default"}>
                              {subStatusLabel[sub.status] ?? sub.status}
                            </Badge>
                            <span className="text-zinc-400">
                              {sub.gb ? fa(sub.gb) + " گیگابایت" : "نامحدود"}
                            </span>
                          </div>
                          <div className="flex items-center gap-1.5">
                            {!u.banned && !["disabled", "revoked"].includes(sub.status) && (
                              <>
                                <Button
                                  size="sm"
                                  variant="outline"
                                  onClick={() =>
                                    openForm("هدیه حجم برای " + sub.name, "gb", [["حجم (۱ تا ۳۰۰ گیگابایت)"]], sub.id)
                                  }
                                >
                                  حجم هدیه
                                </Button>
                                <Button
                                  size="sm"
                                  variant="outline"
                                  onClick={() =>
                                    openForm("هدیه روز برای " + sub.name, "days", [["مدت (۱ تا ۹۰ روز)"]], sub.id)
                                  }
                                >
                                  روز هدیه
                                </Button>
                              </>
                            )}
                            <Button
                              size="sm"
                              variant="destructive"
                              onClick={() =>
                                setConfirmAction({
                                  kind: "del_sub",
                                  target: sub.id,
                                  title: `حذف اشتراک «${sub.name}»`,
                                  description:
                                    "این اشتراک به صورت کامل از پنل و سرورها حذف می‌شود، اما سوابق پرداخت و گزارش‌های مالی کاربر کاملاً حفظ می‌شوند.",
                                  confirmLabel: "حذف اشتراک",
                                  tone: "danger",
                                })
                              }
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </Button>
                          </div>
                        </div>
                      ))}
                    </div>
                  )}
                </div>
              </details>
            ))}
          </>
        )}

        {/* AUDIT LOG */}
        {data.section === "audit" &&
          data.items.map((a) => (
            <div className={rowCls} key={a.id}>
              <div className="space-y-0.5">
                <div className="flex items-center gap-2">
                  <Badge variant={a.web_actor ? "secondary" : "default"}>
                    {a.web_actor ? `پنل وب (${a.web_actor})` : `تلگرام (${a.tg_actor})`}
                  </Badge>
                  <code dir="ltr" className="text-xs text-zinc-200">
                    {a.action}
                  </code>
                </div>
              </div>
              <span className="text-xs text-zinc-400">{dateTime(a.created_at)}</span>
            </div>
          ))}

        {/* Empty State */}
        {!["settings", "messages", "report"].includes(section) && !data.items.length && (
          <p className="py-10 text-center text-xs text-zinc-400">موردی برای نمایش وجود ندارد.</p>
        )}

        {/* Pagination */}
        {(page > 0 || data.more) && (
          <div className={rowCls}>
            <Button size="sm" variant="outline" disabled={!page} onClick={() => setPage(page - 1)}>
              صفحه قبلی
            </Button>
            <span className="text-xs text-zinc-400">صفحه {fa(page + 1)}</span>
            <Button size="sm" variant="outline" disabled={!data.more} onClick={() => setPage(page + 1)}>
              صفحه بعدی
            </Button>
          </div>
        )}
      </Card>

      {/* Form Modal */}
      {formAction && (
        <Modal open onClose={() => !change.isPending && setFormAction(undefined)} title={formAction.title}>
          <form
            className="space-y-4"
            onSubmit={(e) => {
              e.preventDefault();
              const values = Array.from(new FormData(e.currentTarget).values(), (v) => String(v).trim());
              change.mutate({ kind: formAction.kind, target: formAction.target, value: values.join(" ") });
            }}
          >
            {formAction.note && <p className="text-xs leading-6 text-zinc-400">{formAction.note}</p>}
            {formAction.fields.map(([label, initial, placeholder], i) => (
              <label className="block space-y-1.5 text-xs font-medium text-zinc-300" key={label}>
                <span>{label}</span>
                {["dm", "broadcast", "reject"].includes(formAction.kind) ? (
                  <textarea
                    name="body"
                    required
                    maxLength={1500}
                    rows={formAction.kind === "reject" ? 3 : 6}
                    placeholder={placeholder}
                    className="block w-full rounded-xl border border-white/10 bg-zinc-950/75 p-3 text-sm text-zinc-100 placeholder:text-zinc-500 focus:border-sky-500/60 focus:outline-none focus:ring-2 focus:ring-sky-500/20"
                  />
                ) : (
                  <Input
                    required
                    autoComplete="off"
                    name={String(i)}
                    defaultValue={initial}
                    placeholder={placeholder}
                    maxLength={70}
                  />
                )}
              </label>
            ))}
            {paused && ["dm", "broadcast", "gb", "days", "discount", "wallet", "reject"].includes(formAction.kind) && (
              <p className="text-xs text-amber-300/80">پیام کاربر تا فعال و آنلاین شدن سرویس ربات در صف می‌ماند.</p>
            )}
            <div className="flex items-center justify-end gap-2 pt-2">
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => setFormAction(undefined)}
                disabled={change.isPending}
              >
                انصراف
              </Button>
              <Button type="submit" size="sm" disabled={change.isPending}>
                {change.isPending ? "در حال ثبت..." : "ثبت و تأیید"}
              </Button>
            </div>
          </form>
        </Modal>
      )}

      {/* Receipt Photo Viewer Modal */}
      {receiptOrder && (
        <ReceiptModal
          order={receiptOrder}
          onClose={() => setReceiptOrder(undefined)}
          onApprove={() => {
            const o = receiptOrder;
            setReceiptOrder(undefined);
            setConfirmAction({
              kind: "approve",
              target: o.id,
              title: `تأیید و فعال‌سازی سفارش #${o.code || o.id}`,
              description:
                o.order_kind === "topup"
                  ? "مبلغ به صورت خودکار به کیف پول کاربر اضافه شده و در تلگرام اطلاع‌رسانی می‌شود."
                  : "اشتراک کاربر به صورت خودکار ساخته/تمدید، روی سرورها همگام‌سازی و در تلگرام ارسال می‌شود.",
              highlight: `${o.customer_name} (${o.customer}) — ${money(o.amount)}`,
              confirmLabel: "تأیید و فعال‌سازی",
              tone: "success",
            });
          }}
          onReject={() => {
            const o = receiptOrder;
            setReceiptOrder(undefined);
            openForm(
              `رد سفارش #${o.code || o.id}`,
              "reject",
              [["دلیل رد سفارش (برای کاربر ارسال می‌شود)", "", "مثلاً: مبلغ واریزی در حساب یافت نشد"]],
              o.id,
            );
          }}
        />
      )}

      {/* Confirm Modal */}
      {confirmAction && (
        <ConfirmModal
          open
          onClose={() => !change.isPending && setConfirmAction(undefined)}
          onConfirm={() =>
            change.mutate({
              kind: confirmAction.kind,
              target: confirmAction.target,
              value: confirmAction.value,
            })
          }
          title={confirmAction.title}
          description={confirmAction.description}
          highlight={confirmAction.highlight}
          confirmLabel={confirmAction.confirmLabel}
          tone={confirmAction.tone}
          loading={change.isPending}
        />
      )}
    </div>
  );
}

function TrialSettingsBlock({
  trial,
  nodes,
  saving,
  onSave,
}: {
  trial: TrialConfig;
  nodes: BotNode[];
  saving: boolean;
  onSave: (cfg: TrialConfig) => void;
}) {
  const [enabled, setEnabled] = useState(trial?.enabled ?? true);
  const [hours, setHours] = useState(String(trial?.hours ?? 24));
  const [mb, setMb] = useState(String(trial?.mb ?? 500));
  const [maxConn, setMaxConn] = useState(String(trial?.max_connections ?? 1));
  const [nodeIds, setNodeIds] = useState<string[]>(trial?.node_ids ?? []);

  useEffect(() => {
    if (!trial) return;
    setEnabled(trial.enabled);
    setHours(String(trial.hours));
    setMb(String(trial.mb));
    setMaxConn(String(trial.max_connections));
    setNodeIds(trial.node_ids || []);
  }, [trial]);

  const toggleNode = (id: string) => {
    setNodeIds((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]));
  };

  return (
    <div className="border-t border-white/[0.07] py-4 space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-start gap-2.5">
          <Zap className="mt-0.5 h-4 w-4 text-amber-400 shrink-0" />
          <div>
            <div className="font-semibold text-zinc-100">اشتراک تست رایگان</div>
            <p className="text-xs text-zinc-400">
              هر کاربر فقط یک بار می‌تواند اشتراک تست دریافت کند. مدت، حجم، تعداد دستگاه و سرورهای مجاز را اینجا تنظیم کنید.
            </p>
          </div>
        </div>
        <Switch checked={enabled} disabled={saving} onCheckedChange={setEnabled} />
      </div>

      <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
        <label className="space-y-1 text-xs text-zinc-400">
          <span className="block">مدت اعتبار (ساعت • ۱ تا ۷۲۰)</span>
          <Input
            type="number"
            min={1}
            max={720}
            dir="ltr"
            value={hours}
            onChange={(e) => setHours(e.target.value)}
            className="h-9 text-xs"
          />
        </label>
        <label className="space-y-1 text-xs text-zinc-400">
          <span className="block">حجم تست (مگابایت • ۵۰ تا ۱۰۲۴۰۰)</span>
          <Input
            type="number"
            min={50}
            max={102400}
            dir="ltr"
            value={mb}
            onChange={(e) => setMb(e.target.value)}
            className="h-9 text-xs"
          />
        </label>
        <label className="space-y-1 text-xs text-zinc-400">
          <span className="block">حداکثر دستگاه همزمان (۱ تا ۱۰)</span>
          <Input
            type="number"
            min={1}
            max={10}
            dir="ltr"
            value={maxConn}
            onChange={(e) => setMaxConn(e.target.value)}
            className="h-9 text-xs"
          />
        </label>
      </div>

      <div className="space-y-2">
        <div className="text-xs text-zinc-400">
          سرورهای مجاز برای اشتراک تست (در صورت انتخاب نکردن هیچ سروری، همه سرورهای فعال در دسترس خواهند بود):
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button
            type="button"
            size="sm"
            variant={nodeIds.length === 0 ? "default" : "outline"}
            onClick={() => setNodeIds([])}
          >
            همه سرورها
          </Button>
          {nodes.map((n) => {
            const active = nodeIds.includes(n.id);
            return (
              <Button
                key={n.id}
                type="button"
                size="sm"
                variant={active ? "default" : "outline"}
                onClick={() => toggleNode(n.id)}
              >
                {n.name} {n.region ? `(${n.region})` : ""}
              </Button>
            );
          })}
        </div>
      </div>

      <div className="flex justify-end">
        <Button
          size="sm"
          disabled={saving}
          onClick={() =>
            onSave({
              enabled,
              hours: Math.max(1, Number(hours) || 24),
              mb: Math.max(50, Number(mb) || 500),
              max_connections: Math.max(1, Number(maxConn) || 1),
              node_ids: nodeIds,
            })
          }
        >
          {saving ? "در حال ذخیره..." : "ذخیره تنظیمات اشتراک تست"}
        </Button>
      </div>
    </div>
  );
}

function ReceiptModal({
  order,
  onClose,
  onApprove,
  onReject,
}: {
  order: Records["orders"];
  onClose: () => void;
  onApprove: () => void;
  onReject: () => void;
}) {
  const [imgUrl, setImgUrl] = useState<string>();
  const [error, setError] = useState<string>();

  useEffect(() => {
    let active = true;
    let objectUrl: string | undefined;
    setImgUrl(undefined);
    setError(undefined);
    api
      .get(`/telegram/receipt/${order.id}`, { responseType: "blob" })
      .then((res) => {
        if (!active) return;
        objectUrl = URL.createObjectURL(res.data);
        setImgUrl(objectUrl);
      })
      .catch(() => {
        if (active) setError("دریافت تصویر رسید از تلگرام ممکن نشد.");
      });
    return () => {
      active = false;
      if (objectUrl) URL.revokeObjectURL(objectUrl);
    };
  }, [order.id]);

  return (
    <Modal open onClose={onClose} title={`تصویر رسید سفارش #${order.code || order.id}`} size="lg">
      <div className="space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-white/[0.07] bg-zinc-950/60 px-3.5 py-2.5 text-xs">
          <div className="space-y-0.5">
            <div className="font-semibold text-zinc-100">
              {order.customer_name} <span dir="ltr" className="tabular text-zinc-400">({order.customer})</span>
            </div>
            <div className="text-zinc-400">
              {order.order_kind === "topup" ? "شارژ کیف پول" : `${fa(order.days)} روز • ${fa(order.gb)} گیگابایت`}
              {order.card_number && ` • کارت ${order.card_holder} (*${order.card_number.slice(-4)})`}
            </div>
          </div>
          <div className="font-bold text-emerald-400 tabular text-sm">{money(order.amount)}</div>
        </div>

        {order.receipt_text && (
          <p className="rounded-xl border border-sky-500/20 bg-sky-500/[0.06] px-3.5 py-2 text-xs text-sky-200">
            توضیح کاربر: {order.receipt_text}
          </p>
        )}

        <div className="flex min-h-60 items-center justify-center rounded-xl border border-white/[0.07] bg-black/40 p-2">
          {error ? (
            <p className="text-xs text-red-400">{error}</p>
          ) : imgUrl ? (
            <a href={imgUrl} target="_blank" rel="noreferrer" className="block max-h-[60vh] overflow-hidden">
              <img
                src={imgUrl}
                alt="رسید پرداخت"
                className="max-h-[60vh] w-auto rounded-lg object-contain"
              />
            </a>
          ) : (
            <p className="text-xs text-zinc-400">در حال بارگذاری تصویر رسید از تلگرام...</p>
          )}
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
          <Button size="sm" variant="outline" onClick={onClose}>
            بستن
          </Button>
          {(order.status_code === "submitted" || order.status_code === "pending") && (
            <div className="flex items-center gap-2">
              <Button size="sm" variant="destructive" onClick={onReject}>
                <XCircle className="h-3.5 w-3.5" />
                رد سفارش
              </Button>
              <Button size="sm" onClick={onApprove}>
                <CheckCircle2 className="h-3.5 w-3.5" />
                تأیید و فعال‌سازی
              </Button>
            </div>
          )}
        </div>
      </div>
    </Modal>
  );
}
