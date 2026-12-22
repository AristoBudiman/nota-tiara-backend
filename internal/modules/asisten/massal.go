package asisten

import (
	"backend/internal/database"
	"backend/models"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
)

const (
	MaxBatchItems       = 40
	SesiHarianTTL       = 60 * time.Minute
	BatchPreviewTTL     = 15 * time.Minute
	BatchDraftTTL       = 15 * time.Minute
	StatusSesiHarian    = "sesi"
	StatusDrafMassal    = "draf_massal"
	AksiSesiHarian      = "sesi_harian"
	AksiMassal          = "massal"
)

// BatchActionItem mewakili satu catatan mentah dalam paket massal atau sesi harian.
type BatchActionItem struct {
	Aksi        string                 `json:"aksi"`
	Params      map[string]interface{} `json:"params"`
	RawText     string                 `json:"raw_text,omitempty"`
	AutoDate    string                 `json:"auto_date,omitempty"`    // tanggal sesi/umum saat item ditambahkan
	ActiveKat   string                 `json:"active_kat,omitempty"`   // kategori pengeluaran aktif saat item ditambahkan
	ExplicitTgl bool                   `json:"explicit_tgl,omitempty"` // true bila pengguna menyebut tanggal khusus untuk item ini
}

// SesiHarianPayload disimpan di asisten_pending (status="sesi", aksi="sesi_harian", TTL 60 menit).
type SesiHarianPayload struct {
	Tanggal         string            `json:"tanggal"`
	ActiveKategori  string            `json:"active_kategori,omitempty"`
	Items           []BatchActionItem `json:"items"`
	AwaitingTanggal bool              `json:"awaiting_tanggal,omitempty"`
	DibukaPada      time.Time         `json:"dibuka_pada"`
	TerakhirAktif   time.Time         `json:"terakhir_aktif"`
}

// BatchItemIssue menyimpan kekurangan atau ambiguitas satu catatan bernomor pada draf massal.
type BatchItemIssue struct {
	Nomor       int             `json:"nomor"`
	ItemIndex   int             `json:"item_index"`
	Aksi        string          `json:"aksi"`
	Message     string          `json:"message"`
	Field       string          `json:"field,omitempty"`
	ChoiceKey   string          `json:"choice_key,omitempty"`
	ChoiceIndex int             `json:"choice_index,omitempty"`
	ChoiceField string          `json:"choice_field,omitempty"`
	Tombol      []TombolPilihan `json:"tombol,omitempty"`
	Rejected    bool            `json:"rejected,omitempty"`
}

// BatchDraftPayload disimpan di asisten_pending (status="draf_massal", TTL 15 menit).
type BatchDraftPayload struct {
	SesiTanggal    string            `json:"sesi_tanggal,omitempty"`
	ActiveKategori string            `json:"active_kategori,omitempty"`
	Items          []BatchActionItem `json:"items"`
	Issues         []BatchItemIssue  `json:"issues"`
}

// BatchExecStep adalah satu langkah simpan yang sudah siap dieksekusi ke route asli.
type BatchExecStep struct {
	Nomor       int                    `json:"nomor"`
	ItemIndex   int                    `json:"item_index"`
	OrderRank   int                    `json:"order_rank"` // 1=kas, 2=pembelian, 3=retur/pelunasan, 4=nota baru, 5=lainnya
	GroupLabel  string                 `json:"group_label"`
	Aksi        string                 `json:"aksi"`
	Method      string                 `json:"method"`
	Path        string                 `json:"path"`
	Body        json.RawMessage        `json:"body"`
	SidikData   string                 `json:"sidik_data,omitempty"`
	Meta        map[string]interface{} `json:"meta,omitempty"`
	Params      map[string]interface{} `json:"params,omitempty"`
	Ringkasan   string                 `json:"ringkasan"`
	UangMasuk   float64                `json:"uang_masuk"`
	UangKeluar  float64                `json:"uang_keluar"`
	Warnings    []string               `json:"warnings,omitempty"`
}

// BatchPreviewPayload disimpan di asisten_pending (status="pratinjau", aksi="massal", TTL 15 menit).
type BatchPreviewPayload struct {
	BatchTag       string            `json:"batch_tag"`
	SesiTanggal    string            `json:"sesi_tanggal,omitempty"`
	ActiveKategori string            `json:"active_kategori,omitempty"`
	Items          []BatchActionItem `json:"items"`
	Steps          []BatchExecStep   `json:"steps"`
	PreviewText    string            `json:"preview_text"`
	TotalMasuk     float64           `json:"total_masuk"`
	TotalKeluar    float64           `json:"total_keluar"`
	SaldoSebelum   float64           `json:"saldo_sebelum"`
	SaldoSesudah   float64           `json:"saldo_sesudah"`
	HasSaldo       bool              `json:"has_saldo"`
	Warnings       []string          `json:"warnings,omitempty"`
}

// IsAllowedBatchAction menentukan aksi tulis yang boleh masuk input massal / sesi harian.
// Hapus, batal, pulihkan, opname, pecah barang, dan master tetap satu per satu.
func IsAllowedBatchAction(aksi string) bool {
	switch aksi {
	case "tulis_buat_nota",
		"tulis_ubah_nota",
		"tulis_catat_kas",
		"tulis_catat_pembelian",
		"tulis_ubah_status_pembelian",
		"tulis_buat_pesanan",
		"tulis_ubah_pesanan",
		"tulis_produksi_masak",
		"tulis_produksi_matang",
		"tulis_barang_rusak":
		return true
	}
	return false
}

func batchOrderAndGroup(aksi string) (int, string) {
	switch aksi {
	case "tulis_catat_kas":
		return 1, "Kas"
	case "tulis_catat_pembelian", "tulis_ubah_status_pembelian":
		return 2, "Pembelian Bahan (Stok Bertambah)"
	case "tulis_ubah_nota":
		return 3, "Retur & Pelunasan Nota"
	case "tulis_buat_nota":
		return 4, "Nota Baru"
	default:
		return 5, "Lainnya"
	}
}

// =============================================================================
// PENYIMPANAN SESI HARIAN, DRAF MASSAL, DAN PRATINJAU MASSAL (di asisten_pending)
// =============================================================================

func GetActiveSesi(db *gorm.DB, adminID uint, kanal string, now time.Time) (*models.AsistenPending, *SesiHarianPayload) {
	if db == nil {
		db = database.DB
	}
	var rec models.AsistenPending
	err := db.Where("admin_id = ? AND kanal = ? AND status = ? AND dipakai = ? AND kedaluwarsa > ?",
		adminID, kanal, StatusSesiHarian, false, now).
		Order("dibuat desc").First(&rec).Error
	if err != nil {
		return nil, nil
	}
	var sp SesiHarianPayload
	if err := json.Unmarshal([]byte(rec.Payload), &sp); err != nil {
		return nil, nil
	}
	return &rec, &sp
}

func SaveOrUpdateSesi(db *gorm.DB, uc UserContext, existing *models.AsistenPending, sp *SesiHarianPayload, now time.Time) (string, error) {
	if db == nil {
		db = database.DB
	}
	sp.TerakhirAktif = now
	if sp.DibukaPada.IsZero() {
		sp.DibukaPada = now
	}
	b, err := json.Marshal(sp)
	if err != nil {
		return "", err
	}
	if existing != nil && existing.ID != "" {
		err = db.Model(&models.AsistenPending{}).
			Where("id = ? AND admin_id = ?", existing.ID, uc.AdminID).
			Updates(map[string]interface{}{
				"payload":     string(b),
				"kedaluwarsa": now.Add(SesiHarianTTL),
			}).Error
		return existing.ID, err
	}
	CancelActiveSesi(db, uc.AdminID, uc.Kanal)
	id := generateUUID()
	rec := models.AsistenPending{
		ID:          id,
		AdminID:     uc.AdminID,
		Kanal:       uc.Kanal,
		Status:      StatusSesiHarian,
		Aksi:        AksiSesiHarian,
		Payload:     string(b),
		Kedaluwarsa: now.Add(SesiHarianTTL),
		Dipakai:     false,
		Dibuat:      now,
	}
	return id, db.Create(&rec).Error
}

func CancelActiveSesi(db *gorm.DB, adminID uint, kanal string) {
	if db == nil {
		db = database.DB
	}
	_ = db.Model(&models.AsistenPending{}).
		Where("admin_id = ? AND kanal = ? AND status = ? AND dipakai = ?", adminID, kanal, StatusSesiHarian, false).
		Update("dipakai", true).Error
}

func GetActiveBatchDraft(db *gorm.DB, adminID uint, kanal string, now time.Time) (*models.AsistenPending, *BatchDraftPayload) {
	if db == nil {
		db = database.DB
	}
	var rec models.AsistenPending
	err := db.Where("admin_id = ? AND kanal = ? AND status = ? AND dipakai = ? AND kedaluwarsa > ?",
		adminID, kanal, StatusDrafMassal, false, now).
		Order("dibuat desc").First(&rec).Error
	if err != nil {
		return nil, nil
	}
	var dp BatchDraftPayload
	if err := json.Unmarshal([]byte(rec.Payload), &dp); err != nil {
		return nil, nil
	}
	return &rec, &dp
}

func CancelActiveBatchDrafts(db *gorm.DB, adminID uint, kanal string) {
	if db == nil {
		db = database.DB
	}
	_ = db.Model(&models.AsistenPending{}).
		Where("admin_id = ? AND kanal = ? AND status = ? AND dipakai = ?", adminID, kanal, StatusDrafMassal, false).
		Update("dipakai", true).Error
}

func SaveBatchDraft(db *gorm.DB, uc UserContext, dp BatchDraftPayload, now time.Time) string {
	if db == nil {
		db = database.DB
	}
	CancelActiveBatchDrafts(db, uc.AdminID, uc.Kanal)
	CancelActiveDrafts(db, uc.AdminID, uc.Kanal)
	CancelActivePreviews(db, uc.AdminID, uc.Kanal)
	b, _ := json.Marshal(dp)
	id := generateUUID()
	rec := models.AsistenPending{
		ID:          id,
		AdminID:     uc.AdminID,
		Kanal:       uc.Kanal,
		Status:      StatusDrafMassal,
		Aksi:        AksiMassal,
		Payload:     string(b),
		Kedaluwarsa: now.Add(BatchDraftTTL),
		Dipakai:     false,
		Dibuat:      now,
	}
	_ = db.Create(&rec).Error
	return id
}

func GetActiveBatchPreview(db *gorm.DB, adminID uint, kanal string, now time.Time) (*models.AsistenPending, *BatchPreviewPayload) {
	if db == nil {
		db = database.DB
	}
	var rec models.AsistenPending
	err := db.Where("admin_id = ? AND kanal = ? AND status = ? AND aksi = ? AND dipakai = ? AND kedaluwarsa > ?",
		adminID, kanal, "pratinjau", AksiMassal, false, now).
		Order("dibuat desc").First(&rec).Error
	if err != nil {
		return nil, nil
	}
	var bp BatchPreviewPayload
	if err := json.Unmarshal([]byte(rec.Payload), &bp); err != nil {
		return nil, nil
	}
	return &rec, &bp
}

func SaveBatchPreview(db *gorm.DB, uc UserContext, bp BatchPreviewPayload, now time.Time) (string, error) {
	if db == nil {
		db = database.DB
	}
	CancelActiveBatchDrafts(db, uc.AdminID, uc.Kanal)
	CancelActiveDrafts(db, uc.AdminID, uc.Kanal)
	CancelActivePreviews(db, uc.AdminID, uc.Kanal)

	if bp.BatchTag == "" {
		uid := generateUUID()
		short := uid
		if len(short) > 8 {
			short = short[:8]
		}
		bp.BatchTag = "MASSAL-" + strings.ToUpper(short)
	}

	b, err := json.Marshal(bp)
	if err != nil {
		return "", err
	}
	sidikList := make([]string, 0, len(bp.Steps))
	for _, st := range bp.Steps {
		sidikList = append(sidikList, fmt.Sprintf("%d:%s", st.Nomor, st.SidikData))
	}

	id := generateUUID()
	rec := models.AsistenPending{
		ID:          id,
		AdminID:     uc.AdminID,
		Kanal:       uc.Kanal,
		Status:      "pratinjau",
		Aksi:        AksiMassal,
		Payload:     string(b),
		SidikData:   HashFingerprint(sidikList),
		Kedaluwarsa: now.Add(BatchPreviewTTL),
		Dipakai:     false,
		Dibuat:      now,
	}
	if err := db.Create(&rec).Error; err != nil {
		return "", err
	}
	return id, nil
}

// =============================================================================
// DETEKSI PERINTAH SESI HARIAN & PARSING TANGGAL / KATEGORI
// =============================================================================

var (
	reMulaiSesi        = regexp.MustCompile(`(?i)^(?:mulai\s+input|buka\s+sesi(?:\s+input)?|sesi\s+input|mulai\s+sesi(?:\s+input)?|mulai\s+catat)\b(.*)$`)
	reSelesaiSesi      = regexp.MustCompile(`(?i)^(?:selesai|sudah\s+selesai|selesai\s+input|tutup\s+sesi|akhiri\s+sesi|buat\s+pratinjau|lihat\s+pratinjau|pratinjau|rampung|wis\s+rampung)$`)
	reGantiTanggalSesi = regexp.MustCompile(`(?i)^(?:ganti|ubah|pindah)\s+tanggal(?:\s+(?:ke|jadi|menjadi))?\s+(.+)$`)
	reTanggalBtn       = regexp.MustCompile(`(?i)^tanggal\s+(\d{4}-\d{2}-\d{2})$`)
	reTanggalLunasBtn  = regexp.MustCompile(`(?i)^tanggal_lunas\s+(\d{4}-\d{2}-\d{2})$`)
	reKategoriHeader   = regexp.MustCompile(`(?i)\b(rumah\s+tangga|rt|prive|bahan(?:\s+baku)?|belanja\s+bahan|gajian|gaji|kasbon|pinjaman)\s*:`)
)

// parsePhraseDate mengubah frasa tanggal bebas (mis. "kemarin", "hari ini", "21 desember", "2026-08-12", "tanggal 20")
// menjadi YYYY-MM-DD menggunakan aturan Perbaikan 4 (untuk aksi tulis).
func parsePhraseDate(phrase string, nowWIB time.Time) (string, bool) {
	p := strings.TrimSpace(phrase)
	if p == "" {
		return "", false
	}
	if m := reTanggalBtn.FindStringSubmatch(p); len(m) == 2 && IsValidDateYYYYMMDD(m[1]) {
		return m[1], true
	}
	// Nilai tombol tanggal lunas bukan ketikan: "2026-12-05" di dalamnya jangan terbaca sebagai 12-05 (hari-bulan)
	if reTanggalLunasBtn.MatchString(p) {
		return "", false
	}
	// Strip awalan "tanggal" / "tgl"
	pClean := strings.TrimSpace(regexp.MustCompile(`(?i)^(?:untuk\s+)?(?:tanggal|tgl\.?)\s+`).ReplaceAllString(p, ""))
	if len(pClean) >= 10 && IsValidDateYYYYMMDD(pClean[:10]) {
		return pClean[:10], true
	}
	l := strings.ToLower(pClean)
	switch {
	case l == "hari ini" || l == "saiki" || l == "dina iki" || strings.Contains(l, "hari ini") || strings.Contains(l, "saiki") || strings.Contains(l, "dina iki"):
		return formatYMD(nowWIB.Year(), int(nowWIB.Month()), nowWIB.Day()), true
	case l == "kemarin" || l == "kemaren" || l == "wingi" || strings.Contains(l, "kemarin") || strings.Contains(l, "kemaren") || strings.Contains(l, "wingi"):
		y := nowWIB.AddDate(0, 0, -1)
		return formatYMD(y.Year(), int(y.Month()), y.Day()), true
	case l == "besok" || l == "sesuk":
		b := nowWIB.AddDate(0, 0, 1)
		return formatYMD(b.Year(), int(b.Month()), b.Day()), true
	case l == "lusa":
		b := nowWIB.AddDate(0, 0, 2)
		return formatYMD(b.Year(), int(b.Month()), b.Day()), true
	}

	// Format DD/MM/YYYY atau DD-MM-YYYY atau DD/MM
	if m := regexp.MustCompile(`\b(\d{1,2})[/-](\d{1,2})(?:[/-](\d{2,4}))?\b`).FindStringSubmatch(pClean); len(m) >= 3 {
		d, _ := strconv.Atoi(m[1])
		mon, _ := strconv.Atoi(m[2])
		if d >= 1 && d <= 31 && mon >= 1 && mon <= 12 {
			if m[3] != "" {
				y, _ := strconv.Atoi(m[3])
				if y < 100 {
					y += 2000
				}
				if isValidCalendarDate(y, mon, d) {
					return formatYMD(y, mon, d), true
				}
			} else {
				ny, nm, nd := resolveSingleDate(mon, d, false, nowWIB)
				return formatYMD(ny, nm, nd), true
			}
		}
	}

	// Format "15 november" / "15 nov 2025" / "november 15"
	sig := analyzeUserDateText(pClean, nowWIB)
	if len(sig.MentionedDayMonths) > 0 {
		mon, day := sig.MentionedDayMonths[0][0], sig.MentionedDayMonths[0][1]
		if sig.HasExplicitYear && len(sig.ExplicitYears) > 0 {
			y := sig.ExplicitYears[0]
			if isValidCalendarDate(y, mon, day) {
				return formatYMD(y, mon, day), true
			}
		} else if sig.HasExplicitRelYear {
			y := resolveExplicitRelYear(pClean, nowWIB)
			if isValidCalendarDate(y, mon, day) {
				return formatYMD(y, mon, day), true
			}
		} else {
			ny, nm, nd := resolveSingleDate(mon, day, false, nowWIB)
			return formatYMD(ny, nm, nd), true
		}
	}

	// Hanya angka hari (misal "22" -> hari ke-22 pada bulan berjalan di nowWIB)
	if day, err := strconv.Atoi(pClean); err == nil && day >= 1 && day <= 31 {
		if isValidCalendarDate(nowWIB.Year(), int(nowWIB.Month()), day) {
			return formatYMD(nowWIB.Year(), int(nowWIB.Month()), day), true
		}
	}

	return "", false
}

// extractLastKategoriHeader mendeteksi kategori pengeluaran terakhir yang disebut di teks (mis. "rumah tangga:", "bahan:").
func extractLastKategoriHeader(text string) string {
	matches := reKategoriHeader.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return ""
	}
	raw := matches[len(matches)-1][1]
	return normalizeKategoriKas(raw)
}

// handleSesiControlCommand menangani perintah kontrol sesi deterministik (mulai, isi tanggal sesi, ganti tanggal, selesai, batal, hapus item di sesi).
// Mengembalikan (resp, handled, trailingNotes, sesiRec, sesiPayload).
// Jika trailingNotes != "" (mis. "mulai input kemarin, gas 25 ribu, parkir 5 ribu" atau "ganti tanggal ke 2026-12-20, parkir 5 ribu"),
// sesi sudah dibuka/diubah dan caller melanjutkan pemrosesan trailingNotes ke dalam sesi yang sama tanpa kehilangan catatan!
func handleSesiControlCommand(ctx context.Context, uc UserContext, rawInput string, activeSesiRec *models.AsistenPending, activeSesi *SesiHarianPayload, now time.Time) (AsistenResponse, bool, string, *models.AsistenPending, *SesiHarianPayload) {
	nowWIB := NowWIB()
	cleaned := CleanCommandTranscript(rawInput)
	if cleaned == "" {
		return AsistenResponse{}, false, "", activeSesiRec, activeSesi
	}

	// 1. Perintah "mulai input ..." (termasuk "mulai input tanggal X, <catatan>")
	if m := reMulaiSesi.FindStringSubmatch(cleaned); len(m) >= 2 {
		// Re-clean dengan daftar master toko/barang/bahan agar nama bernomor (mis. "Toko Satu Hati", "Roti Tiga Rasa")
		// pada catatan trailing tidak diubah menjadi digit.
		if uc.Token != "" {
			if mRef := reMulaiSesi.FindStringSubmatch(CleanCommandTranscriptWithRef(rawInput, FetchReferenceData(ctx, uc))); len(mRef) >= 2 {
				m = mRef
			}
		}
		rest := strings.TrimSpace(m[1])
		// Batalkan draf/pratinjau lama agar tidak tercampur
		CancelActiveDrafts(database.DB, uc.AdminID, uc.Kanal)
		CancelActiveBatchDrafts(database.DB, uc.AdminID, uc.Kanal)
		CancelActivePreviews(database.DB, uc.AdminID, uc.Kanal)

		tgl, hasTgl, trailing := extractLeadingDateAndRemainder(rest, nowWIB)
		if !hasTgl {
			sp := &SesiHarianPayload{
				AwaitingTanggal: true,
				DibukaPada:      now,
				TerakhirAktif:   now,
			}
			_, _ = SaveOrUpdateSesi(database.DB, uc, nil, sp, now)
			msg := "Baik, sesi input harian siap dibuka. Tanggal berapa untuk sesi ini?"
			CatatLogAsisten(uc.AdminID, uc.Kanal, rawInput, AksiSesiHarian, "sesi", 0, msg)
			return AsistenResponse{
				Status: "sesi",
				Aksi:   AksiSesiHarian,
				Pesan:  msg,
				Tombol: DateQuickButtons(),
			}, true, "", nil, sp
		}
		sp := &SesiHarianPayload{
			Tanggal:         tgl,
			AwaitingTanggal: false,
			DibukaPada:      now,
			TerakhirAktif:   now,
		}
		newID, _ := SaveOrUpdateSesi(database.DB, uc, nil, sp, now)
		newRec := &models.AsistenPending{ID: newID, AdminID: uc.AdminID, Kanal: uc.Kanal, Status: StatusSesiHarian, Aksi: AksiSesiHarian}
		if trailing != "" {
			// Pembuka sesi disertai catatan langsung: kembalikan trailing untuk diproses & ditambahkan ke sesi!
			return AsistenResponse{
				Status: "sesi",
				Aksi:   AksiSesiHarian,
				Pesan:  fmt.Sprintf("Sesi input harian tanggal %s dibuka.", FormatTanggalIndo(tgl)),
			}, false, trailing, newRec, sp
		}
		msg := fmt.Sprintf("Sesi input harian tanggal %s dibuka (berlaku 60 menit).\nKirim catatan-catatan Anda secara bertahap (teks atau suara). Ketik 'selesai' untuk melihat pratinjau gabungan atau 'batal' untuk membatalkan.", FormatTanggalIndo(tgl))
		CatatLogAsisten(uc.AdminID, uc.Kanal, rawInput, AksiSesiHarian, "sesi", 0, msg)
		return AsistenResponse{Status: "sesi", Aksi: AksiSesiHarian, Pesan: msg}, true, "", newRec, sp
	}

	if activeSesi == nil {
		return AsistenResponse{}, false, "", activeSesiRec, activeSesi
	}

	// 2. Jika sesi sedang menunggu tanggal pembukaan
	if activeSesi.AwaitingTanggal {
		if IsCancelPhrase(cleaned) {
			CancelActiveSesi(database.DB, uc.AdminID, uc.Kanal)
			msg := "Sesi input dibatalkan. Tidak ada data yang disimpan."
			CatatLogAsisten(uc.AdminID, uc.Kanal, rawInput, AksiSesiHarian, "dibatalkan", 0, msg)
			return AsistenResponse{Status: "dibatalkan", Aksi: AksiSesiHarian, Pesan: msg}, true, "", nil, nil
		}
		if strings.Contains(strings.ToLower(cleaned), "tanggal lain") {
			return AsistenResponse{
				Status: "sesi",
				Aksi:   AksiSesiHarian,
				Pesan:  "Silakan ketik tanggal yang diinginkan untuk sesi ini (misalnya 2026-12-21 atau 'kemarin').",
			}, true, "", activeSesiRec, activeSesi
		}
		if tgl, ok, trailing := extractLeadingDateAndRemainder(cleaned, nowWIB); ok {
			activeSesi.Tanggal = tgl
			activeSesi.AwaitingTanggal = false
			_, _ = SaveOrUpdateSesi(database.DB, uc, activeSesiRec, activeSesi, now)
			if trailing != "" {
				return AsistenResponse{
					Status: "sesi",
					Aksi:   AksiSesiHarian,
					Pesan:  fmt.Sprintf("Sesi input harian tanggal %s dibuka.", FormatTanggalIndo(tgl)),
				}, false, trailing, activeSesiRec, activeSesi
			}
			msg := fmt.Sprintf("Sesi input harian tanggal %s dibuka (berlaku 60 menit).\nSilakan kirim catatan-catatan Anda, lalu ketik 'selesai' untuk pratinjau atau 'batal'.", FormatTanggalIndo(tgl))
			CatatLogAsisten(uc.AdminID, uc.Kanal, rawInput, AksiSesiHarian, "sesi", 0, msg)
			return AsistenResponse{Status: "sesi", Aksi: AksiSesiHarian, Pesan: msg}, true, "", activeSesiRec, activeSesi
		}
		return AsistenResponse{
			Status: "sesi",
			Aksi:   AksiSesiHarian,
			Pesan:  "Tanggal sesi belum terbaca. Mohon sebutkan tanggalnya (misalnya 'kemarin', 'hari ini', atau '2026-12-21').",
			Tombol: DateQuickButtons(),
		}, true, "", activeSesiRec, activeSesi
	}

	// 3. Batal sesi (pastikan "nomor 4 hapus" tidak pernah masuk sini)
	if !reNomorHapus.MatchString(cleaned) && (IsCancelPhrase(cleaned) || strings.EqualFold(cleaned, "batal sesi") || strings.EqualFold(cleaned, "batalkan sesi")) {
		CancelActiveSesi(database.DB, uc.AdminID, uc.Kanal)
		msg := "Sesi input harian dibatalkan. Tidak ada data yang disimpan."
		CatatLogAsisten(uc.AdminID, uc.Kanal, rawInput, AksiSesiHarian, "dibatalkan", 0, msg)
		return AsistenResponse{Status: "dibatalkan", Aksi: AksiSesiHarian, Pesan: msg}, true, "", nil, nil
	}

	// 3b. Hapus satu catatan di dalam sesi aktif ("hapus nomor X" / "nomor X hapus" / "hapus terakhir") agar pengguna bisa memperbaiki sesi yang ditolak
	if m := reNomorHapus.FindStringSubmatch(cleaned); len(m) >= 3 {
		numStr := m[1]
		if numStr == "" {
			numStr = m[2]
		}
		no, _ := strconv.Atoi(numStr)
		if no < 1 || no > len(activeSesi.Items) {
			return AsistenResponse{Status: "sesi", Aksi: AksiSesiHarian, Pesan: fmt.Sprintf("Catatan nomor %d tidak ada (sesi saat ini berisi %d catatan).", no, len(activeSesi.Items))}, true, "", activeSesiRec, activeSesi
		}
		removed := shortItemAddedLine(activeSesi.Items[no-1])
		activeSesi.Items = append(activeSesi.Items[:no-1], activeSesi.Items[no:]...)
		_, _ = SaveOrUpdateSesi(database.DB, uc, activeSesiRec, activeSesi, now)
		msg := fmt.Sprintf("Catatan nomor %d (%s) dihapus dari sesi. Sisa %d catatan di sesi %s. Lanjutkan atau ketik 'selesai'.", no, removed, len(activeSesi.Items), FormatTanggalIndo(activeSesi.Tanggal))
		return AsistenResponse{Status: "sesi", Aksi: AksiSesiHarian, Pesan: msg}, true, "", activeSesiRec, activeSesi
	}
	if strings.EqualFold(cleaned, "hapus terakhir") || strings.EqualFold(cleaned, "hapus catatan terakhir") {
		if len(activeSesi.Items) == 0 {
			return AsistenResponse{Status: "sesi", Aksi: AksiSesiHarian, Pesan: "Belum ada catatan di sesi ini."}, true, "", activeSesiRec, activeSesi
		}
		removed := shortItemAddedLine(activeSesi.Items[len(activeSesi.Items)-1])
		activeSesi.Items = activeSesi.Items[:len(activeSesi.Items)-1]
		_, _ = SaveOrUpdateSesi(database.DB, uc, activeSesiRec, activeSesi, now)
		msg := fmt.Sprintf("Catatan terakhir (%s) dihapus dari sesi. Sisa %d catatan di sesi %s. Lanjutkan atau ketik 'selesai'.", removed, len(activeSesi.Items), FormatTanggalIndo(activeSesi.Tanggal))
		return AsistenResponse{Status: "sesi", Aksi: AksiSesiHarian, Pesan: msg}, true, "", activeSesiRec, activeSesi
	}

	// 4. Ganti tanggal sesi (termasuk "ganti tanggal ke Y, <catatan>" — hanya berlaku untuk catatan sesudahnya)
	if m := reGantiTanggalSesi.FindStringSubmatch(cleaned); len(m) >= 2 {
		tgl, ok, trailing := extractLeadingDateAndRemainder(m[1], nowWIB)
		if !ok {
			return AsistenResponse{
				Status: "sesi",
				Aksi:   AksiSesiHarian,
				Pesan:  "Tanggal baru tidak dikenali. Contoh: 'ganti tanggal ke 2026-12-20' atau 'ganti tanggal ke kemarin'.",
			}, true, "", activeSesiRec, activeSesi
		}
		activeSesi.Tanggal = tgl
		_, _ = SaveOrUpdateSesi(database.DB, uc, activeSesiRec, activeSesi, now)
		if trailing != "" {
			return AsistenResponse{
				Status: "sesi",
				Aksi:   AksiSesiHarian,
				Pesan:  fmt.Sprintf("Tanggal sesi diganti ke %s (hanya untuk catatan sesudahnya).", FormatTanggalIndo(tgl)),
			}, false, trailing, activeSesiRec, activeSesi
		}
		msg := fmt.Sprintf("Tanggal sesi diganti ke %s (hanya berlaku untuk catatan sesudahnya; %d catatan sebelumnya tetap memakai tanggal masing-masing).", FormatTanggalIndo(tgl), len(activeSesi.Items))
		CatatLogAsisten(uc.AdminID, uc.Kanal, rawInput, AksiSesiHarian, "sesi", 0, msg)
		return AsistenResponse{Status: "sesi", Aksi: AksiSesiHarian, Pesan: msg}, true, "", activeSesiRec, activeSesi
	}

	// 5. Selesai sesi -> bangun pratinjau / draf massal gabungan.
	// Perbaikan 6 (Req 4): Tutup sesi HANYA setelah pratinjau atau draf massal berhasil dibuat!
	// Kalau ditolak, sesi dan semua catatannya TETAP ADA dan jelaskan cara memperbaikinya.
	if reSelesaiSesi.MatchString(cleaned) {
		if len(activeSesi.Items) == 0 {
			return AsistenResponse{
				Status: "sesi",
				Aksi:   AksiSesiHarian,
				Pesan:  fmt.Sprintf("Belum ada catatan di sesi tanggal %s. Kirim minimal 1 catatan dulu, atau ketik 'batal'.", FormatTanggalIndo(activeSesi.Tanggal)),
			}, true, "", activeSesiRec, activeSesi
		}
		ref := FetchReferenceData(ctx, uc)
		resp := FinalizeBatchItems(ctx, uc, activeSesi.Items, activeSesi.Tanggal, activeSesi.ActiveKategori, ref, rawInput, "")
		if resp.Status == "dipratinjau" || resp.Status == "draf" {
			CancelActiveSesi(database.DB, uc.AdminID, uc.Kanal)
			return resp, true, "", nil, nil
		}
		// Ditolak / gagal -> pertahankan sesi dan semua catatannya, perpanjang TTL, dan beri petunjuk perbaikan!
		_, _ = SaveOrUpdateSesi(database.DB, uc, activeSesiRec, activeSesi, now)
		resp.Pesan += fmt.Sprintf("\n\nSesi tanggal %s dan seluruh %d catatan Anda TETAP TERSIMPAN (tidak hilang). Cara memperbaiki: ketik 'hapus nomor <N>' atau 'hapus terakhir' untuk mengurangi/membuang catatan bermasalah, lalu ketik 'selesai' lagi (atau 'batal' untuk membatalkan sesi).", FormatTanggalIndo(activeSesi.Tanggal), len(activeSesi.Items))
		return resp, true, "", activeSesiRec, activeSesi
	}

	return AsistenResponse{}, false, "", activeSesiRec, activeSesi
}

// =============================================================================
// ATURAN PENGELUARAN BAHAN, PELUNASAN, RETUR, TANGGAL, DAN PENGGABUNGAN NOTA SAMA
// =============================================================================

// applyItemDateRules menerapkan aturan tanggal (Req 3) dan normalisasi Perbaikan 4 untuk satu item batch.
func applyItemDateRules(item *BatchActionItem, defaultDate string, userText string, nowWIB time.Time) {
	aksiDef, ok := GetAction(item.Aksi)
	if !ok {
		return
	}
	if item.Params == nil {
		item.Params = map[string]interface{}{}
	}

	// Normalisasi tanggal eksplisit yang sudah ada di item lewat fungsi pusat Perbaikan 4
	rawText := item.RawText
	if rawText == "" {
		rawText = userText
	}
	dn := NormalizeActionDates(aksiDef, item.Params, rawText, nowWIB)
	item.Params = dn.Params

	// Tentukan tanggal bawaan (auto_date dari item saat masuk sesi, atau defaultDate)
	baseDate := item.AutoDate
	if baseDate == "" {
		baseDate = defaultDate
	}
	if baseDate == "" || !IsValidDateYYYYMMDD(baseDate) {
		return
	}

	// Req 3: Tanggal sesi/umum dipakai HANYA untuk:
	// - tanggal kas, tanggal pembelian, tanggal_lunas, dan tanggal_kirim nota BARU (serta pesanan/produksi/rusak baru).
	// TIDAK BOLEH dipakai untuk mencari nota lama yang dilunasi/diretur, dan TIDAK BOLEH mengubah tanggal_kirim nota lama!
	switch item.Aksi {
	case "tulis_catat_kas", "tulis_catat_pembelian", "tulis_produksi_masak", "tulis_produksi_matang", "tulis_barang_rusak":
		if getParamString(item.Params, "tanggal") == "" {
			item.Params["tanggal"] = baseDate
		}
	case "tulis_buat_nota", "tulis_buat_pesanan":
		if getParamString(item.Params, "tanggal_kirim", "tanggal") == "" {
			item.Params["tanggal_kirim"] = baseDate
		}
	case "tulis_ubah_nota":
		// JANGAN pernah mengisi params["tanggal"] / params["tanggal_kirim"] / params["tanggal_kirim_baru"] dari tanggal sesi!
		// Hapus jika Gemini tidak sengaja menyalin tanggal sesi ke tanggal pencarian nota lama (kecuali eksplisit disebut utk nota tsb)
		if !item.ExplicitTgl && getParamString(item.Params, "tanggal") == baseDate {
			delete(item.Params, "tanggal")
		}
		if !item.ExplicitTgl && getParamString(item.Params, "tanggal_kirim") == baseDate {
			delete(item.Params, "tanggal_kirim")
		}
		if isLunas, ok := getParamBool(item.Params, "is_lunas", "lunas"); ok && isLunas {
			if getParamString(item.Params, "tanggal_lunas") == "" {
				item.Params["tanggal_lunas"] = baseDate
			}
		}
	case "tulis_ubah_pesanan":
		// Tanggal sesi hanya usulan tanggal lunas: tidak menimpa tanggal lunas lama dan tidak menyentuh tanggal kirim.
		if !item.ExplicitTgl && getParamString(item.Params, "tanggal_lunas") == baseDate {
			delete(item.Params, "tanggal_lunas")
		}
		if isLunas, ok := getParamBool(item.Params, "is_lunas", "lunas"); ok && isLunas {
			item.Params[kunciLunasSesi] = baseDate
		}
	case "tulis_ubah_status_pembelian":
		if !item.ExplicitTgl && getParamString(item.Params, "tanggal") == baseDate {
			delete(item.Params, "tanggal")
		}
		if isLunas, ok := getParamBool(item.Params, "is_lunas", "lunas"); ok && isLunas {
			if getParamString(item.Params, "tanggal_lunas") == "" {
				item.Params["tanggal_lunas"] = baseDate
			}
		}
	}
}

// applyExpenseAndBahanRules menerapkan Req 4:
// - Kategori pengeluaran aktif berlaku untuk item kas berikutnya.
// - Bahan dengan nama+nominal saja (tanpa qty+satuan di master) -> kas KELUAR kategori BAHAN.
// - Bahan dengan qty+satuan yang ada di master -> pembelian (stok bertambah).
// - Satu belanja tidak pernah tercatat di keduanya.
func applyExpenseAndBahanRules(item *BatchActionItem, activeKat string, ref ReferenceData) {
	if item.Params == nil {
		item.Params = map[string]interface{}{}
	}
	kat := item.ActiveKat
	if kat == "" {
		kat = activeKat
	}

	if item.Aksi == "tulis_catat_kas" {
		if getParamString(item.Params, "jenis") == "" {
			item.Params["jenis"] = "KELUAR"
		}
		if getParamString(item.Params, "kategori") == "" && kat != "" {
			item.Params["kategori"] = kat
		}
		// Cek apakah Gemini menaruh item pembelian (punya bahan di master + qty + satuan valid) sebagai kas
		bahanQ := getParamString(item.Params, "bahan", "nama_bahan")
		qty, hasQty := getParamFloat(item.Params, "qty", "jumlah")
		sat := getParamString(item.Params, "satuan")
		if bahanQ != "" && hasQty && qty > 0 && sat != "" {
			if hit, _ := matchBahanFromRef(bahanQ, ref); hit != nil {
				if _, _, okSat := resolveSatuanBahan(*hit, sat); okSat {
					nom, hasNom := getParamFloat(item.Params, "nominal", "harga", "subtotal")
					if hasNom && nom > 0 {
						item.Aksi = "tulis_catat_pembelian"
						newP := map[string]interface{}{
							"tanggal":  getParamString(item.Params, "tanggal"),
							"is_lunas": true,
							"items": []interface{}{
								map[string]interface{}{
									"bahan":       hit.NamaBahan,
									"qty":         qty,
									"satuan":      sat,
									"harga":       nom,
									"jenis_harga": "total",
								},
							},
						}
						if ket := getParamString(item.Params, "keterangan"); ket != "" {
							newP["keterangan"] = ket
						}
						item.Params = newP
						return
					}
				}
			}
		}
		return
	}

	if item.Aksi == "tulis_catat_pembelian" {
		// Ekstrak item pertama untuk mengecek apakah hanya nama+nominal (tanpa qty+satuan master)
		var first map[string]interface{}
		itemCount := 0
		if arr, ok := item.Params["items"].([]interface{}); ok && len(arr) > 0 {
			itemCount = len(arr)
			first, _ = arr[0].(map[string]interface{})
		} else if b := getParamString(item.Params, "bahan", "nama_bahan"); b != "" {
			itemCount = 1
			first = item.Params
		}
		if itemCount == 1 && first != nil {
			bahanQ := getParamString(first, "bahan", "nama_bahan", "keterangan")
			qty, hasQty := getParamFloat(first, "qty", "jumlah")
			sat := getParamString(first, "satuan")
			harga, hasHarga := getParamFloat(first, "subtotal", "total", "harga_total", "harga", "nominal", "harga_satuan")
			hasMasterQtySat := false
			if bahanQ != "" && hasQty && qty > 0 && sat != "" {
				if hit, _ := matchBahanFromRef(bahanQ, ref); hit != nil {
					if _, _, okSat := resolveSatuanBahan(*hit, sat); okSat {
						hasMasterQtySat = true
					}
				} else if _, amb := matchBahanFromRef(bahanQ, ref); len(amb) > 0 {
					// Bahan ambigu tapi jelas punya qty + satuan -> biarkan di jalur pembelian agar ditanyakan pilhan bahannya!
					hasMasterQtySat = true
				}
			}
			// Bahan dengan nama + nominal saja (tanpa qty+satuan di master) -> kas KELUAR kategori BAHAN
			if !hasMasterQtySat && bahanQ != "" && hasHarga && harga > 0 && (!hasQty || sat == "") {
				ket := getParamString(item.Params, "keterangan")
				if ket == "" {
					ket = bahanQ
				}
				item.Aksi = "tulis_catat_kas"
				item.Params = map[string]interface{}{
					"jenis":      "KELUAR",
					"kategori":   "BAHAN",
					"nominal":    harga,
					"tanggal":    getParamString(item.Params, "tanggal"),
					"keterangan": ket,
				}
			}
		}
	}
}

// isPelunasanOnlyParams mengembalikan true jika ubah nota meminta pelunasan (is_lunas=true) tanpa nota_id/no_nota.
func isPelunasanRequest(params map[string]interface{}) bool {
	v, ok := getParamBool(params, "is_lunas", "lunas")
	return ok && v
}

func isReturRequest(params map[string]interface{}) bool {
	for _, it := range parseItemsParam(params) {
		if it.HasRetur && it.BanyakRetur > 0 {
			return true
		}
	}
	return false
}

func fetchAllNotasInternal(ctx context.Context, uc UserContext) ([]notaFullAPI, error) {
	r, err := CallInternalAPI(ctx, http.MethodGet, "/api/notas", uc.Token, nil)
	if err != nil {
		return nil, err
	}
	if r.StatusCode != 200 {
		return nil, fmt.Errorf("%s", extractAPIError(r))
	}
	var list []notaFullAPI
	if err := json.Unmarshal(r.Body, &list); err != nil {
		return nil, err
	}
	return list, nil
}

// expandPelunasanSemua memecah item `tulis_ubah_nota` dengan `semua_nota: true` menjadi satu item per nota belum lunas milik toko itu.
func expandPelunasanSemua(ctx context.Context, uc UserContext, items []BatchActionItem, allNotas []notaFullAPI, ref ReferenceData) ([]BatchActionItem, []BatchItemIssue) {
	var out []BatchActionItem
	var extraIssues []BatchItemIssue

	for _, it := range items {
		if it.Aksi != "tulis_ubah_nota" {
			out = append(out, it)
			continue
		}
		semua, _ := getParamBool(it.Params, "semua_nota", "lunas_semua", "semua")
		if !semua {
			out = append(out, it)
			continue
		}
		tokoQ := getParamString(it.Params, "toko", "nama_toko")
		if tokoQ == "" {
			out = append(out, it)
			continue
		}
		toko, amb := matchTokoFromRef(tokoQ, ref)
		if toko == nil {
			if len(amb) > 0 {
				// Biarkan tetap satu item agar ditanya pilihan tokonya
				out = append(out, it)
				continue
			}
			out = append(out, it)
			continue
		}
		var unpaid []notaFullAPI
		for _, n := range allNotas {
			if n.TokoID == toko.ID && !n.IsLunas && n.Status != "DIBATALKAN" {
				unpaid = append(unpaid, n)
			}
		}
		if len(unpaid) == 0 {
			// Tetap masukkan agar muncul pesan jelas "Tidak ada nota belum lunas untuk <Toko>"
			cp := it
			cp.Params = cloneParams(it.Params)
			cp.Params["_no_unpaid_toko"] = toko.NamaToko
			out = append(out, cp)
			continue
		}
		// Urutkan berdasarkan tanggal kirim naik agar rapi
		sort.Slice(unpaid, func(i, j int) bool {
			if unpaid[i].TanggalKirim != unpaid[j].TanggalKirim {
				return unpaid[i].TanggalKirim < unpaid[j].TanggalKirim
			}
			return unpaid[i].ID < unpaid[j].ID
		})
		for _, n := range unpaid {
			p := cloneParams(it.Params)
			delete(p, "semua_nota")
			delete(p, "lunas_semua")
			delete(p, "semua")
			if getParamString(p, "tanggal_lunas") == "" {
				if t := getParamString(p, "tanggal"); t != "" && IsValidDateYYYYMMDD(t) {
					p["tanggal_lunas"] = t
				}
			}
			delete(p, "tanggal")
			delete(p, "tanggal_kirim")
			p["nota_id"] = n.ID
			p["no_nota"] = n.NoNota
			p["toko"] = toko.NamaToko
			p["is_lunas"] = true
			out = append(out, BatchActionItem{
				Aksi:      "tulis_ubah_nota",
				Params:    p,
				RawText:   it.RawText,
				AutoDate:  it.AutoDate,
				ActiveKat: it.ActiveKat,
			})
		}
	}
	return out, extraIssues
}

// resolveBatchNotaTarget menyelesaikan target nota khusus untuk pelunasan (Req 5) dan retur (Req 6) sebelum merge nota yang sama.
func resolveBatchNotaTarget(it *BatchActionItem, allNotas []notaFullAPI, ref ReferenceData) (notaID uint, issue *BatchItemIssue) {
	if it.Aksi != "tulis_ubah_nota" {
		return 0, nil
	}
	if noUnpaid := getParamString(it.Params, "_no_unpaid_toko"); noUnpaid != "" {
		return 0, &BatchItemIssue{
			Aksi:     it.Aksi,
			Message:  fmt.Sprintf("Tidak ada nota belum lunas (aktif) untuk %s.", noUnpaid),
			Rejected: true,
		}
	}
	if id, ok := getParamInt(it.Params, "nota_id", "id"); ok && id > 0 {
		return uint(id), nil
	}
	noNota := getParamString(it.Params, "no_nota")
	if noNota != "" {
		for _, n := range allNotas {
			if strings.EqualFold(strings.TrimSpace(n.NoNota), strings.TrimSpace(noNota)) {
				it.Params["nota_id"] = n.ID
				it.Params["no_nota"] = n.NoNota
				it.Params["toko"] = n.NamaTokoSnapshot
				return n.ID, nil
			}
		}
		return 0, nil // biarkan prepareUbahNota menangani tidak ditemukan
	}

	tokoQ := getParamString(it.Params, "toko", "nama_toko")
	if tokoQ == "" {
		return 0, nil
	}
	toko, amb := matchTokoFromRef(tokoQ, ref)
	if toko == nil {
		if len(amb) > 0 {
			btns := make([]TombolPilihan, 0, len(amb))
			for _, t := range amb {
				btns = append(btns, TombolPilihan{Label: t.NamaToko, Nilai: fmt.Sprintf("toko_id:%d", t.ID)})
			}
			return 0, &BatchItemIssue{
				Aksi:    it.Aksi,
				Field:   "toko",
				Message: fmt.Sprintf("Toko '%s' mirip beberapa nama. Pilih toko yang dimaksud:", tokoQ),
				Tombol:  btns,
			}
		}
		return 0, nil
	}

	tglFilter := getParamString(it.Params, "tanggal", "tanggal_kirim")
	isRetur := isReturRequest(it.Params)
	isLunas := isPelunasanRequest(it.Params)

	// Req 6: Retur -> cari nota KIRIM toko itu yang belum diretur (JumlahRetur == 0)
	if isRetur {
		var cands []notaFullAPI
		for _, n := range allNotas {
			if n.TokoID == toko.ID && n.Status == "KIRIM" && n.JumlahRetur == 0 {
				if tglFilter == "" || strings.HasPrefix(n.TanggalKirim, tglFilter) {
					cands = append(cands, n)
				}
			}
		}
		if len(cands) == 1 {
			it.Params["nota_id"] = cands[0].ID
			it.Params["no_nota"] = cands[0].NoNota
			it.Params["toko"] = toko.NamaToko
			return cands[0].ID, nil
		}
		if len(cands) > 1 {
			btns := make([]TombolPilihan, 0, len(cands))
			for i, c := range cands {
				if i >= 5 {
					break
				}
				btns = append(btns, TombolPilihan{
					Label: fmt.Sprintf("%s (%s - %s)", c.NoNota, FormatTanggalIndo(c.TanggalKirim), FormatRupiah(c.TotalBayar)),
					Nilai: fmt.Sprintf("nota_id:%d", c.ID),
				})
			}
			return 0, &BatchItemIssue{
				Aksi:    it.Aksi,
				Field:   "nota_id",
				Message: fmt.Sprintf("Retur %s: ditemukan %d nota KIRIM yang belum diretur. Pilih nota mana?", toko.NamaToko, len(cands)),
				Tombol:  btns,
			}
		}
		return 0, &BatchItemIssue{
			Aksi:     it.Aksi,
			Message:  fmt.Sprintf("Tidak ditemukan nota berstatus KIRIM yang belum diretur untuk %s.", toko.NamaToko),
			Rejected: true,
		}
	}

	// Req 5: Pelunasan ("Toko A lunas") -> cari nota belum lunas dan tidak dibatalkan; bila >1 tanya + sediakan tombol "Semua"
	if isLunas {
		var unpaid []notaFullAPI
		for _, n := range allNotas {
			if n.TokoID == toko.ID && !n.IsLunas && n.Status != "DIBATALKAN" {
				if tglFilter == "" || strings.HasPrefix(n.TanggalKirim, tglFilter) {
					unpaid = append(unpaid, n)
				}
			}
		}
		if len(unpaid) == 0 {
			return 0, &BatchItemIssue{
				Aksi:     it.Aksi,
				Message:  fmt.Sprintf("Tidak ada nota belum lunas untuk %s.", toko.NamaToko),
				Rejected: true,
			}
		}
		if len(unpaid) == 1 {
			it.Params["nota_id"] = unpaid[0].ID
			it.Params["no_nota"] = unpaid[0].NoNota
			it.Params["toko"] = toko.NamaToko
			return unpaid[0].ID, nil
		}
		sort.Slice(unpaid, func(i, j int) bool { return unpaid[i].TanggalKirim < unpaid[j].TanggalKirim })
		btns := make([]TombolPilihan, 0, len(unpaid)+1)
		var listLines []string
		for i, c := range unpaid {
			listLines = append(listLines, fmt.Sprintf("%s (%s, %s)", c.NoNota, FormatTanggalIndo(c.TanggalKirim), FormatRupiah(c.TotalBayar)))
			if i < 5 {
				btns = append(btns, TombolPilihan{
					Label: fmt.Sprintf("%s (%s - %s)", c.NoNota, FormatTanggalIndo(c.TanggalKirim), FormatRupiah(c.TotalBayar)),
					Nilai: fmt.Sprintf("nota_id:%d", c.ID),
				})
			}
		}
		btns = append(btns, TombolPilihan{
			Label: fmt.Sprintf("Semua (%d nota)", len(unpaid)),
			Nilai: "semua_nota:true",
		})
		return 0, &BatchItemIssue{
			Aksi:    it.Aksi,
			Field:   "nota_id",
			Message: fmt.Sprintf("Pelunasan %s: ada %d nota belum lunas (%s). Pilih salah satu atau 'Semua':", toko.NamaToko, len(unpaid), strings.Join(listLines, "; ")),
			Tombol:  btns,
		}
	}

	return 0, nil
}

// mergeSameNotaUpdates menggabungkan beberapa perubahan pada nota_id yang sama (misal retur + lunas)
// menjadi SATU perubahan tulis_ubah_nota agar PUT /api/notas/:id tidak saling menimpa (Req 7).
func mergeSameNotaUpdates(items []BatchActionItem, resolvedNotaIDs []uint, ref ReferenceData) []BatchActionItem {
	notaPos := map[uint]int{}
	var out []BatchActionItem

	for i, it := range items {
		nid := resolvedNotaIDs[i]
		if it.Aksi == "tulis_ubah_nota" && nid > 0 {
			if existingIdx, seen := notaPos[nid]; seen {
				base := out[existingIdx].Params
				inc := it.Params
				merged := cloneParams(base)
				// Gabungkan items (retur/kirim) tanpa kehilangan barang dari perubahan pertama
				if incItems, ok := inc["items"].([]interface{}); ok && len(incItems) > 0 {
					if baseItems, ok2 := merged["items"].([]interface{}); ok2 && len(baseItems) > 0 {
						merged["items"] = mergeItemSlices("tulis_ubah_nota", baseItems, incItems, ref)
					} else {
						merged["items"] = incItems
					}
				}
				// Gabungkan flag lunas, tanggal_lunas, status, diskon, voucher
				for _, k := range []string{"is_lunas", "lunas", "tanggal_lunas", "status", "total_diskon", "diskon", "total_voucher", "voucher", "tanggal_kirim_baru"} {
					if v, ok := inc[k]; ok && v != nil {
						if s, isStr := v.(string); isStr && strings.TrimSpace(s) == "" {
							continue
						}
						merged[k] = v
					}
				}
				merged["nota_id"] = nid
				out[existingIdx].Params = merged
				if it.RawText != "" && !strings.Contains(out[existingIdx].RawText, it.RawText) {
					if out[existingIdx].RawText != "" {
						out[existingIdx].RawText += " + " + it.RawText
					} else {
						out[existingIdx].RawText = it.RawText
					}
				}
				continue
			}
			notaPos[nid] = len(out)
		}
		out = append(out, it)
	}
	return out
}

// =============================================================================
// PREPARASI MASSAL GABUNGAN, DETEKSI DUPLIKAT, DAN FORMAT PRATINJAU
// =============================================================================

type existingDataCache struct {
	SaldoKas    float64
	HasSaldo    bool
	KasList     []kasItemAPI
	Notas       []notaFullAPI
	Pembelians  []pembelianAPI
	KasSyncOn   bool
}

func loadExistingDataForBatch(ctx context.Context, uc UserContext) existingDataCache {
	c := existingDataCache{KasSyncOn: ReadKasSyncEnabled()}
	if UserHasPermission(uc.Role, uc.Permissions, "manage_kas") {
		if saldo, list, err := fetchKasListInternal(ctx, uc); err == nil {
			c.SaldoKas = saldo
			c.HasSaldo = true
			c.KasList = list
		}
	}
	if UserHasPermission(uc.Role, uc.Permissions, "manage_nota_jual") || UserHasPermission(uc.Role, uc.Permissions, "view_riwayat_nota") {
		if list, err := fetchAllNotasInternal(ctx, uc); err == nil {
			c.Notas = list
		}
	}
	if UserHasPermission(uc.Role, uc.Permissions, "manage_pembelian") {
		if list, err := fetchPembelianListInternal(ctx, uc, false, ""); err == nil {
			c.Pembelians = list
		}
	}
	return c
}

func detectDuplicateWarnings(aksi string, params map[string]interface{}, prep WritePrepareResult, cache existingDataCache) []string {
	var warns []string
	switch aksi {
	case "tulis_catat_kas":
		tgl := getParamString(params, "tanggal")
		nom, _ := getParamFloat(params, "nominal", "jumlah")
		ket := NormalizeText(getParamString(params, "keterangan"))
		for _, k := range cache.KasList {
			if strings.HasPrefix(k.Tanggal, tgl) && math.Abs(k.Nominal-nom) < 1 &&
				(ket != "" && strings.Contains(NormalizeText(k.Keterangan), ket)) {
				warns = append(warns, fmt.Sprintf("mirip kas #%d (%s, %s)", k.ID, FormatTanggalIndo(k.Tanggal), FormatRupiah(k.Nominal)))
				break
			}
		}
	case "tulis_buat_nota":
		tgl := getParamString(params, "tanggal_kirim", "tanggal")
		tokoID, _ := getParamInt(prep.Meta, "toko_id")
		for _, n := range cache.Notas {
			if int(n.TokoID) == tokoID && strings.HasPrefix(n.TanggalKirim, tgl) && n.Status != "DIBATALKAN" {
				warns = append(warns, fmt.Sprintf("sudah ada nota %s untuk %s di tanggal %s", n.NoNota, n.NamaTokoSnapshot, FormatTanggalIndo(tgl)))
				break
			}
		}
	case "tulis_catat_pembelian":
		tgl := getParamString(params, "tanggal")
		var payloadMap map[string]interface{}
		if b, err := json.Marshal(prep.PayloadBody); err == nil {
			_ = json.Unmarshal(b, &payloadMap)
		}
		totalBaru := 0.0
		if dets, ok := payloadMap["details"].([]interface{}); ok {
			for _, d := range dets {
				if dm, ok := d.(map[string]interface{}); ok {
					if sub, ok := dm["subtotal"].(float64); ok {
						totalBaru += sub
					}
				}
			}
		}
		for _, p := range cache.Pembelians {
			if strings.HasPrefix(p.Tanggal, tgl) && totalBaru > 0 && math.Abs(p.TotalBiaya-totalBaru) < 1 {
				warns = append(warns, fmt.Sprintf("mirip pembelian #%d (%s, %s)", p.ID, FormatTanggalIndo(p.Tanggal), FormatRupiah(p.TotalBiaya)))
				break
			}
		}
	}
	return warns
}

func computeStepCashImpact(aksi string, params map[string]interface{}, prep WritePrepareResult, cache existingDataCache) (masuk float64, keluar float64) {
	var bodyMap map[string]interface{}
	if b, err := json.Marshal(prep.PayloadBody); err == nil {
		_ = json.Unmarshal(b, &bodyMap)
	}
	switch aksi {
	case "tulis_catat_kas":
		nom, _ := getParamFloat(params, "nominal", "jumlah")
		jenis := strings.ToUpper(getParamString(params, "jenis"))
		if jenis == "MASUK" {
			return nom, 0
		}
		return 0, nom
	case "tulis_catat_pembelian":
		if !cache.KasSyncOn {
			return 0, 0
		}
		if isLunas, _ := getParamBool(params, "is_lunas", "lunas"); isLunas {
			tot := 0.0
			if dets, ok := bodyMap["details"].([]interface{}); ok {
				for _, d := range dets {
					if dm, ok := d.(map[string]interface{}); ok {
						if sub, ok := dm["subtotal"].(float64); ok {
							tot += sub
						}
					}
				}
			}
			return 0, tot
		}
	case "tulis_ubah_status_pembelian":
		if !cache.KasSyncOn {
			return 0, 0
		}
		pid, _ := getParamInt(prep.Meta, "pembelian_id")
		isLunas, _ := getParamBool(params, "is_lunas", "lunas")
		for _, p := range cache.Pembelians {
			if int(p.ID) == pid {
				if !p.IsLunas && isLunas {
					return 0, p.TotalBiaya
				}
				if p.IsLunas && !isLunas {
					return p.TotalBiaya, 0
				}
			}
		}
	case "tulis_buat_pesanan", "tulis_ubah_pesanan":
		return dampakKasPesanan(aksi, bodyMap, prep, cache)
	case "tulis_buat_nota":
		if !cache.KasSyncOn {
			return 0, 0
		}
		if isLunas, _ := getParamBool(params, "is_lunas", "lunas"); isLunas {
			// Ambil estimasi total bayar dari preview/details
			if v := extractTotalBayarFromPreview(prep.PreviewText); v > 0 {
				return v, 0
			}
		}
	case "tulis_ubah_nota":
		if !cache.KasSyncOn {
			return 0, 0
		}
		nid, _ := getParamInt(prep.Meta, "nota_id")
		newLunas, _ := bodyMap["is_lunas"].(bool)
		// Hitung totalBayarBaru dari bodyMap details
		totalBaru := 0.0
		if dets, ok := bodyMap["details"].([]interface{}); ok {
			for _, d := range dets {
				if dm, ok := d.(map[string]interface{}); ok {
					k, _ := dm["banyak_kirim"].(float64)
					r, _ := dm["banyak_retur"].(float64)
					h, _ := dm["harga_jual"].(float64)
					totalBaru += (k - r) * h
				}
			}
		}
		if disc, ok := bodyMap["total_diskon"].(float64); ok {
			totalBaru -= disc
		}
		if vouc, ok := bodyMap["total_voucher"].(float64); ok {
			totalBaru -= vouc
		}
		for _, n := range cache.Notas {
			if int(n.ID) == nid {
				if !n.IsLunas && newLunas {
					return totalBaru, 0
				}
				if n.IsLunas && !newLunas {
					return 0, n.TotalBayar
				}
				if n.IsLunas && newLunas && totalBaru != n.TotalBayar {
					diff := totalBaru - n.TotalBayar
					if diff > 0 {
						return diff, 0
					}
					return 0, -diff
				}
			}
		}
	}
	return 0, 0
}

func extractTotalBayarFromPreview(preview string) float64 {
	m := regexp.MustCompile(`Total Bayar:\s*Rp\s*([0-9.]+)`).FindStringSubmatch(preview)
	if len(m) == 2 {
		s := strings.ReplaceAll(m[1], ".", "")
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return f
		}
	}
	return 0
}

func buildConciseStepSummary(aksi string, params map[string]interface{}, prep WritePrepareResult, cache existingDataCache) string {
	var bodyMap map[string]interface{}
	if b, err := json.Marshal(prep.PayloadBody); err == nil {
		_ = json.Unmarshal(b, &bodyMap)
	}
	switch aksi {
	case "tulis_catat_kas":
		jenis := strings.ToUpper(getParamString(params, "jenis"))
		kat := normalizeKategoriKas(getParamString(params, "kategori"))
		nom, _ := getParamFloat(params, "nominal", "jumlah")
		ket := getParamString(params, "keterangan")
		tgl := getParamString(params, "tanggal")
		extra := ""
		if kat == "BAHAN" {
			extra = " [Kas BAHAN, stok tidak berubah]"
		}
		return fmt.Sprintf("Kas %s [%s] %s — %s (%s)%s", jenis, kat, FormatRupiah(nom), ket, FormatTanggalIndo(tgl), extra)
	case "tulis_catat_pembelian":
		tgl := getParamString(params, "tanggal")
		lunas, _ := getParamBool(params, "is_lunas", "lunas")
		st := "Belum Lunas"
		if lunas {
			st = "Lunas " + FormatTanggalIndo(getParamString(bodyMap, "tanggal_lunas"))
		}
		var parts []string
		tot := 0.0
		if arr, ok := params["items"].([]interface{}); ok {
			for _, el := range arr {
				if m, ok := el.(map[string]interface{}); ok {
					b := getParamString(m, "bahan")
					q, _ := getParamFloat(m, "qty", "jumlah")
					s := getParamString(m, "satuan")
					parts = append(parts, fmt.Sprintf("%s %s %s", b, FormatAngka(q), s))
				}
			}
		}
		if dets, ok := bodyMap["details"].([]interface{}); ok {
			for _, d := range dets {
				if dm, ok := d.(map[string]interface{}); ok {
					if sub, ok := dm["subtotal"].(float64); ok {
						tot += sub
					}
				}
			}
		}
		return fmt.Sprintf("Pembelian %s = %s (%s, %s) [Stok Bertambah]", strings.Join(parts, ", "), FormatRupiah(tot), FormatTanggalIndo(tgl), st)
	case "tulis_ubah_status_pembelian":
		pid, _ := getParamInt(prep.Meta, "pembelian_id")
		lunas, _ := getParamBool(params, "is_lunas", "lunas")
		st := "Belum Lunas"
		if lunas {
			st = "Lunas"
			if tglL := getParamString(bodyMap, "tanggal_lunas"); tglL != "" {
				st += " (" + FormatTanggalIndo(tglL) + ")"
			}
		}
		return fmt.Sprintf("Ubah status Pembelian #%d → %s", pid, st)
	case "tulis_ubah_nota":
		nid, _ := getParamInt(prep.Meta, "nota_id")
		noNota := getParamString(params, "no_nota")
		toko := getParamString(params, "toko")
		tglKirim := ""
		for _, n := range cache.Notas {
			if int(n.ID) == nid {
				if noNota == "" {
					noNota = n.NoNota
				}
				if toko == "" {
					toko = n.NamaTokoSnapshot
				}
				tglKirim = FormatTanggalIndo(n.TanggalKirim)
				break
			}
		}
		var acts []string
		for _, it := range parseItemsParam(params) {
			if it.HasRetur && it.BanyakRetur > 0 {
				acts = append(acts, fmt.Sprintf("retur %s %d", it.BarangName, it.BanyakRetur))
			} else if it.HasKirim {
				acts = append(acts, fmt.Sprintf("kirim %s %d", it.BarangName, it.BanyakKirim))
			}
		}
		if lunas, ok := getParamBool(params, "is_lunas", "lunas"); ok {
			if lunas {
				tglL := getParamString(params, "tanggal_lunas")
				acts = append(acts, fmt.Sprintf("Lunas (%s)", FormatTanggalIndo(tglL)))
			} else {
				acts = append(acts, "Belum Lunas")
			}
		}
		totalBaru := 0.0
		if dets, ok := bodyMap["details"].([]interface{}); ok {
			for _, d := range dets {
				if dm, ok := d.(map[string]interface{}); ok {
					k, _ := dm["banyak_kirim"].(float64)
					r, _ := dm["banyak_retur"].(float64)
					h, _ := dm["harga_jual"].(float64)
					totalBaru += (k - r) * h
				}
			}
		}
		if disc, ok := bodyMap["total_diskon"].(float64); ok {
			totalBaru -= disc
		}
		if vouc, ok := bodyMap["total_voucher"].(float64); ok {
			totalBaru -= vouc
		}
		return fmt.Sprintf("Nota %s (%s, kirim %s): %s → %s", noNota, toko, tglKirim, strings.Join(acts, " + "), FormatRupiah(totalBaru))
	case "tulis_buat_nota":
		toko := getParamString(params, "toko")
		tgl := getParamString(params, "tanggal_kirim", "tanggal")
		var brgs []string
		harga := reHargaSatuanPratinjau.FindAllStringSubmatch(prep.PreviewText, -1)
		for i, it := range parseItemsParam(params) {
			s := fmt.Sprintf("%s %d", it.BarangName, it.BanyakKirim)
			if i < len(harga) {
				s += " × " + harga[i][1]
			}
			if it.BanyakRetur > 0 {
				s += fmt.Sprintf(" (retur %d)", it.BanyakRetur)
			}
			brgs = append(brgs, s)
		}
		potongan := ""
		if d, _ := bodyMap["total_diskon"].(float64); d > 0 {
			potongan += " - diskon " + FormatRupiah(d)
		}
		if v, _ := bodyMap["total_voucher"].(float64); v > 0 {
			potongan += " - voucher " + FormatRupiah(v)
		}
		lunas, _ := bodyMap["is_lunas"].(bool)
		tot := extractTotalBayarFromPreview(prep.PreviewText)
		return fmt.Sprintf("Nota Baru %s (%s): %s%s = %s, %s", toko, FormatTanggalIndo(tgl), strings.Join(brgs, ", "), potongan, FormatRupiah(tot), labelLunas(lunas))
	case "tulis_buat_pesanan":
		return ringkasPesananBaru(bodyMap, prep)
	case "tulis_ubah_pesanan":
		return ringkasUbahPesanan(prep)
	case "tulis_produksi_masak":
		resep := getParamString(params, "resep")
		batch, _ := getParamFloat(params, "jumlah_batch")
		tgl := getParamString(params, "tanggal")
		return fmt.Sprintf("Produksi Masak %s %s batch (%s)", resep, FormatAngka(batch), FormatTanggalIndo(tgl))
	case "tulis_produksi_matang":
		brg := getParamString(params, "barang")
		qty, _ := getParamInt(params, "qty_matang", "qty")
		tgl := getParamString(params, "tanggal")
		return fmt.Sprintf("Produksi Matang %s %d pcs (%s)", brg, qty, FormatTanggalIndo(tgl))
	case "tulis_barang_rusak":
		brg := getParamString(params, "barang")
		qty, _ := getParamInt(params, "qty")
		ket := getParamString(params, "keterangan")
		tgl := getParamString(params, "tanggal")
		return fmt.Sprintf("Barang Rusak %s %d pcs — %s (%s)", brg, qty, ket, FormatTanggalIndo(tgl))
	default:
		firstLine := strings.Split(prep.PreviewText, "\n")[0]
		return truncateStr(firstLine, 90)
	}
}

// FinalizeBatchItems memproses daftar catatan massal:
// 1. Cek batas maks 40 & aksi yang diizinkan massal.
// 2. Terapkan aturan kategori pengeluaran/bahan (Req 4) dan tanggal (Req 3 + Perbaikan 4).
// 3. Ekspansi pelunasan semua (Req 5), resolusi nota pelunasan/retur (Req 5 & 6), dan penggabungan nota yang sama (Req 7).
// 4. Jalankan cek izin & PrepareTulis untuk SETIAP catatan.
// 5. Bila ada kekurangan/ambiguitas, tanyakan SEMUA sekaligus dengan nomornya (Req 8) dan simpan sebagai draf_massal.
// 6. Bila semua siap, bentuk satu pratinjau terkelompok bernomor berlaku 15 menit (Req 9).
func FinalizeBatchItems(ctx context.Context, uc UserContext, rawItems []BatchActionItem, defaultDate, activeKat string, ref ReferenceData, logInput, transkrip string) AsistenResponse {
	now := time.Now()
	nowWIB := NowWIB()

	if len(rawItems) == 0 {
		return AsistenResponse{Status: "tanya_balik", Aksi: AksiMassal, Transkrip: transkrip, Pesan: "Tidak ada catatan yang bisa diproses."}
	}
	if len(rawItems) > MaxBatchItems {
		msg := fmt.Sprintf("Jumlah catatan terlalu banyak (%d catatan, maksimal %d catatan sekaligus). Mohon pecah menjadi beberapa bagian.", len(rawItems), MaxBatchItems)
		CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, AksiMassal, "ditolak", 400, msg)
		return AsistenResponse{Status: "ditolak", Aksi: AksiMassal, Transkrip: transkrip, Pesan: msg}
	}

	// Validasi aksi diizinkan massal & cek izin untuk setiap item
	working := make([]BatchActionItem, 0, len(rawItems))
	for idx, it := range rawItems {
		if !IsAllowedBatchAction(it.Aksi) {
			msg := fmt.Sprintf("Catatan #%d (%s) tidak dapat digabung dalam input massal — aksi hapus, batal, pulihkan, opname, pecah barang, dan master harus diproses satu per satu.", idx+1, it.Aksi)
			CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, AksiMassal, "ditolak", 400, msg)
			return AsistenResponse{Status: "ditolak", Aksi: AksiMassal, Transkrip: transkrip, Pesan: msg}
		}
		cp := BatchActionItem{
			Aksi:        it.Aksi,
			Params:      cloneParams(it.Params),
			RawText:     it.RawText,
			AutoDate:    it.AutoDate,
			ActiveKat:   it.ActiveKat,
			ExplicitTgl: it.ExplicitTgl,
		}
		applyExpenseAndBahanRules(&cp, activeKat, ref)
		applyItemDateRules(&cp, defaultDate, cp.RawText, nowWIB)

		aksiDef, ok := GetAction(cp.Aksi)
		if !ok || aksiDef.PrepareTulis == nil {
			msg := fmt.Sprintf("Catatan #%d: aksi '%s' tidak tersedia.", idx+1, cp.Aksi)
			CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, AksiMassal, "ditolak", 400, msg)
			return AsistenResponse{Status: "ditolak", Aksi: AksiMassal, Transkrip: transkrip, Pesan: msg}
		}
		if !UserHasAccess(aksiDef, uc.Role, uc.Permissions) {
			msg := fmt.Sprintf("Maaf, akun Anda tidak memiliki izin untuk catatan #%d (%s). Seluruh paket dibatalkan.", idx+1, aksiDef.Label)
			CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, AksiMassal, "ditolak", 403, msg)
			return AsistenResponse{Status: "ditolak", Aksi: AksiMassal, Transkrip: transkrip, Pesan: msg}
		}
		working = append(working, cp)
	}

	cache := loadExistingDataForBatch(ctx, uc)

	// Req 5: Ekspansi "Toko A lunas semua"
	working, _ = expandPelunasanSemua(ctx, uc, working, cache.Notas, ref)
	if len(working) > MaxBatchItems {
		msg := fmt.Sprintf("Setelah membuka seluruh nota pelunasan, jumlah catatan menjadi %d (maksimal %d). Mohon pecah menjadi beberapa bagian.", len(working), MaxBatchItems)
		CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, AksiMassal, "ditolak", 400, msg)
		return AsistenResponse{Status: "ditolak", Aksi: AksiMassal, Transkrip: transkrip, Pesan: msg}
	}

	// Req 5 & 6: Resolusi target nota (retur KIRIM belum diretur / pelunasan belum lunas)
	resolvedNotaIDs := make([]uint, len(working))
	preIssues := make(map[int]*BatchItemIssue)
	for i := range working {
		if working[i].Aksi == "tulis_ubah_nota" {
			nid, iss := resolveBatchNotaTarget(&working[i], cache.Notas, ref)
			resolvedNotaIDs[i] = nid
			if iss != nil {
				preIssues[i] = iss
			}
		}
	}

	// Req 7: Gabungkan beberapa perubahan pada nota_id yang sama (misal retur + lunas) menjadi SATU perubahan!
	if len(preIssues) == 0 {
		working = mergeSameNotaUpdates(working, resolvedNotaIDs, ref)
	} else {
		// Tetap gabungkan yang sudah punya nota_id jelas (sementara yang bermasalah tetap dipertahankan)
		mergedList := make([]BatchActionItem, 0, len(working))
		mergedIssues := make(map[int]*BatchItemIssue)
		notaPos := map[uint]int{}
		for i, it := range working {
			if iss, hasIss := preIssues[i]; hasIss {
				mergedIssues[len(mergedList)] = iss
				mergedList = append(mergedList, it)
				continue
			}
			nid := resolvedNotaIDs[i]
			if it.Aksi == "tulis_ubah_nota" && nid > 0 {
				if existingIdx, seen := notaPos[nid]; seen {
					tmp := mergeSameNotaUpdates([]BatchActionItem{mergedList[existingIdx], it}, []uint{nid, nid}, ref)
					mergedList[existingIdx] = tmp[0]
					continue
				}
				notaPos[nid] = len(mergedList)
			}
			mergedList = append(mergedList, it)
		}
		working = mergedList
		preIssues = mergedIssues
	}

	// Urutkan tampilan & eksekusi: 1=kas, 2=pembelian, 3=retur/pelunasan, 4=nota baru, 5=lainnya (stable sort)
	type indexedItem struct {
		origIdx int
		item    BatchActionItem
		preIss  *BatchItemIssue
		rank    int
		group   string
	}
	ordered := make([]indexedItem, len(working))
	for i, it := range working {
		rk, grp := batchOrderAndGroup(it.Aksi)
		ordered[i] = indexedItem{origIdx: i, item: it, preIss: preIssues[i], rank: rk, group: grp}
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].rank < ordered[j].rank
	})

	orderedItems := make([]BatchActionItem, len(ordered))
	var issues []BatchItemIssue
	var steps []BatchExecStep
	var allWarnings []string
	totalMasuk := 0.0
	totalKeluar := 0.0

	for idx, ord := range ordered {
		nomor := idx + 1
		it := ord.item
		orderedItems[idx] = it

		if ord.preIss != nil {
			iss := *ord.preIss
			iss.Nomor = nomor
			iss.ItemIndex = idx
			issues = append(issues, iss)
			continue
		}

		aksiDef, _ := GetAction(it.Aksi)
		prep := aksiDef.PrepareTulis(ctx, uc, it.Params, ref)
		if prep.Rejected {
			issues = append(issues, BatchItemIssue{
				Nomor:     nomor,
				ItemIndex: idx,
				Aksi:      it.Aksi,
				Message:   prep.Message,
				Rejected:  true,
			})
			continue
		}
		if prep.NeedsInput {
			if prep.DraftParams != nil {
				orderedItems[idx].Params = prep.DraftParams
			}
			field := ""
			if len(prep.MissingFields) > 0 {
				field = prep.MissingFields[0]
			}
			issues = append(issues, BatchItemIssue{
				Nomor:       nomor,
				ItemIndex:   idx,
				Aksi:        it.Aksi,
				Message:     prep.Message,
				Field:       field,
				ChoiceKey:   prep.ChoiceKey,
				ChoiceIndex: prep.ChoiceIndex,
				ChoiceField: prep.ChoiceField,
				Tombol:      prep.Tombol,
			})
			continue
		}
		if !prep.Ready {
			issues = append(issues, BatchItemIssue{
				Nomor:     nomor,
				ItemIndex: idx,
				Aksi:      it.Aksi,
				Message:   "Gagal menyiapkan catatan ini.",
				Rejected:  true,
			})
			continue
		}

		// Perbarui params terstandardisasi dari prep.DraftParams bila tersedia
		stepParams := it.Params
		if prep.DraftParams != nil {
			stepParams = prep.DraftParams
			orderedItems[idx].Params = prep.DraftParams
		}

		bodyBytes, _ := json.Marshal(prep.PayloadBody)
		ringkasan := buildConciseStepSummary(it.Aksi, stepParams, prep, cache)
		masuk, keluar := computeStepCashImpact(it.Aksi, stepParams, prep, cache)
		totalMasuk += masuk
		totalKeluar += keluar

		var stepWarns []string
		// Peringatan duplikat / mirip data yang sudah ada di DB
		for _, dw := range detectDuplicateWarnings(it.Aksi, stepParams, prep, cache) {
			stepWarns = append(stepWarns, fmt.Sprintf("⚠️ Nomor %d: %s", nomor, dw))
		}
		// Peringatan duplikat / ganda antar-catatan di dalam daftar massal yang sama
		for _, iw := range detectIntraBatchDuplicateWarnings(it.Aksi, stepParams, prep, steps) {
			stepWarns = append(stepWarns, fmt.Sprintf("⚠️ Nomor %d: %s", nomor, iw))
		}
		// Peringatan tanggal > 60 hari dengan tahun (Perbaikan 4)
		warnProbe := AppendDistantDateWarning("OK", stepParams, nowWIB)
		if warnProbe != "OK" {
			lines := strings.Split(strings.TrimPrefix(warnProbe, "OK\n\n"), "\n")
			for _, wl := range lines {
				if strings.TrimSpace(wl) != "" {
					stepWarns = append(stepWarns, fmt.Sprintf("Nomor %d: %s", nomor, strings.TrimSpace(wl)))
				}
			}
		}
		allWarnings = append(allWarnings, stepWarns...)

		steps = append(steps, BatchExecStep{
			Nomor:      nomor,
			ItemIndex:  idx,
			OrderRank:  ord.rank,
			GroupLabel: ord.group,
			Aksi:       it.Aksi,
			Method:     prep.Method,
			Path:       prep.Path,
			Body:       bodyBytes,
			SidikData:  prep.SidikData,
			Meta:       prep.Meta,
			Params:     stepParams,
			Ringkasan:  ringkasan,
			UangMasuk:  masuk,
			UangKeluar: keluar,
			Warnings:   stepWarns,
		})
	}

	// Req 8: Jika ada kekurangan / ambiguitas / error -> tanyakan SEMUA sekaligus dengan nomornya, simpan draf massal!
	if len(issues) > 0 {
		dp := BatchDraftPayload{
			SesiTanggal:    defaultDate,
			ActiveKategori: activeKat,
			Items:          orderedItems,
			Issues:         issues,
		}
		SaveBatchDraft(database.DB, uc, dp, now)

		var b strings.Builder
		b.WriteString(fmt.Sprintf("Ada %d dari %d catatan yang perlu dilengkapi / dikonfirmasi dulu (catatan lain tetap tersimpan di draf):\n", len(issues), len(orderedItems)))
		var buttons []TombolPilihan
		for _, iss := range issues {
			b.WriteString(fmt.Sprintf("\n• Nomor %d (%s): %s", iss.Nomor, shortAksiHint(orderedItems[iss.ItemIndex]), iss.Message))
			if len(issues) == 1 && len(iss.Tombol) > 0 {
				for _, btn := range iss.Tombol {
					buttons = append(buttons, TombolPilihan{
						Label: btn.Label,
						Nilai: fmt.Sprintf("batch_choice:%d:%s", iss.Nomor, btn.Nilai),
					})
				}
			} else if len(iss.Tombol) > 0 {
				for _, btn := range iss.Tombol {
					if len(buttons) < 8 {
						buttons = append(buttons, TombolPilihan{
							Label: fmt.Sprintf("#%d %s", iss.Nomor, btn.Label),
							Nilai: fmt.Sprintf("batch_choice:%d:%s", iss.Nomor, btn.Nilai),
						})
					}
				}
			}
		}
		b.WriteString("\n\nAnda bisa menjawab sekaligus, misalnya: 'semua tanggal 22', 'nomor 3 keju coklat', 'nomor 1 semua', atau 'nomor 4 hapus'.")
		msg := b.String()
		CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, AksiMassal, "draf", 0, truncateStr(msg, 300))
		return AsistenResponse{
			Status:    "draf",
			Aksi:      AksiMassal,
			Transkrip: transkrip,
			Pesan:     msg,
			Tombol:    buttons,
		}
	}

	// Req 9: Semua catatan siap -> susun SATU pratinjau bernomor, ringkas, dikelompokkan per jenis!
	saldoSebelum := cache.SaldoKas
	saldoSesudah := saldoSebelum + totalMasuk - totalKeluar
	previewText := formatBatchPreviewText(steps, totalMasuk, totalKeluar, saldoSebelum, saldoSesudah, cache.HasSaldo, cache.KasSyncOn, allWarnings)

	bp := BatchPreviewPayload{
		SesiTanggal:    defaultDate,
		ActiveKategori: activeKat,
		Items:          orderedItems,
		Steps:          steps,
		PreviewText:    previewText,
		TotalMasuk:     totalMasuk,
		TotalKeluar:    totalKeluar,
		SaldoSebelum:   saldoSebelum,
		SaldoSesudah:   saldoSesudah,
		HasSaldo:       cache.HasSaldo,
		Warnings:       allWarnings,
	}
	pendingID, err := SaveBatchPreview(database.DB, uc, bp, now)
	if err != nil {
		CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, AksiMassal, "gagal", 500, err.Error())
		return AsistenResponse{Status: "gagal", Aksi: AksiMassal, Transkrip: transkrip, Pesan: "Gagal menyiapkan pratinjau massal."}
	}
	CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, AksiMassal, "dipratinjau", 0, truncateStr(previewText, 300))
	return AsistenResponse{
		Status:    "dipratinjau",
		Aksi:      AksiMassal,
		Transkrip: transkrip,
		PendingID: pendingID,
		Pesan:     previewText,
	}
}

func shortAksiHint(it BatchActionItem) string {
	switch it.Aksi {
	case "tulis_catat_kas":
		ket := getParamString(it.Params, "keterangan")
		if ket != "" {
			return "Kas: " + truncateStr(ket, 28)
		}
		return "Kas"
	case "tulis_catat_pembelian":
		if arr, ok := it.Params["items"].([]interface{}); ok && len(arr) > 0 {
			if m, ok := arr[0].(map[string]interface{}); ok {
				if b := getParamString(m, "bahan"); b != "" {
					return "Pembelian: " + truncateStr(b, 28)
				}
			}
		}
		return "Pembelian"
	case "tulis_ubah_nota":
		toko := getParamString(it.Params, "toko", "no_nota")
		if toko != "" {
			return "Ubah Nota: " + truncateStr(toko, 28)
		}
		return "Ubah Nota"
	case "tulis_buat_nota":
		toko := getParamString(it.Params, "toko")
		if toko != "" {
			return "Nota Baru: " + truncateStr(toko, 28)
		}
		return "Nota Baru"
	default:
		return it.Aksi
	}
}

func formatBatchPreviewText(steps []BatchExecStep, totalMasuk, totalKeluar, saldoSebelum, saldoSesudah float64, hasSaldo, kasSyncOn bool, warnings []string) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("Pratinjau Input Massal (%d catatan — berlaku 15 menit):\n", len(steps)))

	lastGroup := ""
	groupCounts := map[string]int{}
	var groupOrder []string
	for _, st := range steps {
		if st.GroupLabel != lastGroup {
			b.WriteString(fmt.Sprintf("\n[%s]\n", st.GroupLabel))
			lastGroup = st.GroupLabel
		}
		if groupCounts[st.GroupLabel] == 0 {
			groupOrder = append(groupOrder, st.GroupLabel)
		}
		groupCounts[st.GroupLabel]++
		b.WriteString(fmt.Sprintf("%d. %s\n", st.Nomor, st.Ringkasan))
	}

	var countParts []string
	for _, g := range groupOrder {
		countParts = append(countParts, fmt.Sprintf("%s: %d", g, groupCounts[g]))
	}
	b.WriteString(fmt.Sprintf("\nRingkasan (%d catatan — %s):", len(steps), strings.Join(countParts, ", ")))
	b.WriteString(fmt.Sprintf("\n• Total Uang Masuk: %s | Total Uang Keluar: %s", FormatRupiah(totalMasuk), FormatRupiah(totalKeluar)))
	if hasSaldo {
		b.WriteString(fmt.Sprintf("\n• Perkiraan Saldo Kas: %s → %s", FormatRupiah(saldoSebelum), FormatRupiah(saldoSesudah)))
	}
	if !kasSyncOn {
		b.WriteString("\n• Info: Sinkronisasi kas otomatis (ENABLE_KAS_SYNC) sedang NONAKTIF; pelunasan & pembelian lunas tidak mengubah saldo kas otomatis.")
	}
	if len(warnings) > 0 {
		b.WriteString("\n\nPeringatan:\n" + strings.Join(warnings, "\n"))
	}
	b.WriteString("\n\nKoreksi cepat: 'nomor 2 jadi 12', 'nomor 4 hapus', 'tambah parkir 2 ribu', atau klik Simpan / Batal.")
	return b.String()
}

// =============================================================================
// PENYELESAIAN KEKURANGAN DRAF MASSAL (REQ 8) & KOREKSI PRATINJAU MASSAL (REQ 9)
// =============================================================================

var (
	reBatchChoiceBtn   = regexp.MustCompile(`^batch_choice:(\d+):(.+)$`)
	reSemuaTanggal     = regexp.MustCompile(`(?i)^semua\s+(?:tanggal|tgl\.?)\s+(.+)$`)
	reSemuaLunas       = regexp.MustCompile(`(?i)^semua\s+(lunas|sudah\s+lunas|belum\s+lunas|hutang)$`)
	reNomorHapus       = regexp.MustCompile(`(?i)^(?:(?:nomor|no\.?|#)\s*(\d+)\s+(?:hapus|dihapus|hapuskan|tidak\s+jadi|gak\s+jadi|ga\s+jadi|buang|dibuang|hilangkan|dihilangkan|batal|dibatalkan)|(?:hapus|dihapus|hapuskan|buang|dibuang|hilangkan)\s+(?:nomor|no\.?|#)\s*(\d+))$`)
	reNomorJadi        = regexp.MustCompile(`(?i)^(?:nomor|no\.?|#)\s*(\d+)\s+(?:jadi|ubah\s+jadi|ganti\s+jadi|diganti(?:\s+jadi)?)\s+(.+)$`)
	reNomorDirectReply = regexp.MustCompile(`(?i)^(?:nomor|no\.?|#)\s*(\d+)\s*[:\-]?\s+(.+)$`)
)

func parseRupiahNumber(s string) (float64, bool) {
	l := strings.ToLower(strings.TrimSpace(s))
	l = strings.ReplaceAll(l, "rp", "")
	l = strings.TrimSpace(l)
	mult := 1.0
	switch {
	case strings.HasSuffix(l, " juta") || strings.HasSuffix(l, " jt") || strings.HasSuffix(l, "juta") || strings.HasSuffix(l, "jt"):
		mult = 1000000
		l = regexp.MustCompile(`(?i)\s*(?:juta|jt)$`).ReplaceAllString(l, "")
	case strings.HasSuffix(l, " ribu") || strings.HasSuffix(l, " rb") || strings.HasSuffix(l, "ribu") || strings.HasSuffix(l, "rb") || strings.HasSuffix(l, "k"):
		mult = 1000
		l = regexp.MustCompile(`(?i)\s*(?:ribu|rb|k)$`).ReplaceAllString(l, "")
	}
	l = strings.TrimSpace(l)
	f, ok := getParamFloat(map[string]interface{}{"v": l}, "v")
	if !ok {
		return 0, false
	}
	return f * mult, true
}

func applyQuickFixToBatchItem(it *BatchActionItem, iss *BatchItemIssue, reply string, ref ReferenceData, nowWIB time.Time) bool {
	r := strings.TrimSpace(reply)
	if r == "" {
		return false
	}
	l := strings.ToLower(r)

	// Tombol / kata "semua" untuk pelunasan banyak nota
	if r == "semua_nota:true" || l == "semua" || l == "semuanya" || l == "lunas semua" {
		if it.Aksi == "tulis_ubah_nota" {
			delete(it.Params, "nota_id")
			it.Params["semua_nota"] = true
			return true
		}
	}

	// Pilihan tombol langsung (toko_id:, nota_id:, pilih_item:, tanggal, status lunas, dll)
	if strings.HasPrefix(r, "nota_id:") {
		if id, err := strconv.Atoi(strings.TrimPrefix(r, "nota_id:")); err == nil && id > 0 {
			it.Params["nota_id"] = id
			return true
		}
	}
	if strings.HasPrefix(r, "toko_id:") {
		if id, err := strconv.Atoi(strings.TrimPrefix(r, "toko_id:")); err == nil && id > 0 {
			if name := lookupRefNameByID("toko", uint(id), ref); name != "" {
				it.Params["toko"] = name
				return true
			}
		}
	}
	if strings.HasPrefix(r, "pilih_item:") && iss != nil && iss.ChoiceKey != "" {
		parts := strings.Split(r, ":")
		if len(parts) == 3 {
			idx, _ := strconv.Atoi(parts[1])
			id, _ := strconv.Atoi(parts[2])
			var name string
			if iss.ChoiceField == "barang" {
				name = lookupRefNameByID("barang", uint(id), ref)
			} else {
				name = lookupRefNameByID("bahan", uint(id), ref)
			}
			if name != "" {
				if arr, ok := it.Params[iss.ChoiceKey].([]interface{}); ok && idx >= 0 && idx < len(arr) {
					if m, ok := arr[idx].(map[string]interface{}); ok {
						m[iss.ChoiceField] = name
						return true
					}
				}
			}
		}
	}

	// Status lunas
	if l == "lunas" || l == "sudah lunas" || l == "status lunas" {
		it.Params["is_lunas"] = true
		return true
	}
	if l == "belum lunas" || l == "status belum lunas" || l == "hutang" {
		it.Params["is_lunas"] = false
		return true
	}

	// Harga total vs satuan (pembelian)
	if l == "total" || l == "harga total" || l == "jenis_harga total" {
		if arr, ok := it.Params["items"].([]interface{}); ok {
			for _, el := range arr {
				if m, ok := el.(map[string]interface{}); ok {
					m["jenis_harga"] = "total"
				}
			}
			return true
		}
	}
	if l == "satuan" || l == "per satuan" || l == "harga satuan" || l == "jenis_harga satuan" {
		if arr, ok := it.Params["items"].([]interface{}); ok {
			for _, el := range arr {
				if m, ok := el.(map[string]interface{}); ok {
					m["jenis_harga"] = "satuan"
				}
			}
			return true
		}
	}

	// Tombol "Hari ini"/"Kemarin" dari DateLunasQuickButtons bernilai "tanggal_lunas YYYY-MM-DD"
	switch it.Aksi {
	case "tulis_ubah_nota", "tulis_ubah_status_pembelian", "tulis_ubah_pesanan":
		if m := reTanggalLunasBtn.FindStringSubmatch(r); len(m) == 2 && IsValidDateYYYYMMDD(m[1]) {
			r = m[1]
		}
	}

	// Tanggal
	if tgl, ok := parsePhraseDate(r, nowWIB); ok {
		if iss != nil && iss.Field == "tanggal_lunas" {
			it.Params["tanggal_lunas"] = tgl
			if it.Aksi == "tulis_ubah_pesanan" {
				it.ExplicitTgl = true
			}
		} else if it.Aksi == "tulis_buat_nota" || it.Aksi == "tulis_buat_pesanan" {
			it.Params["tanggal_kirim"] = tgl
		} else if lunasPO, _ := getParamBool(it.Params, "is_lunas", "lunas"); it.Aksi == "tulis_ubah_pesanan" && lunasPO {
			it.Params["tanggal_lunas"] = tgl
			it.ExplicitTgl = true
		} else if it.Aksi == "tulis_ubah_nota" || it.Aksi == "tulis_ubah_status_pembelian" {
			it.Params["tanggal_lunas"] = tgl
		} else {
			it.Params["tanggal"] = tgl
		}
		return true
	}

	// Pilihan ambigu barang / bahan / toko / resep berdasarkan nama
	if iss != nil && iss.ChoiceKey == "items" && iss.ChoiceField == "barang" {
		if hit, _ := matchBarangFromRef(r, ref); hit != nil {
			if arr, ok := it.Params["items"].([]interface{}); ok && iss.ChoiceIndex >= 0 && iss.ChoiceIndex < len(arr) {
				if m, ok := arr[iss.ChoiceIndex].(map[string]interface{}); ok {
					m["barang"] = hit.NamaBarang
					return true
				}
			}
		}
	}
	if iss != nil && iss.ChoiceKey == "items" && iss.ChoiceField == "bahan" {
		if hit, _ := matchBahanFromRef(r, ref); hit != nil {
			if arr, ok := it.Params["items"].([]interface{}); ok && iss.ChoiceIndex >= 0 && iss.ChoiceIndex < len(arr) {
				if m, ok := arr[iss.ChoiceIndex].(map[string]interface{}); ok {
					m["bahan"] = hit.NamaBahan
					return true
				}
			}
		}
	}
	if iss != nil && iss.Field == "toko" {
		if hit, _ := matchTokoFromRef(r, ref); hit != nil {
			it.Params["toko"] = hit.NamaToko
			return true
		}
	}
	if iss != nil && iss.Field == "resep" {
		if hit, _ := matchResepFromRef(r, ref); hit != nil {
			it.Params["resep"] = hit.NamaResep
			return true
		}
	}
	if iss != nil && iss.Field == "nota_id" {
		// Cocokkan teks terhadap label tombol pilihan nota
		if val, ok := matchDraftChoiceByText(&DraftPayload{ChoiceOptions: iss.Tombol}, r, ref); ok {
			return applyQuickFixToBatchItem(it, iss, val, ref, nowWIB)
		}
	}

	// Fallback barang / bahan jika item punya barang/bahan ambigu walau iss nil
	if hit, _ := matchBarangFromRef(r, ref); hit != nil && (it.Aksi == "tulis_buat_nota" || it.Aksi == "tulis_ubah_nota" || it.Aksi == "tulis_buat_pesanan") {
		if arr, ok := it.Params["items"].([]interface{}); ok && len(arr) == 1 {
			if m, ok := arr[0].(map[string]interface{}); ok {
				m["barang"] = hit.NamaBarang
				return true
			}
		}
	}
	if hit, _ := matchBahanFromRef(r, ref); hit != nil && it.Aksi == "tulis_catat_pembelian" {
		if arr, ok := it.Params["items"].([]interface{}); ok && len(arr) == 1 {
			if m, ok := arr[0].(map[string]interface{}); ok {
				m["bahan"] = hit.NamaBahan
				return true
			}
		}
	}

	return false
}

// TryHandleBatchDraftReply menangani balasan pengguna terhadap draf massal (kekurangan/ambiguitas).
func TryHandleBatchDraftReply(ctx context.Context, uc UserContext, draft *BatchDraftPayload, rawInput string, ref ReferenceData) (AsistenResponse, bool) {
	if draft == nil {
		return AsistenResponse{}, false
	}
	nowWIB := NowWIB()
	trimmed := CleanCommandTranscriptWithRef(rawInput, ref)
	if trimmed == "" {
		return AsistenResponse{}, false
	}
	if !reNomorHapus.MatchString(trimmed) && IsCancelPhrase(trimmed) {
		CancelActiveBatchDrafts(database.DB, uc.AdminID, uc.Kanal)
		msg := "Draf massal dibatalkan. Tidak ada data yang disimpan."
		CatatLogAsisten(uc.AdminID, uc.Kanal, rawInput, AksiMassal, "dibatalkan", 0, msg)
		return AsistenResponse{Status: "dibatalkan", Aksi: AksiMassal, Pesan: msg}, true
	}

	items := make([]BatchActionItem, len(draft.Items))
	for i, it := range draft.Items {
		items[i] = BatchActionItem{
			Aksi: it.Aksi, Params: cloneParams(it.Params), RawText: it.RawText,
			AutoDate: it.AutoDate, ActiveKat: it.ActiveKat, ExplicitTgl: it.ExplicitTgl,
		}
	}
	issueByNo := map[int]*BatchItemIssue{}
	for i := range draft.Issues {
		iss := draft.Issues[i]
		issueByNo[iss.Nomor] = &iss
	}

	// 1. Callback tombol "batch_choice:<nomor>:<nilai>"
	if m := reBatchChoiceBtn.FindStringSubmatch(trimmed); len(m) == 3 {
		no, _ := strconv.Atoi(m[1])
		val := m[2]
		if no >= 1 && no <= len(items) {
			if applyQuickFixToBatchItem(&items[no-1], issueByNo[no], val, ref, nowWIB) {
				return FinalizeBatchItems(ctx, uc, items, draft.SesiTanggal, draft.ActiveKategori, ref, trimmed, ""), true
			}
		}
	}

	// Pecah input multi-baris atau dipisah koma/titik-koma (mis. "semua tanggal 22, nomor 3 keju coklat")
	rawParts := splitBatchReplyClauses(trimmed)
	anyApplied := false
	deleteIdx := map[int]bool{}

	for _, part := range rawParts {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		// "semua tanggal 22" / "semua tanggal kemarin" / "semua tanggal 2026-12-22"
		if m := reSemuaTanggal.FindStringSubmatch(p); len(m) == 2 {
			if tgl, ok := parsePhraseDate(m[1], nowWIB); ok {
				for i := range items {
					iss := issueByNo[i+1]
					if iss != nil && (iss.Field == "tanggal" || iss.Field == "tanggal_kirim" || iss.Field == "tanggal_lunas") {
						applyQuickFixToBatchItem(&items[i], iss, "tanggal "+tgl, ref, nowWIB)
						anyApplied = true
					} else if getParamString(items[i].Params, "tanggal", "tanggal_kirim") == "" &&
						items[i].Aksi != "tulis_ubah_nota" && items[i].Aksi != "tulis_ubah_status_pembelian" && items[i].Aksi != "tulis_ubah_pesanan" {
						applyQuickFixToBatchItem(&items[i], nil, "tanggal "+tgl, ref, nowWIB)
						anyApplied = true
					}
				}
				continue
			}
		}
		// "semua lunas" / "semua belum lunas"
		if m := reSemuaLunas.FindStringSubmatch(p); len(m) == 2 {
			lunasVal := !strings.Contains(strings.ToLower(m[1]), "belum") && !strings.Contains(strings.ToLower(m[1]), "hutang")
			for i := range items {
				if items[i].Aksi == "tulis_catat_pembelian" || items[i].Aksi == "tulis_ubah_nota" || items[i].Aksi == "tulis_buat_nota" {
					items[i].Params["is_lunas"] = lunasVal
					anyApplied = true
				}
			}
			continue
		}
		// "nomor 4 hapus"
		if m := reNomorHapus.FindStringSubmatch(p); len(m) >= 3 {
			numStr := m[1]
			if numStr == "" {
				numStr = m[2]
			}
			if no, err := strconv.Atoi(numStr); err == nil && no >= 1 && no <= len(items) {
				deleteIdx[no-1] = true
				anyApplied = true
				continue
			}
		}
		// "nomor 3 keju coklat" / "nomor 2 tanggal 22" / "nomor 1 semua"
		if m := reNomorDirectReply.FindStringSubmatch(p); len(m) == 3 {
			no, _ := strconv.Atoi(m[1])
			val := strings.TrimSpace(m[2])
			if no >= 1 && no <= len(items) {
				if applyQuickFixToBatchItem(&items[no-1], issueByNo[no], val, ref, nowWIB) {
					anyApplied = true
				}
			}
			continue
		}
		// Jika hanya ada 1 issue dan pengguna langsung menjawab tanpa menyebut nomor
		if len(draft.Issues) == 1 {
			iss := draft.Issues[0]
			if iss.Nomor >= 1 && iss.Nomor <= len(items) {
				if applyQuickFixToBatchItem(&items[iss.Nomor-1], &iss, p, ref, nowWIB) {
					anyApplied = true
				}
			}
		}
	}

	if !anyApplied {
		return AsistenResponse{}, false
	}

	if len(deleteIdx) > 0 {
		var kept []BatchActionItem
		for i, it := range items {
			if !deleteIdx[i] {
				kept = append(kept, it)
			}
		}
		items = kept
	}
	if len(items) == 0 {
		CancelActiveBatchDrafts(database.DB, uc.AdminID, uc.Kanal)
		return AsistenResponse{Status: "dibatalkan", Aksi: AksiMassal, Pesan: "Semua catatan dihapus. Tidak ada data yang disimpan."}, true
	}
	return FinalizeBatchItems(ctx, uc, items, draft.SesiTanggal, draft.ActiveKategori, ref, trimmed, ""), true
}

// TryHandleBatchPreviewCorrection menangani koreksi pada pratinjau massal aktif (Req 9 & Perbaikan 6):
// - "nomor 2 jadi 12" / "Nomor dua, jadi dua belas."
// - "nomor 4 hapus" / "nomor empat, dihapus."
// - "tambah parkir 2 ribu"
// - "Toko B keju 9." / "Toko B kejunya jadi 9"
// Setiap koreksi membatalkan pratinjau lama dan membentuk pratinjau baru.
func TryHandleBatchPreviewCorrection(ctx context.Context, uc UserContext, bp *BatchPreviewPayload, rawInput string, ref ReferenceData) (AsistenResponse, bool) {
	if bp == nil {
		return AsistenResponse{}, false
	}
	trimmed := CleanCommandTranscriptWithRef(rawInput, ref)
	if trimmed == "" {
		return AsistenResponse{}, false
	}
	if !reNomorHapus.MatchString(trimmed) && IsCancelPhrase(trimmed) {
		CancelActivePreviews(database.DB, uc.AdminID, uc.Kanal)
		msg := "Pratinjau massal dibatalkan. Tidak ada data yang disimpan."
		CatatLogAsisten(uc.AdminID, uc.Kanal, rawInput, AksiMassal, "dibatalkan", 0, msg)
		return AsistenResponse{Status: "dibatalkan", Aksi: AksiMassal, Pesan: msg}, true
	}

	items := make([]BatchActionItem, len(bp.Items))
	for i, it := range bp.Items {
		items[i] = BatchActionItem{
			Aksi: it.Aksi, Params: cloneParams(it.Params), RawText: it.RawText,
			AutoDate: it.AutoDate, ActiveKat: it.ActiveKat, ExplicitTgl: it.ExplicitTgl,
		}
	}

	// 1. "nomor 4 hapus" / "hapus nomor 4"
	if m := reNomorHapus.FindStringSubmatch(trimmed); len(m) >= 3 {
		numStr := m[1]
		if numStr == "" {
			numStr = m[2]
		}
		no, _ := strconv.Atoi(numStr)
		if no < 1 || no > len(items) {
			return AsistenResponse{Status: "tanya_balik", Aksi: AksiMassal, Pesan: fmt.Sprintf("Nomor %d tidak ada (daftar saat ini bernomor 1 sampai %d).", no, len(items))}, true
		}
		kept := make([]BatchActionItem, 0, len(items)-1)
		for i, it := range items {
			if i != no-1 {
				kept = append(kept, it)
			}
		}
		if len(kept) == 0 {
			CancelActivePreviews(database.DB, uc.AdminID, uc.Kanal)
			return AsistenResponse{Status: "dibatalkan", Aksi: AksiMassal, Pesan: "Catatan terakhir dihapus. Tidak ada data yang disimpan."}, true
		}
		return FinalizeBatchItems(ctx, uc, kept, bp.SesiTanggal, bp.ActiveKategori, ref, trimmed, ""), true
	}

	// 2. "nomor 2 jadi 12" / "nomor 2 jadi 50 ribu"
	if m := reNomorJadi.FindStringSubmatch(trimmed); len(m) == 3 {
		no, _ := strconv.Atoi(m[1])
		valStr := strings.TrimSpace(m[2])
		if no < 1 || no > len(items) {
			return AsistenResponse{Status: "tanya_balik", Aksi: AksiMassal, Pesan: fmt.Sprintf("Nomor %d tidak ada (daftar saat ini bernomor 1 sampai %d).", no, len(items))}, true
		}
		target := &items[no-1]
		if num, ok := parseRupiahNumber(valStr); ok && num > 0 {
			switch target.Aksi {
			case "tulis_catat_kas":
				target.Params["nominal"] = num
				return FinalizeBatchItems(ctx, uc, items, bp.SesiTanggal, bp.ActiveKategori, ref, trimmed, ""), true
			case "tulis_buat_nota", "tulis_ubah_nota":
				if arr, ok := target.Params["items"].([]interface{}); ok && len(arr) == 1 {
					if im, ok := arr[0].(map[string]interface{}); ok {
						if isReturRequest(target.Params) {
							im["banyak_retur"] = int(math.Round(num))
						} else {
							im["banyak_kirim"] = int(math.Round(num))
						}
						return FinalizeBatchItems(ctx, uc, items, bp.SesiTanggal, bp.ActiveKategori, ref, trimmed, ""), true
					}
				}
				return AsistenResponse{
					Status: "tanya_balik",
					Aksi:   AksiMassal,
					Pesan:  fmt.Sprintf("Catatan nomor %d memiliki lebih dari satu barang. Sebutkan nama barang yang ingin diubah (misalnya: 'nomor %d roti keju jadi %s').", no, no, FormatAngka(num)),
				}, true
			case "tulis_catat_pembelian":
				if arr, ok := target.Params["items"].([]interface{}); ok && len(arr) == 1 {
					if im, ok := arr[0].(map[string]interface{}); ok {
						if num >= 1000 {
							im["harga"] = num
						} else {
							im["qty"] = num
						}
						return FinalizeBatchItems(ctx, uc, items, bp.SesiTanggal, bp.ActiveKategori, ref, trimmed, ""), true
					}
				}
			case "tulis_produksi_masak":
				target.Params["jumlah_batch"] = num
				return FinalizeBatchItems(ctx, uc, items, bp.SesiTanggal, bp.ActiveKategori, ref, trimmed, ""), true
			case "tulis_produksi_matang":
				target.Params["qty_matang"] = int(math.Round(num))
				return FinalizeBatchItems(ctx, uc, items, bp.SesiTanggal, bp.ActiveKategori, ref, trimmed, ""), true
			case "tulis_barang_rusak":
				target.Params["qty"] = int(math.Round(num))
				return FinalizeBatchItems(ctx, uc, items, bp.SesiTanggal, bp.ActiveKategori, ref, trimmed, ""), true
			}
		}
		// Cek pola "<barang> jadi <angka>" di dalam "nomor N <barang> jadi <angka>"
		if sm := regexp.MustCompile(`(?i)^(.+?)\s+(\d+(?:[.,]\d+)?)$`).FindStringSubmatch(valStr); len(sm) == 3 {
			brgQ := strings.TrimSpace(sm[1])
			if qty, ok := parseRupiahNumber(sm[2]); ok && qty > 0 {
				if updateSingleItemQtyInNota(target, brgQ, int(math.Round(qty)), ref) {
					return FinalizeBatchItems(ctx, uc, items, bp.SesiTanggal, bp.ActiveKategori, ref, trimmed, ""), true
				}
			}
		}
		return AsistenResponse{
			Status: "tanya_balik",
			Aksi:   AksiMassal,
			Pesan:  fmt.Sprintf("Koreksi untuk nomor %d belum jelas ('%s'). Mohon sebutkan nilai atau barang yang ingin diubah.", no, valStr),
		}, true
	}

	// 3. "tambah <keterangan> <nominal>" (kas keluar cepat, mis. "tambah parkir 2 ribu")
	if m := regexp.MustCompile(`(?i)^tambah(?:kan)?\s+(.+?)\s+(\d[\d.,]*(?:\s*(?:ribu|rb|juta|jt|k))?)$`).FindStringSubmatch(trimmed); len(m) == 3 {
		ket := strings.TrimSpace(m[1])
		if nom, ok := parseRupiahNumber(m[2]); ok && nom > 0 && ket != "" {
			// Pastikan bukan "tambah <toko> <barang> <qty>" (bila angka kecil <= 500 dan bukan ribu/rb/jt)
			lAmt := strings.ToLower(m[2])
			hasMoneyUnit := strings.Contains(lAmt, "ribu") || strings.Contains(lAmt, "rb") || strings.Contains(lAmt, "jt") || strings.Contains(lAmt, "juta") || strings.Contains(lAmt, "k") || nom >= 1000
			if hasMoneyUnit {
				kat := bp.ActiveKategori
				if kat == "" {
					kat = "RUMAH_TANGGA"
				}
				tglTambah := bp.SesiTanggal
				if tglTambah == "" {
					tglTambah = inferCommonBatchDate(items)
				}
				items = append(items, BatchActionItem{
					Aksi: "tulis_catat_kas",
					Params: map[string]interface{}{
						"jenis":      "KELUAR",
						"kategori":   kat,
						"nominal":    nom,
						"tanggal":    tglTambah,
						"keterangan": ket,
					},
					RawText:  trimmed,
					AutoDate: tglTambah,
				})
				return FinalizeBatchItems(ctx, uc, items, tglTambah, bp.ActiveKategori, ref, trimmed, ""), true
			}
		}
	}

	// 4. "<Toko> <barang>[nya] [jadi] <angka>" (mis. "Toko B keju 9.", "Toko B kejunya jadi 9")
	if !hasExplicitAddPhrase(trimmed) {
		if m := regexp.MustCompile(`(?i)^(.+?)(?:\s+(?:jadi|ubah\s+jadi|ganti\s+jadi|diganti))?\s+(\d+)(?:\s*(?:pcs|biji|buah|saja|aja))?$`).FindStringSubmatch(trimmed); len(m) == 3 {
			prefix := strings.TrimSpace(m[1])
			qty, _ := strconv.Atoi(m[2])
			if qty > 0 && !strings.HasPrefix(strings.ToLower(prefix), "nomor ") && !strings.HasPrefix(strings.ToLower(prefix), "no ") {
				var matchedIdxs []int
				var matchedBrg string
				for i, it := range items {
					if it.Aksi != "tulis_buat_nota" && it.Aksi != "tulis_ubah_nota" {
						continue
					}
					tokoName := getParamString(it.Params, "toko")
					if tokoName == "" {
						continue
					}
					nPref := NormalizeText(prefix)
					nToko := NormalizeText(tokoName)
					if !strings.Contains(nPref, nToko) {
						continue
					}
					remBrg := strings.TrimSpace(strings.Replace(nPref, nToko, "", 1))
					// Bersihkan kata sambung dan akhiran kepemilikan "-nya" (mis. "kejunya" -> "keju")
					remBrg = strings.TrimSpace(reTokoPossessive.ReplaceAllString(remBrg, "$1"))
					remBrg = strings.TrimSpace(regexp.MustCompile(`(?i)\b(nota|barang|roti\s+yang|yang|untuk|ubah|ganti)\b`).ReplaceAllString(remBrg, ""))
					remBrg = strings.Join(strings.Fields(remBrg), " ")
					if remBrg == "" {
						continue
					}
					if hasMatchingBarangInNota(&items[i], remBrg, ref) {
						matchedIdxs = append(matchedIdxs, i)
						matchedBrg = remBrg
					}
				}
				if len(matchedIdxs) == 1 {
					if updateSingleItemQtyInNota(&items[matchedIdxs[0]], matchedBrg, qty, ref) {
						return FinalizeBatchItems(ctx, uc, items, bp.SesiTanggal, bp.ActiveKategori, ref, rawInput, ""), true
					}
				} else if len(matchedIdxs) > 1 {
					var nums []string
					for _, idx := range matchedIdxs {
						nums = append(nums, fmt.Sprintf("nomor %d", idx+1))
					}
					return AsistenResponse{
						Status: "tanya_balik",
						Aksi:   AksiMassal,
						Pesan:  fmt.Sprintf("Ada beberapa catatan yang cocok (%s). Sebutkan nomor catatan yang ingin diubah.", strings.Join(nums, ", ")),
					}, true
				}
			}
		}
	}

	return AsistenResponse{}, false
}

func hasMatchingBarangInNota(it *BatchActionItem, brgQ string, ref ReferenceData) bool {
	arr, ok := it.Params["items"].([]interface{})
	if !ok {
		return false
	}
	for _, el := range arr {
		if m, ok := el.(map[string]interface{}); ok {
			if itemMatchesQueryName(m, brgQ, ref) {
				return true
			}
		}
	}
	return false
}

func updateSingleItemQtyInNota(it *BatchActionItem, brgQ string, newQty int, ref ReferenceData) bool {
	arr, ok := it.Params["items"].([]interface{})
	if !ok {
		return false
	}
	hitIdx := -1
	for i, el := range arr {
		if m, ok := el.(map[string]interface{}); ok {
			if itemMatchesQueryName(m, brgQ, ref) {
				if hitIdx >= 0 {
					return false // ambigu
				}
				hitIdx = i
			}
		}
	}
	if hitIdx < 0 {
		return false
	}
	m := arr[hitIdx].(map[string]interface{})
	if isReturRequest(it.Params) {
		m["banyak_retur"] = newQty
	} else {
		m["banyak_kirim"] = newQty
	}
	return true
}

// handleAppendToActiveSesi menambahkan satu atau banyak catatan dari pesan/suara ke sesi harian aktif
// tanpa menutup sesi, memperpanjang masa berlaku 60 menit, dan membalas singkat apa yang ditambahkan + totalnya.
func handleAppendToActiveSesi(uc UserContext, sesiRec *models.AsistenPending, sesi *SesiHarianPayload, intent *GeminiIntentResult, effectiveText, logInput string, ref ReferenceData, now time.Time) AsistenResponse {
	var rawSubs []GeminiSubAction
	if len(intent.DaftarAksi) > 0 {
		rawSubs = intent.DaftarAksi
	} else if intent.Aksi != "" {
		rawSubs = []GeminiSubAction{{Aksi: intent.Aksi, Params: intent.Params}}
	}
	if len(rawSubs) == 0 {
		return AsistenResponse{
			Status:    "sesi",
			Aksi:      AksiSesiHarian,
			Transkrip: intent.Transkrip,
			Pesan:     fmt.Sprintf("Tidak ada catatan baru yang terbaca (sesi tanggal %s tetap aktif dengan %d catatan). Kirim catatan lagi atau ketik 'selesai'.", FormatTanggalIndo(sesi.Tanggal), len(sesi.Items)),
		}
	}

	if len(sesi.Items)+len(rawSubs) > MaxBatchItems {
		msg := fmt.Sprintf("Total catatan akan menjadi %d (melebihi batas maksimal %d catatan per sesi). Mohon selesaikan sesi ini dulu ('selesai') lalu buat sesi baru untuk sisanya.", len(sesi.Items)+len(rawSubs), MaxBatchItems)
		CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, AksiSesiHarian, "ditolak", 400, msg)
		return AsistenResponse{Status: "ditolak", Aksi: AksiSesiHarian, Transkrip: intent.Transkrip, Pesan: msg}
	}

	// Perbarui kategori pengeluaran aktif jika ada header baru ("rumah tangga:", "bahan:", dll)
	if kat := normalizeKategoriKas(intent.KategoriAktif); kat != "" {
		sesi.ActiveKategori = kat
	} else if kat := extractLastKategoriHeader(effectiveText); kat != "" {
		sesi.ActiveKategori = kat
	}

	nowWIB := NowWIB()
	var added []BatchActionItem
	var addedSummaries []string

	for idx, sub := range rawSubs {
		if !IsAllowedBatchAction(sub.Aksi) {
			msg := fmt.Sprintf("Catatan #%d (%s) tidak boleh masuk sesi massal — hapus, batal, pulihkan, opname, pecah barang, dan master harus dijalankan satu per satu di luar sesi.", idx+1, sub.Aksi)
			CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, AksiSesiHarian, "ditolak", 400, msg)
			return AsistenResponse{Status: "ditolak", Aksi: AksiSesiHarian, Transkrip: intent.Transkrip, Pesan: msg}
		}
		p := cloneParams(sub.Params)
		explicitTgl := false
		if sub.Aksi == "tulis_ubah_nota" || sub.Aksi == "tulis_ubah_status_pembelian" {
			t := getParamString(p, "tanggal", "tanggal_kirim")
			if t != "" && t != sesi.Tanggal {
				explicitTgl = true
			}
		}
		if rapikanLunasPesanan(sub.Aksi, p, effectiveText, len(rawSubs) == 1, false, false, nowWIB) {
			explicitTgl = true
		}
		item := BatchActionItem{
			Aksi:        sub.Aksi,
			Params:      p,
			RawText:     effectiveText,
			AutoDate:    sesi.Tanggal,
			ActiveKat:   sesi.ActiveKategori,
			ExplicitTgl: explicitTgl,
		}
		applyExpenseAndBahanRules(&item, sesi.ActiveKategori, ref)
		applyItemDateRules(&item, sesi.Tanggal, effectiveText, nowWIB)

		aksiDef, ok := GetAction(item.Aksi)
		if !ok || aksiDef.PrepareTulis == nil {
			msg := fmt.Sprintf("Catatan #%d: aksi '%s' tidak dikenal.", idx+1, item.Aksi)
			return AsistenResponse{Status: "ditolak", Aksi: AksiSesiHarian, Transkrip: intent.Transkrip, Pesan: msg}
		}
		if !UserHasAccess(aksiDef, uc.Role, uc.Permissions) {
			msg := fmt.Sprintf("Maaf, akun Anda tidak memiliki izin untuk '%s'. Catatan tidak ditambahkan ke sesi.", aksiDef.Label)
			CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, AksiSesiHarian, "ditolak", 403, msg)
			return AsistenResponse{Status: "ditolak", Aksi: AksiSesiHarian, Transkrip: intent.Transkrip, Pesan: msg}
		}
		added = append(added, item)
		addedSummaries = append(addedSummaries, "• "+shortItemAddedLine(item))
	}

	sesi.Items = append(sesi.Items, added...)
	_, _ = SaveOrUpdateSesi(database.DB, uc, sesiRec, sesi, now)

	msg := fmt.Sprintf("Ditambahkan %d catatan (total %d catatan di sesi %s):\n%s\n\nLanjut kirim catatan lain, 'ganti tanggal ke ...', 'selesai' untuk pratinjau, atau 'batal'.",
		len(added), len(sesi.Items), FormatTanggalIndo(sesi.Tanggal), strings.Join(addedSummaries, "\n"))
	CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, AksiSesiHarian, "sesi", 0, truncateStr(msg, 300))
	return AsistenResponse{
		Status:    "sesi",
		Aksi:      AksiSesiHarian,
		Transkrip: intent.Transkrip,
		Pesan:     msg,
	}
}

func shortItemAddedLine(it BatchActionItem) string {
	switch it.Aksi {
	case "tulis_catat_kas":
		kat := normalizeKategoriKas(getParamString(it.Params, "kategori"))
		nom, _ := getParamFloat(it.Params, "nominal", "jumlah")
		ket := getParamString(it.Params, "keterangan")
		return fmt.Sprintf("Kas %s [%s] %s (%s)", strings.ToUpper(getParamString(it.Params, "jenis")), kat, FormatRupiah(nom), ket)
	case "tulis_catat_pembelian":
		if arr, ok := it.Params["items"].([]interface{}); ok && len(arr) > 0 {
			if m, ok := arr[0].(map[string]interface{}); ok {
				b := getParamString(m, "bahan")
				q, _ := getParamFloat(m, "qty", "jumlah")
				s := getParamString(m, "satuan")
				return fmt.Sprintf("Pembelian %s %s %s", b, FormatAngka(q), s)
			}
		}
		return "Pembelian bahan"
	case "tulis_ubah_nota":
		toko := getParamString(it.Params, "toko", "no_nota")
		if sem, _ := getParamBool(it.Params, "semua_nota", "lunas_semua", "semua"); sem {
			return fmt.Sprintf("Pelunasan semua nota %s", toko)
		}
		if isReturRequest(it.Params) && isPelunasanRequest(it.Params) {
			return fmt.Sprintf("Retur + Lunas nota %s", toko)
		}
		if isReturRequest(it.Params) {
			return fmt.Sprintf("Retur nota %s", toko)
		}
		if isPelunasanRequest(it.Params) {
			return fmt.Sprintf("Pelunasan nota %s", toko)
		}
		return fmt.Sprintf("Ubah nota %s", toko)
	case "tulis_buat_nota":
		return fmt.Sprintf("Nota baru %s (%d item)", getParamString(it.Params, "toko"), len(parseItemsParam(it.Params)))
	default:
		return shortAksiHint(it)
	}
}

// handleStandaloneBatchInput memproses input banyak catatan dalam satu pesan (atau penambahan ke pratinjau massal aktif).
func handleStandaloneBatchInput(ctx context.Context, uc UserContext, activePreview *BatchPreviewPayload, intent *GeminiIntentResult, effectiveText, logInput string, ref ReferenceData) AsistenResponse {
	nowWIB := NowWIB()
	defaultDate := ""
	if intent.TanggalUmum != "" {
		if tgl, ok := parsePhraseDate(intent.TanggalUmum, nowWIB); ok {
			defaultDate = tgl
		}
	}
	if defaultDate == "" && activePreview != nil {
		defaultDate = activePreview.SesiTanggal
	}

	activeKat := normalizeKategoriKas(intent.KategoriAktif)
	if activeKat == "" {
		activeKat = extractLastKategoriHeader(effectiveText)
	}
	if activeKat == "" && activePreview != nil {
		activeKat = activePreview.ActiveKategori
	}

	var items []BatchActionItem
	if activePreview != nil && (intent.Lanjutan || strings.HasPrefix(strings.ToLower(effectiveText), "tambah")) {
		items = append(items, activePreview.Items...)
	}

	for _, sub := range intent.DaftarAksi {
		p := cloneParams(sub.Params)
		explicitTgl := false
		if sub.Aksi == "tulis_ubah_nota" || sub.Aksi == "tulis_ubah_status_pembelian" {
			t := getParamString(p, "tanggal", "tanggal_kirim")
			if t != "" && t != defaultDate {
				explicitTgl = true
			}
		}
		if rapikanLunasPesanan(sub.Aksi, p, effectiveText, len(intent.DaftarAksi) == 1, false, false, NowWIB()) {
			explicitTgl = true
		}
		items = append(items, BatchActionItem{
			Aksi:        sub.Aksi,
			Params:      p,
			RawText:     effectiveText,
			AutoDate:    defaultDate,
			ActiveKat:   activeKat,
			ExplicitTgl: explicitTgl,
		})
	}
	return FinalizeBatchItems(ctx, uc, items, defaultDate, activeKat, ref, logInput, intent.Transkrip)
}

func splitBatchReplyClauses(s string) []string {
	var out []string
	// Pisah baris dan titik-koma dulu
	for _, seg := range strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == ';' }) {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		// Pisah koma bila bagian setelah koma diawali nomor/no/#/semua
		commaParts := strings.Split(seg, ",")
		cur := strings.TrimSpace(commaParts[0])
		for i := 1; i < len(commaParts); i++ {
			nxt := strings.TrimSpace(commaParts[i])
			nl := strings.ToLower(nxt)
			if strings.HasPrefix(nl, "nomor ") || strings.HasPrefix(nl, "no ") || strings.HasPrefix(nl, "no.") || strings.HasPrefix(nl, "#") || strings.HasPrefix(nl, "semua ") || nl == "semua" {
				if cur != "" {
					out = append(out, cur)
				}
				cur = nxt
			} else {
				cur += ", " + nxt
			}
		}
		if cur != "" {
			out = append(out, cur)
		}
	}
	return out
}

func inferCommonBatchDate(items []BatchActionItem) string {
	common := ""
	for _, it := range items {
		d := getParamString(it.Params, "tanggal", "tanggal_kirim", "tanggal_lunas")
		if d == "" || !IsValidDateYYYYMMDD(d) {
			continue
		}
		if common == "" {
			common = d
		} else if common != d {
			return ""
		}
	}
	return common
}

// detectIntraBatchDuplicateWarnings mendeteksi catatan mirip/ganda antar-item di dalam paket massal yang sama
// (mis. dua nota baru untuk toko & tanggal yang sama, atau dua kas identik).
func detectIntraBatchDuplicateWarnings(aksi string, params map[string]interface{}, prep WritePrepareResult, prevSteps []BatchExecStep) []string {
	var warns []string
	switch aksi {
	case "tulis_buat_nota":
		tgl := getParamString(params, "tanggal_kirim", "tanggal")
		tokoID, _ := getParamInt(prep.Meta, "toko_id")
		tokoName := getParamString(params, "toko")
		for _, ps := range prevSteps {
			if ps.Aksi != "tulis_buat_nota" {
				continue
			}
			prevTokoID, _ := getParamInt(ps.Meta, "toko_id")
			prevTgl := getParamString(ps.Params, "tanggal_kirim", "tanggal")
			if tokoID > 0 && prevTokoID == tokoID && prevTgl == tgl {
				warns = append(warns, fmt.Sprintf("sudah ada nota lain untuk %s di daftar ini (nomor %d) pada tanggal %s", tokoName, ps.Nomor, FormatTanggalIndo(tgl)))
				break
			}
		}
	case "tulis_catat_kas":
		tgl := getParamString(params, "tanggal")
		nom, _ := getParamFloat(params, "nominal", "jumlah")
		ket := NormalizeText(getParamString(params, "keterangan"))
		for _, ps := range prevSteps {
			if ps.Aksi != "tulis_catat_kas" {
				continue
			}
			pTgl := getParamString(ps.Params, "tanggal")
			pNom, _ := getParamFloat(ps.Params, "nominal", "jumlah")
			pKet := NormalizeText(getParamString(ps.Params, "keterangan"))
			if pTgl == tgl && math.Abs(pNom-nom) < 1 && ket != "" && pKet == ket {
				warns = append(warns, fmt.Sprintf("mirip dengan catatan kas nomor %d di daftar ini (%s, %s)", ps.Nomor, FormatTanggalIndo(tgl), FormatRupiah(nom)))
				break
			}
		}
	}
	return warns
}

// handleBatchPreviewGeminiResult menegakkan Perbaikan 6 Aturan 2 di sisi kode Go (tidak hanya mengandalkan "lanjutan" dari Gemini):
// - Catatan baru HANYA boleh ditambahkan bila pengguna jelas bilang "tambah"/"tambahkan"/"sekalian".
// - Selain itu, bila cocok 1 item di pratinjau aktif (berdasarkan toko/nota/keterangan/bahan/pemesan/resep), UBAH item itu di tempat.
// - Bila cocok >1 item atau tidak jelas (0 cocok), TANYAKAN ke pengguna tanpa menambahkan catatan baru atau menghapus seluruh daftar!
func handleBatchPreviewGeminiResult(ctx context.Context, uc UserContext, bp *BatchPreviewPayload, intent *GeminiIntentResult, effectiveText, logInput string, ref ReferenceData) AsistenResponse {
	cleaned := CleanCommandTranscriptWithRef(effectiveText, ref)

	// Guard: "nomor 4 hapus" tidak boleh pernah membatalkan seluruh daftar walau Gemini mengembalikan batal_draf!
	if reNomorHapus.MatchString(cleaned) {
		if resp, handled := TryHandleBatchPreviewCorrection(ctx, uc, bp, cleaned, ref); handled {
			resp.Transkrip = intent.Transkrip
			return resp
		}
	}

	// Kumpulkan sub-aksi dari hasil Gemini
	var incoming []GeminiSubAction
	if len(intent.DaftarAksi) > 0 {
		incoming = intent.DaftarAksi
	} else if intent.Aksi != "" && IsAllowedBatchAction(intent.Aksi) {
		incoming = []GeminiSubAction{{Aksi: intent.Aksi, Params: intent.Params}}
	}

	items := make([]BatchActionItem, len(bp.Items))
	for i, it := range bp.Items {
		items[i] = BatchActionItem{
			Aksi: it.Aksi, Params: cloneParams(it.Params), RawText: it.RawText,
			AutoDate: it.AutoDate, ActiveKat: it.ActiveKat, ExplicitTgl: it.ExplicitTgl,
		}
	}

	// KASUS A: Pengguna jelas menyebut "tambah" / "tambahkan" / "sekalian" -> boleh menambahkan catatan baru!
	if hasExplicitAddPhrase(cleaned) && len(incoming) > 0 {
		tglDef := bp.SesiTanggal
		if tglDef == "" {
			tglDef = inferCommonBatchDate(items)
		}
		for _, sub := range incoming {
			if !IsAllowedBatchAction(sub.Aksi) {
				return AsistenResponse{
					Status:    "ditolak",
					Aksi:      AksiMassal,
					Transkrip: intent.Transkrip,
					Pesan:     fmt.Sprintf("Aksi %s tidak dapat ditambahkan ke paket massal.", sub.Aksi),
				}
			}
			p := cloneParams(sub.Params)
			tegas := rapikanLunasPesanan(sub.Aksi, p, effectiveText, len(incoming) == 1, false, false, NowWIB())
			items = append(items, BatchActionItem{
				Aksi:        sub.Aksi,
				Params:      p,
				RawText:     effectiveText,
				AutoDate:    tglDef,
				ActiveKat:   bp.ActiveKategori,
				ExplicitTgl: tegas,
			})
		}
		return FinalizeBatchItems(ctx, uc, items, tglDef, bp.ActiveKategori, ref, logInput, intent.Transkrip)
	}

	// KASUS B: BUKAN perintah "tambah" -> koreksi TIDAK BOLEH menjadi catatan baru!
	if len(incoming) == 1 {
		sub := incoming[0]
		matchedIdxs := findMatchingBatchItemIndices(items, sub.Aksi, sub.Params, ref)
		if len(matchedIdxs) == 1 {
			idx := matchedIdxs[0]
			sudahLunas, _ := getParamBool(items[idx].Params, "is_lunas", "lunas")
			tegas := rapikanLunasPesanan(sub.Aksi, sub.Params, effectiveText, true, false, sudahLunas, NowWIB())
			items[idx] = mergeCorrectionIntoBatchItem(items[idx], sub.Params, ref)
			items[idx].ExplicitTgl = items[idx].ExplicitTgl || tegas
			tglDef := bp.SesiTanggal
			if tglDef == "" {
				tglDef = inferCommonBatchDate(items)
			}
			return FinalizeBatchItems(ctx, uc, items, tglDef, bp.ActiveKategori, ref, logInput, intent.Transkrip)
		}
		if len(matchedIdxs) > 1 {
			var nums []string
			for _, idx := range matchedIdxs {
				nums = append(nums, fmt.Sprintf("nomor %d", idx+1))
			}
			return AsistenResponse{
				Status:    "tanya_balik",
				Aksi:      AksiMassal,
				Transkrip: intent.Transkrip,
				Pesan:     fmt.Sprintf("Ada beberapa catatan yang cocok di daftar (%s). Sebutkan nomor catatan yang ingin diubah (misalnya: 'nomor %d ...').", strings.Join(nums, ", "), matchedIdxs[0]+1),
			}
		}
	}

	return AsistenResponse{
		Status:    "tanya_balik",
		Aksi:      AksiMassal,
		Transkrip: intent.Transkrip,
		Pesan:     "Perubahan ini belum jelas untuk catatan nomor berapa. Sebutkan nomor catatan yang ingin diubah (misalnya 'nomor 2 jadi 12' atau 'nomor 4 hapus'), atau awali dengan kata 'tambah' jika ingin menambahkan catatan baru.",
	}
}

func findMatchingBatchItemIndices(items []BatchActionItem, aksi string, params map[string]interface{}, ref ReferenceData) []int {
	inNotaID, hasNotaID := getParamInt(params, "nota_id", "id")
	inNoNota := strings.TrimSpace(getParamString(params, "no_nota"))
	inToko := getParamString(params, "toko", "nama_toko")
	inTokoID := normalizeTokoIdentity(inToko, ref)
	inKet := NormalizeText(getParamString(params, "keterangan", "catatan"))
	inPemesan := NormalizeText(getParamString(params, "nama_pemesan", "pemesan"))
	inResep := normalizeResepIdentity(getParamString(params, "resep", "nama_resep"), ref)
	inBahans := extractBahanSetFromParams(params, ref)

	var matches []int
	for i, it := range items {
		// Cocokkan berdasarkan target entitas utama
		if hasNotaID && inNotaID > 0 {
			if oid, ok := getParamInt(it.Params, "nota_id", "id"); ok && oid == inNotaID {
				matches = append(matches, i)
				continue
			}
		}
		if inNoNota != "" {
			if ono := getParamString(it.Params, "no_nota"); ono != "" && strings.EqualFold(ono, inNoNota) {
				matches = append(matches, i)
				continue
			}
		}
		if inTokoID != "" && (it.Aksi == "tulis_buat_nota" || it.Aksi == "tulis_ubah_nota" || it.Aksi == "tulis_buat_pesanan") {
			oTokoID := normalizeTokoIdentity(getParamString(it.Params, "toko", "nama_toko"), ref)
			if oTokoID != "" && oTokoID == inTokoID {
				matches = append(matches, i)
				continue
			}
		}
		if inKet != "" && it.Aksi == "tulis_catat_kas" && aksi == "tulis_catat_kas" {
			oKet := NormalizeText(getParamString(it.Params, "keterangan", "catatan"))
			if oKet != "" && (oKet == inKet || strings.Contains(oKet, inKet) || strings.Contains(inKet, oKet)) {
				matches = append(matches, i)
				continue
			}
		}
		if inPemesan != "" && (it.Aksi == "tulis_buat_pesanan" || it.Aksi == "tulis_ubah_pesanan") {
			if NormalizeText(getParamString(it.Params, "nama_pemesan", "pemesan")) == inPemesan {
				matches = append(matches, i)
				continue
			}
		}
		if inResep != "" && it.Aksi == "tulis_produksi_masak" {
			if normalizeResepIdentity(getParamString(it.Params, "resep", "nama_resep"), ref) == inResep {
				matches = append(matches, i)
				continue
			}
		}
		if len(inBahans) > 0 && it.Aksi == "tulis_catat_pembelian" {
			oBahans := extractBahanSetFromParams(it.Params, ref)
			for nb := range inBahans {
				if oBahans[nb] {
					matches = append(matches, i)
					break
				}
			}
		}
	}
	return matches
}

func mergeCorrectionIntoBatchItem(base BatchActionItem, inc map[string]interface{}, ref ReferenceData) BatchActionItem {
	out := base
	merged := cloneParams(base.Params)
	if incItems, ok := inc["items"].([]interface{}); ok && len(incItems) > 0 {
		if baseItems, ok2 := merged["items"].([]interface{}); ok2 && len(baseItems) > 0 {
			merged["items"] = mergeItemSlices(base.Aksi, baseItems, incItems, ref)
		} else {
			merged["items"] = incItems
		}
	}
	for k, v := range inc {
		if k == "items" || v == nil {
			continue
		}
		if s, ok := v.(string); ok && strings.TrimSpace(s) == "" {
			continue
		}
		// Jangan menimpa tanggal_kirim nota lama atau tanggal eksisting bila koreksi tidak menyebut tanggal baru
		if (k == "tanggal" || k == "tanggal_kirim") && getParamString(merged, k) != "" && getParamString(inc, k) == "" {
			continue
		}
		merged[k] = v
	}
	out.Params = merged
	return out
}
