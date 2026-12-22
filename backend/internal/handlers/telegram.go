package handlers

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/atlasvpn/backend/internal/auth"
	"github.com/atlasvpn/backend/internal/telegram"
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
