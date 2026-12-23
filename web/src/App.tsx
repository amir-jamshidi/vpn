import { TelegramPage } from "@/pages/admin/TelegramPage";
import { FinancePage } from "@/pages/admin/FinancePage";
import { BrowserRouter, Navigate, Route, Routes } from "react-router-dom";
import { AdminLayout } from "@/components/AdminLayout";
import { ToastProvider } from "@/components/ui/toast";
import { LoginPage } from "@/pages/admin/LoginPage";
import { DashboardPage } from "@/pages/admin/DashboardPage";
import { NodesPage } from "@/pages/admin/NodesPage";
import { SubscriptionsPage } from "@/pages/admin/SubscriptionsPage";
import { SettingsPage } from "@/pages/admin/SettingsPage";
import { UserSubPage } from "@/pages/user/UserSubPage";

function RequireAuth({ children }: { children: React.ReactNode }) {
  const token = localStorage.getItem("atlasvpn_token");
  if (!token) return <Navigate to="/login" replace />;
  return <>{children}</>;
}

export function App() {
  return (
    <ToastProvider>
      <BrowserRouter>
        <Routes>
          {/* Public User Panel (No Auth) */}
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
      </BrowserRouter>
    </ToastProvider>
  );
}
