import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Power, RefreshCw, Send, Plus, Search } from "lucide-react";
import { api } from "@/api/client";
import { Button } from "@/components/ui/button";
import { Card, Input, Modal } from "@/components/ui/primitives";
import { useToast } from "@/components/ui/toast";

const sections = {
  settings: "تنظیمات",
  plans: "طرح‌ها",
  users: "کاربران",
  orders: "سفارش‌ها",
  cards: "کارت‌ها",
  rewards: "هدایا و دعوت‌ها",
  messages: "اطلاع‌رسانی",
  admins: "مدیران",
};
type Section = keyof typeof sections;
type Summary = {
  enabled: boolean;
  online: boolean;
  username?: string;
  owner?: string;
  support: string;
  rate: number;
  custom: boolean;
  refs: boolean;
  reward: number;
  users: number;
  active: number;
  sales: number;
  amount: number;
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
    discount: number;
    pending_gb: number;
    subs: Subscription[];
  };
  orders: {
    id: string;
    customer: string;
    days: number;
    gb: number;
    amount: number;
    status: string;
    ordered: string;
    renewal: boolean;
  };
  rewards: { id: string; customer: string; friend?: string; days: number; gb: number; ordered: string };
  admins: { id: string };
};
type ConsoleData = { summary: Summary; more: boolean } & (
  | {
      [K in keyof Records]: { section: K; items: Records[K][] };
    }[keyof Records]
  | { section: "settings" | "messages"; items: [] }
);
type Field = [label: string, initial?: string | number];
type Action = {
  kind: string;
  title: string;
  target?: string;
  value?: string;
  fields?: Field[];
  note?: string;
};
const fa = (n: number) => n.toLocaleString("fa-IR");
const date = (v: string) => new Date(v).toLocaleDateString("fa-IR", { timeZone: "Asia/Tehran" });
const amount = (n: number) => fa(n) + " تومان";
const row = "flex flex-wrap items-center justify-between gap-3 border-b border-white/[0.07] py-4 last:border-0";
const actions = "flex flex-wrap items-center gap-2";
const hint = "text-xs leading-6 text-zinc-400";
const status: Record<string, string> = {
  active: "فعال",
  limited: "پایان حجم",
  expired: "منقضی",
  revoked: "لغو شده",
  disabled: "غیرفعال",
};

export function TelegramPage() {
  const [section, setSection] = useState<Section>("settings");
  const [page, setPage] = useState(0);
  const [search, setSearch] = useState("");
  const [action, setAction] = useState<Action>();
  const { toast } = useToast();
  const client = useQueryClient();
  const query = useQuery({
    queryKey: ["telegram", section, page, search],
    queryFn: async (): Promise<ConsoleData> => {
      const { data } = await api.get("/telegram", { params: { section, page, search } });
      return { ...data, section };
    },
    gcTime: 0,
    retry: false,
    refetchInterval: 30000,
  });
  const change = useMutation({
    mutationFn: async ({ kind, target, value }: Action) => api.post("/telegram", { kind, target, value }),
    onSuccess: () => {
      setAction(undefined);
      client.invalidateQueries({ queryKey: ["telegram"] });
      client.invalidateQueries({ queryKey: ["subscriptions"] });
      client.invalidateQueries({ queryKey: ["plans"] });
      toast("عملیات ثبت شد", "success");
    },
    onError: (e: { response?: { data?: { error?: string } } }) =>
      toast(e.response?.data?.error || "تغییر ثبت نشد", "error"),
  });
  const data = query.data;
  if (query.isError)
    return (
      <Card className="p-6">
        دریافت اطلاعات ربات ممکن نشد. دسترسی مدیر اصلی و اتصال را بررسی کنید.{" "}
        <Button onClick={() => query.refetch()}>تلاش مجدد</Button>
      </Card>
    );
  if (!data) return <div className={hint}>در حال دریافت اطلاعات ربات…</div>;
  const s = data.summary;
  function edit(title: string, kind: string, fields: Field[], target?: string, note?: string) {
    setAction({ title, kind, fields, target, note });
  }
  function toggle(kind: string, on: boolean, name: string, target?: string) {
    const label = on ? "غیرفعال کردن" : "فعال کردن";
    return (
      <Button
        size="sm"
        variant={on ? "outline" : "default"}
        onClick={() => setAction({ title: label + " " + name, kind, value: String(!on), target })}
      >
        {label}
      </Button>
    );
  }
  const planFields = (d?: number, g?: number): Field[] => [
    ["مدت (۱ تا ۹۰ روز)", d],
    ["حجم کل (۱ تا ۳۰۰ گیگابایت)", g],
  ];
  const cardFields = (n?: string, h?: string): Field[] => [
    ["شماره کارت آزمایشی (۱۶ رقم)", n],
    ["نام صاحب کارت", h],
  ];
  const paused = !s.enabled || !s.online;
  return (
    <div className="space-y-5">
      <div className="flex flex-wrap justify-between items-center gap-4">
        <div>
          <h1 className="text-xl font-bold flex items-center gap-2">
            <Send className="h-5 w-5 text-sky-400" />
            ربات تلگرام
          </h1>
          <p className={hint}>نسخه آزمایشی • پرداخت‌ها بدون بررسی بانکی ثبت می‌شوند.</p>
        </div>
        <div className={actions}>
          <Button size="icon" variant="outline" aria-label="تازه‌سازی" onClick={() => query.refetch()}>
            <RefreshCw className="h-4 w-4" />
          </Button>
          <Button
            variant={s.enabled ? "destructive" : "default"}
            onClick={() =>
              setAction({
                title: s.enabled ? "غیرفعال کردن ربات" : "فعال کردن ربات",
                kind: "enabled",
                value: String(!s.enabled),
                note: s.enabled
                  ? "سفارش‌های تأییدنشده لغو می‌شوند. پیام‌های ورودی نادیده گرفته می‌شوند و پیام‌های خروجی تا فعال‌سازی در صف می‌مانند. اشتراک‌ها فعال می‌مانند."
                  : "پس از اتصال سرویس، پاسخ‌گویی و ارسال پیام‌های صف از سر گرفته می‌شود.",
              })
            }
          >
            <Power className="w-4 h-4" />
            {s.enabled ? "غیرفعال کردن ربات" : "فعال کردن ربات"}
          </Button>
        </div>
      </div>
      <Card className="p-5">
        <div className={actions}>
          <span className={s.enabled ? "text-emerald-400" : "text-amber-400"}>
            {s.enabled ? "ربات فعال" : "ربات غیرفعال"}
          </span>
          <span className={hint}>{s.online ? "سرویس متصل است" : "اتصال سرویس تأیید نشده است"}</span>
          {s.username && (
            <bdi dir="ltr" className="text-sm text-sky-300">
              @{s.username}
            </bdi>
          )}
        </div>
        {!s.online && (
          <p className={hint}>برای اتصال، سرویس تلگرام را با توکن معتبر و TELEGRAM_BOT_ENABLED=true اجرا کنید.</p>
        )}
        <div className="mt-4 grid grid-cols-2 gap-4 md:grid-cols-4 border-t border-white/10 pt-4">
          {[
            ["کاربران", fa(s.users)],
            ["اشتراک فعال", fa(s.active)],
            ["سفارش تأییدشده", fa(s.sales)],
            ["مجموع آزمایشی", amount(s.amount)],
          ].map(([k, v]) => (
            <div key={k}>
              <div className={hint}>{k}</div>
              <strong>{v}</strong>
            </div>
          ))}
        </div>
      </Card>
      <nav className={actions} aria-label="مدیریت ربات">
        {(Object.keys(sections) as Section[]).map((k) => (
          <Button
            key={k}
            size="sm"
            variant={k === section ? "default" : "outline"}
            aria-pressed={k === section}
            onClick={() => {
              setSection(k);
              setPage(0);
              setSearch("");
            }}
          >
            {sections[k]}
          </Button>
        ))}
      </nav>
      <Card className="px-5 py-2 text-sm">
        {data.section === "settings" && (
          <>
            <div className={row}>
              <span>قیمت هر گیگابایت • {amount(s.rate)}</span>
              <Button
                size="sm"
                variant="outline"
                onClick={() =>
                  edit(
                    "تغییر قیمت",
                    "rate",
                    [["تومان", s.rate]],
                    undefined,
                    "قیمت سفارش‌های معتبر تا ۳۰ دقیقه حفظ می‌شود.",
                  )
                }
              >
                ویرایش
              </Button>
            </div>
            <div className={row}>اشتراک دلخواه{toggle("custom", s.custom, "اشتراک دلخواه")}</div>
            <div className={row}>
              دعوت دوستان • {fa(s.invites)} دعوت موفق{toggle("refs", s.refs, "دعوت دوستان")}
            </div>
            <div className={row}>
              پاداش هر دعوت • {fa(s.reward)} گیگابایت
              <Button
                size="sm"
                variant="outline"
                onClick={() => edit("تغییر پاداش", "reward", [["حجم (۱ تا ۳۰۰ گیگابایت)", s.reward]])}
              >
                ویرایش
              </Button>
            </div>
            <div className={row}>
              <span>
                پشتیبانی • <bdi>{s.support ? "@" + s.support : "تنظیم نشده"}</bdi>
              </span>
              <Button
                size="sm"
                variant="outline"
                onClick={() => edit("پشتیبانی", "support", [["نام کاربری تلگرام", s.support]])}
              >
                ویرایش
              </Button>
            </div>
          </>
        )}
        {data.section === "plans" && (
          <>
            <div className={row}>
              حجم کل دوره مبنای قیمت است.
              <Button size="sm" onClick={() => edit("طرح جدید", "plan", planFields())}>
                <Plus size={16} />
                افزودن طرح
              </Button>
            </div>
            {data.items.map((p) => (
              <div key={p.id} className={row}>
                <div>
                  {fa(p.days)} روز • {fa(p.gb)} گیگابایت {!p.enabled && " (غیرفعال)"}
                  <p className={hint}>{amount(p.gb * s.rate)}</p>
                </div>
                <div className={actions}>
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() => edit("ویرایش طرح", "plan", planFields(p.days, p.gb), p.id)}
                  >
                    ویرایش
                  </Button>
                  {toggle("plan", p.enabled, `طرح ${fa(p.days)} روزه ${fa(p.gb)} گیگابایتی`, p.id)}
                </div>
              </div>
            ))}
          </>
        )}
        {data.section === "cards" && (
          <>
            <div className={row}>
              فقط از کارت ساختگی استفاده کنید.
              <Button size="sm" onClick={() => edit("افزودن کارت", "card", cardFields())}>
                افزودن کارت
              </Button>
            </div>
            {data.items.map((c) => (
              <div key={c.id} className={row}>
                <div>
                  {c.holder}
                  <p dir="ltr" className={hint}>
                    {c.number.replace(/(.{4})/g, "$1 ")}
                  </p>
                </div>
                <div className={actions}>
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() =>
                      edit(
                        "ویرایش کارت",
                        "card",
                        cardFields(c.number, c.holder),
                        c.id,
                        "سفارش‌های باز این کارت لغو می‌شوند.",
                      )
                    }
                  >
                    ویرایش
                  </Button>
                  {toggle("card", c.enabled, "کارت " + c.number.slice(-4), c.id)}
                  <Button
                    size="sm"
                    variant="destructive"
                    onClick={() =>
                      setAction({ kind: "delete", target: c.id, title: "حذف کارت " + c.number.slice(-4) })
                    }
                  >
                    حذف
                  </Button>
                </div>
              </div>
            ))}
          </>
        )}
        {data.section === "admins" && (
          <>
            <div className={row}>
              مالک تلگرام • {s.owner || "هنوز متصل نشده"}
              <Button
                size="sm"
                onClick={() =>
                  edit(
                    "افزودن مدیر تلگرام",
                    "add",
                    [["شناسه عددی تلگرام"]],
                    undefined,
                    "این دسترسی شامل مدیریت وب نمی‌شود.",
                  )
                }
              >
                افزودن مدیر
              </Button>
            </div>
            {data.items.map((a) => (
              <div className={row} key={a.id}>
                {a.id}
                <Button
                  variant="destructive"
                  size="sm"
                  onClick={() => setAction({ kind: "remove", target: a.id, title: "حذف مدیر " + a.id })}
                >
                  حذف مدیر
                </Button>
              </div>
            ))}
          </>
        )}
        {data.section === "messages" && (
          <div className={row}>
            <div>
              در صف: {fa(s.pending)} • ناموفق: {fa(s.failed)}
              <p className={hint}>
                {paused
                  ? "ارسال تا فعال شدن و اتصال ربات متوقف است."
                  : "برای ارسال خصوصی از بخش کاربران استفاده کنید."}
              </p>
            </div>
            <Button onClick={() => edit("ارسال پیام به همه کاربران فعال", "broadcast", [["متن پیام"]])}>
              پیام همگانی
            </Button>
          </div>
        )}
        {data.section === "orders" &&
          data.items.map((o) => (
            <div className={row} key={o.id}>
              <div>
                {o.renewal ? "تمدید" : "خرید"} #{o.id} • {o.customer}
                <p className={hint}>
                  {date(o.ordered)} • {fa(o.days)} روز • {fa(o.gb)} گیگابایت
                </p>
              </div>
              <div>
                {amount(o.amount)}
                <p className={hint}>{o.status}</p>
              </div>
            </div>
          ))}
        {data.section === "rewards" &&
          data.items.map((r) => (
            <div className={row} key={r.id}>
              <div>
                {r.customer || "حذف شده"} • {r.friend ? "دعوت از " + r.friend : "هدیه مدیر"}
                <p className={hint}>{date(r.ordered)}</p>
              </div>
              {r.gb ? fa(r.gb) + " گیگابایت" : fa(r.days) + " روز"}
            </div>
          ))}
        {data.section === "users" && (
          <>
            <form
              className={row}
              onSubmit={(e) => {
                e.preventDefault();
                setPage(0);
                setSearch(String(new FormData(e.currentTarget).get("q") || ""));
              }}
            >
              <Input
                name="q"
                defaultValue={search}
                className="flex-1 min-w-32"
                placeholder="نام، نام کاربری یا شناسه تلگرام"
              />
              <Button>
                <Search size={16} />
                جستجو
              </Button>
            </form>
            {data.items.map((u) => (
              <details className="border-b border-white/10 py-4" key={u.id}>
                <summary className="cursor-pointer break-words">
                  {u.name} • {u.id} <bdi>{u.username && "@" + u.username}</bdi> {u.banned && " • مسدود"}
                </summary>
                <p className={hint}>
                  تخفیف بعدی: {fa(u.discount)}٪ • هدیه در انتظار: {fa(u.pending_gb)} گیگابایت
                </p>
                <div className={actions}>
                  <Button
                    size="sm"
                    variant={u.banned ? "outline" : "destructive"}
                    onClick={() =>
                      setAction({
                        kind: u.banned ? "restore" : "ban",
                        target: u.id,
                        title: (u.banned ? "رفع مسدودی " : "مسدود کردن ") + u.id,
                        note: "این تغییر روی دسترسی ربات و اشتراک‌های کاربر اعمال می‌شود.",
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
                        onClick={() => edit("پیام به " + u.id, "dm", [["متن پیام"]], u.id)}
                      >
                        پیام خصوصی
                      </Button>
                      <Button
                        size="sm"
                        variant="outline"
                        onClick={() => edit("تخفیف برای " + u.id, "discount", [["درصد تخفیف (۱ تا ۹۹)"]], u.id)}
                      >
                        تخفیف
                      </Button>
                    </>
                  )}
                </div>
                {u.subs.map((sub) => (
                  <div className={row} key={sub.id}>
                    <span>
                      {sub.name} • {status[sub.status]} • {sub.gb ? fa(sub.gb) + " گیگابایت" : "نامحدود"}
                    </span>
                    {!u.banned && !["disabled", "revoked"].includes(sub.status) && (
                      <div className={actions}>
                        <Button
                          size="sm"
                          variant="outline"
                          onClick={() =>
                            edit("هدیه برای " + sub.name, "gb", [["حجم (۱ تا ۳۰۰ گیگابایت)"]], sub.id)
                          }
                        >
                          حجم هدیه
                        </Button>
                        <Button
                          size="sm"
                          variant="outline"
                          onClick={() => edit("هدیه برای " + sub.name, "days", [["مدت (۱ تا ۹۰ روز)"]], sub.id)}
                        >
                          روز هدیه
                        </Button>
                      </div>
                    )}
                  </div>
                ))}
              </details>
            ))}
          </>
        )}
        {!["settings", "messages"].includes(section) && !data.items.length && (
          <p className="py-8 text-center text-zinc-400">موردی پیدا نشد.</p>
        )}
        {(page > 0 || data.more) && (
          <div className={row}>
            <Button size="sm" disabled={!page} onClick={() => setPage(page - 1)}>
              قبلی
            </Button>
            {fa(page + 1)}
            <Button size="sm" disabled={!data.more} onClick={() => setPage(page + 1)}>
              بعدی
            </Button>
          </div>
        )}
      </Card>
      {action && (
        <Modal open onClose={() => !change.isPending && setAction(undefined)} title={action.title}>
          <form
            className="space-y-4"
            onSubmit={(e) => {
              e.preventDefault();
              const values = Array.from(new FormData(e.currentTarget).values(), (v) => String(v).trim());
              change.mutate({ ...action, value: action.value ?? values.join(" ") });
            }}
          >
            {action.note && <p className={hint}>{action.note}</p>}
            {action.fields?.map(([label, v], i) => (
              <label className="block space-y-2 text-sm" key={label}>
                <span>{label}</span>
                {["dm", "broadcast"].includes(action.kind) ? (
                  <textarea
                    name="body"
                    required
                    maxLength={1500}
                    rows={6}
                    className="block w-full rounded-xl border border-white/10 bg-zinc-950 p-3"
                  />
                ) : (
                  <Input required autoComplete="off" name={String(i)} defaultValue={v} maxLength={70} />
                )}
              </label>
            ))}
            {paused && ["dm", "broadcast", "gb", "days", "discount"].includes(action.kind) && (
              <p className={hint}>پیام تا اتصال و فعال شدن ربات در صف می‌ماند.</p>
            )}
            <div className={actions}>
              <Button type="submit" disabled={change.isPending}>
                {change.isPending ? "در حال ثبت…" : "تأیید"}
              </Button>
              <Button
                type="button"
                variant="outline"
                onClick={() => setAction(undefined)}
                disabled={change.isPending}
              >
                انصراف
              </Button>
            </div>
          </form>
        </Modal>
      )}
    </div>
  );
}
