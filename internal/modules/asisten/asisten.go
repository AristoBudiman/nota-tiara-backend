package asisten

import (
	"backend/internal/database"
	"context"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
)

var (
	geminiClient   *GeminiClient
	telegramClient *TelegramClient
	rateLimiter    = NewAdminRateLimiter(10, 1*time.Minute)

	pollCancelMu sync.Mutex
	pollCancel   context.CancelFunc
)

// RegisterRoutes mendaftarkan seluruh endpoint asisten di akhir registrasi route main.go.
func RegisterRoutes(app *fiber.App, api fiber.Router) {
	api.Get("/asisten/status", GetStatusHandler)
	api.Post("/asisten/pesan", PostPesanHandler)
	api.Post("/asisten/suara", PostSuaraHandler)
	api.Post("/asisten/konfirmasi/:id", PostKonfirmasiHandler)
	api.Post("/asisten/telegram/kode", PostTelegramKodeHandler)

	// Endpoint webhook publik (di luar grup /api), dilindungi header X-Telegram-Bot-Api-Secret-Token
	app.Post("/telegram/webhook", PostTelegramWebhookHandler)
}

// Init membaca konfigurasi env dan menyalakan klien Gemini serta Telegram sesuai mode.
func Init() {
	cfg := LoadConfigFromEnv()
	currentConfig = cfg
	LogConfigStatus(cfg)

	if !cfg.IsAktif() {
		return
	}

	geminiClient = NewGeminiClient(cfg.GeminiAPIKey, cfg.GeminiModel)

	if cfg.TelegramBotToken == "" {
		log.Println("ℹ️ Asisten Telegram: tidak dinyalakan karena TELEGRAM_BOT_TOKEN kosong")
		return
	}

	telegramClient = NewTelegramClient(cfg.TelegramBotToken)

	switch cfg.TelegramMode {
	case "polling":
		startTelegramPolling(cfg)
	case "webhook":
		if cfg.PublicBackendURL == "" || cfg.TelegramWebhookSecret == "" {
			log.Println("⚠️ Asisten Telegram: mode webhook tetapi PUBLIC_BACKEND_URL atau TELEGRAM_WEBHOOK_SECRET kosong, bot tidak dinyalakan")
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			webhookURL := cfg.PublicBackendURL + "/telegram/webhook"
			if err := telegramClient.SetWebhook(ctx, webhookURL, cfg.TelegramWebhookSecret); err != nil {
				log.Printf("⚠️ Asisten Telegram gagal setWebhook: %v", err)
			} else {
				log.Printf("✅ Asisten Telegram webhook aktif: %s", webhookURL)
			}
		}()
	default:
		log.Printf("ℹ️ Asisten Telegram: TELEGRAM_MODE=%q tidak dikenal (gunakan polling/webhook), bot tidak dinyalakan", cfg.TelegramMode)
	}
}

func startTelegramPolling(cfg Config) {
	pollCancelMu.Lock()
	if pollCancel != nil {
		pollCancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	pollCancel = cancel
	pollCancelMu.Unlock()

	go func() {
		// Pastikan webhook lama dihapus agar getUpdates berjalan normal
		delCtx, delCancel := context.WithTimeout(ctx, 10*time.Second)
		if err := telegramClient.DeleteWebhook(delCtx); err != nil {
			log.Printf("⚠️ Asisten Telegram deleteWebhook: %v", err)
		}
		if username, err := telegramClient.GetMe(delCtx); err == nil {
			log.Printf("✅ Asisten Telegram polling aktif (@%s, token=%s)", username, Last4(cfg.TelegramBotToken))
		} else {
			log.Printf("⚠️ Asisten Telegram getMe gagal: %v", err)
		}
		delCancel()

		var offset int64 = 0
		for {
			select {
			case <-ctx.Done():
				return
			default:
			}
			if !currentConfig.IsAktif() {
				time.Sleep(5 * time.Second)
				continue
			}

			pollCtx, pCancel := context.WithTimeout(ctx, 30*time.Second)
			updates, err := telegramClient.GetUpdates(pollCtx, offset, 20)
			pCancel()
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				log.Printf("⚠️ Asisten Telegram polling error: %v", err)
				time.Sleep(5 * time.Second)
				continue
			}

			for _, u := range updates {
				if u.UpdateID >= offset {
					offset = u.UpdateID + 1
				}
				go func(upd TelegramUpdate) {
					uCtx, uCancel := context.WithTimeout(context.Background(), 60*time.Second)
					defer uCancel()
					ProcessTelegramUpdateWith(uCtx, database.DB, currentConfig, telegramClient, upd)
				}(u)
			}
		}
	}()
}

// HandleAsistenInput adalah otak utama asisten yang dipakai bersama oleh kanal web dan Telegram.
func HandleAsistenInput(ctx context.Context, uc UserContext, text string, audioBytes []byte, audioMime string) AsistenResponse {
	if geminiClient == nil {
		return AsistenResponse{Status: "gagal", Pesan: "Asisten sedang sibuk, coba lagi sebentar atau input lewat aplikasi."}
	}

	allowed := FilterActionsForUser(uc.Role, uc.Permissions)
	ref := FetchReferenceData(ctx, uc)
	systemPrompt := BuildSystemPrompt(allowed, ref, "")

	intent, err := geminiClient.ParseIntent(ctx, systemPrompt, text, audioBytes, audioMime)
	if err != nil {
		CatatLogAsisten(uc.AdminID, uc.Kanal, text, "", "gagal", 0, err.Error())
		return AsistenResponse{Status: "gagal", Pesan: "Asisten sedang sibuk, coba lagi sebentar atau input lewat aplikasi."}
	}

	logInput := text
	if logInput == "" && intent.Transkrip != "" {
		logInput = intent.Transkrip
	}

	if intent.Aksi == "ditolak_kelompok_c" {
		msg := "Maaf, tindakan tersebut hanya bisa dilakukan langsung melalui aplikasi web Tiara, tidak melalui Asisten."
		CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, intent.Aksi, "ditolak", 0, msg)
		return AsistenResponse{Status: "ditolak", Aksi: intent.Aksi, Transkrip: intent.Transkrip, Pesan: msg}
	}

	if intent.Aksi == "tidak_diizinkan" {
		msg := "Maaf, akun Anda tidak memiliki izin untuk melakukan tindakan tersebut."
		CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, intent.Aksi, "ditolak", 0, msg)
		return AsistenResponse{Status: "ditolak", Aksi: intent.Aksi, Transkrip: intent.Transkrip, Pesan: msg}
	}

	if intent.Aksi == "tanya_balik" || intent.Aksi == "" {
		q := strings.TrimSpace(intent.Pertanyaan)
		if q == "" {
			q = "Maaf, bisa diperjelas lagi maksudnya?"
		}
		CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, "tanya_balik", "tanya_balik", 0, q)
		return AsistenResponse{Status: "tanya_balik", Aksi: "tanya_balik", Transkrip: intent.Transkrip, Pesan: q}
	}

	aksiDef, exists := GetAction(intent.Aksi)
	if !exists {
		msg := "Maaf, tindakan tersebut tidak tersedia di Asisten. Silakan gunakan aplikasi web Tiara."
		CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, intent.Aksi, "ditolak", 0, msg)
		return AsistenResponse{Status: "ditolak", Aksi: intent.Aksi, Transkrip: intent.Transkrip, Pesan: msg}
	}

	// Cek ulang izin secara ketat sebelum memanggil route
	if !UserHasAccess(aksiDef, uc.Role, uc.Permissions) {
		msg := "Maaf, akun Anda tidak memiliki izin untuk menjalankan aksi ini."
		CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, aksiDef.Nama, "ditolak", 403, msg)
		return AsistenResponse{Status: "ditolak", Aksi: aksiDef.Nama, Transkrip: intent.Transkrip, Pesan: msg}
	}

	if aksiDef.Jenis == "baca" && aksiDef.HandlerBaca != nil {
		resp, statusCode := aksiDef.HandlerBaca(ctx, uc, intent.Params, ref)
		resp.Transkrip = intent.Transkrip
		if resp.Aksi == "" {
			resp.Aksi = aksiDef.Nama
		}
		CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, aksiDef.Nama, resp.Status, statusCode, truncateStr(resp.Pesan, 300))
		return resp
	}

	msg := "Aksi tulis akan diaktifkan pada tahap berikutnya."
	return AsistenResponse{Status: "ditolak", Aksi: aksiDef.Nama, Transkrip: intent.Transkrip, Pesan: msg}
}

func HandleKonfirmasi(ctx context.Context, uc UserContext, pendingID string, aksi string) AsistenResponse {
	return AsistenResponse{
		Status: "ditolak",
		Pesan:  "Konfirmasi belum ditemukan.",
	}
}

func BuildBantuanText(role string, permissions []string) string {
	allowed := FilterActionsForUser(role, permissions)
	var b strings.Builder
	b.WriteString("Asisten Tiara siap membantu sesuai hak akses Anda")
	if role != "" {
		b.WriteString(" (" + role + ")")
	}
	b.WriteString(":\n\nYang bisa ditanyakan / dilakukan:\n")
	for _, a := range allowed {
		b.WriteString("• " + a.Label + "\n")
	}
	b.WriteString("\nPerintah Telegram:\n• /id — lihat ID Telegram Anda\n• /bantuan — lihat daftar bantuan\n• /putus — putus hubungan akun")
	return b.String()
}
