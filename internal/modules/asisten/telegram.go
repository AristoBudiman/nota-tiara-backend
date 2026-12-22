package asisten

import (
	"backend/internal/database"
	"backend/models"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const defaultTelegramAPIBase = "https://api.telegram.org"

type TelegramClient struct {
	BotToken   string
	APIBase    string
	HTTPClient *http.Client
}

func NewTelegramClient(botToken string) *TelegramClient {
	return &TelegramClient{
		BotToken:   botToken,
		APIBase:    defaultTelegramAPIBase,
		HTTPClient: &http.Client{Timeout: 35 * time.Second},
	}
}

type TelegramUpdate struct {
	UpdateID      int64                  `json:"update_id"`
	Message       *TelegramMessage       `json:"message,omitempty"`
	CallbackQuery *TelegramCallbackQuery `json:"callback_query,omitempty"`
}

type TelegramMessage struct {
	MessageID int64          `json:"message_id"`
	From      *TelegramUser  `json:"from,omitempty"`
	Chat      *TelegramChat  `json:"chat,omitempty"`
	Text      string         `json:"text,omitempty"`
	Voice     *TelegramVoice `json:"voice,omitempty"`
	Audio     *TelegramAudio `json:"audio,omitempty"`
}

type TelegramCallbackQuery struct {
	ID      string           `json:"id"`
	From    *TelegramUser    `json:"from,omitempty"`
	Message *TelegramMessage `json:"message,omitempty"`
	Data    string           `json:"data"`
}

type TelegramUser struct {
	ID        int64  `json:"id"`
	FirstName string `json:"first_name"`
	Username  string `json:"username"`
}

type TelegramChat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
}

type TelegramVoice struct {
	FileID   string `json:"file_id"`
	MimeType string `json:"mime_type"`
	FileSize int64  `json:"file_size"`
}

type TelegramAudio struct {
	FileID   string `json:"file_id"`
	MimeType string `json:"mime_type"`
	FileSize int64  `json:"file_size"`
}

type InlineKeyboardMarkup struct {
	InlineKeyboard [][]InlineKeyboardButton `json:"inline_keyboard"`
}

type InlineKeyboardButton struct {
	Text         string `json:"text"`
	CallbackData string `json:"callback_data,omitempty"`
}

type telegramAPIResp struct {
	OK          bool            `json:"ok"`
	Description string          `json:"description,omitempty"`
	Result      json.RawMessage `json:"result,omitempty"`
}

// VerifyWebhookSecret membandingkan header secret dengan TELEGRAM_WEBHOOK_SECRET secara constant-time.
func VerifyWebhookSecret(provided, expected string) bool {
	if expected == "" || provided == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) == 1
}

func (tc *TelegramClient) sanitizeErr(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if tc.BotToken != "" {
		msg = strings.ReplaceAll(msg, tc.BotToken, "[REDACTED]")
	}
	return errors.New(msg)
}

func (tc *TelegramClient) apiURL(method string) string {
	return fmt.Sprintf("%s/bot%s/%s", strings.TrimRight(tc.APIBase, "/"), tc.BotToken, method)
}

func (tc *TelegramClient) callJSON(ctx context.Context, method string, payload interface{}) (json.RawMessage, error) {
	if tc.BotToken == "" {
		return nil, errors.New("telegram bot token kosong")
	}
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tc.apiURL(method), body)
	if err != nil {
		return nil, tc.sanitizeErr(err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := tc.HTTPClient.Do(req)
	if err != nil {
		return nil, tc.sanitizeErr(err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return nil, tc.sanitizeErr(err)
	}
	var apiResp telegramAPIResp
	if err := json.Unmarshal(raw, &apiResp); err != nil {
		return nil, fmt.Errorf("telegram %s invalid JSON (HTTP %d)", method, resp.StatusCode)
	}
	if !apiResp.OK {
		return nil, fmt.Errorf("telegram %s gagal: %s", method, apiResp.Description)
	}
	return apiResp.Result, nil
}

func (tc *TelegramClient) GetMe(ctx context.Context) (string, error) {
	raw, err := tc.callJSON(ctx, "getMe", nil)
	if err != nil {
		return "", err
	}
	var u TelegramUser
	if err := json.Unmarshal(raw, &u); err != nil {
		return "", err
	}
	return u.Username, nil
}

func (tc *TelegramClient) SendMessage(ctx context.Context, chatID int64, text string, markup *InlineKeyboardMarkup) error {
	payload := map[string]interface{}{
		"chat_id": chatID,
		"text":    text,
	}
	if markup != nil {
		payload["reply_markup"] = markup
	}
	_, err := tc.callJSON(ctx, "sendMessage", payload)
	return err
}

func (tc *TelegramClient) EditMessageReplyMarkup(ctx context.Context, chatID int64, messageID int64) error {
	payload := map[string]interface{}{
		"chat_id":      chatID,
		"message_id":   messageID,
		"reply_markup": map[string]interface{}{"inline_keyboard": [][]interface{}{}},
	}
	_, err := tc.callJSON(ctx, "editMessageReplyMarkup", payload)
	return err
}

func (tc *TelegramClient) AnswerCallbackQuery(ctx context.Context, callbackID, text string) error {
	payload := map[string]interface{}{
		"callback_query_id": callbackID,
		"text":              text,
	}
	_, err := tc.callJSON(ctx, "answerCallbackQuery", payload)
	return err
}

func (tc *TelegramClient) SendDocument(ctx context.Context, chatID int64, filename string, data []byte, caption string) error {
	if tc.BotToken == "" {
		return errors.New("telegram bot token kosong")
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("chat_id", fmt.Sprintf("%d", chatID))
	if caption != "" {
		_ = mw.WriteField("caption", caption)
	}
	fw, err := mw.CreateFormFile("document", filename)
	if err != nil {
		return err
	}
	if _, err := fw.Write(data); err != nil {
		return err
	}
	if err := mw.Close(); err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tc.apiURL("sendDocument"), &buf)
	if err != nil {
		return tc.sanitizeErr(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())

	resp, err := tc.HTTPClient.Do(req)
	if err != nil {
		return tc.sanitizeErr(err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return tc.sanitizeErr(err)
	}
	var apiResp telegramAPIResp
	if err := json.Unmarshal(raw, &apiResp); err != nil {
		return fmt.Errorf("telegram sendDocument invalid JSON (HTTP %d)", resp.StatusCode)
	}
	if !apiResp.OK {
		return fmt.Errorf("telegram sendDocument gagal: %s", apiResp.Description)
	}
	return nil
}

func (tc *TelegramClient) GetFile(ctx context.Context, fileID string) (string, error) {
	raw, err := tc.callJSON(ctx, "getFile", map[string]interface{}{"file_id": fileID})
	if err != nil {
		return "", err
	}
	var res struct {
		FilePath string `json:"file_path"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", err
	}
	if res.FilePath == "" {
		return "", errors.New("file_path kosong dari Telegram")
	}
	return res.FilePath, nil
}

func (tc *TelegramClient) DownloadFile(ctx context.Context, filePath string) ([]byte, error) {
	if tc.BotToken == "" {
		return nil, errors.New("telegram bot token kosong")
	}
	url := fmt.Sprintf("%s/file/bot%s/%s", strings.TrimRight(tc.APIBase, "/"), tc.BotToken, filePath)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, tc.sanitizeErr(err)
	}
	resp, err := tc.HTTPClient.Do(req)
	if err != nil {
		return nil, tc.sanitizeErr(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("gagal unduh file Telegram (HTTP %d)", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024+1))
}

func (tc *TelegramClient) GetUpdates(ctx context.Context, offset int64, timeoutSec int) ([]TelegramUpdate, error) {
	raw, err := tc.callJSON(ctx, "getUpdates", map[string]interface{}{
		"offset":  offset,
		"timeout": timeoutSec,
	})
	if err != nil {
		return nil, err
	}
	var updates []TelegramUpdate
	if err := json.Unmarshal(raw, &updates); err != nil {
		return nil, err
	}
	return updates, nil
}

func (tc *TelegramClient) SetWebhook(ctx context.Context, webhookURL, secretToken string) error {
	_, err := tc.callJSON(ctx, "setWebhook", map[string]interface{}{
		"url":          webhookURL,
		"secret_token": secretToken,
	})
	return err
}

func (tc *TelegramClient) DeleteWebhook(ctx context.Context) error {
	_, err := tc.callJSON(ctx, "deleteWebhook", map[string]interface{}{})
	return err
}

// MarkUpdateProcessed menyimpan update_id ke asisten_update_telegram.
// Mengembalikan true jika baru pertama kali diproses, false jika duplikat.
func MarkUpdateProcessed(db *gorm.DB, updateID int64) (bool, error) {
	if db == nil {
		db = database.DB
	}
	rec := models.AsistenUpdateTelegram{
		UpdateID:     updateID,
		DiprosesPada: time.Now(),
	}
	res := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&rec)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

// TelegramSender interface agar mudah diuji dengan mock di unit test & Tahap 5.
type TelegramSender interface {
	SendMessage(ctx context.Context, chatID int64, text string, markup *InlineKeyboardMarkup) error
	EditMessageReplyMarkup(ctx context.Context, chatID int64, messageID int64) error
	AnswerCallbackQuery(ctx context.Context, callbackID, text string) error
	SendDocument(ctx context.Context, chatID int64, filename string, data []byte, caption string) error
	GetFile(ctx context.Context, fileID string) (string, error)
	DownloadFile(ctx context.Context, filePath string) ([]byte, error)
}

func ProcessTelegramUpdateWith(ctx context.Context, db *gorm.DB, cfg Config, sender TelegramSender, update TelegramUpdate) {
	if !cfg.IsAktif() {
		return
	}
	if db == nil {
		db = database.DB
	}

	// Deduplikasi update_id
	if update.UpdateID != 0 {
		isNew, err := MarkUpdateProcessed(db, update.UpdateID)
		if err != nil {
			log.Printf("⚠️ Asisten Telegram gagal cek update_id %d: %v", update.UpdateID, err)
			return
		}
		if !isNew {
			return
		}
	}

	if update.CallbackQuery != nil {
		handleTelegramCallback(ctx, db, sender, update.CallbackQuery)
		return
	}

	msg := update.Message
	if msg == nil || msg.Chat == nil || msg.From == nil {
		return
	}
	// Abaikan pesan dari grup/supergroup/channel
	if msg.Chat.Type != "private" {
		return
	}

	chatID := msg.Chat.ID
	userID := msg.From.ID
	text := strings.TrimSpace(msg.Text)

	// Perintah dasar sebelum cek link
	if strings.HasPrefix(text, "/") {
		fields := strings.Fields(text)
		cmd := strings.ToLower(fields[0])
		if idx := strings.Index(cmd, "@"); idx > 0 {
			cmd = cmd[:idx]
		}

		switch cmd {
		case "/start":
			_ = sender.SendMessage(ctx, chatID,
				"Halo! Saya Asisten Tiara.\n\nUntuk mulai memakai asisten, hubungkan akun Telegram Anda dulu:\n1. Buka aplikasi web Tiara (Nota, Inventory, atau Kas).\n2. Klik tombol Asisten di pojok kanan bawah.\n3. Klik 'Hubungkan Telegram' untuk mendapatkan kode 6 huruf.\n4. Kirim pesan: /hubungkan KODE\n\nPerintah lain: /id, /bantuan, /putus", nil)
			return
		case "/id":
			_ = sender.SendMessage(ctx, chatID, fmt.Sprintf("ID Telegram Anda: %d", userID), nil)
			return
		case "/hubungkan":
			if len(fields) < 2 {
				_ = sender.SendMessage(ctx, chatID, "Format salah. Kirim: /hubungkan KODE (kode 6 karakter dari aplikasi web).", nil)
				return
			}
			link, err := PakaiKodeHubung(db, userID, fields[1], time.Now())
			if err != nil {
				_ = sender.SendMessage(ctx, chatID, "Gagal menghubungkan akun: "+err.Error()+". Silakan buat kode baru dari aplikasi web.", nil)
				return
			}
			authInfo, err := GenerateTelegramJWT(db, link.AdminID, time.Now())
			if err != nil {
				_ = sender.SendMessage(ctx, chatID, "Kode valid, tetapi akun tidak dapat dipakai: "+err.Error(), nil)
				return
			}
			_ = sender.SendMessage(ctx, chatID,
				fmt.Sprintf("Akun Telegram berhasil terhubung ke akun %s (%s). Kirim /bantuan untuk melihat hal yang bisa dibantu.",
					authInfo.Admin.Username, authInfo.RoleName), nil)
			return
		case "/putus":
			deleted, err := PutusTelegramLink(db, userID)
			if err != nil {
				_ = sender.SendMessage(ctx, chatID, "Gagal memutus hubungan akun.", nil)
				return
			}
			if !deleted {
				_ = sender.SendMessage(ctx, chatID, "Akun Telegram Anda memang belum terhubung.", nil)
				return
			}
			_ = sender.SendMessage(ctx, chatID, "Hubungan akun Telegram berhasil diputus.", nil)
			return
		case "/bantuan":
			link, err := CariTelegramLink(db, userID)
			if err != nil {
				_ = sender.SendMessage(ctx, chatID, "Akun Telegram Anda belum terhubung. Buka aplikasi web Tiara → tombol Asisten → 'Hubungkan Telegram', lalu kirim /hubungkan KODE.", nil)
				return
			}
			authInfo, err := GenerateTelegramJWT(db, link.AdminID, time.Now())
			if err != nil {
				_ = sender.SendMessage(ctx, chatID, "Akun tidak dapat diakses: "+err.Error(), nil)
				return
			}
			_ = sender.SendMessage(ctx, chatID, BuildBantuanText(authInfo.RoleName, authInfo.Permissions), nil)
			return
		}
	}

	// Cek apakah sudah terhubung
	link, err := CariTelegramLink(db, userID)
	if err != nil {
		_ = sender.SendMessage(ctx, chatID,
			"Akun Telegram Anda belum terhubung ke aplikasi Tiara.\nBuka aplikasi web Tiara → klik tombol Asisten → klik 'Hubungkan Telegram' untuk mendapat kode, lalu kirim:\n/hubungkan KODE", nil)
		return
	}

	// Update terakhir_dipakai
	_ = db.Model(&models.AsistenTelegramLink{}).Where("id = ?", link.ID).Update("terakhir_dipakai", time.Now()).Error

	// Buat JWT segar dari DB (tolak jika terkunci/terhapus)
	authInfo, err := GenerateTelegramJWT(db, link.AdminID, time.Now())
	if err != nil {
		_ = sender.SendMessage(ctx, chatID, "Akses ditolak: "+err.Error(), nil)
		return
	}

	// Rate limit per admin
	if !rateLimiter.Allow(authInfo.Admin.ID, time.Now()) {
		_ = sender.SendMessage(ctx, chatID, "Terlalu banyak permintaan. Tunggu sebentar ya (maksimal 10 permintaan per menit).", nil)
		return
	}

	// Tangani voice note / audio
	if msg.Voice != nil || msg.Audio != nil {
		var fileID, mimeType string
		var fileSize int64
		if msg.Voice != nil {
			fileID = msg.Voice.FileID
			mimeType = msg.Voice.MimeType
			fileSize = msg.Voice.FileSize
		} else {
			fileID = msg.Audio.FileID
			mimeType = msg.Audio.MimeType
			fileSize = msg.Audio.FileSize
		}
		if fileSize > 2*1024*1024 {
			_ = sender.SendMessage(ctx, chatID, "Rekaman suara terlalu besar (maksimal 2 MB).", nil)
			return
		}
		filePath, err := sender.GetFile(ctx, fileID)
		if err != nil {
			_ = sender.SendMessage(ctx, chatID, "Gagal mengambil rekaman suara dari Telegram.", nil)
			return
		}
		audioBytes, err := sender.DownloadFile(ctx, filePath)
		if err != nil || len(audioBytes) > 2*1024*1024 {
			_ = sender.SendMessage(ctx, chatID, "Gagal mengunduh rekaman suara (atau ukuran melebihi 2 MB).", nil)
			return
		}
		if mimeType == "" {
			mimeType = "audio/ogg"
		}
		resp := HandleAsistenInput(ctx, UserContext{
			AdminID:     authInfo.Admin.ID,
			Role:        authInfo.RoleName,
			Permissions: authInfo.Permissions,
			Token:       authInfo.Token,
			Kanal:       "telegram",
		}, "", audioBytes, mimeType)
		sendAsistenResponseToTelegram(ctx, sender, chatID, resp)
		return
	}

	if text == "" {
		_ = sender.SendMessage(ctx, chatID, "Silakan kirim pesan teks atau rekaman suara.", nil)
		return
	}

	resp := HandleAsistenInput(ctx, UserContext{
		AdminID:     authInfo.Admin.ID,
		Role:        authInfo.RoleName,
		Permissions: authInfo.Permissions,
		Token:       authInfo.Token,
		Kanal:       "telegram",
	}, text, nil, "")
	sendAsistenResponseToTelegram(ctx, sender, chatID, resp)
}

func handleTelegramCallback(ctx context.Context, db *gorm.DB, sender TelegramSender, cb *TelegramCallbackQuery) {
	if cb.From == nil || cb.Message == nil || cb.Message.Chat == nil {
		return
	}
	if cb.Message.Chat.Type != "private" {
		return
	}

	chatID := cb.Message.Chat.ID
	msgID := cb.Message.MessageID
	userID := cb.From.ID

	// Hapus tombol dari pesan setelah ditekan (D7)
	_ = sender.EditMessageReplyMarkup(ctx, chatID, msgID)
	_ = sender.AnswerCallbackQuery(ctx, cb.ID, "Memproses...")

	link, err := CariTelegramLink(db, userID)
	if err != nil {
		_ = sender.SendMessage(ctx, chatID, "Akun Telegram Anda belum terhubung.", nil)
		return
	}
	authInfo, err := GenerateTelegramJWT(db, link.AdminID, time.Now())
	if err != nil {
		_ = sender.SendMessage(ctx, chatID, "Akses ditolak: "+err.Error(), nil)
		return
	}

	uc := UserContext{
		AdminID:     authInfo.Admin.ID,
		Role:        authInfo.RoleName,
		Permissions: authInfo.Permissions,
		Token:       authInfo.Token,
		Kanal:       "telegram",
	}

	data := strings.TrimSpace(cb.Data)
	// Format callback:
	// "simpan:<pending_id>" | "batal:<pending_id>" | "pilih:<teks>"
	if strings.HasPrefix(data, "simpan:") {
		pendingID := strings.TrimPrefix(data, "simpan:")
		resp := HandleKonfirmasi(ctx, uc, pendingID, "simpan")
		sendAsistenResponseToTelegram(ctx, sender, chatID, resp)
		return
	}
	if strings.HasPrefix(data, "batal:") {
		pendingID := strings.TrimPrefix(data, "batal:")
		resp := HandleKonfirmasi(ctx, uc, pendingID, "batal")
		sendAsistenResponseToTelegram(ctx, sender, chatID, resp)
		return
	}
	if strings.HasPrefix(data, "pilih:") {
		pilihan := strings.TrimPrefix(data, "pilih:")
		resp := HandleAsistenInput(ctx, uc, pilihan, nil, "")
		sendAsistenResponseToTelegram(ctx, sender, chatID, resp)
		return
	}
}

func sendAsistenResponseToTelegram(ctx context.Context, sender TelegramSender, chatID int64, resp AsistenResponse) {
	if resp.FileData != nil && len(resp.FileData) > 0 {
		filename := resp.FileName
		if filename == "" {
			filename = "export.xlsx"
		}
		if err := sender.SendDocument(ctx, chatID, filename, resp.FileData, resp.Pesan); err != nil {
			_ = sender.SendMessage(ctx, chatID, "Gagal mengirim file dokumen: "+err.Error(), nil)
		}
		return
	}

	var markup *InlineKeyboardMarkup
	if resp.PendingID != "" && resp.Status == "dipratinjau" {
		markup = &InlineKeyboardMarkup{
			InlineKeyboard: [][]InlineKeyboardButton{
				{
					{Text: "✅ Simpan", CallbackData: "simpan:" + resp.PendingID},
					{Text: "❌ Batal", CallbackData: "batal:" + resp.PendingID},
				},
			},
		}
	} else if len(resp.Tombol) > 0 {
		rows := make([][]InlineKeyboardButton, 0, len(resp.Tombol))
		for _, btn := range resp.Tombol {
			cbData := truncateUTF8Bytes("pilih:"+btn.Nilai, 64)
			rows = append(rows, []InlineKeyboardButton{
				{Text: btn.Label, CallbackData: cbData},
			})
		}
		markup = &InlineKeyboardMarkup{InlineKeyboard: rows}
	}

	chunks := SplitTelegramMessage(resp.Pesan, 3800)
	for i, chunk := range chunks {
		var chunkMarkup *InlineKeyboardMarkup
		if i == len(chunks)-1 {
			chunkMarkup = markup
		}
		_ = sender.SendMessage(ctx, chatID, chunk, chunkMarkup)
	}
}
