package asisten

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"backend/internal/database"
	"backend/models"

	"gorm.io/gorm"
)

// Pertanyaan baca yang menunggu jawaban. Disimpan terpisah (status "tanya_baca") sehingga
// tidak pernah menyentuh sesi harian, draf, atau pratinjau.

const (
	StatusTanyaBaca  = "tanya_baca"
	TanyaBacaTTL     = 15 * time.Minute
	awalanTombolBaca = "tq:"
	pesanTombolBasi  = "Pilihan ini sudah tidak berlaku. Silakan ajukan pertanyaannya lagi."
)

type TanyaBacaPayload struct {
	Kueri *KueriBaca `json:"kueri"`
	Tanya *TanyaBaca `json:"tanya"`
}

func batalkanTanyaBaca(db *gorm.DB, uc UserContext) bool {
	if db == nil {
		return false
	}
	r := db.Model(&models.AsistenPending{}).
		Where("admin_id = ? AND kanal = ? AND status = ? AND dipakai = ?", uc.AdminID, uc.Kanal, StatusTanyaBaca, false).
		Update("dipakai", true)
	return r.Error == nil && r.RowsAffected > 0
}

// simpanTanyaBaca menyimpan pertanyaan lengkap dan mengembalikan pesan beserta tombolnya.
func simpanTanyaBaca(db *gorm.DB, uc UserContext, q *KueriBaca, t *TanyaBaca, now time.Time) AsistenResponse {
	gagal := AsistenResponse{Status: "gagal", Aksi: q.Aksi, Pesan: "Gagal menyiapkan pertanyaan. Silakan coba lagi."}
	if db == nil {
		return gagal
	}
	b, err := json.Marshal(TanyaBacaPayload{Kueri: q, Tanya: t})
	if err != nil {
		return gagal
	}
	batalkanTanyaBaca(db, uc)
	id := strings.ReplaceAll(generateUUID(), "-", "")[:12]
	if err := db.Create(&models.AsistenPending{
		ID: "tq-" + id, AdminID: uc.AdminID, Kanal: uc.Kanal, Status: StatusTanyaBaca, Aksi: q.Aksi,
		Payload: string(b), Kedaluwarsa: now.Add(TanyaBacaTTL), Dibuat: now,
	}).Error; err != nil {
		return gagal
	}
	r := AsistenResponse{Status: "tanya_balik", Aksi: q.Aksi, Pesan: t.Pesan}
	for i := 0; i < t.Tampil && i < len(t.Opsi); i++ {
		r.Tombol = append(r.Tombol, TombolPilihan{Label: t.Opsi[i].Label, Nilai: fmt.Sprintf("%s%s:%d", awalanTombolBaca, id, i+1)})
	}
	return r
}

// ambilTanyaBaca mengambil pertanyaan aktif milik akun & kanal ini (id kosong = yang terbaru).
func ambilTanyaBaca(db *gorm.DB, uc UserContext, id string, now time.Time) (*models.AsistenPending, *TanyaBacaPayload) {
	if db == nil {
		return nil, nil
	}
	qry := db.Where("admin_id = ? AND kanal = ? AND status = ? AND dipakai = ? AND kedaluwarsa > ?", uc.AdminID, uc.Kanal, StatusTanyaBaca, false, now)
	if id != "" {
		qry = qry.Where("id = ?", "tq-"+id)
	}
	var recs []models.AsistenPending
	if err := qry.Order("dibuat desc").Limit(1).Find(&recs).Error; err != nil || len(recs) == 0 {
		return nil, nil
	}
	var p TanyaBacaPayload
	if json.Unmarshal([]byte(recs[0].Payload), &p) != nil || p.Kueri == nil || p.Tanya == nil {
		return nil, nil
	}
	return &recs[0], &p
}

// pakaiTanyaBaca menandai pertanyaan terjawab; false bila sudah dipakai permintaan lain.
func pakaiTanyaBaca(db *gorm.DB, rec *models.AsistenPending) bool {
	r := db.Model(&models.AsistenPending{}).Where("id = ? AND admin_id = ? AND dipakai = ?", rec.ID, rec.AdminID, false).Update("dipakai", true)
	return r.Error == nil && r.RowsAffected == 1
}

// TanganiJawabanBaca menangani tombol, teks, dan transkrip suara dengan jalur yang sama.
// handled=false berarti pesan ini hal baru; pertanyaan yang menunggu sudah dibatalkan.
func TanganiJawabanBaca(ctx context.Context, uc UserContext, teks, transkrip string, now time.Time) (AsistenResponse, bool) {
	teks = strings.TrimSpace(teks)
	basi := func() AsistenResponse {
		CatatLogAsisten(uc.AdminID, uc.Kanal, teks, "tanya_baca", "ditolak", 410, pesanTombolBasi)
		return AsistenResponse{Status: "ditolak", Pesan: pesanTombolBasi, Transkrip: transkrip}
	}
	// Tombol versi lama hanya membawa ID sehingga syarat pertanyaannya hilang: jangan tampilkan data.
	if strings.HasPrefix(teks, "baca:") {
		return basi(), true
	}

	var rec *models.AsistenPending
	var p *TanyaBacaPayload
	pilih := -1
	if strings.HasPrefix(teks, awalanTombolBaca) {
		bag := strings.Split(strings.TrimPrefix(teks, awalanTombolBaca), ":")
		if len(bag) != 2 {
			return basi(), true
		}
		n, err := strconv.Atoi(bag[1])
		if err != nil || bag[0] == "" {
			return basi(), true
		}
		rec, p = ambilTanyaBaca(database.DB, uc, bag[0], now)
		if p == nil || n < 1 || n > len(p.Tanya.Opsi) {
			return basi(), true
		}
		pilih = n - 1
	} else {
		rec, p = ambilTanyaBaca(database.DB, uc, "", now)
		if p == nil {
			return AsistenResponse{}, false
		}
		if IsCancelPhrase(teks) {
			batalkanTanyaBaca(database.DB, uc)
			msg := "Pertanyaan dibatalkan. Catatan yang sedang disiapkan tidak berubah."
			CatatLogAsisten(uc.AdminID, uc.Kanal, teks, p.Kueri.Aksi, "dibatalkan", 0, msg)
			return AsistenResponse{Status: "dibatalkan", Aksi: p.Kueri.Aksi, Pesan: msg, Transkrip: transkrip}, true
		}
	}

	q, t := p.Kueri, p.Tanya
	hasil := hasilJawab{}
	if pilih >= 0 {
		hasil = terapkanOpsi(q, t, t.Opsi[pilih])
	} else {
		hasil = terapkanTeks(q, t, teks)
	}
	if !hasil.dikenali {
		batalkanTanyaBaca(database.DB, uc)
		return AsistenResponse{}, false
	}
	// Izin dicek ulang pada setiap jawaban.
	if tolak := izinKueri(uc, q); tolak != "" {
		batalkanTanyaBaca(database.DB, uc)
		CatatLogAsisten(uc.AdminID, uc.Kanal, teks, q.Aksi, "ditolak", 403, tolak)
		return AsistenResponse{Status: "ditolak", Aksi: q.Aksi, Pesan: tolak, Transkrip: transkrip}, true
	}
	if !pakaiTanyaBaca(database.DB, rec) {
		return basi(), true
	}
	if hasil.tanyaLagi != "" {
		ulang := *t
		ulang.Pesan = hasil.tanyaLagi
		if hasil.tanpaTombol {
			ulang.Tampil = 0
		}
		r := simpanTanyaBaca(database.DB, uc, q, &ulang, now)
		r.Transkrip = transkrip
		CatatLogAsisten(uc.AdminID, uc.Kanal, teks, q.Aksi, "tanya_balik", 0, truncateStr(r.Pesan, 300))
		return r, true
	}
	q.DariJawaban = true
	return jalankanKueri(ctx, uc, q, FetchReferenceData(ctx, uc), teks, transkrip, now), true
}

type hasilJawab struct {
	dikenali    bool
	tanyaLagi   string
	tanpaTombol bool
}

func terapkanOpsi(q *KueriBaca, t *TanyaBaca, o OpsiBaca) hasilJawab {
	ok := hasilJawab{dikenali: true}
	if o.Nilai == "lain" {
		contoh := "misalnya 15 Desember, 1-15 Desember, atau November"
		if t.Jenis != "periode" {
			contoh = "misalnya 27 November"
		}
		return hasilJawab{dikenali: true, tanyaLagi: "Silakan ketik atau ucapkan tanggalnya, " + contoh + ".", tanpaTombol: true}
	}
	switch t.Jenis {
	case "nama":
		if t.Slot < 0 || t.Slot >= len(q.Slot) {
			return hasilJawab{}
		}
		if o.Nilai == "tanpa_saringan" {
			q.Slot = append(q.Slot[:t.Slot], q.Slot[t.Slot+1:]...)
			return ok
		}
		if o.Nama == nil {
			return hasilJawab{}
		}
		q.Slot[t.Slot].Pilihan, q.Slot[t.Slot].Beres = []KandidatNama{*o.Nama}, true
	case "periode", "tanggal":
		if o.Nilai == "semua" {
			q.PeriodeBeres, q.Semua, q.Awal, q.Akhir = true, true, "", ""
			return ok
		}
		h := uraikanPeriode(o.Nilai, NowWIB())
		q.PeriodeBeres, q.Semua, q.Awal, q.Akhir = h.OK, false, h.Awal, h.Akhir
	case "prive":
		if o.Nilai == "tanpa" {
			q.TanpaPrive, q.PriveMulai = true, ""
			return ok
		}
		q.PriveMulai, q.TanpaPrive = o.Nilai, false
	case "siklus":
		q.Params["siklus"], q.Params["siklus_pasti"] = o.Nilai, true
	case "nota":
		kunci := "nota_id"
		if q.Aksi == "baca_pesanan_detail" {
			kunci = "pesanan_id"
		}
		q.Params[kunci] = o.Nilai
	default:
		return hasilJawab{}
	}
	return ok
}

// kataPengisi boleh muncul di jawaban tanpa mengubah maknanya.
var kataPengisi = himpunan(`yang yg saja aja itu ini ya iya dong deh toko barang bahan resep nota pilih maksudnya maksud saya nomor no untuk periode
	tanggal tgl mulai dari sejak sampai prive dihitung hitung oke ok pakai pake di ke dan nya kak min tolong coba lihat yaitu pada bulan`)

var (
	reUrutan    = regexp.MustCompile(`(?i)^(?:yang\s+|pilih\s+|nomor\s+|no\.?\s*)*(pertama|kedua|ketiga|keempat|kelima|\d{1,2})(?:\s+(?:saja|aja|ya))?$`)
	reTanpaAja  = regexp.MustCompile(`(?i)^(?:tanpa(?:\s+prive)?|tidak\s+usah|ga\s+usah|gak\s+usah|nggak\s+usah)(?:\s+(?:prive|saja|aja|ya))*$`)
	reSemuaAja  = regexp.MustCompile(`(?i)^(?:semua(?:nya)?|dua[- ]?duanya|keduanya|ketiganya|semua\s+(?:toko|tanggal|periode|waktu|barang|bahan))(?:\s+(?:saja|aja|ya))*$`)
	reAngkaHari = regexp.MustCompile(`(?i)^(?:mulai\s+|dari\s+|sejak\s+)?(?:tanggal\s+|tgl\s+)?(\d{1,2})(?:\s+(?:saja|aja|ya))?$`)
)

func sisaKata(teks string) []string {
	var out []string
	for _, u := range tokenNama(teks) {
		if !kataPengisi[u] {
			out = append(out, u)
		}
	}
	return out
}

func nomorUrut(teks string) int {
	m := reUrutan.FindStringSubmatch(teks)
	if m == nil {
		return 0
	}
	if n, ok := map[string]int{"pertama": 1, "kedua": 2, "ketiga": 3, "keempat": 4, "kelima": 5}[strings.ToLower(m[1])]; ok {
		return n
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// terapkanTeks menerima jawaban ketikan/ucapan hanya bila SELURUH isinya memang menjawab pertanyaan.
// Selain itu dianggap pesan baru, supaya catatan pengguna tidak tertelan.
func terapkanTeks(q *KueriBaca, t *TanyaBaca, teks string) hasilJawab {
	l := strings.ToLower(strings.TrimRight(strings.TrimSpace(teks), " .!?"))
	if l == "" {
		return hasilJawab{}
	}
	if strings.Contains(l, "tanggal lain") && len(strings.Fields(l)) <= 3 && (t.Jenis == "periode" || t.Jenis == "tanggal" || t.Jenis == "prive") {
		return terapkanOpsi(q, t, OpsiBaca{Nilai: "lain"})
	}
	for _, o := range t.Opsi {
		if l == strings.ToLower(o.Label) {
			return terapkanOpsi(q, t, o)
		}
	}
	now := NowWIB()
	switch t.Jenis {
	case "nama":
		if reSemuaAja.MatchString(l) {
			for _, o := range t.Opsi {
				if o.Nilai == "tanpa_saringan" {
					return terapkanOpsi(q, t, o)
				}
			}
			if t.Slot >= len(q.Slot) {
				return hasilJawab{}
			}
			var semua []KandidatNama
			for _, o := range t.Opsi {
				semua = append(semua, *o.Nama)
			}
			q.Slot[t.Slot].Pilihan, q.Slot[t.Slot].Beres = semua, true
			return hasilJawab{dikenali: true}
		}
		if n := nomorUrut(l); n > 0 {
			if n <= t.Tampil {
				return terapkanOpsi(q, t, t.Opsi[n-1])
			}
			return hasilJawab{dikenali: true, tanyaLagi: "Nomor itu tidak ada di pilihan. " + t.Pesan}
		}
		per := uraikanPeriode(l, now)
		kata := sisaKata(per.SisaTeks)
		if len(kata) == 0 {
			return hasilJawab{}
		}
		var cocok []OpsiBaca
		for _, o := range t.Opsi {
			if o.Nama == nil {
				continue
			}
			tn := tokenNama(o.Nama.Nama + " " + o.Nama.NamaKini)
			semua := true
			for _, u := range kata {
				kena := false
				for _, n := range tn {
					if nilaiToken(u, n) > 0 {
						kena = true
						break
					}
				}
				if !kena {
					semua = false
					break
				}
			}
			if semua {
				cocok = append(cocok, o)
			}
		}
		// Nama yang persis sama menang ("Tes Siklus" lawan "Tes Siklus Dua").
		for _, o := range cocok {
			if strings.Join(kata, " ") == strings.Join(sisaKata(o.Nama.Nama), " ") {
				cocok = []OpsiBaca{o}
				break
			}
		}
		if len(cocok) == 0 {
			return hasilJawab{}
		}
		if len(cocok) > 1 {
			return hasilJawab{dikenali: true, tanyaLagi: fmt.Sprintf("'%s' masih cocok dengan %d nama. %s", strings.Join(kata, " "), len(cocok), t.Pesan)}
		}
		if per.OK && !q.PeriodeBeres { // "yang swalayan, bulan ini"
			q.PeriodeBeres, q.Awal, q.Akhir = true, per.Awal, per.Akhir
		}
		return terapkanOpsi(q, t, cocok[0])

	case "periode", "tanggal":
		if reSemuaAja.MatchString(l) || reSemuaWaktu.MatchString(l) {
			for _, o := range t.Opsi {
				if o.Nilai == "semua" {
					return terapkanOpsi(q, t, o)
				}
			}
			return hasilJawab{dikenali: true, tanyaLagi: "Data ini tidak bisa ditampilkan untuk semua tanggal sekaligus. Untuk periode kapan?"}
		}
		h := uraikanPeriode(l, now)
		if !h.OK {
			if m := reAngkaHari.FindStringSubmatch(l); m != nil {
				n, _ := strconv.Atoi(m[1])
				if s, ok := hariKeDariAcuan(n, now); ok {
					h = hasilPeriode{OK: true, Awal: s, Akhir: s}
				}
			}
		}
		if !h.OK || len(sisaKata(h.SisaTeks)) > 0 {
			return hasilJawab{}
		}
		if t.Jenis == "tanggal" && h.Awal != h.Akhir {
			return hasilJawab{dikenali: true, tanyaLagi: "Data ini hanya bisa ditampilkan per satu tanggal. Untuk tanggal berapa?"}
		}
		q.PeriodeBeres, q.Semua, q.Awal, q.Akhir = true, false, h.Awal, h.Akhir
		return hasilJawab{dikenali: true}

	case "prive":
		if reTanpaAja.MatchString(l) {
			for _, o := range t.Opsi {
				if o.Nilai == "tanpa" {
					return terapkanOpsi(q, t, o)
				}
			}
			return hasilJawab{dikenali: true, tanyaLagi: "Yang ditanyakan memang prive, jadi tanggal mulainya diperlukan. " + t.Pesan}
		}
		acuan := tanggalKe(q.tanggalAnalisis())
		if m := reAngkaHari.FindStringSubmatch(l); m != nil {
			n, _ := strconv.Atoi(m[1])
			if s, ok := hariKeDariAcuan(n, acuan); ok {
				q.PriveMulai = s
				return hasilJawab{dikenali: true}
			}
		}
		items, sisa := cariItemWaktu(l, now, acuan)
		if len(items) == 0 || len(sisaKata(sisa)) > 0 {
			return hasilJawab{}
		}
		if len(items) == 2 && items[0].Hari && reSambung.MatchString(sisa[items[0].Ujung:items[1].Pos]) {
			q.TanggalAset, q.PriveMulai = items[1].Akhir, items[0].Awal
			return hasilJawab{dikenali: true}
		}
		if len(items) != 1 || !items[0].Hari {
			return hasilJawab{dikenali: true, tanyaLagi: "Sebutkan satu tanggal mulai, misalnya 27 November. " + t.Pesan}
		}
		q.PriveMulai = items[0].Awal
		return hasilJawab{dikenali: true}

	case "siklus":
		if s := siklusDariTeks(l); s != "" && len(tokenNama(l)) <= 5 {
			return terapkanOpsi(q, t, OpsiBaca{Nilai: s})
		}

	case "nota":
		if n := nomorUrut(l); n > 0 && n <= t.Tampil {
			return terapkanOpsi(q, t, t.Opsi[n-1])
		}
		h := uraikanPeriode(l, now)
		var cocok []OpsiBaca
		for _, o := range t.Opsi {
			bag := strings.Split(o.Label, " | ")
			if len(bag) < 3 {
				continue
			}
			if (len(l) >= 4 && len(strings.Fields(l)) <= 3 && diucapkan(l, bag[2])) ||
				(h.OK && h.Awal == h.Akhir && len(sisaKata(h.SisaTeks)) == 0 && bag[0] == FormatTanggalIndo(h.Awal)) {
				cocok = append(cocok, o)
			}
		}
		if len(cocok) == 1 {
			return terapkanOpsi(q, t, cocok[0])
		}
		if len(cocok) > 1 {
			return hasilJawab{dikenali: true, tanyaLagi: fmt.Sprintf("Masih ada %d nota yang cocok. %s", len(cocok), t.Pesan)}
		}
	}
	return hasilJawab{}
}
