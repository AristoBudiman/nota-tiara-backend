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
	"strconv"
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
	Ready             bool
	NeedsInput        bool
	Rejected          bool
	Message           string
	Tombol            []TombolPilihan
	DraftParams       map[string]interface{}
	MissingFields     []string
	ChoiceKey         string // misal "items", "hasil", atau "koreksi_item"
	ChoiceIndex       int
	ChoiceField       string // misal "bahan", "barang", "bahan_hasil"
	PendingItemPatch  map[string]interface{}
	PendingItemRemove bool
	PendingMonthYear  string // misal "2026-11" saat aksi tulis hanya menyebut bulan tanpa hari
	PendingMonthField string // misal "tanggal_kirim", "tanggal", "tanggal_lunas", "bulan"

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
	Aksi              string                 `json:"aksi"`
	Params            map[string]interface{} `json:"params"`
	MissingFields     []string               `json:"missing_fields"`
	ChoiceKey         string                 `json:"choice_key,omitempty"`
	ChoiceIndex       int                    `json:"choice_index,omitempty"`
	ChoiceField       string                 `json:"choice_field,omitempty"`
	ChoiceOptions     []TombolPilihan        `json:"choice_options,omitempty"`
	PendingItemPatch  map[string]interface{} `json:"pending_item_patch,omitempty"`
	PendingItemRemove bool                   `json:"pending_item_remove,omitempty"`
	PendingMonthYear  string                 `json:"pending_month_year,omitempty"`
	PendingMonthField string                 `json:"pending_month_field,omitempty"`
}

type PendingWritePayload struct {
	Aksi           string                 `json:"aksi"`
	Method         string                 `json:"method"`
	Path           string                 `json:"path"`
	Body           json.RawMessage        `json:"body"`
	Meta           map[string]interface{} `json:"meta"`
	OriginalParams map[string]interface{} `json:"original_params,omitempty"`
	PreviewText    string                 `json:"preview_text"`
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

func DateLunasQuickButtons() []TombolPilihan {
	today := TodayWIB()
	yest := YesterdayWIB()
	return []TombolPilihan{
		{Label: fmt.Sprintf("Hari ini (%s)", today), Nilai: "tanggal_lunas " + today},
		{Label: fmt.Sprintf("Kemarin (%s)", yest), Nilai: "tanggal_lunas " + yest},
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

// --- DRAFT & ACTIVE PREVIEW MANAGEMENT ---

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

func GetActivePreview(db *gorm.DB, adminID uint, kanal string, now time.Time) (*models.AsistenPending, *PendingWritePayload) {
	if db == nil {
		db = database.DB
	}
	var rec models.AsistenPending
	err := db.Where("admin_id = ? AND kanal = ? AND status = ? AND dipakai = ? AND kedaluwarsa > ?",
		adminID, kanal, "pratinjau", false, now).
		Order("dibuat desc").First(&rec).Error
	if err != nil {
		return nil, nil
	}
	var pw PendingWritePayload
	if err := json.Unmarshal([]byte(rec.Payload), &pw); err != nil {
		return nil, nil
	}
	return &rec, &pw
}

func CancelActiveDrafts(db *gorm.DB, adminID uint, kanal string) {
	if db == nil {
		db = database.DB
	}
	_ = db.Model(&models.AsistenPending{}).
		Where("admin_id = ? AND kanal = ? AND status = ? AND dipakai = ?", adminID, kanal, "draf", false).
		Update("dipakai", true).Error
}

func CancelActivePreviews(db *gorm.DB, adminID uint, kanal string) {
	if db == nil {
		db = database.DB
	}
	_ = db.Model(&models.AsistenPending{}).
		Where("admin_id = ? AND kanal = ? AND status = ? AND dipakai = ?", adminID, kanal, "pratinjau", false).
		Update("dipakai", true).Error
}

func SaveDraft(db *gorm.DB, uc UserContext, aksi string, prep WritePrepareResult, fallbackParams map[string]interface{}, now time.Time) string {
	if db == nil {
		db = database.DB
	}
	CancelActiveDrafts(db, uc.AdminID, uc.Kanal)
	CancelActivePreviews(db, uc.AdminID, uc.Kanal)

	params := prep.DraftParams
	if params == nil {
		params = fallbackParams
	}
	dp := DraftPayload{
		Aksi:              aksi,
		Params:            params,
		MissingFields:     prep.MissingFields,
		ChoiceKey:         prep.ChoiceKey,
		ChoiceIndex:       prep.ChoiceIndex,
		ChoiceField:       prep.ChoiceField,
		ChoiceOptions:     prep.Tombol,
		PendingItemPatch:  prep.PendingItemPatch,
		PendingItemRemove: prep.PendingItemRemove,
		PendingMonthYear:  prep.PendingMonthYear,
		PendingMonthField: prep.PendingMonthField,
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

func SavePendingPreview(db *gorm.DB, uc UserContext, aksi string, prep WritePrepareResult, originalParams map[string]interface{}, now time.Time) (string, error) {
	if db == nil {
		db = database.DB
	}
	// Perbaikan #3: batalkan semua draf dan pratinjau lama yang belum dipakai milik admin & kanal yang sama
	CancelActiveDrafts(db, uc.AdminID, uc.Kanal)
	CancelActivePreviews(db, uc.AdminID, uc.Kanal)

	bodyBytes, err := json.Marshal(prep.PayloadBody)
	if err != nil {
		return "", err
	}
	pw := PendingWritePayload{
		Aksi:           aksi,
		Method:         prep.Method,
		Path:           prep.Path,
		Body:           bodyBytes,
		Meta:           prep.Meta,
		OriginalParams: originalParams,
		PreviewText:    prep.PreviewText,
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

func cloneParams(src map[string]interface{}) map[string]interface{} {
	if src == nil {
		return map[string]interface{}{}
	}
	b, err := json.Marshal(src)
	if err != nil {
		out := make(map[string]interface{}, len(src))
		for k, v := range src {
			out[k] = v
		}
		return out
	}
	var out map[string]interface{}
	_ = json.Unmarshal(b, &out)
	if out == nil {
		out = map[string]interface{}{}
	}
	return out
}

func MergeDraftParams(base, incoming map[string]interface{}) map[string]interface{} {
	merged := cloneParams(base)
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

// MergeCorrectionParams menggabungkan koreksi setelah pratinjau (misal "keju 10 saja") ke parameter pratinjau aktif.
func MergeCorrectionParams(base, incoming map[string]interface{}, ref ReferenceData) map[string]interface{} {
	return MergeCorrectionParamsWithText("", base, incoming, "", ref, false)
}

func isModifyOrDeleteAction(aksi string) bool {
	return strings.HasPrefix(aksi, "tulis_ubah_") ||
		strings.HasPrefix(aksi, "tulis_batal_") ||
		strings.HasPrefix(aksi, "tulis_hapus_") ||
		strings.HasPrefix(aksi, "tulis_pulihkan_")
}

func isCreateItemAction(aksi string) bool {
	switch aksi {
	case "", "tulis_buat_nota", "tulis_buat_pesanan", "tulis_catat_pembelian", "tulis_pecah_barang":
		return true
	}
	return false
}

func isExplicitTargetCorrectionPhrase(text string) bool {
	l := strings.ToLower(strings.TrimSpace(text))
	if l == "" {
		return false
	}
	markers := []string{
		"tokonya salah", "toko salah", "salah toko", "harusnya", "seharusnya",
		"bukan toko", "bukan nota", "bukan yang itu", "ganti toko", "ubah toko",
		"ganti pemesan", "ubah pemesan", "ganti bahan", "ubah bahan",
		"ganti nota", "ubah nota", "maksudnya", "maksud saya", "keliru", "ralat",
	}
	for _, m := range markers {
		if strings.Contains(l, m) {
			return true
		}
	}
	return false
}

func normalizeTokoIdentity(name string, ref ReferenceData) string {
	n := strings.TrimSpace(name)
	if n == "" {
		return ""
	}
	if hit, _ := matchTokoFromRef(n, ref); hit != nil {
		return "id:" + strconv.Itoa(int(hit.ID))
	}
	return "txt:" + NormalizeText(n)
}

func normalizeBahanIdentity(name string, ref ReferenceData) string {
	n := strings.TrimSpace(name)
	if n == "" {
		return ""
	}
	if hit, _ := matchBahanFromRef(n, ref); hit != nil {
		return "id:" + strconv.Itoa(int(hit.ID))
	}
	return "txt:" + NormalizeText(n)
}

func normalizeBarangIdentity(name string, ref ReferenceData) string {
	n := strings.TrimSpace(name)
	if n == "" {
		return ""
	}
	if hit, _ := matchBarangFromRef(n, ref); hit != nil {
		return "id:" + strconv.Itoa(int(hit.ID))
	}
	return "txt:" + NormalizeText(n)
}

func normalizeResepIdentity(name string, ref ReferenceData) string {
	n := strings.TrimSpace(name)
	if n == "" {
		return ""
	}
	if hit, _ := matchResepFromRef(n, ref); hit != nil {
		return "id:" + strconv.Itoa(int(hit.ID))
	}
	return "txt:" + NormalizeText(n)
}

func extractBahanSetFromParams(params map[string]interface{}, ref ReferenceData) map[string]bool {
	out := map[string]bool{}
	if b := getParamString(params, "bahan", "nama_bahan", "bahan_asal"); b != "" {
		out[normalizeBahanIdentity(b, ref)] = true
	}
	if arr, ok := params["items"].([]interface{}); ok {
		for _, el := range arr {
			if m, ok := el.(map[string]interface{}); ok {
				if b := getParamString(m, "bahan", "nama_bahan"); b != "" {
					out[normalizeBahanIdentity(b, ref)] = true
				}
			}
		}
	}
	return out
}

func normalizeDateOnly(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 10 && IsValidDateYYYYMMDD(s[:10]) {
		return s[:10]
	}
	return ""
}

func hasTargetChanged(aksi string, ctxParams, incoming map[string]interface{}, userText string, ref ReferenceData) bool {
	// 1. Cek ID numerik eksplisit
	idKeys := []string{"nota_id", "pesanan_id", "kas_id", "pembelian_id", "masak_id", "matang_id", "rusak_id", "pecah_id", "id"}
	for _, k := range idKeys {
		oldID, ok1 := getParamInt(ctxParams, k)
		newID, ok2 := getParamInt(incoming, k)
		if ok1 && ok2 && oldID > 0 && newID > 0 && oldID != newID {
			return true
		}
	}

	// 2. Cek toko
	oldToko := getParamString(ctxParams, "toko", "nama_toko")
	newToko := getParamString(incoming, "toko", "nama_toko")
	if oldToko != "" && newToko != "" && normalizeTokoIdentity(oldToko, ref) != normalizeTokoIdentity(newToko, ref) {
		return true
	}

	// 2b. Khusus ubah/batal/pulihkan/hapus: tanggal target yang berbeda dari target lama = permintaan baru!
	// (Mengubah tanggal nota yang sedang dibuat tetap koreksi; tanggal_kirim_baru / tanggal_lunas bukan tanggal pencarian target.)
	if isModifyOrDeleteAction(aksi) {
		oldTgl := normalizeDateOnly(getParamString(ctxParams, "tanggal", "tanggal_kirim"))
		newTgl := normalizeDateOnly(getParamString(incoming, "tanggal", "tanggal_kirim"))
		if oldTgl != "" && newTgl != "" && oldTgl != newTgl {
			return true
		}
	}

	// 3. Cek nomor nota
	oldNoNota := getParamString(ctxParams, "no_nota")
	newNoNota := getParamString(incoming, "no_nota")
	if oldNoNota != "" && newNoNota != "" && !strings.EqualFold(strings.TrimSpace(oldNoNota), strings.TrimSpace(newNoNota)) {
		return true
	}

	// 4. Cek nama pemesan
	oldPemesan := getParamString(ctxParams, "nama_pemesan", "pemesan")
	newPemesan := getParamString(incoming, "nama_pemesan", "pemesan")
	if oldPemesan != "" && newPemesan != "" && NormalizeText(oldPemesan) != NormalizeText(newPemesan) {
		return true
	}

	// 5. Cek resep
	oldResep := getParamString(ctxParams, "resep", "nama_resep")
	newResep := getParamString(incoming, "resep", "nama_resep")
	if oldResep != "" && newResep != "" && normalizeResepIdentity(oldResep, ref) != normalizeResepIdentity(newResep, ref) {
		return true
	}

	// 6. Cek bahan (single-bahan maupun pembelian)
	lText := strings.ToLower(strings.TrimSpace(userText))
	isAdditive := strings.Contains(lText, "tambah ") || strings.Contains(lText, "tambahkan") || strings.Contains(lText, "sekalian")
	oldBahans := extractBahanSetFromParams(ctxParams, ref)
	newBahans := extractBahanSetFromParams(incoming, ref)
	if len(oldBahans) > 0 && len(newBahans) > 0 && !isAdditive {
		overlap := false
		for nb := range newBahans {
			if oldBahans[nb] {
				overlap = true
				break
			}
		}
		if !overlap {
			return true
		}
	}

	// 7. Cek barang untuk aksi single-barang
	switch aksi {
	case "tulis_produksi_matang", "tulis_hapus_produksi_matang", "tulis_barang_rusak", "tulis_hapus_barang_rusak", "tulis_tambah_barang", "tulis_ubah_barang":
		oldBrg := getParamString(ctxParams, "barang", "nama_barang")
		newBrg := getParamString(incoming, "barang", "nama_barang")
		if oldBrg != "" && newBrg != "" && normalizeBarangIdentity(oldBrg, ref) != normalizeBarangIdentity(newBrg, ref) {
			return true
		}
	}

	return false
}

func isNewKasOrPembelianCommand(aksi string, ctxParams, incoming map[string]interface{}, userText string) bool {
	l := strings.ToLower(strings.TrimSpace(userText))
	switch aksi {
	case "tulis_catat_kas":
		oldNom, hasOldNom := getParamFloat(ctxParams, "nominal", "jumlah")
		newNom, hasNewNom := getParamFloat(incoming, "nominal", "jumlah")
		oldKet := NormalizeText(getParamString(ctxParams, "keterangan", "catatan"))
		newKet := NormalizeText(getParamString(incoming, "keterangan", "catatan"))
		oldKat := normalizeKategoriKas(getParamString(ctxParams, "kategori"))
		newKat := normalizeKategoriKas(getParamString(incoming, "kategori"))
		oldJenis := strings.ToUpper(strings.TrimSpace(getParamString(ctxParams, "jenis")))
		newJenis := strings.ToUpper(strings.TrimSpace(getParamString(incoming, "jenis")))

		conflicts := 0
		if hasOldNom && hasNewNom && oldNom != newNom {
			conflicts++
		}
		if oldKet != "" && newKet != "" && oldKet != newKet {
			conflicts++
		}
		if oldKat != "" && newKat != "" && oldKat != newKat {
			conflicts++
		}
		if oldJenis != "" && newJenis != "" && oldJenis != newJenis {
			conflicts++
		}
		// Dua atau lebih field utama berubah sekaligus -> transaksi kas baru
		if conflicts >= 2 {
			return true
		}
		// Memulai kalimat perintah kas baru sambil menyebut nominal/keterangan saat konteks lama sudah memiliki data kas
		startsKasCmd := strings.Contains(l, "catat kas") || strings.Contains(l, "catet kas") ||
			strings.HasPrefix(l, "kas masuk") || strings.HasPrefix(l, "kas keluar") ||
			strings.HasPrefix(l, "kas metu") || strings.HasPrefix(l, "kas mlebu") ||
			strings.HasPrefix(l, "pengeluaran ") || strings.HasPrefix(l, "pemasukan ")
		if startsKasCmd && (hasNewNom || newKet != "") && (hasOldNom || oldKet != "" || getParamString(ctxParams, "tanggal") != "") {
			return true
		}
		// Jika konteks lama sudah lengkap tanggal, dan perintah baru menyebut nominal + keterangan (tanpa tanggal) -> kas baru, jangan warisi tanggal!
		if getParamString(ctxParams, "tanggal") != "" && getParamString(incoming, "tanggal") == "" && hasNewNom && newKet != "" && conflicts >= 1 {
			return true
		}
	case "tulis_catat_pembelian":
		isAdditive := strings.Contains(l, "tambah ") || strings.Contains(l, "tambahkan") || strings.Contains(l, "sekalian")
		startsBeliCmd := strings.Contains(l, "catat pembelian") || strings.Contains(l, "catet pembelian") ||
			strings.HasPrefix(l, "beli ") || strings.HasPrefix(l, "pembelian ") || strings.HasPrefix(l, "belanja ")
		if startsBeliCmd && !isAdditive {
			hasNewItems := false
			if arr, ok := incoming["items"].([]interface{}); ok && len(arr) > 0 {
				hasNewItems = true
			} else if getParamString(incoming, "bahan", "nama_bahan") != "" {
				hasNewItems = true
			}
			if hasNewItems && (getParamString(ctxParams, "tanggal") != "" || ctxParams["items"] != nil) {
				return true
			}
		}
	}
	return false
}

// ShouldMergeWithContext menentukan apakah pesan baru boleh digabung dengan draf/pratinjau aktif.
// Aturan B1-B3: bawaannya adalah permintaan BARU. Gabungkan HANYA jika Gemini mengembalikan lanjutan=true
// DAN kode memastikan target tidak berganti (kecuali koreksi target tegas) serta bukan kas/pembelian baru.
func ShouldMergeWithContext(aksi string, ctxParams, incoming map[string]interface{}, intent *GeminiIntentResult, userText string, ref ReferenceData) (bool, bool) {
	return ShouldMergeWithContextForDraft(aksi, nil, ctxParams, incoming, intent, userText, ref)
}

func draftAwaitsField(draft *DraftPayload, fields ...string) bool {
	if draft == nil {
		return false
	}
	for _, mf := range draft.MissingFields {
		for _, f := range fields {
			if mf == f {
				return true
			}
		}
	}
	return false
}

func looksLikeNewCompleteCommand(text string) bool {
	l := strings.ToLower(strings.TrimSpace(text))
	if l == "" {
		return false
	}
	tokens := strings.Fields(l)
	prefixes := []string{
		"buat nota ", "bikin nota ", "mau buat nota ", "nota ",
		"retur ", "ubah nota ", "edit nota ", "batal nota ", "batalkan nota ", "pulihkan nota ",
		"buat pesanan ", "pesanan ", "ubah pesanan ", "batal pesanan ",
		"catat kas", "catet kas", "kas masuk ", "kas keluar ", "kas metu ", "kas mlebu ",
		"catat pembelian", "catet pembelian", "beli ", "belanja ",
		"stock opname ", "stok opname ", "opname ",
		"produksi masak ", "produksi matang ", "barang rusak ", "pecah barang ",
		"hapus kas ", "hapus pembelian ", "hapus produksi ", "hapus barang rusak ", "hapus pecah ",
		"tutup buku", "berapa ", "lihat ", "cek stok", "cek kas", "export ",
	}
	for _, p := range prefixes {
		if strings.HasPrefix(l, p) {
			// Khusus "nota <NoNota>" saat draf sedang menunggu pilihan nota -> bukan perintah baru bila hanya 2 kata (misal "nota NT/...")
			if p == "nota " && len(tokens) == 2 && strings.Contains(tokens[1], "/") {
				return false
			}
			if len(tokens) >= 3 || strings.HasPrefix(l, "tutup buku") || strings.HasPrefix(l, "cek ") || strings.HasPrefix(l, "berapa ") {
				return true
			}
		}
	}
	return false
}

// isAnsweringAmbiguousDraftChoice mengecek apakah incoming params menjawab pilihan ambigu yang sedang ditunggu draf aktif
// (misal draf menunggu pilihan toko dari "berkah", lalu pengguna menjawab "Bakery Berkah Solo").
func isAnsweringAmbiguousDraftChoice(activeDraft *DraftPayload, incoming map[string]interface{}, userText string) bool {
	if activeDraft == nil || looksLikeNewCompleteCommand(userText) {
		return false
	}
	if len(incoming) == 0 {
		return false
	}
	// Hitung key non-kosong di incoming
	nonEmptyKeys := map[string]bool{}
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
		nonEmptyKeys[k] = true
	}
	if len(nonEmptyKeys) == 0 {
		return false
	}

	// Jika draf sedang menunggu pilihan toko / barang / bahan / resep / pemesan / nota / ID target
	allowedSet := map[string]bool{}
	if draftAwaitsField(activeDraft, "toko") {
		allowedSet["toko"] = true
		allowedSet["nama_toko"] = true
	}
	if draftAwaitsField(activeDraft, "barang") {
		allowedSet["barang"] = true
		allowedSet["nama_barang"] = true
	}
	if draftAwaitsField(activeDraft, "bahan") {
		allowedSet["bahan"] = true
		allowedSet["nama_bahan"] = true
	}
	if draftAwaitsField(activeDraft, "bahan_asal") {
		allowedSet["bahan_asal"] = true
		allowedSet["bahan"] = true
		allowedSet["nama_bahan"] = true
	}
	if draftAwaitsField(activeDraft, "resep") {
		allowedSet["resep"] = true
		allowedSet["nama_resep"] = true
	}
	if draftAwaitsField(activeDraft, "nama_pemesan") {
		allowedSet["nama_pemesan"] = true
		allowedSet["pemesan"] = true
	}
	if draftAwaitsField(activeDraft, "nota", "nota_id") {
		allowedSet["nota_id"] = true
		allowedSet["no_nota"] = true
		allowedSet["toko"] = true
		allowedSet["nama_toko"] = true
		allowedSet["tanggal"] = true
	}
	if draftAwaitsField(activeDraft, "pesanan_id") {
		allowedSet["pesanan_id"] = true
		allowedSet["no_nota"] = true
		allowedSet["nama_pemesan"] = true
		allowedSet["pemesan"] = true
	}
	if draftAwaitsField(activeDraft, "pembelian_id", "kas_id", "masak_id", "matang_id", "rusak_id", "pecah_id") {
		for _, k := range []string{"pembelian_id", "kas_id", "masak_id", "matang_id", "rusak_id", "pecah_id", "id"} {
			allowedSet[k] = true
		}
	}
	if activeDraft.ChoiceKey == "items" || activeDraft.ChoiceKey == "hasil" {
		allowedSet["items"] = true
		allowedSet["hasil"] = true
		allowedSet["barang"] = true
		allowedSet["nama_barang"] = true
		allowedSet["bahan"] = true
		allowedSet["nama_bahan"] = true
		allowedSet["bahan_hasil"] = true
	}
	if len(allowedSet) == 0 {
		return false
	}

	// Semua key di incoming harus termasuk dalam field yang sedang ditunggu (bukan perintah baru yang membawa tanggal/items/nominal baru!)
	for k := range nonEmptyKeys {
		if !allowedSet[k] {
			return false
		}
	}
	return true
}

func ShouldMergeWithContextForDraft(aksi string, activeDraft *DraftPayload, ctxParams, incoming map[string]interface{}, intent *GeminiIntentResult, userText string, ref ReferenceData) (bool, bool) {
	if intent == nil {
		return false, false
	}
	// Perbaikan 3: bila draf sedang menunggu pilihan ambigu (toko/barang/bahan/resep/pemesan/nota)
	// dan pengguna menjawab dengan teks/suara yang hanya mengisi pilihan tersebut (bukan perintah lengkap baru),
	// gabungkan ke draf agar tanggal, items, dan isian lain tetap utuh!
	if activeDraft != nil && isAnsweringAmbiguousDraftChoice(activeDraft, incoming, userText) {
		return true, false
	}

	if !intent.Lanjutan {
		return false, false
	}
	explicitTargetCorr := intent.KoreksiTarget || isExplicitTargetCorrectionPhrase(userText)

	if hasTargetChanged(aksi, ctxParams, incoming, userText, ref) {
		if explicitTargetCorr {
			return true, true
		}
		return false, false
	}

	if !explicitTargetCorr && isNewKasOrPembelianCommand(aksi, ctxParams, incoming, userText) {
		return false, false
	}

	return true, explicitTargetCorr
}

func stripConflictingOldIDs(aksi string, ctxParams, params map[string]interface{}, ref ReferenceData) {
	if ctxParams == nil || params == nil {
		return
	}
	changed := hasTargetChanged(aksi, ctxParams, params, "", ref)
	if oldID, ok := getParamInt(ctxParams, "nota_id"); ok && oldID > 0 {
		if curID, ok2 := getParamInt(params, "nota_id"); ok2 && curID == oldID {
			if changed || getParamString(params, "toko", "nama_toko", "no_nota", "tanggal", "tanggal_kirim") != "" {
				delete(params, "nota_id")
				delete(params, "id")
			}
		}
	}
	if oldNo := getParamString(ctxParams, "no_nota"); oldNo != "" && changed {
		if curNo := getParamString(params, "no_nota"); curNo != "" && strings.EqualFold(oldNo, curNo) {
			delete(params, "no_nota")
		}
	}
	if oldID, ok := getParamInt(ctxParams, "pesanan_id"); ok && oldID > 0 {
		if curID, ok2 := getParamInt(params, "pesanan_id"); ok2 && curID == oldID {
			if changed || getParamString(params, "nama_pemesan", "pemesan", "no_nota", "tanggal", "tanggal_kirim") != "" {
				delete(params, "pesanan_id")
				delete(params, "id")
			}
		}
	}
	for _, k := range []string{"pembelian_id", "kas_id", "masak_id", "matang_id", "rusak_id", "pecah_id"} {
		if oldID, ok := getParamInt(ctxParams, k); ok && oldID > 0 {
			if curID, ok2 := getParamInt(params, k); ok2 && curID == oldID {
				if changed {
					delete(params, k)
					delete(params, "id")
				}
			}
		}
	}
}

var (
	removeSuffixRegex = regexp.MustCompile(`(?i)^(?:yang\s+)?(.+?)\s+(?:tidak\s+jadi|gak\s+jadi|ga\s+jadi|ndak\s+jadi|nggak\s+jadi|batal|dibatalkan|dihapus|dicoret|skip|diskip|tidak\s+usah|gak\s+usah|ga\s+usah)$`)
	removePrefixRegex = regexp.MustCompile(`(?i)^(?:hapus|hilangkan|coret|buang|batalkan|batalin|cancel|gak\s+usah|ga\s+usah|tidak\s+usah|nggak\s+usah|tanpa)\s+(.+?)(?:\s+saja|\s+aja)?$`)
)

func extractRemovedItemNames(userText string) []string {
	t := strings.TrimSpace(userText)
	if t == "" || IsCancelPhrase(t) {
		return nil
	}
	// Pisahkan per koma / "dan" untuk mendukung beberapa item sekaligus
	parts := regexp.MustCompile(`(?i)\s*(?:,|;|\bdan\b)\s*`).Split(t, -1)
	var out []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		var cand string
		if m := removeSuffixRegex.FindStringSubmatch(p); len(m) == 2 {
			cand = strings.TrimSpace(m[1])
		} else if m := removePrefixRegex.FindStringSubmatch(p); len(m) == 2 {
			cand = strings.TrimSpace(m[1])
		}
		if cand == "" {
			continue
		}
		cand = strings.TrimSpace(regexp.MustCompile(`(?i)^(?:item|barang|bahan|untuk|yang)\s+`).ReplaceAllString(cand, ""))
		if cand != "" && !strings.EqualFold(cand, "semua") && !strings.EqualFold(cand, "semuanya") {
			out = append(out, cand)
		}
	}
	return out
}

func isItemRemovalRequest(aksi string, m map[string]interface{}) bool {
	if v, ok := getParamBool(m, "hapus", "batal", "remove", "delete"); ok && v {
		return true
	}
	st := strings.ToLower(strings.TrimSpace(getParamString(m, "status", "aksi")))
	if st == "hapus" || st == "batal" || st == "remove" || st == "delete" {
		return true
	}
	if isCreateItemAction(aksi) {
		if k, ok := getParamInt(m, "banyak_kirim", "qty_kirim"); ok && k == 0 {
			if r, hasR := getParamInt(m, "banyak_retur", "qty_retur", "retur"); !hasR || r == 0 {
				return true
			}
		}
		if b, ok := getParamInt(m, "banyak"); ok && b == 0 {
			return true
		}
		if q, ok := getParamFloat(m, "qty", "jumlah", "qty_hasil"); ok && q == 0 {
			return true
		}
	}
	return false
}

func itemRawName(m map[string]interface{}) string {
	if s := getParamString(m, "barang", "nama_barang", "nama_barang_bebas", "nama"); s != "" {
		return s
	}
	return getParamString(m, "bahan", "nama_bahan", "bahan_hasil")
}

func resolveItemRef(m map[string]interface{}, ref ReferenceData) (kind string, id uint, hasID bool, rawName string) {
	if name := getParamString(m, "barang", "nama_barang", "nama_barang_bebas", "nama"); name != "" {
		if hit, _ := matchBarangFromRef(name, ref); hit != nil {
			return "barang", hit.ID, true, name
		}
		return "barang", 0, false, name
	}
	if name := getParamString(m, "bahan", "nama_bahan", "bahan_hasil"); name != "" {
		if hit, _ := matchBahanFromRef(name, ref); hit != nil {
			return "bahan", hit.ID, true, name
		}
		return "bahan", 0, false, name
	}
	return "", 0, false, ""
}

func resolveQueryRef(kind string, query string, ref ReferenceData) (id uint, hasID bool) {
	qNorm := NormalizeText(query)
	if qNorm == "" {
		return 0, false
	}
	qAlt := strings.TrimSuffix(qNorm, "nya")

	tryBarang := func() (uint, bool) {
		if hit, _ := matchBarangFromRef(query, ref); hit != nil {
			return hit.ID, true
		}
		if qAlt != "" && qAlt != qNorm {
			if hit, _ := matchBarangFromRef(qAlt, ref); hit != nil {
				return hit.ID, true
			}
		}
		return 0, false
	}
	tryBahan := func() (uint, bool) {
		if hit, _ := matchBahanFromRef(query, ref); hit != nil {
			return hit.ID, true
		}
		if qAlt != "" && qAlt != qNorm {
			if hit, _ := matchBahanFromRef(qAlt, ref); hit != nil {
				return hit.ID, true
			}
		}
		return 0, false
	}

	switch kind {
	case "barang":
		return tryBarang()
	case "bahan":
		return tryBahan()
	default:
		if id, ok := tryBarang(); ok {
			return id, true
		}
		return tryBahan()
	}
}

// itemMatchLevel mengembalikan:
// 2 = cocok persis (ID master sama atau nama ternormalisasi persis sama)
// 1 = cadangan substring (HANYA jika tidak keduanya cocok ke master dengan ID berbeda)
// 0 = tidak cocok (termasuk jika keduanya cocok ke master namun ID berbeda!)
func itemMatchLevel(m map[string]interface{}, query string, ref ReferenceData) int {
	qNorm := NormalizeText(query)
	if qNorm == "" {
		return 0
	}
	qAlt := strings.TrimSuffix(qNorm, "nya")

	kind, eID, eHasID, eRaw := resolveItemRef(m, ref)
	eNorm := NormalizeText(eRaw)
	if eNorm == "" {
		return 0
	}

	qID, qHasID := resolveQueryRef(kind, query, ref)
	if eHasID && qHasID {
		if eID == qID {
			return 2
		}
		// Keduanya cocok ke master dan ID-nya berbeda -> item BERBEDA! Jangan lanjut ke substring!
		return 0
	}

	if eNorm == qNorm || (qAlt != "" && len(qAlt) >= 2 && eNorm == qAlt) {
		return 2
	}

	// Cadangan substring: hanya jika nama item di daftar mengandung query (misal "roti keju" mengandung "keju")
	if strings.Contains(eNorm, qNorm) {
		return 1
	}
	if qAlt != "" && len(qAlt) >= 3 && strings.Contains(eNorm, qAlt) {
		return 1
	}
	return 0
}

// findMatchingItemIndex mencari di SELURUH daftar:
// 1) ID/nama persis sama dulu (level 2).
// 2) Substring hanya cadangan jika level 2 nol, dan hanya jika TEPAT SATU item cocok.
// Jika >1 item cocok, kembalikan (-1, daftar indeks ambigu) agar ditanyakan ke pengguna.
func findMatchingItemIndex(out []interface{}, query string, ref ReferenceData) (int, []int) {
	var exactIdxs []int
	var subIdxs []int
	for idx, el := range out {
		om, ok := el.(map[string]interface{})
		if !ok {
			continue
		}
		lvl := itemMatchLevel(om, query, ref)
		if lvl == 2 {
			exactIdxs = append(exactIdxs, idx)
		} else if lvl == 1 {
			subIdxs = append(subIdxs, idx)
		}
	}
	if len(exactIdxs) == 1 {
		return exactIdxs[0], nil
	}
	if len(exactIdxs) > 1 {
		return -1, exactIdxs
	}
	if len(subIdxs) == 1 {
		return subIdxs[0], nil
	}
	if len(subIdxs) > 1 {
		return -1, subIdxs
	}
	return -1, nil
}

func itemMatchesQueryName(m map[string]interface{}, query string, ref ReferenceData) bool {
	return itemMatchLevel(m, query, ref) > 0
}

func itemsMatchInList(existingMap, incomingMap map[string]interface{}, ref ReferenceData) bool {
	incName := itemRawName(incomingMap)
	if incName == "" {
		return false
	}
	return itemMatchLevel(existingMap, incName, ref) > 0
}

func removeItemsByNamesWithResult(arr []interface{}, names []string, ref ReferenceData) ([]interface{}, string, []int) {
	if len(arr) == 0 || len(names) == 0 {
		return arr, "", nil
	}
	out := make([]interface{}, 0, len(arr))
	for _, el := range arr {
		if m, ok := el.(map[string]interface{}); ok {
			out = append(out, cloneParams(m))
		} else {
			out = append(out, el)
		}
	}
	for _, nm := range names {
		idx, amb := findMatchingItemIndex(out, nm, ref)
		if len(amb) > 1 {
			return arr, nm, amb
		}
		if idx >= 0 {
			out = append(out[:idx], out[idx+1:]...)
		}
	}
	return out, "", nil
}

func removeItemsByNames(arr []interface{}, names []string, ref ReferenceData) []interface{} {
	out, _, _ := removeItemsByNamesWithResult(arr, names, ref)
	return out
}

type MergeCorrectionResult struct {
	Params         map[string]interface{}
	Ambiguous      bool
	AmbiguousMsg   string
	AmbiguousBtns  []TombolPilihan
	AmbiguousPatch map[string]interface{}
	AmbiguousRem   bool
	TargetKey      string
}

func buildAmbiguousItemCorrectionResult(base map[string]interface{}, targetKey string, arr []interface{}, query string, ambIdxs []int, patch map[string]interface{}, isRemove bool) MergeCorrectionResult {
	btns := make([]TombolPilihan, 0, len(ambIdxs))
	var names []string
	for _, idx := range ambIdxs {
		if idx >= 0 && idx < len(arr) {
			if om, ok := arr[idx].(map[string]interface{}); ok {
				nm := itemRawName(om)
				if nm == "" {
					nm = fmt.Sprintf("Item #%d", idx+1)
				}
				names = append(names, nm)
				btns = append(btns, TombolPilihan{
					Label: nm,
					Nilai: fmt.Sprintf("koreksi_item:%d", idx),
				})
			}
		}
	}
	verb := "diubah"
	if isRemove {
		verb = "dihapus"
	}
	msg := fmt.Sprintf("Ada beberapa item yang cocok dengan '%s' pada daftar (%s). Maksudnya item yang mana yang ingin %s?", query, strings.Join(names, ", "), verb)
	return MergeCorrectionResult{
		Params:         cloneParams(base),
		Ambiguous:      true,
		AmbiguousMsg:   msg,
		AmbiguousBtns:  btns,
		AmbiguousPatch: cloneParams(patch),
		AmbiguousRem:   isRemove,
		TargetKey:      targetKey,
	}
}

// MergeCorrectionParamsWithText menggabungkan koreksi (termasuk hapus item & koreksi target tegas) ke parameter konteks aktif.
func MergeCorrectionParamsWithText(aksi string, base, incoming map[string]interface{}, userText string, ref ReferenceData, explicitTargetCorr bool) map[string]interface{} {
	res := MergeCorrectionWithResult(aksi, nil, base, incoming, userText, ref, explicitTargetCorr)
	return res.Params
}

func MergeCorrectionWithResult(aksi string, activeDraft *DraftPayload, base, incoming map[string]interface{}, userText string, ref ReferenceData, explicitTargetCorr bool) MergeCorrectionResult {
	merged := cloneParams(base)

	// Perbaikan 3: jika draf sedang menunggu pilihan item ambigu pada index spesifik (ChoiceKey + ChoiceIndex)
	if activeDraft != nil && (activeDraft.ChoiceKey == "items" || activeDraft.ChoiceKey == "hasil") && activeDraft.ChoiceField != "" {
		if arr, ok := merged[activeDraft.ChoiceKey].([]interface{}); ok && activeDraft.ChoiceIndex >= 0 && activeDraft.ChoiceIndex < len(arr) {
			chosen := getParamString(incoming, activeDraft.ChoiceField, "barang", "nama_barang", "bahan", "nama_bahan", "bahan_hasil")
			if chosen == "" {
				if incArr, ok2 := incoming[activeDraft.ChoiceKey].([]interface{}); ok2 && len(incArr) == 1 {
					if m, ok3 := incArr[0].(map[string]interface{}); ok3 {
						chosen = itemRawName(m)
					}
				}
			}
			if chosen != "" {
				if itemMap, ok2 := arr[activeDraft.ChoiceIndex].(map[string]interface{}); ok2 {
					itemMap[activeDraft.ChoiceField] = chosen
					arr[activeDraft.ChoiceIndex] = itemMap
					merged[activeDraft.ChoiceKey] = arr
					return MergeCorrectionResult{Params: merged}
				}
			}
		}
	}

	// Aturan B2: koreksi target tegas pada aksi ubah/batal/hapus wajib mencari ulang ID target!
	if explicitTargetCorr && isModifyOrDeleteAction(aksi) {
		for _, k := range []string{"nota_id", "pesanan_id", "pembelian_id", "kas_id", "masak_id", "matang_id", "rusak_id", "pecah_id", "id"} {
			delete(merged, k)
		}
		if getParamString(incoming, "toko", "nama_toko", "nama_pemesan", "pemesan") != "" && getParamString(incoming, "no_nota") == "" {
			delete(merged, "no_nota")
		}
		if getParamString(incoming, "no_nota") != "" && getParamString(incoming, "toko", "nama_toko") == "" {
			delete(merged, "toko")
			delete(merged, "nama_toko")
		}
	}

	var explicitRemovals []string
	if rawRem, ok := incoming["hapus_items"].([]interface{}); ok {
		for _, el := range rawRem {
			if s, ok := el.(string); ok && strings.TrimSpace(s) != "" {
				explicitRemovals = append(explicitRemovals, s)
			} else if m, ok := el.(map[string]interface{}); ok {
				if nm := itemRawName(m); nm != "" {
					explicitRemovals = append(explicitRemovals, nm)
				}
			}
		}
	}
	if rawRem, ok := incoming["remove_items"].([]interface{}); ok {
		for _, el := range rawRem {
			if s, ok := el.(string); ok && strings.TrimSpace(s) != "" {
				explicitRemovals = append(explicitRemovals, s)
			}
		}
	}

	hadExplicitRemoval := len(explicitRemovals) > 0

	for k, v := range incoming {
		if k == "hapus_items" || k == "remove_items" {
			continue
		}
		if v == nil {
			continue
		}
		if s, ok := v.(string); ok && strings.TrimSpace(s) == "" {
			continue
		}
		if k == "items" || k == "details" || k == "hasil" {
			incArr, ok := v.([]interface{})
			if !ok {
				continue
			}
			targetKey := k
			if _, exists := merged[targetKey]; !exists {
				if _, hasItems := merged["items"]; hasItems {
					targetKey = "items"
				} else if _, hasHasil := merged["hasil"]; hasHasil {
					targetKey = "hasil"
				}
			}
			baseArr, _ := merged[targetKey].([]interface{})
			if len(incArr) == 0 {
				continue
			}
			if len(baseArr) == 0 {
				cleaned := make([]interface{}, 0, len(incArr))
				for _, el := range incArr {
					if m, ok := el.(map[string]interface{}); ok {
						if isItemRemovalRequest(aksi, m) {
							hadExplicitRemoval = true
						} else {
							cleaned = append(cleaned, cloneParams(m))
						}
					}
				}
				merged[targetKey] = cleaned
				continue
			}
			newSlice, didRem, ambQuery, ambIdxs, ambPatch, ambRem := mergeItemSlicesWithResult(aksi, baseArr, incArr, ref)
			if len(ambIdxs) > 1 {
				return buildAmbiguousItemCorrectionResult(base, targetKey, baseArr, ambQuery, ambIdxs, ambPatch, ambRem)
			}
			if didRem {
				hadExplicitRemoval = true
			}
			merged[targetKey] = newSlice
			continue
		}
		merged[k] = v
	}

	// Terapkan hapus_items / remove_items eksplisit dari Gemini
	if len(explicitRemovals) > 0 {
		for _, key := range []string{"items", "details", "hasil"} {
			if arr, ok := merged[key].([]interface{}); ok && len(arr) > 0 {
				newArr, ambQ, ambIdxs := removeItemsByNamesWithResult(arr, explicitRemovals, ref)
				if len(ambIdxs) > 1 {
					return buildAmbiguousItemCorrectionResult(base, key, arr, ambQ, ambIdxs, nil, true)
				}
				merged[key] = newArr
			}
		}
	}

	// Cadangan dari frasa teks ("keju tidak jadi"): HANYA jika Gemini belum mengirim hapus:true / hapus_items
	// sehingga 1 permintaan hapus tidak pernah menghapus 2 item berbeda!
	if !hadExplicitRemoval {
		textRemovals := extractRemovedItemNames(userText)
		if len(textRemovals) > 0 {
			for _, key := range []string{"items", "details", "hasil"} {
				if arr, ok := merged[key].([]interface{}); ok && len(arr) > 0 {
					newArr, ambQ, ambIdxs := removeItemsByNamesWithResult(arr, textRemovals, ref)
					if len(ambIdxs) > 1 {
						return buildAmbiguousItemCorrectionResult(base, key, arr, ambQ, ambIdxs, nil, true)
					}
					merged[key] = newArr
				}
			}
		}
	}

	return MergeCorrectionResult{Params: merged}
}

func itemCanonicalKey(m map[string]interface{}, ref ReferenceData) string {
	if name := getParamString(m, "barang", "nama_barang", "nama_barang_bebas", "nama"); name != "" {
		if hit, _ := matchBarangFromRef(name, ref); hit != nil {
			return "barang:" + strconv.Itoa(int(hit.ID))
		}
		return "barang:" + NormalizeText(name)
	}
	if name := getParamString(m, "bahan", "nama_bahan", "bahan_hasil"); name != "" {
		if hit, _ := matchBahanFromRef(name, ref); hit != nil {
			return "bahan:" + strconv.Itoa(int(hit.ID))
		}
		return "bahan:" + NormalizeText(name)
	}
	return ""
}

func mergeItemSlices(aksi string, baseArr, incArr []interface{}, ref ReferenceData) []interface{} {
	out, _, _, _, _, _ := mergeItemSlicesWithResult(aksi, baseArr, incArr, ref)
	return out
}

func mergeItemSlicesWithResult(aksi string, baseArr, incArr []interface{}, ref ReferenceData) (out []interface{}, hadRemoval bool, ambQuery string, ambIdxs []int, ambPatch map[string]interface{}, ambRem bool) {
	out = make([]interface{}, 0, len(baseArr)+len(incArr))
	for _, bEl := range baseArr {
		if bm, ok := bEl.(map[string]interface{}); ok {
			out = append(out, cloneParams(bm))
		}
	}

	for _, iEl := range incArr {
		im, ok := iEl.(map[string]interface{})
		if !ok {
			continue
		}
		removing := isItemRemovalRequest(aksi, im)
		if removing {
			hadRemoval = true
		}

		queryName := itemRawName(im)
		matchedIdx, amb := findMatchingItemIndex(out, queryName, ref)
		if len(amb) > 1 {
			return baseArr, hadRemoval, queryName, amb, im, removing
		}

		if removing {
			if matchedIdx >= 0 {
				out = append(out[:matchedIdx], out[matchedIdx+1:]...)
			}
			continue
		}

		if matchedIdx >= 0 {
			existing := out[matchedIdx].(map[string]interface{})
			for fk, fv := range im {
				if fv == nil || fk == "hapus" || fk == "batal" || fk == "remove" || fk == "delete" {
					continue
				}
				if s, ok := fv.(string); ok && strings.TrimSpace(s) == "" {
					continue
				}
				// Jangan timpa nama barang/bahan yang sudah lengkap dengan alias pendek (misal "Roti Keju" jangan ditimpa "keju")
				if fk == "barang" || fk == "nama_barang" || fk == "bahan" || fk == "nama_bahan" || fk == "bahan_hasil" {
					if oldS, ok1 := existing[fk].(string); ok1 && oldS != "" {
						if newS, ok2 := fv.(string); ok2 && strings.Contains(NormalizeText(oldS), NormalizeText(newS)) && len(NormalizeText(oldS)) > len(NormalizeText(newS)) {
							continue
						}
					}
				}
				existing[fk] = fv
			}
			out[matchedIdx] = existing
		} else {
			out = append(out, cloneParams(im))
		}
	}
	return out, hadRemoval, "", nil, nil, false
}

var dateRegex = regexp.MustCompile(`\b(20\d{2}-\d{2}-\d{2})\b`)

func IsCancelPhrase(text string) bool {
	l := strings.ToLower(CleanCommandTranscript(text))
	switch l {
	case "batal", "batalkan", "cancel", "gak jadi", "ga jadi", "tidak jadi", "ndak jadi", "urung":
		return true
	}
	return false
}

func lookupRefNameByID(field string, id uint, ref ReferenceData) string {
	switch field {
	case "toko":
		for _, t := range ref.Tokos {
			if t.ID == id {
				return t.NamaToko
			}
		}
	case "barang":
		for _, b := range ref.Barangs {
			if b.ID == id {
				return b.NamaBarang
			}
		}
	case "bahan", "bahan_asal", "bahan_hasil":
		for _, b := range ref.Bahans {
			if b.ID == id {
				return b.NamaBahan
			}
		}
	case "resep":
		for _, r := range ref.Reseps {
			if r.ID == id {
				return r.NamaResep
			}
		}
	}
	return ""
}

// TryQuickMergeDraft menggabungkan jawaban cepat (tombol cepat / pilihan berbasis ID / pilihan item) ke draf aktif.
func TryQuickMergeDraft(draft *DraftPayload, text string, ref ReferenceData) (map[string]interface{}, bool) {
	t := CleanCommandTranscriptWithRef(text, ref)
	l := strings.ToLower(t)
	if strings.Contains(l, "tanggal lain") {
		return nil, false
	}

	merged := cloneParams(draft.Params)

	// Perbaikan 4: Jawaban hari saja (misal "20" atau "tanggal 20") untuk draf bulan-saja (PendingMonthYear="2026-11")
	if draft.PendingMonthYear != "" {
		if ymY, ymM, _, _, okYM := parseYMDLenient(draft.PendingMonthYear); okYM {
			dayCand := strings.TrimSpace(t)
			dayCand = strings.TrimSpace(regexp.MustCompile(`(?i)^(?:tanggal|tgl\.?)\s+`).ReplaceAllString(dayCand, ""))
			if dayNum, err := strconv.Atoi(dayCand); err == nil && dayNum >= 1 && dayNum <= 31 {
				if isValidCalendarDate(ymY, ymM, dayNum) {
					fullDate := formatYMD(ymY, ymM, dayNum)
					field := draft.PendingMonthField
					if field == "" {
						field = "tanggal"
					}
					merged[field] = fullDate
					if field == "tanggal_kirim" {
						merged["tanggal"] = fullDate
					} else if field == "tanggal" {
						merged["tanggal_kirim"] = fullDate
					}
					return merged, true
				}
			}
		}
	}

	// Perbaikan 3: Pilihan item koreksi ambigu (misal "keju 10 saja" saat ada 2 barang keju): "koreksi_item:<idx>"
	if strings.HasPrefix(t, "koreksi_item:") {
		idxStr := strings.TrimSpace(strings.TrimPrefix(t, "koreksi_item:"))
		if idx, err := strconv.Atoi(idxStr); err == nil && idx >= 0 {
			key := draft.ChoiceField
			if key == "" {
				key = "items"
			}
			if arr, ok := merged[key].([]interface{}); ok && idx < len(arr) {
				if draft.PendingItemRemove {
					arr = append(arr[:idx], arr[idx+1:]...)
					merged[key] = arr
					return merged, true
				}
				if existing, ok2 := arr[idx].(map[string]interface{}); ok2 {
					for fk, fv := range draft.PendingItemPatch {
						if fv == nil || fk == "hapus" || fk == "batal" || fk == "remove" || fk == "delete" {
							continue
						}
						if s, okS := fv.(string); okS && strings.TrimSpace(s) == "" {
							continue
						}
						if fk == "barang" || fk == "nama_barang" || fk == "bahan" || fk == "nama_bahan" || fk == "bahan_hasil" {
							continue
						}
						existing[fk] = fv
					}
					arr[idx] = existing
					merged[key] = arr
					return merged, true
				}
			}
		}
		return nil, false
	}

	// Perbaikan #4: Pilihan item ambigu pada index spesifik: "pilih_item:<idx>:<entity_id>"
	if strings.HasPrefix(t, "pilih_item:") {
		parts := strings.Split(strings.TrimPrefix(t, "pilih_item:"), ":")
		if len(parts) == 2 {
			idx, err1 := strconv.Atoi(parts[0])
			entID, err2 := strconv.Atoi(parts[1])
			if err1 == nil && err2 == nil && idx >= 0 && entID > 0 {
				field := draft.ChoiceField
				if field == "" {
					field = "bahan"
				}
				key := draft.ChoiceKey
				if key == "" {
					key = "items"
				}
				name := lookupRefNameByID(field, uint(entID), ref)
				if name != "" {
					if arr, ok := merged[key].([]interface{}); ok && idx < len(arr) {
						if itemMap, ok := arr[idx].(map[string]interface{}); ok {
							itemMap[field] = name
							arr[idx] = itemMap
							merged[key] = arr
							return merged, true
						}
					}
					// Fallback single-item shorthand
					merged[field] = name
					return merged, true
				}
			}
		}
		return nil, false
	}

	// Perbaikan #5: Pilihan jenis harga pembelian pada index spesifik: "harga_item:<idx>:total|satuan"
	if strings.HasPrefix(t, "harga_item:") {
		parts := strings.Split(strings.TrimPrefix(t, "harga_item:"), ":")
		if len(parts) == 2 {
			idx, err := strconv.Atoi(parts[0])
			mode := strings.ToLower(strings.TrimSpace(parts[1]))
			if err == nil && idx >= 0 && (mode == "total" || mode == "satuan") {
				if arr, ok := merged["items"].([]interface{}); ok && idx < len(arr) {
					if itemMap, ok := arr[idx].(map[string]interface{}); ok {
						itemMap["jenis_harga"] = mode
						arr[idx] = itemMap
						merged["items"] = arr
						return merged, true
					}
				}
				merged["jenis_harga"] = mode
				return merged, true
			}
		}
		return nil, false
	}

	// Pilihan berbasis ID (Perbaikan #8 — callback_data pendek dan aman UTF-8)
	out := map[string]interface{}{}
	matched := false

	switch {
	case strings.HasPrefix(t, "toko_id:"):
		if id, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(t, "toko_id:"))); err == nil && id > 0 {
			if name := lookupRefNameByID("toko", uint(id), ref); name != "" {
				out["toko"] = name
				matched = true
			}
		}
	case strings.HasPrefix(t, "barang_id:"):
		if id, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(t, "barang_id:"))); err == nil && id > 0 {
			if name := lookupRefNameByID("barang", uint(id), ref); name != "" {
				out["barang"] = name
				matched = true
			}
		}
	case strings.HasPrefix(t, "bahan_id:"):
		if id, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(t, "bahan_id:"))); err == nil && id > 0 {
			if name := lookupRefNameByID("bahan", uint(id), ref); name != "" {
				out["bahan"] = name
				matched = true
			}
		}
	case strings.HasPrefix(t, "bahan_asal_id:"):
		if id, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(t, "bahan_asal_id:"))); err == nil && id > 0 {
			if name := lookupRefNameByID("bahan_asal", uint(id), ref); name != "" {
				out["bahan_asal"] = name
				matched = true
			}
		}
	case strings.HasPrefix(t, "resep_id:"):
		if id, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(t, "resep_id:"))); err == nil && id > 0 {
			if name := lookupRefNameByID("resep", uint(id), ref); name != "" {
				out["resep"] = name
				matched = true
			}
		}
	case strings.HasPrefix(t, "toko:"):
		out["toko"] = strings.TrimSpace(strings.TrimPrefix(t, "toko:"))
		matched = true
	case strings.HasPrefix(t, "bahan:"):
		out["bahan"] = strings.TrimSpace(strings.TrimPrefix(t, "bahan:"))
		matched = true
	case strings.HasPrefix(t, "barang:"):
		out["barang"] = strings.TrimSpace(strings.TrimPrefix(t, "barang:"))
		matched = true
	case strings.HasPrefix(t, "nota_id:"):
		out["nota_id"] = strings.TrimSpace(strings.TrimPrefix(t, "nota_id:"))
		matched = true
	case strings.HasPrefix(t, "pesanan_id:"):
		out["pesanan_id"] = strings.TrimSpace(strings.TrimPrefix(t, "pesanan_id:"))
		matched = true
	case strings.HasPrefix(t, "kas_id:"):
		out["kas_id"] = strings.TrimSpace(strings.TrimPrefix(t, "kas_id:"))
		matched = true
	case strings.HasPrefix(t, "pembelian_id:"):
		out["pembelian_id"] = strings.TrimSpace(strings.TrimPrefix(t, "pembelian_id:"))
		matched = true
	case strings.HasPrefix(t, "masak_id:"):
		out["masak_id"] = strings.TrimSpace(strings.TrimPrefix(t, "masak_id:"))
		matched = true
	case strings.HasPrefix(t, "matang_id:"):
		out["matang_id"] = strings.TrimSpace(strings.TrimPrefix(t, "matang_id:"))
		matched = true
	case strings.HasPrefix(t, "rusak_id:"):
		out["rusak_id"] = strings.TrimSpace(strings.TrimPrefix(t, "rusak_id:"))
		matched = true
	case strings.HasPrefix(t, "pecah_id:"):
		out["pecah_id"] = strings.TrimSpace(strings.TrimPrefix(t, "pecah_id:"))
		matched = true
	}

	// Cek apakah sedang menunggu tanggal_lunas
	waitingTglLunas := false
	for _, mf := range draft.MissingFields {
		if mf == "tanggal_lunas" {
			waitingTglLunas = true
			break
		}
	}

	if !matched {
		if strings.HasPrefix(l, "tanggal_lunas ") {
			if m := dateRegex.FindStringSubmatch(t); len(m) == 2 {
				out["tanggal_lunas"] = m[1]
				matched = true
			}
		} else if m := dateRegex.FindStringSubmatch(t); len(m) == 2 && (strings.HasPrefix(l, "tanggal ") || l == m[1] || strings.HasPrefix(l, "hari ini") || strings.HasPrefix(l, "kemarin")) {
			if waitingTglLunas {
				out["tanggal_lunas"] = m[1]
			} else {
				out["tanggal"] = m[1]
				out["tanggal_kirim"] = m[1]
				out["bulan"] = m[1]
			}
			matched = true
		} else if l == "hari ini" || l == "saiki" || l == "dina iki" {
			// Perbaikan #1: "mau" TIDAK lagi dianggap sebagai hari ini!
			d := TodayWIB()
			if waitingTglLunas {
				out["tanggal_lunas"] = d
			} else {
				out["tanggal"] = d
				out["tanggal_kirim"] = d
				out["bulan"] = d
			}
			matched = true
		} else if l == "kemarin" || l == "wingi" {
			d := YesterdayWIB()
			if waitingTglLunas {
				out["tanggal_lunas"] = d
			} else {
				out["tanggal"] = d
				out["tanggal_kirim"] = d
				out["bulan"] = d
			}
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
		} else if draft.ChoiceField == "jenis_harga" && (l == "total" || l == "total semua" || l == "semuanya" || l == "per satuan" || strings.HasPrefix(l, "per ")) {
			mode := "total"
			if l == "per satuan" || strings.HasPrefix(l, "per ") {
				mode = "satuan"
			}
			if arr, ok := merged["items"].([]interface{}); ok && draft.ChoiceIndex < len(arr) {
				if itemMap, ok := arr[draft.ChoiceIndex].(map[string]interface{}); ok {
					itemMap["jenis_harga"] = mode
					arr[draft.ChoiceIndex] = itemMap
					merged["items"] = arr
					return merged, true
				}
			}
			out["jenis_harga"] = mode
			matched = true
		}
	}

	if !matched {
		// Perbaikan 3: menjawab pilihan ambigu lewat ketikan/suara (cocokkan terhadap ChoiceOptions draf)
		if matchedNilai, okChoice := matchDraftChoiceByText(draft, t, ref); okChoice {
			return TryQuickMergeDraft(draft, matchedNilai, ref)
		}
		return nil, false
	}
	return MergeDraftParams(merged, out), true
}

func isEntityChoiceNilai(nilai string) bool {
	prefixes := []string{
		"toko_id:", "barang_id:", "bahan_id:", "bahan_asal_id:", "resep_id:",
		"pilih_item:", "koreksi_item:", "harga_item:",
		"toko:", "barang:", "bahan:",
		"nota_id:", "pesanan_id:", "pembelian_id:", "kas_id:",
		"masak_id:", "matang_id:", "rusak_id:", "pecah_id:",
	}
	for _, p := range prefixes {
		if strings.HasPrefix(nilai, p) {
			return true
		}
	}
	return false
}

var choiceReplyPrefixRegex = regexp.MustCompile(`(?i)^(?:yang|pilih|toko|barang|bahan|resep|nota|pesanan|maksudnya|maksud\s+saya|nomor|no\.?)\s+`)

// matchDraftChoiceByText mencocokkan jawaban ketikan/suara pengguna dengan salah satu pilihan ambigu yang sedang ditunggu draf.
func matchDraftChoiceByText(draft *DraftPayload, text string, ref ReferenceData) (string, bool) {
	if draft == nil || len(draft.ChoiceOptions) == 0 {
		return "", false
	}
	if looksLikeNewCompleteCommand(text) {
		return "", false
	}
	raw := strings.TrimSpace(text)
	if raw == "" {
		return "", false
	}

	var opts []TombolPilihan
	for _, o := range draft.ChoiceOptions {
		if isEntityChoiceNilai(o.Nilai) {
			opts = append(opts, o)
		}
	}
	if len(opts) == 0 {
		return "", false
	}

	// Cek ordinal: "1", "2", "pertama", "kedua", "nomor 1", "yang pertama"
	lRaw := strings.ToLower(raw)
	switch lRaw {
	case "1", "pertama", "yang pertama", "nomor 1", "no 1", "pilihan 1":
		if len(opts) >= 1 {
			return opts[0].Nilai, true
		}
	case "2", "kedua", "yang kedua", "nomor 2", "no 2", "pilihan 2":
		if len(opts) >= 2 {
			return opts[1].Nilai, true
		}
	case "3", "ketiga", "yang ketiga", "nomor 3", "no 3", "pilihan 3":
		if len(opts) >= 3 {
			return opts[2].Nilai, true
		}
	}

	cleaned := strings.TrimSpace(choiceReplyPrefixRegex.ReplaceAllString(raw, ""))
	cleaned = strings.TrimSpace(choiceReplyPrefixRegex.ReplaceAllString(cleaned, ""))
	qNorm := NormalizeText(raw)
	cNorm := NormalizeText(cleaned)
	if qNorm == "" && cNorm == "" {
		return "", false
	}

	// Pass 1: cocok persis terhadap label penuh, bagian sebelum tanda "(", atau nomor nota / #ID di label
	var exactHits []TombolPilihan
	for _, o := range opts {
		lNorm := NormalizeText(o.Label)
		head := o.Label
		if idx := strings.Index(head, "("); idx > 0 {
			head = strings.TrimSpace(head[:idx])
		}
		headNorm := NormalizeText(head)

		matchedExact := lNorm == qNorm || (cNorm != "" && lNorm == cNorm) ||
			(headNorm != "" && (headNorm == qNorm || (cNorm != "" && headNorm == cNorm)))

		// Cek kesamaan nomor nota/kode langsung (misal "NT/20260430/1-0004" atau "#10")
		if !matchedExact {
			firstTok := strings.Fields(o.Label)
			if len(firstTok) > 0 {
				ft := strings.ToLower(strings.TrimSpace(firstTok[0]))
				if ft == strings.ToLower(raw) || (cleaned != "" && ft == strings.ToLower(cleaned)) ||
					(strings.HasPrefix(ft, "#") && strings.TrimPrefix(ft, "#") == strings.TrimPrefix(strings.ToLower(cleaned), "#")) {
					matchedExact = true
				}
			}
		}

		// Cek kecocokan master ID untuk toko_id / barang_id / bahan_id / resep_id / pilih_item
		if !matchedExact && strings.HasPrefix(o.Nilai, "toko_id:") {
			if id, err := strconv.Atoi(strings.TrimPrefix(o.Nilai, "toko_id:")); err == nil {
				if hit, _ := matchTokoFromRef(cleaned, ref); hit != nil && int(hit.ID) == id {
					matchedExact = true
				}
			}
		} else if !matchedExact && strings.HasPrefix(o.Nilai, "barang_id:") {
			if id, err := strconv.Atoi(strings.TrimPrefix(o.Nilai, "barang_id:")); err == nil {
				if hit, _ := matchBarangFromRef(cleaned, ref); hit != nil && int(hit.ID) == id {
					matchedExact = true
				}
			}
		} else if !matchedExact && (strings.HasPrefix(o.Nilai, "bahan_id:") || strings.HasPrefix(o.Nilai, "bahan_asal_id:")) {
			idStr := strings.TrimPrefix(strings.TrimPrefix(o.Nilai, "bahan_asal_id:"), "bahan_id:")
			if id, err := strconv.Atoi(idStr); err == nil {
				if hit, _ := matchBahanFromRef(cleaned, ref); hit != nil && int(hit.ID) == id {
					matchedExact = true
				}
			}
		} else if !matchedExact && strings.HasPrefix(o.Nilai, "resep_id:") {
			if id, err := strconv.Atoi(strings.TrimPrefix(o.Nilai, "resep_id:")); err == nil {
				if hit, _ := matchResepFromRef(cleaned, ref); hit != nil && int(hit.ID) == id {
					matchedExact = true
				}
			}
		}

		if matchedExact {
			exactHits = append(exactHits, o)
		}
	}
	if len(exactHits) == 1 {
		return exactHits[0].Nilai, true
	}

	// Pass 2: cadangan substring unik (hanya jika TEPAT SATU pilihan mengandung teks jawaban)
	qSub := cNorm
	if qSub == "" {
		qSub = qNorm
	}
	if len(qSub) >= 3 {
		var subHits []TombolPilihan
		for _, o := range opts {
			lNorm := NormalizeText(o.Label)
			if strings.Contains(lNorm, qSub) {
				subHits = append(subHits, o)
			}
		}
		if len(subHits) == 1 {
			return subHits[0].Nilai, true
		}
	}

	return "", false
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
		return AsistenResponse{Status: "ditolak", Aksi: pending.Aksi, Pesan: "Konfirmasi ini sudah pernah diproses atau sudah digantikan oleh pratinjau baru."}
	}

	if !pending.Kedaluwarsa.After(now) {
		_ = db.Model(&models.AsistenPending{}).Where("id = ?", pending.ID).Update("dipakai", true).Error
		CatatLogAsisten(uc.AdminID, uc.Kanal, "konfirmasi:"+pendingID, pending.Aksi, "dibatalkan", 0, "kedaluwarsa")
		batas := "5 menit"
		if pending.Aksi == AksiMassal {
			batas = "15 menit"
		}
		return AsistenResponse{Status: "ditolak", Aksi: pending.Aksi, Pesan: fmt.Sprintf("Konfirmasi sudah kedaluwarsa (melebihi %s). Silakan ulangi permintaan.", batas)}
	}

	// Claim atomik agar tombol Simpan/Batal tidak bisa diproses 2 kali
	res := db.Model(&models.AsistenPending{}).
		Where("id = ? AND dipakai = ?", pending.ID, false).
		Update("dipakai", true)
	if res.Error != nil || res.RowsAffected == 0 {
		return AsistenResponse{Status: "ditolak", Aksi: pending.Aksi, Pesan: "Konfirmasi ini sudah pernah diproses sebelumnya."}
	}

	if pending.Aksi == AksiMassal {
		return HandleKonfirmasiMassal(ctx, db, uc, pending, aksiTombol, now)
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
				newID, errSave := SavePendingPreview(db, uc, pw.Aksi, *freshPrep, pw.OriginalParams, time.Now())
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
