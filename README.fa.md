# hsub

> **hsub به پروژهٔ hstun منتقل شد.** این مخزن بایگانی شده است. پنل و عامل نود و بقیهٔ hsub حالا در
> [HamidrezaTg/hstun](https://github.com/HamidrezaTg/hstun) (hstun نسخهٔ ۰٫۱۲٫۰ به بعد) هستند: `hstun panel ...`، `hstun node-agent ...`، `hstun-ctl panel ...`.
> برای انتقال نصب hsub 0.2.x: hstun را به ۰٫۱۲٫۰ یا بالاتر ببرید و `hstun-ctl panel adopt-hsub` را اجرا کنید.

[English](README.md) · [فارسی](README.fa.md)

یک سرور کوچک اشتراک (subscription). برای هر کاربر، اشتراک **3x-ui** او را با کلیدهای **hstun** همان کاربر ادغام می‌کند و نتیجه را روی
یک نشانی محرمانهٔ یکتا می‌دهد؛ برنامه‌هایی مثل PTunnel، v2rayNG و Hiddify می‌توانند آن را وارد کنند.

## نصب سریع

روی سروری که hsub را اجرا می‌کند، با دسترسی root:

```bash
bash <(curl -Ls https://raw.githubusercontent.com/HamidrezaTg/hsub/main/install.sh) install --public-base https://sub.example.org
```

۱. جلوی hsub حتماً TLS بگذارید (نمونه‌ها: `deploy/nginx.example.conf` و `deploy/cloudflared.example.yml`). فقط مسیر `/<base_path>/` را به
`127.0.0.1:18480` بدهید و پشت پروکسی `trust_proxy = true` بگذارید.

۲. کاربر را اضافه کنید (کد جفت‌سازی hstun را `hstun-ctl user add` می‌دهد):

```bash
hsub-ctl user add alice \
  --upstream 'https://panel.example.org:2096/sub/SUBID' \
  --hstun-pair 'hstun-pair:...' --hstun-name 'Alice phone'
```

۳. نشانی را چاپ کنید و فقط از مسیر خصوصی برای همان کاربر بفرستید:

```bash
hsub-ctl user show alice --url
```

## نکات امنیتی

- **خودِ نشانی همان رمز است.** هر کس آن را داشته باشد سرورها و کلید hstun آن کاربر را دارد. اگر لو رفت: `hsub-ctl user rotate-token alice`.
- hsub فقط HTTP ساده روی loopback می‌دهد؛ حتماً پشت TLS بگذارید.
- فایل کاربران (`/etc/hsub/users.json`) توکن‌ها و کلیدهای hstun را دارد؛ دسترسی آن 0600 و مالکش کاربر `hsub` است.
- نشانی‌های اشتراک در لاگ نمی‌آیند؛ فقط نام کاربر ثبت می‌شود.

گزارش آسیب‌پذیری: [SECURITY.md](SECURITY.md). مجوز: AGPL-3.0-or-later.
