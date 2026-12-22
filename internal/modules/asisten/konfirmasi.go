package asisten

import (
	"backend/internal/database"
	"backend/models"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"gorm.io/gorm"
)

type IntentParser interface {
	ParseIntent(ctx context.Context, systemPrompt, userText string, audioBytes []byte, audioMime string) (*GeminiIntentResult, error)
}

var overrideIntentParser IntentParser

func SetIntentParserForTest(p IntentParser) {
	overrideIntentParser = p
}

func getIntentParser() IntentParser {
	if overrideIntentParser != nil {
		return overrideIntentParser
	}
	if geminiClient != nil {
		return geminiClient
	}
	return nil
}

type WritePrepareResult struct {
	Ready         bool
	NeedsInput    bool
	Rejected      bool
	Message       string
	Tombol        []TombolPilihan
	DraftParams   map[string]interface{}
	MissingFields []string

	Method      string
	Path        string
	PayloadBody interface{}
	SidikData   string
	PreviewText string
	Meta        map[string]interface{}
}

type AksiHandlerTulisPrepare func(ctx context.Context, uc UserContext, params map[string]interface{}, ref ReferenceData) WritePrepareResult
type AksiHandlerTulisRecheck func(ctx context.Context, uc UserContext, meta map[string]interface{}, ref ReferenceData) (string, *WritePrepareResult, error)
type AksiHandlerTulisAfterSave func(ctx context.Context, uc UserContext, apiResp *InternalAPIResponse, meta map[string]interface{}) string

type DraftPayload struct {
	Aksi          string                 `json:"aksi"`
	Params        map[string]interface{} `json:"params"`
	MissingFields []string               `json:"missing_fields"`
	PendingChoice string                 `json:"pending_choice,omitempty"` // misal "toko", "barang", "bahan"
}

type PendingWritePayload struct {
	Aksi        string                 `json:"aksi"`
	Method      string                 `json:"method"`
	Path        string                 `json:"path"`
	Body        json.RawMessage        `json:"body"`
	Meta        map[string]interface{} `json:"meta"`
	PreviewText string                 `json:"preview_text"`
}

func HashFingerprint(v interface{}) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func DateQuickButtons() []TombolPilihan {
	today := TodayWIB()
	yest := YesterdayWIB()
	return []TombolPilihan{
		{Label: fmt.Sprintf("Hari ini (%s)", today), Nilai: "tanggal " + today},
		{Label: fmt.Sprintf("Kemarin (%s)", yest), Nilai: "tanggal " + yest},
		{Label: "Tanggal lain", Nilai: "Tanggal lain (ketik YYYY-MM-DD)"},
	}
}

func JenisKasButtons() []TombolPilihan {
	return []TombolPilihan{
		{Label: "Kas Masuk", Nilai: "jenis MASUK"},
		{Label: "Kas Keluar", Nilai: "jenis KELUAR"},
	}
}

func KategoriKasButtons() []TombolPilihan {
	return []TombolPilihan{
		{Label: "Rumah Tangga", Nilai: "kategori RUMAH_TANGGA"},
		{Label: "Gajian", Nilai: "kategori GAJIAN"},
		{Label: "Kasbon", Nilai: "kategori KASBON"},
		{Label: "Bahan", Nilai: "kategori BAHAN"},
		{Label: "Reguler", Nilai: "kategori REGULER"},
		{Label: "Pesanan", Nilai: "kategori PESANAN"},
		{Label: "Saldo Awal", Nilai: "kategori SALDO_AWAL"},
	}
}

func LunasButtons() []TombolPilihan {
	return []TombolPilihan{
		{Label: "Sudah Lunas", Nilai: "status lunas"},
		{Label: "Belum Lunas", Nilai: "status belum lunas"},
	}
}

func PengambilanButtons() []TombolPilihan {
	return []TombolPilihan{
		{Label: "Ambil di Pabrik", Nilai: "pengambilan PABRIK"},
		{Label: "Titip Mitra (Toko)", Nilai: "pengambilan MITRA"},
	}
}

func IsValidDateYYYYMMDD(s string) bool {
	if len(s) != 10 {
		return false
	}
	_, err := time.Parse("2006-01-02", s)
	return err == nil
}

func IsFutureDateWIB(s string) bool {
	if !IsValidDateYYYYMMDD(s) {
		return false
	}
	return s > TodayWIB()
}

// --- DRAFT MANAGEMENT (15 menit, status = "draf") ---

func GetActiveDraft(db *gorm.DB, adminID uint, kanal string, now time.Time) (*models.AsistenPending, *DraftPayload) {
	if db == nil {
		db = database.DB
	}
	var rec models.AsistenPending
	err := db.Where("admin_id = ? AND kanal = ? AND status = ? AND dipakai = ? AND kedaluwarsa > ?",
		adminID, kanal, "draf", false, now).
		Order("dibuat desc").First(&rec).Error
	if err != nil {
		return nil, nil
	}
	var dp DraftPayload
	if err := json.Unmarshal([]byte(rec.Payload), &dp); err != nil {
		return nil, nil
	}
	if dp.Params == nil {
		dp.Params = map[string]interface{}{}
	}
	return &rec, &dp
}

func CancelActiveDrafts(db *gorm.DB, adminID uint, kanal string) {
	if db == nil {
		db = database.DB
	}
	_ = db.Model(&models.AsistenPending{}).
		Where("admin_id = ? AND kanal = ? AND status = ? AND dipakai = ?", adminID, kanal, "draf", false).
		Update("dipakai", true).Error
}

func SaveDraft(db *gorm.DB, uc UserContext, aksi string, params map[string]interface{}, missing []string, now time.Time) string {
	if db == nil {
		db = database.DB
	}
	CancelActiveDrafts(db, uc.AdminID, uc.Kanal)

	dp := DraftPayload{
		Aksi:          aksi,
		Params:        params,
		MissingFields: missing,
	}
	b, _ := json.Marshal(dp)
	id := generateUUID()
	rec := models.AsistenPending{
		ID:          id,
		AdminID:     uc.AdminID,
		Kanal:       uc.Kanal,
		Status:      "draf",
		Aksi:        aksi,
		Payload:     string(b),
		Kedaluwarsa: now.Add(15 * time.Minute),
		Dipakai:     false,
		Dibuat:      now,
	}
	_ = db.Create(&rec).Error
	return id
}

func SavePendingPreview(db *gorm.DB, uc UserContext, aksi string, prep WritePrepareResult, now time.Time) (string, error) {
	if db == nil {
		db = database.DB
	}
	// Tutup draf aktif jika sudah berhasil naik menjadi pratinjau
	CancelActiveDrafts(db, uc.AdminID, uc.Kanal)

	bodyBytes, err := json.Marshal(prep.PayloadBody)
	if err != nil {
		return "", err
	}
	pw := PendingWritePayload{
		Aksi:        aksi,
		Method:      prep.Method,
		Path:        prep.Path,
		Body:        bodyBytes,
		Meta:        prep.Meta,
		PreviewText: prep.PreviewText,
	}
	payloadJSON, err := json.Marshal(pw)
	if err != nil {
		return "", err
	}

	id := generateUUID()
	rec := models.AsistenPending{
		ID:          id,
		AdminID:     uc.AdminID,
		Kanal:       uc.Kanal,
		Status:      "pratinjau",
		Aksi:        aksi,
		Payload:     string(payloadJSON),
		SidikData:   prep.SidikData,
		Kedaluwarsa: now.Add(5 * time.Minute),
		Dipakai:     false,
		Dibuat:      now,
	}
	if err := db.Create(&rec).Error; err != nil {
		return "", err
	}
	return id, nil
}

func MergeDraftParams(base, incoming map[string]interface{}) map[string]interface{} {
	merged := make(map[string]interface{}, len(base)+len(incoming))
	for k, v := range base {
		merged[k] = v
	}
	for k, v := range incoming {
		if v == nil {
			continue
		}
		if s, ok := v.(string); ok && strings.TrimSpace(s) == "" {
			continue
		}
		if arr, ok := v.([]interface{}); ok && len(arr) == 0 {
			continue
		}
		merged[k] = v
	}
	return merged
}

var dateRegex = regexp.MustCompile(`\b(20\d{2}-\d{2}-\d{2})\b`)

func IsCancelPhrase(text string) bool {
	l := strings.ToLower(strings.TrimSpace(text))
	switch l {
	case "batal", "batalkan", "cancel", "gak jadi", "ga jadi", "tidak jadi", "ndak jadi", "urung":
		return true
	}
	return false
}

// TryQuickMergeDraft mencoba menggabungkan jawaban cepat (tombol cepat / pilihan singkat) tanpa memanggil Gemini.
func TryQuickMergeDraft(draft *DraftPayload, text string) (map[string]interface{}, bool) {
	t := strings.TrimSpace(text)
	l := strings.ToLower(t)
	if strings.Contains(l, "tanggal lain") {
		return nil, false
	}

	out := map[string]interface{}{}
	matched := false

	// Quick button prefix: "pilih_toko:<nama>" atau "pilih_barang:<nama>" atau "pilih_bahan:<nama>"
	if strings.HasPrefix(t, "toko:") {
		out["toko"] = strings.TrimSpace(strings.TrimPrefix(t, "toko:"))
		matched = true
	} else if strings.HasPrefix(t, "bahan:") {
		out["bahan"] = strings.TrimSpace(strings.TrimPrefix(t, "bahan:"))
		matched = true
	} else if strings.HasPrefix(t, "barang:") {
		out["barang"] = strings.TrimSpace(strings.TrimPrefix(t, "barang:"))
		matched = true
	} else if strings.HasPrefix(t, "nota_id:") {
		out["nota_id"] = strings.TrimSpace(strings.TrimPrefix(t, "nota_id:"))
		matched = true
	} else if strings.HasPrefix(t, "pesanan_id:") {
		out["pesanan_id"] = strings.TrimSpace(strings.TrimPrefix(t, "pesanan_id:"))
		matched = true
	} else if strings.HasPrefix(t, "kas_id:") {
		out["kas_id"] = strings.TrimSpace(strings.TrimPrefix(t, "kas_id:"))
		matched = true
	}

	// Hanya cocokkan jika jawaban memang murni jawaban tombol cepat
	if !matched {
		if m := dateRegex.FindStringSubmatch(t); len(m) == 2 && (strings.HasPrefix(l, "tanggal ") || l == m[1] || strings.HasPrefix(l, "hari ini") || strings.HasPrefix(l, "kemarin")) {
			out["tanggal"] = m[1]
			out["tanggal_kirim"] = m[1]
			matched = true
		} else if l == "hari ini" || l == "saiki" || l == "mau" {
			d := TodayWIB()
			out["tanggal"] = d
			out["tanggal_kirim"] = d
			matched = true
		} else if l == "kemarin" || l == "wingi" {
			d := YesterdayWIB()
			out["tanggal"] = d
			out["tanggal_kirim"] = d
			matched = true
		} else if l == "jenis masuk" || l == "masuk" || l == "kas masuk" {
			out["jenis"] = "MASUK"
			matched = true
		} else if l == "jenis keluar" || l == "keluar" || l == "kas keluar" {
			out["jenis"] = "KELUAR"
			matched = true
		} else if strings.HasPrefix(l, "kategori ") {
			out["kategori"] = strings.ToUpper(strings.TrimSpace(strings.TrimPrefix(l, "kategori ")))
			matched = true
		} else if l == "status lunas" || l == "lunas" || l == "sudah lunas" {
			out["is_lunas"] = true
			matched = true
		} else if l == "status belum lunas" || l == "belum lunas" || l == "belum" || l == "hutang" {
			out["is_lunas"] = false
			matched = true
		} else if l == "pengambilan pabrik" || l == "pabrik" {
			out["jenis_pengambilan"] = "PABRIK"
			matched = true
		} else if l == "pengambilan mitra" || l == "mitra" {
			out["jenis_pengambilan"] = "MITRA"
			matched = true
		}
	}

	if !matched {
		return nil, false
	}
	return MergeDraftParams(draft.Params, out), true
}

// HandleKonfirmasi memproses tombol Simpan atau Batal untuk asisten_pending berstatus pratinjau.
func HandleKonfirmasi(ctx context.Context, uc UserContext, pendingID string, aksiTombol string) AsistenResponse {
	return HandleKonfirmasiWithDB(ctx, database.DB, uc, pendingID, aksiTombol, time.Now())
}

func HandleKonfirmasiWithDB(ctx context.Context, db *gorm.DB, uc UserContext, pendingID string, aksiTombol string, now time.Time) AsistenResponse {
	if db == nil {
		db = database.DB
	}

	var pending models.AsistenPending
	if err := db.Where("id = ?", pendingID).First(&pending).Error; err != nil {
		return AsistenResponse{Status: "ditolak", Pesan: "Data konfirmasi tidak ditemukan."}
	}

	if pending.AdminID != uc.AdminID {
		CatatLogAsisten(uc.AdminID, uc.Kanal, "konfirmasi:"+pendingID, pending.Aksi, "ditolak", 403, "pending bukan milik admin ini")
		return AsistenResponse{Status: "ditolak", Aksi: pending.Aksi, Pesan: "Konfirmasi ini bukan milik akun Anda."}
	}

	if pending.Status != "pratinjau" {
		return AsistenResponse{Status: "ditolak", Aksi: pending.Aksi, Pesan: "Data konfirmasi tidak valid."}
	}

	if pending.Dipakai {
		return AsistenResponse{Status: "ditolak", Aksi: pending.Aksi, Pesan: "Konfirmasi ini sudah pernah diproses sebelumnya."}
	}

	if !pending.Kedaluwarsa.After(now) {
		_ = db.Model(&models.AsistenPending{}).Where("id = ?", pending.ID).Update("dipakai", true).Error
		CatatLogAsisten(uc.AdminID, uc.Kanal, "konfirmasi:"+pendingID, pending.Aksi, "dibatalkan", 0, "kedaluwarsa")
		return AsistenResponse{Status: "ditolak", Aksi: pending.Aksi, Pesan: "Konfirmasi sudah kedaluwarsa (melebihi 5 menit). Silakan ulangi permintaan."}
	}

	// Claim atomik agar tombol Simpan/Batal tidak bisa diproses 2 kali
	res := db.Model(&models.AsistenPending{}).
		Where("id = ? AND dipakai = ?", pending.ID, false).
		Update("dipakai", true)
	if res.Error != nil || res.RowsAffected == 0 {
		return AsistenResponse{Status: "ditolak", Aksi: pending.Aksi, Pesan: "Konfirmasi ini sudah pernah diproses sebelumnya."}
	}

	if aksiTombol == "batal" {
		CatatLogAsisten(uc.AdminID, uc.Kanal, "batal:"+pendingID, pending.Aksi, "dibatalkan", 0, "dibatalkan pengguna")
		return AsistenResponse{Status: "dibatalkan", Aksi: pending.Aksi, Pesan: "Dibatalkan. Tidak ada data yang disimpan."}
	}

	var pw PendingWritePayload
	if err := json.Unmarshal([]byte(pending.Payload), &pw); err != nil {
		return AsistenResponse{Status: "gagal", Aksi: pending.Aksi, Pesan: "Data pratinjau rusak. Silakan ulangi permintaan."}
	}

	aksiDef, ok := GetAction(pw.Aksi)
	if !ok {
		return AsistenResponse{Status: "ditolak", Aksi: pw.Aksi, Pesan: "Aksi tidak dikenali."}
	}

	// Cek izin ulang sebelum eksekusi
	if !UserHasAccess(aksiDef, uc.Role, uc.Permissions) {
		CatatLogAsisten(uc.AdminID, uc.Kanal, "simpan:"+pendingID, pw.Aksi, "ditolak", 403, "izin tidak mencukupi")
		return AsistenResponse{Status: "ditolak", Aksi: pw.Aksi, Pesan: "Maaf, akun Anda tidak memiliki izin untuk menyimpan tindakan ini."}
	}

	// D4.7 Cek ulang data terkait tepat sebelum menyimpan
	if aksiDef.RecheckTulis != nil && pending.SidikData != "" {
		ref := FetchReferenceData(ctx, uc)
		currentHash, freshPrep, err := aksiDef.RecheckTulis(ctx, uc, pw.Meta, ref)
		if err != nil {
			CatatLogAsisten(uc.AdminID, uc.Kanal, "simpan:"+pendingID, pw.Aksi, "gagal", 0, "cek ulang gagal: "+err.Error())
			return AsistenResponse{Status: "gagal", Aksi: pw.Aksi, Pesan: "Gagal memeriksa ulang data terbaru: " + err.Error()}
		}
		if currentHash != pending.SidikData {
			if freshPrep != nil && freshPrep.Ready {
				newID, errSave := SavePendingPreview(db, uc, pw.Aksi, *freshPrep, time.Now())
				if errSave == nil {
					msg := "⚠️ Data telah berubah sejak pratinjau dibuat. Penyimpanan dibatalkan demi keamanan.\n\nBerikut pratinjau terbaru:\n" + freshPrep.PreviewText
					CatatLogAsisten(uc.AdminID, uc.Kanal, "simpan:"+pendingID, pw.Aksi, "dipratinjau", 0, "data berubah, pratinjau ulang")
					return AsistenResponse{
						Status:    "dipratinjau",
						Aksi:      pw.Aksi,
						PendingID: newID,
						Pesan:     msg,
					}
				}
			}
			CatatLogAsisten(uc.AdminID, uc.Kanal, "simpan:"+pendingID, pw.Aksi, "dibatalkan", 0, "data berubah sejak pratinjau")
			return AsistenResponse{
				Status: "dibatalkan",
				Aksi:   pw.Aksi,
				Pesan:  "⚠️ Data terkait telah berubah atau tidak lagi tersedia sejak pratinjau dibuat. Penyimpanan dibatalkan, silakan ulangi permintaan.",
			}
		}
	}

	// Untuk buat nota / pesanan, pastikan nomor nota segar sebelum POST
	var payloadObj interface{}
	if len(pw.Body) > 0 && string(pw.Body) != "null" {
		_ = json.Unmarshal(pw.Body, &payloadObj)
	}
	if pw.Aksi == "tulis_buat_nota" {
		if m, ok := payloadObj.(map[string]interface{}); ok {
			tokoID := fmt.Sprintf("%v", m["toko_id"])
			tgl := fmt.Sprintf("%v", m["tanggal_kirim"])
			if rNext, err := CallInternalAPI(ctx, http.MethodGet, fmt.Sprintf("/api/notas/next-number?toko_id=%s&tanggal=%s", tokoID, tgl), uc.Token, nil); err == nil && rNext.StatusCode == 200 {
				var nxt map[string]string
				if json.Unmarshal(rNext.Body, &nxt) == nil && nxt["no_nota"] != "" {
					m["no_nota"] = nxt["no_nota"]
					payloadObj = m
				}
			}
		}
	} else if pw.Aksi == "tulis_buat_pesanan" {
		if m, ok := payloadObj.(map[string]interface{}); ok {
			tokoID := "0"
			if m["toko_id"] != nil {
				tokoID = fmt.Sprintf("%v", m["toko_id"])
			}
			tgl := fmt.Sprintf("%v", m["tanggal_kirim"])
			if rNext, err := CallInternalAPI(ctx, http.MethodGet, fmt.Sprintf("/api/pesanan/next-number?toko_id=%s&tanggal=%s", tokoID, tgl), uc.Token, nil); err == nil && rNext.StatusCode == 200 {
				var nxt map[string]string
				if json.Unmarshal(rNext.Body, &nxt) == nil && nxt["no_nota"] != "" {
					m["no_nota"] = nxt["no_nota"]
					payloadObj = m
				}
			}
		}
	}

	// D4.8 Simpan lewat route asli
	apiResp, err := CallInternalAPI(ctx, pw.Method, pw.Path, uc.Token, payloadObj)
	if err != nil {
		CatatLogAsisten(uc.AdminID, uc.Kanal, "simpan:"+pendingID, pw.Aksi, "gagal", 500, err.Error())
		return AsistenResponse{Status: "gagal", Aksi: pw.Aksi, Pesan: "Gagal menghubungi server saat menyimpan: " + err.Error()}
	}
	if apiResp.StatusCode < 200 || apiResp.StatusCode >= 300 {
		errMsg := extractAPIError(apiResp)
		CatatLogAsisten(uc.AdminID, uc.Kanal, "simpan:"+pendingID, pw.Aksi, "gagal", apiResp.StatusCode, errMsg)
		return AsistenResponse{Status: "gagal", Aksi: pw.Aksi, Pesan: "Gagal menyimpan: " + errMsg}
	}

	// D4.8 Baca ulang dari backend untuk laporan hasil otoritatif
	resultMsg := "Berhasil disimpan."
	if aksiDef.AfterSaveTulis != nil {
		if msg := aksiDef.AfterSaveTulis(ctx, uc, apiResp, pw.Meta); msg != "" {
			resultMsg = msg
		}
	}
	CatatLogAsisten(uc.AdminID, uc.Kanal, "simpan:"+pendingID, pw.Aksi, "disimpan", apiResp.StatusCode, truncateStr(resultMsg, 300))
	return AsistenResponse{
		Status: "disimpan",
		Aksi:   pw.Aksi,
		Pesan:  resultMsg,
	}
}
