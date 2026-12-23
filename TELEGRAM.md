# ربات فارسی اطلس

این نسخه برای آزمایش خصوصی است. با زدن «پرداخت کردم» اشتراک روی سرورهای متصل فعال می‌شود. هیچ انتقال وجهی بررسی نمی‌شود. اطلاعات کارت آزمایشی به صورت متنی در پایگاه داده و گفتگو ثبت می‌شود. **از کارت واقعی، پول واقعی یا سرور عملیاتی استفاده نکنید.**

## راه‌اندازی

۱. از طریق [BotFather](https://t.me/BotFather) یک ربات آزمایشی بسازید. این ربات با روش دریافت دوره‌ای پیام‌ها کار می‌کند. برای آن وب‌هوک فعال نکنید. توکن را تنها در فایل محلی محیط نگه دارید.

۲. روی سرور آزمایشی، سرویس‌های فرانسه و گواهی‌های ارتباط با نودها را مطابق راهنمای اصلی آماده کنید. در فایل `deploy/france/.env` متغیرهای زیر را تنظیم کنید. مقدارهای نمونه را جایگزین کنید.

```dotenv
TELEGRAM_BOT_ENABLED=true
TELEGRAM_PAYMENT_MODE=test
TELEGRAM_BOT_TOKEN=
TELEGRAM_OWNER_ID=123456789
TELEGRAM_TEST_USER_IDS=123456790,123456791
TELEGRAM_SUPPORT_USERNAME=example_support
PUBLIC_SUB_BASE_URL=https://sub.example.org
```

شناسه مالک و کاربران مجاز باید عددی باشد. مالک به صورت خودکار اجازه خرید آزمایشی دارد. مدیران دیگر برای خرید باید در فهرست مجاز باشند. کاربران خارج از فهرست با اجرای `/start` شناسه خود را دریافت می‌کنند. برای پشتیبانی نام کاربری عمومی تلگرام را وارد کنید. نشانی پنل در تنظیمات وب بر مقدار محیطی اولویت دارد. از نشانی عمومی معتبر با HTTPS استفاده کنید. در تنظیمات پیش‌فرض Caddy باید HTTPS را جداگانه فعال کنید.

۳. سرویس را در یک محیط مجزا اجرا کنید.

```sh
cd deploy/france
docker compose --profile telegram up -d --build
docker compose logs -f telegram
```

سرویس backend ساختار پایگاه داده را به‌روز می‌کند. در صورت آماده نبودن جداول، سرویس ربات دوباره شروع می‌شود. تنها یک نمونه از ربات را اجرا کنید. پس از تغییر فایل محیط، دستور زیر را اجرا کنید.

```sh
docker compose --profile telegram up -d telegram
```

۴. در گفتگوی خصوصی مالک، دستور `/admin` را بفرستید. در بخش کارت‌ها یک کارت ساختگی مانند `0000000000000000 آزمایش` اضافه و تأیید کنید. از پنل وب، نود آزمایشی را فعال کنید. در صورت نبود نود، سفارش ثبت می‌شود ولی لینک اشتراک پیکربندی اتصال نخواهد داشت.

## آزمون خرید و تمدید

- با `/start`، خرید سه‌ماهه با حجم کل ۹۰ گیگابایت را انتخاب کنید. قیمت اولیه ۷۲۰٬۰۰۰ تومان است. قیمت به مدت ۳۰ دقیقه برای سفارش محفوظ است. با تغییر طرح، کارت یا تخفیف ممکن است نیاز به سفارش جدید باشد.
- در طرح دلخواه یک عدد از ۱ تا ۹۰ روز و سپس یک عدد از ۱ تا ۳۰۰ گیگابایت وارد کنید. حجم برای کل دوره است. مدیر می‌تواند نرخ هر گیگابایت را تغییر دهد. تخفیف درصدی برای سفارش بعدی است و مبلغ به تومان کامل رو به بالا گرد می‌شود.
- پس از تأیید آزمایشی، از «اشتراک‌های من» لینک، تصویر QR و پنل را بررسی کنید. تمدید روی همان لینک، زمان و حجم اضافه می‌کند. هر ماه ۳۰ روز است.
- برای آزمون دعوت، کاربر مجاز دیگری باید اولین بار با لینک دعوت شروع کند. اولین تأیید آزمایشی او به صورت پیش‌فرض ۵ گیگابایت به آخرین اشتراک فعال دعوت‌کننده اضافه می‌کند. اگر اشتراک فعالی وجود نداشته باشد، هدیه در خرید یا تمدید بعدی اعمال می‌شود.
- فقط مالک می‌تواند مدیر اضافه یا حذف کند. مدیران می‌توانند طرح، نرخ، کارت، پشتیبانی، تخفیف، هدیه، دعوت و ارسال پیام را مدیریت کنند. مسدود کردن کاربر، دسترسی ربات و پنل اشتراک را متوقف می‌کند. تغییر دسترسی نودها پس از همگام‌سازی اعمال می‌شود. زمان انقضا متوقف نمی‌شود.

## مدیریت از پنل وب

بعد از ورود با حساب مدیر اصلی وب، از منوی «ربات تلگرام» یا مسیر `/telegram` وارد شوید. این قسمت به حساب تلگرام مدیر نیاز ندارد. می‌توانید نرخ، طرح‌ها، کارت‌های آزمایشی، مدیران تلگرام، پشتیبانی، دعوت دوستان، پاداش‌ها و سفارش‌ها را مدیریت کنید. برای ارسال پیام خصوصی، مسدود کردن، تخفیف یا هدیه، در بخش «کاربران» ردیف فرد را باز کنید. پیام همگانی در بخش «اطلاع‌رسانی» قرار دارد.

کلید غیرفعال‌سازی، گفت‌وگوهای نیمه‌کاره را پاک و سفارش‌های باز را لغو می‌کند. تا وقتی سرویس اجرا می‌شود، ربات پیام‌های ورودی را در حالت غیرفعال نادیده می‌گیرد. پیام‌های خروجی در صف می‌مانند. درخواست ارسال در حال اجرا ممکن است کامل شود. اشتراک‌ها و همگام‌سازی سرورها ادامه دارند. با فعال‌سازی، ارسال پیام‌های صف از سر گرفته می‌شود.

این کلید جایگزین راه‌اندازی سرویس نیست. وضعیت اتصال بر اساس دریافت موفق به‌روزرسانی تلگرام در ۹۰ ثانیه اخیر نمایش داده می‌شود. در ارتقا، سرویس‌های backend، web و telegram را با هم بازسازی کنید. توکن و شناسه مالک در فایل محیط باقی می‌مانند.

## Operations and tests

The bot is opt-in. The API applies migrations 006 and 007 even with the bot disabled. These add 12 bot plans to the shared database, separate the bot catalog from web templates and leave pre-existing plans unpublished in Telegram. Test orders write real subscription and transaction rows with a `test:` reference. Keep this database separate from production accounting.

The bot retries failed provisioning once per minute. Inspect `bot_sync` for pending jobs and the admin statistics for pending or failed notifications. Full reconciliation after a ban or a failed live add can restart Xray. Stop polling with `docker compose --profile telegram stop telegram`. Stopping the bot leaves existing subscriptions active. Disable them in the panel if needed.

Run from the backend directory with Go 1.24 or newer. The optional PostgreSQL test uses a temporary schema in a disposable database with schema and pgcrypto permissions. It mocks Telegram and the agent locally and requires no token.

```sh
go test ./...
TEST_DATABASE_URL='postgres://localhost/atlas_test?sslmode=disable' go test -p 1 -count=1 ./internal/telegram ./internal/handlers
go vet ./...
```
