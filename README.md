# 3x-ui Sales Bot (Go) — ربات فروش VPN تلگرام برای پنل MHSanaei/3x-ui

ربات فروش و مدیریت اشتراک VPN نوشته‌شده با **Go**، متصل به پنل **[MHSanaei/3x-ui](https://github.com/MHSanaei/3x-ui)**.

## امکانات

- **پروتکل‌های پشتیبانی‌شده در 3x-ui:**
  - `VLESS` (با پشتیبانی کامل از **Reality**، `serverNames`، `settings.publicKey`، `spiderX`، `flow=xtls-rprx-vision` و ترنسپورت‌های `tcp`, `ws`, `grpc`, `httpupgrade`, `xhttp`)
  - `VMess`
  - `Trojan`
  - `Shadowsocks` (کلاسیک و `2022-blake3-*`)
- **ارتباط مستقیم با API پنل 3x-ui (`internal/xui`):**
  - ورود سشن (`/login`)، پشتیبانی از `Web Base Path` و تمدید خودکار سشن هنگام `401` / `404` / `302`
  - استعلام مصرف ترافیک (`/panel/api/inbounds/getClientTraffics/{email}` و `getClientTrafficsById/{id}`)
  - ساخت، تمدید، ویرایش، حذف و ریست ترافیک کلاینت‌ها
  - پشتیبانی از لینک اشتراک (`XUI_SUB_URL`)
- **امکانات ربات تلگرام (`internal/bot`):**
  - خرید سرویس با انتخاب نام کاربری دلخواه و بررسی تکراری نبودن در دیتابیس و پنل
  - ارسال رسید کارت‌به‌کارت و تأیید/رد توسط ادمین با ساخت خودکار اکانت
  - اکانت تست رایگان ۲۴ ساعته (۱ گیگابایت)
  - مشاهده سرویس‌های من، مصرف لحظه‌ای ترافیک، دریافت مجدد لینک و تمدید سرویس
  - پنل مدیریت `/admin` (آمار، پلن‌ها، Inboundهای زنده 3x-ui، تنظیم Inbound تست، پیام همگانی)
- **دیتابیس SQLite بدون نیاز به CGO (`modernc.org/sqlite`)** و سرور وضعیت `/healthz`

---

## نصب و اجرا

```bash
git clone https://github.com/amirh55/3xui-sales-bot.git
cd 3xui-sales-bot
cp .env.example .env
```

مقادیر `.env` را پر کنید (`BOT_TOKEN`، `ADMIN_IDS`، `XUI_BASE_URL`، `XUI_USERNAME`، `XUI_PASSWORD`، `CARD_NUMBER` و ...) و اجرا کنید:

```bash
go mod tidy
go run ./cmd/bot
```

یا فایل اجرایی بسازید:

```bash
go build -o 3xui-sales-bot ./cmd/bot
./3xui-sales-bot
```

## اجرای تست‌ها

```bash
go test -v ./...
```
