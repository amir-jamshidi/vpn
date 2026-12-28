import { lazy, Suspense } from "react";
import { BrowserRouter, Navigate, Route, Routes } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { api } from "@/api/client";
import { ToastProvider } from "@/components/ui/toast";
import { PageLoader } from "@/components/ui/primitives";
import { UserSubPage } from "@/pages/user/UserSubPage";

// P1-09: Split admin bundle completely from the public user portal (/u/:token) using React.lazy.
const AdminLayout = lazy(() => import("@/components/AdminLayout").then((m) => ({ default: m.AdminLayout })));
const LoginPage = lazy(() => import("@/pages/admin/LoginPage").then((m) => ({ default: m.LoginPage })));
const DashboardPage = lazy(() => import("@/pages/admin/DashboardPage").then((m) => ({ default: m.DashboardPage })));
const NodesPage = lazy(() => import("@/pages/admin/NodesPage").then((m) => ({ default: m.NodesPage })));
const SubscriptionsPage = lazy(() => import("@/pages/admin/SubscriptionsPage").then((m) => ({ default: m.SubscriptionsPage })));
const TelegramPage = lazy(() => import("@/pages/admin/TelegramPage").then((m) => ({ default: m.TelegramPage })));
const FinancePage = lazy(() => import("@/pages/admin/FinancePage").then((m) => ({ default: m.FinancePage })));
const SettingsPage = lazy(() => import("@/pages/admin/SettingsPage").then((m) => ({ default: m.SettingsPage })));

function RequireAuth({ children }: { children: React.ReactNode }) {
  const { isLoading, isError } = useQuery({
    queryKey: ["auth-session-check"],
    queryFn: async () => (await api.get("/auth/me")).data,
    retry: false,
    staleTime: 60_000,
  });

  if (isLoading) {
    return <PageLoader fullScreen label="در حال بررسی نشست مدیریت..." />;
  }
  if (isError) {
    return <Navigate to="/login" replace />;
  }
  return <>{children}</>;
}

export function App() {
  return (
    <ToastProvider>
      <BrowserRouter>
        <Suspense fallback={<PageLoader fullScreen label="در حال بارگذاری..." />}>
          <Routes>
            {/* Public User Portal (No Admin Bundle, No Admin Auth) */}
            <Route path="/u/:token" element={<UserSubPage />} />

            {/* Admin Auth */}
            <Route path="/login" element={<LoginPage />} />

            {/* Protected Admin Panel */}
            <Route
              path="/"
              element={
                <RequireAuth>
                  <AdminLayout />
                </RequireAuth>
              }
            >
              <Route index element={<DashboardPage />} />
              <Route path="nodes" element={<NodesPage />} />
              <Route path="subscriptions" element={<SubscriptionsPage />} />
              <Route path="telegram" element={<TelegramPage />} />
              <Route path="finance" element={<FinancePage />} />
              <Route path="settings" element={<SettingsPage />} />
            </Route>

            <Route path="*" element={<Navigate to="/" replace />} />
          </Routes>
        </Suspense>
      </BrowserRouter>
    </ToastProvider>
  );
}
