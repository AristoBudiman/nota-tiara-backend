package asisten

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// TanyaPeriodeBanding menyimpan rentang periode pembanding (mis. bulan lalu).
type TanyaPeriodeBanding struct {
	Awal  string `json:"awal"`
	Akhir string `json:"akhir"`
}

// TanyaFilter mendeskripsikan satu kondisi saringan pada baris data.
type TanyaFilter struct {
	Sumber string      `json:"sumber,omitempty"`
	Field  string      `json:"field"`
	Op     string      `json:"op"` // =, !=, >, >=, <, <=, mengandung, in
	Nilai  interface{} `json:"nilai"`
}

// TanyaMetric mendeskripsikan satu hitungan agregasi yang dijalankan kode Go.
type TanyaMetric struct {
	Fungsi       string `json:"fungsi"` // count, count_distinct, sum, avg, min, max, pct, avg_per_hari, persentase_retur
	Field        string `json:"field,omitempty"`
	PembagiField string `json:"pembagi_field,omitempty"`
	Alias        string `json:"alias,omitempty"`
}

// TanyaJoin mendeskripsikan penggabungan antar sumber melalui kunci yang diizinkan.
type TanyaJoin struct {
	Kunci string `json:"kunci"` // toko, barang, bahan, tanggal
	Jenis string `json:"jenis"` // inner, left, full, anti
}

// TanyaSort mendeskripsikan pengurutan hasil.
type TanyaSort struct {
	Field string `json:"field"`
	Arah  string `json:"arah"` // desc, asc
}

// TanyaDataPlan adalah rencana JSON murni yang dihasilkan Gemini (TANPA SQL & TANPA hitungan).
type TanyaDataPlan struct {
	Mode          string               `json:"mode,omitempty"` // agregasi, daftar, stok_batch, tanpa_transaksi, kondisi_ringkas, banding_sumber
	Sumber        []string             `json:"sumber"`
	Start         string               `json:"start,omitempty"`
	End           string               `json:"end,omitempty"`
	Date          string               `json:"date,omitempty"`
	Banding       *TanyaPeriodeBanding `json:"banding,omitempty"`
	Saringan      []TanyaFilter        `json:"saringan,omitempty"`
	SertakanBatal bool                 `json:"sertakan_batal,omitempty"`
	Kelompok      []string             `json:"kelompok,omitempty"`
	Tren          string               `json:"tren,omitempty"` // "", hari, minggu, bulan
	Hitungan      []TanyaMetric        `json:"hitungan,omitempty"`
	Gabung        *TanyaJoin           `json:"gabung,omitempty"`
	Urutan        *TanyaSort           `json:"urutan,omitempty"`
	Batas         int                  `json:"batas,omitempty"`
	BatasDiminta  bool                 `json:"batas_diminta,omitempty"`
	PerKelompok   int                  `json:"per_kelompok,omitempty"` // mis. 1 untuk "barang terlaris per toko"
	ResepNama     string               `json:"resep_nama,omitempty"`
	Topik         string               `json:"topik,omitempty"`
	IsKenapa      bool                 `json:"is_kenapa,omitempty"`
}

// ParseTanyaDataPlan mengonversi params map dari GeminiIntentResult menjadi TanyaDataPlan.
func ParseTanyaDataPlan(params map[string]interface{}) (*TanyaDataPlan, error) {
	if params == nil {
		return nil, fmt.Errorf("rencana pertanyaan kosong")
	}
	// Dukungan jika Gemini membungkus rencana di dalam params.rencana
	srcMap := params
	if nested, ok := params["rencana"].(map[string]interface{}); ok && len(nested) > 0 {
		merged := cloneParams(nested)
		for _, dk := range []string{"start", "end", "date"} {
			if v, ok2 := params[dk]; ok2 && getParamString(merged, dk) == "" {
				merged[dk] = v
			}
		}
		srcMap = merged
	}

	// Normalisasi alias field periode dari Gemini bila perlu
	if getParamString(srcMap, "start") == "" {
		if v := getParamString(srcMap, "start_date"); v != "" {
			srcMap["start"] = v
		}
	}
	if getParamString(srcMap, "end") == "" {
		if v := getParamString(srcMap, "end_date"); v != "" {
			srcMap["end"] = v
		}
	}
	if getParamString(srcMap, "date") == "" {
		if v := getParamString(srcMap, "tanggal"); v != "" {
			srcMap["date"] = v
		}
	}
	if per, ok := srcMap["periode"].(map[string]interface{}); ok {
		if getParamString(srcMap, "start") == "" {
			if v := getParamString(per, "start", "awal", "start_date"); v != "" {
				srcMap["start"] = v
			}
		}
		if getParamString(srcMap, "end") == "" {
			if v := getParamString(per, "end", "akhir", "end_date"); v != "" {
				srcMap["end"] = v
			}
		}
	}
	// Normalisasi sumber tunggal berupa string
	if sStr, ok := srcMap["sumber"].(string); ok && strings.TrimSpace(sStr) != "" {
		srcMap["sumber"] = []string{strings.TrimSpace(sStr)}
	}
	// Normalisasi kelompok tunggal berupa string
	if kStr, ok := srcMap["kelompok"].(string); ok && strings.TrimSpace(kStr) != "" {
		srcMap["kelompok"] = []string{strings.TrimSpace(kStr)}
	}
	// Normalisasi perbandingan jika memakai nama key lain
	if band, ok := srcMap["perbandingan"].(map[string]interface{}); ok && srcMap["banding"] == nil {
		srcMap["banding"] = map[string]interface{}{
			"awal":  getParamString(band, "awal", "start", "start_date"),
			"akhir": getParamString(band, "akhir", "end", "end_date"),
		}
	}
	if band, ok := srcMap["banding"].(map[string]interface{}); ok {
		if getParamString(band, "awal") == "" {
			if v := getParamString(band, "start", "start_date"); v != "" {
				band["awal"] = v
			}
		}
		if getParamString(band, "akhir") == "" {
			if v := getParamString(band, "end", "end_date"); v != "" {
				band["akhir"] = v
			}
		}
	}

	raw, err := json.Marshal(srcMap)
	if err != nil {
		return nil, fmt.Errorf("gagal membaca rencana JSON: %v", err)
	}
	var plan TanyaDataPlan
	if err := json.Unmarshal(raw, &plan); err != nil {
		return nil, fmt.Errorf("format rencana tanya_data tidak valid: %v", err)
	}

	// Normalisasi huruf kecil pada identifier
	plan.Mode = strings.ToLower(strings.TrimSpace(plan.Mode))
	if plan.Mode == "" {
		plan.Mode = "agregasi"
	}
	plan.Tren = strings.ToLower(strings.TrimSpace(plan.Tren))
	dedupSumber := make([]string, 0, len(plan.Sumber))
	seenS := map[string]bool{}
	for _, s := range plan.Sumber {
		sn := strings.ToLower(strings.TrimSpace(s))
		if sn == "" || seenS[sn] {
			continue
		}
		seenS[sn] = true
		dedupSumber = append(dedupSumber, sn)
	}
	plan.Sumber = dedupSumber

	for i := range plan.Saringan {
		plan.Saringan[i].Sumber = strings.ToLower(strings.TrimSpace(plan.Saringan[i].Sumber))
		plan.Saringan[i].Field = strings.ToLower(strings.TrimSpace(plan.Saringan[i].Field))
		plan.Saringan[i].Op = normalizeFilterOp(plan.Saringan[i].Op)
	}
	for i := range plan.Kelompok {
		plan.Kelompok[i] = strings.ToLower(strings.TrimSpace(plan.Kelompok[i]))
	}
	for i := range plan.Hitungan {
		plan.Hitungan[i].Fungsi = strings.ToLower(strings.TrimSpace(plan.Hitungan[i].Fungsi))
		plan.Hitungan[i].Field = strings.ToLower(strings.TrimSpace(plan.Hitungan[i].Field))
		plan.Hitungan[i].PembagiField = strings.ToLower(strings.TrimSpace(plan.Hitungan[i].PembagiField))
		plan.Hitungan[i].Alias = strings.ToLower(strings.TrimSpace(plan.Hitungan[i].Alias))
	}
	if plan.Gabung != nil {
		plan.Gabung.Kunci = strings.ToLower(strings.TrimSpace(plan.Gabung.Kunci))
		plan.Gabung.Jenis = strings.ToLower(strings.TrimSpace(plan.Gabung.Jenis))
		if plan.Gabung.Jenis == "" {
			plan.Gabung.Jenis = "left"
		}
	}
	if plan.Urutan != nil {
		plan.Urutan.Field = strings.ToLower(strings.TrimSpace(plan.Urutan.Field))
		plan.Urutan.Arah = strings.ToLower(strings.TrimSpace(plan.Urutan.Arah))
		if plan.Urutan.Arah != "asc" && plan.Urutan.Arah != "desc" {
			plan.Urutan.Arah = "desc"
		}
	}
	return &plan, nil
}

func normalizeFilterOp(op string) string {
	switch strings.ToLower(strings.TrimSpace(op)) {
	case "", "=", "==", "eq", "sama":
		return "="
	case "!=", "<>", "ne", "tidak_sama":
		return "!="
	case ">", "gt", "lebih_dari":
		return ">"
	case ">=", "gte", "minimal":
		return ">="
	case "<", "lt", "kurang_dari":
		return "<"
	case "<=", "lte", "maksimal":
		return "<="
	case "mengandung", "contains", "like", "cocok":
		return "mengandung"
	case "in", "termasuk":
		return "in"
	default:
		return strings.ToLower(strings.TrimSpace(op))
	}
}

var (
	reForecastOrAdvice = regexp.MustCompile(`(?i)\b(ramal|ramalan|prediksi|forecast|perkiraan\s+bulan\s+depan|proyeksi\s+ke\s+depan|sebaiknya\s+(?:naikkan|turunkan|beli|tutup|buka|tambah|kurangi)|saran\s+(?:bisnis|keputusan|strategi|harga)|rekomendasi\s+(?:harga|strategi|keputusan)|harus\s+(?:naikkan|turunkan)\s+harga)\b`)
	reAskAllLimit      = regexp.MustCompile(`(?i)\b(semua|seluruh|tampilkan\s+semua|top\s+(\d+)|(\d+)\s+teratas|(\d+)\s+terbesar|(\d+)\s+terbanyak|(\d+)\s+terkecil|(\d+)\s+terendah|(\d+)\s+baris)\b`)
	reKenapaQuestion   = regexp.MustCompile(`(?i)\b(kenapa|mengapa|apa\s+penyebab|penyebab|sebabnya|kok\s+(?:turun|naik|kecil|besar|sedikit|banyak|rugi|merosot))\b`)
	reFollowUpSignal   = regexp.MustCompile(`(?i)^(?:kalau|kalo|bagaimana\s+(?:dengan|kalau)|gimana\s+(?:kalau|dengan)|yang\s+|khusus\s+|filter\s+|urutkan|urutan|dari\s+yang|tampilkan\s+|coba\s+(?:urutkan|bandingkan|lihat\s+yang)|bandingkan\s+dengan|dibanding\s+|nah\s+kalau)`)
)

// IsForecastOrDecisionAdvice mendeteksi permintaan ramalan atau saran keputusan (yang tidak dibuat asisten).
func IsForecastOrDecisionAdvice(userText string) bool {
	return reForecastOrAdvice.MatchString(userText)
}

// MergeFollowUpTanyaPlan menggabungkan rencana lanjutan dengan rencana baca terakhir di riwayat.
// Hanya dipakai untuk pertanyaan BACA (tidak pernah untuk perintah tulis).
func MergeFollowUpTanyaPlan(plan *TanyaDataPlan, prev *ReadHistoryEntry, userText string, isLanjutan bool) *TanyaDataPlan {
	if plan == nil || prev == nil {
		return plan
	}
	if !isLanjutan && !reFollowUpSignal.MatchString(strings.TrimSpace(userText)) {
		return plan
	}

	// Jika entri sebelumnya adalah tanya_data dengan plan, gunakan sebagai basis
	var base *TanyaDataPlan
	if prev.Plan != nil {
		cp := cloneTanyaPlan(prev.Plan)
		base = &cp
	} else {
		// Konversi aksi baca lama menjadi base plan sederhana jika memungkinkan
		base = prevReadActionToBasePlan(prev)
	}
	if base == nil {
		return plan
	}

	// Jika rencana baru sudah lengkap menyebut sumber berbeda secara eksplisit DAN tidak kosong, tetap pakai sumber baru
	if len(plan.Sumber) == 0 {
		plan.Sumber = append([]string(nil), base.Sumber...)
	}
	// Jika mode baru default agregasi tapi base punya mode khusus (mis. daftar/tanpa_transaksi/stok_batch/banding_sumber/kondisi_ringkas) dan sumber sama
	if plan.Mode == "agregasi" && base.Mode != "" && base.Mode != "agregasi" && sameStringSlice(plan.Sumber, base.Sumber) && len(plan.Hitungan) == 0 && len(plan.Kelompok) == 0 {
		plan.Mode = base.Mode
	}
	// Pertahankan periode lama jika user tidak menyebut periode baru (mis. "yang Toko A saja" atau "urutkan dari yang terkecil")
	if plan.Start == "" && plan.End == "" && plan.Date == "" {
		plan.Start = base.Start
		plan.End = base.End
		plan.Date = base.Date
	}
	// Pertahankan kelompok & hitungan lama jika user hanya mengubah periode, saringan, atau urutan
	if len(plan.Kelompok) == 0 && len(base.Kelompok) > 0 && sameStringSlice(plan.Sumber, base.Sumber) {
		plan.Kelompok = append([]string(nil), base.Kelompok...)
	}
	if len(plan.Hitungan) == 0 && len(base.Hitungan) > 0 && sameStringSlice(plan.Sumber, base.Sumber) {
		plan.Hitungan = append([]TanyaMetric(nil), base.Hitungan...)
	}
	if plan.PerKelompok == 0 && base.PerKelompok > 0 && sameStringSlice(plan.Sumber, base.Sumber) {
		plan.PerKelompok = base.PerKelompok
	}
	if plan.Tren == "" && base.Tren != "" && sameStringSlice(plan.Sumber, base.Sumber) {
		plan.Tren = base.Tren
	}
	if plan.Gabung == nil && base.Gabung != nil && sameStringSlice(plan.Sumber, base.Sumber) {
		g := *base.Gabung
		plan.Gabung = &g
	}
	if plan.Urutan == nil && base.Urutan != nil && sameStringSlice(plan.Sumber, base.Sumber) {
		u := *base.Urutan
		plan.Urutan = &u
	}
	if plan.Topik == "" && base.Topik != "" {
		plan.Topik = base.Topik
	}
	// Gabungkan saringan: saringan baru menimpa saringan lama pada field yang sama, lainnya dipertahankan
	if sameStringSlice(plan.Sumber, base.Sumber) && len(base.Saringan) > 0 {
		newFieldSet := map[string]bool{}
		for _, f := range plan.Saringan {
			newFieldSet[f.Field] = true
		}
		merged := make([]TanyaFilter, 0, len(base.Saringan)+len(plan.Saringan))
		for _, bf := range base.Saringan {
			if !newFieldSet[bf.Field] {
				merged = append(merged, bf)
			}
		}
		merged = append(merged, plan.Saringan...)
		plan.Saringan = merged
	}

	return plan
}

func prevReadActionToBasePlan(prev *ReadHistoryEntry) *TanyaDataPlan {
	if prev == nil {
		return nil
	}
	switch prev.Aksi {
	case "baca_rangkuman":
		return &TanyaDataPlan{
			Mode:   "agregasi",
			Sumber: []string{"rangkuman"},
			Start:  getParamString(prev.Params, "start", "start_date"),
			End:    getParamString(prev.Params, "end", "end_date"),
		}
	case "baca_notas":
		return &TanyaDataPlan{
			Mode:   "daftar",
			Sumber: []string{"nota"},
			Start:  getParamString(prev.Params, "start_date", "start"),
			End:    getParamString(prev.Params, "end_date", "end"),
		}
	case "baca_kas":
		return &TanyaDataPlan{
			Mode:   "agregasi",
			Sumber: []string{"kas"},
			Start:  getParamString(prev.Params, "start_date", "start"),
			End:    getParamString(prev.Params, "end_date", "end"),
		}
	case "baca_pembelian":
		return &TanyaDataPlan{
			Mode:   "daftar",
			Sumber: []string{"pembelian"},
			Start:  getParamString(prev.Params, "start", "start_date"),
			End:    getParamString(prev.Params, "end", "end_date"),
		}
	case "baca_pesanan_riwayat":
		return &TanyaDataPlan{
			Mode:   "daftar",
			Sumber: []string{"pesanan"},
			Start:  getParamString(prev.Params, "start_date", "start"),
			End:    getParamString(prev.Params, "end_date", "end"),
		}
	}
	return nil
}

func cloneTanyaPlan(p *TanyaDataPlan) TanyaDataPlan {
	b, _ := json.Marshal(p)
	var out TanyaDataPlan
	_ = json.Unmarshal(b, &out)
	return out
}

func sameStringSlice(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// PlanValidationResult memuat hasil validasi rencana tanya_data.
type PlanValidationResult struct {
	OK               bool
	DeniedPermission bool
	DeniedCatalog    bool
	Ambiguous        bool
	AmbiguousMsg     string
	AmbiguousBtns    []TombolPilihan
	ErrorMsg         string
	SkippedSources   []string // untuk mode kondisi_ringkas jika sebagian sumber di luar izin
}

var allowedModes = map[string]bool{
	"agregasi":        true,
	"daftar":          true,
	"stok_batch":      true,
	"tanpa_transaksi": true,
	"kondisi_ringkas": true,
	"banding_sumber":  true,
}

var allowedFilterOps = map[string]bool{
	"=": true, "!=": true, ">": true, ">=": true, "<": true, "<=": true, "mengandung": true, "in": true,
}

var allowedMetricFuncs = map[string]bool{
	"count":            true,
	"count_distinct":   true,
	"sum":              true,
	"avg":              true,
	"min":              true,
	"max":              true,
	"pct":              true,
	"avg_per_hari":     true,
	"persentase_retur": true,
}

var allowedJoinKeys = map[string]bool{
	"toko": true, "barang": true, "bahan": true, "tanggal": true,
}

var allowedTren = map[string]bool{
	"": true, "hari": true, "minggu": true, "bulan": true,
}

// ValidateAndPrepareTanyaPlan memvalidasi ketat katalog, batas sumber (maks 5), izin akun,
// field yang diizinkan, periode, serta ambiguitas nama entitas master.
func ValidateAndPrepareTanyaPlan(plan *TanyaDataPlan, uc UserContext, ref ReferenceData, userText string, nowWIB time.Time) PlanValidationResult {
	if plan == nil {
		return PlanValidationResult{DeniedCatalog: true, ErrorMsg: "Rencana pertanyaan data kosong."}
	}
	if !allowedModes[plan.Mode] {
		return PlanValidationResult{DeniedCatalog: true, ErrorMsg: fmt.Sprintf("Mode analisis '%s' tidak didukung.", plan.Mode)}
	}
	if !allowedTren[plan.Tren] {
		return PlanValidationResult{DeniedCatalog: true, ErrorMsg: fmt.Sprintf("Periode tren '%s' tidak didukung (gunakan hari, minggu, atau bulan).", plan.Tren)}
	}

	// Default sumber untuk mode khusus bila Gemini mengosongkannya
	if len(plan.Sumber) == 0 {
		switch plan.Mode {
		case "stok_batch":
			plan.Sumber = []string{"bahan", "resep"}
		case "kondisi_ringkas":
			plan.Sumber = []string{"rangkuman", "kas", "aset", "bahan", "pesanan"}
		default:
			return PlanValidationResult{DeniedCatalog: true, ErrorMsg: "Sumber data pada rencana tidak boleh kosong."}
		}
	}

	if len(plan.Sumber) > MaxTanyaSources {
		return PlanValidationResult{
			DeniedCatalog: true,
			ErrorMsg:      fmt.Sprintf("Rencana melebihi batas maksimal %d sumber data (diminta %d sumber).", MaxTanyaSources, len(plan.Sumber)),
		}
	}

	// Validasi sumber terhadap katalog dan daftar terlarang
	allowedSources := make([]CatalogSource, 0, len(plan.Sumber))
	var skipped []string
	var deniedNames []string
	for _, sName := range plan.Sumber {
		if IsForbiddenCatalogIdentifier(sName) {
			return PlanValidationResult{
				DeniedCatalog: true,
				ErrorMsg:      "Maaf, data akun admin, role, password, token, atau pengaturan sistem tidak boleh diakses melalui Asisten.",
			}
		}
		src, exists := GetCatalogSource(sName)
		if !exists {
			return PlanValidationResult{
				DeniedCatalog: true,
				ErrorMsg:      fmt.Sprintf("Sumber data '%s' tidak tersedia di katalog baca Tiara.", sName),
			}
		}
		if !UserHasSourceAccess(src, uc.Role, uc.Permissions) {
			if plan.Mode == "kondisi_ringkas" {
				skipped = append(skipped, src.Label)
				continue
			}
			deniedNames = append(deniedNames, src.Label)
			continue
		}
		allowedSources = append(allowedSources, src)
	}

	if len(deniedNames) > 0 {
		return PlanValidationResult{
			DeniedPermission: true,
			ErrorMsg:         fmt.Sprintf("Maaf, akun Anda tidak memiliki izin untuk melihat data %s.", strings.Join(deniedNames, ", ")),
		}
	}
	if len(allowedSources) == 0 {
		return PlanValidationResult{
			DeniedPermission: true,
			ErrorMsg:         "Maaf, akun Anda tidak memiliki izin untuk mengakses data yang diminta.",
		}
	}
	if len(skipped) > 0 {
		kept := make([]string, 0, len(allowedSources))
		for _, s := range allowedSources {
			kept = append(kept, s.Nama)
		}
		plan.Sumber = kept
	}

	// Fungsi bantu cek apakah field ada pada salah satu sumber yang dipilih (atau merupakan alias hitungan)
	fieldInSources := func(sourceName, fieldName string) bool {
		if fieldName == "" {
			return false
		}
		if IsForbiddenCatalogIdentifier(fieldName) {
			return false
		}
		if sourceName != "" {
			src, ok := GetCatalogSource(sourceName)
			return ok && src.HasField(fieldName)
		}
		for _, src := range allowedSources {
			if src.HasField(fieldName) {
				return true
			}
		}
		return false
	}

	// Validasi saringan
	for i := range plan.Saringan {
		f := &plan.Saringan[i]
		if f.Sumber != "" {
			if IsForbiddenCatalogIdentifier(f.Sumber) {
				return PlanValidationResult{DeniedCatalog: true, ErrorMsg: "Sumber saringan tidak diizinkan."}
			}
			if _, ok := GetCatalogSource(f.Sumber); !ok {
				return PlanValidationResult{DeniedCatalog: true, ErrorMsg: fmt.Sprintf("Sumber saringan '%s' tidak ada di katalog.", f.Sumber)}
			}
		}
		if !fieldInSources(f.Sumber, f.Field) {
			return PlanValidationResult{
				DeniedCatalog: true,
				ErrorMsg:      fmt.Sprintf("Field saringan '%s' tidak ada di katalog sumber yang dipilih.", f.Field),
			}
		}
		if !allowedFilterOps[f.Op] {
			return PlanValidationResult{
				DeniedCatalog: true,
				ErrorMsg:      fmt.Sprintf("Operator saringan '%s' tidak didukung.", f.Op),
			}
		}
	}

	// Validasi kelompok
	for _, g := range plan.Kelompok {
		if !fieldInSources("", g) {
			return PlanValidationResult{
				DeniedCatalog: true,
				ErrorMsg:      fmt.Sprintf("Field pengelompokan '%s' tidak ada di katalog sumber yang dipilih.", g),
			}
		}
	}

	// Validasi hitungan & kumpulkan daftar alias yang sah untuk urutan
	validSortFields := map[string]bool{
		"periode": true, "jumlah": true, "total": true, "nilai": true, "selisih": true,
		"persentase": true, "persentase_retur": true, "perubahan_persen": true,
		"rata_rata": true, "rata_per_hari": true, "qty_matang": true, "qty_kirim": true,
		"qty_laku": true, "qty_retur": true, "cukup_batch": true,
	}
	for _, m := range plan.Hitungan {
		if !allowedMetricFuncs[m.Fungsi] {
			return PlanValidationResult{
				DeniedCatalog: true,
				ErrorMsg:      fmt.Sprintf("Fungsi hitungan '%s' tidak didukung.", m.Fungsi),
			}
		}
		if m.Field != "" && m.Field != "*" && !fieldInSources("", m.Field) {
			return PlanValidationResult{
				DeniedCatalog: true,
				ErrorMsg:      fmt.Sprintf("Field hitungan '%s' tidak ada di katalog sumber yang dipilih.", m.Field),
			}
		}
		if m.PembagiField != "" && !fieldInSources("", m.PembagiField) {
			return PlanValidationResult{
				DeniedCatalog: true,
				ErrorMsg:      fmt.Sprintf("Field pembagi '%s' tidak ada di katalog sumber yang dipilih.", m.PembagiField),
			}
		}
		if m.Alias != "" {
			if IsForbiddenCatalogIdentifier(m.Alias) {
				return PlanValidationResult{DeniedCatalog: true, ErrorMsg: "Alias hitungan tidak diizinkan."}
			}
			validSortFields[m.Alias] = true
		}
		if m.Field != "" {
			validSortFields[m.Field] = true
			validSortFields[m.Fungsi+"_"+m.Field] = true
		}
	}

	// Validasi gabung
	if plan.Gabung != nil {
		if !allowedJoinKeys[plan.Gabung.Kunci] {
			return PlanValidationResult{
				DeniedCatalog: true,
				ErrorMsg:      fmt.Sprintf("Kunci gabungan '%s' tidak diizinkan (hanya toko, barang, bahan, atau tanggal).", plan.Gabung.Kunci),
			}
		}
	}

	// Validasi urutan
	if plan.Urutan != nil && plan.Urutan.Field != "" {
		if IsForbiddenCatalogIdentifier(plan.Urutan.Field) {
			return PlanValidationResult{DeniedCatalog: true, ErrorMsg: "Field pengurutan tidak diizinkan."}
		}
		if !fieldInSources("", plan.Urutan.Field) && !validSortFields[plan.Urutan.Field] {
			return PlanValidationResult{
				DeniedCatalog: true,
				ErrorMsg:      fmt.Sprintf("Field pengurutan '%s' tidak ada di katalog atau hasil hitungan.", plan.Urutan.Field),
			}
		}
	}

	// Deteksi pertanyaan "kenapa"
	if reKenapaQuestion.MatchString(userText) {
		plan.IsKenapa = true
	}

	// Batas baris default maksimal 10 kecuali pengguna secara eksplisit meminta lebih/semua
	if reAskAllLimit.MatchString(userText) {
		plan.BatasDiminta = true
	}
	if plan.Batas <= 0 {
		if plan.BatasDiminta && strings.Contains(strings.ToLower(userText), "semua") {
			plan.Batas = 50
		} else {
			plan.Batas = 10
		}
	} else if plan.Batas > 10 && !plan.BatasDiminta {
		plan.Batas = 10
	} else if plan.Batas > 100 {
		plan.Batas = 100
	}

	// Normalisasi tanggal periode pembanding bila ada
	if plan.Banding != nil {
		plan.Banding.Awal = normalizeDateOnly(plan.Banding.Awal)
		plan.Banding.Akhir = normalizeDateOnly(plan.Banding.Akhir)
		if plan.Banding.Awal != "" && plan.Banding.Akhir == "" {
			plan.Banding.Akhir = plan.Banding.Awal
		}
		if plan.Banding.Awal == "" && plan.Banding.Akhir == "" {
			plan.Banding = nil
		}
	}

	// Default periode untuk sumber yang butuh periode (rangkuman, produksi, kondisi_ringkas) bila kosong
	needsDateDefault := plan.Mode == "kondisi_ringkas" || plan.Mode == "banding_sumber" || plan.Mode == "tanpa_transaksi"
	for _, s := range plan.Sumber {
		if s == "rangkuman" || s == "rangkuman_toko" || s == "rangkuman_barang" || s == "rangkuman_pesanan" || s == "produksi_masak" || s == "produksi_matang" || s == "barang_rusak" {
			needsDateDefault = true
			break
		}
	}
	if plan.Start == "" && plan.End == "" && needsDateDefault {
		if strings.Contains(strings.ToLower(userText), "minggu ini") || strings.Contains(strings.ToLower(userText), "pekan ini") {
			plan.Start, plan.End = currentWeekRangeWIB(nowWIB)
		} else {
			plan.Start = formatYMD(nowWIB.Year(), int(nowWIB.Month()), 1)
			plan.End = formatYMD(nowWIB.Year(), int(nowWIB.Month()), nowWIB.Day())
		}
	}
	if plan.Start != "" && plan.End == "" {
		plan.End = plan.Start
	}
	if plan.End != "" && plan.Start == "" {
		plan.Start = plan.End
	}
	if plan.Date == "" {
		if plan.End != "" {
			plan.Date = plan.End
		} else {
			plan.Date = formatYMD(nowWIB.Year(), int(nowWIB.Month()), nowWIB.Day())
		}
	}

	// Cek ambiguitas nama entitas master (toko, barang, bahan, resep) di saringan agar tidak menebak
	for i := range plan.Saringan {
		f := &plan.Saringan[i]
		valStr, ok := f.Nilai.(string)
		if !ok || strings.TrimSpace(valStr) == "" {
			continue
		}
		if f.Op != "=" && f.Op != "mengandung" {
			continue
		}
		switch f.Field {
		case "nama_toko":
			hit, amb := matchTokoFromRef(valStr, ref)
			if hit != nil {
				f.Nilai = hit.NamaToko
			} else if len(amb) > 1 {
				btns := make([]TombolPilihan, 0, len(amb))
				for _, t := range amb {
					btns = append(btns, TombolPilihan{Label: t.NamaToko, Nilai: "yang " + t.NamaToko + " saja"})
				}
				return PlanValidationResult{
					Ambiguous:     true,
					AmbiguousMsg:  fmt.Sprintf("Nama toko '%s' cocok dengan beberapa toko. Maksud Anda yang mana?", valStr),
					AmbiguousBtns: btns,
				}
			}
		case "nama_barang":
			hit, amb := matchBarangFromRef(valStr, ref)
			if hit != nil {
				f.Nilai = hit.NamaBarang
			} else if len(amb) > 1 {
				btns := make([]TombolPilihan, 0, len(amb))
				for _, br := range amb {
					btns = append(btns, TombolPilihan{Label: br.NamaBarang, Nilai: "yang " + br.NamaBarang + " saja"})
				}
				return PlanValidationResult{
					Ambiguous:     true,
					AmbiguousMsg:  fmt.Sprintf("Nama barang '%s' cocok dengan beberapa barang. Maksud Anda yang mana?", valStr),
					AmbiguousBtns: btns,
				}
			}
		case "nama_bahan", "nama_bahan_asal", "nama_bahan_hasil":
			hit, amb := matchBahanFromRef(valStr, ref)
			if hit != nil {
				f.Nilai = hit.NamaBahan
			} else if len(amb) > 1 {
				btns := make([]TombolPilihan, 0, len(amb))
				for _, bh := range amb {
					btns = append(btns, TombolPilihan{Label: bh.NamaBahan, Nilai: "yang " + bh.NamaBahan + " saja"})
				}
				return PlanValidationResult{
					Ambiguous:     true,
					AmbiguousMsg:  fmt.Sprintf("Nama bahan '%s' cocok dengan beberapa bahan. Maksud Anda yang mana?", valStr),
					AmbiguousBtns: btns,
				}
			}
		}
	}

	return PlanValidationResult{
		OK:             true,
		SkippedSources: skipped,
	}
}

func currentWeekRangeWIB(nowWIB time.Time) (string, string) {
	wd := int(nowWIB.Weekday())
	if wd == 0 {
		wd = 7 // Minggu = hari ke-7 (Senin = 1)
	}
	monday := nowWIB.AddDate(0, 0, -(wd - 1))
	return formatYMD(monday.Year(), int(monday.Month()), monday.Day()),
		formatYMD(nowWIB.Year(), int(nowWIB.Month()), nowWIB.Day())
}
