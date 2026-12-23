package handlers

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"

	"github.com/atlasvpn/backend/internal/auth"
	"github.com/atlasvpn/backend/internal/telegram"
	"github.com/go-chi/chi/v5"
)

func (h *Handler) TelegramConsole(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx := r.Context()
	claims := auth.GetClaims(ctx)
	if claims == nil || claims.Role != "superadmin" {
		writeError(w, 403, "دسترسی فقط برای مدیر اصلی")
		return
	}
	tx, err := h.DB.Pool.Begin(ctx)
	if err != nil {
		writeError(w, 500, "خطای پایگاه داده")
		return
	}
	defer tx.Rollback(ctx)
	var allowed bool
	err = tx.QueryRow(ctx, "SELECT is_active AND role='superadmin' FROM admins WHERE id=$1 FOR SHARE", claims.AdminID).Scan(&allowed)
	if err != nil || !allowed {
		writeError(w, 403, "دسترسی فقط برای مدیر اصلی")
		return
	}
	var data map[string]any
	if r.Method == http.MethodPost {
		var action telegram.Action
		if decodeJSON(r, &action) != nil {
			writeError(w, 400, "درخواست نامعتبر است")
			return
		}
		err = telegram.ApplyConsole(ctx, tx, claims.AdminID, action)
		data = map[string]any{"ok": true}
	} else {
		q := r.URL.Query()
		if q.Get("section") == "report" {
			data, err = telegram.Report(ctx, tx, q.Get("from"), q.Get("to"))
		} else {
			page, _ := strconv.Atoi(q.Get("page"))
			data, err = telegram.Console(ctx, tx, q.Get("section"), q.Get("search"), page)
		}
	}
	if errors.Is(err, telegram.ErrInvalid) {
		writeError(w, 400, "مقادیر یا وضعیت فعلی را بررسی کنید")
		return
	}
	if err != nil || tx.Commit(ctx) != nil {
		writeError(w, 500, "عملیات ربات انجام نشد")
		return
	}
	writeJSON(w, 200, data)
}

// TelegramReceipt streams a user-uploaded Telegram receipt photo directly from Telegram's servers
// to an authenticated superadmin without storing image files on disk or exposing the bot token.
func (h *Handler) TelegramReceipt(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	claims := auth.GetClaims(ctx)
	if claims == nil || claims.Role != "superadmin" {
		writeError(w, 403, "دسترسی فقط برای مدیر اصلی")
		return
	}
	var allowed bool
	if err := h.DB.Pool.QueryRow(ctx, "SELECT is_active AND role='superadmin' FROM admins WHERE id=$1", claims.AdminID).Scan(&allowed); err != nil || !allowed {
		writeError(w, 403, "دسترسی فقط برای مدیر اصلی")
		return
	}
	orderID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || orderID <= 0 {
		writeError(w, 400, "شناسه سفارش نامعتبر است")
		return
	}
	token := os.Getenv("TELEGRAM_BOT_TOKEN")
	if token == "" {
		writeError(w, 503, "توکن ربات تلگرام در سرویس بک‌اند تنظیم نشده است")
		return
	}
	var fileID string
	if err := h.DB.Pool.QueryRow(ctx, "SELECT receipt_file_id FROM bot_orders WHERE id=$1", orderID).Scan(&fileID); err != nil || fileID == "" {
		writeError(w, 404, "تصویر رسید برای این سفارش یافت نشد")
		return
	}
	cli := &http.Client{Timeout: 15 * time.Second}
	getFileReq, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.telegram.org/bot"+token+"/getFile?file_id="+url.QueryEscape(fileID), nil)
	if err != nil {
		writeError(w, 500, "خطا در درخواست فایل")
		return
	}
	getFileResp, err := cli.Do(getFileReq)
	if err != nil {
		writeError(w, 502, "ارتباط با سرور تلگرام برقرار نشد")
		return
	}
	defer getFileResp.Body.Close()
	var tgFile struct {
		OK     bool `json:"ok"`
		Result struct {
			FilePath string `json:"file_path"`
		} `json:"result"`
	}
	if err := json.NewDecoder(getFileResp.Body).Decode(&tgFile); err != nil || !tgFile.OK || tgFile.Result.FilePath == "" {
		writeError(w, 404, "فایل رسید در تلگرام در دسترس نیست")
		return
	}
	dlReq, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.telegram.org/file/bot"+token+"/"+tgFile.Result.FilePath, nil)
	if err != nil {
		writeError(w, 500, "خطا در دریافت تصویر")
		return
	}
	dlResp, err := cli.Do(dlReq)
	if err != nil || dlResp.StatusCode != http.StatusOK {
		if dlResp != nil {
			dlResp.Body.Close()
		}
		writeError(w, 502, "دانلود تصویر رسید از تلگرام ناموفق بود")
		return
	}
	defer dlResp.Body.Close()
	ct := dlResp.Header.Get("Content-Type")
	if ct == "" || ct == "application/octet-stream" {
		ct = "image/jpeg"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, max-age=300")
	_, _ = io.Copy(w, io.LimitReader(dlResp.Body, 15<<20))
}
