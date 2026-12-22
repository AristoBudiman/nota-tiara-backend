package asisten

import (
	"backend/internal/database"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

// =============================================================================
// PERBAIKAN 9: NILAI OTOMATIS SAAT MENCATAT HARUS TERLIHAT
// =============================================================================

func TestPerbaikan9_TanggalLunasWIB(t *testing.T) {
	for masuk, mau := range map[string]string{
		"2026-08-09T17:00:00Z":             "2026-08-10", // 00:00 WIB
		"2026-08-09T20:00:00Z":             "2026-08-10", // 03:00 WIB
		"2026-08-09T23:59:00.5Z":           "2026-08-10", // 06:59 WIB
		"2026-08-10T00:00:00Z":             "2026-08-10", // 07:00 WIB
		"2026-08-10T16:59:59Z":             "2026-08-10", // 23:59 WIB
		"2026-08-10T00:00:00+07:00":        "2026-08-10",
		"2026-08-10T23:59:59.999999+07:00": "2026-08-10",
		"2026-08-10":                       "2026-08-10",
		"":                                 "",
	} {
		if v := tanggalLunasWIB(&masuk); v != mau {
			t.Errorf("%s: mau %q, dapat %q", masuk, mau, v)
		}
	}
	if tanggalLunasWIB(nil) != "" {
		t.Error("nil harus kosong")
	}
}

func TestPerbaikan9_RapikanLunas(t *testing.T) {
	now := fixedWIB(2026, 12, 22)
	for _, k := range []struct {
		teks          string
		masuk         p8
		satu, tunggu  bool
		lunas, kirimB string
		tegas         bool
	}{
		{"pesanan Bu Rina lunas", p8{"is_lunas": true, "tanggal_lunas": "2026-12-22"}, true, false, "", "", false},
		{"pesanan Bu Rina lunas hari ini", p8{"is_lunas": true}, true, false, "2026-12-22", "", true},
		{"pesanan Bu Rina lunas kemarin.", p8{"is_lunas": true, "tanggal_kirim_baru": "2026-12-21"}, true, false, "2026-12-21", "", true},
		{"PO Bu Rina wis lunas wingi", p8{"is_lunas": true}, true, false, "2026-12-21", "", true},
		{"pesanan Bu Rina dilunasi tanggal 20 Desember", p8{"is_lunas": true, "tanggal_lunas": "2026-12-22"}, true, false, "2026-12-20", "", true},
		{"pesanan Bu Rina lunas kemarin, dikirim 24 Desember", p8{"is_lunas": true, "tanggal_kirim_baru": "2026-12-24"}, true, false, "2026-12-21", "2026-12-24", true},
		{"pesanan Bu Rina lunas, kirimnya besok", p8{"is_lunas": true, "tanggal_kirim_baru": "2026-12-23", "tanggal_lunas": "2026-12-23"}, true, false, "", "2026-12-23", false},
		{"kemarin pesanan Bu Rina lunas", p8{"is_lunas": true, "tanggal_lunas": "2026-12-21"}, true, false, "2026-12-21", "", false},
		{"20 Desember", p8{"tanggal": "2026-12-20"}, true, true, "2026-12-20", "", true},
		{"tanggal kirim pesanan Bu Rina jadi 24 Desember", p8{"tanggal_kirim_baru": "2026-12-24"}, true, false, "", "2026-12-24", false},
		{"pesanan Bu Rina belum lunas", p8{"is_lunas": false, "tanggal_lunas": "2026-12-22"}, true, false, "", "", false},
		{"ongkir pesanan Bu Rina yang dibuat kemarin 5 ribu", p8{"ongkir": 5000, "tanggal_lunas": "2026-12-21"}, true, false, "", "", false},
		{"tanggal 21 Desember: ongkir pesanan Bu Rina 5 ribu, nota pojok lunas", p8{"ongkir": 5000, "tanggal_lunas": "2026-12-21"}, false, false, "", "", false},
		{"tanggal lunas pesanan Bu Rina jadi 20 Desember", p8{}, true, false, "2026-12-20", "", true},
		{"gas 20 ribu, pesanan Bu Rina lunas", p8{"is_lunas": true, "tanggal_lunas": "2026-12-22"}, false, false, "", "", false},
		{"tanggal 21 Desember: gas 20 ribu, pesanan Bu Rina lunas", p8{"is_lunas": true, "tanggal_kirim_baru": "2026-12-21"}, false, false, "2026-12-21", "", false},
	} {
		p := cloneParams(k.masuk)
		tegas := rapikanLunasPesanan("tulis_ubah_pesanan", p, k.teks, k.satu, k.tunggu, false, now)
		if getParamString(p, "tanggal_lunas") != k.lunas || getParamString(p, "tanggal_kirim_baru") != k.kirimB || tegas != k.tegas {
			t.Errorf("%q: dapat %v tegas=%v", k.teks, p, tegas)
		}
	}
	p := p8{"is_lunas": true, "tanggal_lunas": "2026-12-22"}
	if rapikanLunasPesanan("tulis_ubah_nota", p, "nota pojok lunas", true, false, false, now); p["tanggal_lunas"] != "2026-12-22" {
		t.Error("nota reguler tidak boleh disentuh")
	}
}

type kiriman9 struct {
	mockTelegramSender
	teks   []string
	markup []*InlineKeyboardMarkup
}

func (k *kiriman9) SendMessage(_ context.Context, _ int64, teks string, m *InlineKeyboardMarkup) error {
	k.teks, k.markup = append(k.teks, teks), append(k.markup, m)
	return nil
}

// siapkanUji9 menyiapkan koneksi dan akun uji, hanya di database salinan uji_p9_* (bukan database utama).
func siapkanUji9(t *testing.T) UserContext {
	t.Helper()
	if !strings.HasPrefix(os.Getenv("DB_NAME"), "uji_p9_") {
		t.Fatal("uji ini hanya boleh berjalan di database salinan uji_p9_*")
	}
	if database.DB == nil {
		database.ConnectDB()
	}
	currentConfig = LoadConfigFromEnv()
	SetDisableAutoNarratorForTest(true)
	t.Cleanup(func() {
		SetDisableAutoNarratorForTest(false)
		SetIntentParserForTest(nil)
	})
	a, err := GenerateTelegramJWT(database.DB, 1, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return UserContext{AdminID: 1, Role: a.RoleName, Permissions: a.Permissions, Token: a.Token, Kanal: "web"}
}

// siapkanData9 menambah data uji Perbaikan 9 langsung ke database salinan.
func siapkanData9(t *testing.T) UserContext {
	t.Helper()
	uc := siapkanUji9(t)
	po := func(id int, nama, lunas string) {
		tgl, isLunas := "NULL", lunas != "belum"
		if isLunas && lunas != "" {
			tgl = "'" + lunas + "+07'"
		}
		sql9(t, fmt.Sprintf(`INSERT INTO nota_pesanans (id,no_nota,nama_pemesan,tanggal_kirim,jenis_pengambilan,nama_toko_snapshot,total_bayar,uang_muka,sisa_tagihan,status,is_lunas,tanggal_lunas,assigned_to,created_by)
			VALUES (%d,'P9/%d','%s','2026-12-24','PABRIK','PABRIK',170000,50000,120000,'BELUM DIAMBIL',%v,%s,0,1)`, id, id, nama, isLunas, tgl))
		sql9(t, fmt.Sprintf(`INSERT INTO nota_pesanan_details (nota_pesanan_id,barang_id,nama_barang_bebas,harga_jual,banyak,subtotal) VALUES (%d,1,'Roti Tawar Gandum',17000,10,170000)`, id))
		sql9(t, fmt.Sprintf(`INSERT INTO transaksi_kas (tanggal,kategori,jenis,nominal,keterangan,no_nota_ref) VALUES ('2026-12-10 09:00+07','PESANAN','MASUK',50000,'DP Pesanan - P9/%d (Pemesan: %s)','P9/%d')`, id, nama, id))
	}
	for i, n := range []string{"Rina", "Sekar", "Tuti", "Umi", "Vera", "Wulan", "Yanti", "Zahra", "Mega", "Lastri", "Nunik"} {
		po(9100+i, "Bu "+n, "belum")
	}
	for i, j := range jam9 {
		po(9200+i, fmt.Sprintf("Lama %d", i), "2026-12-10 "+j)
		sql9(t, fmt.Sprintf(`INSERT INTO nota (id,no_nota,toko_id,nama_toko_snapshot,tanggal_kirim,jumlah_kirim,total_bayar,status,is_lunas,tanggal_lunas) VALUES (%d,'N9/%d',2,'Catering Makmur Jaya','2026-12-01',170000,170000,'SELESAI',true,'2026-12-10 %s+07')`, 9200+i, i, j))
		sql9(t, fmt.Sprintf(`INSERT INTO nota_details (nota_id,barang_id,nama_barang_snapshot,harga_jual,banyak_kirim,harga_kirim) VALUES (%d,1,'Roti Tawar Gandum',17000,10,170000)`, 9200+i))
	}
	po(9300, "Tanpa Tanggal", "")
	return uc
}

var jam9 = []string{"00:00", "03:00", "06:59", "07:00", "23:59"}

func sql9(t *testing.T, q string) {
	t.Helper()
	if err := database.DB.Exec(q).Error; err != nil {
		t.Fatalf("%v: %s", err, q)
	}
}

func baca9(t *testing.T, q string) string {
	t.Helper()
	var s string
	if err := database.DB.Raw(q).Row().Scan(&s); err != nil {
		t.Fatalf("%v: %s", err, q)
	}
	return s
}

// po9 mengembalikan "lunas|tanggal lunas WIB|tanggal kirim|ongkir" langsung dari SQL.
func po9(t *testing.T, id int) string {
	return baca9(t, fmt.Sprintf(`SELECT is_lunas||'|'||coalesce(to_char(tanggal_lunas AT TIME ZONE 'Asia/Jakarta','YYYY-MM-DD'),'-')||'|'||tanggal_kirim||'|'||coalesce(ongkir,0)::int FROM nota_pesanans WHERE id=%d`, id))
}

func TestPerbaikan9_DataSQL(t *testing.T) {
	if os.Getenv("RUN_PERBAIKAN9_SQL") != "1" {
		t.Skip("set RUN_PERBAIKAN9_SQL=1 untuk uji data Perbaikan 9 di database salinan")
	}
	uc := siapkanData9(t)
	ctx := context.Background()
	hari := NowWIB()
	ini, kmr := hari.Format("2006-01-02"), hari.AddDate(0, 0, -1).Format("2006-01-02")
	iniID, kmrID := FormatTanggalIndo(ini), FormatTanggalIndo(kmr)
	kirim := func(teks string) AsistenResponse {
		rateLimiter.Reset()
		return HandleAsistenInput(ctx, uc, teks, nil, "")
	}
	ubah := func(teks string, p p8) AsistenResponse { gemini8("tulis_ubah_pesanan", p, ""); return kirim(teks) }
	simpan := func(t *testing.T, r AsistenResponse) AsistenResponse {
		t.Helper()
		if r.PendingID == "" {
			t.Fatalf("belum siap disimpan: %+v", r)
		}
		h := HandleKonfirmasi(ctx, uc, r.PendingID, "simpan")
		if h.Status != "disimpan" {
			t.Fatalf("gagal simpan: %+v", h)
		}
		return h
	}
	mau := func(t *testing.T, id int, harap string) {
		t.Helper()
		if d := po9(t, id); d != harap {
			t.Fatalf("SQL PO %d: mau %s, dapat %s", id, harap, d)
		}
	}
	jalan := func(nama string, f func(t *testing.T)) {
		CancelActiveSesi(database.DB, uc.AdminID, uc.Kanal)
		CancelActiveDrafts(database.DB, uc.AdminID, uc.Kanal)
		CancelActivePreviews(database.DB, uc.AdminID, uc.Kanal)
		CancelActiveBatchDrafts(database.DB, uc.AdminID, uc.Kanal)
		t.Run(nama, f)
	}
	kasTgl := func(t *testing.T, id int, awalan string) string {
		return baca9(t, fmt.Sprintf(`SELECT coalesce(string_agg(to_char(tanggal AT TIME ZONE 'Asia/Jakarta','YYYY-MM-DD')||' '||nominal::int, ','),'-') FROM transaksi_kas WHERE no_nota_ref='P9/%d' AND keterangan LIKE '%s%%'`, id, awalan))
	}

	jalan("01_lunas_ditanya_lalu_kemarin", func(t *testing.T) {
		r := ubah("pesanan Bu Rina lunas", p8{"nama_pemesan": "Bu Rina", "is_lunas": true, "tanggal_lunas": ini}) // Gemini menebak hari ini
		cek8(t, r, "draf", []string{"P9/9100", "Kapan tanggal pelunasannya?"}, nil)
		if !strings.HasPrefix(labels8(r), "Hari ini (") || !strings.Contains(labels8(r), "|Kemarin (") {
			t.Fatalf("tombol: %s", labels8(r))
		}
		mau(t, 9100, "false|-|2026-12-24|0")
		r = kirim("kemarin")
		cek8(t, r, "dipratinjau", []string{"Belum Lunas → Lunas", "Tanggal Lunas: " + kmrID, "Tanggal kas DP ikut menjadi " + kmrID}, []string{"Tanggal Kirim"})
		simpan(t, r)
		mau(t, 9100, "true|"+kmr+"|2026-12-24|0")
		if d, l := kasTgl(t, 9100, "DP Pesanan"), kasTgl(t, 9100, "Pelunasan Sisa PO"); d != kmr+" 50000" || l != kmr+" 120000" {
			t.Fatalf("kas DP %s, pelunasan %s", d, l)
		}
	})
	jalan("01b_jawab_tanggal_lewat_gemini", func(t *testing.T) {
		ubah("pesanan Bu Sekar lunas", p8{"nama_pemesan": "Bu Sekar", "is_lunas": true})
		SetIntentParserForTest(funcIntentParser(func(context.Context, string, string, []byte, string) (*GeminiIntentResult, error) {
			return &GeminiIntentResult{Aksi: "tulis_ubah_pesanan", Lanjutan: true, Params: p8{"tanggal": "2026-12-20"}}, nil
		}))
		r := kirim("20 Desember 2026")
		cek8(t, r, "dipratinjau", []string{"Tanggal Lunas: 20 Des 2026"}, []string{"Tanggal Kirim"})
		simpan(t, r)
		mau(t, 9101, "true|2026-12-20|2026-12-24|0")
	})
	jalan("01c_hanya_bulan", func(t *testing.T) {
		r := ubah("pesanan Bu Nunik lunas bulan November 2026", p8{"nama_pemesan": "Bu Nunik", "is_lunas": true, "tanggal_lunas": "2026-11-01"})
		cek8(t, r, "draf", []string{"Tanggal berapa di bulan November 2026"}, nil)
		cek8(t, kirim("20"), "dipratinjau", []string{"Tanggal Lunas: 20 Nov 2026"}, []string{"Tanggal Kirim"})
	})
	jalan("01d_ongkir_tidak_ikut_lunas_dan_koreksi_tanggal", func(t *testing.T) {
		cek8(t, ubah("ongkir pesanan Bu Nunik yang dibuat kemarin 5 ribu", p8{"nama_pemesan": "Bu Nunik", "ongkir": 5000, "tanggal_lunas": kmr}), "dipratinjau", []string{"Ongkir"}, []string{"Lunas"})
		CancelActivePreviews(database.DB, uc.AdminID, uc.Kanal)
		ubah("pesanan Bu Nunik lunas kemarin", p8{"nama_pemesan": "Bu Nunik", "is_lunas": true, "tanggal_lunas": kmr})
		SetIntentParserForTest(funcIntentParser(func(context.Context, string, string, []byte, string) (*GeminiIntentResult, error) {
			return &GeminiIntentResult{Aksi: "tulis_ubah_pesanan", Lanjutan: true, Params: p8{"tanggal_lunas": "2026-12-18"}}, nil
		}))
		cek8(t, kirim("ubah tanggalnya jadi 18 Desember 2026"), "dipratinjau", []string{"Belum Lunas → Lunas", "Tanggal Lunas: 18 Des 2026"}, []string{"Tanggal Kirim"})
	})
	jalan("02_lunas_hari_ini", func(t *testing.T) {
		r := ubah("pesanan Bu Tuti lunas hari ini", p8{"nama_pemesan": "Bu Tuti", "is_lunas": true, "tanggal_lunas": ini})
		cek8(t, r, "dipratinjau", []string{"Tanggal Lunas: " + iniID}, []string{"kas DP ikut"})
		simpan(t, r)
		mau(t, 9102, "true|"+ini+"|2026-12-24|0")
	})
	jalan("03_lunas_kemarin_tidak_mengubah_kirim", func(t *testing.T) {
		r := ubah("pesanan Bu Umi lunas kemarin", p8{"nama_pemesan": "Bu Umi", "is_lunas": true, "tanggal_kirim_baru": kmr}) // Gemini salah kolom
		cek8(t, r, "dipratinjau", []string{"Tanggal Lunas: " + kmrID}, []string{"Tanggal Kirim"})
		simpan(t, r)
		mau(t, 9103, "true|"+kmr+"|2026-12-24|0")
	})
	jalan("04_ubah_ongkir_tanggal_lunas_tetap", func(t *testing.T) {
		for i, j := range jam9 {
			r := ubah(fmt.Sprintf("ongkir pesanan Lama %d jadi 7 ribu", i), p8{"pesanan_id": 9200 + i, "ongkir": 7000, "tanggal_lunas": ini})
			cek8(t, r, "dipratinjau", []string{"Tanggal Lunas: 10 Des 2026"}, []string{"kas DP ikut"})
			simpan(t, r)
			if d := po9(t, 9200+i); d != "true|2026-12-10|2026-12-24|7000" {
				t.Errorf("PO lunas %s WIB: %s", j, d)
			}
			gemini8("tulis_ubah_nota", p8{"nota_id": 9200 + i, "total_diskon": 1000}, "")
			r = kirim(fmt.Sprintf("diskon nota N9/%d jadi 1000", i))
			cek8(t, r, "dipratinjau", nil, []string{"Tanggal Lunas"})
			simpan(t, r)
			if d := baca9(t, fmt.Sprintf(`SELECT to_char(tanggal_lunas AT TIME ZONE 'Asia/Jakarta','YYYY-MM-DD') FROM nota WHERE id=%d`, 9200+i)); d != "2026-12-10" {
				t.Errorf("nota lunas %s WIB: %s", j, d)
			}
		}
	})
	jalan("04b_lunas_tanpa_tanggal_ditanya", func(t *testing.T) {
		r := ubah("ongkir pesanan Tanpa Tanggal 5 ribu", p8{"nama_pemesan": "Tanpa Tanggal", "ongkir": 5000})
		cek8(t, r, "draf", []string{"sudah lunas, tetapi tanggal lunasnya kosong"}, nil)
		r = kirim(tombol8(t, r, fmt.Sprintf("Kemarin (%s)", kmr)))
		cek8(t, r, "dipratinjau", []string{"Ongkir: Rp 0 → Rp 5.000", "Tanggal Lunas: " + kmrID}, nil)
		simpan(t, r)
		mau(t, 9300, "true|"+kmr+"|2026-12-24|5000")
	})
	jalan("05_sesi_harian", func(t *testing.T) {
		cek8(t, kirim("mulai input tanggal "+kmr), "sesi", nil, nil)
		ubah("pesanan Bu Vera lunas", p8{"nama_pemesan": "Bu Vera", "is_lunas": true, "tanggal_lunas": ini}) // tebakan Gemini dibuang
		ubah("pesanan Lama 4 lunas", p8{"pesanan_id": 9204, "is_lunas": true, "tanggal_lunas": kmr})         // sudah lunas 10 Des
		r := kirim("selesai")
		cek8(t, r, "dipratinjau", []string{"Bu Vera", "Tanggal Lunas: " + kmrID, "Tanggal Lunas: 10 Des 2026"}, []string{"Tanggal Kirim"})
		simpan(t, r)
		mau(t, 9104, "true|"+kmr+"|2026-12-24|0")
		mau(t, 9204, "true|2026-12-10|2026-12-24|7000")
	})
	barang := func(n int) []interface{} { return []interface{}{p8{"barang": "Roti Tawar Gandum", "banyak": n}} }
	jalan("06_po_baru", func(t *testing.T) {
		p := p8{"nama_pemesan": "Bu Baru", "tanggal_kirim": "2026-12-26", "jenis_pengambilan": "PABRIK", "uang_muka": 30000, "items": barang(10)}
		gemini8("tulis_buat_pesanan", p, "")
		r := kirim("pesanan Bu Baru 26 Desember ambil di pabrik roti tawar gandum 10 dp 30 ribu")
		cek8(t, r, "dipratinjau", []string{"Status Pengambilan: BELUM DIAMBIL", "Pembayaran: Belum Lunas", "Kas DP dicatat hari ini", "Sisa Tagihan: Rp 140.000"}, nil)
		// koreksi status
		SetIntentParserForTest(funcIntentParser(func(context.Context, string, string, []byte, string) (*GeminiIntentResult, error) {
			return &GeminiIntentResult{Aksi: "tulis_buat_pesanan", Lanjutan: true, Params: p8{"status": "MENUNGGU"}}, nil
		}))
		cek8(t, kirim("statusnya menunggu saja"), "dipratinjau", []string{"Status Pengambilan: MENUNGGU", "Pembayaran: Belum Lunas"}, nil)
		// langsung lunas -> ditawarkan Belum Lunas, tidak pernah terkirim sebagai lunas
		CancelActivePreviews(database.DB, uc.AdminID, uc.Kanal)
		p["is_lunas"] = true
		gemini8("tulis_buat_pesanan", p, "")
		r = kirim("pesanan Bu Baru 26 Desember ambil di pabrik roti tawar gandum 10 dp 30 ribu lunas kemarin")
		cek8(t, r, "draf", []string{"tanggal lunasnya tidak akan tersimpan"}, nil)
		r = kirim(tombol8(t, r, "Buat sebagai Belum Lunas"))
		cek8(t, r, "dipratinjau", []string{"Pembayaran: Belum Lunas"}, nil)
		simpan(t, r)
		if d := baca9(t, `SELECT is_lunas||'|'||status||'|'||uang_muka::int||'|'||sisa_tagihan::int FROM nota_pesanans WHERE nama_pemesan='Bu Baru'`); d != "false|BELUM DIAMBIL|30000|140000" {
			t.Fatalf("SQL PO baru: %s", d)
		}
	})

	sak := []interface{}{p8{"bahan": "Tepung Terigu Cakra", "qty": 1, "satuan": "Sak", "harga": 250000, "jenis_harga": "total"}}
	campur := func(no string, po string) []GeminiSubAction {
		return []GeminiSubAction{
			{Aksi: "tulis_catat_kas", Params: p8{"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 31000, "tanggal": "2026-12-19", "keterangan": "Gas P9" + no}},
			{Aksi: "tulis_catat_pembelian", Params: p8{"tanggal": "2026-12-19", "is_lunas": true, "keterangan": "Beli P9" + no, "items": sak}},
			{Aksi: "tulis_buat_nota", Params: p8{"toko": "Bakery Berkah Solo", "tanggal_kirim": "2026-12-19", "is_lunas": true, "total_diskon": 2000, "items": []interface{}{p8{"barang": "Roti Tawar Gandum", "banyak_kirim": 6}, p8{"barang": "Croissant Butter", "banyak_kirim": 2}}}},
			{Aksi: "tulis_buat_pesanan", Params: p8{"nama_pemesan": "Massal " + no, "tanggal_kirim": "2026-12-27", "jenis_pengambilan": "MITRA", "toko": "Pojok", "ongkir": 9000, "uang_muka": 20000, "total_voucher": 4000, "items": []interface{}{p8{"barang": "Roti Tawar Gandum", "banyak": 4, "harga_jual": 18000}, p8{"barang": "Kue Tart P9", "banyak": 1, "harga_jual": 150000}}}},
			{Aksi: "tulis_ubah_pesanan", Params: p8{"nama_pemesan": po, "is_lunas": true, "tanggal_lunas": "2026-12-19"}},
		}
	}
	massal := func(d []GeminiSubAction) {
		SetIntentParserForTest(funcIntentParser(func(context.Context, string, string, []byte, string) (*GeminiIntentResult, error) {
			return &GeminiIntentResult{Aksi: "massal", DaftarAksi: d}, nil
		}))
	}
	jalan("07_massal_semua_rincian", func(t *testing.T) {
		saldo := func() float64 { return angka8(t, "SELECT saldo FROM master_kas ORDER BY id LIMIT 1") }
		awal := saldo()
		massal(campur("A", "Bu Wulan"))
		r := kirim("catatan 19 desember: gas, tepung, nota berkah, pesanan massal, pesanan Bu Wulan lunas")
		cek8(t, r, "dipratinjau", []string{
			"Lunas 19 Des 2026) [Stok Bertambah]",
			"Roti Tawar Gandum 6 × Rp 17.000, Croissant Butter 2 × Rp 18.000 - diskon Rp 2.000 = Rp 136.000, Lunas",
			"Pesanan Baru Massal A (kirim 27 Des 2026)", "Roti Tawar Gandum 4 × Rp 18.000 = Rp 72.000", "Kue Tart P9 1 × Rp 150.000 = Rp 150.000",
			"Subtotal: Rp 222.000 | Ongkir: Rp 9.000 | DP: Rp 20.000 | Voucher: Rp 4.000", "Sisa Tagihan: Rp 207.000",
			"Pengambilan: MITRA Pojok | Status: BELUM DIAMBIL | Pembayaran: Belum Lunas", "Kas DP dicatat hari ini",
			"Ubah Pesanan P9/9105 (Bu Wulan)", "Tanggal Lunas: 19 Des 2026", "Tanggal kas DP ikut menjadi 19 Des 2026",
			"Total Uang Masuk: Rp 276.000 | Total Uang Keluar: Rp 281.000", // 136.000 + 20.000 + 120.000 ; 31.000 + 250.000
			FormatRupiah(awal) + " → " + FormatRupiah(awal-5000),
		}, nil)
		simpan(t, r)
		if s := saldo(); s != awal-5000 {
			t.Fatalf("saldo SQL %v, perkiraan %v", s, awal-5000)
		}
		mau(t, 9105, "true|2026-12-19|2026-12-24|0")
		for q, harap := range map[string]string{
			`SELECT total_bayar::int||'|'||ongkir::int||'|'||uang_muka::int||'|'||total_voucher::int||'|'||sisa_tagihan::int||'|'||is_lunas||'|'||status||'|'||jenis_pengambilan||'|'||nama_toko_snapshot FROM nota_pesanans WHERE nama_pemesan='Massal A'`: "222000|9000|20000|4000|207000|false|BELUM DIAMBIL|MITRA|Pojok",
			`SELECT total_biaya::int||'|'||is_lunas||'|'||to_char(tanggal_lunas AT TIME ZONE 'Asia/Jakarta','YYYY-MM-DD') FROM nota_pembelians WHERE keterangan='Beli P9A'`:                                                                                 "250000|true|2026-12-19",
			`SELECT total_bayar::int||'|'||is_lunas FROM nota WHERE toko_id=1 AND tanggal_kirim='2026-12-19'`:                                                                                                                                               "136000|true",
			`SELECT nominal::int||'|'||jenis FROM transaksi_kas WHERE keterangan LIKE '%Gas P9A'`:                                                                                                                                                           "31000|KELUAR",
		} {
			if d := baca9(t, q); d != harap {
				t.Errorf("mau %s, dapat %s", harap, d)
			}
		}
	})
	jalan("08_koreksi_dan_hapus_nomor", func(t *testing.T) {
		massal(campur("B", "Bu Yanti"))
		r := kirim("catatan 19 desember: gas, tepung, nota berkah, pesanan massal, pesanan Bu Yanti lunas")
		cek8(t, r, "dipratinjau", []string{"5 catatan", "Rp 31.000"}, nil)
		r = kirim("nomor 1 jadi 45 ribu")
		cek8(t, r, "dipratinjau", []string{"5 catatan", "Rp 45.000", "Massal B", "Tanggal Lunas: 19 Des 2026"}, []string{"Rp 31.000"})
		r = kirim("nomor 4 hapus")
		cek8(t, r, "dipratinjau", []string{"4 catatan", "Bu Yanti", "Tanggal Lunas: 19 Des 2026"}, []string{"Massal B"})
		SetIntentParserForTest(funcIntentParser(func(context.Context, string, string, []byte, string) (*GeminiIntentResult, error) {
			return &GeminiIntentResult{Aksi: "tulis_ubah_pesanan", Params: p8{"nama_pemesan": "Bu Yanti", "is_lunas": true, "tanggal_kirim_baru": "2026-12-20"}}, nil
		}))
		r = kirim("pesanan Bu Yanti lunas 20 Desember 2026")
		cek8(t, r, "dipratinjau", []string{"4 catatan", "Tanggal Lunas: 20 Des 2026"}, []string{"Tanggal Kirim"})
		simpan(t, r)
		mau(t, 9106, "true|2026-12-20|2026-12-24|0")
	})
	jalan("08b_massal_tanya_tanggal_lunas", func(t *testing.T) {
		massal([]GeminiSubAction{
			{Aksi: "tulis_ubah_pesanan", Params: p8{"nama_pemesan": "Bu Zahra", "is_lunas": true}},
			{Aksi: "tulis_buat_pesanan", Params: p8{"nama_pemesan": "Massal Lunas", "tanggal_kirim": "2026-12-27", "jenis_pengambilan": "PABRIK", "is_lunas": true, "items": barang(2)}},
		})
		r := kirim("pesanan Bu Zahra lunas dan pesanan Massal Lunas roti tawar gandum 2 lunas")
		cek8(t, r, "draf", []string{"Nomor 1", "Kapan tanggal pelunasannya?", "Nomor 2", "tidak akan tersimpan"}, nil)
		r = kirim(tombol8(t, r, "#2 Buat sebagai Belum Lunas"))
		cek8(t, r, "draf", []string{"Nomor 1"}, []string{"Nomor 2"})
		r = kirim(tombol8(t, r, fmt.Sprintf("Kemarin (%s)", kmr)))
		cek8(t, r, "dipratinjau", []string{"Tanggal Lunas: " + kmrID, "Pembayaran: Belum Lunas"}, nil)
		simpan(t, r)
		mau(t, 9107, "true|"+kmr+"|2026-12-24|0")
	})
	jalan("09_telegram_pratinjau_panjang", func(t *testing.T) {
		var d []GeminiSubAction
		for i := 0; i < 35; i++ {
			d = append(d, GeminiSubAction{Aksi: "tulis_buat_pesanan", Params: p8{"nama_pemesan": fmt.Sprintf("Panjang %02d", i), "tanggal_kirim": "2026-12-28", "jenis_pengambilan": "PABRIK", "uang_muka": 1000, "items": []interface{}{p8{"barang": "Roti Tawar Gandum", "banyak": 3}, p8{"barang": "Croissant Butter", "banyak": 2}}}})
		}
		massal(d)
		r := kirim("35 pesanan sekaligus")
		cek8(t, r, "dipratinjau", []string{"35 catatan"}, nil)
		k := &kiriman9{}
		sendAsistenResponseToTelegram(ctx, k, 1, r)
		if len(k.teks) < 3 || strings.Join(k.teks, "\n") != r.Pesan {
			t.Fatalf("pratinjau terpotong: %d pesan, %d vs %d huruf", len(k.teks), len(strings.Join(k.teks, "\n")), len(r.Pesan))
		}
		for i, s := range k.teks {
			if n := len(utf16.Encode([]rune(s))); n > 4096 {
				t.Errorf("pesan %d panjangnya %d, batas Telegram 4096", i+1, n)
			}
			if (k.markup[i] != nil) != (i == len(k.teks)-1) {
				t.Errorf("tombol harus hanya di pesan terakhir (pesan %d)", i+1)
			}
		}
		b := k.markup[len(k.markup)-1].InlineKeyboard[0]
		if len(b) != 2 || !strings.HasPrefix(b[0].CallbackData, "simpan:") || !strings.HasPrefix(b[1].CallbackData, "batal:") || len(b[0].CallbackData) > 64 {
			t.Fatalf("tombol: %+v", b)
		}
		t.Logf("%d huruf dikirim dalam %d pesan", len([]rune(r.Pesan)), len(k.teks))
	})
	jalan("10_sinkron_kas_mati", func(t *testing.T) {
		sql9(t, `UPDATE pengaturan_sistems SET value='false' WHERE key='ENABLE_KAS_SYNC'`)
		defer sql9(t, `UPDATE pengaturan_sistems SET value='true' WHERE key='ENABLE_KAS_SYNC'`)
		cek8(t, ubah("pesanan Bu Mega lunas kemarin", p8{"nama_pemesan": "Bu Mega", "is_lunas": true}), "dipratinjau", []string{"Tanggal Lunas: " + kmrID}, []string{"kas DP"})
		CancelActivePreviews(database.DB, uc.AdminID, uc.Kanal)
		massal(campur("C", "Bu Lastri"))
		cek8(t, kirim("catatan 19 desember campur, pesanan Bu Lastri lunas"), "dipratinjau", []string{"Total Uang Masuk: Rp 0 | Total Uang Keluar: Rp 31.000"}, []string{"kas DP"})
	})
}

// penghitung9 membatasi uji Gemini asli Perbaikan 9 sampai 6 permintaan HTTP.
type penghitung9 struct{ penghitung8 }

func (p *penghitung9) RoundTrip(r *http.Request) (*http.Response, error) {
	if p.n >= 6 {
		return nil, fmt.Errorf("batas uji Gemini Perbaikan 9 tercapai")
	}
	return p.penghitung8.RoundTrip(r)
}

func TestPerbaikan9_LiveGemini(t *testing.T) {
	if os.Getenv("RUN_LIVE_GEMINI_9") != "1" {
		t.Skip("set RUN_LIVE_GEMINI_9=1 untuk uji Gemini asli Perbaikan 9 (maks 6 panggilan)")
	}
	uc := siapkanData9(t)
	kmr := FormatTanggalIndo(YesterdayWIB())
	klien := NewGeminiClient(currentConfig.GeminiAPIKey, currentConfig.GeminiModel)
	hitung := &penghitung9{}
	klien.HTTPClient = &http.Client{Timeout: 40 * time.Second, Transport: hitung}
	niat := ""
	SetIntentParserForTest(funcIntentParser(func(c context.Context, sys, teks string, a []byte, m string) (*GeminiIntentResult, error) {
		res, err := klien.ParseIntent(c, sys, teks, a, m)
		if res != nil {
			b, _ := json.Marshal(res)
			niat = string(b)
		}
		return res, err
	}))
	for _, k := range []struct {
		teks, status string
		ada, tidak   []string
	}{
		{"pesanan Bu Rina lunas", "draf", []string{"Kapan tanggal pelunasannya?"}, nil},
		{"pesanan Bu Tuti lunas hari ini", "dipratinjau", []string{"Tanggal Lunas: " + FormatTanggalIndo(TodayWIB())}, []string{"Tanggal Kirim"}},
		{"pesanan Bu Umi lunas kemarin", "dipratinjau", []string{"Tanggal Lunas: " + kmr}, []string{"Tanggal Kirim"}},
		{"pesanan baru untuk Bu Sinta tanggal 26 Desember 2026, ambil di pabrik, roti tawar gandum 10, dp 30 ribu", "dipratinjau", []string{"Pembayaran: Belum Lunas", "Status Pengambilan: BELUM DIAMBIL", "Kas DP dicatat hari ini"}, nil},
		{"catat tanggal 19 Desember 2026: rumah tangga gas 25 ribu, beli tepung terigu cakra 1 sak total 250 ribu lunas, nota Pojok roti tawar gandum 5 belum lunas, pesanan Bu Wulan lunas", "dipratinjau", []string{"4 catatan", "Lunas 19 Des 2026) [Stok Bertambah]", "Roti Tawar Gandum 5 × Rp 17.000 = Rp 85.000, Belum Lunas", "Tanggal Lunas: 19 Des 2026"}, nil},
	} {
		CancelActiveDrafts(database.DB, uc.AdminID, uc.Kanal)
		CancelActivePreviews(database.DB, uc.AdminID, uc.Kanal)
		CancelActiveBatchDrafts(database.DB, uc.AdminID, uc.Kanal)
		t.Run(k.teks, func(t *testing.T) {
			if hitung.n >= 6 || hitung.kuotaHabis {
				t.Skip("TIDAK DIJALANKAN: kuota/batas panggilan habis")
			}
			niat = "-"
			r := HandleAsistenInput(context.Background(), uc, k.teks, nil, "")
			t.Logf("[LIVE %d/6] %q | Gemini: %s | [%s] %s", hitung.n, k.teks, niat, r.Status, r.Pesan)
			if hitung.kuotaHabis {
				t.Skip("TIDAK DIJALANKAN: kuota Gemini habis")
			}
			cek8(t, r, k.status, k.ada, k.tidak)
			if k.status == "draf" {
				cek8(t, HandleAsistenInput(context.Background(), uc, "kemarin", nil, ""), "dipratinjau", []string{"Tanggal Lunas: " + kmr}, nil)
			}
		})
	}
	t.Logf("total permintaan HTTP ke Gemini: %d", hitung.n)
}
