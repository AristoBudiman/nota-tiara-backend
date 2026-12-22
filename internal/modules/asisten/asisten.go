package asisten

import (
	"backend/internal/database"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strconv"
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
					uCtx, uCancel := context.WithTimeout(context.Background(), 120*time.Second)
					defer uCancel()
					ProcessTelegramUpdateWith(uCtx, database.DB, currentConfig, telegramClient, upd)
				}(u)
			}
		}
	}()
}

// HandleAsistenInput adalah otak utama asisten yang dipakai bersama oleh kanal web dan Telegram.
func HandleAsistenInput(ctx context.Context, uc UserContext, text string, audioBytes []byte, audioMime string) AsistenResponse {
	ctx = WithGeminiBudget(ctx, MaxGeminiCallsPerQuestion)
	now := time.Now()
	trimmed := strings.TrimSpace(text)

	// Tangani tombol pilihan baca berbasis ID (Perbaikan #8) tanpa round-trip Gemini
	if len(audioBytes) == 0 && strings.HasPrefix(trimmed, "baca:") {
		if resp, handled := handleDirectReadCallback(ctx, uc, trimmed); handled {
			return resp
		}
	}

	// Perbaikan 7: Obrolan ramah (sapaan, terima kasih, "kamu bisa apa", "aku bisa tanya apa")
	// dijawab langsung tanpa menghabiskan Gemini dan tanpa mengganggu sesi/draf/pratinjau aktif.
	if len(audioBytes) == 0 {
		if resp, handled := TryHandleObrolanDeterministik(uc, trimmed); handled {
			return resp
		}
	}

	// Perbaikan 5 & 6: Cek sesi harian aktif (60 menit), draf massal (15 menit), dan pratinjau massal (15 menit)
	activeSesiRec, activeSesi := GetActiveSesi(database.DB, uc.AdminID, uc.Kanal, now)
	sesiPrefixMsg := ""
	if len(audioBytes) == 0 {
		resp, handled, trailing, newRec, newSesi := handleSesiControlCommand(ctx, uc, trimmed, activeSesiRec, activeSesi, now)
		if handled {
			return resp
		}
		if trailing != "" && newSesi != nil {
			// Pembuka sesi / ganti tanggal disertai catatan langsung -> teruskan trailing ke sesi aktif!
			sesiPrefixMsg = resp.Pesan + "\n"
			activeSesiRec = newRec
			activeSesi = newSesi
			trimmed = trailing
			text = trailing
		}
	}

	_, activeBatchDraft := GetActiveBatchDraft(database.DB, uc.AdminID, uc.Kanal, now)
	if activeBatchDraft != nil && len(audioBytes) == 0 {
		ref := FetchReferenceData(ctx, uc)
		if resp, handled := TryHandleBatchDraftReply(ctx, uc, activeBatchDraft, trimmed, ref); handled {
			return resp
		}
	}

	_, activeBatchPreview := GetActiveBatchPreview(database.DB, uc.AdminID, uc.Kanal, now)
	if activeBatchPreview != nil && len(audioBytes) == 0 {
		ref := FetchReferenceData(ctx, uc)
		if resp, handled := TryHandleBatchPreviewCorrection(ctx, uc, activeBatchPreview, trimmed, ref); handled {
			return resp
		}
	}

	// Cek apakah pengguna sedang memiliki draf aktif (status="draf", 15 menit)
	_, activeDraft := GetActiveDraft(database.DB, uc.AdminID, uc.Kanal, now)
	if activeDraft != nil && len(audioBytes) == 0 {
		if IsCancelPhrase(trimmed) {
			CancelActiveDrafts(database.DB, uc.AdminID, uc.Kanal)
			msg := "Draf dibatalkan. Tidak ada data yang disimpan."
			CatatLogAsisten(uc.AdminID, uc.Kanal, trimmed, activeDraft.Aksi, "dibatalkan", 0, msg)
			return AsistenResponse{Status: "dibatalkan", Aksi: activeDraft.Aksi, Pesan: msg}
		}
		if strings.Contains(strings.ToLower(trimmed), "tanggal lain") {
			return AsistenResponse{
				Status: "draf",
				Aksi:   activeDraft.Aksi,
				Pesan:  "Silakan ketik tanggal yang diinginkan (format YYYY-MM-DD, misalnya 2026-08-10).",
			}
		}
		ref := FetchReferenceData(ctx, uc)
		if mergedParams, ok := TryQuickMergeDraft(activeDraft, trimmed, ref); ok {
			// Khusus tombol "semua_nota:true" pada draf pelunasan banyak nota -> ekspansi via FinalizeBatchItems
			if activeDraft.Aksi == "tulis_ubah_nota" && strings.EqualFold(trimmed, "semua_nota:true") {
				CancelActiveDrafts(database.DB, uc.AdminID, uc.Kanal)
				mergedParams["semua_nota"] = true
				delete(mergedParams, "nota_id")
				return FinalizeBatchItems(ctx, uc, []BatchActionItem{{Aksi: "tulis_ubah_nota", Params: mergedParams, RawText: trimmed}}, "", "", ref, trimmed, "")
			}
			if aksiDef, exists := GetAction(activeDraft.Aksi); exists && aksiDef.Jenis == "tulis" && aksiDef.PrepareTulis != nil {
				if !UserHasAccess(aksiDef, uc.Role, uc.Permissions) {
					CancelActiveDrafts(database.DB, uc.AdminID, uc.Kanal)
					return AsistenResponse{Status: "ditolak", Aksi: aksiDef.Nama, Pesan: "Maaf, akun Anda tidak memiliki izin untuk aksi ini."}
				}
				return executeWritePrepare(ctx, uc, aksiDef, mergedParams, ref, trimmed, "")
			}
		}
		// Khusus tombol "semua_nota:true" atau jawaban "semua" saat draf menunggu nota_id pelunasan
		if activeDraft.Aksi == "tulis_ubah_nota" && draftAwaitsField(activeDraft, "nota_id") &&
			(strings.EqualFold(trimmed, "semua_nota:true") || strings.EqualFold(trimmed, "semua") || strings.EqualFold(trimmed, "semuanya")) {
			CancelActiveDrafts(database.DB, uc.AdminID, uc.Kanal)
			p := cloneParams(activeDraft.Params)
			p["semua_nota"] = true
			delete(p, "nota_id")
			return FinalizeBatchItems(ctx, uc, []BatchActionItem{{Aksi: "tulis_ubah_nota", Params: p, RawText: trimmed}}, "", "", ref, trimmed, "")
		}
	}

	// Perbaikan #3: jika tidak ada draf aktif, cek apakah ada pratinjau aktif yang belum dipakai (untuk koreksi atau batal)
	var activePreview *PendingWritePayload
	if activeDraft == nil && activeBatchPreview == nil {
		_, activePreview = GetActivePreview(database.DB, uc.AdminID, uc.Kanal, now)
		if activePreview != nil && len(audioBytes) == 0 && IsCancelPhrase(trimmed) {
			CancelActivePreviews(database.DB, uc.AdminID, uc.Kanal)
			msg := "Pratinjau dibatalkan. Tidak ada data yang disimpan."
			CatatLogAsisten(uc.AdminID, uc.Kanal, trimmed, activePreview.Aksi, "dibatalkan", 0, msg)
			return AsistenResponse{Status: "dibatalkan", Aksi: activePreview.Aksi, Pesan: msg}
		}
	}

	parser := getIntentParser()
	if parser == nil {
		return AsistenResponse{Status: "gagal", Pesan: "Asisten sedang sibuk, coba lagi sebentar atau input lewat aplikasi."}
	}

	allowed := FilterActionsForUser(uc.Role, uc.Permissions)
	ref := FetchReferenceData(ctx, uc)
	_, readHistory := GetActiveReadHistory(database.DB, uc.AdminID, uc.Kanal, now)

	contextStr := ""
	if activeSesi != nil {
		contextStr = fmt.Sprintf("SESI HARIAN AKTIF (sedang mengumpulkan banyak catatan; JANGAN menutup sesi untuk pertanyaan baca; masukkan setiap catatan tulis ke daftar_aksi): tanggal_sesi=%s, kategori_aktif=%s, jumlah_catatan_sejauh_ini=%d",
			activeSesi.Tanggal, activeSesi.ActiveKategori, len(activeSesi.Items))
	} else if activeBatchDraft != nil {
		b, _ := json.Marshal(activeBatchDraft.Issues)
		contextStr = fmt.Sprintf("DRAF MASSAL AKTIF (menunggu kelengkapan): %s", string(b))
	} else if activeBatchPreview != nil {
		var nums []string
		for _, st := range activeBatchPreview.Steps {
			nums = append(nums, fmt.Sprintf("%d. %s", st.Nomor, st.Ringkasan))
		}
		contextStr = fmt.Sprintf("PRATINJAU MASSAL AKTIF (belum disimpan, tanggal_sesi=%s, kategori_aktif=%s):\n%s",
			activeBatchPreview.SesiTanggal, activeBatchPreview.ActiveKategori, strings.Join(nums, "\n"))
	} else if activeDraft != nil {
		b, _ := json.Marshal(activeDraft)
		contextStr = fmt.Sprintf("DRAF AKTIF: %s", string(b))
	} else if activePreview != nil && activePreview.OriginalParams != nil {
		b, _ := json.Marshal(map[string]interface{}{
			"aksi":   activePreview.Aksi,
			"params": activePreview.OriginalParams,
		})
		contextStr = fmt.Sprintf("PRATINJAU AKTIF (belum disimpan): %s", string(b))
	}
	readHistStr := FormatReadHistoryForPrompt(readHistory)
	systemPrompt := BuildSystemPromptWithHistory(allowed, ref, contextStr, readHistStr, uc)

	_ = ConsumeGeminiBudget(ctx)
	intent, err := parser.ParseIntent(ctx, systemPrompt, text, audioBytes, audioMime)
	if err != nil {
		if errors.Is(err, ErrFormatAudioDitolak) {
			msg := "Format rekaman suara tidak didukung oleh server."
			CatatLogAsisten(uc.AdminID, uc.Kanal, "[audio]", "", "gagal", 415, err.Error())
			return AsistenResponse{Status: "format_ditolak", Pesan: msg}
		}
		if errors.Is(err, ErrGeminiKuotaHabis) {
			msg := "Asisten sedang sibuk karena kuota atau batas permintaan per menit tercapai. Silakan tunggu sekitar 1 menit lalu coba lagi, atau cek/input lewat aplikasi."
			CatatLogAsisten(uc.AdminID, uc.Kanal, text, "", "gagal", 429, err.Error())
			return AsistenResponse{Status: "gagal", Pesan: msg}
		}
		CatatLogAsisten(uc.AdminID, uc.Kanal, text, "", "gagal", 0, err.Error())
		return AsistenResponse{Status: "gagal", Pesan: "Asisten sedang sibuk, coba lagi sebentar atau input lewat aplikasi."}
	}

	logInput := text
	if logInput == "" && intent.Transkrip != "" {
		logInput = intent.Transkrip
	}
	effectiveText := trimmed
	if effectiveText == "" {
		effectiveText = strings.TrimSpace(intent.Transkrip)
	}

	// Perbaikan 5 & 6: kontrol sesi / draf massal / koreksi massal lewat suara (berdasarkan transkrip bersih) atau intent sesi dari Gemini
	if len(audioBytes) > 0 && effectiveText != "" {
		resp, handled, trailing, newRec, newSesi := handleSesiControlCommand(ctx, uc, effectiveText, activeSesiRec, activeSesi, now)
		if handled {
			resp.Transkrip = intent.Transkrip
			return resp
		}
		if trailing != "" && newSesi != nil {
			sesiPrefixMsg = resp.Pesan + "\n"
			activeSesiRec = newRec
			activeSesi = newSesi
			effectiveText = trailing
			// Jika Gemini tidak menyertakan daftar_aksi untuk catatan trailing (misal mengembalikan aksi=sesi_mulai), parse trailing-nya!
			if len(intent.DaftarAksi) == 0 && (intent.Aksi == "sesi_mulai" || intent.Aksi == "sesi_ganti_tanggal" || intent.Aksi == "") {
				if subIntent, subErr := parser.ParseIntent(ctx, systemPrompt, trailing, nil, ""); subErr == nil && subIntent != nil {
					subIntent.Transkrip = intent.Transkrip
					intent = subIntent
				}
			}
		}
		if activeBatchDraft != nil {
			if resp, handled := TryHandleBatchDraftReply(ctx, uc, activeBatchDraft, effectiveText, ref); handled {
				resp.Transkrip = intent.Transkrip
				return resp
			}
		}
		if activeBatchPreview != nil {
			if resp, handled := TryHandleBatchPreviewCorrection(ctx, uc, activeBatchPreview, effectiveText, ref); handled {
				resp.Transkrip = intent.Transkrip
				return resp
			}
		}
	}
	switch intent.Aksi {
	case "sesi_mulai":
		tglRaw := getParamString(intent.Params, "tanggal", "tanggal_kirim")
		cmd := "mulai input"
		if tglRaw != "" {
			cmd += " " + tglRaw
		} else if effectiveText != "" {
			cmd = effectiveText
		}
		if resp, handled, _, _, _ := handleSesiControlCommand(ctx, uc, cmd, activeSesiRec, activeSesi, now); handled {
			resp.Transkrip = intent.Transkrip
			return resp
		}
	case "sesi_selesai":
		if resp, handled, _, _, _ := handleSesiControlCommand(ctx, uc, "selesai", activeSesiRec, activeSesi, now); handled {
			resp.Transkrip = intent.Transkrip
			return resp
		}
	case "sesi_ganti_tanggal":
		tglRaw := getParamString(intent.Params, "tanggal", "tanggal_kirim")
		if tglRaw != "" {
			if resp, handled, _, _, _ := handleSesiControlCommand(ctx, uc, "ganti tanggal ke "+tglRaw, activeSesiRec, activeSesi, now); handled {
				resp.Transkrip = intent.Transkrip
				return resp
			}
		}
	case "sesi_batal":
		if resp, handled, _, _, _ := handleSesiControlCommand(ctx, uc, "batal sesi", activeSesiRec, activeSesi, now); handled {
			resp.Transkrip = intent.Transkrip
			return resp
		}
	}

	// Perbaikan 5, 6 & 7: Di dalam SESI HARIAN AKTIF (sudah punya tanggal)
	if activeSesi != nil && !activeSesi.AwaitingTanggal {
		// Pertanyaan baca, obrolan, atau luar cakupan tidak menutup atau mengubah sesi!
		if intent.Aksi == "obrolan" || intent.Aksi == "luar_cakupan" {
			// Lanjut ke penanganan obrolan/luar_cakupan di bawah
		} else if aksiDef, ok := GetAction(intent.Aksi); ok && aksiDef.Jenis == "baca" && len(intent.DaftarAksi) == 0 {
			// Lanjut ke alur baca di bawah tanpa menyentuh sesi aktif
		} else if intent.Aksi == "batal_draf" {
			CancelActiveSesi(database.DB, uc.AdminID, uc.Kanal)
			msg := "Sesi input harian dibatalkan. Tidak ada data yang disimpan."
			CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, AksiSesiHarian, "dibatalkan", 0, msg)
			return AsistenResponse{Status: "dibatalkan", Aksi: AksiSesiHarian, Transkrip: intent.Transkrip, Pesan: msg}
		} else if intent.Aksi != "ditolak_kelompok_c" && intent.Aksi != "tidak_diizinkan" && intent.Aksi != "tanya_balik" && (len(intent.DaftarAksi) > 0 || intent.Aksi != "") {
			resp := handleAppendToActiveSesi(uc, activeSesiRec, activeSesi, intent, effectiveText, logInput, ref, now)
			if sesiPrefixMsg != "" {
				resp.Pesan = sesiPrefixMsg + resp.Pesan
			}
			return resp
		}
	}

	// Perbaikan 6 (Req 2) & 7: Saat pratinjau massal aktif, koreksi TIDAK BOLEH menjadi catatan baru
	// kecuali pengguna jelas menyebut "tambah"/"tambahkan"/"sekalian" (diperiksa di kode Go!).
	if activeBatchPreview != nil {
		// Pertanyaan baca / obrolan / luar cakupan tetap dijalankan tanpa menyentuh pratinjau massal
		if intent.Aksi == "obrolan" || intent.Aksi == "luar_cakupan" {
			// Lanjut ke bawah tanpa menyentuh pratinjau massal
		} else if aksiDef, ok := GetAction(intent.Aksi); ok && aksiDef.Jenis == "baca" && len(intent.DaftarAksi) == 0 {
			// Lanjut ke alur baca di bawah
		} else if intent.Aksi == "batal_draf" && !reNomorHapus.MatchString(CleanCommandTranscriptWithRef(effectiveText, ref)) {
			CancelActivePreviews(database.DB, uc.AdminID, uc.Kanal)
			msg := "Pratinjau massal dibatalkan. Tidak ada data yang disimpan."
			CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, AksiMassal, "dibatalkan", 0, msg)
			return AsistenResponse{Status: "dibatalkan", Aksi: AksiMassal, Transkrip: intent.Transkrip, Pesan: msg}
		} else if intent.Aksi != "ditolak_kelompok_c" && intent.Aksi != "tidak_diizinkan" {
			return handleBatchPreviewGeminiResult(ctx, uc, activeBatchPreview, intent, effectiveText, logInput, ref)
		}
	}

	// Perbaikan 5: Input massal dalam satu pesan (di luar sesi dan di luar pratinjau massal aktif)
	if len(intent.DaftarAksi) > 0 {
		if len(intent.DaftarAksi) == 1 {
			only := intent.DaftarAksi[0]
			semuaNota, _ := getParamBool(only.Params, "semua_nota", "lunas_semua", "semua")
			if !(only.Aksi == "tulis_ubah_nota" && semuaNota) {
				// Satu catatan normal di luar sesi tetap memakai alur lama (Req 1)
				intent.Aksi = only.Aksi
				intent.Params = only.Params
				intent.DaftarAksi = nil
			}
		}
		if len(intent.DaftarAksi) > 0 {
			return handleStandaloneBatchInput(ctx, uc, nil, intent, effectiveText, logInput, ref)
		}
	}

	// Pelunasan "Toko A lunas semua" di luar sesi (1 aksi dengan semua_nota=true)
	if intent.Aksi == "tulis_ubah_nota" {
		if semuaNota, _ := getParamBool(intent.Params, "semua_nota", "lunas_semua", "semua"); semuaNota {
			return FinalizeBatchItems(ctx, uc, []BatchActionItem{{Aksi: "tulis_ubah_nota", Params: cloneParams(intent.Params), RawText: effectiveText}}, "", "", ref, logInput, intent.Transkrip)
		}
	}

	// Perbaikan 3: jawaban suara untuk draf yang sedang menunggu pilihan ambigu (toko/barang/bahan/resep/pemesan/nota)
	if activeDraft != nil && len(audioBytes) > 0 && intent.Transkrip != "" {
		if mergedParams, ok := TryQuickMergeDraft(activeDraft, intent.Transkrip, ref); ok {
			if aksiDef, exists := GetAction(activeDraft.Aksi); exists && aksiDef.Jenis == "tulis" && aksiDef.PrepareTulis != nil {
				if !UserHasAccess(aksiDef, uc.Role, uc.Permissions) {
					CancelActiveDrafts(database.DB, uc.AdminID, uc.Kanal)
					return AsistenResponse{Status: "ditolak", Aksi: aksiDef.Nama, Transkrip: intent.Transkrip, Pesan: "Maaf, akun Anda tidak memiliki izin untuk aksi ini."}
				}
				return executeWritePrepare(ctx, uc, aksiDef, mergedParams, ref, logInput, intent.Transkrip)
			}
		}
	}

	if intent.Aksi == "batal_draf" {
		CancelActiveDrafts(database.DB, uc.AdminID, uc.Kanal)
		CancelActivePreviews(database.DB, uc.AdminID, uc.Kanal)
		msg := "Dibatalkan. Tidak ada data yang disimpan."
		CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, "batal_draf", "dibatalkan", 0, msg)
		return AsistenResponse{Status: "dibatalkan", Aksi: "batal_draf", Transkrip: intent.Transkrip, Pesan: msg}
	}

	if intent.Aksi == "obrolan" {
		return HandleObrolanFromGemini(uc, logInput, intent.Pertanyaan, intent.Transkrip)
	}

	if intent.Aksi == "luar_cakupan" {
		return HandleLuarCakupan(uc, logInput, intent.Transkrip)
	}

	if intent.Aksi == "ditolak_kelompok_c" {
		msg := "Maaf, tindakan tersebut hanya bisa dilakukan langsung melalui aplikasi web Tiara, tidak melalui Asisten."
		CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, intent.Aksi, "ditolak", 0, msg)
		return AsistenResponse{Status: "ditolak", Aksi: intent.Aksi, Transkrip: intent.Transkrip, Pesan: msg}
	}

	if intent.Aksi == "tidak_diizinkan" {
		// Pastikan sapaan / pertanyaan bantuan tidak pernah berakhir sebagai "tidak memiliki izin"
		if resp, handled := TryHandleObrolanDeterministik(uc, effectiveText); handled {
			resp.Transkrip = intent.Transkrip
			return resp
		}
		msg := "Maaf, akun Anda tidak memiliki izin untuk melakukan tindakan tersebut."
		CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, intent.Aksi, "ditolak", 0, msg)
		return AsistenResponse{Status: "ditolak", Aksi: intent.Aksi, Transkrip: intent.Transkrip, Pesan: msg}
	}

	if intent.Aksi == "tanya_balik" || intent.Aksi == "" {
		q := FormatTanyaBalikDenganContoh(uc, intent.Pertanyaan)
		CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, "tanya_balik", "tanya_balik", 0, truncateStr(q, 300))
		return AsistenResponse{Status: "tanya_balik", Aksi: "tanya_balik", Transkrip: intent.Transkrip, Pesan: q}
	}

	aksiDef, exists := GetAction(intent.Aksi)
	if !exists {
		msg := "Maaf, tindakan tersebut tidak tersedia di Asisten. Silakan gunakan aplikasi web Tiara."
		CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, intent.Aksi, "ditolak", 0, msg)
		return AsistenResponse{Status: "ditolak", Aksi: intent.Aksi, Transkrip: intent.Transkrip, Pesan: msg}
	}

	// Cek ulang izin secara ketat sebelum memanggil route
	// (Khusus tanya_data: izin dicek ketat per sumber di katalog agar akun tanpa izin khusus tetap bisa tanya bahan/toko/barang,
	// sementara sumber berizin seperti kas/nota/aset tetap ditolak dengan 403 sebelum memanggil route!)
	if aksiDef.Nama != "tanya_data" && !UserHasAccess(aksiDef, uc.Role, uc.Permissions) {
		msg := "Maaf, akun Anda tidak memiliki izin untuk menjalankan aksi ini."
		CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, aksiDef.Nama, "ditolak", 403, msg)
		return AsistenResponse{Status: "ditolak", Aksi: aksiDef.Nama, Transkrip: intent.Transkrip, Pesan: msg}
	}

	// SATU titik pusat normalisasi tanggal untuk SEMUA aksi baca & tulis,
	// SEBELUM digabung dengan draf/pratinjau lama dan SEBELUM handler mana pun!
	var oldCtxForDate map[string]interface{}
	if intent.Lanjutan && aksiDef.Jenis == "tulis" {
		if activeDraft != nil && activeDraft.Aksi == aksiDef.Nama {
			oldCtxForDate = activeDraft.Params
		} else if activePreview != nil && activePreview.Aksi == aksiDef.Nama && activePreview.OriginalParams != nil {
			oldCtxForDate = activePreview.OriginalParams
		}
	}
	dateNorm := NormalizeActionDatesWithContext(aksiDef, intent.Params, effectiveText, NowWIB(), oldCtxForDate)
	normParams := dateNorm.Params

	// Perbaikan 7: Mesin pertanyaan data bebas (tanya_data)
	if aksiDef.Nama == "tanya_data" {
		return handleTanyaDataAction(ctx, uc, aksiDef, normParams, intent, effectiveText, logInput, ref, readHistory, now)
	}

	if aksiDef.Jenis == "baca" && aksiDef.HandlerBaca != nil {
		resp, statusCode := aksiDef.HandlerBaca(ctx, uc, normParams, ref)
		resp.Transkrip = intent.Transkrip
		if resp.Aksi == "" {
			resp.Aksi = aksiDef.Nama
		}
		if resp.Status == "dibaca" {
			AppendReadHistory(database.DB, uc, ReadHistoryEntry{
				Waktu:          now,
				Pertanyaan:     effectiveText,
				Aksi:           aksiDef.Nama,
				Params:         cloneParams(normParams),
				RingkasanJawab: resp.Pesan,
			}, now)
		}
		CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, aksiDef.Nama, resp.Status, statusCode, truncateStr(resp.Pesan, 300))
		return resp
	}

	if aksiDef.Jenis == "tulis" && aksiDef.PrepareTulis != nil {
		params := cloneParams(normParams)
		var ctxParams map[string]interface{}
		var matchingDraft *DraftPayload
		if activeDraft != nil && activeDraft.Aksi == aksiDef.Nama {
			ctxParams = activeDraft.Params
			matchingDraft = activeDraft
		} else if activePreview != nil && activePreview.Aksi == aksiDef.Nama && activePreview.OriginalParams != nil {
			ctxParams = activePreview.OriginalParams
		}
		if ctxParams != nil {
			if shouldMerge, explicitTargetCorr := ShouldMergeWithContextForDraft(aksiDef.Nama, matchingDraft, ctxParams, params, intent, effectiveText, ref); shouldMerge {
				mergeRes := MergeCorrectionWithResult(aksiDef.Nama, matchingDraft, ctxParams, params, effectiveText, ref, explicitTargetCorr)
				if mergeRes.Ambiguous {
					prepAmb := WritePrepareResult{
						NeedsInput:        true,
						Message:           mergeRes.AmbiguousMsg,
						Tombol:            mergeRes.AmbiguousBtns,
						DraftParams:       mergeRes.Params,
						MissingFields:     []string{"items"},
						ChoiceKey:         "koreksi_item",
						ChoiceField:       mergeRes.TargetKey,
						PendingItemPatch:  mergeRes.AmbiguousPatch,
						PendingItemRemove: mergeRes.AmbiguousRem,
					}
					SaveDraft(database.DB, uc, aksiDef.Nama, prepAmb, mergeRes.Params, time.Now())
					CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, aksiDef.Nama, "draf", 0, truncateStr(mergeRes.AmbiguousMsg, 300))
					return AsistenResponse{
						Status:    "draf",
						Aksi:      aksiDef.Nama,
						Transkrip: intent.Transkrip,
						Pesan:     mergeRes.AmbiguousMsg,
						Tombol:    mergeRes.AmbiguousBtns,
					}
				}
				params = mergeRes.Params
			} else {
				// Permintaan baru: jangan bawa ID/no_nota target lama jika Gemini tidak sengaja menyalinnya dari konteks lama
				stripConflictingOldIDs(aksiDef.Nama, ctxParams, params, ref)
			}
		}
		// Perbaikan 4: jika aksi tulis hanya menyebut bulan (tanpa hari), simpan bulan di draf dan tanya "tanggal berapa di bulan ...?"
		if dateNorm.MonthOnlyWrite {
			delete(params, dateNorm.MonthOnlyField)
			for _, cf := range dateNorm.ClearedFields {
				delete(params, cf)
			}
			return executeMonthOnlyWriteDraft(uc, aksiDef, params, dateNorm, logInput, intent.Transkrip)
		}
		return executeWritePrepare(ctx, uc, aksiDef, params, ref, logInput, intent.Transkrip)
	}

	msg := "Maaf, aksi ini belum tersedia."
	return AsistenResponse{Status: "ditolak", Aksi: aksiDef.Nama, Transkrip: intent.Transkrip, Pesan: msg}
}

func handleDirectReadCallback(ctx context.Context, uc UserContext, cmd string) (AsistenResponse, bool) {
	parts := strings.Split(cmd, ":")
	if len(parts) < 3 {
		return AsistenResponse{}, false
	}
	ref := FetchReferenceData(ctx, uc)
	var aksiName string
	params := map[string]interface{}{}
	switch {
	case len(parts) == 4 && parts[1] == "notas" && parts[2] == "toko":
		aksiName = "baca_notas"
		if id, err := strconv.Atoi(parts[3]); err == nil && id > 0 {
			params["toko"] = lookupRefNameByID("toko", uint(id), ref)
		}
	case len(parts) == 3 && parts[1] == "rangkuman_toko":
		aksiName = "baca_rangkuman_per_toko"
		if id, err := strconv.Atoi(parts[2]); err == nil && id > 0 {
			params["toko"] = lookupRefNameByID("toko", uint(id), ref)
		}
	case len(parts) == 3 && parts[1] == "kunjungan":
		aksiName = "baca_kunjungan_toko"
		if id, err := strconv.Atoi(parts[2]); err == nil && id > 0 {
			params["toko"] = lookupRefNameByID("toko", uint(id), ref)
		}
	case len(parts) == 3 && parts[1] == "bahan":
		aksiName = "baca_bahan"
		if id, err := strconv.Atoi(parts[2]); err == nil && id > 0 {
			params["bahan"] = lookupRefNameByID("bahan", uint(id), ref)
		}
	default:
		return AsistenResponse{}, false
	}

	aksiDef, ok := GetAction(aksiName)
	if !ok || aksiDef.HandlerBaca == nil {
		return AsistenResponse{}, false
	}
	if !UserHasAccess(aksiDef, uc.Role, uc.Permissions) {
		return AsistenResponse{Status: "ditolak", Aksi: aksiName, Pesan: "Maaf, akun Anda tidak memiliki izin untuk aksi ini."}, true
	}
	resp, statusCode := aksiDef.HandlerBaca(ctx, uc, params, ref)
	resp.Aksi = aksiName
	CatatLogAsisten(uc.AdminID, uc.Kanal, cmd, aksiName, resp.Status, statusCode, truncateStr(resp.Pesan, 300))
	return resp, true
}

func executeMonthOnlyWriteDraft(uc UserContext, aksiDef AksiDef, params map[string]interface{}, dn DateNormalizeResult, logInput, transkrip string) AsistenResponse {
	ym := fmt.Sprintf("%04d-%02d", dn.MonthOnlyYear, dn.MonthOnlyMonth)
	msg := fmt.Sprintf("Tanggal berapa di bulan %s? (ketik angkanya saja, misalnya 20).", dn.MonthOnlyLabel)
	prep := WritePrepareResult{
		NeedsInput:        true,
		Message:           msg,
		DraftParams:       params,
		MissingFields:     []string{dn.MonthOnlyField},
		PendingMonthYear:  ym,
		PendingMonthField: dn.MonthOnlyField,
	}
	SaveDraft(database.DB, uc, aksiDef.Nama, prep, params, time.Now())
	CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, aksiDef.Nama, "draf", 0, truncateStr(msg, 300))
	return AsistenResponse{
		Status:    "draf",
		Aksi:      aksiDef.Nama,
		Transkrip: transkrip,
		Pesan:     msg,
	}
}

func executeWritePrepare(ctx context.Context, uc UserContext, aksiDef AksiDef, params map[string]interface{}, ref ReferenceData, logInput, transkrip string) AsistenResponse {
	prep := aksiDef.PrepareTulis(ctx, uc, params, ref)
	if prep.Rejected {
		CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, aksiDef.Nama, "ditolak", 400, prep.Message)
		return AsistenResponse{Status: "ditolak", Aksi: aksiDef.Nama, Transkrip: transkrip, Pesan: prep.Message}
	}
	if prep.NeedsInput {
		SaveDraft(database.DB, uc, aksiDef.Nama, prep, params, time.Now())
		CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, aksiDef.Nama, "draf", 0, truncateStr(prep.Message, 300))
		return AsistenResponse{
			Status:    "draf",
			Aksi:      aksiDef.Nama,
			Transkrip: transkrip,
			Pesan:     prep.Message,
			Tombol:    prep.Tombol,
		}
	}
	if prep.Ready {
		origParams := params
		if prep.DraftParams != nil {
			origParams = prep.DraftParams
		}
		// Perbaikan 4: peringatan terpusat dengan tahun bila tanggal > 60 hari dari hari ini
		prep.PreviewText = AppendDistantDateWarning(prep.PreviewText, origParams, NowWIB())
		pendingID, err := SavePendingPreview(database.DB, uc, aksiDef.Nama, prep, origParams, time.Now())
		if err != nil {
			CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, aksiDef.Nama, "gagal", 500, err.Error())
			return AsistenResponse{Status: "gagal", Aksi: aksiDef.Nama, Transkrip: transkrip, Pesan: "Gagal menyiapkan pratinjau konfirmasi."}
		}
		CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, aksiDef.Nama, "dipratinjau", 0, truncateStr(prep.PreviewText, 300))
		return AsistenResponse{
			Status:    "dipratinjau",
			Aksi:      aksiDef.Nama,
			Transkrip: transkrip,
			PendingID: pendingID,
			Pesan:     prep.PreviewText,
		}
	}
	return AsistenResponse{Status: "gagal", Aksi: aksiDef.Nama, Transkrip: transkrip, Pesan: "Gagal memproses permintaan."}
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

// handleTanyaDataAction menjalankan alur lengkap tanya_data:
// cegah ramalan/saran keputusan -> parse rencana JSON -> gabung riwayat baca lanjutan ->
// validasi ketat katalog & izin -> eksekusi GET-only di Go -> rangkai & verifikasi fakta -> simpan riwayat baca.
func handleTanyaDataAction(
	ctx context.Context,
	uc UserContext,
	aksiDef AksiDef,
	normParams map[string]interface{},
	intent *GeminiIntentResult,
	effectiveText, logInput string,
	ref ReferenceData,
	readHistory *ReadHistoryPayload,
	now time.Time,
) AsistenResponse {
	// 1. Tolak ramalan masa depan dan saran keputusan bisnis
	if IsForecastOrDecisionAdvice(effectiveText) {
		msg := "Maaf, saya tidak membuat ramalan masa depan atau saran keputusan bisnis. Saya hanya dapat menghitung dan merangkum langsung dari data Tiara yang tercatat (misalnya stok bahan cukup untuk berapa batch menurut resep)."
		CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, "tanya_data", "dibaca", 200, truncateStr(msg, 300))
		return AsistenResponse{Status: "dibaca", Aksi: "tanya_data", Transkrip: intent.Transkrip, Pesan: msg}
	}

	// 2. Parse rencana JSON
	plan, err := ParseTanyaDataPlan(normParams)
	if err != nil {
		msg := "Maaf, rencana pertanyaan data tidak dapat diproses: " + err.Error()
		CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, "tanya_data", "ditolak", 400, msg)
		return AsistenResponse{Status: "ditolak", Aksi: "tanya_data", Transkrip: intent.Transkrip, Pesan: msg}
	}

	// 3. Gabungkan dengan riwayat baca terakhir bila ini pertanyaan lanjutan (tidak pernah menyentuh draf/pratinjau tulis)
	plan = MergeFollowUpTanyaPlan(plan, LatestReadHistoryEntry(readHistory), effectiveText, intent.Lanjutan)

	// 4. Pastikan field tanggal hasil parsing bersarang (mis. params.periode) juga ternormalisasi lewat fungsi pusat
	origStart := getParamString(normParams, "start")
	origEnd := getParamString(normParams, "end")
	origDate := getParamString(normParams, "date")
	if (plan.Start != "" && plan.Start != origStart) || (plan.End != "" && plan.End != origEnd) || (plan.Date != "" && plan.Date != origDate) {
		tmpP := map[string]interface{}{}
		if plan.Start != "" {
			tmpP["start"] = plan.Start
		}
		if plan.End != "" {
			tmpP["end"] = plan.End
		}
		if plan.Date != "" {
			tmpP["date"] = plan.Date
		}
		dn := NormalizeActionDatesWithContext(aksiDef, tmpP, effectiveText, NowWIB(), nil)
		plan.Start = getParamString(dn.Params, "start")
		plan.End = getParamString(dn.Params, "end")
		plan.Date = getParamString(dn.Params, "date")
	}

	// 5. Validasi ketat katalog, batas maks 5 sumber, izin per sumber, dan ambiguitas entitas
	valRes := ValidateAndPrepareTanyaPlan(plan, uc, ref, effectiveText, NowWIB())
	if valRes.DeniedPermission {
		CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, "tanya_data", "ditolak", 403, valRes.ErrorMsg)
		return AsistenResponse{Status: "ditolak", Aksi: "tanya_data", Transkrip: intent.Transkrip, Pesan: valRes.ErrorMsg}
	}
	if valRes.DeniedCatalog {
		CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, "tanya_data", "ditolak", 400, valRes.ErrorMsg)
		return AsistenResponse{Status: "ditolak", Aksi: "tanya_data", Transkrip: intent.Transkrip, Pesan: valRes.ErrorMsg}
	}
	if valRes.Ambiguous {
		// Simpan rencana dasar di riwayat baca agar jawaban pilihan toko/barang/bahan langsung melanjutkannya
		AppendReadHistory(database.DB, uc, ReadHistoryEntry{
			Waktu:          now,
			Pertanyaan:     effectiveText,
			Aksi:           "tanya_data",
			Plan:           plan,
			RingkasanJawab: valRes.AmbiguousMsg,
		}, now)
		CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, "tanya_data", "tanya_balik", 200, valRes.AmbiguousMsg)
		return AsistenResponse{
			Status:    "tanya_balik",
			Aksi:      "tanya_data",
			Transkrip: intent.Transkrip,
			Pesan:     valRes.AmbiguousMsg,
			Tombol:    valRes.AmbiguousBtns,
		}
	}

	// 6. Eksekusi perhitungan di kode Go (HANYA lewat route GET yang ada)
	tanyaRes, statusCode := ExecuteTanyaData(ctx, uc, plan, valRes, ref)
	if statusCode == 403 {
		msg := "Maaf, akun Anda tidak memiliki izin untuk mengakses data tersebut."
		CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, "tanya_data", "ditolak", 403, msg)
		return AsistenResponse{Status: "ditolak", Aksi: "tanya_data", Transkrip: intent.Transkrip, Pesan: msg}
	}

	// 7. Rangkai jawaban (Gemini + verifikasi fakta ketat, fallback template bila tidak cocok / kuota habis)
	answer, _, _ := RenderTanyaAnswer(ctx, effectiveText, tanyaRes, ref)

	// 8. Simpan ke riwayat baca (status="riwayat_baca", 30 menit, maks 6) tanpa menyentuh sesi/draf/pratinjau tulis
	AppendReadHistory(database.DB, uc, ReadHistoryEntry{
		Waktu:          now,
		Pertanyaan:     effectiveText,
		Aksi:           "tanya_data",
		Plan:           plan,
		PeriodeLabel:   tanyaRes.PeriodeLabel,
		RingkasanJawab: answer,
	}, now)

	CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, "tanya_data", "dibaca", statusCode, truncateStr(answer, 300))
	return AsistenResponse{
		Status:    "dibaca",
		Aksi:      "tanya_data",
		Transkrip: intent.Transkrip,
		Pesan:     answer,
	}
}
