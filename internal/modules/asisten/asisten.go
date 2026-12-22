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

// Stub sementara Tahap 1 — akan diimplementasikan lengkap pada Tahap 2, 3, dan 4.
func HandleAsistenInput(ctx context.Context, uc UserContext, text string, audioBytes []byte, audioMime string) AsistenResponse {
	return AsistenResponse{
		Status: "dibaca",
		Pesan:  "Fondasi Asisten Tiara aktif. Fitur aksi akan tersedia setelah tahap berikutnya.",
	}
}

func HandleKonfirmasi(ctx context.Context, uc UserContext, pendingID string, aksi string) AsistenResponse {
	return AsistenResponse{
		Status: "ditolak",
		Pesan:  "Konfirmasi belum ditemukan.",
	}
}

func BuildBantuanText(role string, permissions []string) string {
	var b strings.Builder
	b.WriteString("Asisten Tiara siap membantu sesuai hak akses akun Anda")
	if role != "" {
		b.WriteString(" (" + role + ")")
	}
	b.WriteString(".\n\nPerintah Telegram:\n• /id — lihat ID Telegram Anda\n• /bantuan — lihat daftar bantuan\n• /putus — putus hubungan akun")
	return b.String()
}
