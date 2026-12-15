import { Link, Outlet, useLocation, useNavigate } from "react-router-dom";
import {
  Activity,
  KeyRound,
  LayoutDashboard,
  LogOut,
  Server,
  Settings,
  ShieldAlert,
} from "lucide-react";
import { cn } from "@/lib/utils";

const navItems = [
  { to: "/", label: "داشبورد", icon: LayoutDashboard },
  { to: "/nodes", label: "سرورها و تونل‌ها", icon: Server },
  { to: "/subscriptions", label: "اشتراک‌ها", icon: KeyRound },
  { to: "/settings", label: "تنظیمات و اضطراری", icon: Settings },
];

export function AdminLayout() {
  const { pathname } = useLocation();
  const navigate = useNavigate();

  const logout = () => {
    localStorage.removeItem("atlasvpn_token");
    navigate("/login");
  };

  return (
    <div className="flex min-h-screen bg-zinc-950 text-zinc-100">
      <aside className="sticky top-0 flex h-screen w-64 shrink-0 flex-col border-l border-zinc-800/80 bg-zinc-900/50 p-4">
        <div className="mb-8 flex items-center gap-3 px-2 pt-2">
          <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-emerald-500/15 text-emerald-400 border border-emerald-500/30">
            <Activity className="h-5 w-5" />
          </div>
          <div>
            <h1 className="text-base font-bold tracking-tight">AtlasVPN</h1>
            <p className="text-xs text-zinc-400">پنل مدیریت مرکزی</p>
          </div>
        </div>

        <nav className="flex-1 space-y-1.5">
          {navItems.map((item) => {
            const Icon = item.icon;
            const active = pathname === item.to;
            return (
              <Link
                key={item.to}
                to={item.to}
                className={cn(
                  "flex items-center gap-3 rounded-xl px-3.5 py-2.5 text-sm font-medium transition-colors",
                  active
                    ? "bg-emerald-500/15 text-emerald-400 border border-emerald-500/25"
                    : "text-zinc-400 hover:bg-zinc-800/70 hover:text-zinc-100"
                )}
              >
                <Icon className="h-4 w-4" />
                {item.label}
              </Link>
            );
          })}
        </nav>

        <div className="border-t border-zinc-800 pt-4 space-y-2">
          <Link
            to="/settings"
            className="flex items-center gap-2 rounded-xl bg-red-500/10 border border-red-500/20 px-3.5 py-2 text-xs font-medium text-red-400 hover:bg-red-500/20 transition-colors"
          >
            <ShieldAlert className="h-4 w-4" />
            کنترل اضطراری شبکه
          </Link>
          <button
            onClick={logout}
            className="flex w-full items-center gap-3 rounded-xl px-3.5 py-2 text-sm text-zinc-400 hover:bg-zinc-800 hover:text-zinc-100 transition-colors cursor-pointer"
          >
            <LogOut className="h-4 w-4" />
            خروج از حساب
          </button>
        </div>
      </aside>

      <main className="flex-1 overflow-x-hidden p-6 lg:p-8">
        <div className="mx-auto max-w-7xl">
          <Outlet />
        </div>
      </main>
    </div>
  );
}
