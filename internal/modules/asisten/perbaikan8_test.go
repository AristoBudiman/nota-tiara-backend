package asisten

import (
	"backend/internal/database"
	"backend/models"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// =============================================================================
// PERBAIKAN 8: ASISTEN TIDAK MENEBAK SAAT MEMBACA DATA
// =============================================================================

// TestMain mengarahkan panggilan route ke server uji di PORT (bukan selalu 3000), supaya uji bisa
// berjalan di database salinan.
func TestMain(m *testing.M) {
	currentConfig.Port = os.Getenv("PORT")
	os.Exit(m.Run())
}

type server8 struct {
	mu   sync.Mutex
	uris []string
	srv  *httptest.Server
}

func (s *server8) kosongkan() { s.mu.Lock(); s.uris = nil; s.mu.Unlock() }
func (s *server8) semua() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.uris, "\n")
}

type nota8 struct {
	ID               uint    `json:"ID"`
	NoNota           string  `json:"NoNota"`
	TokoID           uint    `json:"TokoID"`
	NamaTokoSnapshot string  `json:"NamaTokoSnapshot"`
	TanggalKirim     string  `json:"TanggalKirim"`
	TotalBayar       float64 `json:"TotalBayar"`
	Status           string  `json:"Status"`
	IsLunas          bool    `json:"is_lunas"`
}

var data8 = []nota8{
	{1, "NT/1", 1, "Adimas Supermarket", "2026-12-21", 101000, "KIRIM", false},
	{2, "NT/2", 2, "Adimas Swalayan", "2026-12-22", 202000, "KIRIM", false},
	{3, "NT/3", 1, "Adimas Supermarket", "2026-11-10", 303000, "SELESAI", false},
	{4, "NT/4", 1, "Adimas Supermarket", "2026-11-11", 404000, "SELESAI", true},
	{5, "NT/5", 2, "Adimas Swalayan", "2026-11-12", 505000, "SELESAI", false},
	{6, "NT/6", 1, "Adimas Supermarket", "2026-12-02", 606000, "SELESAI", true},
	{7, "NT/7", 3, "Warung Kenanga", "2026-12-05", 707000, "SELESAI", false},
	{8, "NT/8", 99, "Toko Melati Indah", "2026-12-06", 808000, "SELESAI", false},
	{9, "NT/9", 98, "Toko Melati Putih", "2026-12-07", 909000, "SELESAI", false},
	{10, "NT/10", 97, "Toko Seruni", "2026-12-08", 111000, "SELESAI", false},
	{11, "NT/11", 96, "Adimas Lama", "2026-12-09", 55000, "SELESAI", false},
}

func siapkan8(t *testing.T) (*server8, UserContext) {
	t.Helper()
	db := getTestDB(t)
	orig := database.DB
	database.DB = db
	s := &server8{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.uris = append(s.uris, r.Method+" "+r.URL.RequestURI())
		s.mu.Unlock()
		if r.Method != http.MethodGet {
			t.Errorf("mesin baca memanggil %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		q := r.URL.Query()
		tulis := func(v interface{}) { _ = json.NewEncoder(w).Encode(v) }
		switch r.URL.Path {
		case "/api/tokos":
			var l []map[string]interface{}
			for i, n := range []string{"Adimas Supermarket", "Adimas Swalayan", "Warung Mawar", "Berkah Jaya", "Berkah Makmur", "Berkah Sentosa", "Berkah Abadi", "Berkah Mulia", "Berkah Utama"} {
				l = append(l, map[string]interface{}{"ID": i + 1, "NamaToko": n})
			}
			tulis(l)
		case "/api/barangs":
			tulis([]map[string]interface{}{{"ID": 1, "NamaBarang": "Roti Keju"}, {"ID": 2, "NamaBarang": "Roti Coklat"}})
		case "/api/bahan":
			tulis([]map[string]interface{}{{"ID": 1, "nama_bahan": "Tepung Cakra", "stok": 5000, "satuan": "Gram", "harga_saat_ini": 11}, {"ID": 2, "nama_bahan": "Gula Pasir", "stok": 700, "satuan": "Gram", "harga_saat_ini": 15}})
		case "/api/notas":
			var l []nota8
			for _, n := range data8 {
				if a, b := q.Get("start_date"), q.Get("end_date"); a != "" && (n.TanggalKirim < a || n.TanggalKirim > b) {
					continue
				}
				l = append(l, n)
			}
			tulis(l)
		case "/api/aset/live":
			mulai := q.Get("start_date")
			if mulai == "" {
				mulai = "2026-12-01"
			}
			tulis(map[string]interface{}{"tanggal_analisis": q.Get("date"), "awal_prive": mulai, "prive_bulan_ini": 777777,
				"live":       map[string]float64{"total_kas": 1000000, "total_piutang": 2000000, "piutang_reguler": 1500000, "piutang_pesanan": 500000, "total_persediaan": 3000000, "total_hutang": 400000, "aset_bersih": 5600000},
				"bulan_lalu": map[string]interface{}{"bulan": "2026-11-30T00:00:00Z", "aset_bersih": 5000000}})
		case "/api/aset/riwayat":
			if q.Get("start_date") == "2026-11-01" {
				tulis([]map[string]interface{}{{"bulan": "2026-11-30T00:00:00Z", "total_kas": 1, "total_piutang": 2, "total_persediaan": 3, "total_hutang": 4, "aset_bersih": 5000000}})
				return
			}
			tulis([]int{})
		case "/api/kas":
			tulis(map[string]interface{}{"saldo_saat_ini": 1250000, "saldo_akhir_periode": 1250000, "riwayat": []map[string]interface{}{{"id": 1, "tanggal": "2026-12-20", "kategori": "BAHAN", "jenis": "KELUAR", "nominal": 9999}}})
		case "/api/rangkuman":
			tulis(map[string]interface{}{"kirim": 900000, "retur": 0, "diskon": 0, "pendapatan": 900000, "persentase": 0,
				"perToko":   []map[string]interface{}{{"id": 1, "nama": "Adimas Supermarket", "pendapatan": 600000}},
				"perBarang": []map[string]interface{}{{"id": 1, "nama": "Roti Keju", "qty_laku": 30}}})
		default:
			tulis([]int{})
		}
	}))
	lepas := useMockInternalServer(t, s.srv)
	SetNowWIBForTest(func() time.Time { return fixedWIB(2026, 12, 22) })
	SetDisableAutoNarratorForTest(true)
	rateLimiter.Reset()
	t.Cleanup(func() {
		SetIntentParserForTest(nil)
		SetDisableAutoNarratorForTest(false)
		SetNowWIBForTest(nil)
		lepas()
		s.srv.Close()
		database.DB = orig
	})
	return s, UserContext{AdminID: 801, Role: "Superadmin", Token: "tok", Kanal: "web"}
}

type p8 = map[string]interface{}

// gemini8 memasang Gemini tiruan sekali pakai dan mengembalikan penghitung panggilannya.
func gemini8(aksi string, params p8, transkrip string) *int {
	n := 0
	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
		n++
		return &GeminiIntentResult{Aksi: aksi, Params: cloneParams(params), Transkrip: transkrip}, nil
	}))
	return &n
}

func tombol8(t *testing.T, r AsistenResponse, label string) string {
	t.Helper()
	for _, b := range r.Tombol {
		if len(b.Nilai) > 64 || len("pilih:"+b.Nilai) > 64 {
			t.Fatalf("nilai tombol lebih dari 64 byte: %q", b.Nilai)
		}
		if b.Label == label {
			return b.Nilai
		}
	}
	t.Fatalf("tombol %q tidak ada: %+v", label, r)
	return ""
}

func labels8(r AsistenResponse) string {
	var l []string
	for _, b := range r.Tombol {
		l = append(l, b.Label)
	}
	return strings.Join(l, "|")
}

func cek8(t *testing.T, r AsistenResponse, status string, ada, tidak []string) {
	t.Helper()
	if r.Status != status {
		t.Fatalf("status mau %q, dapat %+v", status, r)
	}
	for _, x := range ada {
		if !strings.Contains(r.Pesan, x) {
			t.Fatalf("jawaban tidak memuat %q: %s", x, r.Pesan)
		}
	}
	for _, x := range tidak {
		if strings.Contains(strings.ToLower(r.Pesan), strings.ToLower(x)) {
			t.Fatalf("jawaban tidak boleh memuat %q: %s", x, r.Pesan)
		}
	}
}

var angkaPrive8 = []string{"prive (", "777.777", "laba", "pertumbuhan"}

// skenario8 berisi uji 1-13; dipakai ulang di tengah sesi, draf, dan pratinjau (uji 14).
func skenario8(t *testing.T, s *server8, uc UserContext) {
	ctx := context.Background()
	tanya := func(teks string) AsistenResponse { return HandleAsistenInput(ctx, uc, teks, nil, "") }
	suara := func() AsistenResponse { return HandleAsistenInput(ctx, uc, "", []byte("x"), "audio/ogg") }
	bersih := func() {
		ClearReadHistory(database.DB, uc.AdminID, uc.Kanal)
		batalkanTanyaBaca(database.DB, uc)
		s.kosongkan()
	}
	minggu := p8{"toko": "adimas", "start_date": "2026-12-21", "end_date": "2026-12-22"}
	// Sesi yang baru dibuka dan sedang menunggu tanggal tetap menanyakan tanggal untuk ucapan pendek seperti
	// "nota adimas" (bisa jadi catatan). Tidak ada yang berubah, jadi dua kasus itu dilewati di keadaan tersebut.
	_, sesi := GetActiveSesi(database.DB, uc.AdminID, uc.Kanal, time.Now())
	menunggu := sesi != nil && sesi.AwaitingTanggal
	jalan := func(nama string, f func(t *testing.T)) {
		if menunggu && strings.HasPrefix(nama, "06") {
			return
		}
		bersih()
		t.Run(nama, f)
	}

	jalan("01_tombol_toko_dan_minggu", func(t *testing.T) {
		n := gemini8("baca_notas", minggu, "")
		r := tanya("nota adimas minggu ini")
		cek8(t, r, "tanya_balik", nil, []string{"Rp"})
		if labels8(r) != "Adimas Supermarket|Adimas Swalayan" {
			t.Fatalf("tombol: %s", labels8(r))
		}
		r = tanya(tombol8(t, r, "Adimas Supermarket"))
		cek8(t, r, "dibaca", []string{"NT/1 ", "21 Des 2026 s/d 22 Des 2026", "Total: Rp 101.000"}, []string{"swalayan", "NT/6", "NT/3"})
		if *n != 1 {
			t.Fatalf("tombol tidak boleh memanggil Gemini lagi: %d", *n)
		}
	})
	jalan("02_gemini_menebak_supermarket", func(t *testing.T) {
		gemini8("baca_notas", p8{"toko": "Adimas Supermarket", "start_date": "2026-12-21", "end_date": "2026-12-22"}, "")
		cek8(t, tanya("nota adimas minggu ini"), "tanya_balik", []string{"adimas"}, []string{"Rp"})
	})
	jalan("02b_tanya_data_gemini_menebak", func(t *testing.T) {
		n := gemini8("tanya_data", p8{"mode": "daftar", "sumber": []string{"nota"}, "start": "2026-12-21", "end": "2026-12-22", "topik": "Nota Adimas Supermarket",
			"saringan": []p8{{"field": "nama_toko", "op": "=", "nilai": "Adimas Supermarket"}}}, "")
		r := tanya("nota adimas minggu ini")
		cek8(t, r, "tanya_balik", nil, []string{"Rp"})
		cek8(t, tanya(tombol8(t, r, "Adimas Swalayan")), "dibaca", []string{"Adimas Swalayan", "202.000"}, []string{"supermarket", "101.000", "505.000"})
		if *n != 1 {
			t.Fatalf("Gemini dipanggil lagi: %d", *n)
		}
	})
	jalan("03_teks_dan_suara", func(t *testing.T) {
		gemini8("baca_notas", minggu, "")
		tanya("nota adimas minggu ini")
		cek8(t, tanya("yang swalayan"), "dibaca", []string{"NT/2 ", "21 Des 2026 s/d 22 Des 2026"}, []string{"supermarket", "NT/5"})
		bersih()
		gemini8("baca_notas", minggu, "Nota Adimas minggu ini.")
		r := suara()
		cek8(t, r, "tanya_balik", nil, []string{"Rp"})
		gemini8("tanya_balik", p8{}, "Yang Swalayan.")
		r = suara()
		cek8(t, r, "dibaca", []string{"NT/2 ", "21 Des 2026 s/d 22 Des 2026"}, []string{"supermarket", "NT/5"})
		if r.Transkrip != "Yang Swalayan." {
			t.Fatalf("transkrip hilang: %+v", r)
		}
	})
	jalan("04_belum_lunas_bulan_lalu", func(t *testing.T) {
		gemini8("baca_notas", p8{"toko": "adimas"}, "") // Gemini lupa periode dan status lunas
		r := tanya("nota adimas belum lunas bulan lalu")
		cek8(t, tanya(tombol8(t, r, "Adimas Supermarket")), "dibaca", []string{"NT/3 ", "[belum lunas]", "November 2026", "Total: Rp 303.000"}, []string{"NT/4", "NT/1 ", "swalayan"})
	})
	jalan("05_nama_lengkap_langsung", func(t *testing.T) {
		gemini8("baca_notas", p8{"toko": "Adimas Swalayan", "start_date": "2026-12-01", "end_date": "2026-12-22"}, "")
		cek8(t, tanya("nota Adimas Swalayan minggu ini"), "dibaca", []string{"NT/2 ", "21 Des 2026 s/d 22 Des 2026"}, []string{"supermarket"})
	})
	jalan("06_toko_lalu_periode", func(t *testing.T) {
		gemini8("baca_notas", p8{"toko": "adimas", "start_date": "2026-12-01", "end_date": "2026-12-22"}, "")
		r := tanya("nota adimas")
		r = tanya(tombol8(t, r, "Adimas Swalayan"))
		cek8(t, r, "tanya_balik", []string{"periode"}, []string{"Rp"})
		if labels8(r) != "Hari ini|Minggu ini|Bulan ini|Bulan lalu|Semua|Tanggal lain" {
			t.Fatalf("tombol periode: %s", labels8(r))
		}
		cek8(t, tanya(tombol8(t, r, "Bulan lalu")), "dibaca", []string{"NT/5 ", "Adimas Swalayan", "November 2026"}, []string{"NT/2 ", "supermarket"})
	})
	jalan("06b_tanggal_lain", func(t *testing.T) {
		gemini8("baca_notas", p8{"toko": "Adimas Swalayan"}, "")
		r := tanya("nota Adimas Swalayan")
		r = tanya(tombol8(t, r, "Tanggal lain"))
		cek8(t, r, "tanya_balik", nil, []string{"Rp"})
		cek8(t, tanya("10-15 November"), "dibaca", []string{"NT/5 ", "10 Nov 2026 s/d 15 Nov 2026"}, []string{"NT/2 "})
	})
	jalan("07_kata_toko_diabaikan", func(t *testing.T) {
		gemini8("baca_notas", p8{"toko": "toko adimas"}, "")
		r := tanya("nota toko adimas minggu ini")
		cek8(t, r, "tanya_balik", nil, []string{"tidak ditemukan"})
		if len(r.Tombol) != 2 {
			t.Fatalf("harus ambigu: %+v", r)
		}
	})
	jalan("08_aset_tanya_prive", func(t *testing.T) {
		gemini8("baca_aset_live", p8{"date": "2026-12-22"}, "")
		r := tanya("aset hari ini")
		cek8(t, r, "tanya_balik", []string{"Prive dihitung mulai tanggal berapa?"}, []string{"Rp"})
		if labels8(r) != "1 Desember 2026|Tanggal lain|Tanpa prive" || strings.Contains(s.semua(), "/api/aset") {
			t.Fatalf("tombol %s, panggilan:\n%s", labels8(r), s.semua())
		}
		cek8(t, tanya("27 November"), "dibaca", []string{"Prive (27 November - 22 Desember 2026): Rp 777.777", "Rp 5.600.000"}, nil)
		if !strings.Contains(s.semua(), "/api/aset/live?date=2026-12-22&start_date=2026-11-27") {
			t.Fatalf("panggilan aset salah:\n%s", s.semua())
		}
	})
	jalan("09_aset_dengan_prive", func(t *testing.T) {
		gemini8("baca_aset_live", p8{"date": "2026-12-22"}, "")
		cek8(t, tanya("aset hari ini, prive mulai 27 November"), "dibaca", []string{"Prive (27 November - 22 Desember 2026)"}, nil)
	})
	jalan("10_gemini_mengisi_tanggal_1", func(t *testing.T) {
		gemini8("baca_aset_live", p8{"date": "2026-12-22", "start_date": "2026-12-01"}, "")
		cek8(t, tanya("aset hari ini"), "tanya_balik", []string{"Prive dihitung mulai"}, []string{"Rp"})
		bersih()
		gemini8("tanya_data", p8{"mode": "agregasi", "sumber": []string{"aset"}, "start": "2026-12-01", "end": "2026-12-22", "prive_mulai": "2026-12-01"}, "")
		cek8(t, tanya("analisis aset hari ini"), "tanya_balik", []string{"Prive dihitung mulai"}, []string{"Rp"})
	})
	jalan("11_tanpa_prive", func(t *testing.T) {
		gemini8("baca_aset_live", p8{"date": "2026-12-22"}, "")
		r := tanya("aset hari ini")
		cek8(t, tanya(tombol8(t, r, "Tanpa prive")), "dibaca", []string{"Kas", "Piutang", "Persediaan", "Hutang", "Ekuitas"}, angkaPrive8)
	})
	jalan("11b_prive_bulan_ini_tetap_tanya", func(t *testing.T) {
		gemini8("baca_kas", p8{"kategori": "RUMAH_TANGGA", "start_date": "2026-12-01", "end_date": "2026-12-22"}, "")
		r := tanya("prive bulan ini")
		cek8(t, r, "tanya_balik", []string{"Prive dihitung mulai"}, []string{"Rp"})
		if labels8(r) != "1 Desember 2026|Tanggal lain" {
			t.Fatalf("tombol: %s", labels8(r))
		}
		cek8(t, tanya(tombol8(t, r, "1 Desember 2026")), "dibaca", []string{"Prive (1 Desember - 22 Desember 2026)"}, []string{"ekuitas"})
		for ucapan, mau := range map[string]string{"prive dari 1 Desember": "Prive (1 Desember - 22 Desember 2026)", "prive 27 November sampai hari ini": "Prive (27 November - 22 Desember 2026)"} {
			bersih()
			gemini8("baca_aset_live", p8{}, "")
			cek8(t, tanya(ucapan), "dibaca", []string{mau}, nil)
		}
	})
	jalan("12_barang_paling_laku", func(t *testing.T) {
		rencana := p8{"mode": "agregasi", "sumber": []string{"rangkuman_barang"}, "start": "2026-12-01", "end": "2026-12-22", "kelompok": []string{"nama_barang"}, "hitungan": []p8{{"fungsi": "sum", "field": "qty_laku", "alias": "qty_laku"}}}
		gemini8("tanya_data", rencana, "")
		r := tanya("barang paling laku")
		cek8(t, r, "tanya_balik", []string{"periode"}, []string{"Keju"})
		if labels8(r) != "Hari ini|Minggu ini|Bulan ini|Bulan lalu|Tanggal lain" {
			t.Fatalf("'Semua' tidak didukung route rangkuman: %s", labels8(r))
		}
		bersih()
		gemini8("tanya_data", p8{"mode": "agregasi", "sumber": []string{"rangkuman_barang"}, "kelompok": []string{"nama_barang"}}, "")
		cek8(t, tanya("barang paling laku bulan ini"), "dibaca", []string{"Roti Keju", "Des 2026"}, nil)
	})
	jalan("13_kondisi_sekarang_langsung", func(t *testing.T) {
		gemini8("baca_kas", p8{}, "")
		cek8(t, tanya("saldo kas"), "dibaca", []string{"Rp 1.250.000", "per 22 Des 2026"}, []string{"9.999"})
		gemini8("baca_bahan", p8{"bahan": "tepung"}, "")
		cek8(t, tanya("stok tepung"), "dibaca", []string{"Tepung Cakra", "per 22 Des 2026"}, []string{"Gula"})
		gemini8("baca_aset_live", p8{"date": "2026-11-30"}, "")
		cek8(t, tanya("ekuitas bulan November"), "dibaca", []string{"November 2026", "Rp 5.000.000"}, angkaPrive8)
		gemini8("baca_aset_live", p8{}, "")
		cek8(t, tanya("berapa piutang sekarang"), "dibaca", []string{"Rp 2.000.000", "per 22 Desember 2026"}, angkaPrive8)
		gemini8("baca_notas", p8{"is_lunas": false}, "")
		cek8(t, tanya("nota yang belum lunas"), "dibaca", []string{"semua tanggal", "belum lunas"}, []string{"NT/4 "})
	})
}

func TestPerbaikan8_Uji01sampai13(t *testing.T) {
	s, uc := siapkan8(t)
	skenario8(t, s, uc)
}

// Uji 14: isi sesi, draf, dan pratinjau harus sama persis sebelum dan sesudah seluruh skenario.
func TestPerbaikan8_Uji14TidakMenyentuhCatatan(t *testing.T) {
	kas := BatchActionItem{Aksi: "tulis_catat_kas", Params: p8{"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 25000}}
	keadaan := map[string]func(uc UserContext, now time.Time){
		"sesi": func(uc UserContext, now time.Time) {
			_, _ = SaveOrUpdateSesi(database.DB, uc, nil, &SesiHarianPayload{Tanggal: "2026-12-21", Items: []BatchActionItem{kas}, DibukaPada: now, TerakhirAktif: now}, now)
		},
		"sesi_menunggu_tanggal": func(uc UserContext, now time.Time) {
			_, _ = SaveOrUpdateSesi(database.DB, uc, nil, &SesiHarianPayload{AwaitingTanggal: true, DibukaPada: now, TerakhirAktif: now}, now)
		},
		"draf": func(uc UserContext, now time.Time) {
			SaveDraft(database.DB, uc, "tulis_buat_nota", WritePrepareResult{NeedsInput: true, Message: "toko mana", MissingFields: []string{"toko", "tanggal_kirim"}, ChoiceField: "toko",
				Tombol: []TombolPilihan{{Label: "Adimas Supermarket", Nilai: "toko_id:1"}, {Label: "Adimas Swalayan", Nilai: "toko_id:2"}}}, p8{"toko": "adimas"}, now)
		},
		"pratinjau": func(uc UserContext, now time.Time) {
			_, _ = SavePendingPreview(database.DB, uc, "tulis_catat_kas", WritePrepareResult{Ready: true, Method: "POST", Path: "/api/kas", PayloadBody: p8{"nominal": 1}, PreviewText: "x"}, p8{"nominal": 1}, now)
		},
		"pratinjau_massal": func(uc UserContext, now time.Time) {
			_, _ = SaveBatchPreview(database.DB, uc, BatchPreviewPayload{SesiTanggal: "2026-12-21", Items: []BatchActionItem{kas}, Steps: []BatchExecStep{{Nomor: 1, Aksi: kas.Aksi, Ringkasan: "gas"}}, PreviewText: "x"}, now)
		},
	}
	for nama, buat := range keadaan {
		t.Run(nama, func(t *testing.T) {
			s, uc := siapkan8(t)
			buat(uc, time.Now())
			isi := func() string {
				var recs []models.AsistenPending
				database.DB.Where("admin_id = ? AND status NOT IN ?", uc.AdminID, []string{StatusTanyaBaca, StatusRiwayatBaca}).Order("id").Find(&recs)
				if len(recs) == 0 {
					t.Fatal("keadaan awal tidak tersimpan")
				}
				b, _ := json.Marshal(recs)
				return string(b)
			}
			awal := isi()
			skenario8(t, s, uc)
			if akhir := isi(); akhir != awal {
				t.Fatalf("catatan berubah\nsebelum: %s\nsesudah: %s", awal, akhir)
			}
		})
	}
}

// Uji 15 & 16: tombol basi/akun lain/tanpa izin, dan panjang tombol.
func TestPerbaikan8_Uji15TombolTidakSah(t *testing.T) {
	s, uc := siapkan8(t)
	ctx := context.Background()
	gemini8("baca_notas", p8{"toko": "adimas"}, "")
	buat := func() string {
		return tombol8(t, HandleAsistenInput(ctx, uc, "nota adimas minggu ini", nil, ""), "Adimas Supermarket")
	}
	tolak := func(nama string, u UserContext, nilai string) {
		t.Helper()
		s.kosongkan()
		r := HandleAsistenInput(ctx, u, nilai, nil, "")
		if r.Status != "ditolak" || strings.Contains(r.Pesan, "Rp") || strings.Contains(s.semua(), "/api/notas") {
			t.Fatalf("%s: data bocor: %+v\n%s", nama, r, s.semua())
		}
	}
	b := buat()
	lain := uc
	lain.AdminID = 802
	tolak("akun lain", lain, b)
	kanal := uc
	kanal.Kanal = "telegram"
	tolak("kanal lain", kanal, b)
	database.DB.Model(&models.AsistenPending{}).Where("admin_id = ? AND status = ?", uc.AdminID, StatusTanyaBaca).Update("kedaluwarsa", time.Now().Add(-time.Second))
	tolak("kedaluwarsa", uc, b)
	b = buat()
	tanpa := uc
	tanpa.Role, tanpa.Permissions = "Tamu", []string{"view_catatan_besar"}
	tolak("izin dicabut", tanpa, b)
	b = buat()
	if r := HandleAsistenInput(ctx, uc, b, nil, ""); r.Status != "dibaca" {
		t.Fatalf("tombol sah ditolak: %+v", r)
	}
	tolak("ditekan dua kali", uc, b)
	for _, x := range []string{"baca:notas:toko:1", "baca:rangkuman_toko:1", "baca:kunjungan:1", "baca:bahan:1", "tq:xxx:1", "tq:", "tq:a:b:c"} {
		tolak(x, uc, x)
	}
	b = buat()
	tolak("nomor di luar pilihan", uc, b[:strings.LastIndex(b, ":")]+":99")
}

// Pertanyaan yang menunggu dibatalkan oleh pesan baru, dan "batal" tidak menyentuh draf.
func TestPerbaikan8_PesanBaruMembatalkan(t *testing.T) {
	_, uc := siapkan8(t)
	ctx := context.Background()
	gemini8("baca_notas", p8{"toko": "adimas"}, "")
	b := tombol8(t, HandleAsistenInput(ctx, uc, "nota adimas minggu ini", nil, ""), "Adimas Supermarket")
	n := gemini8("tulis_catat_kas", p8{"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 25000, "keterangan": "gas", "tanggal": "2026-12-22"}, "")
	r := HandleAsistenInput(ctx, uc, "catat kas keluar gas 25 ribu hari ini rumah tangga", nil, "")
	if *n != 1 || r.Aksi != "tulis_catat_kas" || r.Status != "dipratinjau" {
		t.Fatalf("catatan baru tidak diproses normal: %+v", r)
	}
	if r := HandleAsistenInput(ctx, uc, b, nil, ""); r.Status != "ditolak" {
		t.Fatalf("tombol lama masih hidup: %+v", r)
	}
	gemini8("baca_notas", p8{"toko": "adimas"}, "")
	HandleAsistenInput(ctx, uc, "nota adimas minggu ini", nil, "")
	r = HandleAsistenInput(ctx, uc, "batal", nil, "")
	if rec, _ := GetActivePreview(database.DB, uc.AdminID, uc.Kanal, time.Now()); r.Status != "dibatalkan" || rec == nil {
		t.Fatalf("batal harus hanya membatalkan pertanyaan: %+v", r)
	}
}

// A.4-A.6 dan toko terhapus / berganti nama (koreksi 2).
func TestPerbaikan8_NamaToko(t *testing.T) {
	s, uc := siapkan8(t)
	ctx := context.Background()
	tanya := func(u UserContext, nama, teks string) AsistenResponse {
		ClearReadHistory(database.DB, u.AdminID, u.Kanal)
		s.kosongkan()
		gemini8("baca_notas", p8{"toko": nama}, "")
		return HandleAsistenInput(ctx, u, teks, nil, "")
	}
	r := tanya(uc, "berkah", "nota berkah bulan ini")
	cek8(t, r, "tanya_balik", []string{"Masih ada 1 nama lain"}, []string{"Rp"})
	if len(r.Tombol) != 5 {
		t.Fatalf("maksimal 5 tombol: %+v", r)
	}
	cek8(t, tanya(uc, "adimas", "nota dua-duanya adimas minggu ini"), "dibaca", []string{"— Adimas Supermarket —", "— Adimas Swalayan —", "Total: Rp 101.000", "Total: Rp 202.000"}, []string{"303.000"})
	cek8(t, tanya(uc, "Seruni", "nota Seruni bulan ini"), "dibaca", []string{"NT/10", "sudah dihapus", "Des 2026"}, []string{"NT/8"})
	cek8(t, tanya(uc, "Warung Kenanga", "nota Warung Kenanga bulan ini"), "dibaca", []string{"NT/7", "Warung Kenanga (sekarang Warung Mawar)"}, []string{"NT/8"})
	// Toko terhapus "Adimas Lama" tidak boleh tertukar dengan toko Adimas yang aktif
	cek8(t, tanya(uc, "Adimas Swalayan", "nota adimas lama bulan ini"), "dibaca", []string{"NT/11", "Adimas Lama (toko sudah dihapus)", "Total: Rp 55.000"}, []string{"swalayan", "supermarket"})
	r = tanya(uc, "melati", "nota melati bulan ini")
	cek8(t, r, "tanya_balik", nil, []string{"Rp"})
	cek8(t, HandleAsistenInput(ctx, uc, "putih", nil, ""), "dibaca", []string{"NT/9"}, []string{"NT/8"})
	cek8(t, tanya(uc, "zzgarudaqq", "nota zzgarudaqq bulan ini"), "dibaca", []string{"tidak ditemukan"}, []string{"Rp", "tidak ada data"})
	r = tanya(uc, "adixxs swalayam", "nota swalayam bulan ini")
	cek8(t, r, "tanya_balik", nil, []string{"Rp"})
	// Tanpa izin riwayat: nama toko terhapus tidak dibocorkan
	sales := uc
	sales.AdminID, sales.Role, sales.Permissions = 803, "Sales", []string{"view_dashboard_sales"}
	s.kosongkan()
	gemini8("baca_kunjungan_toko", p8{"toko": "Seruni"}, "")
	r = HandleAsistenInput(ctx, sales, "kunjungan toko Seruni", nil, "")
	cek8(t, r, "dibaca", []string{"tidak ditemukan"}, []string{"dihapus"})
	if strings.Contains(s.semua(), "/api/notas") {
		t.Fatalf("riwayat nota dibaca tanpa izin: %s", s.semua())
	}
}

func TestPerbaikan8_LanjutanMewarisiPeriode(t *testing.T) {
	s, uc := siapkan8(t)
	ctx := context.Background()
	gemini8("baca_notas", p8{"toko": "Adimas Supermarket"}, "")
	HandleAsistenInput(ctx, uc, "nota Adimas Supermarket belum lunas bulan lalu", nil, "")
	for _, g := range []struct {
		aksi string
		p    p8
	}{{"baca_notas", p8{"toko": "Adimas Swalayan"}}, {"tanya_data", p8{"mode": "daftar", "sumber": []string{"nota"}, "saringan": []p8{{"field": "nama_toko", "op": "=", "nilai": "Adimas Swalayan"}}}}} {
		gemini8(g.aksi, g.p, "")
		cek8(t, HandleAsistenInput(ctx, uc, "kalau Swalayan?", nil, ""), "dibaca", []string{"NT/5", "November 2026"}, []string{"NT/2 ", "NT/3"})
	}
	// Pertanyaan baru (bukan lanjutan) tidak boleh diam-diam memakai periode lama
	gemini8("baca_notas", p8{"toko": "Adimas Swalayan", "start_date": "2026-11-01", "end_date": "2026-11-30"}, "")
	cek8(t, HandleAsistenInput(ctx, uc, "nota Adimas Swalayan", nil, ""), "tanya_balik", []string{"periode"}, []string{"Rp"})
	_ = s
}

func TestPerbaikan8_PeriodeDihitungKode(t *testing.T) {
	now := fixedWIB(2026, 12, 22) // Selasa
	for teks, mau := range map[string]string{
		"nota hari ini": "2026-12-22 2026-12-22", "nota kemarin": "2026-12-21 2026-12-21",
		"nota minggu ini": "2026-12-21 2026-12-22", "nota minggu lalu": "2026-12-14 2026-12-20",
		"nota bulan ini": "2026-12-01 2026-12-22", "nota bulan lalu": "2026-11-01 2026-11-30",
		"nota 7 hari terakhir": "2026-12-16 2026-12-22", "nota november": "2026-11-01 2026-11-30",
		"nota 1-15 november": "2026-11-01 2026-11-15", "nota 28 desember sampai 3 januari": "2025-12-28 2026-01-03",
		"nota mulai 27 november": "2026-11-27 2026-12-22", "nota 15 november 2025": "2025-11-15 2025-11-15",
		"nota Mei 2026": "2026-05-01 2026-05-31", "nota tanggal 20": "2026-12-20 2026-12-20",
	} {
		if h := uraikanPeriode(teks, now); h.Awal+" "+h.Akhir != mau || !h.OK {
			t.Errorf("%q: mau %s, dapat %+v", teks, mau, h)
		}
	}
	for _, teks := range []string{"nota adimas", "tren penjualan per minggu", "piutang lebih dari 30 hari", "sisa kemarin", "stok tepung"} {
		if h := uraikanPeriode(teks, now); h.OK {
			t.Errorf("%q bukan periode: %+v", teks, h)
		}
	}
	for teks, mau := range map[string]bool{"aset hari ini": true, "nota adimas minggu ini": true, "saldo kas": true, "hari ini": false, "nota adimas": false,
		"nota adimas keju 10 hari ini": false, "beli tepung hari ini": false, "catat kas masuk bulan ini": false, "stok opname tepung": false} {
		if jelasTanyaBaca(teks) != mau {
			t.Errorf("jelasTanyaBaca(%q) harus %v", teks, mau)
		}
	}
}

// Semua aksi baca yang bergantung periode wajib bertanya bila periodenya tidak disebut,
// walaupun Gemini mengisi tanggal sendiri.
func TestPerbaikan8_SemuaAksiBerperiodeBertanya(t *testing.T) {
	s, uc := siapkan8(t)
	for aksi, sifat := range sifatAksiBaca {
		ClearReadHistory(database.DB, uc.AdminID, uc.Kanal)
		s.kosongkan()
		gemini8(aksi, p8{"toko": "Adimas Swalayan", "tanggal": "2026-12-22", "start": "2026-12-01", "end": "2026-12-22", "start_date": "2026-12-01", "end_date": "2026-12-22"}, "")
		teks := map[string]string{"baca_kas": "mutasi kas", "baca_rangkuman_per_toko": "rangkuman Adimas Swalayan"}[aksi]
		if teks == "" {
			teks = "tampilkan datanya"
		}
		r := HandleAsistenInput(context.Background(), uc, teks, nil, "")
		if aksi == "baca_notas" || aksi == "baca_pesanan_riwayat" { // nama toko hanya dari Gemini: ditanya lebih dulu
			cek8(t, r, "tanya_balik", []string{"toko"}, []string{"Rp"})
			continue
		}
		cek8(t, r, "tanya_balik", nil, []string{"Rp"})
		mau := "Hari ini|Kemarin|Tanggal lain"
		if sifat.periode == "rentang" {
			mau = "Hari ini|Minggu ini|Bulan ini|Bulan lalu|Tanggal lain"
			if sifat.semua {
				mau = "Hari ini|Minggu ini|Bulan ini|Bulan lalu|Semua|Tanggal lain"
			}
		}
		if labels8(r) != mau {
			t.Errorf("%s: tombol %s, mau %s", aksi, labels8(r), mau)
		}
	}
}

// Kondisi usaha tidak memuat prive/laba riil (D.7).
func TestPerbaikan8_KondisiRingkasTanpaPrive(t *testing.T) {
	_, uc := siapkan8(t)
	gemini8("tanya_data", p8{"mode": "kondisi_ringkas", "sumber": []string{"rangkuman", "kas", "aset", "bahan", "pesanan"}}, "")
	cek8(t, HandleAsistenInput(context.Background(), uc, "gimana kondisi minggu ini?", nil, ""), "dibaca", []string{"21 Des 2026 s/d 22 Des 2026", "Ekuitas"}, angkaPrive8)
	cek8(t, HandleAsistenInput(context.Background(), uc, "gimana kondisi usaha?", nil, ""), "tanya_balik", []string{"periode"}, []string{"Rp"})
}

// =============================================================================
// DATA LOKAL ASLI: route asli, angka dicocokkan dengan SQL terpisah.
// Hanya berjalan di database salinan uji_p8_* supaya data lokal utama tidak tersentuh.
// =============================================================================
func siapkanAsli8(t *testing.T) UserContext {
	t.Helper()
	if !strings.HasPrefix(os.Getenv("DB_NAME"), "uji_p8_") {
		t.Fatal("uji ini hanya boleh berjalan di database salinan uji_p8_*")
	}
	if database.DB == nil {
		database.ConnectDB()
	}
	currentConfig = LoadConfigFromEnv()
	rateLimiter.Reset()
	SetNowWIBForTest(func() time.Time { return fixedWIB(2026, 12, 22) })
	SetDisableAutoNarratorForTest(true)
	t.Cleanup(func() {
		SetNowWIBForTest(nil)
		SetDisableAutoNarratorForTest(false)
		SetIntentParserForTest(nil)
	})
	for _, q := range []string{
		`INSERT INTO tokos (id,nama_toko,is_harian) VALUES (901,'Adimas Supermarket',true),(902,'Adimas Swalayan',true),(904,'Warung Dahlia Baru',true)`,
		`INSERT INTO tokos (id,nama_toko,is_harian,deleted_at) VALUES (903,'Toko Kenanga',true,now())`,
		`INSERT INTO nota (no_nota,toko_id,nama_toko_snapshot,tanggal_kirim,jumlah_kirim,total_bayar,status,is_lunas) VALUES
			('P8/01',901,'Adimas Supermarket','2026-12-21',101000,101000,'KIRIM',false),
			('P8/02',901,'Adimas Supermarket','2026-12-22',150000,150000,'KIRIM',true),
			('P8/03',902,'Adimas Swalayan','2026-12-21',202000,202000,'KIRIM',false),
			('P8/04',901,'Adimas Supermarket','2026-12-10',606000,606000,'SELESAI',false),
			('P8/05',901,'Adimas Supermarket','2026-11-10',303000,303000,'SELESAI',false),
			('P8/06',901,'Adimas Supermarket','2026-11-11',404000,404000,'SELESAI',true),
			('P8/07',902,'Adimas Swalayan','2026-11-12',505000,505000,'SELESAI',false),
			('P8/08',903,'Toko Kenanga','2026-12-05',707000,707000,'SELESAI',false),
			('P8/09',904,'Warung Dahlia Lama','2026-12-06',808000,808000,'SELESAI',false)`,
		`INSERT INTO transaksi_kas (tanggal,kategori,jenis,nominal,keterangan) VALUES
			('2026-11-26 10:00+07','RUMAH_TANGGA','KELUAR',11000,'P8 di luar rentang'),
			('2026-11-27 10:00+07','RUMAH_TANGGA','KELUAR',22000,'P8 awal rentang'),
			('2026-12-02 10:00+07','RUMAH_TANGGA','KELUAR',44000,'P8 Desember')`,
		// Desember: barang ke-1 laku 7, ke-2 laku 26, ke-3 dikirim terbanyak tetapi laku 15. November: ke-1 laku 500.
		`INSERT INTO nota_details (nota_id,barang_id,nama_barang_snapshot,harga_jual,banyak_kirim,banyak_retur)
			SELECT n.id,b.id,b.nama_barang,1000,v.kirim,v.retur FROM (VALUES ('P8/01',1,5,0),('P8/04',1,2,0),('P8/01',2,30,4),('P8/04',3,35,20),('P8/05',1,500,0)) v(no,urut,kirim,retur)
			JOIN nota n ON n.no_nota=v.no JOIN (SELECT id,nama_barang,row_number() OVER (ORDER BY id) urut FROM barangs WHERE deleted_at IS NULL) b ON b.urut=v.urut`,
	} {
		if err := database.DB.Exec(q).Error; err != nil {
			t.Fatalf("data uji: %v", err)
		}
	}
	a, err := GenerateTelegramJWT(database.DB, 1, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return UserContext{AdminID: a.Admin.ID, Role: a.RoleName, Permissions: a.Permissions, Token: a.Token, Kanal: "web"}
}

func angka8(t *testing.T, q string) float64 {
	t.Helper()
	var v float64
	if err := database.DB.Raw(q).Row().Scan(&v); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return v
}

func TestPerbaikan8_DataLokalVsSQL(t *testing.T) {
	if os.Getenv("RUN_PERBAIKAN8_SQL") != "1" {
		t.Skip("set RUN_PERBAIKAN8_SQL=1 (database salinan uji_p8_*)")
	}
	uc := siapkanAsli8(t)
	ctx := context.Background()
	tanya := func(teks string) AsistenResponse {
		r := HandleAsistenInput(ctx, uc, teks, nil, "")
		t.Logf("[CONTOH] %q -> [%s] %s | tombol: %s", teks, r.Status, r.Pesan, labels8(r))
		return r
	}
	mulai := func(aksi string, p p8, teks string) AsistenResponse {
		ClearReadHistory(database.DB, uc.AdminID, uc.Kanal)
		gemini8(aksi, p, "")
		return tanya(teks)
	}
	// notaPas: daftar nomor nota dan totalnya harus persis sama dengan SQL.
	notaPas := func(r AsistenResponse, syarat string) {
		t.Helper()
		var mau, semua []string
		database.DB.Raw("SELECT no_nota FROM nota WHERE " + syarat).Scan(&mau)
		database.DB.Raw("SELECT no_nota FROM nota").Scan(&semua)
		if len(mau) == 0 {
			t.Fatal("kunci SQL kosong: " + syarat)
		}
		ada := map[string]bool{}
		for _, n := range mau {
			ada[n] = true
		}
		for _, n := range semua {
			if strings.Contains(r.Pesan, n) != ada[n] {
				t.Fatalf("nota %s: di jawaban=%v, di SQL=%v\n%s", n, !ada[n], ada[n], r.Pesan)
			}
		}
		cek8(t, r, "dibaca", []string{"Total: " + FormatRupiah(angka8(t, "SELECT COALESCE(SUM(total_bayar),0) FROM nota WHERE "+syarat))}, nil)
	}
	r := mulai("baca_notas", p8{"toko": "adimas"}, "nota adimas minggu ini")
	notaPas(tanya(tombol8(t, r, "Adimas Supermarket")), "toko_id=901 AND tanggal_kirim BETWEEN '2026-12-21' AND '2026-12-22'")
	r = mulai("baca_notas", p8{"toko": "Adimas Supermarket"}, "nota adimas minggu ini")
	cek8(t, r, "tanya_balik", nil, []string{"Rp"})
	notaPas(tanya("yang swalayan"), "toko_id=902 AND tanggal_kirim BETWEEN '2026-12-21' AND '2026-12-22'")
	r = mulai("baca_notas", p8{"toko": "adimas"}, "nota adimas belum lunas bulan lalu")
	notaPas(tanya(tombol8(t, r, "Adimas Supermarket")), "toko_id=901 AND NOT is_lunas AND tanggal_kirim BETWEEN '2026-11-01' AND '2026-11-30'")
	notaPas(mulai("baca_notas", p8{"toko": "Adimas Swalayan"}, "nota Adimas Swalayan minggu ini"), "toko_id=902 AND tanggal_kirim BETWEEN '2026-12-21' AND '2026-12-22'")
	r = mulai("baca_notas", p8{"toko": "adimas"}, "nota adimas")
	r = tanya(tombol8(t, r, "Adimas Supermarket"))
	cek8(t, r, "tanya_balik", []string{"periode"}, []string{"Rp"})
	notaPas(tanya(tombol8(t, r, "Bulan ini")), "toko_id=901 AND tanggal_kirim BETWEEN '2026-12-01' AND '2026-12-22'")
	notaPas(mulai("baca_notas", p8{"toko": "Kenanga"}, "nota Toko Kenanga bulan ini"), "toko_id=903")
	r = mulai("baca_notas", p8{"toko": "Dahlia Lama"}, "nota Dahlia Lama bulan ini")
	notaPas(r, "toko_id=904")
	cek8(t, r, "dibaca", []string{"Warung Dahlia Lama (sekarang Warung Dahlia Baru)"}, nil)

	// Uji 8: sama persis dengan /api/aset/live dan dengan SQL prive
	r = mulai("baca_aset_live", p8{"date": "2026-12-22"}, "aset hari ini")
	cek8(t, r, "tanya_balik", []string{"Prive dihitung mulai"}, []string{"Rp"})
	r = tanya("27 November")
	var live struct {
		Prive float64            `json:"prive_bulan_ini"`
		Live  map[string]float64 `json:"live"`
	}
	req, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:"+currentConfig.Port+"/api/aset/live?date=2026-12-22&start_date=2026-11-27", nil)
	req.Header.Set("Authorization", "Bearer "+uc.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(&live); err != nil || resp.StatusCode != 200 {
		t.Fatalf("aset/live: %d %v", resp.StatusCode, err)
	}
	prive := angka8(t, "SELECT COALESCE(SUM(nominal),0) FROM transaksi_kas WHERE kategori='RUMAH_TANGGA' AND jenis='KELUAR' AND (tanggal AT TIME ZONE 'Asia/Jakarta')::date BETWEEN '2026-11-27' AND '2026-12-22'")
	if prive != live.Prive || prive < 66000 {
		t.Fatalf("prive SQL %v, route %v", prive, live.Prive)
	}
	cek8(t, r, "dibaca", []string{"Prive (27 November - 22 Desember 2026): " + FormatRupiah(prive), FormatRupiah(live.Live["aset_bersih"]),
		FormatRupiah(live.Live["total_kas"]), FormatRupiah(live.Live["total_piutang"]), FormatRupiah(live.Live["total_persediaan"]), FormatRupiah(live.Live["total_hutang"])}, nil)
	r = mulai("baca_aset_live", p8{"date": "2026-12-22"}, "aset hari ini")
	cek8(t, tanya(tombol8(t, r, "Tanpa prive")), "dibaca", []string{FormatRupiah(live.Live["aset_bersih"])}, []string{"prive (", "laba", "pertumbuhan", FormatRupiah(prive)})

	// Uji 12 & 13
	laku := p8{"mode": "agregasi", "sumber": []string{"rangkuman_barang"}, "kelompok": []string{"nama_barang"}, "hitungan": []p8{{"fungsi": "sum", "field": "qty_laku", "alias": "qty_laku"}}, "urutan": p8{"field": "qty_laku", "arah": "desc"}}
	cek8(t, mulai("tanya_data", laku, "barang paling laku"), "tanya_balik", []string{"periode"}, []string{"Rp"})
	var juara string
	database.DB.Raw(`SELECT d.nama_barang_snapshot FROM nota_details d JOIN nota n ON n.id=d.nota_id WHERE n.status<>'BATAL' AND n.tanggal_kirim BETWEEN '2026-12-01' AND '2026-12-22' GROUP BY 1 ORDER BY SUM(d.banyak_kirim-d.banyak_retur) DESC LIMIT 1`).Scan(&juara)
	if juara == "" {
		t.Fatal("kunci SQL barang paling laku kosong")
	}
	cek8(t, mulai("tanya_data", laku, "barang paling laku bulan ini"), "dibaca", []string{juara, "26", "Des 2026"}, []string{"500"})
	cek8(t, mulai("baca_kas", p8{}, "saldo kas"), "dibaca", []string{FormatRupiah(angka8(t, "SELECT saldo FROM master_kas ORDER BY id LIMIT 1")), "per 22 Des 2026"}, nil)
	r = mulai("baca_bahan", p8{"bahan": "tepung"}, "stok tepung")
	cek8(t, r, "dibaca", []string{"Tepung Terigu Cakra", "per 22 Des 2026", FormatRupiahTanpaRp8(angka8(t, "SELECT stok FROM bahans WHERE id=1"))}, []string{"Mentega"})
	cek8(t, mulai("baca_aset_live", p8{"date": "2026-11-30"}, "ekuitas bulan November"), "dibaca", []string{"November 2026"}, []string{"prive (", "laba"})
}

// FormatRupiahTanpaRp8 menulis angka berpemisah ribuan tanpa "Rp ".
func FormatRupiahTanpaRp8(v float64) string { return strings.TrimPrefix(FormatRupiah(v), "Rp ") }

// =============================================================================
// GEMINI ASLI: maksimal 10 permintaan HTTP (percobaan ulang ikut dihitung), jeda minimal 6 detik.
// =============================================================================
type penghitung8 struct {
	n          int
	terakhir   time.Time
	kuotaHabis bool
}

func batasLive8() int {
	if os.Getenv("LIVE8_HANYA") != "" {
		return 2 // sisa jatah setelah 8 panggilan pertama
	}
	return 10
}

func (p *penghitung8) RoundTrip(r *http.Request) (*http.Response, error) {
	if p.n >= batasLive8() || p.kuotaHabis {
		return nil, fmt.Errorf("batas uji Gemini tercapai")
	}
	if s := 6*time.Second - time.Since(p.terakhir); !p.terakhir.IsZero() && s > 0 {
		time.Sleep(s)
	}
	p.n++
	p.terakhir = time.Now()
	resp, err := http.DefaultTransport.RoundTrip(r)
	if err == nil && resp.StatusCode == http.StatusTooManyRequests {
		p.kuotaHabis = true
	}
	return resp, err
}

func TestPerbaikan8_LiveGemini(t *testing.T) {
	if os.Getenv("RUN_LIVE_GEMINI_8") != "1" {
		t.Skip("set RUN_LIVE_GEMINI_8=1 untuk uji Gemini asli Perbaikan 8 (maks 10 panggilan)")
	}
	uc := siapkanAsli8(t)
	ctx := context.Background()
	klien := NewGeminiClient(currentConfig.GeminiAPIKey, currentConfig.GeminiModel)
	hitung := &penghitung8{}
	klien.HTTPClient = &http.Client{Timeout: 90 * time.Second, Transport: hitung}
	var niat string
	SetIntentParserForTest(funcIntentParser(func(c context.Context, sys, teks string, a []byte, m string) (*GeminiIntentResult, error) {
		res, err := klien.ParseIntent(c, sys, teks, a, m)
		if res != nil {
			b, _ := json.Marshal(res.Params)
			niat = fmt.Sprintf("%s %s (%d aksi)", res.Aksi, b, len(res.DaftarAksi))
		}
		return res, err
	}))
	for _, k := range []struct {
		teks, status string
		ada, tidak   []string
	}{
		{"nota adimas minggu ini", "tanya_balik", nil, []string{"Rp"}},
		{"nota Adimas Swalayan minggu ini", "dibaca", []string{"P8/03"}, []string{"P8/01", "P8/07"}},
		{"aset hari ini", "tanya_balik", []string{"Prive dihitung mulai"}, []string{"Rp"}},
		{"aset hari ini prive mulai 27 November", "dibaca", []string{"Prive (27 November - 22 Desember 2026)"}, nil},
		{"prive bulan ini", "tanya_balik", []string{"Prive dihitung mulai"}, []string{"Rp"}},
		{"barang paling laku", "tanya_balik", []string{"periode"}, []string{"Rp"}},
		{"saldo kas", "dibaca", []string{FormatRupiah(angka8(t, "SELECT saldo FROM master_kas ORDER BY id LIMIT 1"))}, nil},
		{"catat hari ini: beli gas 25 ribu rumah tangga, lalu nota Adimas Swalayan roti tawar gandum 10", "dipratinjau", []string{"Adimas Swalayan", "25.000"}, nil},
	} {
		if hanya := os.Getenv("LIVE8_HANYA"); hanya != "" && hanya != k.teks {
			continue
		}
		ClearReadHistory(database.DB, uc.AdminID, uc.Kanal)
		batalkanTanyaBaca(database.DB, uc)
		t.Run(k.teks, func(t *testing.T) {
			if hitung.n >= batasLive8() || hitung.kuotaHabis {
				t.Skip("TIDAK DIJALANKAN: kuota/batas panggilan habis")
			}
			niat = "-"
			r := HandleAsistenInput(ctx, uc, k.teks, nil, "")
			t.Logf("[LIVE %d/10] %q | Gemini: %s | [%s] %s | tombol: %s", hitung.n, k.teks, niat, r.Status, r.Pesan, labels8(r))
			if hitung.kuotaHabis {
				t.Skip("TIDAK DIJALANKAN: kuota Gemini habis")
			}
			cek8(t, r, k.status, k.ada, k.tidak)
		})
	}
	HandleAsistenInput(ctx, uc, "batal", nil, "")
	if n := angka8(t, "SELECT COUNT(*) FROM nota WHERE toko_id=902"); n != 2 {
		t.Fatalf("input massal seharusnya hanya sampai pratinjau, nota Swalayan = %v", n)
	}
	t.Logf("total permintaan HTTP ke Gemini: %d", hitung.n)
}
