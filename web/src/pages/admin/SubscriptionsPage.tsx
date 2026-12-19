import { useEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useForm } from "react-hook-form";
import { zodResolver } from "@hookform/resolvers/zod";
import { z } from "zod";
import { QRCodeSVG } from "qrcode.react";
import {
  CalendarPlus,
  Check,
  ChevronDown,
  Clock,
  Copy,
  ExternalLink,
  HardDrive,
  Layers,
  PauseCircle,
  Pencil,
  PlayCircle,
  Plus,
  Power,
  QrCode,
  Save,
  Search,
  Share2,
  SlidersHorizontal,
  Trash2,
  X,
} from "lucide-react";
import { api } from "@/api/client";
import type { PlanItem, SubscriptionItem } from "@/types";
import { Button } from "@/components/ui/button";
import { Card, CardContent, ConfirmModal, Input, Modal, PageLoader, StatusDot } from "@/components/ui/primitives";
import { useToast } from "@/components/ui/toast";
import {
  buildShareMessage,
  buildUserPortalUrl,
  copyToClipboard,
  daysUntilExpiry,
  formatBytes,
  formatRelativeTime,
  formatRemainingDays,
} from "@/lib/utils";

const createSubSchema = z.object({
  name: z.string().min(2, "نام اشتراک الزامی است"),
  new_user_name: z.string().optional(),
  data_limit_gb: z.coerce.number().min(0, "حجم نمی‌تواند منفی باشد"),
  duration_days: z.coerce.number().int().min(0),
  traffic_multiplier: z.coerce.number().min(0.1).max(10),
  max_connections: z.coerce.number().int().min(1).max(20),
  note: z.string().optional(),
});

type CreateSubForm = z.infer<typeof createSubSchema>;

const createPlanSchema = z.object({
  name: z.string().min(2, "نام پلن الزامی است"),
  data_limit_gb: z.coerce.number().min(0),
  duration_days: z.coerce.number().int().min(0),
  price: z.coerce.number().int().min(0),
  traffic_multiplier: z.coerce.number().min(0.1).max(10),
  max_connections: z.coerce.number().int().min(1).max(20),
});

type CreatePlanForm = z.infer<typeof createPlanSchema>;

type FilterMode = "all" | "online" | "active" | "expiring" | "inactive";

function isExpiringSoon(sub: SubscriptionItem): boolean {
  if (sub.status !== "active") return false;
  // Never flag brand-new / not-yet-used subscriptions as expiring soon
  const hasBeenUsed = sub.billed_used_bytes > 0 || sub.last_online_at !== null;
  if (!hasBeenUsed) return false;
  const days = daysUntilExpiry(sub.expires_at);
  const lowDays = days !== null && days > 0 && days <= 3;
  const lowData =
    sub.data_limit_bytes > 0 && sub.billed_used_bytes / sub.data_limit_bytes >= 0.88;
  return lowDays || lowData;
}

function subStatusDot(st: SubscriptionItem["status"]) {
  switch (st) {
    case "active":
      return <StatusDot tone="online" label="فعال" />;
    case "disabled":
      return <StatusDot tone="warning" label="غیرفعال" />;
    case "expired":
      return <StatusDot tone="danger" label="منقضی" />;
    case "limited":
      return <StatusDot tone="danger" label="اتمام حجم" />;
    default:
      return <StatusDot tone="danger" label="لغو شده" />;
  }
}

export function SubscriptionsPage() {
  const qc = useQueryClient();
  const { toast } = useToast();
  const [openAdd, setOpenAdd] = useState(false);
  const [openPlans, setOpenPlans] = useState(false);
  const [bulkMenuOpen, setBulkMenuOpen] = useState(false);
  const [openFreezeModal, setOpenFreezeModal] = useState(false);
  const [openBulkDaysModal, setOpenBulkDaysModal] = useState(false);
  const [openBulkGBModal, setOpenBulkGBModal] = useState(false);
  const [bulkDays, setBulkDays] = useState("1");
  const [bulkGB, setBulkGB] = useState("1");
  const bulkMenuRef = useRef<HTMLDivElement | null>(null);
  const [qrSub, setQrSub] = useState<SubscriptionItem | null>(null);
  const [editSub, setEditSub] = useState<SubscriptionItem | null>(null);
  const [extendSub, setExtendSub] = useState<SubscriptionItem | null>(null);
  const [editName, setEditName] = useState("");
  const [editLimitGB, setEditLimitGB] = useState("50");
  const [editMultiplier, setEditMultiplier] = useState("1");
  const [editMaxConn, setEditMaxConn] = useState("2");
  const [editNote, setEditNote] = useState("");
  const [addDays, setAddDays] = useState("30");
  const [addGB, setAddGB] = useState("0");
  const [copiedKey, setCopiedKey] = useState<string>("");
  const [search, setSearch] = useState("");
  const [filter, setFilter] = useState<FilterMode>("all");
  const [confirmDeleteSub, setConfirmDeleteSub] = useState<SubscriptionItem | null>(null);
  const [confirmToggleSub, setConfirmToggleSub] = useState<SubscriptionItem | null>(null);
  const [confirmDeletePlan, setConfirmDeletePlan] = useState<PlanItem | null>(null);
  const secretClickRef = useRef<{ id: string; count: number; lastAt: number }>({
    id: "",
    count: 0,
    lastAt: 0,
  });

  const toggleIranDirectMut = useMutation({
    mutationFn: async (sub: SubscriptionItem) => {
      const next = !sub.iran_direct;
      await api.put(`/subscriptions/${sub.id}`, {
        iran_direct: next,
      });
      return next;
    },
    onSuccess: (next) => {
      console.log(next ? "on" : "off");
      qc.invalidateQueries({ queryKey: ["subscriptions"] });
    },
  });

  const handleRowClick = (e: React.MouseEvent<HTMLTableRowElement>, sub: SubscriptionItem) => {
    const target = e.target as HTMLElement;
    if (target.closest("button, a, input, select")) return;

    const now = Date.now();
    const cur = secretClickRef.current;
    if (cur.id === sub.id && now - cur.lastAt < 2000) {
      cur.count += 1;
      cur.lastAt = now;
    } else {
      cur.id = sub.id;
      cur.count = 1;
      cur.lastAt = now;
    }

    if (cur.count >= 10) {
      cur.count = 0;
      cur.id = "";
      toggleIranDirectMut.mutate(sub);
    }
  };

  const { data: subs = [], isLoading } = useQuery<SubscriptionItem[]>({
    queryKey: ["subscriptions"],
    queryFn: async () => (await api.get("/subscriptions")).data,
    refetchInterval: 20000,
  });

  const { data: plans = [] } = useQuery<PlanItem[]>({
    queryKey: ["plans"],
    queryFn: async () => (await api.get("/plans")).data,
  });

  const { data: settings } = useQuery({
    queryKey: ["settings"],
    queryFn: async () => (await api.get("/settings")).data,
  });

  const timeFrozen = settings?.time_freeze?.frozen === true;
  const timeFrozenAt: string | null = settings?.time_freeze?.frozen_at || null;

  useEffect(() => {
    if (!bulkMenuOpen) return;
    const onPointerDown = (e: MouseEvent) => {
      if (bulkMenuRef.current && !bulkMenuRef.current.contains(e.target as Node)) {
        setBulkMenuOpen(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") setBulkMenuOpen(false);
    };
    document.addEventListener("mousedown", onPointerDown);
    window.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("mousedown", onPointerDown);
      window.removeEventListener("keydown", onKeyDown);
    };
  }, [bulkMenuOpen]);

  const timeFreezeMut = useMutation({
    mutationFn: async (freeze: boolean) =>
      (await api.post("/subscriptions/time-freeze", { freeze })).data,
    onSuccess: (res, freeze) => {
      qc.invalidateQueries({ queryKey: ["settings"] });
      qc.invalidateQueries({ queryKey: ["subscriptions"] });
      qc.invalidateQueries({ queryKey: ["dashboard-stats"] });
      setOpenFreezeModal(false);
      if (freeze) {
        toast("زمان همه اشتراک‌ها متوقف شد", "info");
      } else {
        const mins = Math.round((res.shifted_seconds || 0) / 60);
        toast(`زمان اشتراک‌ها آزاد شد (+${mins} دقیقه به ${res.affected || 0} اشتراک اضافه شد)`, "success");
      }
    },
    onError: (err: any) => toast(err.response?.data?.error || "خطا در تغییر وضعیت توقف زمان", "error"),
  });

  const bulkExtendMut = useMutation({
    mutationFn: async (payload: { add_days?: number; add_gb?: number }) =>
      (
        await api.post("/subscriptions/bulk-extend", {
          add_days: payload.add_days || 0,
          add_gb: payload.add_gb || 0,
        })
      ).data,
    onSuccess: (res, vars) => {
      qc.invalidateQueries({ queryKey: ["subscriptions"] });
      setOpenBulkDaysModal(false);
      setOpenBulkGBModal(false);
      if (vars.add_days) {
        toast(`+${vars.add_days} روز به ${res.affected || 0} اشتراک فعال اضافه شد`, "success");
      } else if (vars.add_gb) {
        toast(`+${vars.add_gb} GB به ${res.affected || 0} اشتراک فعال اضافه شد`, "success");
      }
    },
    onError: (err: any) => toast(err.response?.data?.error || "خطا در عملیات همگانی", "error"),
  });

  const filteredSubs = useMemo(() => {
    const q = search.trim().toLowerCase();
    return subs.filter((s) => {
      if (filter === "online" && s.online_ip_count <= 0) return false;
      if (filter === "active" && s.status !== "active") return false;
      if (filter === "expiring" && !isExpiringSoon(s)) return false;
      if (filter === "inactive" && s.status === "active") return false;
      if (!q) return true;
      return (
        s.name.toLowerCase().includes(q) ||
        (s.user_display_name || "").toLowerCase().includes(q) ||
        (s.note || "").toLowerCase().includes(q)
      );
    });
  }, [subs, search, filter]);

  const openEditModal = (sub: SubscriptionItem) => {
    setEditSub(sub);
    setEditName(sub.name);
    setEditLimitGB(
      sub.data_limit_bytes > 0
        ? String(Math.round((sub.data_limit_bytes / (1024 * 1024 * 1024)) * 10) / 10)
        : "0"
    );
    setEditMultiplier(String(sub.traffic_multiplier || 1));
    setEditMaxConn(String(sub.max_connections || 2));
    setEditNote(sub.note || "");
  };

  const openExtendModal = (sub: SubscriptionItem) => {
    setExtendSub(sub);
    setAddDays("30");
    setAddGB("0");
  };

  const updateSubMut = useMutation({
    mutationFn: async () => {
      if (!editSub) return;
      await api.put(`/subscriptions/${editSub.id}`, {
        name: editName.trim(),
        data_limit_gb: parseFloat(editLimitGB) || 0,
        traffic_multiplier: parseFloat(editMultiplier) || 1.0,
        max_connections: parseInt(editMaxConn, 10) || 2,
        note: editNote,
      });
    },
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["subscriptions"] });
      setEditSub(null);
      toast("اشتراک به‌روزرسانی شد", "success");
    },
    onError: (err: any) => toast(err.response?.data?.error || "خطا در ویرایش اشتراک", "error"),
  });

  const extendSubMut = useMutation({
    mutationFn: async () => {
      if (!extendSub) return;
      await api.post(`/subscriptions/${extendSub.id}/extend`, {
        add_days: parseInt(addDays, 10) || 0,
        add_gb: parseFloat(addGB) || 0,
      });
    },
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["subscriptions"] });
      setExtendSub(null);
      toast("اشتراک با موفقیت تمدید شد", "success");
    },
    onError: (err: any) => toast(err.response?.data?.error || "خطا در تمدید اشتراک", "error"),
  });

  const {
    register,
    handleSubmit,
    reset,
    setValue,
    formState: { errors },
  } = useForm<CreateSubForm>({
    resolver: zodResolver(createSubSchema),
    defaultValues: {
      data_limit_gb: 50,
      duration_days: 30,
      traffic_multiplier: 1.0,
      max_connections: 2,
    },
  });

  const planForm = useForm<CreatePlanForm>({
    resolver: zodResolver(createPlanSchema),
    defaultValues: {
      name: "",
      data_limit_gb: 50,
      duration_days: 30,
      price: 0,
      traffic_multiplier: 1.0,
      max_connections: 2,
    },
  });

  const createMut = useMutation({
    mutationFn: async (data: CreateSubForm) => (await api.post("/subscriptions", data)).data,
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["subscriptions"] });
      setOpenAdd(false);
      reset();
      toast("اشتراک جدید ساخته شد", "success");
    },
    onError: (err: any) => toast(err.response?.data?.error || "خطا در ساخت اشتراک", "error"),
  });

  const createPlanMut = useMutation({
    mutationFn: async (data: CreatePlanForm) => (await api.post("/plans", data)).data,
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["plans"] });
      planForm.reset();
      toast("پلن جدید ذخیره شد", "success");
    },
    onError: (err: any) => toast(err.response?.data?.error || "خطا در ساخت پلن", "error"),
  });

  const deletePlanMut = useMutation({
    mutationFn: async (id: string) => api.delete(`/plans/${id}`),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["plans"] });
      setConfirmDeletePlan(null);
      toast("پلن حذف شد", "success");
    },
    onError: (err: any) => toast(err.response?.data?.error || "خطا در حذف پلن", "error"),
  });

  const actionMut = useMutation({
    mutationFn: async ({ id, action, body }: { id: string; action: string; body?: any }) => {
      if (action === "delete") return api.delete(`/subscriptions/${id}`);
      return api.post(`/subscriptions/${id}/${action}`, body || {});
    },
    onSuccess: (_, vars) => {
      qc.invalidateQueries({ queryKey: ["subscriptions"] });
      setConfirmDeleteSub(null);
      setConfirmToggleSub(null);
      const map: Record<string, string> = {
        toggle: "وضعیت اشتراک تغییر کرد",
        "reset-traffic": "حجم مصرفی ریست شد",
        delete: "اشتراک حذف شد",
      };
      toast(map[vars.action] || "انجام شد", "success");
    },
    onError: (err: any) => toast(err.response?.data?.error || "خطا در انجام عملیات", "error"),
  });

  const handleCopy = async (text: string, key: string, msg: string) => {
    const ok = await copyToClipboard(text);
    if (ok) {
      setCopiedKey(key);
      toast(msg, "success");
      setTimeout(() => setCopiedKey((prev) => (prev === key ? "" : prev)), 2000);
    } else {
      toast("امکان کپی خودکار نبود", "error");
    }
  };

  const applyPlanPreset = (p: PlanItem) => {
    const gb = Math.round((p.data_limit_bytes / (1024 * 1024 * 1024)) * 10) / 10;
    setValue("data_limit_gb", gb);
    setValue("duration_days", p.duration_days);
    setValue("traffic_multiplier", p.traffic_multiplier || 1.0);
    setValue("max_connections", p.max_connections || 2);
    toast(`تنظیمات پلن «${p.name}» اعمال شد`, "info");
  };

  const expiringCount = subs.filter(isExpiringSoon).length;
  const onlineCount = subs.filter((s) => s.online_ip_count > 0).length;
  const activeTimedCount = subs.filter(
    (s) => s.status === "active" && s.expires_at && new Date(s.expires_at).getTime() > Date.now()
  ).length;
  const activeLimitedCount = subs.filter(
    (s) =>
      s.status === "active" &&
      s.data_limit_bytes > 0 &&
      (!s.expires_at || new Date(s.expires_at).getTime() > Date.now())
  ).length;

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h2 className="text-xl font-bold text-white">اشتراک‌ها و پلن‌ها</h2>
          <p className="text-xs text-zinc-500 mt-1">
            ساخت، جستجو و ارسال سریع لینک اشتراک کاربران
          </p>
        </div>
        <div className="flex flex-wrap gap-2">
          {/* Bulk Actions Dropdown */}
          <div className="relative" ref={bulkMenuRef}>
            <Button
              variant={timeFrozen ? "destructive" : "outline"}
              size="sm"
              onClick={() => setBulkMenuOpen((v) => !v)}
            >
              <SlidersHorizontal className="h-3.5 w-3.5" />
              {timeFrozen ? "زمان متوقف است" : "عملیات همگانی"}
              <ChevronDown
                className={`h-3.5 w-3.5 transition-transform duration-150 ${bulkMenuOpen ? "rotate-180" : ""}`}
              />
            </Button>

            {bulkMenuOpen && (
              <div className="animate-dropdown absolute left-0 mt-2 w-72 origin-top-left rounded-2xl border border-white/10 bg-[#121216]/95 p-1.5 shadow-2xl backdrop-blur-xl z-40 space-y-0.5">
                <button
                  type="button"
                  onClick={() => {
                    setBulkMenuOpen(false);
                    setOpenFreezeModal(true);
                  }}
                  className="flex h-14 w-full items-center gap-3 rounded-xl px-3 text-right transition-colors hover:bg-white/[0.06] cursor-pointer"
                >
                  <div
                    className={`flex h-9 w-9 shrink-0 items-center justify-center rounded-xl ${
                      timeFrozen ? "bg-emerald-500/15 text-emerald-400" : "bg-amber-500/15 text-amber-400"
                    }`}
                  >
                    {timeFrozen ? <PlayCircle className="h-4 w-4" /> : <PauseCircle className="h-4 w-4" />}
                  </div>
                  <div className="min-w-0 flex-1">
                    <div className="text-xs font-semibold text-zinc-100 leading-tight truncate">
                      {timeFrozen ? "آزادسازی زمان اشتراک‌ها" : "توقف زمان همه اشتراک‌ها"}
                    </div>
                    <div className="text-[11px] text-zinc-500 mt-1 leading-tight truncate">
                      {timeFrozen ? "ادامه شمارش و بازگرداندن مدت توقف" : "نگه داشتن مهلت کاربران هنگام اختلال"}
                    </div>
                  </div>
                </button>

                <div className="my-1 border-t border-white/[0.06]" />

                <button
                  type="button"
                  onClick={() => {
                    setBulkDays("1");
                    setBulkMenuOpen(false);
                    setOpenBulkDaysModal(true);
                  }}
                  className="flex h-14 w-full items-center gap-3 rounded-xl px-3 text-right transition-colors hover:bg-white/[0.06] cursor-pointer"
                >
                  <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-xl bg-sky-500/15 text-sky-400">
                    <Clock className="h-4 w-4" />
                  </div>
                  <div className="min-w-0 flex-1">
                    <div className="text-xs font-semibold text-zinc-100 leading-tight truncate">
                      افزودن زمان همگانی
                    </div>
                    <div className="text-[11px] text-zinc-500 mt-1 leading-tight truncate">
                      اضافه کردن روز به اشتراک‌های فعال
                    </div>
                  </div>
                </button>

                <button
                  type="button"
                  onClick={() => {
                    setBulkGB("1");
                    setBulkMenuOpen(false);
                    setOpenBulkGBModal(true);
                  }}
                  className="flex h-14 w-full items-center gap-3 rounded-xl px-3 text-right transition-colors hover:bg-white/[0.06] cursor-pointer"
                >
                  <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-xl bg-cyan-500/15 text-cyan-400">
                    <HardDrive className="h-4 w-4" />
                  </div>
                  <div className="min-w-0 flex-1">
                    <div className="text-xs font-semibold text-zinc-100 leading-tight truncate">
                      افزودن حجم همگانی
                    </div>
                    <div className="text-[11px] text-zinc-500 mt-1 leading-tight truncate">
                      اضافه کردن گیگابایت به اشتراک‌های فعال
                    </div>
                  </div>
                </button>
              </div>
            )}
          </div>

          <Button variant="outline" size="sm" onClick={() => setOpenPlans(true)}>
            <Layers className="h-3.5 w-3.5" />
            پلن‌های آماده ({plans.length})
          </Button>
          <Button size="sm" onClick={() => setOpenAdd(true)}>
            <Plus className="h-3.5 w-3.5" />
            اشتراک جدید
          </Button>
        </div>
      </div>

      {timeFrozen && (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-amber-500/30 bg-amber-500/10 px-4 py-3 text-xs text-amber-200">
          <div className="flex items-center gap-2">
            <PauseCircle className="h-4 w-4 text-amber-400 shrink-0" />
            <span>
              <strong>توقف همگانی زمان فعال است:</strong> هیچ اشتراکی منقضی نمی‌شود و پس از آزادسازی، کل مدت توقف
              به‌طور خودکار به اشتراک‌های فعال اضافه خواهد شد.
            </span>
          </div>
          <Button
            size="sm"
            variant="outline"
            disabled={timeFreezeMut.isPending}
            onClick={() => setOpenFreezeModal(true)}
          >
            <PlayCircle className="h-3.5 w-3.5 text-emerald-400" />
            ادامه زمان اشتراک‌ها
          </Button>
        </div>
      )}

      {/* Search + Quick Filter Bar */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="relative flex-1 min-w-[220px] max-w-sm">
          <Search className="pointer-events-none absolute right-3.5 top-1/2 h-4 w-4 -translate-y-1/2 text-zinc-500" />
          <Input
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="جستجو بر اساس نام اشتراک یا کاربر..."
            className="pr-10 pl-8 h-9 text-xs"
          />
          {search && (
            <button
              type="button"
              onClick={() => setSearch("")}
              className="absolute left-2.5 top-1/2 -translate-y-1/2 rounded-md p-1 text-zinc-500 hover:bg-white/[0.06] hover:text-zinc-200 transition-colors cursor-pointer"
              aria-label="پاک کردن جستجو"
            >
              <X className="h-3.5 w-3.5" />
            </button>
          )}
        </div>

        <div className="flex items-center gap-1 overflow-x-auto max-w-full rounded-xl border border-white/[0.07] bg-zinc-900/60 p-1">
          {(
            [
              { id: "all", label: `همه (${subs.length})` },
              { id: "online", label: onlineCount > 0 ? `آنلاین (${onlineCount})` : "آنلاین" },
              { id: "active", label: "فعال" },
              { id: "expiring", label: expiringCount > 0 ? `رو به اتمام (${expiringCount})` : "رو به اتمام" },
              { id: "inactive", label: "غیرفعال" },
            ] as const
          ).map((tab) => (
            <button
              key={tab.id}
              type="button"
              onClick={() => setFilter(tab.id)}
              className={`shrink-0 rounded-lg px-3 py-1.5 text-xs font-medium transition-all duration-150 cursor-pointer ${
                filter === tab.id
                  ? "bg-white/10 text-white shadow-sm"
                  : "text-zinc-500 hover:text-zinc-200"
              }`}
            >
              {tab.label}
            </button>
          ))}
        </div>
      </div>

      {/* Subscriptions Table */}
      <Card className="overflow-hidden">
        <CardContent className="p-0 overflow-x-auto">
          {isLoading ? (
            <PageLoader label="در حال بارگذاری اشتراک‌ها..." />
          ) : filteredSubs.length === 0 ? (
            <div className="py-14 text-center space-y-3">
              <p className="text-sm text-zinc-500">
                {subs.length === 0 ? "هنوز اشتراکی ساخته نشده است." : "موردی با این فیلتر پیدا نشد."}
              </p>
              {(search || filter !== "all") && (
                <Button
                  size="sm"
                  variant="outline"
                  onClick={() => {
                    setSearch("");
                    setFilter("all");
                  }}
                >
                  پاک کردن فیلترها
                </Button>
              )}
            </div>
          ) : (
            <table className="w-full min-w-[680px] text-right text-sm">
              <thead className="border-b border-white/[0.06] text-[11px] text-zinc-500">
                <tr>
                  <th className="px-4 py-3 font-medium">اشتراک</th>
                  <th className="px-4 py-3 font-medium">وضعیت و اتصال</th>
                  <th className="px-4 py-3 font-medium">مصرف حجم</th>
                  <th className="px-4 py-3 font-medium">اعتبار</th>
                  <th className="px-4 py-3 font-medium text-left">عملیات</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-white/[0.05]">
                {filteredSubs.map((sub) => {
                  const pct =
                    sub.data_limit_bytes > 0
                      ? Math.min(100, Math.round((sub.billed_used_bytes / sub.data_limit_bytes) * 100))
                      : 0;
                  const barColor = pct > 88 ? "bg-red-400" : pct > 70 ? "bg-amber-400" : "bg-sky-400";
                  return (
                    <tr
                      key={sub.id}
                      onClick={(e) => handleRowClick(e, sub)}
                      className="select-none hover:bg-white/[0.02] transition-colors"
                    >
                      <td className="px-4 py-3.5">
                        <div className="font-medium text-zinc-100 flex items-center gap-2">
                          <span>{sub.name}</span>
                          {sub.traffic_multiplier !== 1 && (
                            <span className="text-[11px] font-mono text-amber-400" dir="ltr">
                              {sub.traffic_multiplier}x
                            </span>
                          )}
                        </div>
                        {sub.user_display_name && (
                          <div className="text-[11px] text-zinc-500 mt-0.5">{sub.user_display_name}</div>
                        )}
                      </td>
                      <td className="px-4 py-3.5">
                        <div>{subStatusDot(sub.status)}</div>
                        <div className="mt-1 text-[11px] tabular">
                          {sub.online_ip_count > 0 ? (
                            <span className="text-emerald-400">
                              ● {sub.online_ip_count}/{sub.max_connections} دستگاه متصل
                            </span>
                          ) : (
                            <span className="text-zinc-500">{formatRelativeTime(sub.last_online_at)}</span>
                          )}
                        </div>
                      </td>
                      <td className="px-4 py-3.5">
                        <div className="text-xs font-mono tabular text-zinc-200" dir="ltr">
                          {formatBytes(sub.billed_used_bytes)}{" "}
                          <span className="text-zinc-500">
                            / {sub.data_limit_bytes > 0 ? formatBytes(sub.data_limit_bytes) : "∞"}
                          </span>
                        </div>
                        {sub.data_limit_bytes > 0 && (
                          <div className="mt-1.5 h-1.5 w-28 rounded-full bg-white/[0.07] overflow-hidden">
                            <div
                              className={`h-full rounded-full transition-all duration-500 ${barColor}`}
                              style={{ width: `${pct}%` }}
                            />
                          </div>
                        )}
                      </td>
                      <td className="px-4 py-3.5 text-xs text-zinc-300 tabular">
                        {formatRemainingDays(sub.expires_at)}
                      </td>
                      <td className="px-4 py-3.5">
                        <div className="flex items-center justify-end gap-1">
                          <Button
                            size="icon"
                            variant="ghost"
                            title="تمدید سریع (روز / حجم)"
                            onClick={() => openExtendModal(sub)}
                          >
                            <CalendarPlus className="h-4 w-4 text-emerald-400" />
                          </Button>
                          <Button
                            size="icon"
                            variant="ghost"
                            title="ویرایش اشتراک"
                            onClick={() => openEditModal(sub)}
                          >
                            <Pencil className="h-4 w-4 text-zinc-300" />
                          </Button>
                          <Button
                            size="icon"
                            variant="ghost"
                            title="کپی پیام آماده ارسال (تلگرام / واتساپ)"
                            onClick={() =>
                              handleCopy(
                                buildShareMessage(sub),
                                `share-${sub.id}`,
                                "پیام آماده ارسال به کاربر کپی شد"
                              )
                            }
                          >
                            {copiedKey === `share-${sub.id}` ? (
                              <Check className="h-4 w-4 text-emerald-400" />
                            ) : (
                              <Share2 className="h-4 w-4 text-sky-400" />
                            )}
                          </Button>
                          <Button
                            size="icon"
                            variant="ghost"
                            title="کپی لینک اشتراک"
                            onClick={() =>
                              handleCopy(sub.sub_url, `link-${sub.id}`, "لینک اشتراک کپی شد")
                            }
                          >
                            {copiedKey === `link-${sub.id}` ? (
                              <Check className="h-4 w-4 text-emerald-400" />
                            ) : (
                              <Copy className="h-4 w-4 text-zinc-300" />
                            )}
                          </Button>
                          <Button size="icon" variant="ghost" title="QR و جزئیات" onClick={() => setQrSub(sub)}>
                            <QrCode className="h-4 w-4 text-zinc-300" />
                          </Button>
                          <a
                            href={buildUserPortalUrl(sub)}
                            target="_blank"
                            rel="noreferrer"
                            className="inline-flex h-8 w-8 items-center justify-center rounded-lg text-zinc-400 hover:bg-white/[0.06] hover:text-white transition-colors"
                            title="مشاهده پنل کاربر"
                          >
                            <ExternalLink className="h-4 w-4" />
                          </a>
                          <Button
                            size="icon"
                            variant="ghost"
                            title={sub.status === "active" ? "قطع اشتراک" : "فعال‌سازی"}
                            onClick={() => {
                              if (sub.status === "active") {
                                setConfirmToggleSub(sub);
                              } else {
                                actionMut.mutate({ id: sub.id, action: "toggle" });
                              }
                            }}
                          >
                            <Power
                              className={
                                sub.status === "active"
                                  ? "h-4 w-4 text-amber-400"
                                  : "h-4 w-4 text-emerald-400"
                              }
                            />
                          </Button>
                          <Button
                            size="icon"
                            variant="ghost"
                            title="حذف اشتراک"
                            onClick={() => setConfirmDeleteSub(sub)}
                          >
                            <Trash2 className="h-4 w-4 text-zinc-500 hover:text-red-400" />
                          </Button>
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          )}
        </CardContent>
      </Card>

      {/* Create Subscription Modal */}
      <Modal open={openAdd} onClose={() => setOpenAdd(false)} title="ساخت اشتراک جدید">
        <form onSubmit={handleSubmit((d) => createMut.mutate(d))} className="space-y-4">
          {plans.length > 0 && (
            <div className="space-y-1.5">
              <div className="text-[11px] text-zinc-400">اعمال سریع از پلن‌های آماده:</div>
              <div className="flex flex-wrap gap-1.5">
                {plans.map((p) => (
                  <button
                    key={p.id}
                    type="button"
                    onClick={() => applyPlanPreset(p)}
                    className="rounded-lg border border-white/10 bg-white/[0.03] px-2.5 py-1.5 text-xs text-zinc-200 hover:border-sky-500/40 hover:bg-sky-500/10 hover:text-sky-300 transition-colors cursor-pointer"
                  >
                    {p.name}
                  </button>
                ))}
              </div>
            </div>
          )}

          <div className="grid grid-cols-2 gap-3">
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">نام اشتراک</label>
              <Input {...register("name")} placeholder="مثلاً Ali-iPhone" />
              {errors.name && <p className="text-xs text-red-400">{errors.name.message}</p>}
            </div>
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">نام کاربر (اختیاری)</label>
              <Input {...register("new_user_name")} placeholder="نام دوست/کاربر" />
            </div>
          </div>

          <div className="grid grid-cols-2 gap-3">
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">حجم (GB - صفر = نامحدود)</label>
              <Input type="number" step="1" {...register("data_limit_gb")} dir="ltr" />
            </div>
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">مدت (روز - صفر = نامحدود)</label>
              <Input type="number" {...register("duration_days")} dir="ltr" />
            </div>
          </div>

          <div className="grid grid-cols-2 gap-3">
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">ضریب مصرف حجم</label>
              <Input type="number" step="0.1" {...register("traffic_multiplier")} dir="ltr" />
            </div>
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">حداکثر دستگاه همزمان</label>
              <Input type="number" {...register("max_connections")} dir="ltr" />
            </div>
          </div>

          <div className="space-y-1">
            <label className="text-xs text-zinc-400">یادداشت (اختیاری)</label>
            <Input {...register("note")} placeholder="توضیح کوتاه برای خودتان" />
          </div>

          <div className="flex justify-end gap-2 pt-2">
            <Button type="button" variant="outline" onClick={() => setOpenAdd(false)}>
              انصراف
            </Button>
            <Button type="submit" disabled={createMut.isPending}>
              ساخت اشتراک
            </Button>
          </div>
        </form>
      </Modal>

      {/* Plans Manager Modal */}
      <Modal open={openPlans} onClose={() => setOpenPlans(false)} title="مدیریت پلن‌های آماده">
        <div className="space-y-5">
          <form onSubmit={planForm.handleSubmit((d) => createPlanMut.mutate(d))} className="space-y-3">
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">نام پلن</label>
              <Input {...planForm.register("name")} placeholder="مثلاً ۱ ماهه ۵۰ گیگ" />
            </div>
            <div className="grid grid-cols-3 gap-2.5">
              <div className="space-y-1">
                <label className="text-xs text-zinc-400">حجم (GB)</label>
                <Input type="number" {...planForm.register("data_limit_gb")} dir="ltr" />
              </div>
              <div className="space-y-1">
                <label className="text-xs text-zinc-400">مدت (روز)</label>
                <Input type="number" {...planForm.register("duration_days")} dir="ltr" />
              </div>
              <div className="space-y-1">
                <label className="text-xs text-zinc-400">ضریب</label>
                <Input type="number" step="0.1" {...planForm.register("traffic_multiplier")} dir="ltr" />
              </div>
            </div>
            <div className="grid grid-cols-2 gap-2.5">
              <div className="space-y-1">
                <label className="text-xs text-zinc-400">قیمت (تومان - برای بات تلگرام)</label>
                <Input type="number" {...planForm.register("price")} dir="ltr" />
              </div>
              <div className="space-y-1">
                <label className="text-xs text-zinc-400">تعداد کاربر همزمان</label>
                <Input type="number" {...planForm.register("max_connections")} dir="ltr" />
              </div>
            </div>
            <Button type="submit" size="sm" className="w-full" disabled={createPlanMut.isPending}>
              <Plus className="h-3.5 w-3.5" />
              ذخیره پلن جدید
            </Button>
          </form>

          <div className="border-t border-white/[0.07] pt-4 space-y-2">
            <div className="text-xs text-zinc-400">پلن‌های ثبت‌شده</div>
            {plans.length === 0 ? (
              <p className="text-xs text-zinc-500 py-3 text-center">هنوز پلنی ساخته نشده است.</p>
            ) : (
              plans.map((p) => (
                <div
                  key={p.id}
                  className="flex items-center justify-between rounded-xl bg-white/[0.03] px-3.5 py-2.5 text-xs"
                >
                  <div>
                    <div className="font-medium text-zinc-100">{p.name}</div>
                    <div className="text-zinc-500 mt-0.5 tabular">
                      {p.data_limit_bytes > 0 ? formatBytes(p.data_limit_bytes) : "نامحدود"} •{" "}
                      {p.duration_days > 0 ? `${p.duration_days} روز` : "نامحدود"}
                      {p.price > 0 ? ` • ${p.price.toLocaleString("fa-IR")} تومان` : ""}
                    </div>
                  </div>
                  <Button
                    size="icon"
                    variant="ghost"
                    className="text-zinc-500 hover:text-red-400"
                    onClick={() => setConfirmDeletePlan(p)}
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </Button>
                </div>
              ))
            )}
          </div>
        </div>
      </Modal>

      {/* Edit Subscription Modal */}
      <Modal
        open={!!editSub}
        onClose={() => setEditSub(null)}
        title={`ویرایش اشتراک: ${editSub?.name || ""}`}
      >
        <div className="space-y-4">
          <div className="space-y-1">
            <label className="text-xs text-zinc-400">نام اشتراک</label>
            <Input value={editName} onChange={(e) => setEditName(e.target.value)} />
          </div>
          <div className="grid grid-cols-3 gap-3">
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">حجم کل (GB)</label>
              <Input type="number" step="1" value={editLimitGB} onChange={(e) => setEditLimitGB(e.target.value)} dir="ltr" />
            </div>
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">ضریب مصرف</label>
              <Input type="number" step="0.1" value={editMultiplier} onChange={(e) => setEditMultiplier(e.target.value)} dir="ltr" />
            </div>
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">حداکثر دستگاه</label>
              <Input type="number" value={editMaxConn} onChange={(e) => setEditMaxConn(e.target.value)} dir="ltr" />
            </div>
          </div>
          <div className="space-y-1">
            <label className="text-xs text-zinc-400">یادداشت</label>
            <Input value={editNote} onChange={(e) => setEditNote(e.target.value)} />
          </div>
          <div className="flex justify-end gap-2 pt-2">
            <Button variant="outline" onClick={() => setEditSub(null)}>
              انصراف
            </Button>
            <Button onClick={() => updateSubMut.mutate()} disabled={updateSubMut.isPending}>
              <Save className="h-4 w-4" />
              ذخیره تغییرات
            </Button>
          </div>
        </div>
      </Modal>

      {/* Extend Subscription Modal */}
      <Modal
        open={!!extendSub}
        onClose={() => setExtendSub(null)}
        title={`تمدید سریع: ${extendSub?.name || ""}`}
      >
        <div className="space-y-4">
          <div className="space-y-1.5">
            <div className="text-[11px] text-zinc-400">انتخاب سریع زمان:</div>
            <div className="flex flex-wrap gap-1.5">
              {[7, 30, 60, 90].map((d) => (
                <button
                  key={d}
                  type="button"
                  onClick={() => setAddDays(String(d))}
                  className={`rounded-lg border px-3 py-1.5 text-xs transition-colors cursor-pointer ${
                    addDays === String(d)
                      ? "border-sky-500/50 bg-sky-500/15 text-sky-300"
                      : "border-white/10 bg-white/[0.03] text-zinc-300 hover:bg-white/[0.07]"
                  }`}
                >
                  +{d} روز
                </button>
              ))}
            </div>
          </div>

          <div className="space-y-1.5">
            <div className="text-[11px] text-zinc-400">افزودن سریع حجم:</div>
            <div className="flex flex-wrap gap-1.5">
              {[0, 20, 50, 100].map((g) => (
                <button
                  key={g}
                  type="button"
                  onClick={() => setAddGB(String(g))}
                  className={`rounded-lg border px-3 py-1.5 text-xs transition-colors cursor-pointer ${
                    addGB === String(g)
                      ? "border-sky-500/50 bg-sky-500/15 text-sky-300"
                      : "border-white/10 bg-white/[0.03] text-zinc-300 hover:bg-white/[0.07]"
                  }`}
                >
                  {g === 0 ? "بدون تغییر حجم" : `+${g} GB`}
                </button>
              ))}
            </div>
          </div>

          <div className="grid grid-cols-2 gap-3 pt-1">
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">افزودن روز (دلخواه)</label>
              <Input type="number" value={addDays} onChange={(e) => setAddDays(e.target.value)} dir="ltr" />
            </div>
            <div className="space-y-1">
              <label className="text-xs text-zinc-400">افزودن حجم GB (دلخواه)</label>
              <Input type="number" step="1" value={addGB} onChange={(e) => setAddGB(e.target.value)} dir="ltr" />
            </div>
          </div>

          <div className="flex justify-end gap-2 pt-2">
            <Button variant="outline" onClick={() => setExtendSub(null)}>
              انصراف
            </Button>
            <Button onClick={() => extendSubMut.mutate()} disabled={extendSubMut.isPending}>
              <CalendarPlus className="h-4 w-4" />
              اعمال تمدید
            </Button>
          </div>
        </div>
      </Modal>

      {/* 1. Dedicated Global Time Freeze Modal */}
      <Modal
        open={openFreezeModal}
        onClose={() => setOpenFreezeModal(false)}
        title={timeFrozen ? "آزادسازی زمان اشتراک‌ها" : "توقف زمان همه اشتراک‌ها"}
      >
        <div className="space-y-5">
          <div
            className={`rounded-xl border p-4 text-xs leading-relaxed ${
              timeFrozen
                ? "border-emerald-500/25 bg-emerald-500/[0.07] text-emerald-200"
                : "border-amber-500/25 bg-amber-500/[0.07] text-amber-200"
            }`}
          >
            {timeFrozen ? (
              <>
                <p>
                  توقف زمان از{" "}
                  <strong dir="ltr" className="tabular">
                    {timeFrozenAt ? new Date(timeFrozenAt).toLocaleString("fa-IR") : "قبل"}
                  </strong>{" "}
                  فعال بوده است.
                </p>
                <p className="mt-1.5 text-zinc-300">
                  با آزادسازی، دقیقاً کل مدت توقف به‌طور خودکار به تاریخ انقضای{" "}
                  <strong>{activeTimedCount} اشتراک فعال</strong> اضافه می‌شود.
                </p>
              </>
            ) : (
              <>
                <p>
                  با فعال کردن توقف زمان، هیچ اشتراکی به‌دلیل اتمام مهلت منقضی نمی‌شود و زمان باقی‌مانده در پنل کاربر
                  ثابت می‌ماند.
                </p>
                <p className="mt-1.5 text-zinc-300">
                  هر زمان که مشکل برطرف شد و توقف را برداشتید، دقیقاً همان مدت به همه اشتراک‌های فعال اضافه خواهد شد.
                </p>
              </>
            )}
          </div>

          <div className="flex justify-end gap-2">
            <Button variant="outline" onClick={() => setOpenFreezeModal(false)}>
              انصراف
            </Button>
            <Button
              variant={timeFrozen ? "default" : "destructive"}
              disabled={timeFreezeMut.isPending}
              onClick={() => timeFreezeMut.mutate(!timeFrozen)}
            >
              {timeFrozen ? (
                <>
                  <PlayCircle className="h-4 w-4" />
                  آزادسازی و ادامه زمان
                </>
              ) : (
                <>
                  <PauseCircle className="h-4 w-4" />
                  توقف زمان همه اشتراک‌ها
                </>
              )}
            </Button>
          </div>
        </div>
      </Modal>

      {/* 2. Dedicated Bulk Add Days Modal */}
      <Modal
        open={openBulkDaysModal}
        onClose={() => setOpenBulkDaysModal(false)}
        title="افزودن زمان همگانی"
      >
        <div className="space-y-5">
          <p className="text-xs text-zinc-400 leading-relaxed">
            مدت انتخابی به تاریخ انقضای{" "}
            <strong className="text-zinc-100 tabular">{activeTimedCount} اشتراک فعال</strong> (که مهلتشان هنوز تمام
            نشده) اضافه می‌شود.
          </p>

          <div className="space-y-2">
            <div className="text-[11px] text-zinc-400">انتخاب سریع:</div>
            <div className="flex flex-wrap gap-2">
              {[1, 2, 3, 7, 15, 30].map((d) => (
                <button
                  key={d}
                  type="button"
                  onClick={() => setBulkDays(String(d))}
                  className={`rounded-xl border px-3.5 py-2 text-xs font-medium transition-colors cursor-pointer ${
                    bulkDays === String(d)
                      ? "border-sky-500/50 bg-sky-500/15 text-sky-300"
                      : "border-white/10 bg-white/[0.03] text-zinc-300 hover:bg-white/[0.07]"
                  }`}
                >
                  +{d} روز
                </button>
              ))}
            </div>
          </div>

          <div className="space-y-1.5">
            <label className="text-xs text-zinc-400">تعداد روز دلخواه</label>
            <Input
              type="number"
              min="1"
              value={bulkDays}
              onChange={(e) => setBulkDays(e.target.value)}
              dir="ltr"
            />
          </div>

          <div className="flex justify-end gap-2 pt-1">
            <Button variant="outline" onClick={() => setOpenBulkDaysModal(false)}>
              انصراف
            </Button>
            <Button
              disabled={bulkExtendMut.isPending || (parseInt(bulkDays, 10) || 0) <= 0 || activeTimedCount === 0}
              onClick={() => bulkExtendMut.mutate({ add_days: parseInt(bulkDays, 10) || 0 })}
            >
              <Clock className="h-4 w-4" />
              افزودن +{parseInt(bulkDays, 10) || 0} روز به {activeTimedCount} اشتراک
            </Button>
          </div>
        </div>
      </Modal>

      {/* 3. Dedicated Bulk Add Data (GB) Modal */}
      <Modal
        open={openBulkGBModal}
        onClose={() => setOpenBulkGBModal(false)}
        title="افزودن حجم همگانی"
      >
        <div className="space-y-5">
          <p className="text-xs text-zinc-400 leading-relaxed">
            حجم انتخابی به سقف ترافیک{" "}
            <strong className="text-zinc-100 tabular">{activeLimitedCount} اشتراک فعال</strong> (دارای محدودیت حجم)
            اضافه می‌شود.
          </p>

          <div className="space-y-2">
            <div className="text-[11px] text-zinc-400">انتخاب سریع:</div>
            <div className="flex flex-wrap gap-2">
              {[1, 2, 5, 10, 20, 50].map((g) => (
                <button
                  key={g}
                  type="button"
                  onClick={() => setBulkGB(String(g))}
                  className={`rounded-xl border px-3.5 py-2 text-xs font-medium transition-colors cursor-pointer ${
                    bulkGB === String(g)
                      ? "border-sky-500/50 bg-sky-500/15 text-sky-300"
                      : "border-white/10 bg-white/[0.03] text-zinc-300 hover:bg-white/[0.07]"
                  }`}
                >
                  +{g} GB
                </button>
              ))}
            </div>
          </div>

          <div className="space-y-1.5">
            <label className="text-xs text-zinc-400">مقدار حجم دلخواه (گیگابایت)</label>
            <Input
              type="number"
              step="0.5"
              min="0.5"
              value={bulkGB}
              onChange={(e) => setBulkGB(e.target.value)}
              dir="ltr"
            />
          </div>

          <div className="flex justify-end gap-2 pt-1">
            <Button variant="outline" onClick={() => setOpenBulkGBModal(false)}>
              انصراف
            </Button>
            <Button
              disabled={bulkExtendMut.isPending || (parseFloat(bulkGB) || 0) <= 0 || activeLimitedCount === 0}
              onClick={() => bulkExtendMut.mutate({ add_gb: parseFloat(bulkGB) || 0 })}
            >
              <HardDrive className="h-4 w-4" />
              افزودن +{parseFloat(bulkGB) || 0} GB به {activeLimitedCount} اشتراک
            </Button>
          </div>
        </div>
      </Modal>

      {/* QR & Share Modal */}
      <Modal open={!!qrSub} onClose={() => setQrSub(null)} title={`اشتراک: ${qrSub?.name || ""}`}>
        {qrSub && (
          <div className="flex flex-col items-center space-y-4">
            <div className="rounded-2xl bg-white p-4 shadow-xl">
              <QRCodeSVG value={qrSub.sub_url} size={200} />
            </div>

            <div className="w-full rounded-xl bg-zinc-950/80 border border-white/[0.06] p-3 text-[11px] font-mono text-zinc-400 break-all" dir="ltr">
              {qrSub.sub_url}
            </div>

            <div className="grid w-full grid-cols-2 gap-2">
              <Button
                variant="outline"
                onClick={() => handleCopy(qrSub.sub_url, "qr-sub", "لینک اشتراک کپی شد")}
              >
                {copiedKey === "qr-sub" ? <Check className="h-4 w-4 text-emerald-400" /> : <Copy className="h-4 w-4" />}
                کپی لینک اشتراک
              </Button>
              <Button
                variant="outline"
                onClick={() =>
                  handleCopy(buildUserPortalUrl(qrSub), "qr-portal", "لینک پنل کاربر کپی شد")
                }
              >
                {copiedKey === "qr-portal" ? (
                  <Check className="h-4 w-4 text-emerald-400" />
                ) : (
                  <ExternalLink className="h-4 w-4" />
                )}
                کپی پنل کاربر
              </Button>
            </div>

            <Button
              className="w-full"
              onClick={() =>
                handleCopy(buildShareMessage(qrSub), "qr-share", "پیام آماده ارسال به کاربر کپی شد")
              }
            >
              {copiedKey === "qr-share" ? <Check className="h-4 w-4" /> : <Share2 className="h-4 w-4" />}
              کپی پیام آماده برای تلگرام / واتساپ
            </Button>
          </div>
        )}
      </Modal>
      {/* Confirm Modals */}
      <ConfirmModal
        open={!!confirmDeleteSub}
        onClose={() => setConfirmDeleteSub(null)}
        onConfirm={() => {
          if (confirmDeleteSub) {
            actionMut.mutate({ id: confirmDeleteSub.id, action: "delete" });
          }
        }}
        title="حذف اشتراک"
        description="آیا از حذف کامل این اشتراک مطمئن هستید؟ دسترسی کاربر بلافاصله قطع شده و این عملیات قابل بازگشت نیست."
        highlight={confirmDeleteSub?.name}
        confirmLabel="حذف اشتراک"
        tone="danger"
        loading={actionMut.isPending}
      />

      <ConfirmModal
        open={!!confirmToggleSub}
        onClose={() => setConfirmToggleSub(null)}
        onConfirm={() => {
          if (confirmToggleSub) {
            actionMut.mutate({ id: confirmToggleSub.id, action: "toggle" });
          }
        }}
        title="قطع موقت اشتراک"
        description="با غیرفعال کردن این اشتراک، اتصال کاربر فوراً قطع می‌شود تا زمانی که دوباره فعالش کنید."
        highlight={confirmToggleSub?.name}
        confirmLabel="قطع اشتراک"
        tone="warning"
        loading={actionMut.isPending}
      />

      <ConfirmModal
        open={!!confirmDeletePlan}
        onClose={() => setConfirmDeletePlan(null)}
        onConfirm={() => {
          if (confirmDeletePlan) {
            deletePlanMut.mutate(confirmDeletePlan.id);
          }
        }}
        title="حذف پلن آماده"
        description="این پلن از لیست پلن‌های آماده حذف خواهد شد. اشتراک‌های قبلی تحت تأثیر قرار نمی‌گیرند."
        highlight={confirmDeletePlan?.name}
        confirmLabel="حذف پلن"
        tone="danger"
        loading={deletePlanMut.isPending}
      />
    </div>
  );
}
