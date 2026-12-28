import axios from "axios";

function readCookie(name: string): string {
  const escaped = name.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const match = document.cookie.match(new RegExp(`(?:^|; )${escaped}=([^;]*)`));
  return match ? decodeURIComponent(match[1]) : "";
}

// Separate Public API client (P0-03): carries NO admin credentials, cookies, or login redirects.
export const publicApi = axios.create({
  baseURL: "/api/v1",
  timeout: 15000,
  withCredentials: false,
});

// Admin API client using HttpOnly revocable session cookies + X-CSRF-Token header (P0-03).
export const api = axios.create({
  baseURL: "/api/v1",
  timeout: 15000,
  withCredentials: true,
});

api.interceptors.request.use((config) => {
  const method = (config.method || "get").toLowerCase();
  if (!["get", "head", "options"].includes(method)) {
    const csrf = readCookie("atlasvpn_csrf");
    if (csrf) {
      config.headers["X-CSRF-Token"] = csrf;
    }
  }
  return config;
});

api.interceptors.response.use(
  (res) => res,
  (err) => {
    if (err.response?.status === 401 && !window.location.pathname.startsWith("/u/")) {
      sessionStorage.removeItem("atlasvpn_authed");
      if (window.location.pathname !== "/login") {
        window.location.href = "/login";
      }
    }
    return Promise.reject(err);
  }
);
