# AtlasVPN — پلتفرم VPN مقیاس‌پذیر (ایران -> خارج)

معماری استاندارد و قابل توسعه شامل:
- **Control Plane (`backend/`):** Go + PostgreSQL + Redis + ارتباط امن mTLS با نودها + Health Check خودکار + ضریب ترافیک + Kill Switch اضطراری + همراه با ربات آزمایشی تلگرام.
- **Node Agent (`agent/`):** باینری سبک Go + هسته `Xray-core` (پروتکل VLESS + Reality بدون نیاز به دامنه) با کنترل Live کاربران بدون ری‌استارت.
- **Admin & User Panel (`web/`):** React + Vite + TypeScript + Tailwind CSS + shadcn UI + React Hook Form + Zod + Axios + TanStack Query.
- **Deployment (`deploy/`):** تنظیمات آماده Docker Compose و اسکریپت‌های Ubuntu 24.04 برای سرور فرانسه و سرور ایران (بدون نیاز به دامنه، با قابلیت ارتقای فوری به دامنه در آینده).

---

## ساختار ریپو

```text
├── backend/              # Control Plane API + Workers (Go)
│   └── migrations/       # اسکیما PostgreSQL (کاربران، اشتراک، نود، کیف‌پول، تراکنش، آلرت)
├── agent/                # Node Agent + Xray-core Supervisor (Go)
├── web/                  # پنل مدیریت + پنل یوزر عمومی بدون لاگین (React + Vite)
└── deploy/
    ├── france/           # docker-compose کنترل‌پلین + دیتابیس + سرور خروج فرانسه
    ├── iran/             # docker-compose سرور لبه ایران + پروکسی سبک لینک اشتراک
    └── scripts/          # تولید گواهی mTLS و آماده‌سازی Ubuntu 24.04
```

---

## راهنمای استقرار سریع روی ۲ سرور Ubuntu 24.04 (بدون دامنه)

### ۱. آماده‌سازی هر دو سرور (Ubuntu 24.04)
ریپو را روی هر دو سرور کلون کنید و اسکریپت bootstrap را اجرا کنید (BBR، Docker و فایروال UFW را خودکار تنظیم می‌کند):

- روی سرور **فرانسه**:
  ```bash
  sudo bash deploy/scripts/setup-ubuntu24.sh france
  ```
- روی سرور **ایران**:
  ```bash
  sudo bash deploy/scripts/setup-ubuntu24.sh iran
  ```

### ۲. تولید گواهی‌های mTLS بین سرورها
روی سرور **فرانسه** اجرا کنید (آی‌پی‌های واقعی سرور فرانسه و ایران را جایگزین کنید):
```bash
bash deploy/scripts/gen-certs.sh <FRANCE_IP> <IRAN_IP>
```
سپس پوشه `deploy/iran/certs/` تولید شده را با `scp` به سرور ایران در مسیر `deploy/iran/certs/` کپی کنید.

### ۳. بالا آوردن سرور فرانسه (Control Plane + Exit Node)
```bash
cd deploy/france
cp .env.example .env
nano .env   # پسورد دیتابیس، JWT_SECRET، پسورد ادمین، PUBLIC_SUB_BASE_URL و FRANCE_AGENT_TOKEN را پر کنید
docker compose up -d --build
```
پنل مدیریت روی آدرس `http://<FRANCE_IP>:8080` بالا می‌آید.

### ۴. بالا آوردن سرور ایران (Edge Relay + Sub Proxy)
```bash
cd deploy/iran
cp .env.example .env
nano .env   # IRAN_AGENT_TOKEN و FRANCE_PANEL_UPSTREAM (<FRANCE_IP>:8080) را پر کنید
docker compose up -d --build
```

### ۵. اتصال دو سرور و ساخت اولین اشتراک در پنل ادمین
1. وارد پنل مدیریت شوید (`http://<FRANCE_IP>:8080`).
2. در بخش **سرورها و تونل‌ها**:
   - ابتدا سرور **فرانسه** را با نقش `foreign_exit`، آی‌پی فرانسه و همان `FRANCE_AGENT_TOKEN` ثبت کنید و دکمه **سینک کانفیگ** را بزنید.
   - سپس سرور **ایران** را با نقش `iran_edge`، آی‌پی ایران، همان `IRAN_AGENT_TOKEN` و سرور خروجی مقصد (`فرانسه`) ثبت کنید و دکمه **سینک کانفیگ** را بزنید.
3. در بخش **اشتراک‌ها** اولین اشتراک را بسازید (حجم، روز و ضریب دلخواه).
4. لینک اشتراک ساخته شده را مستقیماً در **v2rayTun** وارد کنید یا در مرورگر باز کنید تا **پنل یوزر** (حجم مصرفی، روز باقی‌مانده و QR) نمایش داده شود.

---

## ربات فارسی تلگرام (آزمایشی)

[راهنمای راه‌اندازی ربات](TELEGRAM.md) شامل تنظیمات مدیر، کاربران مجاز، قیمت‌گذاری، دعوت دوستان و آزمون خرید و تمدید است. ربات به صورت پیش‌فرض خاموش است. تأیید کاربر بدون استعلام بانکی اشتراک واقعی روی سرورهای متصل ایجاد می‌کند. فقط از پایگاه داده و سرور آزمایشی و اطلاعات کارت ساختگی استفاده کنید.

## گسترش در آینده
- **اضافه کردن سرور جدید ایران یا خارج:** فقط `agent` را روی سرور جدید بالا بیاورید و در پنل ادمین اضافه کنید.
- **اتصال به دامنه:** در `deploy/france/Caddyfile` و `deploy/iran/Caddyfile` به جای `:80` نام دامنه را قرار دهید تا Caddy خودکار HTTPS بگیرد.
