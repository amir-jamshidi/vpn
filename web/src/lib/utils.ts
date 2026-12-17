import { clsx, type ClassValue } from "clsx";
import { twMerge } from "tailwind-merge";
import type { SubscriptionItem } from "@/types";

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs));
}

export function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  const i = Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), units.length - 1);
  const val = bytes / Math.pow(1024, i);
  return `${val.toFixed(val >= 100 ? 0 : val >= 10 ? 1 : 2)} ${units[i]}`;
}

export function formatRemainingDays(expiresAt: string | null): string {
  if (!expiresAt) return "نامحدود";
  const diffMs = new Date(expiresAt).getTime() - Date.now();
  if (diffMs <= 0) return "منقضی شده";
  const days = Math.floor(diffMs / (1000 * 60 * 60 * 24));
  const hours = Math.floor((diffMs % (1000 * 60 * 60 * 24)) / (1000 * 60 * 60));
  if (days > 0) return `${days} روز و ${hours} ساعت`;
  return `${hours} ساعت`;
}

export function daysUntilExpiry(expiresAt: string | null): number | null {
  if (!expiresAt) return null;
  const diffMs = new Date(expiresAt).getTime() - Date.now();
  return Math.ceil(diffMs / (1000 * 60 * 60 * 24));
}

export function formatRelativeTime(iso: string | null): string {
  if (!iso) return "هنوز متصل نشده";
  const diffSec = Math.max(0, Math.floor((Date.now() - new Date(iso).getTime()) / 1000));
  if (diffSec < 90) return "هم‌اکنون";
  const mins = Math.floor(diffSec / 60);
  if (mins < 60) return `${mins} دقیقه پیش`;
  const hrs = Math.floor(mins / 60);
  if (hrs < 24) return `${hrs} ساعت پیش`;
  const days = Math.floor(hrs / 24);
  return `${days} روز پیش`;
}

/**
 * Reliable clipboard copy that works on both HTTPS and plain HTTP (IP/LAN),
 * desktop and mobile browsers (iOS Safari, Android Chrome, Desktop Chrome/Firefox).
 */
export async function copyToClipboard(text: string): Promise<boolean> {
  if (!text) return false;

  if (typeof navigator !== "undefined" && navigator.clipboard && window.isSecureContext) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      // Fall through to execCommand fallback
    }
  }

  try {
    const ta = document.createElement("textarea");
    ta.value = text;
    ta.setAttribute("readonly", "");
    ta.style.position = "fixed";
    ta.style.top = "-9999px";
    ta.style.left = "-9999px";
    ta.style.opacity = "0";
    document.body.appendChild(ta);
    ta.focus();
    ta.select();
    ta.setSelectionRange(0, text.length);
    const ok = document.execCommand("copy");
    document.body.removeChild(ta);
    return ok;
  } catch {
    return false;
  }
}

export function buildUserPortalUrl(sub: SubscriptionItem): string {
  try {
    const u = new URL(sub.sub_url);
    return `${u.origin}/u/${sub.sub_token}`;
  } catch {
    return `${window.location.origin}/u/${sub.sub_token}`;
  }
}

export function buildShareMessage(sub: SubscriptionItem, brandName = "Atlas"): string {
  const portalUrl = buildUserPortalUrl(sub);
  const limit = sub.data_limit_bytes > 0 ? formatBytes(sub.data_limit_bytes) : "نامحدود";
  const remaining = formatRemainingDays(sub.expires_at);
  return [
    `🌊 اشتراک ${brandName} — ${sub.name}`,
    ``,
    `📊 حجم کل: ${limit}`,
    `⏳ اعتبار: ${remaining}`,
    ``,
    `🔗 صفحه اشتراک و اتصال سریع (بدون نیاز به VPN):`,
    portalUrl,
    ``,
    `📎 لینک اشتراک مستقیم (v2rayTun / Hiddify):`,
    sub.sub_url,
  ].join("\n");
}
