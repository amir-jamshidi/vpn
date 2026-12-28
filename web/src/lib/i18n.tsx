import React, { createContext, useContext, useEffect, useState } from "react";

export type Locale = "fa" | "en";

const STORAGE_KEY = "atlasvpn_admin_locale";

const dict: Record<Locale, Record<string, string>> = {
  fa: {
    "app.subtitle": "مرکز کنترل شبکه",
    "nav.dashboard": "داشبورد",
    "nav.nodes": "سرورها و مسیرها",
    "nav.topology": "طراح توپولوژی",
    "nav.diagnostics": "عیب‌یابی و ناوگان",
    "nav.subscriptions": "اشتراک‌ها و پلن‌ها",
    "nav.telegram": "ربات تلگرام",
    "nav.finance": "مالی و حسابداری",
    "nav.settings": "تنظیمات",
    "nav.killswitch": "خاموشی اضطراری",
    "nav.logout": "خروج از حساب",
    "topology.title": "طراح بصری توپولوژی شبکه",
    "topology.subtitle": "مدیریت ایزومتریک سرورها، لینک‌های دوطرفه، حالت Automatic و پیش‌نمایش تغییرات قبل از اعمال",
    "topology.saveLayout": "ذخیره چیدمان",
    "topology.newLink": "لینک تانل جدید",
    "topology.snap": "چسبیدن به شبکه",
    "topology.tableView": "نمای جدول و فرم",
    "topology.canvasView": "نمای ایزومتریک",
    "topology.saveNote": "ذخیره مختصات هیچ تغییری روی سرورها اعمال نمی‌کند.",
    "tunnel.mode.forward": "مستقیم (Direct / Edge→Exit)",
    "tunnel.mode.reverse": "معکوس (Reverse / Exit→Edge)",
    "tunnel.mode.automatic": "خودکار دوطرفه (Automatic)",
    "tunnel.mode.kernel": "کرنل لینوکس (Kernel)",
    "tunnel.testBoth": "تست هر دو جهت",
    "tunnel.preview": "پیش‌نمایش پلن",
    "tunnel.apply": "تایید و اعمال پلن",
    "diag.title": "عیب‌یابی، ناوگان و بودجه‌ها",
    "diag.subtitle": "گزارش فقط‌خواندنی، تعمیرات محدود با تایید، ثبت‌نام ناوگان، بنچمارک مسیر و وب‌هوک‌های هشدار",
  },
  en: {
    "app.subtitle": "Network Control Plane",
    "nav.dashboard": "Dashboard",
    "nav.nodes": "Nodes & Routes",
    "nav.topology": "Topology Designer",
    "nav.diagnostics": "Diagnostics & Fleet",
    "nav.subscriptions": "Subscriptions & Plans",
    "nav.telegram": "Telegram Bot",
    "nav.finance": "Finance & Ledger",
    "nav.settings": "Settings",
    "nav.killswitch": "Emergency Kill Switch",
    "nav.logout": "Sign Out",
    "topology.title": "Visual Network Topology Designer",
    "topology.subtitle": "Isometric server graph, pooled & Automatic links, port previews, and two-peer plan/apply",
    "topology.saveLayout": "Save Layout",
    "topology.newLink": "New Tunnel Link",
    "topology.snap": "Snap to Grid",
    "topology.tableView": "Table & Form View",
    "topology.canvasView": "Isometric Canvas",
    "topology.saveNote": "Saving coordinates never deploys infrastructure changes.",
    "tunnel.mode.forward": "Direct (Edge → Exit)",
    "tunnel.mode.reverse": "Reverse (Exit → Edge)",
    "tunnel.mode.automatic": "Automatic (Dual-Direction)",
    "tunnel.mode.kernel": "Linux Kernel Link",
    "tunnel.testBoth": "Test Both Directions",
    "tunnel.preview": "Preview Plan",
    "tunnel.apply": "Confirm & Apply Plan",
    "diag.title": "Diagnostics, Fleet & Budgets",
    "diag.subtitle": "Read-only fleet health checks, scoped repairs, enrollment grants, benchmarks, and alert webhooks",
  },
};

interface I18nContextValue {
  locale: Locale;
  dir: "rtl" | "ltr";
  setLocale: (loc: Locale) => void;
  t: (key: string, fallback?: string) => string;
}

const I18nContext = createContext<I18nContextValue>({
  locale: "fa",
  dir: "rtl",
  setLocale: () => {},
  t: (k, fb) => fb || dict.fa[k] || k,
});

export function I18nProvider({ children }: { children: React.ReactNode }) {
  const [locale, setLocaleState] = useState<Locale>(() => {
    try {
      const saved = localStorage.getItem(STORAGE_KEY);
      if (saved === "en" || saved === "fa") return saved;
    } catch {
      // ignore storage errors
    }
    return "fa";
  });

  const dir: "rtl" | "ltr" = locale === "fa" ? "rtl" : "ltr";

  useEffect(() => {
    document.documentElement.lang = locale;
    document.documentElement.dir = dir;
    try {
      localStorage.setItem(STORAGE_KEY, locale);
    } catch {
      // ignore storage errors
    }
  }, [locale, dir]);

  const setLocale = (loc: Locale) => setLocaleState(loc);
  const t = (key: string, fallback?: string) => dict[locale][key] || fallback || dict.fa[key] || key;

  return <I18nContext.Provider value={{ locale, dir, setLocale, t }}>{children}</I18nContext.Provider>;
}

export function useI18n() {
  return useContext(I18nContext);
}
