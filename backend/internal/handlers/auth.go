package handlers

import (
	"net/http"

	"github.com/atlasvpn/backend/internal/auth"
	"github.com/atlasvpn/backend/internal/models"
)

func (h *Handler) Login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	var admin models.Admin
	err := h.DB.Pool.QueryRow(r.Context(), `
		SELECT id, username, password_hash, role, is_active, last_login_at, created_at
		FROM admins WHERE username = $1
	`, req.Username).Scan(
		&admin.ID, &admin.Username, &admin.PasswordHash, &admin.Role, &admin.IsActive, &admin.LastLoginAt, &admin.CreatedAt,
	)
	if err != nil || !admin.IsActive || !auth.CheckPassword(admin.PasswordHash, req.Password) {
		writeError(w, http.StatusUnauthorized, "نام کاربری یا رمز عبور اشتباه است")
		return
	}

	token, err := h.Auth.GenerateToken(admin.ID, admin.Username, admin.Role)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to issue token")
		return
	}

	_, _ = h.DB.Pool.Exec(r.Context(), `UPDATE admins SET last_login_at = NOW() WHERE id = $1`, admin.ID)

	writeJSON(w, http.StatusOK, map[string]any{
		"token": token,
		"admin": admin,
	})
}

func (h *Handler) Me(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var admin models.Admin
	err := h.DB.Pool.QueryRow(r.Context(), `
		SELECT id, username, role, is_active, last_login_at, created_at
		FROM admins WHERE id = $1
	`, claims.AdminID).Scan(
		&admin.ID, &admin.Username, &admin.Role, &admin.IsActive, &admin.LastLoginAt, &admin.CreatedAt,
	)
	if err != nil {
		writeError(w, http.StatusNotFound, "admin not found")
		return
	}
	writeJSON(w, http.StatusOK, admin)
}

func (h *Handler) ChangePassword(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := decodeJSON(r, &req); err != nil || len(req.NewPassword) < 8 {
		writeError(w, http.StatusBadRequest, "رمز عبور جدید باید حداقل ۸ کاراکتر باشد")
		return
	}

	var hash string
	if err := h.DB.Pool.QueryRow(r.Context(), `SELECT password_hash FROM admins WHERE id = $1`, claims.AdminID).Scan(&hash); err != nil {
		writeError(w, http.StatusNotFound, "admin not found")
		return
	}
	if !auth.CheckPassword(hash, req.CurrentPassword) {
		writeError(w, http.StatusUnauthorized, "رمز عبور فعلی اشتباه است")
		return
	}

	newHash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "hash error")
		return
	}
	_, err = h.DB.Pool.Exec(r.Context(), `UPDATE admins SET password_hash = $1, updated_at = NOW() WHERE id = $2`, newHash, claims.AdminID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "update failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
