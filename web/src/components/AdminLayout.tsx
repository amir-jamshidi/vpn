import { useQuery } from "@tanstack/react-query";
import { api } from "@/api/client";
import { useState } from "react";
import { Link, Outlet, useLocation, useNavigate } from "react-router-dom";
import {
  BarChart3,
  GitBranch,
  Languages,
  Send,
  KeyRound,
  LayoutDashboard,
  LogOut,
  Menu,
  Server,
  Settings,
  ShieldAlert,
  ShieldCheck,
  X,
} from "lucide-react";
import { AtlasLogo } from "@/components/AtlasLogo";
import { ConfirmModal } from "@/components/ui/primitives";
import { useI18n } from "@/lib/i18n";
import { cn } from "@/lib/utils";

const navItems = [
  { to: "/", key: "nav.dashboard", icon: LayoutDashboard },
  { to: "/nodes", key: "nav.nodes", icon: Server },
  { to: "/topology", key: "nav.topology", icon: GitBranch, superadminOnly: true },
  { to: "/diagnostics", key: "nav.diagnostics", icon: ShieldCheck, superadminOnly: true },
  { to: "/subscriptions", key: "nav.subscriptions", icon: KeyRound },
  { to: "/telegram", key: "nav.telegram", icon: Send, superadminOnly: true },
  { to: "/finance", key: "nav.finance", icon: BarChart3, superadminOnly: true },
  { to: "/settings", key: "nav.settings", icon: Settings },
];

export function AdminLayout() {
  const { locale, setLocale, t } = useI18n();
  const { data: mainAdmin } = useQuery({
    queryKey: ["main-admin"],
    queryFn: async () => {
      const { data } = await api.get("/auth/me");
      return data.role === "superadmin" && data.is_active;
    },
    gcTime: 0,
  });
  const { pathname } = useLocation();
  const navigate = useNavigate();
  const [mobileOpen, setMobileOpen] = useState(false);
  const [logoutConfirmOpen, setLogoutConfirmOpen] = useState(false);

  const logout = async () => {
    try {
      await api.post("/auth/logout");
    } catch {
      // Ignore network errors on logout and clear local flag
    }
    sessionStorage.removeItem("atlasvpn_authed");
    setLogoutConfirmOpen(false);
    navigate("/login");
  };

  const sidebarContent = (
    <>
      <div className="mb-8 flex items-center justify-between px-2 pt-1">
        <div className="flex items-center gap-3">
          <AtlasLogo size={36} />
          <div>
            <h1 className="text-base font-bold tracking-tight text-white">Atlas</h1>
            <p className="text-[11px] text-zinc-500">{t("app.subtitle")}</p>
          </div>
        </div>
        <button
          onClick={() => setMobileOpen(false)}
          className="lg:hidden rounded-lg p-1.5 text-zinc-400 hover:bg-white/[0.06] hover:text-white cursor-pointer"
        >
          <X className="h-4 w-4" />
        </button>
      </div>

      <nav className="flex-1 space-y-1">
        {navItems.map((item) => {
          if (item.superadminOnly && !mainAdmin) return null;
          const Icon = item.icon;
          const active = pathname === item.to;
          return (
            <Link
              key={item.to}
              to={item.to}
              onClick={() => setMobileOpen(false)}
              className={cn(
                "relative flex items-center gap-3 rounded-xl px-3.5 py-2.5 text-sm transition-all duration-150",
                active
                  ? "bg-sky-500/12 text-sky-300 font-semibold shadow-[inset_0_0_0_1px_rgba(56,189,248,0.16)]"
                  : "text-zinc-400 hover:bg-white/[0.045] hover:text-zinc-100"
              )}
            >
              {active && (
                <span className="absolute right-0 top-1/2 h-5 w-1 -translate-y-1/2 rounded-l-full bg-sky-400" />
              )}
              <Icon className={cn("h-4 w-4 transition-colors", active ? "text-sky-400" : "text-zinc-500")} />
              {t(item.key)}
            </Link>
          );
        })}
      </nav>

      <div className="border-t border-white/[0.06] pt-4 space-y-1.5">
        <button
          type="button"
          onClick={() => setLocale(locale === "fa" ? "en" : "fa")}
          className="flex w-full items-center justify-between rounded-xl px-3.5 py-2 text-xs text-zinc-300 hover:bg-white/[0.05] transition-colors cursor-pointer"
        >
          <span className="flex items-center gap-2">
            <Languages className="h-4 w-4 text-sky-400" />
            {locale === "fa" ? "زبان پنل" : "Language"}
          </span>
          <span className="rounded-md bg-white/[0.07] px-1.5 py-0.5 text-[10px] font-semibold uppercase" dir="ltr">
            {locale === "fa" ? "FA → EN" : "EN → FA"}
          </span>
        </button>
        <Link
          to="/settings"
          onClick={() => setMobileOpen(false)}
          className="flex items-center gap-2.5 rounded-xl px-3.5 py-2 text-xs font-medium text-red-400/90 hover:bg-red-500/10 hover:text-red-300 transition-colors"
        >
          <ShieldAlert className="h-4 w-4" />
          {t("nav.killswitch")}
        </Link>
        <button
          type="button"
          onClick={() => {
            setMobileOpen(false);
            setLogoutConfirmOpen(true);
          }}
          className="flex w-full items-center gap-2.5 rounded-xl px-3.5 py-2 text-xs text-zinc-400 hover:bg-white/[0.05] hover:text-zinc-100 transition-colors cursor-pointer"
        >
          <LogOut className="h-4 w-4" />
          {t("nav.logout")}
        </button>
      </div>
    </>
  );

  return (
    <div className="flex min-h-screen text-zinc-100">
      {/* Desktop Sidebar */}
      <aside className="hidden lg:flex sticky top-0 h-screen w-60 shrink-0 flex-col border-l border-white/[0.06] bg-zinc-950/80 p-4 backdrop-blur-xl">
        {sidebarContent}
      </aside>

      {/* Mobile Drawer */}
      {mobileOpen && (
        <div
          className="animate-backdrop fixed inset-0 z-50 flex lg:hidden bg-black/70 backdrop-blur-sm"
          onClick={(e) => {
            if (e.target === e.currentTarget) setMobileOpen(false);
          }}
        >
          <aside className="animate-drawer flex h-full w-64 flex-col border-l border-white/10 bg-[#0d0d10] p-4 shadow-2xl">
            {sidebarContent}
          </aside>
        </div>
      )}

      <div className="flex flex-1 flex-col min-w-0">
        {/* Mobile Topbar */}
        <header className="flex lg:hidden items-center justify-between border-b border-white/[0.06] bg-zinc-950/80 px-4 py-3 backdrop-blur-xl sticky top-0 z-40">
          <div className="flex items-center gap-2.5">
            <AtlasLogo size={30} />
            <span className="font-bold text-sm">Atlas</span>
          </div>
          <button
            type="button"
            onClick={() => setMobileOpen(true)}
            className="rounded-lg p-2 text-zinc-300 hover:bg-white/[0.06] transition-colors cursor-pointer"
            aria-label="منو"
          >
            <Menu className="h-5 w-5" />
          </button>
        </header>

        <main className="flex-1 overflow-x-hidden p-5 sm:p-6 lg:p-8">
          <div key={pathname} className="mx-auto max-w-6xl animate-fade-in">
            <Outlet />
          </div>
        </main>
      </div>

      <ConfirmModal
        open={logoutConfirmOpen}
        onClose={() => setLogoutConfirmOpen(false)}
        onConfirm={logout}
        title="خروج از پنل مدیریت"
        description="آیا مطمئن هستید می‌خواهید از حساب مدیریت خارج شوید؟ برای دسترسی مجدد نیاز به ورود دوباره خواهید داشت."
        confirmLabel="خروج از حساب"
        tone="warning"
      />
    </div>
  );
}
