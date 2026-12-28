# AtlasVPN — پلتفرم VPN (ایران → خارج)

معماری کنترل‌پلین و دیتاپلین مبتنی بر VLESS + REALITY روی Xray-core و پل Trojan/TLS بدون نیاز به خرید دامنه:

- **Control Plane (`backend/`):** Go 1.24 + PostgreSQL 17 + Redis 7 + ارتباط mTLS اجباری با نودها (TLS 1.3) + ارزیاب متمرکز دسترسی + صف همگام‌سازی پایدار + ثبت وقایع ممیزی (Audit Log).
- **Node Agent (`agent/`):** سرویس Go + ناظر `Xray-core` با ذخیره پایدار وضعیت و کلید اضطراری (Kill Switch)، بازگشت امن (Rollback) و شمارنده‌های غیرمخرب ترافیک.
- **Admin & User Panel (`web/`):** React 19 + Vite 6 + TypeScript + Tailwind CSS v4 (باندل عمومی پورتال کاربر جدا از پنل مدیریت).
- **Deployment (`deploy/`):** فایل‌های Docker Compose، Caddyfile با HTTPS معتبر برای IP (Certbot 5.4+ shortlived)، ممیزی فایروال UFW/Docker و اسکریپت‌های چرخش گواهی و بکاپ رمزنگاری‌شده.

---

## هشدار امنیتی و حریم خصوصی زیرساخت
- سرور لبه ایران (Iran Edge) تونل کاربر را خاتمه داده و از طریق پل رمزنگاری‌شده به سرور خروج خارج متصل می‌شود؛ بنابراین سرور لبه ایران زیرساخت مورد اعتماد با دسترسی به متادیتای اتصال محسوب می‌شود و این موضوع باید به شفافیت به کاربران اعلام شود.
- پل آزمایشی Cloudflare Worker (`deploy/cloudflare/worker.js`) قرنطینه و غیرفعال شده است و فیلد `cf_worker_host` در کنترل‌پلین رد می‌شود.
- هرگز فایل `.env`، کلیدهای خصوصی، لینک‌های اشتراک واقعی، رسیدها یا آی‌پی مشتریان را در مخزن ثبت نکنید.

---

## حالت‌های اجرای ربات تلگرام (پیش‌فرض ایمن)
ربات تلگرام کاملاً اختیاری است و **به صورت پیش‌فرض غیرفعال (`TELEGRAM_BOT_MODE=disabled`)** می‌باشد. حتی با تنظیم `TELEGRAM_BOT_ENABLED=true`، در صورت خالی بودن `TELEGRAM_BOT_MODE` ربات در حالت **`support_only`** اجرا می‌شود و هیچ خرید، شارژ کیف‌پول یا اشتراک تست صادر نمی‌کند.

| حالت (`TELEGRAM_BOT_MODE`) | رفتار | کاربرد |
|---|---|---|
| `disabled` (پیش‌فرض) | فرآیند اجرا نمی‌شود؛ هیچ فروشی انجام نمی‌شود | نصب تازه و استقرار بدون ربات |
| `support_only` | دسترسی فقط-خواندنی به اشتراک‌های موجود، راهنما و پشتیبانی؛ خرید، شارژ، تست و تأیید سفارش در سرور مسدود است | پایلوت اولیه و پشتیبانی بدون فروش درون تلگرام |
| `sandbox` | فقط برای لیست غیرخالی `TELEGRAM_SANDBOX_USER_IDS` مجاز است؛ **هرگز** به ایجنت نودهای واقعی متصل نمی‌شود | تست ایزوله با دیتابیس آزمایشی |
| `live_stars` | فروش درون تلگرام صرفاً با **Telegram Stars (XTR)**؛ کارت‌به‌کارت غیرفعال است | فروش رسمی مطابق سیاست تلگرام |
| `live_card` | فعال‌سازی صریح پرداخت کارت‌به‌کارت و کیف‌پول (غیراستاندارد برای کالای دیجیتال در تلگرام) | فقط با تصمیم صریح اپراتور |

توقف فرآیند ربات (`docker compose --profile telegram stop telegram`) دسترسی اشتراک‌های فعال را قطع نمی‌کند. در حالت pause درون ربات، پیام‌های ورودی مصرف و نادیده گرفته می‌شوند تا callbackهای قدیمی پس از ازسرگیری بازپخش نشوند. برای جزئیات کامل، [TELEGRAM.md](TELEGRAM.md) را ببینید.

---

## استقرار تولیدی (۲ سرور Ubuntu 24.04 بدون دامنه)

### ۱. آماده‌سازی سیستم و فایروال محدود
به جای باز کردن عمومی پورت‌های مدیریتی، آی‌پی‌های مجاز را به اسکریپت بدهید:
```bash
# روی سرور فرانسه
sudo CONTROL_PLANE_IP=<FRANCE_IP> EDGE_NODE_IPS=<IRAN_IP> ADMIN_ALLOW_CIDR=<YOUR_ADMIN_CIDR> \
  bash deploy/scripts/setup-ubuntu24.sh france

# روی سرور ایران
sudo CONTROL_PLANE_IP=<FRANCE_IP> \
  bash deploy/scripts/setup-ubuntu24.sh iran
```

### ۲. تولید گواهی‌های mTLS تفکیک‌شده (بدون اشتراک کلید بین سرویس‌ها)
```bash
bash deploy/scripts/gen-certs.sh <FRANCE_IP> <IRAN_IP>
```
پوشه `deploy/iran/certs/` را به سرور ایران منتقل کنید. کلید CA در `deploy/france/ca-private/` نگهداری می‌شود و هرگز به کانتینرها mount نمی‌شود.

### ۳. صدور گواهی HTTPS معتبر برای IP سرور ایران (Certbot 5.4+ Short-Lived)
```bash
sudo bash deploy/scripts/setup-ip-https.sh <IRAN_IP> --staging   # ابتدا آزمون staging
sudo bash deploy/scripts/setup-ip-https.sh <IRAN_IP>             # سپس صدور واقعی
```
پایش انقضای گواهی را دو بار در روز اجرا کنید:
```bash
bash deploy/scripts/check-tls-cert.sh <IRAN_IP> 2096
```

### ۴. تنظیم محیط و اجرای سرویس‌ها
- در `deploy/france/.env` مقادیر امن تولیدی (`ATLAS_ENV=production`، `JWT_SECRET` حداقل ۳۲ کاراکتر تصادفی، `ADMIN_PASSWORD` قوی، `CORS_ORIGINS` مشخص، `PUBLIC_SUB_BASE_URL=https://<IRAN_IP>:2096`) را وارد کنید.
- پنل ادمین روی `127.0.0.1:8080` (دسترسی خصوصی از طریق SSH tunnel یا VPN مدیریتی) و مبدا عمومی با mTLS روی پورت `8444` (فقط برای پروکسی ایران) گوش می‌دهد.

---

## راستی‌آزمایی محلی و CI
```bash
cd backend && go vet ./... && go test -count=1 -v ./...
cd agent && go vet ./... && go test -count=1 -v ./...
cd web && npm ci --ignore-scripts --no-audit --no-fund && npm run build
```
تست‌های یکپارچه دیتابیس در `.github/workflows/ci.yml` با PostgreSQL 17 + `pgcrypto` اجرا می‌شوند و در صورت Skip شدن هر تست، CI خطا می‌دهد. مستندات عملیات و رول‌بک در `docs/rollout-and-runbooks.md` و گزارش سازگاری کلاینت‌ها در `docs/client-results.md` قرار دارند.
