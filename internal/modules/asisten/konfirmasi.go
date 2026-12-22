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
	Ready         bool
	NeedsInput    bool
	Rejected      bool
	Message       string
	Tombol        []TombolPilihan
	DraftParams   map[string]interface{}
	MissingFields []string
	ChoiceKey     string // misal "items" atau "hasil"
	ChoiceIndex   int
	ChoiceField   string // misal "bahan", "barang", "bahan_hasil"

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
	ChoiceKey     string                 `json:"choice_key,omitempty"`
	ChoiceIndex   int                    `json:"choice_index,omitempty"`
	ChoiceField   string                 `json:"choice_field,omitempty"`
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
		Aksi:          aksi,
		Params:        params,
		MissingFields: prep.MissingFields,
		ChoiceKey:     prep.ChoiceKey,
		ChoiceIndex:   prep.ChoiceIndex,
		ChoiceField:   prep.ChoiceField,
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
	if intent == nil || !intent.Lanjutan {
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
	if oldID, ok := getParamInt(ctxParams, "nota_id"); ok && oldID > 0 {
		if curID, ok2 := getParamInt(params, "nota_id"); ok2 && curID == oldID {
			if hasTargetChanged(aksi, ctxParams, params, "", ref) || getParamString(params, "toko", "nama_toko", "no_nota") != "" {
				delete(params, "nota_id")
				delete(params, "id")
			}
		}
	}
	if oldID, ok := getParamInt(ctxParams, "pesanan_id"); ok && oldID > 0 {
		if curID, ok2 := getParamInt(params, "pesanan_id"); ok2 && curID == oldID {
			if hasTargetChanged(aksi, ctxParams, params, "", ref) || getParamString(params, "nama_pemesan", "pemesan", "no_nota") != "" {
				delete(params, "pesanan_id")
				delete(params, "id")
			}
		}
	}
	for _, k := range []string{"pembelian_id", "kas_id", "masak_id", "matang_id", "rusak_id", "pecah_id"} {
		if oldID, ok := getParamInt(ctxParams, k); ok && oldID > 0 {
			if curID, ok2 := getParamInt(params, k); ok2 && curID == oldID {
				if hasTargetChanged(aksi, ctxParams, params, "", ref) {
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

func itemMatchesQueryName(m map[string]interface{}, query string, ref ReferenceData) bool {
	qNorm := NormalizeText(query)
	if qNorm == "" {
		return false
	}
	qAlt := strings.TrimSuffix(qNorm, "nya")

	// Cek canonical ID match terlebih dulu
	if mName := getParamString(m, "barang", "nama_barang", "nama_barang_bebas", "nama"); mName != "" {
		if h1, _ := matchBarangFromRef(mName, ref); h1 != nil {
			if h2, _ := matchBarangFromRef(query, ref); h2 != nil && h1.ID == h2.ID {
				return true
			}
			if qAlt != "" && qAlt != qNorm {
				if h2, _ := matchBarangFromRef(qAlt, ref); h2 != nil && h1.ID == h2.ID {
					return true
				}
			}
		}
	}
	if mName := getParamString(m, "bahan", "nama_bahan", "bahan_hasil"); mName != "" {
		if h1, _ := matchBahanFromRef(mName, ref); h1 != nil {
			if h2, _ := matchBahanFromRef(query, ref); h2 != nil && h1.ID == h2.ID {
				return true
			}
			if qAlt != "" && qAlt != qNorm {
				if h2, _ := matchBahanFromRef(qAlt, ref); h2 != nil && h1.ID == h2.ID {
					return true
				}
			}
		}
	}

	eNorm := NormalizeText(itemRawName(m))
	if eNorm == "" {
		return false
	}
	if eNorm == qNorm || strings.Contains(eNorm, qNorm) || strings.Contains(qNorm, eNorm) {
		return true
	}
	if qAlt != "" && len(qAlt) >= 3 && (eNorm == qAlt || strings.Contains(eNorm, qAlt) || strings.Contains(qAlt, eNorm)) {
		return true
	}
	return false
}

func itemsMatchInList(existingMap, incomingMap map[string]interface{}, ref ReferenceData) bool {
	oKey := itemCanonicalKey(existingMap, ref)
	iKey := itemCanonicalKey(incomingMap, ref)
	if oKey != "" && iKey != "" && oKey == iKey {
		return true
	}
	incName := itemRawName(incomingMap)
	if incName == "" {
		return false
	}
	return itemMatchesQueryName(existingMap, incName, ref)
}

func removeItemsByNames(arr []interface{}, names []string, ref ReferenceData) []interface{} {
	if len(arr) == 0 || len(names) == 0 {
		return arr
	}
	out := make([]interface{}, 0, len(arr))
	for _, el := range arr {
		m, ok := el.(map[string]interface{})
		if !ok {
			out = append(out, el)
			continue
		}
		shouldDrop := false
		for _, nm := range names {
			if itemMatchesQueryName(m, nm, ref) {
				shouldDrop = true
				break
			}
		}
		if !shouldDrop {
			out = append(out, m)
		}
	}
	return out
}

// MergeCorrectionParamsWithText menggabungkan koreksi (termasuk hapus item & koreksi target tegas) ke parameter konteks aktif.
func MergeCorrectionParamsWithText(aksi string, base, incoming map[string]interface{}, userText string, ref ReferenceData, explicitTargetCorr bool) map[string]interface{} {
	merged := cloneParams(base)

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

	var extraRemovals []string
	if rawRem, ok := incoming["hapus_items"].([]interface{}); ok {
		for _, el := range rawRem {
			if s, ok := el.(string); ok && strings.TrimSpace(s) != "" {
				extraRemovals = append(extraRemovals, s)
			} else if m, ok := el.(map[string]interface{}); ok {
				if nm := itemRawName(m); nm != "" {
					extraRemovals = append(extraRemovals, nm)
				}
			}
		}
	}
	if rawRem, ok := incoming["remove_items"].([]interface{}); ok {
		for _, el := range rawRem {
			if s, ok := el.(string); ok && strings.TrimSpace(s) != "" {
				extraRemovals = append(extraRemovals, s)
			}
		}
	}
	extraRemovals = append(extraRemovals, extractRemovedItemNames(userText)...)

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
				// Filter out any removal-only items on empty base
				cleaned := make([]interface{}, 0, len(incArr))
				for _, el := range incArr {
					if m, ok := el.(map[string]interface{}); ok && !isItemRemovalRequest(aksi, m) {
						cleaned = append(cleaned, cloneParams(m))
					}
				}
				merged[targetKey] = cleaned
				continue
			}
			merged[targetKey] = mergeItemSlices(aksi, baseArr, incArr, ref)
			continue
		}
		merged[k] = v
	}

	if len(extraRemovals) > 0 {
		for _, key := range []string{"items", "details", "hasil"} {
			if arr, ok := merged[key].([]interface{}); ok && len(arr) > 0 {
				merged[key] = removeItemsByNames(arr, extraRemovals, ref)
			}
		}
	}

	return merged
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
	out := make([]interface{}, 0, len(baseArr)+len(incArr))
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

		matchedIdx := -1
		for idx, oEl := range out {
			om, ok := oEl.(map[string]interface{})
			if !ok {
				continue
			}
			if itemsMatchInList(om, im, ref) {
				matchedIdx = idx
				break
			}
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
				if fk == "barang" || fk == "nama_barang" || fk == "bahan" || fk == "nama_bahan" {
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
	return out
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
	t := strings.TrimSpace(text)
	l := strings.ToLower(t)
	if strings.Contains(l, "tanggal lain") {
		return nil, false
	}

	merged := cloneParams(draft.Params)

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
		return nil, false
	}
	return MergeDraftParams(merged, out), true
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
