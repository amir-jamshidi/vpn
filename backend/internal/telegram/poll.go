package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"mime/multipart"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/atlasvpn/backend/internal/config"
	"github.com/atlasvpn/backend/internal/database"
	"github.com/atlasvpn/backend/internal/services"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/skip2/go-qrcode"
)

type bot struct {
	vpn                         *services.VPNService
	modeCfg                     ModeConfig
	endpoint, username, support string
	owner                       int64
}

type person struct {
	ID       int64
	Username string
	Name     string `json:"first_name"`
}
type photoSize struct {
	FileID string `json:"file_id"`
}
type successfulPayment struct {
	Currency                string `json:"currency"`
	TotalAmount             int64  `json:"total_amount"`
	InvoicePayload          string `json:"invoice_payload"`
	TelegramPaymentChargeID string `json:"telegram_payment_charge_id"`
	ProviderPaymentChargeID string `json:"provider_payment_charge_id"`
}
type preCheckoutQuery struct {
	ID             string `json:"id"`
	From           person `json:"from"`
	Currency       string `json:"currency"`
	TotalAmount    int64  `json:"total_amount"`
	InvoicePayload string `json:"invoice_payload"`
}
type message struct {
	MessageID         int64              `json:"message_id"`
	From              person             `json:"from"`
	Text              string             `json:"text"`
	Caption           string             `json:"caption"`
	Photo             []photoSize        `json:"photo"`
	SuccessfulPayment *successfulPayment `json:"successful_payment,omitempty"`
	Chat              struct {
		ID   int64
		Type string
	}
}
type update struct {
	ID          int64            `json:"update_id"`
	Message     message          `json:"message"`
	PreCheckout preCheckoutQuery `json:"pre_checkout_query"`
	Callback    struct {
		ID, Data string
		From     person
		Message  message
	} `json:"callback_query"`
}
type copyText struct {
	Text string `json:"text"`
}
type button struct {
	Text     string    `json:"text"`
	Data     string    `json:"callback_data,omitempty"`
	URL      string    `json:"url,omitempty"`
	CopyText *copyText `json:"copy_text,omitempty"`
}
type starsInvoice struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Payload     string `json:"payload"`
	Amount      int64  `json:"amount"`
}
type delivery struct {
	Text          string        `json:"Text,omitempty"`
	HTML          bool          `json:"HTML,omitempty"`
	QR            string        `json:"QR,omitempty"`
	PhotoFileID   string        `json:"PhotoFileID,omitempty"`
	Caption       string        `json:"Caption,omitempty"`
	Buttons       []button      `json:"Buttons,omitempty"`
	ButtonRows    [][]button    `json:"ButtonRows,omitempty"`
	ReplyKeyboard [][]string    `json:"ReplyKeyboard,omitempty"`
	EditMessageID int64         `json:"EditMessageID,omitempty"`
	StarsInvoice  *starsInvoice `json:"StarsInvoice,omitempty"`
}

func Run(ctx context.Context) error {
	modeCfg, err := LoadModeConfigFromEnv()
	if err != nil {
		return err
	}
	if modeCfg.Mode == ModeDisabled {
		return nil
	}

	token := strings.TrimSpace(os.Getenv("TELEGRAM_BOT_TOKEN"))
	owner, _ := strconv.ParseInt(strings.TrimSpace(os.Getenv("TELEGRAM_OWNER_ID")), 10, 64)
	if owner <= 0 || token == "" {
		return errors.New("set TELEGRAM_OWNER_ID and TELEGRAM_BOT_TOKEN")
	}
	b := &bot{
		owner:    owner,
		modeCfg:  modeCfg,
		endpoint: "https://api.telegram.org/bot" + token + "/",
		support:  strings.TrimPrefix(strings.TrimSpace(os.Getenv("TELEGRAM_SUPPORT_USERNAME")), "@"),
	}
	cfg := config.Load()
	cfg.RedisAddr = ""
	db, err := database.Connect(ctx, cfg)
	if err != nil {
		return err
	}
	defer db.Close()

	// The API process owns migrations and node provisioning (P0-05).
	// Only one polling process may consume updates.
	lock, err := db.Pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer lock.Release()
	var ok bool
	if err = lock.QueryRow(ctx, "SELECT pg_try_advisory_lock(721980042)").Scan(&ok); err != nil || !ok {
		return errors.New("another bot process holds the lock")
	}
	var ready bool
	if err = lock.QueryRow(ctx, "SELECT to_regclass('bot_runtime') IS NOT NULL").Scan(&ready); err != nil || !ready {
		return errors.New("waiting for backend migrations")
	}

	// P0-05: Telegram bot does NOT hold agent client or mTLS keys; provisioning is owned solely by the backend worker.
	b.vpn = services.NewVPNService(db, nil, cfg)

	var me person
	if _, _, err = b.call(ctx, "getMe", nil, &me); err != nil {
		return err
	}
	b.username = me.Username

	paymentMode := "disabled"
	switch modeCfg.Mode {
	case ModeSupportOnly:
		paymentMode = "support_only"
	case ModeSandbox:
		paymentMode = "sandbox"
	case ModeLiveStars:
		paymentMode = "stars"
	case ModeLiveCard:
		paymentMode = "card"
	}
	if _, err = lock.Exec(ctx, `
		UPDATE bot_runtime
		SET owner_id=$1, username=$2, support=$3, payment_mode=$4, bot_mode=$5, sales_enabled=$6
	`, owner, me.Username, b.support, paymentMode, string(modeCfg.Mode), modeCfg.Mode.SalesAllowed()); err != nil {
		return err
	}

	go b.deliver(ctx)
	go b.maintenanceLoop(ctx)

	var offset, failedID int64
	failures := 0
	for ctx.Err() == nil {
		var batch []update
		_, _, err = b.call(ctx, "getUpdates", map[string]any{
			"timeout":         25,
			"offset":          offset,
			"allowed_updates": []string{"message", "callback_query", "pre_checkout_query"},
		}, &batch)
		if err != nil {
			slog.Warn("telegram poll failed")
			time.Sleep(3 * time.Second)
			continue
		}
		if _, err = lock.Exec(ctx, "UPDATE bot_runtime SET last_poll=now()"); err != nil {
			return errors.New("bot control connection lost")
		}
		for _, u := range batch {
			// Fast path for Telegram Stars pre_checkout_query (must answer within 10s deadline)
			if u.PreCheckout.ID != "" {
				b.handlePreCheckout(ctx, u.PreCheckout)
				offset = u.ID + 1
				continue
			}

			if err = b.process(ctx, u); err != nil {
				if failedID != u.ID {
					failedID = u.ID
					failures = 0
				}
				failures++
				slog.Error("update failed", "id", u.ID, "type", fmt.Sprintf("%T", err))
				if failures < 3 || b.reject(ctx, u) != nil {
					time.Sleep(2 * time.Second)
					break
				}
			}
			offset = u.ID + 1
			if u.Callback.ID != "" && b.enabled(ctx) {
				b.call(ctx, "answerCallbackQuery", map[string]string{"callback_query_id": u.Callback.ID}, nil)
			}
		}
	}
	return ctx.Err()
}

// maintenanceLoop periodically prunes old deduplication rows and expired payment receipts (P0-07).
func (b *bot) maintenanceLoop(ctx context.Context) {
	ticker := time.NewTicker(1 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, _ = b.vpn.DB.Pool.Exec(ctx, `DELETE FROM bot_updates WHERE received_at < NOW() - interval '7 days'`)
			// P0-07: Minimize stored receipt snapshots / file IDs after retention window expires
			_, _ = b.vpn.DB.Pool.Exec(ctx, `
				UPDATE bot_orders
				SET receipt_file_id = '', receipt_text = ''
				WHERE receipt_expires_at IS NOT NULL AND receipt_expires_at < NOW()
				  AND (receipt_file_id <> '' OR receipt_text <> '')
			`)
		}
	}
}

// Keep token-bearing request URLs and Telegram payloads out of logs.
func (b *bot) call(ctx context.Context, method string, input, result any) (int, int, error) {
	var buf bytes.Buffer
	content := "application/json"
	if photo, ok := input.(map[string]string); ok && method == "sendPhoto" {
		png, err := qrcode.Encode(photo["qr"], qrcode.Medium, 512)
		if err != nil {
			return 400, 0, err
		}
		w := multipart.NewWriter(&buf)
		content = w.FormDataContentType()
		w.WriteField("chat_id", photo["chat_id"])
		w.WriteField("protect_content", "true")
		part, err := w.CreateFormFile("photo", "subscription.png")
		if err != nil {
			return 0, 0, err
		}
		part.Write(png)
		w.Close()
	} else if input != nil {
		if err := json.NewEncoder(&buf).Encode(input); err != nil {
			return 0, 0, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", b.endpoint+method, &buf)
	if err != nil {
		return 0, 0, errors.New("invalid telegram endpoint")
	}
	req.Header.Set("Content-Type", content)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, 0, errors.New("telegram unavailable")
	}
	defer resp.Body.Close()
	var envelope struct {
		OK         bool
		Result     json.RawMessage
		Parameters struct {
			Retry int `json:"retry_after"`
		}
	}
	if json.NewDecoder(resp.Body).Decode(&envelope) != nil || !envelope.OK {
		return resp.StatusCode, envelope.Parameters.Retry, errors.New("telegram request failed")
	}
	if result != nil {
		return 200, 0, json.Unmarshal(envelope.Result, result)
	}
	return 200, 0, nil
}

// deliver drains bot_messages ordered by priority (payment/support before broadcasts) and
// rechecks ban/ownership before delivering delayed sensitive messages (P0-07).
func (b *bot) deliver(ctx context.Context) {
	pool := b.vpn.DB.Pool
	for ctx.Err() == nil {
		var id, chat int64
		var d delivery
		var tries int
		var sensitive bool
		var targetUserID *uuid.UUID
		err := pool.QueryRow(ctx, `
			SELECT id, chat, payload, attempts, COALESCE(sensitive, FALSE), target_user_id
			FROM bot_messages
			WHERE (SELECT enabled FROM bot_runtime) AND NOT failed AND due <= now()
			ORDER BY COALESCE(priority, 10) ASC, due ASC, id ASC
			LIMIT 1
		`).Scan(&id, &chat, &d, &tries, &sensitive, &targetUserID)
		if err != nil {
			time.Sleep(250 * time.Millisecond)
			continue
		}

		// P0-07: Recheck ownership & ban status before delivering delayed sensitive messages!
		if targetUserID != nil && *targetUserID != uuid.Nil {
			var stillAllowed bool
			if qerr := pool.QueryRow(ctx, `
				SELECT NOT is_banned AND telegram_id = $2 FROM users WHERE id = $1
			`, *targetUserID, chat).Scan(&stillAllowed); qerr != nil || !stillAllowed {
				_, _ = pool.Exec(ctx, `DELETE FROM bot_messages WHERE id = $1`, id)
				continue
			}
		} else if sensitive {
			var banned bool
			if qerr := pool.QueryRow(ctx, `SELECT is_banned FROM users WHERE telegram_id = $1`, chat).Scan(&banned); qerr == nil && banned {
				_, _ = pool.Exec(ctx, `DELETE FROM bot_messages WHERE id = $1`, id)
				continue
			}
		}

		var code, retry int
		inlineRows := d.ButtonRows
		if len(inlineRows) == 0 && len(d.Buttons) > 0 {
			for _, btn := range d.Buttons {
				inlineRows = append(inlineRows, []button{btn})
			}
		}

		if d.StarsInvoice != nil {
			body := map[string]any{
				"chat_id":        chat,
				"title":          d.StarsInvoice.Title,
				"description":    d.StarsInvoice.Description,
				"payload":        d.StarsInvoice.Payload,
				"provider_token": "",
				"currency":       "XTR",
				"prices": []map[string]any{
					{"label": d.StarsInvoice.Title, "amount": d.StarsInvoice.Amount},
				},
			}
			code, retry, err = b.call(ctx, "sendInvoice", body, nil)
		} else if d.QR != "" {
			code, retry, err = b.call(ctx, "sendPhoto", map[string]string{"chat_id": fmt.Sprint(chat), "qr": d.QR}, nil)
		} else if d.PhotoFileID != "" {
			body := map[string]any{"chat_id": chat, "photo": d.PhotoFileID, "caption": d.Caption}
			if len(inlineRows) > 0 {
				body["reply_markup"] = map[string]any{"inline_keyboard": inlineRows}
			}
			code, retry, err = b.call(ctx, "sendPhoto", body, nil)
		} else if d.EditMessageID > 0 && len(d.ReplyKeyboard) == 0 {
			editBody := map[string]any{
				"chat_id":              chat,
				"message_id":           d.EditMessageID,
				"text":                 d.Text,
				"link_preview_options": map[string]bool{"is_disabled": true},
			}
			if d.HTML {
				editBody["parse_mode"] = "HTML"
			}
			if len(inlineRows) > 0 {
				editBody["reply_markup"] = map[string]any{"inline_keyboard": inlineRows}
			}
			code, retry, err = b.call(ctx, "editMessageText", editBody, nil)
			if err != nil && code == 400 {
				sendBody := map[string]any{"chat_id": chat, "text": d.Text, "link_preview_options": map[string]bool{"is_disabled": true}}
				if d.HTML {
					sendBody["parse_mode"] = "HTML"
				}
				if len(inlineRows) > 0 {
					sendBody["reply_markup"] = map[string]any{"inline_keyboard": inlineRows}
				}
				code, retry, err = b.call(ctx, "sendMessage", sendBody, nil)
			}
		} else {
			body := map[string]any{"chat_id": chat, "text": d.Text, "link_preview_options": map[string]bool{"is_disabled": true}}
			if d.HTML {
				body["parse_mode"] = "HTML"
			}
			if len(d.ReplyKeyboard) > 0 {
				kb := make([][]map[string]string, 0, len(d.ReplyKeyboard))
				for _, row := range d.ReplyKeyboard {
					var r []map[string]string
					for _, label := range row {
						r = append(r, map[string]string{"text": label})
					}
					kb = append(kb, r)
				}
				body["reply_markup"] = map[string]any{
					"keyboard":                kb,
					"resize_keyboard":         true,
					"is_persistent":           true,
					"input_field_placeholder": "از دکمه‌های پایین انتخاب کنید...",
				}
			} else if len(inlineRows) > 0 {
				body["reply_markup"] = map[string]any{"inline_keyboard": inlineRows}
			}
			code, retry, err = b.call(ctx, "sendMessage", body, nil)
		}
		if err == nil {
			_, err = pool.Exec(ctx, "DELETE FROM bot_messages WHERE id=$1", id)
		} else {
			failed := code == 403 || code == 400 || tries >= 8
			_, err = pool.Exec(ctx, `UPDATE bot_messages SET attempts=attempts+1,failed=$2,due=now()+$3::integer * interval '1 second',payload=CASE WHEN $2 THEN '{}'::jsonb ELSE payload END WHERE id=$1`, id, failed, max(retry, 1<<min(tries, 8)))
			if retry > 0 {
				time.Sleep(time.Second * time.Duration(retry))
			}
		}
		if err != nil {
			slog.Warn("queue unavailable")
			time.Sleep(time.Second)
		}
		time.Sleep(55 * time.Millisecond)
	}
}

func (b *bot) enabled(ctx context.Context) bool {
	var on bool
	return b.vpn.DB.Pool.QueryRow(ctx, "SELECT enabled FROM bot_runtime").Scan(&on) == nil && on
}

func (b *bot) reject(ctx context.Context, u update) error {
	id := u.Message.From.ID
	if u.Callback.ID != "" {
		id = u.Callback.From.ID
	}
	return pgx.BeginFunc(ctx, b.vpn.DB.Pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, "INSERT INTO bot_updates(id) VALUES($1) ON CONFLICT DO NOTHING", u.ID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		_, err = tx.Exec(ctx, "INSERT INTO bot_messages(chat,payload,priority) VALUES($1,$2,2)", id, delivery{Text: "خطا در انجام درخواست. لطفاً دوباره تلاش کنید.", Buttons: []button{home}})
		return err
	})
}
