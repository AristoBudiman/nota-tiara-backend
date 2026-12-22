package asisten

import (
	"backend/internal/database"
	"backend/models"
	"context"
	"encoding/base64"
	"io"
	"log"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
)

type UserContext struct {
	AdminID     uint
	Role        string
	Permissions []string
	Token       string
	Kanal       string
}

type TombolPilihan struct {
	Label string `json:"label"`
	Nilai string `json:"nilai"`
}

type AsistenResponse struct {
	Status     string          `json:"status"`
	Pesan      string          `json:"pesan"`
	Transkrip  string          `json:"transkrip,omitempty"`
	Aksi       string          `json:"aksi,omitempty"`
	PendingID  string          `json:"pending_id,omitempty"`
	Tombol     []TombolPilihan `json:"tombol,omitempty"`
	FileName   string          `json:"file_name,omitempty"`
	FileMime   string          `json:"file_mime,omitempty"`
	FileBase64 string          `json:"file_base64,omitempty"`
	FileData   []byte          `json:"-"`
}

func extractUserContext(c *fiber.Ctx) UserContext {
	adminID, _ := c.Locals("admin_id").(uint)
	role, _ := c.Locals("role").(string)
	perms, _ := c.Locals("permissions").([]string)
	authHeader := c.Get("Authorization")
	token := ""
	if len(authHeader) > 7 {
		token = authHeader[7:]
	}
	return UserContext{
		AdminID:     adminID,
		Role:        role,
		Permissions: perms,
		Token:       token,
		Kanal:       "web",
	}
}

func GetStatusHandler(c *fiber.Ctx) error {
	return c.JSON(fiber.Map{
		"aktif": currentConfig.IsAktif(),
	})
}

func ensureAktif(c *fiber.Ctx) bool {
	if !currentConfig.IsAktif() {
		_ = c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{
			"error": "Asisten sedang dimatikan",
		})
		return false
	}
	return true
}

func ensureRateLimit(c *fiber.Ctx, adminID uint) bool {
	if !rateLimiter.Allow(adminID, time.Now()) {
		_ = c.Status(fiber.StatusTooManyRequests).JSON(fiber.Map{
			"error": "Terlalu banyak permintaan asisten. Maksimal 10 permintaan per menit.",
		})
		return false
	}
	return true
}

func PostPesanHandler(c *fiber.Ctx) error {
	if !ensureAktif(c) {
		return nil
	}
	uc := extractUserContext(c)
	if !ensureRateLimit(c, uc.AdminID) {
		return nil
	}

	var body struct {
		Pesan string `json:"pesan"`
	}
	if err := c.BodyParser(&body); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Format pesan tidak valid"})
	}
	pesan := strings.TrimSpace(body.Pesan)
	if pesan == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Pesan tidak boleh kosong"})
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	resp := HandleAsistenInput(ctx, uc, pesan, nil, "")
	if len(resp.FileData) > 0 {
		resp.FileBase64 = base64.StdEncoding.EncodeToString(resp.FileData)
	}
	return c.JSON(resp)
}

func PostSuaraHandler(c *fiber.Ctx) error {
	if !ensureAktif(c) {
		return nil
	}
	uc := extractUserContext(c)
	if !ensureRateLimit(c, uc.AdminID) {
		return nil
	}

	fileHeader, err := c.FormFile("audio")
	if err != nil {
		fileHeader, err = c.FormFile("file")
		if err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "File suara tidak ditemukan (gunakan field 'audio')"})
		}
	}

	const maxAudioSize = 2 * 1024 * 1024
	if fileHeader.Size > maxAudioSize {
		return c.Status(fiber.StatusRequestEntityTooLarge).JSON(fiber.Map{"error": "Ukuran file suara maksimal 2 MB"})
	}

	f, err := fileHeader.Open()
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Gagal membuka file suara"})
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, maxAudioSize+1))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Gagal membaca file suara"})
	}
	if len(data) == 0 {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "File suara kosong"})
	}
	if len(data) > maxAudioSize {
		return c.Status(fiber.StatusRequestEntityTooLarge).JSON(fiber.Map{"error": "Ukuran file suara maksimal 2 MB"})
	}

	mimeType := fileHeader.Header.Get("Content-Type")
	if mimeType == "" || mimeType == "application/octet-stream" {
		lowerName := strings.ToLower(fileHeader.Filename)
		switch {
		case strings.HasSuffix(lowerName, ".ogg"), strings.HasSuffix(lowerName, ".oga"):
			mimeType = "audio/ogg"
		case strings.HasSuffix(lowerName, ".webm"):
			mimeType = "audio/webm"
		case strings.HasSuffix(lowerName, ".mp4"), strings.HasSuffix(lowerName, ".m4a"):
			mimeType = "audio/mp4"
		case strings.HasSuffix(lowerName, ".wav"):
			mimeType = "audio/wav"
		case strings.HasSuffix(lowerName, ".mp3"):
			mimeType = "audio/mp3"
		default:
			mimeType = "audio/webm"
		}
	}
	// Strip codec parameters e.g. "audio/webm;codecs=opus" -> "audio/webm"
	if idx := strings.Index(mimeType, ";"); idx > 0 {
		mimeType = strings.TrimSpace(mimeType[:idx])
	}
	mimeType = strings.ToLower(strings.TrimSpace(mimeType))

	if !isAllowedAudioMime(mimeType) {
		CatatLogAsisten(uc.AdminID, uc.Kanal, "[audio]", "", "gagal", fiber.StatusUnsupportedMediaType, "format audio tidak didukung: "+mimeType)
		return c.Status(fiber.StatusUnsupportedMediaType).JSON(fiber.Map{
			"status": "format_ditolak",
			"error":  "Format audio tidak didukung (" + mimeType + ").",
			"pesan":  "Format audio tidak didukung (" + mimeType + ").",
		})
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	resp := HandleAsistenInput(ctx, uc, "", data, mimeType)
	if resp.Status == "format_ditolak" {
		return c.Status(fiber.StatusUnsupportedMediaType).JSON(fiber.Map{
			"status": "format_ditolak",
			"error":  resp.Pesan,
			"pesan":  resp.Pesan,
		})
	}
	if len(resp.FileData) > 0 {
		resp.FileBase64 = base64.StdEncoding.EncodeToString(resp.FileData)
	}
	return c.JSON(resp)
}

func isAllowedAudioMime(mime string) bool {
	switch mime {
	case "audio/ogg", "audio/webm", "audio/wav", "audio/x-wav", "audio/mp3", "audio/mpeg", "audio/mp4", "audio/x-m4a", "audio/aac", "audio/flac":
		return true
	}
	return false
}

func PostKonfirmasiHandler(c *fiber.Ctx) error {
	if !ensureAktif(c) {
		return nil
	}
	uc := extractUserContext(c)
	if !ensureRateLimit(c, uc.AdminID) {
		return nil
	}

	pendingID := strings.TrimSpace(c.Params("id"))
	if pendingID == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "ID konfirmasi tidak valid"})
	}

	var body struct {
		Aksi string `json:"aksi"`
	}
	if err := c.BodyParser(&body); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Format konfirmasi tidak valid"})
	}
	aksi := strings.ToLower(strings.TrimSpace(body.Aksi))
	if aksi != "simpan" && aksi != "batal" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Aksi harus 'simpan' atau 'batal'"})
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	resp := HandleKonfirmasi(ctx, uc, pendingID, aksi)
	if resp.Status == "ditolak" && strings.Contains(strings.ToLower(resp.Pesan), "bukan milik") {
		return c.Status(fiber.StatusForbidden).JSON(resp)
	}
	return c.JSON(resp)
}

func PostTelegramKodeHandler(c *fiber.Ctx) error {
	if !ensureAktif(c) {
		return nil
	}
	uc := extractUserContext(c)
	if !ensureRateLimit(c, uc.AdminID) {
		return nil
	}

	rec, err := BuatKodeHubung(database.DB, uc.AdminID, time.Now())
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Gagal membuat kode hubung"})
	}

	return c.JSON(fiber.Map{
		"kode":        rec.Kode,
		"kedaluwarsa": rec.Kedaluwarsa,
		"instruksi":   "Buka bot Telegram Asisten Tiara, lalu kirim: /hubungkan " + rec.Kode + " (berlaku 10 menit).",
	})
}

func PostTelegramWebhookHandler(c *fiber.Ctx) error {
	secret := c.Get("X-Telegram-Bot-Api-Secret-Token")
	if !VerifyWebhookSecret(secret, currentConfig.TelegramWebhookSecret) {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "Secret webhook tidak valid"})
	}
	if !currentConfig.IsAktif() {
		return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"error": "Asisten sedang dimatikan"})
	}

	var update TelegramUpdate
	if err := c.BodyParser(&update); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Payload update tidak valid"})
	}

	go func(u TelegramUpdate) {
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		if telegramClient != nil {
			ProcessTelegramUpdateWith(ctx, database.DB, currentConfig, telegramClient, u)
		}
	}(update)

	return c.SendStatus(fiber.StatusOK)
}

func CatatLogAsisten(adminID uint, kanal, inputTeks, aksi, status string, kodeStatus int, ringkasan string) {
	if database.DB == nil {
		return
	}
	if err := database.DB.Create(&models.AsistenLog{
		Waktu:           time.Now(),
		AdminID:         adminID,
		Kanal:           kanal,
		InputTeks:       inputTeks,
		Aksi:            aksi,
		Status:          status,
		KodeStatusRoute: kodeStatus,
		RingkasanHasil:  ringkasan,
	}).Error; err != nil {
		log.Printf("⚠️ Asisten gagal menyimpan asisten_log (admin_id=%d, kanal=%s, aksi=%s, status=%s): %v",
			adminID, kanal, aksi, status, err)
	}
}
