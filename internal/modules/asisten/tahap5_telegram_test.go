package asisten

import (
	"backend/internal/database"
	"backend/models"
	"context"
	"fmt"
	"math"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

type recordingTelegramSender struct {
	mu           sync.Mutex
	messages     []recordedTGMsg
	docs         []recordedTGDoc
	editedMarkup int
	answeredCB   int
	voiceBytes   []byte
}

type recordedTGMsg struct {
	ChatID int64
	Text   string
	Markup *InlineKeyboardMarkup
}

type recordedTGDoc struct {
	ChatID   int64
	Filename string
	Size     int
	Caption  string
}

func (r *recordingTelegramSender) SendMessage(_ context.Context, chatID int64, text string, markup *InlineKeyboardMarkup) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.messages = append(r.messages, recordedTGMsg{ChatID: chatID, Text: text, Markup: markup})
	return nil
}

func (r *recordingTelegramSender) EditMessageReplyMarkup(_ context.Context, _ int64, _ int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.editedMarkup++
	return nil
}

func (r *recordingTelegramSender) AnswerCallbackQuery(_ context.Context, _, _ string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.answeredCB++
	return nil
}

func (r *recordingTelegramSender) SendDocument(_ context.Context, chatID int64, filename string, data []byte, caption string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.docs = append(r.docs, recordedTGDoc{ChatID: chatID, Filename: filename, Size: len(data), Caption: caption})
	return nil
}

func (r *recordingTelegramSender) GetFile(_ context.Context, fileID string) (string, error) {
	return "voice/" + fileID + ".oga", nil
}

func (r *recordingTelegramSender) DownloadFile(_ context.Context, _ string) ([]byte, error) {
	return r.voiceBytes, nil
}

func (r *recordingTelegramSender) lastMsg() recordedTGMsg {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.messages) == 0 {
		return recordedTGMsg{}
	}
	return r.messages[len(r.messages)-1]
}

func (r *recordingTelegramSender) msgCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.messages)
}

func TestTahap5TelegramIntegration(t *testing.T) {
	if os.Getenv("RUN_ASISTEN_INTEGRATION") != "1" {
		t.Skip("set RUN_ASISTEN_INTEGRATION=1 untuk menjalankan uji integrasi Tahap 5")
	}

	if database.DB == nil {
		database.ConnectDB()
	}
	cfg := LoadConfigFromEnv()
	if cfg.Port == "" {
		cfg.Port = "3000"
	}
	// Pastikan cfg aktif untuk uji update processor
	if !cfg.IsAktif() {
		cfg.AktifEnv = "true"
		cfg.GeminiAPIKey = "dummy-uji"
		cfg.GeminiModel = "dummy-model"
	}
	currentConfig = cfg
	rateLimiter.Reset()

	ctx := context.Background()
	const tgUserID int64 = 777001234
	const tgChatID int64 = 777001234

	// Bersihkan link/update uji sebelumnya jika ada
	database.DB.Where("telegram_user_id = ?", tgUserID).Delete(&models.AsistenTelegramLink{})
	database.DB.Where("update_id >= ? AND update_id <= ?", 900100, 900199).Delete(&models.AsistenUpdateTelegram{})

	sender := &recordingTelegramSender{
		voiceBytes: []byte("OggS\x00\x02dummy-ogg-opus-voice-note"),
	}

	var report []string
	rec := func(title, detail string) {
		report = append(report, fmt.Sprintf("## %s\n%s\n", title, detail))
		t.Logf("[%s] %s", title, detail)
	}

	// 1. Akun belum terhubung mengirim teks -> dijawab cara menghubungkan
	ProcessTelegramUpdateWith(ctx, database.DB, cfg, sender, TelegramUpdate{
		UpdateID: 900101,
		Message: &TelegramMessage{
			MessageID: 1,
			From:      &TelegramUser{ID: tgUserID, FirstName: "Uji"},
			Chat:      &TelegramChat{ID: tgChatID, Type: "private"},
			Text:      "Berapa saldo kas?",
		},
	})
	m1 := sender.lastMsg()
	if !strings.Contains(strings.ToLower(m1.Text), "belum terhubung") {
		t.Fatalf("S1 akun belum terhubung harus menolak: %s", m1.Text)
	}
	rec("1. Akun Belum Terhubung", fmt.Sprintf("- Pesan teks biasa dari user belum terhubung → dibalas instruksi hubungkan akun (`%s`) (LULUS).", truncateStr(m1.Text, 120)))

	// 2. /hubungkan dengan kode salah & kode kedaluwarsa -> ditolak
	ProcessTelegramUpdateWith(ctx, database.DB, cfg, sender, TelegramUpdate{
		UpdateID: 900102,
		Message: &TelegramMessage{
			MessageID: 2,
			From:      &TelegramUser{ID: tgUserID},
			Chat:      &TelegramChat{ID: tgChatID, Type: "private"},
			Text:      "/hubungkan SALAH9",
		},
	})
	m2a := sender.lastMsg()
	if !strings.Contains(strings.ToLower(m2a.Text), "gagal") {
		t.Fatalf("S2a kode salah harus gagal: %s", m2a.Text)
	}

	expCode, err := BuatKodeHubung(database.DB, 1, time.Now().Add(-20*time.Minute))
	if err != nil {
		t.Fatalf("gagal buat kode kedaluwarsa: %v", err)
	}
	ProcessTelegramUpdateWith(ctx, database.DB, cfg, sender, TelegramUpdate{
		UpdateID: 900103,
		Message: &TelegramMessage{
			MessageID: 3,
			From:      &TelegramUser{ID: tgUserID},
			Chat:      &TelegramChat{ID: tgChatID, Type: "private"},
			Text:      "/hubungkan " + expCode.Kode,
		},
	})
	m2b := sender.lastMsg()
	if !strings.Contains(strings.ToLower(m2b.Text), "kedaluwarsa") {
		t.Fatalf("S2b kode kedaluwarsa harus ditolak: %s", m2b.Text)
	}

	// 3. /hubungkan dengan kode benar -> sukses
	validCode, err := BuatKodeHubung(database.DB, 1, time.Now())
	if err != nil {
		t.Fatalf("gagal buat kode valid: %v", err)
	}
	ProcessTelegramUpdateWith(ctx, database.DB, cfg, sender, TelegramUpdate{
		UpdateID: 900104,
		Message: &TelegramMessage{
			MessageID: 4,
			From:      &TelegramUser{ID: tgUserID},
			Chat:      &TelegramChat{ID: tgChatID, Type: "private"},
			Text:      "/hubungkan " + validCode.Kode,
		},
	})
	m3 := sender.lastMsg()
	if !strings.Contains(strings.ToLower(m3.Text), "berhasil terhubung") {
		t.Fatalf("S3 kode valid harus berhasil terhubung: %s", m3.Text)
	}
	rec("2. Perintah /hubungkan (Salah, Kedaluwarsa, Benar)", fmt.Sprintf(
		"- Kode salah (`SALAH9`): `%s`\n- Kode kedaluwarsa: `%s`\n- Kode benar (`%s`): `%s` (LULUS).",
		m2a.Text, m2b.Text, validCode.Kode, m3.Text))

	// 4. Pesan teks baca -> dijawab langsung
	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, userText string, audioBytes []byte, audioMime string) (*GeminiIntentResult, error) {
		if len(audioBytes) > 0 {
			return &GeminiIntentResult{
				Aksi:      "baca_kas",
				Params:    map[string]interface{}{},
				Transkrip: "Berapa saldo kas sekarang?",
			}, nil
		}
		if strings.Contains(strings.ToLower(userText), "export") {
			return &GeminiIntentResult{
				Aksi:   "export_catatan_besar",
				Params: map[string]interface{}{"tanggal": "2026-08-04"},
			}, nil
		}
		if strings.Contains(strings.ToLower(userText), "catat kas") {
			return &GeminiIntentResult{
				Aksi: "tulis_catat_kas",
				Params: map[string]interface{}{
					"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 20000,
					"tanggal": "2026-08-15", "keterangan": "Beli tisu via Telegram",
				},
			}, nil
		}
		return &GeminiIntentResult{Aksi: "baca_kas", Params: map[string]interface{}{}}, nil
	}))
	defer SetIntentParserForTest(nil)

	ProcessTelegramUpdateWith(ctx, database.DB, cfg, sender, TelegramUpdate{
		UpdateID: 900105,
		Message: &TelegramMessage{
			MessageID: 5,
			From:      &TelegramUser{ID: tgUserID},
			Chat:      &TelegramChat{ID: tgChatID, Type: "private"},
			Text:      "Berapa saldo kas sekarang?",
		},
	})
	m4 := sender.lastMsg()
	if !strings.Contains(m4.Text, "Saldo Kas Saat Ini: Rp") {
		t.Fatalf("S4 pesan baca gagal: %s", m4.Text)
	}
	rec("3. Pesan Teks Baca", fmt.Sprintf("- Input: `Berapa saldo kas sekarang?` → balasan memuat `%s` (LULUS).", strings.Split(m4.Text, "\n")[0]))

	// 5. Export Excel via Telegram -> terkirim sebagai SendDocument
	ProcessTelegramUpdateWith(ctx, database.DB, cfg, sender, TelegramUpdate{
		UpdateID: 900106,
		Message: &TelegramMessage{
			MessageID: 6,
			From:      &TelegramUser{ID: tgUserID},
			Chat:      &TelegramChat{ID: tgChatID, Type: "private"},
			Text:      "Export excel catatan besar 4 Agustus 2026",
		},
	})
	if len(sender.docs) != 1 || sender.docs[0].Size == 0 || !strings.HasSuffix(sender.docs[0].Filename, ".xlsx") {
		t.Fatalf("S5 export Excel via Telegram harus kirim dokumen xlsx: %+v", sender.docs)
	}
	rec("4. Export Excel via Telegram (sendDocument)", fmt.Sprintf("- Dokumen `%s` terkirim via `sendDocument` (%d bytes) (LULUS).", sender.docs[0].Filename, sender.docs[0].Size))

	// 6. Pesan teks tulis -> pratinjau dengan inline keyboard -> callback tombol Simpan
	saldoSebelum := getMasterKasSaldo(t)
	ProcessTelegramUpdateWith(ctx, database.DB, cfg, sender, TelegramUpdate{
		UpdateID: 900107,
		Message: &TelegramMessage{
			MessageID: 7,
			From:      &TelegramUser{ID: tgUserID},
			Chat:      &TelegramChat{ID: tgChatID, Type: "private"},
			Text:      "Catat kas keluar rumah tangga 20000 tanggal 2026-08-15 beli tisu",
		},
	})
	m6Prev := sender.lastMsg()
	if m6Prev.Markup == nil || len(m6Prev.Markup.InlineKeyboard) == 0 || len(m6Prev.Markup.InlineKeyboard[0]) < 2 {
		t.Fatalf("S6 pratinjau harus punya inline keyboard Simpan/Batal: %+v", m6Prev)
	}
	simpanCB := m6Prev.Markup.InlineKeyboard[0][0].CallbackData
	if !strings.HasPrefix(simpanCB, "simpan:") {
		t.Fatalf("S6 callback tombol pertama harus simpan:<id>, dapat: %s", simpanCB)
	}

	// Klik tombol Simpan
	ProcessTelegramUpdateWith(ctx, database.DB, cfg, sender, TelegramUpdate{
		UpdateID: 900108,
		CallbackQuery: &TelegramCallbackQuery{
			ID:   "cb-uji-1",
			From: &TelegramUser{ID: tgUserID},
			Message: &TelegramMessage{
				MessageID: 70,
				Chat:      &TelegramChat{ID: tgChatID, Type: "private"},
			},
			Data: simpanCB,
		},
	})
	m6Save := sender.lastMsg()
	saldoSesudah := getMasterKasSaldo(t)
	if !strings.Contains(m6Save.Text, "berhasil dicatat") || math.Abs((saldoSebelum-saldoSesudah)-20000) > 0.01 {
		t.Fatalf("S6 simpan via callback gagal: msg=%s before=%v after=%v", m6Save.Text, saldoSebelum, saldoSesudah)
	}
	if sender.editedMarkup == 0 || sender.answeredCB == 0 {
		t.Fatalf("S6 tombol harus dihapus (EditMessageReplyMarkup) & callback dijawab")
	}
	rec("5. Pesan Teks Tulis & Callback Tombol Simpan", fmt.Sprintf(
		"- Pratinjau muncul dengan inline keyboard (`%s` & `batal:...`).\n- Setelah callback tombol Simpan: tombol dihapus (`editMessageReplyMarkup=%d`), callback dijawab, kas tersimpan, saldo `%s → %s` (LULUS).",
		simpanCB, sender.editedMarkup, FormatRupiah(saldoSebelum), FormatRupiah(saldoSesudah)))

	// 7. update_id ganda (duplikat) -> diabaikan
	countBeforeDup := sender.msgCount()
	ProcessTelegramUpdateWith(ctx, database.DB, cfg, sender, TelegramUpdate{
		UpdateID: 900105, // sama dengan S4!
		Message: &TelegramMessage{
			MessageID: 5,
			From:      &TelegramUser{ID: tgUserID},
			Chat:      &TelegramChat{ID: tgChatID, Type: "private"},
			Text:      "Berapa saldo kas sekarang?",
		},
	})
	if sender.msgCount() != countBeforeDup {
		t.Fatalf("S7 update_id ganda tidak boleh diproses dua kali!")
	}
	rec("6. Deduplikasi update_id Ganda", "- Mengirim ulang `update_id=900105` → diabaikan (`asisten_update_telegram`), jumlah balasan tidak bertambah (LULUS).")

	// 8. Pesan dari grup -> diabaikan
	countBeforeGroup := sender.msgCount()
	ProcessTelegramUpdateWith(ctx, database.DB, cfg, sender, TelegramUpdate{
		UpdateID: 900109,
		Message: &TelegramMessage{
			MessageID: 9,
			From:      &TelegramUser{ID: tgUserID},
			Chat:      &TelegramChat{ID: -100999888, Type: "supergroup"},
			Text:      "Berapa saldo kas sekarang?",
		},
	})
	if sender.msgCount() != countBeforeGroup {
		t.Fatalf("S8 pesan dari grup harus diabaikan!")
	}
	rec("7. Pengabaian Pesan dari Grup", "- Pesan dengan `chat.type = supergroup` → diabaikan tanpa balasan (LULUS).")

	// 9. Voice note OGG Opus -> diproses & transkrip dicatat di asisten_log (tanpa file suara)
	ProcessTelegramUpdateWith(ctx, database.DB, cfg, sender, TelegramUpdate{
		UpdateID: 900110,
		Message: &TelegramMessage{
			MessageID: 10,
			From:      &TelegramUser{ID: tgUserID},
			Chat:      &TelegramChat{ID: tgChatID, Type: "private"},
			Voice:     &TelegramVoice{FileID: "voice_uji_1", MimeType: "audio/ogg", FileSize: 1024},
		},
	})
	m9 := sender.lastMsg()
	if !strings.Contains(m9.Text, "Saldo Kas Saat Ini") {
		t.Fatalf("S9 voice note gagal diproses: %s", m9.Text)
	}
	var lastLog models.AsistenLog
	database.DB.Order("id desc").First(&lastLog)
	if lastLog.Kanal != "telegram" || lastLog.InputTeks != "Berapa saldo kas sekarang?" {
		t.Fatalf("S9 transkrip voice note harus tercatat di asisten_log: %+v", lastLog)
	}
	rec("8. Voice Note (OGG Opus) & Log Transkrip", fmt.Sprintf(
		"- Voice note `audio/ogg` diunduh via `getFile`+`downloadFile`, diteruskan ke otak asisten, balasan: `%s`.\n- `asisten_log` mencatat transkrip (`%s`) tanpa menyimpan file suara (LULUS).",
		strings.Split(m9.Text, "\n")[0], lastLog.InputTeks))

	// 10. /putus -> memutus hubungan akun
	ProcessTelegramUpdateWith(ctx, database.DB, cfg, sender, TelegramUpdate{
		UpdateID: 900111,
		Message: &TelegramMessage{
			MessageID: 11,
			From:      &TelegramUser{ID: tgUserID},
			Chat:      &TelegramChat{ID: tgChatID, Type: "private"},
			Text:      "/putus",
		},
	})
	m10 := sender.lastMsg()
	if !strings.Contains(strings.ToLower(m10.Text), "diputus") {
		t.Fatalf("S10 /putus gagal: %s", m10.Text)
	}
	rec("9. Perintah /putus", fmt.Sprintf("- `/putus` → `%s` (LULUS).", m10.Text))

	if outPath := os.Getenv("OUT_REPORT"); outPath != "" {
		header := fmt.Sprintf("# Uji Telegram Bot & Pemroses Update (Tahap 5)\n\nTanggal uji: %s\n\n> Bot uji (`@tiara_asisten_bot`) aktif dalam mode `TELEGRAM_MODE=polling` dari `.env` lokal. Seluruh skenario di bawah memanggil langsung fungsi `ProcessTelegramUpdateWith` dengan update tiruan (tanpa memakai akun Telegram Aristo).\n\n", time.Now().Format("2006-01-02 15:04:05"))
		footer := "\n---\n**Ringkasan**: Seluruh 9 kelompok skenario Telegram (akun belum terhubung, `/hubungkan` salah/kedaluwarsa/benar, teks baca, export Excel `sendDocument`, teks tulis + callback tombol Simpan, deduplikasi `update_id`, pengabaian grup, voice note OGG + log transkrip, `/putus`) **LULUS 100%**.\n"
		_ = os.WriteFile(outPath, []byte(header+strings.Join(report, "\n")+footer), 0644)
	}
}
