package asisten

import (
	"backend/internal/database"
	"backend/models"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
)

const (
	StatusRiwayatBaca = "riwayat_baca"
	AksiRiwayatBaca   = "riwayat_baca"
	RiwayatBacaTTL    = 30 * time.Minute
	MaxRiwayatBaca    = 6
)

// ReadHistoryEntry menyimpan 1 pasang tanya-jawab baca terakhir untuk pertanyaan lanjutan.
// TIDAK PERNAH dipakai untuk mengisi perintah mencatat/tulis.
type ReadHistoryEntry struct {
	Waktu          time.Time              `json:"waktu"`
	Pertanyaan     string                 `json:"pertanyaan"`
	Aksi           string                 `json:"aksi"`
	Params         map[string]interface{} `json:"params,omitempty"`
	Plan           *TanyaDataPlan         `json:"plan,omitempty"`
	PeriodeLabel   string                 `json:"periode_label,omitempty"`
	RingkasanJawab string                 `json:"ringkasan_jawab"`
	Kueri          *KueriBaca             `json:"kueri,omitempty"` // pertanyaan lengkap untuk lanjutan
}

// ReadHistoryPayload disimpan di tabel asisten_pending dengan status="riwayat_baca".
type ReadHistoryPayload struct {
	Entries []ReadHistoryEntry `json:"entries"`
}

// GetActiveReadHistory mengambil maks 6 riwayat tanya jawab baca terakhir dalam 30 menit
// untuk (admin_id, kanal) tertentu.
func GetActiveReadHistory(db *gorm.DB, adminID uint, kanal string, now time.Time) (*models.AsistenPending, *ReadHistoryPayload) {
	if db == nil {
		db = database.DB
	}
	if db == nil {
		return nil, nil
	}
	var rec models.AsistenPending
	err := db.Where("admin_id = ? AND kanal = ? AND status = ? AND dipakai = ? AND kedaluwarsa > ?",
		adminID, kanal, StatusRiwayatBaca, false, now).
		Order("dibuat desc").First(&rec).Error
	if err != nil {
		return nil, nil
	}
	var payload ReadHistoryPayload
	if err := json.Unmarshal([]byte(rec.Payload), &payload); err != nil {
		return nil, nil
	}
	// Saring entri yang masih berada dalam jendela 30 menit
	cutoff := now.Add(-RiwayatBacaTTL)
	fresh := make([]ReadHistoryEntry, 0, len(payload.Entries))
	for _, e := range payload.Entries {
		if e.Waktu.IsZero() || !e.Waktu.Before(cutoff) {
			fresh = append(fresh, e)
		}
	}
	if len(fresh) == 0 {
		return &rec, nil
	}
	if len(fresh) > MaxRiwayatBaca {
		fresh = fresh[len(fresh)-MaxRiwayatBaca:]
	}
	payload.Entries = fresh
	return &rec, &payload
}

// AppendReadHistory menambahkan 1 riwayat tanya jawab baca tanpa mengganggu sesi/draf/pratinjau aktif.
func AppendReadHistory(db *gorm.DB, uc UserContext, entry ReadHistoryEntry, now time.Time) {
	if db == nil {
		db = database.DB
	}
	if db == nil || uc.AdminID == 0 {
		return
	}
	if entry.Waktu.IsZero() {
		entry.Waktu = now
	}
	entry.RingkasanJawab = truncateStr(strings.TrimSpace(entry.RingkasanJawab), 260)
	entry.Pertanyaan = truncateStr(strings.TrimSpace(entry.Pertanyaan), 220)

	existingRec, payload := GetActiveReadHistory(db, uc.AdminID, uc.Kanal, now)
	if payload == nil {
		payload = &ReadHistoryPayload{}
	}
	payload.Entries = append(payload.Entries, entry)
	if len(payload.Entries) > MaxRiwayatBaca {
		payload.Entries = payload.Entries[len(payload.Entries)-MaxRiwayatBaca:]
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	if existingRec != nil && existingRec.ID != "" {
		_ = db.Model(&models.AsistenPending{}).
			Where("id = ? AND admin_id = ?", existingRec.ID, uc.AdminID).
			Updates(map[string]interface{}{
				"payload":     string(b),
				"kedaluwarsa": now.Add(RiwayatBacaTTL),
			}).Error
		return
	}
	rec := models.AsistenPending{
		ID:          generateUUID(),
		AdminID:     uc.AdminID,
		Kanal:       uc.Kanal,
		Status:      StatusRiwayatBaca,
		Aksi:        AksiRiwayatBaca,
		Payload:     string(b),
		Kedaluwarsa: now.Add(RiwayatBacaTTL),
		Dipakai:     false,
		Dibuat:      now,
	}
	_ = db.Create(&rec).Error
}

// ClearReadHistory menghapus riwayat baca aktif untuk akun & kanal (dipakai di test).
func ClearReadHistory(db *gorm.DB, adminID uint, kanal string) {
	if db == nil {
		db = database.DB
	}
	if db == nil {
		return
	}
	_ = db.Model(&models.AsistenPending{}).
		Where("admin_id = ? AND kanal = ? AND status = ? AND dipakai = ?", adminID, kanal, StatusRiwayatBaca, false).
		Update("dipakai", true).Error
}

// LatestReadHistoryEntry mengembalikan entri baca terbaru jika ada.
func LatestReadHistoryEntry(payload *ReadHistoryPayload) *ReadHistoryEntry {
	if payload == nil || len(payload.Entries) == 0 {
		return nil
	}
	e := payload.Entries[len(payload.Entries)-1]
	return &e
}

// FormatReadHistoryForPrompt menyusun blok riwayat baca terakhir (maks 6) untuk prompt Gemini.
func FormatReadHistoryForPrompt(payload *ReadHistoryPayload) string {
	if payload == nil || len(payload.Entries) == 0 {
		return ""
	}
	var b strings.Builder
	for i, e := range payload.Entries {
		b.WriteString(fmt.Sprintf("%d. Tanya: %q -> Aksi: %s", i+1, e.Pertanyaan, e.Aksi))
		if e.Plan != nil {
			if pb, err := json.Marshal(e.Plan); err == nil {
				b.WriteString(" | Plan: " + string(pb))
			}
		} else if len(e.Params) > 0 {
			if pb, err := json.Marshal(e.Params); err == nil {
				b.WriteString(" | Params: " + string(pb))
			}
		}
		if e.PeriodeLabel != "" {
			b.WriteString(" | Periode: " + e.PeriodeLabel)
		}
		b.WriteString("\n")
	}
	return b.String()
}
