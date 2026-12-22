package asisten

import (
	"log"
	"os"
	"strings"
)

type Config struct {
	AktifEnv              string
	GeminiAPIKey          string
	GeminiModel           string
	TelegramBotToken      string
	TelegramMode          string
	TelegramWebhookSecret string
	PublicBackendURL      string
	Port                  string
}

var currentConfig Config

func LoadConfigFromEnv() Config {
	port := strings.TrimSpace(os.Getenv("PORT"))
	if port == "" {
		port = "3000"
	}
	cfg := Config{
		AktifEnv:              strings.TrimSpace(os.Getenv("ASISTEN_AKTIF")),
		GeminiAPIKey:          strings.TrimSpace(os.Getenv("GEMINI_API_KEY")),
		GeminiModel:           strings.TrimSpace(os.Getenv("GEMINI_MODEL")),
		TelegramBotToken:      strings.TrimSpace(os.Getenv("TELEGRAM_BOT_TOKEN")),
		TelegramMode:          strings.ToLower(strings.TrimSpace(os.Getenv("TELEGRAM_MODE"))),
		TelegramWebhookSecret: strings.TrimSpace(os.Getenv("TELEGRAM_WEBHOOK_SECRET")),
		PublicBackendURL:      strings.TrimRight(strings.TrimSpace(os.Getenv("PUBLIC_BACKEND_URL")), "/"),
		Port:                  port,
	}
	return cfg
}

// IsAktif mengembalikan true hanya jika ASISTEN_AKTIF=true serta GEMINI_API_KEY dan GEMINI_MODEL terisi.
func (c Config) IsAktif() bool {
	if !strings.EqualFold(c.AktifEnv, "true") {
		return false
	}
	if c.GeminiAPIKey == "" || c.GeminiModel == "" {
		return false
	}
	return true
}

func (c Config) InternalBaseURL() string {
	p := c.Port
	if p == "" {
		p = "3000"
	}
	return "http://127.0.0.1:" + p
}

func Last4(secret string) string {
	if len(secret) <= 4 {
		return "****"
	}
	return "..." + secret[len(secret)-4:]
}

func SetConfigForTest(cfg Config) {
	currentConfig = cfg
}

func GetConfig() Config {
	return currentConfig
}

func LogConfigStatus(cfg Config) {
	if !strings.EqualFold(cfg.AktifEnv, "true") {
		log.Println("ℹ️ Asisten Tiara: NONAKTIF (ASISTEN_AKTIF bukan true)")
		return
	}
	if cfg.GeminiAPIKey == "" || cfg.GeminiModel == "" {
		log.Println("⚠️ Asisten Tiara: NONAKTIF karena GEMINI_API_KEY atau GEMINI_MODEL kosong")
		return
	}
	log.Printf("✅ Asisten Tiara: AKTIF (model=%s, key=%s, telegram_mode=%s)",
		cfg.GeminiModel, Last4(cfg.GeminiAPIKey), cfg.TelegramMode)
}
