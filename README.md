# HavenAMP

Lingkungan pengembangan web lokal portabel untuk Windows 11 berbasis Go, Wails v2, dan React. HavenAMP membundel manajemen layanan Nginx, PHP (multi-versi per-domain), MySQL, Adminer (`http://db.test`), **Local Mailpit** (`http://mail.test`), Auto-SSL lokal untuk domain `.test`, backup/restore database atomik, diagnostik self-heal, serta integrasi Cloudflare Quick Tunnel dan ngrok dalam satu aplikasi desktop ringan.

![Tampilan Dashboard HavenAMP](docs/screenshots/dashboard.png)

## Fitur Utama

* **Streaming Import `.sql`/`.sql.gz`, Log & Disk Cleaner, Laci Output 4 KB & Sakelar Ekstensi PHP (`v1.14.0`):**
  * **Streaming Import SQL/Gzip di Database:** Tombol **Import** per database pengguna (plus drag-drop `.sql` / `.sql.gz`) mengalirkan isi dump langsung lewat buffer 64 KB ke `stdin` `mysql.exe` (dekompresi `compress/gzip` on-the-fly tanpa file sementara di disk, autentikasi `MYSQL_PWD` env-only, **Windows Job Object**, ring-buffer stderr 4 KB, progress bar deterministik & tombol **Cancel**).
  * **Log & Disk Cleaner di System Health:** Pemindaian on-demand ukuran folder log (`Nginx`, `PHP`, `MySQL / MariaDB`, `HavenAMP & Tunnel`) dengan validasi kanonis non-symlink/reparse, allowlist ketat berkas log/rotasi (data & konfigurasi MySQL terlindungi), serta aksi **Clear** per kategori / **Clear All Logs** berkonfirmasi dua langkah yang melewati berkas terkunci Windows secara anggun.
  * **Laci Output 4 KB (Dev Server & Queue Worker):** Tombol **Output** pada kartu proyek membuka laci monospace berbatas memori (`max-height` tetap, **Refresh**/**Copy**/**Close**) yang membaca ring-buffer memori 4 KB tanpa file log disk baru. Polling 1,5 detik hanya berjalan saat laci terbuka, tab terlihat, dan proses berstatus `running` (**0 MB idle**).
  * **Sakelar Ekstensi PHP per Versi:** Panel **Ekstensi PHP (`php.ini`)** menampilkan 16 ekstensi terkurasi (+ `.dll` tambahan di `ext/`), penanda `zend_extension`, validasi keberadaan `.dll` aktual, penulisan `php.ini` atomik (mempertahankan komentar, urutan bagian, dan mixed EOL), serialisasi `phpExtMu` + `opMu`, serta restart otomatis khusus pool PHP versi terkait.
* **Wi-Fi LAN Access (`sslip.io`), Private Firewall & App Logcat On-Demand (`v1.12.0`):**
  * Sakelar **LAN Access** per proyek (`php` maupun `proxy`) untuk membuka proyek lokal langsung dari HP fisik di jaringan Wi-Fi yang sama lewat `<slug>.<ip>.sslip.io` (lengkap dengan **Copy URL**, deteksi perubahan IP + tombol **Sync LAN IP**, serta SAN otomatis pada sertifikat Auto-SSL lokal).
  * Isolasi ketat antarmuka LAN: proyek non-LAN tetap terkunci *loopback-only*, sementara `auto._00_lan_default.conf` menolak permintaan HTTP tak cocok dengan `return 444;` (dan `ssl_reject_handshake on;` + `return 444;` untuk HTTPS).
  * Kontrol satu klik **Windows Firewall (Profil `Private`)** via elevasi UAC aman (terkunci ketat ke `Profile=Private`, biner `nginx.exe`, dan port HTTP/HTTPS aktif) serta pengecekan status read-only on-demand.
  * **App Logcat On-Demand (`adb logcat --pid`):** Tombol **Logcat** di kartu proyek mobile dan **App Logcat** di kartu perangkat aktif membuka modal `<dialog>` berbatas memori (ring-buffer **200 baris / 32 KB**, tanpa file log di disk, maksimal 1 sesi aktif di bawah **Windows Job Object**), filter `All`/`Warn`/`Error`, auto-scroll cerdas, tombol **Clear**/**Copy**, serta berhenti otomatis saat modal ditutup atau aplikasi keluar (**0 MB idle**).
  * Evaluasi `applicationIdSuffix` khusus buildType `debug` pada Gradle (`.kts`/Groovy) dan perapian elipsis label tombol **Run on Device**.
* **Manajemen Layanan Terpadu & Profil Ringan (`v1.8.1`):** Kontrol cepat Nginx, PHP-CGI, dan MySQL dengan deteksi *orphan port*, pilihan **Memory Profile** (*Balanced* vs *Low Memory*), serta opsi *Start minimized to system tray*, *Auto-start services on launch*, dan *Skip MySQL on Start All (On-demand database)*.
* **Multi-PHP Per-Domain & Kontrol Runtime (`v1.8.1`):** Pengaturan versi PHP global maupun per-domain `.test`, validasi `nginx -t` otomatis sebelum reload (*rollback* aman), serta manajemen ekstensi `php.ini` per versi langsung dari UI.
* **Reverse Proxy VHost & Dev Server On-Demand (`v1.11.0`):**
  * Dukungan proyek non-PHP (`Node.js`, `Vite`, `Next.js`, `Go`, `Python`) dengan domain lokal `*.test`, proxy WebSocket/HMR penuh (`$connection_upgrade`), serta **Auto-SSL** `https://*.test` yang terkunci ketat ke loopback `127.0.0.1:<port>` (menolak bentrok port HTTP/HTTPS Nginx).
  * Sakelar **Dev Server** on-demand pada kartu proyek reverse proxy (**0 MB RAM** saat nonaktif) dengan detektor preset otomatis aman tanpa input shell bebas (`npm`/`pnpm`/`yarn`/`bun` `dev`/`start`, `go run .`, `python manage.py runserver` via `.venv`/`venv`/PATH), eksekusi `.cmd` tervalidasi via `System32\cmd.exe /d /v:off /s /c`, terikat ke **Windows Job Object** (`JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`), dan *ring-buffer* memori 4 KB.
  * Berhenti otomatis saat port target diubah, proyek dipindahkan/dihapus, atau aplikasi ditutup.
* **Mobile Devices & Run on Device (`v1.10.0`):**
  * Menu **Devices** untuk deteksi on-demand `adb`, `emulator`, dan `scrcpy`, peluncuran AVD terpisah (*Start* / *Cold Boot*), mirroring layar `scrcpy`, koneksi **USB & Wi-Fi ADB** (termasuk *pairing* Android 11+ kode 6 digit), dan penetapan *Active Target* tanpa polling latar belakang (**0 MB idle**).
  * Tombol **Run on Device** pada kartu proyek Android Gradle (`.kts`/Groovy) dan Flutter dengan pembacaan `Application ID` langsung tanpa memanggil Gradle/JVM serta pengecekan paket eksak di target device.
  * Modal **APK Not Found on Device** menawarkan **Build & Install APK** (`gradlew.bat assembleDebug --no-daemon` atau `flutter build apk --debug`) di bawah **Windows Job Object** (`JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`) dengan tombol **Cancel Build**, atau **Install Existing APK...** (instal APK debug terdeteksi maupun pilih berkas `.apk` manual).
  * Aksi cepat **Port Bridge (`adb reverse`)** (preset `80, 443`, port kustom `1..65535`, serta tombol *Clear*) dan **Send Root CA** untuk mendorong sertifikat Auto-SSL lokal ke `/sdcard/Download/havenamp-rootCA.crt`.
* **Laravel Workspace Suite (`v1.10.0`):**
  * **Terminal Terisolasi per Versi PHP:** Tombol **Terminal** pada kartu proyek membuka `pwsh.exe`/`powershell.exe` langsung di folder proyek dengan direktori `php.exe` proyek (serta `composer` bila tersedia) di-prepend ke `$env:PATH` sesi tanpa mengubah *Environment Variables* global Windows.
  * **Sync Full `.env`:** Tombol satu klik untuk menyelaraskan `APP_URL`, blok `DB_*` (sekaligus `CREATE DATABASE IF NOT EXISTS` bila MySQL aktif), dan blok `MAIL_*` ke Mailpit secara aman sambil mempertahankan komentar dan kunci `.env` kustom pengguna.
  * **Queue Worker On-Demand:** Sakelar **Queue Worker** (`php artisan queue:work --sleep=3 --tries=3 --max-time=3600 --no-interaction`) berjalan dengan **0 MB RAM** saat nonaktif, diikat ke **Windows Job Object** (`JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`) agar bebas proses yatim saat aplikasi ditutup/pindah PHP/hapus proyek, dan menangkap error ke *ring-buffer* memori 4 KB tanpa file log sementara.
* **Local Mailpit On-Demand, Multi-Inbox & Copy OTP (`v1.9.3`):**
  * Berjalan *on-demand* dengan **0 MB RAM** saat berhenti dan biner `mailpit.exe` hanya diunduh saat diminta melalui verifikasi integritas **SHA-256** dari rilis resmi GitHub (`axllent/mailpit`).
  * Proxy Nginx otomatis pada `http://mail.test` (dukungan WebSocket live update dan **Auto-SSL** `https://mail.test` bila Local Root CA sudah dipercaya).
  * Sakelar mode penyimpanan **Keep History** (`persistent` SQLite lokal dengan batas pesan dapat diatur) vs **Clear on Stop** (`ephemeral` *in-memory*).
  * Ringkasan **Active Multi-Inbox** menampilkan pill penerima virtual (`email@domain.test (jumlah)`) beserta tombol **Copy OTP (`<kode>`)** satu klik langsung di kartu Mailpit (diekstrak hemat memori dari metadata `Subject` & `Snippet`).
  * Tombol **Sync Full .env** (beserta kompatibilitas API `SyncProjectMailEnv`) pada kartu proyek PHP/Laravel untuk menyelaraskan `APP_URL`, `DB_*`, serta `MAIL_*` ke SMTP Mailpit lokal (`127.0.0.1:<smtpPort>`, bawaan `1025`).
* **Database Instan, Streaming Quick Clone & Snapshot Aman (`v1.9.3`):** Akses cepat Adminer di `http://db.test`, tombol **Duplicate** untuk kloning database MySQL secara *streaming* (`mysqldump` stdout langsung ke `mysql` stdin tanpa file `.sql` sementara di disk + rollback `DROP DATABASE` bila gagal), serta fitur *Database Snapshots & Safe Restore* (`.sql.gz` atomik dengan *pre-restore backup* otomatis).
* **Diagnostik & Port Conflict Self-Healing (`v1.9.2`):** Pemeriksaan kesehatan stack lokal, perbaikan otomatis di tab **Diagnostik**, serta tombol **Stop Process** berkonfirmasi dua langkah dengan pagar proteksi proses sistem Windows (`System`, `svchost.exe`, `lsass.exe`, dll.) dan validasi anti-PID-reuse.
* **Tampilan Kustom & System Tray:** Dukungan latar gambar/video dengan preset kontras, serta berjalan rapi di System Tray Windows.
* **Pembaruan Otomatis Aman:** Pemeriksaan rilis GitHub otomatis dengan verifikasi integritas `checksums.sha256` (*fail-closed*).

## Keperluan & Syarat Sebelum Mengunduh

Pastikan perangkat memenuhi syarat berikut sebelum mengunduh dan menjalankan HavenAMP:

* **Sistem Operasi:** Windows 11 64-bit (`amd64`).
* **Microsoft Edge WebView2 Runtime:** Sudah terpasang bawaan di sebagian besar Windows 11. Jika jendela aplikasi gagal tampil, pasang dari [halaman resmi Microsoft Edge WebView2](https://developer.microsoft.com/en-us/microsoft-edge/webview2/).
* **Microsoft Visual C++ Redistributable (x64):** Diperlukan agar biner runtime PHP dan MySQL berjalan tanpa error DLL (seperti `VCRUNTIME140.dll`). Unduh versi x64 terbaru dari [halaman resmi Microsoft Learn](https://learn.microsoft.com/en-us/cpp/windows/latest-supported-vc-redist).
* **Hak Akses Administrator (UAC):** Dibutuhkan saat mendaftarkan domain `.test` (termasuk `mail.test` dan `db.test`) ke file `hosts` Windows serta saat memasang *HavenAMP Local Root CA* untuk Auto-SSL.
* **Port Lokal Tidak Bentrok:** Hentikan layanan web lokal lain (seperti XAMPP, Laragon, WAMP, atau IIS) agar port bawaan `80`, `443`, `3306`, serta port Mailpit `1025`/`8025` dapat digunakan dengan lancar.
* **Lokasi Instalasi & Ruang Disk:** Sediakan ruang kosong minimal ~500 MB untuk paket Full dan data proyek. Disarankan mengekstrak HavenAMP ke jalur pendek tanpa spasi, misalnya `C:\HavenAMP`.

## Perbedaan Paket Rilis: Core vs Full

| Aspek | Paket Core (`*-core-windows-amd64.zip`) | Paket Full (`*-full-windows-amd64.zip`) |
|---|---|---|
| **Isi Paket** | Biner `HavenAMP.exe` dan helper `havenamp-hosts.exe` | Biner aplikasi + runtime bawaan (Nginx, PHP, MySQL, Adminer) |
| **Ukuran Unduhan** | Ringan (~15 MB) | Besar (~150+ MB) |
| **Cocok Untuk** | Pengguna lama yang melakukan pembaruan aplikasi (termasuk target default *auto-update*) | Instalasi baru dari nol agar langsung siap pakai |

Unduh rilis terbaru di halaman [GitHub Releases](https://github.com/myubitanfidz/HavenAMP/releases).

## Alur Pembaruan Otomatis & Verifikasi `checksums.sha256`

Setiap rilis HavenAMP menyertakan berkas manifest `checksums.sha256`. Saat pembaruan dijalankan dari dalam aplikasi:

1. HavenAMP memeriksa rilis terbaru di GitHub Releases dan memprioritaskan aset **Core ZIP** agar konfigurasi serta data `runtime/` pengguna tetap aman.
2. Aplikasi mengunduh `checksums.sha256` (dibatasi maksimal 64 KiB) lalu mencocokkan nama arsip target.
3. Selama pengunduhan ZIP, hash SHA256 dihitung secara *streaming* dan dibandingkan memakai perbandingan *constant-time*.
4. Jika `checksums.sha256` tidak ada, nama file tidak terdaftar, atau hash tidak cocok, file sementara langsung dihapus dan pembaruan dibatalkan (*fail-closed*).

## Menambah atau Mengganti Versi PHP, MySQL, Nginx, dan Adminer

HavenAMP tidak mengunci Anda pada satu versi runtime saja:

1. Buka menu **Settings**, lalu lihat panel **Sumber Unduhan Resmi (Pilih Versi Manual)** untuk membuka halaman rilis resmi PHP (Windows), MySQL Community Server, Nginx, atau Adminer.
2. Klik tombol **Pasang ZIP di Modules** (atau buka langsung tab **Modules & PHP**).
3. Pilih atau seret file `.zip` runtime (atau file `adminer.php`) ke area installer. HavenAMP akan memeriksa isi paket, memangkas file non-runtime yang tidak perlu, lalu memasangnya secara atomik ke:
   * PHP: `runtime\bin\php\<versi>` (mempertahankan `php.ini` lama)
   * MySQL: `runtime\bin\mysql`
   * Nginx: `runtime\bin\nginx`
   * Adminer: `runtime\bin\adminer\adminer.php`
   * Mailpit (diunduh *on-demand* dari menu **Local Mailpit**): `runtime\bin\mailpit\mailpit.exe`
4. Klik **Buka runtime\bin** di Settings kapan saja jika ingin memeriksa folder biner secara langsung di Windows Explorer.

![Pengaturan dan Modul HavenAMP](docs/screenshots/settings-modules.png)

## Build Lokal

Bagian ini hanya diperlukan jika Anda ingin mem-build HavenAMP dari *source code*. Pengguna biasa cukup mengunduh arsip siap pakai di halaman [GitHub Releases](https://github.com/myubitanfidz/HavenAMP/releases).

### Prasyarat Build (Jika Belum Terpasang)

1. **Go (disarankan versi stabil terbaru):** Unduh installer Windows (`.msi`) dari [go.dev/dl](https://go.dev/dl/) dan ikuti panduan di [go.dev/doc/install](https://go.dev/doc/install). Pastikan `%USERPROFILE%\go\bin` sudah masuk ke `PATH`.
2. **Node.js (disarankan versi LTS):** Unduh installer Windows (`.msi`) dari [nodejs.org/en/download](https://nodejs.org/en/download) (sudah termasuk `npm`).
3. **Wails CLI v2:** Setelah Go terpasang, buka ulang terminal lalu pasang lewat perintah berikut (lihat detail di [dokumentasi resmi Wails v2](https://v2.wails.io/docs/gettingstarted/installation/)):

```powershell
go install github.com/wailsapp/wails/v2/cmd/wails@latest
```

Verifikasi seluruh prasyarat (termasuk Go, npm, dan WebView2) sebelum build:

```powershell
go version
node -v
wails doctor
```

### Perintah Build & Verifikasi

```powershell
# Build biner lokal
.\build.ps1 -Version "1.14.0"

# Kemas paket Core ZIP + checksums.sha256
.\build.ps1 -Version "1.14.0" -PackageRelease

# Kemas paket Full ZIP (memerlukan biner runtime di build\bin\runtime\bin)
.\build.ps1 -Version "1.14.0" -PackageRelease -IncludeBinaries

# Verifikasi unit test & benchmark
go vet ./...
go test -race -count=1 -p 4 ./...
go test -run "^$" -bench "BenchmarkGetDashboardStateMultiPHP" -benchmem -count 3 .
node --test "frontend/tests/*.test.mjs"
cd frontend; npx tsc --noEmit; npm run build
```
