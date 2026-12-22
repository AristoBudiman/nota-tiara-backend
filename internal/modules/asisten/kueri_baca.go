package asisten

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"backend/internal/database"
)

// Gerbang tunggal untuk SEMUA aksi baca (baca_*, export_*, tanya_data).
// Nilai yang memengaruhi hasil hanya berasal dari ucapan pengguna, pertanyaan lanjutan yang sah,
// atau tombol yang ditekan. Kalau tidak ada: tanya satu hal, simpan, lalu lanjutkan.

const (
	maksTombolNama = 5
	maksHasilPisah = 10
)

// SlotNama adalah satu isian nama (toko, barang, bahan, ...) pada pertanyaan baca.
type SlotNama struct {
	Field    string         `json:"field"` // kunci params (baca_*) atau field saringan (tanya_data)
	Jenis    string         `json:"jenis"` // toko, barang, bahan, resep, komposit, mitra, pemesan, titik
	Petunjuk string         `json:"petunjuk,omitempty"`
	Op       string         `json:"op,omitempty"`
	Wajib    bool           `json:"wajib,omitempty"`
	Beres    bool           `json:"beres,omitempty"`
	Pilihan  []KandidatNama `json:"pilihan,omitempty"`
}

// KueriBaca adalah pertanyaan baca lengkap yang bisa disimpan dan dilanjutkan.
type KueriBaca struct {
	Aksi   string                 `json:"aksi"`
	Params map[string]interface{} `json:"params,omitempty"`
	Plan   *TanyaDataPlan         `json:"plan,omitempty"`
	Ucapan string                 `json:"ucapan"`
	Slot   []SlotNama             `json:"slot,omitempty"`

	PeriodeBeres bool   `json:"periode_beres,omitempty"`
	Semua        bool   `json:"semua,omitempty"` // semua tanggal
	Awal         string `json:"awal,omitempty"`
	Akhir        string `json:"akhir,omitempty"`

	PerluPrive  bool   `json:"perlu_prive,omitempty"`
	PriveMurni  bool   `json:"prive_murni,omitempty"`
	PriveMulai  string `json:"prive_mulai,omitempty"`
	TanpaPrive  bool   `json:"tanpa_prive,omitempty"`
	Tawaran     string `json:"tawaran,omitempty"`
	TanggalAset string `json:"tanggal_aset,omitempty"`

	DariJawaban bool `json:"dari_jawaban,omitempty"` // dilanjutkan dari tombol/jawaban: tanpa Gemini
}

func (q *KueriBaca) salin() *KueriBaca {
	b, _ := json.Marshal(q)
	var out KueriBaca
	_ = json.Unmarshal(b, &out)
	return &out
}

// OpsiBaca adalah satu pilihan jawaban.
type OpsiBaca struct {
	Label string        `json:"label"`
	Nilai string        `json:"nilai"`
	Nama  *KandidatNama `json:"nama,omitempty"`
}

// TanyaBaca adalah satu hal yang sedang ditanyakan.
type TanyaBaca struct {
	Jenis  string     `json:"jenis"` // nama, periode, tanggal, prive, siklus, nota
	Slot   int        `json:"slot,omitempty"`
	Pesan  string     `json:"pesan"`
	Opsi   []OpsiBaca `json:"opsi,omitempty"`
	Tampil int        `json:"tampil"` // jumlah opsi yang menjadi tombol
}

// ============================================================================
// SIFAT TIAP AKSI
// ============================================================================

type sifatAksi struct {
	periode string // "rentang", "tanggal", "" (tidak perlu)
	semua   bool   // route mendukung semua tanggal
	sumber  string // sumber tanya_data yang setara
}

var sifatAksiBaca = map[string]sifatAksi{
	"baca_notas":              {"rentang", true, "nota"},
	"baca_rangkuman":          {"rentang", false, "rangkuman"},
	"baca_rangkuman_per_toko": {"rentang", false, "nota_detail"},
	"baca_pesanan_riwayat":    {"rentang", true, "pesanan"},
	"baca_pesanan_rangkuman":  {"rentang", false, "rangkuman_pesanan"},
	"baca_kas":                {"rentang", true, "kas"},
	"baca_aset_rincian_kas":   {"rentang", false, ""},
	"baca_pembelian":          {"rentang", true, "pembelian"},
	"baca_pecah_barang":       {"rentang", true, "pecah_barang"},
	"baca_opname":             {"rentang", true, "opname"},
	"export_catatan_besar":    {"rentang", false, ""},
	"baca_catatan_besar":      {"tanggal", false, ""},
	"baca_pesanan_catatan":    {"tanggal", false, ""},
	"baca_produksi_masak":     {"tanggal", false, "produksi_masak"},
	"baca_produksi_matang":    {"tanggal", false, "produksi_matang"},
	"baca_barang_rusak":       {"tanggal", false, "barang_rusak"},
	"baca_jurnal_dapur":       {"tanggal", false, ""},
	"baca_sisa_kemarin":       {"tanggal", false, ""},
	"export_catatan_pesanan":  {"tanggal", false, ""},
}

// sumberBerperiode: nilai = true bila route-nya mendukung semua tanggal.
var sumberBerperiode = map[string]bool{
	"nota": true, "nota_detail": true, "pesanan": true, "pesanan_detail": true, "kas": true,
	"pembelian": true, "pembelian_detail": true, "pecah_barang": true, "opname": true,
	"rangkuman": false, "rangkuman_toko": false, "rangkuman_barang": false, "rangkuman_pesanan": false,
	"produksi_masak": false, "produksi_matang": false, "barang_rusak": false,
}

var slotAksiBaca = map[string]SlotNama{
	"baca_notas":              {Field: "toko", Jenis: "toko"},
	"baca_detail_nota":        {Field: "toko", Jenis: "toko"},
	"baca_rangkuman_per_toko": {Field: "toko", Jenis: "toko", Wajib: true},
	"baca_kunjungan_toko":     {Field: "toko", Jenis: "toko", Wajib: true},
	"baca_toko":               {Field: "toko", Jenis: "toko"},
	"baca_barang":             {Field: "barang", Jenis: "barang"},
	"baca_bahan":              {Field: "bahan", Jenis: "bahan"},
	"baca_resep":              {Field: "resep", Jenis: "resep"},
	"baca_komposit":           {Field: "komposit", Jenis: "komposit"},
	"baca_pesanan_riwayat":    {Field: "pemesan", Jenis: "pemesan"},
	"baca_pesanan_detail":     {Field: "pemesan", Jenis: "pemesan"},
}

var aliasSlot = map[string][]string{
	"toko":     {"toko", "nama_toko"},
	"barang":   {"barang", "nama_barang"},
	"bahan":    {"bahan", "nama_bahan"},
	"resep":    {"resep", "nama_resep"},
	"komposit": {"komposit", "nama_komposit"},
	"pemesan":  {"pemesan", "nama_pemesan", "toko", "nama_toko"},
}

var jenisFieldPlan = map[string]string{
	"nama_toko": "toko", "nama_barang": "barang", "nama_bahan": "bahan",
	"nama_bahan_asal": "bahan", "nama_bahan_hasil": "bahan", "nama_resep": "resep",
	"nama_komposit": "komposit", "mitra": "mitra", "nama_pemesan": "pemesan", "nama_titik": "titik",
}

var labelJenis = map[string]string{
	"toko": "toko", "barang": "barang", "bahan": "bahan", "resep": "resep", "komposit": "komposit",
	"mitra": "toko/pemesan", "pemesan": "pemesan/toko", "titik": "titik pengambilan",
}

// ============================================================================
// SYARAT DARI UCAPAN
// ============================================================================

var (
	reBelumLunas    = regexp.MustCompile(`(?i)\b(?:(?:belum|blm|durung|tidak|ga|gak|nggak)\s+(?:di\s*)?(?:lunas\w*|bayar\w*|setor)|nunggak|tunggakan|menunggak)\b`)
	reSudahLunas    = regexp.MustCompile(`(?i)\b(?:lunas\w*|(?:sudah|udah|wis)\s+(?:di\s*)?bayar)\b`)
	reKataHutang    = regexp.MustCompile(`(?i)\b(?:hutang|utang|piutang|tagihan|bon)\b`)
	reMutasiKas     = regexp.MustCompile(`(?i)\b(?:mutasi|transaksi|masuk|keluar|pengeluaran|pemasukan|riwayat|rincian|daftar|catatan|arus|belanja|biaya|dipakai|habis|terbesar|kategori|per)\b`)
	reSaldoKas      = regexp.MustCompile(`(?i)\b(?:saldo|uang\s+kas|kas\s+(?:sekarang|saat\s+ini|tinggal|sisa))\b`)
	reKataData      = regexp.MustCompile(`(?i)\b(?:nota|penjualan|jual|omzet|omset|kas|saldo|pembelian|beli|stok|pesanan|produksi|rusak|aset|ekuitas|prive|laba|hutang|utang|piutang|resep|opname|jurnal|catatan|laku|terlaris|laris|retur|rangkuman|laporan|export|harga|bahan|barang|toko|pengeluaran|pemasukan)\b`)
	reSinyalKuat    = regexp.MustCompile(`(?i)^(?:nah\s+|terus\s+|lalu\s+|trus\s+|oke\s+|ok\s+)*(?:kalau|kalo|nek|bagaimana\s+(?:dengan|kalau)|gimana\s+(?:kalau|dengan)|yang\s+.+\s+(?:saja|aja)\s*[?.!]*$|khusus\s+|filter\s+|urutkan|bandingkan\s+dengan|dibanding\s+)`)
	reMintaSemua    = regexp.MustCompile(`(?i)(?:\bdua[- ]?duanya\b|\bdua2nya\b|\bkedua(?:nya|\s+toko)\b|\bketiganya\b|\bsemuanya\b|\bsemua\s+(?:toko|cabang|barang|bahan|roti|resep)\b)`)
	reKataPriveSaja = regexp.MustCompile(`(?i)\bprive\b`)
	reLabaTumbuh    = regexp.MustCompile(`(?i)\b(?:laba|pertumbuhan|rugi)\b`)
	reHurufAngka    = regexp.MustCompile(`[^a-z0-9]+`)
)

func syaratLunasDariUcapan(ucapan string) (nilai, ada bool) {
	if reBelumLunas.MatchString(ucapan) {
		if reSudahLunas.MatchString(reBelumLunas.ReplaceAllString(ucapan, " ")) {
			return false, false // "sudah lunas atau belum lunas": tidak menyaring
		}
		return false, true
	}
	if reSudahLunas.MatchString(ucapan) && !strings.Contains(strings.ToLower(ucapan), "belum") {
		return true, true
	}
	return false, false
}

func diucapkan(ucapan, nilai string) bool {
	a := reHurufAngka.ReplaceAllString(strings.ToLower(ucapan), "")
	b := reHurufAngka.ReplaceAllString(strings.ToLower(nilai), "")
	return b != "" && strings.Contains(a, b)
}

func statusDiucapkan(ucapan, status string) bool {
	l := strings.ToLower(ucapan)
	switch strings.ToUpper(status) {
	case "DIBATALKAN":
		return strings.Contains(l, "batal")
	case "SELESAI":
		return strings.Contains(l, "selesai") || strings.Contains(l, "sudah retur") || strings.Contains(l, "sudah diretur")
	case "KIRIM":
		return strings.Contains(l, "kirim") || strings.Contains(l, "belum retur") || strings.Contains(l, "belum diretur") || strings.Contains(l, "belum selesai")
	}
	return diucapkan(ucapan, status)
}

func jenisKasDiucapkan(ucapan, jenis string) bool {
	l := strings.ToLower(ucapan)
	var kata []string
	switch strings.ToUpper(jenis) {
	case "KELUAR":
		kata = []string{"keluar", "metu", "belanja", "bayar", "biaya", "beli", "dipakai", "habis", "prive", "gaji", "rumah tangga"}
	case "MASUK":
		kata = []string{"masuk", "mlebu", "pendapatan", "terima", "penerimaan", "setor"}
	}
	for _, k := range kata {
		if strings.Contains(l, k) {
			return true
		}
	}
	return false
}

// bersihkanSyarat membuang syarat yang diisi Gemini tanpa dasar di ucapan, dan
// menambahkan "belum lunas" bila pengguna menyebutnya tetapi Gemini lupa.
func bersihkanSyarat(q *KueriBaca) {
	lunas, adaLunas := syaratLunasDariUcapan(q.Ucapan)
	if q.Plan == nil {
		p := q.Params
		def, _ := GetAction(q.Aksi)
		delete(p, "lunas")
		delete(p, "is_lunas")
		if adaLunas && strings.Contains(def.ParamSchema, `"is_lunas"`) {
			p["is_lunas"] = lunas
		} else if q.Aksi != "baca_kas" && strings.Contains(def.ParamSchema, `"is_lunas"`) && reKataHutang.MatchString(q.Ucapan) {
			p["is_lunas"] = false
		}
		if s := getParamString(p, "status"); s != "" && !statusDiucapkan(q.Ucapan, s) {
			delete(p, "status")
		}
		if s := getParamString(p, "jenis"); s != "" && !jenisKasDiucapkan(q.Ucapan, s) {
			delete(p, "jenis")
		}
		if b, ok := getParamBool(p, "menipis_saja"); ok && b && !regexp.MustCompile(`(?i)menipis|tipis|habis|hampir|kurang|minimum|limit|entek`).MatchString(q.Ucapan) {
			delete(p, "menipis_saja")
		}
		for _, k := range []string{"no_nota", "nota_id", "pesanan_id", "id"} {
			if s := getParamString(p, k); s != "" && !diucapkan(q.Ucapan, s) {
				delete(p, k)
			}
		}
		delete(p, "toko_id")
		return
	}
	punyaLunas, sumberLunas := false, false
	for _, s := range q.Plan.Sumber {
		if src, ok := GetCatalogSource(s); ok && src.HasField("is_lunas") {
			sumberLunas = true
		}
	}
	var out []TanyaFilter
	for _, f := range q.Plan.Saringan {
		switch f.Field {
		case "is_lunas":
			if !adaLunas && !reKataHutang.MatchString(q.Ucapan) {
				continue
			}
			punyaLunas = true
		case "status":
			if s, ok := f.Nilai.(string); ok && f.Op == "=" && !statusDiucapkan(q.Ucapan, s) {
				continue
			}
		case "toko_id", "barang_id", "bahan_id", "id", "nota_id":
			if !diucapkan(q.Ucapan, fmt.Sprintf("%v", f.Nilai)) {
				continue
			}
		}
		out = append(out, f)
	}
	if adaLunas && !punyaLunas && sumberLunas {
		out = append(out, TanyaFilter{Field: "is_lunas", Op: "=", Nilai: lunas})
	}
	q.Plan.Saringan = out
}

func (q *KueriBaca) belumLunas() bool {
	if q.Plan == nil {
		v, ada := getParamBool(q.Params, "is_lunas", "lunas")
		return ada && !v
	}
	for _, f := range q.Plan.Saringan {
		if f.Field == "is_lunas" && f.Op == "=" {
			if v, ok := toBool(f.Nilai); ok && !v {
				return true
			}
		}
	}
	return false
}

// saldoSaja: pertanyaan kas yang hanya menanyakan saldo (kondisi sekarang), bukan mutasi.
func saldoSaja(ucapan string) bool {
	return !reMutasiKas.MatchString(ucapan) || (reSaldoKas.MatchString(ucapan) && !regexp.MustCompile(`(?i)\b(?:mutasi|transaksi|masuk|keluar|pengeluaran|pemasukan|riwayat)\b`).MatchString(ucapan))
}

// lanjutanSah memastikan pesan memang kelanjutan pertanyaan sebelumnya, bukan sekadar kata Gemini.
func lanjutanSah(ucapan string, dariGemini bool) bool {
	t := strings.TrimSpace(ucapan)
	if reSinyalKuat.MatchString(t) {
		return true
	}
	return (dariGemini || reFollowUpSignal.MatchString(t)) && !reKataData.MatchString(t) && len(strings.Fields(t)) <= 7
}

// ============================================================================
// MENYUSUN KUERI
// ============================================================================

func tambahSlot(q *KueriBaca, s SlotNama) {
	for i := range q.Slot {
		if q.Slot[i].Field == s.Field {
			q.Slot[i] = s
			return
		}
	}
	q.Slot = append(q.Slot, s)
}

// petikSlot memindahkan nama dari params/saringan menjadi slot yang wajib dicocokkan ulang.
func petikSlot(q *KueriBaca) {
	if q.Plan == nil {
		if s, ok := slotAksiBaca[q.Aksi]; ok {
			s.Petunjuk = getParamString(q.Params, aliasSlot[s.Jenis]...)
			for _, k := range aliasSlot[s.Jenis] {
				delete(q.Params, k)
			}
			if s.Petunjuk != "" || s.Wajib {
				q.Slot = append(q.Slot, s)
			}
		}
		return
	}
	var sisa []TanyaFilter
	for _, f := range q.Plan.Saringan {
		jenis, ok := jenisFieldPlan[f.Field]
		if !ok {
			sisa = append(sisa, f)
			continue
		}
		var nama []string
		switch v := f.Nilai.(type) {
		case string:
			nama = append(nama, v)
		case []interface{}:
			for _, x := range v {
				nama = append(nama, fmt.Sprintf("%v", x))
			}
		}
		op := "="
		if f.Op == "!=" {
			op = "!="
		}
		gabung := strings.TrimSpace(strings.Join(nama, " "))
		if gabung == "" {
			continue
		}
		tambahSlot(q, SlotNama{Field: f.Field, Jenis: jenis, Petunjuk: gabung, Op: op})
	}
	q.Plan.Saringan = sisa
	if n := strings.TrimSpace(q.Plan.ResepNama); n != "" {
		tambahSlot(q, SlotNama{Field: "nama_resep", Jenis: "resep", Petunjuk: n, Op: "="})
		q.Plan.ResepNama = ""
	}
}

// slotYangDilupakan menambah nama yang jelas disebut pengguna tetapi tidak dikirim Gemini,
// supaya jawaban tidak diam-diam memuat data semua toko.
func slotYangDilupakan(q *KueriBaca, ref ReferenceData) {
	if len(q.Slot) > 0 && q.Slot[0].Petunjuk != "" && q.Plan == nil {
		return
	}
	tokos, barangs, bahans := kandidatRef("toko", ref), kandidatRef("barang", ref), kandidatRef("bahan", ref)
	sebutToko := func() string {
		h := cocokkanNama(q.Ucapan, "", tokos, "toko", kataDariNama(barangs, bahans))
		if h.Tersebut && (len(h.Cocok) == 0 || !h.Meragukan || h.Skor >= 0.9) {
			return h.Frasa
		}
		return ""
	}
	sebutPenuh := func(k []KandidatNama) string {
		if p := cariNamaLengkap(tokenNama(q.Ucapan), k); len(p) > 0 {
			return p[0].k.Nama
		}
		return ""
	}
	if q.Plan == nil {
		if s, ok := slotAksiBaca[q.Aksi]; ok {
			var f string
			switch s.Jenis {
			case "toko", "pemesan":
				f = sebutToko()
			case "barang":
				f = sebutPenuh(barangs)
			case "bahan":
				f = sebutPenuh(bahans)
			}
			if f != "" {
				s.Petunjuk = f
				q.Slot = nil
				tambahSlot(q, s)
			}
			return
		}
		// Aksi ini tidak punya saringan nama; pindahkan ke sumber yang punya.
		ganti := func(sumber, field, jenis, nama string) {
			q.Plan = &TanyaDataPlan{Mode: "agregasi", Sumber: []string{sumber}}
			if sumber == "pembelian_detail" || sumber == "opname" {
				q.Plan.Mode = "daftar"
			}
			if sumber == "rangkuman_toko" {
				for _, f := range []string{"kirim", "retur", "diskon", "pendapatan"} {
					q.Plan.Hitungan = append(q.Plan.Hitungan, TanyaMetric{Fungsi: "sum", Field: f, Alias: f})
				}
			}
			q.Aksi, q.Params = "tanya_data", nil
			tambahSlot(q, SlotNama{Field: field, Jenis: jenis, Petunjuk: nama, Op: "="})
		}
		switch q.Aksi {
		case "baca_rangkuman":
			if f := sebutToko(); f != "" {
				ganti("rangkuman_toko", "nama_toko", "toko", f)
			} else if f := sebutPenuh(barangs); f != "" {
				ganti("rangkuman_barang", "nama_barang", "barang", f)
			}
		case "baca_pembelian":
			if f := sebutPenuh(bahans); f != "" {
				ganti("pembelian_detail", "nama_bahan", "bahan", f)
			}
		case "baca_opname":
			if f := sebutPenuh(bahans); f != "" {
				ganti("opname", "nama_bahan", "bahan", f)
			}
		case "baca_produksi_matang", "baca_barang_rusak":
			if f := sebutPenuh(barangs); f != "" {
				ganti(sifatAksiBaca[q.Aksi].sumber, "nama_barang", "barang", f)
			}
		}
		return
	}
	punya := map[string]bool{}
	for _, s := range q.Slot {
		punya[s.Jenis] = true
	}
	adaField := func(f string) bool {
		for _, s := range q.Plan.Sumber {
			if src, ok := GetCatalogSource(s); ok && src.HasField(f) {
				return true
			}
		}
		return false
	}
	if q.Plan.Mode != "kondisi_ringkas" && q.Plan.Mode != "stok_batch" && !punya["toko"] && !punya["mitra"] && !punya["pemesan"] && !punya["titik"] {
		for _, f := range []string{"nama_toko", "mitra", "nama_titik"} {
			if adaField(f) {
				if n := sebutToko(); n != "" {
					tambahSlot(q, SlotNama{Field: f, Jenis: jenisFieldPlan[f], Petunjuk: n, Op: "="})
				}
				break
			}
		}
	}
	if adaField("nama_barang") && !punya["barang"] {
		if n := sebutPenuh(barangs); n != "" {
			tambahSlot(q, SlotNama{Field: "nama_barang", Jenis: "barang", Petunjuk: n, Op: "="})
		}
	} else if adaField("nama_bahan") && !punya["bahan"] && q.Plan.Mode != "stok_batch" {
		if n := sebutPenuh(bahans); n != "" {
			tambahSlot(q, SlotNama{Field: "nama_bahan", Jenis: "bahan", Petunjuk: n, Op: "="})
		}
	}
}

func buangTanggal(p map[string]interface{}) {
	for _, f := range AllDateParamFields {
		delete(p, f)
	}
}

// susunKueri mengubah maksud dari Gemini menjadi kueri yang hanya berisi nilai berdasar ucapan/lanjutan.
func susunKueri(uc UserContext, aksi string, params map[string]interface{}, plan *TanyaDataPlan, ucapan string, ref ReferenceData, prev *ReadHistoryEntry, dariGemini bool, now time.Time) *KueriBaca {
	q := &KueriBaca{Aksi: aksi, Params: cloneParams(params), Plan: plan, Ucapan: ucapan}
	if q.Params == nil {
		q.Params = map[string]interface{}{}
	}
	lanjut := lanjutanSah(ucapan, dariGemini) && prev != nil && prev.Kueri != nil
	per := uraikanPeriode(ucapan, now)

	// Tanggal kiriman Gemini hanya cadangan bila pengguna memang menyebut waktu yang tidak dikenali kode.
	gAwal := getParamString(q.Params, "start_date", "start", "tanggal", "date")
	gAkhir := getParamString(q.Params, "end_date", "end", "date", "tanggal")
	if plan != nil {
		plan.PriveMulai = ""
		gAwal, gAkhir = plan.Start, plan.End
		if gAwal == "" {
			gAwal = plan.Date
		}
		if gAkhir == "" {
			gAkhir = plan.Date
		}
		plan.Start, plan.End, plan.Date = "", "", ""
		q.Params = nil
	} else {
		buangTanggal(q.Params)
	}

	petikSlot(q)
	bersihkanSyarat(q)

	if lanjut {
		q = gabungLanjutan(q, prev, ref)
	}
	slotYangDilupakan(q, ref)
	alihkanAksi(q, uc, per)

	// Periode
	switch {
	case per.OK:
		q.PeriodeBeres, q.Semua, q.Awal, q.Akhir = true, false, per.Awal, per.Akhir
	case per.Semua:
		q.PeriodeBeres, q.Semua, q.Awal, q.Akhir = true, true, "", ""
	case per.Disebut && normalizeDateOnly(gAwal) != "" && normalizeDateOnly(gAkhir) != "":
		q.PeriodeBeres, q.Semua, q.Awal, q.Akhir = true, false, normalizeDateOnly(gAwal), normalizeDateOnly(gAkhir)
	case per.Disebut:
		q.PeriodeBeres = false
	case lanjut:
		k := prev.Kueri
		if k.PeriodeBeres {
			q.PeriodeBeres, q.Semua, q.Awal, q.Akhir = true, k.Semua, k.Awal, k.Akhir
		}
	}
	if q.Plan != nil {
		banding := q.Plan.Banding
		q.Plan.Banding = nil
		switch {
		case per.BandingAwal != "":
			q.Plan.Banding = &TanyaPeriodeBanding{Awal: per.BandingAwal, Akhir: per.BandingAkhir}
		case banding != nil && per.OK && (reBanding.MatchString(ucapan) || reNaikTurun.MatchString(ucapan)):
			a, b := periodeSebelumnya(per.Awal, per.Akhir)
			q.Plan.Banding = &TanyaPeriodeBanding{Awal: a, Akhir: b}
		case banding != nil && per.Disebut && !per.OK:
			q.Plan.Banding = banding
		case banding != nil && lanjut && q.Awal != "" && per.OK == false:
			q.Plan.Banding = banding
		}
	}
	// Prive lewat mutasi kas (akun tanpa izin analisis aset): "bulan ini" tetap bukan tanggal mulai.
	if q.pakaiKas() && reKataPriveSaja.MatchString(ucapan) && !q.Semua {
		hp := uraikanPrive(ucapan, now)
		q.PeriodeBeres = hp.Mulai != ""
		if q.PeriodeBeres {
			q.Awal, q.Akhir = hp.Mulai, hp.Analisis
			if q.Akhir == "" {
				q.Akhir = ymd(now)
			}
		}
	}
	siapkanAset(q, prev, lanjut, now)
	return q
}

func (q *KueriBaca) pakaiKas() bool {
	return q.Aksi == "baca_kas" || (q.Plan != nil && len(q.Plan.Sumber) == 1 && q.Plan.Sumber[0] == "kas")
}

func planTipis(p *TanyaDataPlan) bool {
	return p != nil && len(p.Hitungan) == 0 && len(p.Kelompok) == 0 && p.Urutan == nil && p.Tren == "" && p.Banding == nil &&
		(p.Mode == "agregasi" || p.Mode == "daftar" || p.Mode == "")
}

// gabungLanjutan mewarisi pertanyaan sebelumnya; yang disebut di pesan baru menimpa yang lama.
func gabungLanjutan(q *KueriBaca, prev *ReadHistoryEntry, ref ReferenceData) *KueriBaca {
	lama := prev.Kueri.salin()
	lama.PeriodeBeres = false
	lama.DariJawaban = false
	lama.Ucapan = q.Ucapan
	ulangAksiLama := q.Aksi == lama.Aksi && q.Plan == nil
	if q.Plan != nil && lama.Plan == nil && planTipis(q.Plan) {
		ulangAksiLama = len(q.Plan.Sumber) == 0 || q.Plan.Sumber[0] == sifatAksiBaca[lama.Aksi].sumber
	}
	baru := q
	switch {
	case ulangAksiLama:
		baru = lama
		if q.Plan == nil {
			for k, v := range q.Params {
				baru.Params[k] = v
			}
		} else if v, ada := syaratLunasDariUcapan(q.Ucapan); ada {
			baru.Params["is_lunas"] = v
		}
	case q.Plan != nil && lama.Plan != nil:
		q.Plan = MergeFollowUpTanyaPlan(q.Plan, &ReadHistoryEntry{Aksi: "tanya_data", Plan: lama.Plan}, q.Ucapan, true)
	case q.Plan != nil:
		q.Plan = MergeFollowUpTanyaPlan(q.Plan, &ReadHistoryEntry{Aksi: lama.Aksi, Params: lama.Params}, q.Ucapan, true)
	default:
		return q // aksi berbeda: hanya periode yang boleh diwarisi
	}
	// Nama: yang disebut sekarang menang, selain itu pakai nama lama yang sudah pasti.
	slotBaru := q.Slot
	baru.Slot = nil
	for _, s := range lama.Slot {
		if baru.Plan != nil && lama.Plan == nil {
			s.Field = map[string]string{"toko": "nama_toko", "barang": "nama_barang", "bahan": "nama_bahan", "pemesan": "nama_pemesan", "resep": "nama_resep"}[s.Field]
			s.Op = "="
		}
		if s.Field != "" && s.Beres {
			tambahSlot(baru, s)
		}
	}
	disebut := func(jenis, petunjuk string) bool {
		k := kandidatRef(jenis, ref)
		if len(k) == 0 {
			k = kandidatRef("toko", ref)
		}
		return cocokkanNama(q.Ucapan, petunjuk, k, jenis, nil).Tersebut
	}
	for _, s := range slotBaru {
		if s.Petunjuk == "" || (!disebut(s.Jenis, s.Petunjuk) && punyaJenis(baru.Slot, s.Jenis)) {
			continue
		}
		if ulangAksiLama && baru.Plan == nil {
			s.Field = slotAksiBaca[baru.Aksi].Field
			s.Wajib = slotAksiBaca[baru.Aksi].Wajib
			if s.Field == "" {
				continue
			}
		}
		tambahSlot(baru, s)
	}
	// "kalau Swalayan?" yang tidak diteruskan Gemini
	for i, s := range baru.Slot {
		if s.Beres && s.Jenis == "toko" && disebut("toko", "") {
			baru.Slot[i] = SlotNama{Field: s.Field, Jenis: s.Jenis, Op: s.Op, Wajib: s.Wajib, Petunjuk: q.Ucapan}
		}
	}
	return baru
}

func punyaJenis(slot []SlotNama, jenis string) bool {
	for _, s := range slot {
		if s.Jenis == jenis {
			return true
		}
	}
	return false
}

// alihkanAksi memindahkan pertanyaan ke aksi yang aturannya tepat.
func alihkanAksi(q *KueriBaca, uc UserContext, per hasilPeriode) {
	satuSumber := func(s string) bool { return q.Plan != nil && len(q.Plan.Sumber) == 1 && q.Plan.Sumber[0] == s }
	// "prive ..." selalu lewat analisis aset supaya tanggal mulainya ditanyakan.
	if reKataPriveSaja.MatchString(q.Ucapan) && per.BandingAwal == "" && (q.Aksi == "baca_kas" || satuSumber("kas")) &&
		UserHasPermission(uc.Role, uc.Permissions, "view_analisis_aset") {
		q.Aksi, q.Params, q.Plan, q.Slot = "baca_aset_live", map[string]interface{}{}, nil, nil
	}
	if satuSumber("aset") && planTipis(&TanyaDataPlan{Mode: q.Plan.Mode, Kelompok: q.Plan.Kelompok, Tren: q.Plan.Tren, Banding: q.Plan.Banding}) {
		q.Aksi, q.Params, q.Plan, q.Slot = "baca_aset_live", map[string]interface{}{}, nil, nil
	}
	if satuSumber("kas") && len(q.Plan.Saringan) == 0 && len(q.Plan.Kelompok) == 0 && saldoSaja(q.Ucapan) && reSaldoKas.MatchString(q.Ucapan) {
		q.Aksi, q.Params, q.Plan, q.Slot = "baca_kas", map[string]interface{}{}, nil, nil
	}
	// Produksi / barang rusak untuk rentang: route aksi hanya satu hari, mesin tanya_data membaca per hari.
	if q.Plan == nil && per.OK && per.Awal != per.Akhir && sifatAksiBaca[q.Aksi].periode == "tanggal" && sifatAksiBaca[q.Aksi].sumber != "" {
		q.Plan = &TanyaDataPlan{Mode: "daftar", Sumber: []string{sifatAksiBaca[q.Aksi].sumber}}
		q.Aksi, q.Params = "tanya_data", nil
	}
}

func siapkanAset(q *KueriBaca, prev *ReadHistoryEntry, lanjut bool, now time.Time) {
	pakaiAset := q.Aksi == "baca_aset_live" || (q.Plan != nil && containsStr(q.Plan.Sumber, "aset"))
	if !pakaiAset {
		return
	}
	hp := uraikanPrive(q.Ucapan, now)
	q.TanggalAset = hp.Analisis
	q.PriveMurni, q.PriveMulai, q.Tawaran, q.TanpaPrive = hp.Murni, hp.Mulai, hp.Tawaran, hp.Tanpa
	q.PerluPrive = true
	if hp.Analisis != "" {
		q.Akhir = hp.Analisis
		if q.Awal == "" || q.Awal > q.Akhir {
			q.Awal = hp.Analisis
		}
	}
	ringkas := q.Plan != nil && q.Plan.Mode == "kondisi_ringkas"
	switch {
	case q.PriveMulai != "":
	case ringkas, hp.SatuAngka:
		q.TanpaPrive = true
	case lanjut && !reKataPrive.MatchString(q.Ucapan) && !reAsetUmum.MatchString(q.Ucapan):
		k := prev.Kueri
		if k.PerluPrive {
			q.PriveMulai, q.TanpaPrive, q.PriveMurni = k.PriveMulai, k.TanpaPrive, k.PriveMurni
		}
	}
}

// ============================================================================
// KANDIDAT NAMA
// ============================================================================

func kandidatRef(jenis string, ref ReferenceData) []KandidatNama {
	var out []KandidatNama
	switch jenis {
	case "toko", "titik":
		for _, t := range ref.Tokos {
			out = append(out, KandidatNama{ID: t.ID, Nama: t.NamaToko})
		}
		if jenis == "titik" {
			out = append(out, KandidatNama{Nama: "PABRIK"})
		}
	case "barang":
		for _, b := range ref.Barangs {
			out = append(out, KandidatNama{ID: b.ID, Nama: b.NamaBarang})
		}
	case "bahan":
		for _, b := range ref.Bahans {
			out = append(out, KandidatNama{ID: b.ID, Nama: b.NamaBahan})
		}
	case "resep":
		for _, r := range ref.Reseps {
			out = append(out, KandidatNama{ID: r.ID, Nama: r.NamaResep})
		}
	}
	return out
}

func kandidatNama(ctx context.Context, uc UserContext, jenis string, ref ReferenceData) []KandidatNama {
	out := kandidatRef(jenis, ref)
	tambah := func(sumber string, fields ...string) {
		src, ok := GetCatalogSource(sumber)
		if !ok || !UserHasSourceAccess(src, uc.Role, uc.Permissions) {
			return
		}
		fs, code, err := fetchCatalogSource(ctx, uc, sumber, "", "", TodayWIB(), true)
		if err != nil || code != 200 {
			return
		}
		ada := map[string]bool{}
		for _, k := range out {
			ada[strings.ToLower(k.Nama)] = true
		}
		for _, r := range fs.Rows {
			for _, f := range fields {
				n := strings.TrimSpace(rowString(r, f))
				if n != "" && !ada[strings.ToLower(n)] {
					ada[strings.ToLower(n)] = true
					out = append(out, KandidatNama{Nama: n})
				}
			}
		}
	}
	switch jenis {
	case "mitra":
		out = kandidatRef("toko", ref)
		tambah("aset_rincian", "mitra")
	case "pemesan":
		out = kandidatRef("toko", ref)
		tambah("pesanan", "nama_pemesan", "nama_toko")
	case "komposit":
		tambah("komposit", "nama_komposit")
	case "resep":
		if len(out) == 0 {
			tambah("resep", "nama_resep")
		}
	}
	return out
}

// kandidatNamaLama mengambil nama toko yang tersimpan di nota (NamaTokoSnapshot) untuk toko
// yang sudah dihapus atau berganti nama. Hanya bila akun boleh melihat riwayatnya.
func kandidatNamaLama(ctx context.Context, uc UserContext, ref ReferenceData) []KandidatNama {
	kini := map[uint]string{}
	for _, t := range ref.Tokos {
		kini[t.ID] = t.NamaToko
	}
	var out []KandidatNama
	ada := map[string]bool{}
	for _, r := range []struct{ path, izin string }{
		{"/api/notas", "view_riwayat_nota"}, {"/api/pesanan/riwayat", "view_riwayat_pesanan"},
	} {
		if !UserHasPermission(uc.Role, uc.Permissions, r.izin) {
			continue
		}
		resp, err := callReadOnlyGET(ctx, r.path, uc.Token)
		if err != nil || resp.StatusCode != http.StatusOK {
			continue
		}
		var list []struct {
			TokoID           *uint  `json:"TokoID"`
			NamaTokoSnapshot string `json:"NamaTokoSnapshot"`
		}
		_ = json.Unmarshal(resp.Body, &list)
		for _, n := range list {
			nama := strings.TrimSpace(n.NamaTokoSnapshot)
			if n.TokoID == nil || *n.TokoID == 0 || nama == "" || strings.EqualFold(nama, kini[*n.TokoID]) {
				continue
			}
			kunci := fmt.Sprintf("%d|%s", *n.TokoID, strings.ToLower(nama))
			if ada[kunci] {
				continue
			}
			ada[kunci] = true
			out = append(out, KandidatNama{ID: *n.TokoID, Nama: nama, NamaKini: kini[*n.TokoID], Terhapus: kini[*n.TokoID] == ""})
		}
	}
	return out
}

// ============================================================================
// LANGKAH GERBANG
// ============================================================================

func opsiNama(k []KandidatNama) []OpsiBaca {
	out := make([]OpsiBaca, 0, len(k))
	for i := range k {
		c := k[i]
		out = append(out, OpsiBaca{Label: c.Label(), Nilai: "nama", Nama: &c})
	}
	return out
}

func tampilNama(n int) int {
	if n > maksTombolNama {
		return maksTombolNama
	}
	return n
}

// langkahNama mengembalikan pertanyaan, atau jawaban akhir bila nama tidak ditemukan.
func langkahNama(ctx context.Context, uc UserContext, q *KueriBaca, ref ReferenceData) (*TanyaBaca, *AsistenResponse) {
	for i := 0; i < len(q.Slot); i++ {
		s := &q.Slot[i]
		if s.Beres {
			continue
		}
		label := labelJenis[s.Jenis]
		kand := kandidatNama(ctx, uc, s.Jenis, ref)
		tanya := func(pesan string, opsi []OpsiBaca) *TanyaBaca {
			t := &TanyaBaca{Jenis: "nama", Slot: i, Pesan: pesan, Opsi: opsi, Tampil: tampilNama(len(opsi))}
			if sisa := len(opsi) - t.Tampil; sisa > 0 {
				t.Pesan += fmt.Sprintf("\nMasih ada %d nama lain yang cocok; ketik namanya lebih lengkap bila tidak ada di tombol.", sisa)
			}
			return t
		}
		var lain map[string]bool
		switch s.Jenis {
		case "toko", "mitra", "pemesan", "titik":
			lain = kataDariNama(kandidatRef("barang", ref), kandidatRef("bahan", ref))
		case "barang", "bahan", "resep", "komposit":
			lain = kataDariNama(kandidatRef("toko", ref))
			for _, k := range kand {
				for _, t := range tokenNama(k.Nama) {
					delete(lain, t)
				}
			}
		}
		jenisCocok := s.Jenis
		if jenisCocok == "mitra" || jenisCocok == "pemesan" || jenisCocok == "titik" {
			jenisCocok = "toko"
		}
		h := cocokkanNama(q.Ucapan, s.Petunjuk, kand, jenisCocok, lain)

		// "Dahlia Lama" bukan "Dahlia Baru": kata umum yang menempel di belakang nama ikut dicocokkan
		// bila memang ada nama yang memuatnya, di master atau di nota.
		if frasa := frasaBerekor(q.Ucapan, h.Frasa); jenisCocok == "toko" && frasa != "" && (len(h.Cocok) == 1 || !h.Pasti && len(h.Cocok) > 1) {
			pas := kandidatMemuat(h.Cocok, frasa)
			if len(pas) == 0 {
				pas = kandidatMemuat(kandidatNamaLama(ctx, uc, ref), frasa)
			}
			if len(pas) > 0 {
				h.Cocok, h.Frasa, h.Meragukan, h.Pasti = pas, frasa, false, false
			}
		}

		// Tidak ada (atau hanya sebagian) di master: cari di nama yang tersimpan pada nota.
		if jenisCocok == "toko" && h.Tersebut && (len(h.Cocok) == 0 || h.Meragukan) {
			if lama := kandidatNamaLama(ctx, uc, ref); len(lama) > 0 {
				hl := cocokkanNama(q.Ucapan, s.Petunjuk, lama, jenisCocok, lain)
				if len(hl.Cocok) > 0 && (len(h.Cocok) == 0 || !hl.Meragukan || hl.Skor > h.Skor) {
					h = hl
				} else if len(hl.Cocok) > 0 {
					h.Cocok = append(h.Cocok, hl.Cocok...)
				}
			}
		}

		semua := len(h.Cocok) > 1 && !h.Pasti && mintaSemuaNama(q.Ucapan, h.Frasa)
		switch {
		case len(h.Cocok) > 0 && !h.Meragukan && (h.Pasti || semua || len(h.Cocok) == 1):
			s.Pilihan, s.Beres = h.Cocok, true
		case len(h.Cocok) > 1:
			return tanya(fmt.Sprintf("Ada %d %s yang cocok dengan '%s'. Maksud Anda yang mana?", len(h.Cocok), label, h.Frasa), opsiNama(h.Cocok)), nil
		case len(h.Cocok) == 1:
			return tanya(fmt.Sprintf("Nama %s '%s' tidak ada yang persis sama. Maksud Anda %s?", label, h.Frasa, h.Cocok[0].Label()), opsiNama(h.Cocok)), nil
		case h.Tersebut:
			pesan := fmt.Sprintf("Nama %s '%s' tidak ditemukan.", label, h.Frasa)
			if s.Jenis == "toko" && !UserHasPermission(uc.Role, uc.Permissions, "view_riwayat_nota") {
				pesan = fmt.Sprintf("Nama toko '%s' tidak ditemukan di daftar toko aktif.", h.Frasa)
			}
			dekat := namaTerdekat(h.Frasa, kand)
			if len(dekat) > 0 {
				return tanya(pesan+" Nama terdekat ada di tombol berikut.", opsiNama(dekat)), nil
			}
			return nil, &AsistenResponse{Status: "dibaca", Pesan: pesan + " Periksa ejaannya lalu coba lagi."}
		case h.Frasa == "-" && !s.Wajib:
			q.Slot = append(q.Slot[:i], q.Slot[i+1:]...) // hanya kata umum ("daftar roti")
			i--
		case s.Petunjuk != "":
			// Nama hanya dari Gemini, tidak pernah diucapkan pengguna.
			g := cocokkanNama(s.Petunjuk, "", kand, jenisCocok, nil)
			opsi := opsiNama(g.Cocok)
			if !s.Wajib {
				opsi = append(opsi, OpsiBaca{Label: "Semua " + label, Nilai: "tanpa_saringan"})
			}
			if len(opsi) == 0 {
				return nil, &AsistenResponse{Status: "dibaca", Pesan: fmt.Sprintf("Nama %s '%s' tidak ditemukan. Periksa ejaannya lalu coba lagi.", label, s.Petunjuk)}
			}
			return tanya(fmt.Sprintf("Untuk %s yang mana?", label), opsi), nil
		case s.Wajib:
			return tanya(fmt.Sprintf("Untuk %s yang mana?", label), opsiNama(kand)), nil
		default:
			q.Slot = append(q.Slot[:i], q.Slot[i+1:]...)
			i--
		}
	}
	return nil, nil
}

var kataEkorNama = himpunan("lama baru satu dua tiga besar kecil cabang pagi siang sore malam")

// frasaBerekor mengembalikan frasa nama beserta kata umum tepat di belakangnya ("dahlia lama"), atau "".
func frasaBerekor(ucapan, frasa string) string {
	tu, tf := tokenNama(ucapan), tokenNama(frasa)
	for i := 0; len(tf) > 0 && i+len(tf) < len(tu); i++ {
		if strings.Join(tu[i:i+len(tf)], " ") == strings.Join(tf, " ") && kataEkorNama[tu[i+len(tf)]] {
			return strings.Join(tu[i:i+len(tf)+1], " ")
		}
	}
	return ""
}

func kandidatMemuat(kand []KandidatNama, frasa string) []KandidatNama {
	var out []KandidatNama
	for _, k := range kand {
		if strings.Contains(" "+strings.Join(tokenNama(k.Nama), " ")+" ", " "+frasa+" ") {
			out = append(out, k)
		}
	}
	return out
}

func mintaSemuaNama(ucapan, frasa string) bool {
	if reMintaSemua.MatchString(ucapan) {
		return true
	}
	f := strings.Fields(frasa)
	return len(f) > 0 && strings.Contains(" "+strings.Join(tokenNama(ucapan), " ")+" ", " semua "+f[0]+" ")
}

// kebutuhanPeriode: jenis pertanyaan periode dan apakah "Semua" didukung route-nya.
func (q *KueriBaca) kebutuhanPeriode() (string, bool) {
	if q.Plan == nil {
		s := sifatAksiBaca[q.Aksi]
		return s.periode, s.semua
	}
	if q.Plan.Mode == "kondisi_ringkas" {
		return "rentang", false
	}
	butuh, semua := false, true
	for _, s := range q.Plan.Sumber {
		if boleh, ada := sumberBerperiode[s]; ada {
			butuh = true
			semua = semua && boleh
		}
	}
	if !butuh {
		return "", false
	}
	return "rentang", semua
}

func langkahPeriode(q *KueriBaca) *TanyaBaca {
	jenis, bolehSemua := q.kebutuhanPeriode()
	if jenis == "" {
		return nil
	}
	if q.Aksi == "baca_kas" && saldoSaja(q.Ucapan) && !q.PeriodeBeres {
		q.PeriodeBeres, q.Semua = true, true
	}
	if q.Aksi == "baca_sisa_kemarin" && !q.PeriodeBeres && strings.Contains(strings.ToLower(q.Ucapan), "kemarin") {
		q.PeriodeBeres, q.Awal, q.Akhir = true, TodayWIB(), TodayWIB() // "sisa kemarin" = sisa yang dipakai hari ini
	}
	if !q.PeriodeBeres && bolehSemua && q.belumLunas() {
		q.PeriodeBeres, q.Semua = true, true
	}
	if q.PeriodeBeres && !(q.Semua && !bolehSemua) && !(jenis == "tanggal" && q.Awal != q.Akhir) {
		return nil
	}
	opsi := func(l, n string) OpsiBaca { return OpsiBaca{Label: l, Nilai: n} }
	if jenis == "tanggal" {
		pesan := "Untuk tanggal berapa?"
		if q.PeriodeBeres {
			pesan = "Data ini hanya bisa ditampilkan per satu tanggal. Untuk tanggal berapa?"
		}
		return &TanyaBaca{Jenis: "tanggal", Pesan: pesan, Tampil: 3, Opsi: []OpsiBaca{
			opsi("Hari ini", "hari ini"), opsi("Kemarin", "kemarin"), opsi("Tanggal lain", "lain")}}
	}
	pesan := "Untuk periode kapan?"
	if q.PeriodeBeres {
		pesan = "Data ini tidak bisa ditampilkan untuk semua tanggal sekaligus. Untuk periode kapan?"
	}
	o := []OpsiBaca{opsi("Hari ini", "hari ini"), opsi("Minggu ini", "minggu ini"), opsi("Bulan ini", "bulan ini"), opsi("Bulan lalu", "bulan lalu")}
	if bolehSemua {
		o = append(o, opsi("Semua", "semua"))
	}
	o = append(o, opsi("Tanggal lain", "lain"))
	return &TanyaBaca{Jenis: "periode", Pesan: pesan, Opsi: o, Tampil: len(o)}
}

func (q *KueriBaca) tanggalAnalisis() string {
	if q.TanggalAset != "" {
		return q.TanggalAset
	}
	if q.Plan != nil && q.Akhir != "" {
		return q.Akhir
	}
	return TodayWIB()
}

func langkahPrive(q *KueriBaca) *TanyaBaca {
	if !q.PerluPrive || q.TanpaPrive {
		return nil
	}
	akhir := q.tanggalAnalisis()
	pesan := "Prive dihitung mulai tanggal berapa?"
	if q.PriveMulai != "" {
		if q.PriveMulai <= akhir {
			return nil
		}
		pesan = fmt.Sprintf("Tanggal mulai %s melewati tanggal analisis %s. %s", tanggalPenuh(q.PriveMulai), tanggalPenuh(akhir), pesan)
		q.PriveMulai = ""
	} else {
		pesan += fmt.Sprintf(" (dihitung sampai %s)", tanggalPenuh(akhir))
	}
	var o []OpsiBaca
	if q.Tawaran != "" && q.Tawaran <= akhir {
		o = append(o, OpsiBaca{Label: tanggalPenuh(q.Tawaran), Nilai: q.Tawaran})
	}
	if awal := akhir[:8] + "01"; awal != q.Tawaran {
		o = append(o, OpsiBaca{Label: tanggalPenuh(awal), Nilai: awal})
	}
	o = append(o, OpsiBaca{Label: "Tanggal lain", Nilai: "lain"})
	if !q.PriveMurni {
		o = append(o, OpsiBaca{Label: "Tanpa prive", Nilai: "tanpa"})
	}
	return &TanyaBaca{Jenis: "prive", Pesan: pesan, Opsi: o, Tampil: len(o)}
}

var daftarSiklus = []struct {
	kode, label string
	pola        *regexp.Regexp
}{
	{"HARIAN", "Harian", regexp.MustCompile(`(?i)\bharian\b`)},
	{"SiklusDua", "Siklus dua hari", regexp.MustCompile(`(?i)\bsiklus\s*(?:dua|2)\b|\bdua\s+hari(?:an)?\b`)},
	{"SiklusKamisSenin", "Kamis - Senin", regexp.MustCompile(`(?i)\bkamis\s*(?:-|dan)?\s*senin\b`)},
	{"SiklusJumatSelasa", "Jumat - Selasa", regexp.MustCompile(`(?i)\bjum'?at\s*(?:-|dan)?\s*selasa\b`)},
	{"SiklusSabtuRabu", "Sabtu - Rabu", regexp.MustCompile(`(?i)\bsabtu\s*(?:-|dan)?\s*rabu\b`)},
}

func siklusDariTeks(t string) string {
	for _, s := range daftarSiklus {
		if s.pola.MatchString(t) {
			return s.kode
		}
	}
	return ""
}

func labelSiklus(kode string) string {
	for _, s := range daftarSiklus {
		if s.kode == kode {
			return s.label
		}
	}
	return kode
}

func langkahSiklus(q *KueriBaca) *TanyaBaca {
	if q.Aksi != "baca_catatan_besar" {
		return nil
	}
	if b, _ := q.Params["siklus_pasti"].(bool); b {
		return nil
	}
	if s := siklusDariTeks(q.Ucapan); s != "" {
		q.Params["siklus"], q.Params["siklus_pasti"] = s, true
		return nil
	}
	t := &TanyaBaca{Jenis: "siklus", Pesan: "Catatan besar untuk siklus toko yang mana?"}
	for _, s := range daftarSiklus {
		t.Opsi = append(t.Opsi, OpsiBaca{Label: s.label, Nilai: s.kode})
	}
	t.Tampil = len(t.Opsi)
	return t
}

// langkahNota memastikan detail nota/pesanan menunjuk tepat satu nota.
func langkahNota(ctx context.Context, uc UserContext, q *KueriBaca) (*TanyaBaca, *AsistenResponse) {
	var path, kunci string
	switch q.Aksi {
	case "baca_detail_nota":
		path, kunci = "/api/notas", "nota_id"
	case "baca_pesanan_detail":
		path, kunci = "/api/pesanan/riwayat", "pesanan_id"
	default:
		return nil, nil
	}
	if id, ok := getParamInt(q.Params, kunci, "id"); ok && id > 0 {
		return nil, nil
	}
	noNota := getParamString(q.Params, "no_nota")
	if noNota == "" && len(q.Slot) == 0 {
		return nil, &AsistenResponse{Status: "tanya_balik", Pesan: "Nota yang mana? Sebutkan nomor nota, atau nama tokonya beserta tanggal."}
	}
	resp, err := callReadOnlyGET(ctx, path, uc.Token)
	if err != nil {
		return nil, &AsistenResponse{Status: "gagal", Pesan: "Gagal mencari nota tersebut."}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}
	}
	var list []struct {
		ID               uint    `json:"ID"`
		NoNota           string  `json:"NoNota"`
		TokoID           *uint   `json:"TokoID"`
		NamaPemesan      string  `json:"NamaPemesan"`
		NamaTokoSnapshot string  `json:"NamaTokoSnapshot"`
		TanggalKirim     string  `json:"TanggalKirim"`
		TotalBayar       float64 `json:"TotalBayar"`
	}
	_ = json.Unmarshal(resp.Body, &list)
	t := &TanyaBaca{Jenis: "nota"}
	for _, n := range list {
		if noNota != "" {
			if !strings.EqualFold(strings.TrimSpace(n.NoNota), noNota) {
				continue
			}
		} else {
			cocok := false
			for _, k := range q.Slot[0].Pilihan {
				if (k.ID > 0 && n.TokoID != nil && *n.TokoID == k.ID) || strings.EqualFold(k.Nama, strings.TrimSpace(n.NamaPemesan)) {
					cocok = true
				}
			}
			tgl := normalizeDateOnly(n.TanggalKirim)
			if !cocok || (q.PeriodeBeres && !q.Semua && (tgl < q.Awal || tgl > q.Akhir)) {
				continue
			}
		}
		siapa := n.NamaTokoSnapshot
		if n.NamaPemesan != "" {
			siapa = n.NamaPemesan
		}
		t.Opsi = append(t.Opsi, OpsiBaca{Label: fmt.Sprintf("%s | %s | %s | %s", FormatTanggalIndo(n.TanggalKirim), siapa, n.NoNota, FormatRupiah(n.TotalBayar)), Nilai: fmt.Sprintf("%d", n.ID)})
	}
	switch len(t.Opsi) {
	case 0:
		pesan := "Nota yang dimaksud tidak ditemukan"
		if q.PeriodeBeres && !q.Semua {
			pesan += " untuk " + FormatPeriodeIndo(q.Awal, q.Akhir)
		}
		return nil, &AsistenResponse{Status: "dibaca", Pesan: pesan + ". Sebutkan nomor nota, atau nama toko beserta tanggalnya."}
	case 1:
		q.Params[kunci] = t.Opsi[0].Nilai
		return nil, nil
	}
	t.Tampil = tampilNama(len(t.Opsi))
	t.Pesan = fmt.Sprintf("Ada %d nota yang cocok. Yang mana?", len(t.Opsi))
	if sisa := len(t.Opsi) - t.Tampil; sisa > 0 {
		t.Pesan += fmt.Sprintf("\nMasih ada %d nota lain; ketik tanggal atau nomor notanya bila tidak ada di tombol.", sisa)
	}
	return t, nil
}

// ============================================================================
// MENJALANKAN KUERI
// ============================================================================

func izinKueri(uc UserContext, q *KueriBaca) string {
	if q.Plan != nil {
		if q.Plan.Mode == "kondisi_ringkas" {
			return ""
		}
		var tolak []string
		for _, s := range q.Plan.Sumber {
			if src, ok := GetCatalogSource(s); ok && !UserHasSourceAccess(src, uc.Role, uc.Permissions) {
				tolak = append(tolak, src.Label)
			}
		}
		if len(tolak) > 0 {
			return fmt.Sprintf("Maaf, akun Anda tidak memiliki izin untuk melihat data %s.", strings.Join(tolak, ", "))
		}
		return ""
	}
	def, ok := GetAction(q.Aksi)
	if !ok || def.HandlerBaca == nil || !UserHasAccess(def, uc.Role, uc.Permissions) {
		return "Maaf, akun Anda tidak memiliki izin untuk menjalankan aksi ini."
	}
	return ""
}

// jalankanKueri memeriksa kelengkapan, bertanya satu hal bila kurang, lalu menampilkan data.
func jalankanKueri(ctx context.Context, uc UserContext, q *KueriBaca, ref ReferenceData, logInput, transkrip string, now time.Time) AsistenResponse {
	selesai := func(r AsistenResponse, code int) AsistenResponse {
		r.Transkrip = transkrip
		if r.Aksi == "" {
			r.Aksi = q.Aksi
		}
		CatatLogAsisten(uc.AdminID, uc.Kanal, logInput, q.Aksi, r.Status, code, truncateStr(r.Pesan, 300))
		return r
	}
	if tolak := izinKueri(uc, q); tolak != "" {
		return selesai(AsistenResponse{Status: "ditolak", Pesan: tolak}, 403)
	}
	// Tolak rencana yang salah katalog lebih dulu, supaya pengguna tidak ditanya sia-sia.
	if q.Plan != nil {
		uji := cloneTanyaPlan(q.Plan)
		uji.Start, uji.End = TodayWIB(), TodayWIB()
		if v := ValidateAndPrepareTanyaPlan(&uji, uc, ref, q.Ucapan, NowWIB()); v.DeniedPermission {
			return selesai(AsistenResponse{Status: "ditolak", Pesan: v.ErrorMsg}, 403)
		} else if v.DeniedCatalog {
			return selesai(AsistenResponse{Status: "ditolak", Pesan: v.ErrorMsg}, 400)
		}
		q.Plan.Sumber = uji.Sumber
		if len(q.Plan.Sumber) == 1 && q.Plan.Sumber[0] == "rangkuman" && len(q.Plan.Hitungan) == 0 && len(q.Slot) == 1 {
			switch q.Slot[0].Jenis {
			case "toko":
				q.Plan.Sumber = []string{"rangkuman_toko"}
			case "barang":
				q.Plan.Sumber = []string{"rangkuman_barang"}
			}
		}
		for _, s := range q.Slot {
			ada := false
			for _, n := range q.Plan.Sumber {
				if src, ok := GetCatalogSource(n); ok && src.HasField(s.Field) {
					ada = true
				}
			}
			if !ada && !(q.Plan.Mode == "stok_batch" && s.Jenis == "resep") {
				return selesai(AsistenResponse{Status: "ditolak", Pesan: fmt.Sprintf("Field saringan '%s' tidak ada di katalog sumber yang dipilih.", s.Field)}, 400)
			}
		}
	}

	tanya, akhir := langkahNama(ctx, uc, q, ref)
	if tanya == nil && akhir == nil {
		tanya = langkahPeriode(q)
	}
	if tanya == nil && akhir == nil {
		tanya = langkahPrive(q)
	}
	if tanya == nil && akhir == nil {
		tanya = langkahSiklus(q)
	}
	if tanya == nil && akhir == nil {
		tanya, akhir = langkahNota(ctx, uc, q)
	}
	if akhir != nil {
		return selesai(*akhir, 200)
	}
	if tanya != nil {
		return selesai(simpanTanyaBaca(database.DB, uc, q, tanya, now), 200)
	}

	pecahan := pecahPerNama(q)
	if len(pecahan) > maksHasilPisah {
		pecahan = pecahan[:maksHasilPisah]
	}
	var bagian []string
	var resp AsistenResponse
	code := 200
	periode := ""
	for _, p := range pecahan {
		var r AsistenResponse
		r, code, periode = tampilkanSatu(ctx, uc, p, ref, len(pecahan) > 1)
		if r.Status != "dibaca" {
			return selesai(r, code)
		}
		teks := r.Pesan
		if len(pecahan) > 1 {
			teks = "— " + labelPilihan(p) + " —\n" + teks
		}
		bagian = append(bagian, teks)
		resp = r
	}
	resp.Pesan = strings.Join(bagian, "\n\n")

	entry := ReadHistoryEntry{Waktu: now, Pertanyaan: q.Ucapan, Aksi: q.Aksi, PeriodeLabel: periode, RingkasanJawab: resp.Pesan, Kueri: q.salin()}
	entry.Params, entry.Plan = isianAkhir(pecahan[0])
	AppendReadHistory(database.DB, uc, entry, now)
	return selesai(resp, code)
}

// pecahPerNama memisahkan kueri bila satu isian berisi beberapa nama ("dua-duanya").
func pecahPerNama(q *KueriBaca) []*KueriBaca {
	out := []*KueriBaca{q.salin()}
	for i := range q.Slot {
		if len(q.Slot[i].Pilihan) < 2 || q.Slot[i].Op == "!=" {
			continue
		}
		var baru []*KueriBaca
		for _, k := range out {
			for _, p := range q.Slot[i].Pilihan {
				c := k.salin()
				c.Slot[i].Pilihan = []KandidatNama{p}
				baru = append(baru, c)
			}
		}
		out = baru
	}
	return out
}

func labelPilihan(q *KueriBaca) string {
	var n []string
	for _, s := range q.Slot {
		var x []string
		for _, p := range s.Pilihan {
			x = append(x, p.Label())
		}
		if len(x) == 0 {
			continue
		}
		t := strings.Join(x, ", ")
		if s.Op == "!=" {
			t = "selain " + t
		}
		n = append(n, t)
	}
	return strings.Join(n, ", ")
}

// isianAkhir mengubah kueri lengkap menjadi params handler atau rencana mesin tanya_data.
func isianAkhir(q *KueriBaca) (map[string]interface{}, *TanyaDataPlan) {
	if q.Plan == nil {
		p := cloneParams(q.Params)
		if p == nil {
			p = map[string]interface{}{}
		}
		for _, s := range q.Slot {
			if len(s.Pilihan) > 0 {
				p[s.Field] = s.Pilihan[0].Nama
				if id := s.Pilihan[0].ID; id > 0 {
					if s.Jenis == "toko" || s.Jenis == "pemesan" {
						p["toko_id"] = int(id)
					} else {
						p[s.Jenis+"_id"] = int(id)
					}
					if s.Jenis == "toko" {
						p["toko"] = s.Pilihan[0].Label()
					}
				}
			}
		}
		def, _ := GetAction(q.Aksi)
		if !q.Semua && q.Awal != "" {
			switch {
			case q.Aksi == "baca_aset_live":
			case q.Aksi == "baca_aset_rincian":
				p["date"] = q.Akhir
			case q.Aksi == "export_catatan_besar":
				p["start_date"], p["end_date"], p["acc_start_date"], p["tanggal"] = q.Awal, q.Akhir, q.Awal, q.Awal
			case strings.Contains(def.ParamSchema, `"start_date"`):
				p["start_date"], p["end_date"] = q.Awal, q.Akhir
			case strings.Contains(def.ParamSchema, `"start"`):
				p["start"], p["end"] = q.Awal, q.Akhir
			case sifatAksiBaca[q.Aksi].periode == "tanggal":
				p["tanggal"] = q.Akhir
			}
		}
		if q.Aksi == "baca_aset_live" {
			p["date"] = q.tanggalAnalisis()
			if q.PriveMulai != "" {
				p["start_date"] = q.PriveMulai
			}
			if q.PriveMurni {
				p["fokus"] = "prive"
				if reLabaTumbuh.MatchString(q.Ucapan) {
					p["fokus"] = "laba"
				}
			}
		}
		if q.Aksi == "baca_kas" && saldoSaja(q.Ucapan) {
			p["saldo_saja"] = true
		}
		return p, nil
	}

	plan := cloneTanyaPlan(q.Plan)
	plan.PriveMulai = q.PriveMulai
	if !q.Semua && q.Awal != "" {
		if jenis, _ := q.kebutuhanPeriode(); jenis != "" {
			plan.Start, plan.End = q.Awal, q.Akhir
		}
		plan.Date = q.Akhir
	}
	if containsStr(plan.Sumber, "aset") && q.TanggalAset != "" {
		plan.Date = q.TanggalAset
	}
	for _, s := range q.Slot {
		if len(s.Pilihan) == 0 {
			continue
		}
		for _, sumber := range plan.Sumber {
			field, nilai := fieldSaringan(sumber, s, s.Pilihan[0])
			if field == "" {
				continue
			}
			f := TanyaFilter{Sumber: sumber, Field: field, Op: s.Op, Nilai: nilai}
			if s.Op != "!=" {
				f.Op = "="
				plan.Saringan = append(plan.Saringan, f)
				continue
			}
			for _, k := range s.Pilihan {
				_, f.Nilai = fieldSaringan(sumber, s, k)
				plan.Saringan = append(plan.Saringan, f)
			}
		}
	}
	return nil, &plan
}

// fieldSaringan memakai ID bila sumbernya punya, supaya toko yang berganti nama tetap lengkap.
func fieldSaringan(sumber string, s SlotNama, k KandidatNama) (string, interface{}) {
	src, ok := GetCatalogSource(sumber)
	if !ok {
		return "", nil
	}
	idField := map[string]string{"toko": "toko_id", "barang": "barang_id", "bahan": "bahan_id"}[s.Jenis]
	if k.ID > 0 && idField != "" && s.Field == "nama_"+s.Jenis {
		if sumber == s.Jenis {
			return "id", float64(k.ID)
		}
		if src.HasField(idField) && sumber != "pesanan_detail" {
			return idField, float64(k.ID)
		}
	}
	if src.HasField(s.Field) {
		return s.Field, k.Nama
	}
	return "", nil
}

func tampilkanSatu(ctx context.Context, uc UserContext, q *KueriBaca, ref ReferenceData, terpisah bool) (AsistenResponse, int, string) {
	params, plan := isianAkhir(q)
	if plan == nil {
		def, _ := GetAction(q.Aksi)
		r, code := def.HandlerBaca(ctx, uc, params, ref)
		if r.Status == "dibaca" {
			r.Pesan = pastikanLabelWaktu(q, r.Pesan)
		}
		label := ""
		if q.Semua {
			label = "semua tanggal"
		} else if q.PeriodeBeres && q.Awal != "" {
			label = FormatPeriodeIndo(q.Awal, q.Akhir)
		}
		return r, code, label
	}
	v := ValidateAndPrepareTanyaPlan(plan, uc, ref, q.Ucapan, NowWIB())
	if v.DeniedPermission {
		return AsistenResponse{Status: "ditolak", Pesan: v.ErrorMsg}, 403, ""
	}
	if v.DeniedCatalog || v.PerluPeriode {
		return AsistenResponse{Status: "ditolak", Pesan: v.ErrorMsg}, 400, ""
	}
	nama := labelPilihan(q)
	if nama != "" {
		// Judul dari Gemini bisa memuat nama toko tebakannya; judul resmi memakai nama yang sudah pasti.
		for _, t := range ref.Tokos {
			if strings.Contains(strings.ToLower(plan.Topik), strings.ToLower(t.NamaToko)) {
				plan.Topik = ""
				break
			}
		}
	}
	res, code := ExecuteTanyaData(ctx, uc, plan, v, ref)
	if code == 403 {
		return AsistenResponse{Status: "ditolak", Pesan: "Maaf, akun Anda tidak memiliki izin untuk mengakses data tersebut."}, 403, ""
	}
	if nama != "" && !strings.Contains(strings.ToLower(res.Judul), strings.ToLower(nama)) {
		res.Judul += " - " + nama
	}
	for _, s := range q.Slot {
		for _, p := range s.Pilihan {
			res.AddAllowedEntity(p.Nama)
			res.AddAllowedEntity(p.NamaKini)
		}
	}
	var pesan string
	if q.DariJawaban || terpisah || containsStr(plan.Sumber, "aset") {
		pesan = FormatTanyaTemplate(res)
	} else {
		pesan, _, _ = RenderTanyaAnswer(ctx, q.Ucapan, res, ref)
	}
	return AsistenResponse{Status: "dibaca", Aksi: "tanya_data", Pesan: pastikanPeriodeTertulis(q, res, pesan)}, code, res.PeriodeLabel
}

// pastikanPeriodeTertulis menjaga narasi Gemini tetap menyebut periode (dan nama) hasil hitungan.
func pastikanPeriodeTertulis(q *KueriBaca, res *TanyaResult, pesan string) string {
	if strings.Contains(pesan, res.PeriodeLabel) {
		return pesan
	}
	if q.Semua {
		if strings.Contains(strings.ToLower(pesan), "semua tanggal") {
			return pesan
		}
		return pesan + "\n(Semua tanggal)"
	}
	if h := uraikanPeriode(pesan, NowWIB()); h.OK && h.Awal == res.PeriodeStart && h.Akhir == res.PeriodeEnd {
		return pesan
	}
	return pesan + "\n(Periode: " + res.PeriodeLabel + ")"
}

// pastikanLabelWaktu menulis "semua tanggal" atau "per <tanggal>" pada data tanpa periode.
func pastikanLabelWaktu(q *KueriBaca, pesan string) string {
	l := strings.ToLower(pesan)
	if q.Semua && !strings.Contains(l, "semua tanggal") && !strings.Contains(l, "(per ") {
		return pesan + "\n(Semua tanggal)"
	}
	if jenis, _ := q.kebutuhanPeriode(); jenis != "" || q.Aksi == "baca_aset_live" || q.Aksi == "baca_detail_nota" || q.Aksi == "baca_pesanan_detail" {
		return pesan
	}
	if q.Aksi == "baca_aset_riwayat" {
		if q.Awal == "" && !strings.Contains(l, "semua tanggal") {
			return pesan + "\n(Semua tanggal)"
		}
		return pesan
	}
	if strings.Contains(l, "(per ") {
		return pesan
	}
	if q.Aksi == "baca_kunjungan_toko" {
		return pesan + fmt.Sprintf("\n(Nota 1 bulan terakhir, per %s)", FormatTanggalIndo(TodayWIB()))
	}
	return pesan + fmt.Sprintf("\n(Data per %s)", FormatTanggalIndo(TodayWIB()))
}

var (
	reTanyaAwal = regexp.MustCompile(`(?i)^(?:tolong\s+|coba\s+|lihat\s+|cek\s+|tampilkan\s+)*(?:berapa|aset|analisis|ekuitas|prive|saldo|laba|omzet|omset|rangkuman|piutang|persediaan|penjualan|barang\s+(?:paling|terlaris|apa)|roti\s+(?:paling|terlaris)|toko\s+(?:paling|mana|apa)|stok)\b`)
	reTanyaNota = regexp.MustCompile(`(?i)^(?:tolong\s+|coba\s+|lihat\s+|cek\s+|tampilkan\s+|daftar\s+)*(?:nota|pesanan|pembelian|produksi|jurnal|kas|mutasi)\b.*\b(?:(?:minggu|bulan|tahun)\s+(?:ini|lalu|kemarin)|terakhir|belum\s+lunas)\s*[?.!]*$`)
	reBukanBaca = regexp.MustCompile(`(?i)\b(?:catat|catet|buat|bikin|ubah|ganti|hapus|batal\w*|retur|bayar|beli|opname|tambah\w*|nomor|jadi|ribu|rb|juta|jt|pcs|sak|kg|batch\s+\d|mulai\s+input|selesai)\b`)
	reAdaAngka  = regexp.MustCompile(`\d`)
)

// jelasTanyaBaca mengenali pertanyaan baca yang tidak mungkin jawaban draf/sesi. Sengaja sempit:
// kalimat dengan angka (di luar tanggal) atau kata kerja mencatat selalu mengikuti jalur lama.
func jelasTanyaBaca(teks string) bool {
	t := strings.TrimSpace(teks)
	if strings.ContainsAny(t, "\n:;") || reBukanBaca.MatchString(t) || !(reTanyaAwal.MatchString(t) || reTanyaNota.MatchString(t)) {
		return false
	}
	_, sisa := cariItemWaktu(t, NowWIB(), NowWIB())
	return !reAdaAngka.MatchString(sisa)
}
