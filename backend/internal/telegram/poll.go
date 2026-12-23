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

	"github.com/atlasvpn/backend/internal/agentclient"
	"github.com/atlasvpn/backend/internal/config"
	"github.com/atlasvpn/backend/internal/database"
	"github.com/atlasvpn/backend/internal/services"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/skip2/go-qrcode"
)

type bot struct {
	vpn                         *services.VPNService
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
type message struct {
	MessageID int64 `json:"message_id"`
	From      person
	Text      string
	Caption   string
	Photo     []photoSize
	Chat      struct {
		ID   int64
		Type string
	}
}
type update struct {
	ID       int64 `json:"update_id"`
	Message  message
	Callback struct {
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
type delivery struct {
	Text          string     `json:"Text,omitempty"`
	HTML          bool       `json:"HTML,omitempty"`
	QR            string     `json:"QR,omitempty"`
	PhotoFileID   string     `json:"PhotoFileID,omitempty"`
	Caption       string     `json:"Caption,omitempty"`
	Buttons       []button   `json:"Buttons,omitempty"`
	ButtonRows    [][]button `json:"ButtonRows,omitempty"`
	ReplyKeyboard [][]string `json:"ReplyKeyboard,omitempty"`
	EditMessageID int64      `json:"EditMessageID,omitempty"`
}

func Run(ctx context.Context) error {
	token := os.Getenv("TELEGRAM_BOT_TOKEN")
	owner, _ := strconv.ParseInt(os.Getenv("TELEGRAM_OWNER_ID"), 10, 64)
	if owner <= 0 || token == "" {
		return errors.New("set TELEGRAM_OWNER_ID and TELEGRAM_BOT_TOKEN")
	}
	b := &bot{
		owner:    owner,
		endpoint: "https://api.telegram.org/bot" + token + "/",
		support:  strings.TrimPrefix(os.Getenv("TELEGRAM_SUPPORT_USERNAME"), "@"),
	}
	cfg := config.Load()
	cfg.RedisAddr = ""
	db, err := database.Connect(ctx, cfg)
	if err != nil {
		return err
	}
	defer db.Close()
	// The API process owns migrations. Only one polling process may consume updates.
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
	agent, err := agentclient.New(cfg)
	if err != nil {
		return err
	}
	b.vpn = services.NewVPNService(db, agent, cfg)
	var me person
	if _, _, err = b.call(ctx, "getMe", nil, &me); err != nil {
		return err
	}
	b.username = me.Username
	if _, err = lock.Exec(ctx, "UPDATE bot_runtime SET owner_id=$1,username=$2,support=$3,payment_mode='card'", owner, me.Username, b.support); err != nil {
		return err
	}
	go b.deliver(ctx)
	go b.sync(ctx)
	var offset, failedID int64
	failures := 0
	for ctx.Err() == nil {
		var batch []update
		_, _, err = b.call(ctx, "getUpdates", map[string]any{"timeout": 25, "offset": offset, "allowed_updates": []string{"message", "callback_query"}}, &batch)
		if err != nil {
			slog.Warn("poll failed")
			time.Sleep(3 * time.Second)
			continue
		}
		if _, err = lock.Exec(ctx, "UPDATE bot_runtime SET last_poll=now()"); err != nil {
			return errors.New("bot control connection lost")
		}
		for _, u := range batch {
			if err = b.process(ctx, u); err != nil {
				if failedID != u.ID {
					failedID = u.ID
					failures = 0
				}
				failures++
				slog.Error("update failed", "id", u.ID, "type", fmt.Sprintf("%T", err))
				// Do not acknowledge a failed purchase as successful. A malformed
				// update must not block other users indefinitely.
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

func (b *bot) deliver(ctx context.Context) {
	pool := b.vpn.DB.Pool
	for ctx.Err() == nil {
		var id, chat int64
		var d delivery
		var tries int
		err := pool.QueryRow(ctx, `SELECT id,chat,payload,attempts FROM bot_messages WHERE (SELECT enabled FROM bot_runtime) AND NOT failed AND due<=now() ORDER BY due,id LIMIT 1`).Scan(&id, &chat, &d, &tries)
		if err != nil {
			time.Sleep(250 * time.Millisecond)
			continue
		}
		var code, retry int
		inlineRows := d.ButtonRows
		if len(inlineRows) == 0 && len(d.Buttons) > 0 {
			for _, btn := range d.Buttons {
				inlineRows = append(inlineRows, []button{btn})
			}
		}
		if d.QR != "" {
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
				// Fallback to sendMessage if message cannot be edited (e.g. photo message or old message)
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

func (b *bot) sync(ctx context.Context) {
	pool := b.vpn.DB.Pool
	lastPrune := time.Time{}
	for ctx.Err() == nil {
		if time.Since(lastPrune) > time.Hour {
			_, _ = pool.Exec(ctx, "DELETE FROM bot_updates WHERE received_at < now() - interval '7 days'")
			lastPrune = time.Now()
		}
		var node, sub uuid.UUID
		var version int64
		err := pool.QueryRow(ctx, "SELECT node,subscription,version FROM bot_sync WHERE due<=now() ORDER BY due LIMIT 1").Scan(&node, &sub, &version)
		if err == nil {
			if err = b.provision(ctx, node, sub); err == nil {
				_, err = pool.Exec(ctx, "DELETE FROM bot_sync WHERE node=$1 AND version=$2 AND subscription=$3", node, version, sub)
			} else {
				slog.Warn("node sync deferred", "node", node)
				_, err = pool.Exec(ctx, "UPDATE bot_sync SET due=now()+interval '1 minute' WHERE node=$1 AND version=$2 AND subscription=$3", node, version, sub)
			}
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			slog.Warn("sync queue unavailable")
		}
		time.Sleep(time.Second)
	}
}

// Use the live API first. Reconcile the complete node on a ban, stale
// subscription, or failed live operation, following the panel's fallback.
func (b *bot) provision(ctx context.Context, node, sub uuid.UUID) error {
	n, err := b.vpn.GetNodeByID(ctx, node)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if n.IsKilled || !n.IsActive {
		return nil
	}
	if sub != uuid.Nil {
		var credential uuid.UUID
		err = b.vpn.DB.Pool.QueryRow(ctx, `SELECT xray_uuid FROM subscriptions s JOIN users u ON u.id=s.user_id
 WHERE s.id=$1 AND NOT u.is_banned AND status='active' AND (expires_at IS NULL OR expires_at>now())
 AND (data_limit_bytes=0 OR billed_used_bytes<data_limit_bytes)`, sub).Scan(&credential)
		if err == nil {
			if err = b.vpn.Agent.AddUser(ctx, n, sub.String(), credential.String(), n.ParseRealityConfig().Flow); err == nil {
				return nil
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	return b.vpn.SyncNodeConfig(ctx, node)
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
		_, err = tx.Exec(ctx, "INSERT INTO bot_messages(chat,payload) VALUES($1,$2)", id, delivery{Text: "خطا در انجام درخواست. لطفاً دوباره تلاش کنید.", Buttons: []button{home}})
		return err
	})
}
