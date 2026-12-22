package asisten

import (
	"backend/internal/database"
	"backend/models"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// =============================================================================
// 1. UNIT TEST PEMBERSIH TRANSKRIP TERPUSAT
// =============================================================================
func TestPerbaikan6_TranskripCleaner(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"Selesai.", "Selesai"},
		{"  Batal!  ", "Batal"},
		{"Nomor dua, jadi dua belas.", "Nomor 2 jadi 12"},
		{"nomor empat, dihapus.", "nomor 4 dihapus"},
		{"nomor 4, hapus.", "nomor 4 hapus"},
		{"Toko B   keju   9.", "Toko B keju 9"},
		{"nomor 2 jadi 45.000.", "nomor 2 jadi 45.000"},
		{"nomor 3 jadi 1,5.", "nomor 3 jadi 1,5"},
		{"nota NT/20260805/1-0001.", "nota NT/20260805/1-0001"},
		{"mulai input 2026-12-21.", "mulai input 2026-12-21"},
		{"semua tanggal dua puluh dua, nomor tiga, keju coklat.", "semua tanggal 22, nomor 3 keju coklat"},
		{"tambah parkir dua ribu.", "tambah parkir 2 ribu"},
		{"Tes Siklus Dua.", "Tes Siklus Dua"},
		{"pilih salah satu.", "pilih salah satu"},
		{"harga satuan.", "harga satuan"},
	}
	for _, c := range cases {
		got := CleanCommandTranscript(c.in)
		if got != c.want {
			t.Errorf("CleanCommandTranscript(%q): mau %q, dapat %q", c.in, c.want, got)
		}
	}
}

// =============================================================================
// 2. SEMUA PERINTAH KONTROL, DRAF, DAN KOREKSI: DENGAN & TANPA TITIK,
//    SEBAGAI TEKS DAN TRANSKRIP SUARA; KOREKSI TIDAK JADI CATATAN BARU
// =============================================================================
func TestPerbaikan6_PerintahDanKoreksiDenganDanTanpaTitikTeksDanSuara(t *testing.T) {
	db := getTestDB(t)
	origDB := database.DB
	database.DB = db
	defer func() { database.DB = origDB }()

	mb := newMockBatchBackend(t, 1000000, true)
	defer mb.srv.Close()
	defer useMockInternalServer(t, mb.srv)()
	SetNowWIBForTest(func() time.Time { return fixedWIB(2026, 12, 22) })
	defer SetNowWIBForTest(nil)
	defer SetIntentParserForTest(nil)
	rateLimiter.Reset()

	uc := UserContext{AdminID: 9201, Role: "Superadmin", Token: "tok", Kanal: "web"}
	ctx := context.Background()

	type mode struct {
		name    string
		isVoice bool
		addDot  bool
	}
	modes := []mode{
		{"teks_tanpa_titik", false, false},
		{"teks_dengan_titik", false, true},
		{"suara_tanpa_titik", true, false},
		{"suara_dengan_titik", true, true},
	}

	send := func(m mode, phrase string, fallbackIntent *GeminiIntentResult) AsistenResponse {
		p := phrase
		if m.addDot && !strings.HasSuffix(p, ".") {
			p += "."
		}
		if m.isVoice {
			SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
				if fallbackIntent != nil {
					cp := *fallbackIntent
					cp.Transkrip = p
					return &cp, nil
				}
				return &GeminiIntentResult{Aksi: "tanya_balik", Pertanyaan: "?", Transkrip: p}, nil
			}))
			return HandleAsistenInput(ctx, uc, "", []byte("fake-audio"), "audio/mp3")
		}
		if fallbackIntent != nil {
			SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
				cp := *fallbackIntent
				return &cp, nil
			}))
		}
		return HandleAsistenInput(ctx, uc, p, nil, "")
	}

	for _, md := range modes {
		t.Run(md.name, func(t *testing.T) {
			CancelActiveSesi(db, uc.AdminID, uc.Kanal)
			CancelActiveBatchDrafts(db, uc.AdminID, uc.Kanal)
			CancelActivePreviews(db, uc.AdminID, uc.Kanal)

			// A. Perintah kontrol sesi: mulai, ganti tanggal, batal
			rStart := send(md, "mulai input kemarin", nil)
			if rStart.Status != "sesi" || !strings.Contains(rStart.Pesan, "21 Des 2026") {
				t.Fatalf("mulai input gagal: %+v", rStart)
			}
			rChg := send(md, "ganti tanggal ke 2026-12-20", nil)
			if rChg.Status != "sesi" || !strings.Contains(rChg.Pesan, "20 Des 2026") {
				t.Fatalf("ganti tanggal gagal: %+v", rChg)
			}
			rBatal := send(md, "batal", &GeminiIntentResult{Aksi: "batal_draf"})
			if rBatal.Status != "dibatalkan" {
				t.Fatalf("batal sesi gagal: %+v", rBatal)
			}

			// B. Draf massal: "semua tanggal dua puluh dua, nomor tiga, keju coklat"
			SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
				return &GeminiIntentResult{
					Aksi: "massal",
					DaftarAksi: []GeminiSubAction{
						{Aksi: "tulis_catat_kas", Params: map[string]interface{}{"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 20000, "keterangan": "sabun"}},
						{Aksi: "tulis_catat_kas", Params: map[string]interface{}{"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 30000, "tanggal": "2026-12-22", "keterangan": "bensin"}},
						{Aksi: "tulis_buat_nota", Params: map[string]interface{}{"toko": "Toko B", "tanggal_kirim": "2026-12-22", "items": []interface{}{map[string]interface{}{"barang": "keju", "banyak_kirim": 5}}}},
						{Aksi: "tulis_buat_nota", Params: map[string]interface{}{"toko": "Toko A", "items": []interface{}{map[string]interface{}{"barang": "Roti Tawar", "banyak_kirim": 10}}}},
					},
				}, nil
			}))
			rDraf := HandleAsistenInput(ctx, uc, "4 catatan", nil, "")
			if rDraf.Status != "draf" {
				t.Fatalf("draf gagal: %+v", rDraf)
			}
			rPrev := send(md, "semua tanggal dua puluh dua, nomor tiga, keju coklat", nil)
			if rPrev.Status != "dipratinjau" || !strings.Contains(rPrev.Pesan, "4 catatan") {
				t.Fatalf("balas draf angka kata & koma gagal: %+v", rPrev)
			}

			// C. Koreksi angka kata & koma: "Nomor dua, jadi empat puluh lima ribu" -> Rp 45.000
			rC1 := send(md, "Nomor dua, jadi 45.000", nil)
			if rC1.Status != "dipratinjau" || !strings.Contains(rC1.Pesan, "Rp 45.000") || !strings.Contains(rC1.Pesan, "4 catatan") {
				t.Fatalf("koreksi 'Nomor dua, jadi 45.000' gagal: %+v", rC1)
			}

			// D. "Toko B keju 9" / "Toko B keju 9." -> TETAP SATU nota Toko B!
			rC2 := send(md, "Toko B keju 9", nil)
			if rC2.Status != "dipratinjau" || !strings.Contains(rC2.Pesan, "4 catatan") || !strings.Contains(rC2.Pesan, "Roti Keju Coklat 9") {
				t.Fatalf("'Toko B keju 9' harus tetap 1 nota Toko B (4 catatan total), dapat:\n%+v", rC2)
			}
			if strings.Count(rC2.Pesan, "Nota Baru Toko B") != 1 {
				t.Fatalf("harus tepat 1 Nota Baru Toko B, dapat:\n%s", rC2.Pesan)
			}

			// E. "Toko B kejunya jadi 12" (dan via Gemini walaupun lanjutan=false!) -> TETAP SATU nota Toko B!
			rC3 := send(md, "Toko B kejunya jadi dua belas", nil)
			if rC3.Status != "dipratinjau" || !strings.Contains(rC3.Pesan, "4 catatan") || !strings.Contains(rC3.Pesan, "Roti Keju Coklat 12") || strings.Count(rC3.Pesan, "Nota Baru Toko B") != 1 {
				t.Fatalf("'Toko B kejunya jadi dua belas' harus tetap 1 nota Toko B (qty 12), dapat:\n%+v", rC3)
			}

			// E2. Fallback via Gemini dengan lanjutan=false (tanpa kata "tambah") -> kode Go TETAP mengubah nota Toko B, BUKAN menambah baru!
			rC3Gem := send(md, "revisi nota Toko B ganti keju ke 9", &GeminiIntentResult{
				Aksi:     "tulis_buat_nota",
				Lanjutan: false,
				Params: map[string]interface{}{
					"toko":          "Toko B",
					"tanggal_kirim": "2026-12-22",
					"items":         []interface{}{map[string]interface{}{"barang": "Roti Keju Coklat", "banyak_kirim": 9}},
				},
			})
			if rC3Gem.Status != "dipratinjau" || !strings.Contains(rC3Gem.Pesan, "4 catatan") || strings.Count(rC3Gem.Pesan, "Nota Baru Toko B") != 1 || !strings.Contains(rC3Gem.Pesan, "Roti Keju Coklat 9") {
				t.Fatalf("koreksi via Gemini (tanpa 'tambah', lanjutan=false) tidak boleh menambah nota baru:\n%+v", rC3Gem)
			}

			// F. "Tambah nota Toko B keju 9" -> DUA nota Toko B DENGAN peringatan duplikat dalam daftar!
			rAdd := send(md, "Tambah nota Toko B keju 9", &GeminiIntentResult{
				Aksi: "tulis_buat_nota",
				Params: map[string]interface{}{
					"toko":          "Toko B",
					"tanggal_kirim": "2026-12-22",
					"items":         []interface{}{map[string]interface{}{"barang": "Roti Keju Coklat", "banyak_kirim": 9}},
				},
			})
			if rAdd.Status != "dipratinjau" || !strings.Contains(rAdd.Pesan, "5 catatan") || strings.Count(rAdd.Pesan, "Nota Baru Toko B") != 2 || !strings.Contains(rAdd.Pesan, "sudah ada nota lain untuk Toko B") {
				t.Fatalf("'Tambah nota Toko B keju 9' harus jadi 2 nota Toko B + peringatan duplikat, dapat:\n%+v", rAdd)
			}

			// G. Koreksi tidak jelas saat ada 2 nota Toko B -> bertanya (tidak menebak, tidak menambah nota ke-3!)
			rAmb := send(md, "ubah nota Toko B keju jadi 7", &GeminiIntentResult{
				Aksi: "tulis_buat_nota",
				Params: map[string]interface{}{
					"toko":  "Toko B",
					"items": []interface{}{map[string]interface{}{"barang": "Roti Keju Coklat", "banyak_kirim": 7}},
				},
			})
			if rAmb.Status != "tanya_balik" {
				t.Fatalf("koreksi ambigu (2 nota Toko B) harus tanya_balik, dapat: %+v", rAmb)
			}

			// H. "Nomor empat, dihapus." -> menghapus #4 saja (sisa 4 catatan), TIDAK membatalkan seluruh daftar!
			rDel := send(md, "Nomor empat, dihapus", &GeminiIntentResult{Aksi: "batal_draf"})
			if rDel.Status != "dipratinjau" || !strings.Contains(rDel.Pesan, "4 catatan") {
				t.Fatalf("'Nomor empat, dihapus' harus menyisakan 4 catatan (tidak boleh batal semua!), dapat:\n%+v", rDel)
			}
		})
	}
}

// =============================================================================
// 3. PEMBUKA SESI BERISI 2 CATATAN & GANTI TANGGAL BERISI 2 CATATAN (TEKS & SUARA)
// =============================================================================
func TestPerbaikan6_PembukaSesiBerisi2Catatan(t *testing.T) {
	db := getTestDB(t)
	origDB := database.DB
	database.DB = db
	defer func() { database.DB = origDB }()

	mb := newMockBatchBackend(t, 1000000, true)
	defer mb.srv.Close()
	defer useMockInternalServer(t, mb.srv)()
	SetNowWIBForTest(func() time.Time { return fixedWIB(2026, 12, 22) })
	defer SetNowWIBForTest(nil)
	defer SetIntentParserForTest(nil)
	rateLimiter.Reset()

	uc := UserContext{AdminID: 9202, Role: "Superadmin", Token: "tok", Kanal: "web"}
	ctx := context.Background()

	for _, isVoice := range []bool{false, true} {
		label := "teks"
		if isVoice {
			label = "suara"
		}
		t.Run(label, func(t *testing.T) {
			CancelActiveSesi(db, uc.AdminID, uc.Kanal)
			CancelActiveBatchDrafts(db, uc.AdminID, uc.Kanal)
			CancelActivePreviews(db, uc.AdminID, uc.Kanal)

			// Pembuka sesi langsung disertai 2 catatan: "mulai input tanggal kemarin, gas 25 ribu, galon 10 ribu."
			SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
				return &GeminiIntentResult{
					Aksi:          "massal",
					KategoriAktif: "RUMAH_TANGGA",
					Transkrip:     "Mulai input tanggal kemarin, gas 25 ribu, galon 10 ribu.",
					DaftarAksi: []GeminiSubAction{
						{Aksi: "tulis_catat_kas", Params: map[string]interface{}{"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 25000, "keterangan": "gas"}},
						{Aksi: "tulis_catat_kas", Params: map[string]interface{}{"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 10000, "keterangan": "galon"}},
					},
				}, nil
			}))
			var r1 AsistenResponse
			if isVoice {
				r1 = HandleAsistenInput(ctx, uc, "", []byte("fake"), "audio/mp3")
			} else {
				r1 = HandleAsistenInput(ctx, uc, "mulai input tanggal kemarin, gas 25 ribu, galon 10 ribu.", nil, "")
			}
			if r1.Status != "sesi" || !strings.Contains(r1.Pesan, "21 Des 2026") || !strings.Contains(r1.Pesan, "total 2 catatan") {
				t.Fatalf("pembuka sesi + 2 catatan gagal: %+v", r1)
			}

			// Ganti tanggal langsung disertai 2 catatan: "ganti tanggal ke 2026-12-20, parkir 5 ribu, es batu 8 ribu."
			SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
				return &GeminiIntentResult{
					Aksi:          "massal",
					KategoriAktif: "RUMAH_TANGGA",
					Transkrip:     "Ganti tanggal ke 2026-12-20, parkir 5 ribu, es batu 8 ribu.",
					DaftarAksi: []GeminiSubAction{
						{Aksi: "tulis_catat_kas", Params: map[string]interface{}{"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 5000, "keterangan": "parkir"}},
						{Aksi: "tulis_catat_kas", Params: map[string]interface{}{"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 8000, "keterangan": "es batu"}},
					},
				}, nil
			}))
			var r2 AsistenResponse
			if isVoice {
				r2 = HandleAsistenInput(ctx, uc, "", []byte("fake"), "audio/mp3")
			} else {
				r2 = HandleAsistenInput(ctx, uc, "ganti tanggal ke 2026-12-20, parkir 5 ribu, es batu 8 ribu.", nil, "")
			}
			if r2.Status != "sesi" || !strings.Contains(r2.Pesan, "20 Des 2026") || !strings.Contains(r2.Pesan, "total 4 catatan") {
				t.Fatalf("ganti tanggal + 2 catatan gagal: %+v", r2)
			}

			// Selesai -> pastikan 2 item awal bertanggal 21 Des 2026 dan 2 item baru bertanggal 20 Des 2026 (0 catatan hilang!)
			r3 := HandleAsistenInput(ctx, uc, "Selesai.", nil, "")
			if r3.Status != "dipratinjau" || !strings.Contains(r3.Pesan, "4 catatan") ||
				!strings.Contains(r3.Pesan, "gas (21 Des 2026)") ||
				!strings.Contains(r3.Pesan, "galon (21 Des 2026)") ||
				!strings.Contains(r3.Pesan, "parkir (20 Des 2026)") ||
				!strings.Contains(r3.Pesan, "es batu (20 Des 2026)") {
				t.Fatalf("hasil selesai harus memuat seluruh 4 catatan dengan tanggal masing-masing:\n%s", r3.Pesan)
			}
		})
	}
}

// =============================================================================
// 4. SESI DITOLAK SAAT SELESAI -> SESI & SEMUA CATATAN TETAP ADA, LALU DILANJUTKAN
// =============================================================================
func TestPerbaikan6_SesiDitolakLaluDilanjutkan(t *testing.T) {
	db := getTestDB(t)
	origDB := database.DB
	database.DB = db
	defer func() { database.DB = origDB }()

	mb := newMockBatchBackend(t, 1000000, true)
	defer mb.srv.Close()
	defer useMockInternalServer(t, mb.srv)()
	SetNowWIBForTest(func() time.Time { return fixedWIB(2026, 12, 22) })
	defer SetNowWIBForTest(nil)
	defer SetIntentParserForTest(nil)
	rateLimiter.Reset()

	uc := UserContext{AdminID: 9203, Role: "Superadmin", Token: "tok", Kanal: "web"}
	ctx := context.Background()

	// Buka sesi dengan 39 kas + 1 "Toko A lunas semua" (2 nota) -> saat selesai ekspansi jadi 41 (>40) sehingga DITOLAK!
	rStart := HandleAsistenInput(ctx, uc, "mulai input kemarin", nil, "")
	if rStart.Status != "sesi" {
		t.Fatalf("mulai sesi gagal: %+v", rStart)
	}
	subs39 := make([]GeminiSubAction, 39)
	for i := 0; i < 39; i++ {
		subs39[i] = GeminiSubAction{
			Aksi:   "tulis_catat_kas",
			Params: map[string]interface{}{"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 1000 + i*100, "keterangan": fmt.Sprintf("item_%02d", i+1)},
		}
	}
	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
		return &GeminiIntentResult{Aksi: "massal", DaftarAksi: subs39}, nil
	}))
	rAdd39 := HandleAsistenInput(ctx, uc, "39 kas", nil, "")
	if rAdd39.Status != "sesi" {
		t.Fatalf("tambah 39 kas gagal: %+v", rAdd39)
	}

	// Tambah item #40: "Toko A lunas semua" (di sesi masih 40 item, tapi saat selesai ekspansi jadi 41 -> DITOLAK!)
	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
		return &GeminiIntentResult{
			Aksi:   "tulis_ubah_nota",
			Params: map[string]interface{}{"toko": "Toko A", "is_lunas": true, "semua_nota": true},
		}, nil
	}))
	rAdd40 := HandleAsistenInput(ctx, uc, "Toko A lunas semua", nil, "")
	if rAdd40.Status != "sesi" {
		t.Fatalf("tambah item ke-40 gagal: %+v", rAdd40)
	}

	// Ketik "Selesai." -> ditolak karena jadi 41 (>40), NAMUN sesi & 40 catatannya TIDAK HILANG!
	rRej := HandleAsistenInput(ctx, uc, "Selesai.", nil, "")
	if rRej.Status != "ditolak" || !strings.Contains(rRej.Pesan, "TETAP TERSIMPAN") || !strings.Contains(rRej.Pesan, "hapus") {
		t.Fatalf("selesai ditolak harus mempertahankan sesi & menjelaskan cara perbaikan:\n%+v", rRej)
	}
	_, spStill := GetActiveSesi(db, uc.AdminID, uc.Kanal, time.Now())
	if spStill == nil || len(spStill.Items) != 40 {
		t.Fatalf("sesi dan seluruh 40 catatannya harus tetap ada setelah ditolak, dapat: %+v", spStill)
	}

	// Pengguna memperbaiki dengan menghapus 1 catatan ("hapus nomor 40."), lalu mengetik "Selesai." -> BERHASIL jadi pratinjau 39 catatan!
	rFix := HandleAsistenInput(ctx, uc, "hapus nomor 40.", nil, "")
	if rFix.Status != "sesi" || !strings.Contains(rFix.Pesan, "Sisa 39 catatan") {
		t.Fatalf("hapus nomor 40 di sesi gagal: %+v", rFix)
	}
	rOK := HandleAsistenInput(ctx, uc, "Selesai.", nil, "")
	if rOK.Status != "dipratinjau" || rOK.PendingID == "" || !strings.Contains(rOK.Pesan, "39 catatan") {
		t.Fatalf("melanjutkan sesi setelah diperbaiki harus berhasil jadi pratinjau 39 catatan:\n%+v", rOK)
	}
	// Setelah pratinjau berhasil dibuat, barulah sesi ditutup!
	if _, spClosed := GetActiveSesi(db, uc.AdminID, uc.Kanal, time.Now()); spClosed != nil {
		t.Fatalf("sesi harus sudah ditutup setelah pratinjau berhasil dibuat")
	}
}

// =============================================================================
// 5. TIMEOUT DENGAN DATA LAMA YANG IDENTIK -> HARUS "BELUM PASTI" (BUKAN TERSIMPAN!)
// =============================================================================
func TestPerbaikan6_TimeoutDenganDataLamaIdentik(t *testing.T) {
	db := getTestDB(t)
	origDB := database.DB
	database.DB = db
	defer func() { database.DB = origDB }()

	mb := newMockBatchBackend(t, 1000000, true)
	defer mb.srv.Close()
	defer useMockInternalServer(t, mb.srv)()
	SetNowWIBForTest(func() time.Time { return fixedWIB(2026, 12, 22) })
	defer SetNowWIBForTest(nil)
	defer SetIntentParserForTest(nil)
	rateLimiter.Reset()

	uc := UserContext{AdminID: 9204, Role: "Superadmin", Token: "tok", Kanal: "web"}
	ctx := context.Background()

	// Buat pratinjau 2 kas terlebih dahulu
	twoKas := []GeminiSubAction{
		{Aksi: "tulis_catat_kas", Params: map[string]interface{}{"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 10000, "tanggal": "2026-12-21", "keterangan": "item_identik"}},
		{Aksi: "tulis_catat_kas", Params: map[string]interface{}{"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 20000, "tanggal": "2026-12-21", "keterangan": "item_kedua"}},
	}
	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
		return &GeminiIntentResult{Aksi: "massal", DaftarAksi: twoKas}, nil
	}))
	p := HandleAsistenInput(ctx, uc, "2 kas", nil, "")
	if p.Status != "dipratinjau" || p.PendingID == "" {
		t.Fatalf("pratinjau gagal: %+v", p)
	}

	// Ambil exact keterangan yang ada di payload step #1 lalu tanam DATA LAMA IDENTIK di backend (ID #500) SEBELUM POST!
	var rec models.AsistenPending
	db.Where("id = ?", p.PendingID).First(&rec)
	var bp BatchPreviewPayload
	_ = json.Unmarshal([]byte(rec.Payload), &bp)
	var step1Body map[string]interface{}
	_ = json.Unmarshal(bp.Steps[0].Body, &step1Body)

	mb.mu.Lock()
	mb.kasRecords = append(mb.kasRecords, map[string]interface{}{
		"id":         uint(500),
		"tanggal":    step1Body["tanggal"],
		"kategori":   step1Body["kategori"],
		"jenis":      step1Body["jenis"],
		"nominal":    step1Body["nominal"],
		"keterangan": step1Body["keterangan"],
	})
	mb.writeCallCount = 0
	mb.callLog = nil
	mb.timeoutOnCallIdx = 1
	mb.timeoutPersisted = false // Timeout TANPA menyimpan baris baru!
	mb.mu.Unlock()

	origClient := internalHTTPClient
	internalHTTPClient = &http.Client{Timeout: 200 * time.Millisecond}
	defer func() { internalHTTPClient = origClient }()

	rTo := HandleKonfirmasiWithDB(ctx, db, uc, p.PendingID, "simpan", time.Now())
	internalHTTPClient = origClient

	mb.mu.Lock()
	calls := append([]string{}, mb.callLog...)
	mb.timeoutOnCallIdx = 0
	mb.mu.Unlock()

	// Tidak boleh retry otomatis, dan step #2 tidak boleh dijalankan!
	if len(calls) != 1 {
		t.Fatalf("saat timeout tanpa ID baru harus berhenti di call #1 (tanpa retry / lanjut #2), dapat %d calls: %v", len(calls), calls)
	}
	// Tidak boleh menganggap ID lama #500 sebagai bukti tersimpan! Harus mengatakan "belum pasti" & minta dicek!
	lMsg := strings.ToLower(rTo.Pesan)
	if rTo.Status != "dipratinjau" || !strings.Contains(lMsg, "belum pasti") || !strings.Contains(lMsg, "cek") || !strings.Contains(lMsg, "belum ada (0 catatan)") {
		t.Fatalf("timeout dengan data lama identik harus menyatakan 'belum pasti', tidak menyebut tersimpan, dan minta dicek dulu:\n%+v", rTo)
	}
}

// =============================================================================
// 6. UJI GEMINI ASLI PERBAIKAN 6 (MAKS 8 PANGGILAN):
//    - "<toko> lunas semua" di dalam sesi
//    - pembuka sesi berisi 2 catatan
//    - minimal 3 koreksi lewat suara (aktual: 4 koreksi suara!)
// =============================================================================
func TestLiveGeminiPerbaikan6(t *testing.T) {
	if os.Getenv("RUN_LIVE_GEMINI_6") != "1" {
		t.Skip("set RUN_LIVE_GEMINI_6=1 untuk menjalankan uji Gemini asli Perbaikan 6 (maks 8 panggilan)")
	}
	if database.DB == nil {
		database.ConnectDB()
	}
	cfg := LoadConfigFromEnv()
	if !cfg.IsAktif() {
		t.Fatalf("Asisten tidak aktif di environment (model=%q)", cfg.GeminiModel)
	}
	currentConfig = cfg
	rateLimiter.Reset()

	SetNowWIBForTest(func() time.Time { return fixedWIB(2026, 12, 22) })
	defer SetNowWIBForTest(nil)

	realClient := NewGeminiClient(cfg.GeminiAPIKey, cfg.GeminiModel)
	rec := &liveRecordingParser{real: realClient}
	SetIntentParserForTest(rec)
	defer SetIntentParserForTest(nil)

	authSuper, err := GenerateTelegramJWT(database.DB, 1, time.Now())
	if err != nil {
		t.Fatalf("gagal buat JWT: %v", err)
	}
	uc := UserContext{
		AdminID:     authSuper.Admin.ID,
		Role:        authSuper.RoleName,
		Permissions: authSuper.Permissions,
		Token:       authSuper.Token,
		Kanal:       "web",
	}
	ctx := context.Background()

	type live6Res struct {
		No          int    `json:"no"`
		Nama        string `json:"nama"`
		Ucapan      string `json:"ucapan"`
		GeminiJSON  string `json:"gemini_json"`
		Transkrip   string `json:"transkrip,omitempty"`
		GeminiError string `json:"gemini_error,omitempty"`
		StatusResp  string `json:"status_resp"`
		PesanResp   string `json:"pesan_resp"`
		Hasil       string `json:"hasil"`
		Catatan     string `json:"catatan"`
	}
	toJSON := func(in *GeminiIntentResult) string {
		if in == nil {
			return "(tidak ada JSON — error/kuota)"
		}
		b, _ := json.Marshal(in)
		return string(b)
	}
	clearAll := func() {
		CancelActiveSesi(database.DB, uc.AdminID, uc.Kanal)
		CancelActiveBatchDrafts(database.DB, uc.AdminID, uc.Kanal)
		CancelActiveDrafts(database.DB, uc.AdminID, uc.Kanal)
		CancelActivePreviews(database.DB, uc.AdminID, uc.Kanal)
	}
	callLive := func(ucapan string, audio []byte, mime string) (AsistenResponse, *GeminiIntentResult, error) {
		if rec.callCount > 0 {
			time.Sleep(7 * time.Second)
		}
		rec.lastIntent = nil
		rec.lastErr = nil
		resp := HandleAsistenInput(ctx, uc, ucapan, audio, mime)
		return resp, rec.lastIntent, rec.lastErr
	}

	var results []live6Res

	// 1. Pembuka sesi berisi 2 catatan (panggilan 1)
	clearAll()
	u1 := "mulai input tanggal kemarin, rumah tangga: beli gas 25 ribu, parkir 5 ribu."
	r1, g1, e1 := callLive(u1, nil, "")
	h1, c1 := "GAGAL", ""
	if e1 != nil {
		h1, c1 = "BELUM TERUJI", e1.Error()
	} else if r1.Status == "sesi" && strings.Contains(r1.Pesan, "21 Des 2026") && strings.Contains(r1.Pesan, "total 2 catatan") {
		h1, c1 = "LULUS", "Sesi 21 Des 2026 dibuka DAN kedua catatan langsung masuk (total 2 catatan)."
	} else {
		c1 = "status=" + r1.Status + " pesan=" + truncateStr(r1.Pesan, 200)
	}
	results = append(results, live6Res{1, "Pembuka sesi + 2 catatan langsung", u1, toJSON(g1), "", errStr(e1), r1.Status, r1.Pesan, h1, c1})

	// 2. Di dalam sesi yang sama: "<toko> lunas semua" -> lalu ketik "Selesai." (panggilan 2)
	u2 := "Bakery Berkah Solo lunas semua."
	r2, g2, e2 := callLive(u2, nil, "")
	r2Fin := HandleAsistenInput(ctx, uc, "Selesai.", nil, "")
	h2, c2 := "GAGAL", ""
	if e2 != nil {
		h2, c2 = "BELUM TERUJI", e2.Error()
	} else if r2.Status == "sesi" && r2Fin.Status == "dipratinjau" && strings.Contains(r2Fin.Pesan, "Bakery Berkah Solo") && strings.Contains(r2Fin.Pesan, "Lunas (21 Des 2026)") {
		h2, c2 = "LULUS", "Pelunasan semua nota Bakery Berkah Solo di dalam sesi langsung jadi pratinjau dengan tanggal_lunas 21 Des 2026 tanpa menanyakan tanggal_lunas lagi."
	} else {
		c2 = fmt.Sprintf("addStatus=%s finStatus=%s finPesan=%s", r2.Status, r2Fin.Status, truncateStr(r2Fin.Pesan, 220))
	}
	results = append(results, live6Res{2, "Sesi: Bakery Berkah Solo lunas semua + Selesai.", u2, toJSON(g2), "", errStr(e2), r2Fin.Status, r2Fin.Pesan, h2, c2})

	// 3. Siapkan pratinjau 4 catatan untuk uji 4 koreksi lewat SUARA (panggilan 3)
	clearAll()
	u3 := "catat kemarin: rumah tangga bensin 30 ribu, parkir 5 ribu, buat nota Pojok roti tawar gandum 10, buat nota Catering Makmur Jaya chiffon 8"
	r3, g3, e3 := callLive(u3, nil, "")
	h3, c3 := "GAGAL", ""
	if e3 != nil {
		h3, c3 = "BELUM TERUJI", e3.Error()
	} else if r3.Status == "dipratinjau" && strings.Contains(r3.Pesan, "4 catatan") {
		h3, c3 = "LULUS", "Pratinjau awal 4 catatan siap untuk koreksi suara."
	} else {
		c3 = "status=" + r3.Status + " pesan=" + truncateStr(r3.Pesan, 200)
	}
	results = append(results, live6Res{3, "Setup pratinjau 4 catatan untuk koreksi suara", u3, toJSON(g3), "", errStr(e3), r3.Status, r3.Pesan, h3, c3})

	// Helper baca file audio suara koreksi
	runVoiceCorr := func(no int, nama, path string, check func(AsistenResponse) (bool, string)) {
		audioBytes, errRead := os.ReadFile(path)
		if errRead != nil || len(audioBytes) == 0 {
			results = append(results, live6Res{no, nama, "[audio tidak ada: " + path + "]", "", "", "file tidak ada", "", "", "BELUM TERUJI", "file audio tidak tersedia"})
			return
		}
		r, g, e := callLive("", audioBytes, "audio/mp3")
		h, cat := "GAGAL", ""
		if e != nil {
			h, cat = "BELUM TERUJI", e.Error()
		} else {
			ok, detail := check(r)
			if ok {
				h, cat = "LULUS", detail
			} else {
				cat = detail
			}
		}
		results = append(results, live6Res{no, nama, "[audio: " + path + "]", toJSON(g), r.Transkrip, errStr(e), r.Status, r.Pesan, h, cat})
	}

	// 4. Koreksi suara #1: "Nomor dua, jadi dua belas ribu." (panggilan 4)
	runVoiceCorr(4, "Koreksi suara #1: Nomor dua, jadi dua belas ribu.", "/tmp/p6_koreksi_1.mp3", func(r AsistenResponse) (bool, string) {
		trL := strings.ToLower(r.Transkrip)
		trOK := r.Transkrip != "" && (strings.Contains(trL, "2") || strings.Contains(trL, "dua")) && (strings.Contains(trL, "12") || strings.Contains(trL, "dua belas"))
		actOK := r.Status == "dipratinjau" && strings.Contains(r.Pesan, "4 catatan") && strings.Contains(r.Pesan, "Rp 12.000")
		if trOK && actOK {
			return true, "Transkrip & koreksi nomor 2 jadi Rp 12.000 benar (tetap 4 catatan)."
		}
		return false, fmt.Sprintf("trOK=%v actOK=%v transkrip=%q status=%s pesan=%s", trOK, actOK, r.Transkrip, r.Status, truncateStr(r.Pesan, 200))
	})

	// 5. Koreksi suara #2: "Pojok roti tawar gandumnya jadi sembilan." (panggilan 5)
	runVoiceCorr(5, "Koreksi suara #2: Pojok roti tawar gandumnya jadi sembilan.", "/tmp/p6_koreksi_2.mp3", func(r AsistenResponse) (bool, string) {
		trL := strings.ToLower(r.Transkrip)
		trOK := r.Transkrip != "" && strings.Contains(trL, "pojok") && (strings.Contains(trL, "9") || strings.Contains(trL, "sembilan"))
		actOK := r.Status == "dipratinjau" && strings.Contains(r.Pesan, "4 catatan") && strings.Count(r.Pesan, "Nota Baru Pojok") == 1 && strings.Contains(r.Pesan, "Roti Tawar Gandum 9")
		if trOK && actOK {
			return true, "Transkrip & koreksi Pojok jadi 9 pcs benar (tetap 1 nota Pojok, tidak menjadi catatan baru)."
		}
		return false, fmt.Sprintf("trOK=%v actOK=%v transkrip=%q status=%s pesan=%s", trOK, actOK, r.Transkrip, r.Status, truncateStr(r.Pesan, 200))
	})

	// 6. Koreksi suara #3: "Nomor empat, dihapus." (panggilan 6)
	runVoiceCorr(6, "Koreksi suara #3: Nomor empat, dihapus.", "/tmp/p6_koreksi_3.mp3", func(r AsistenResponse) (bool, string) {
		trL := strings.ToLower(r.Transkrip)
		trOK := r.Transkrip != "" && (strings.Contains(trL, "4") || strings.Contains(trL, "empat")) && strings.Contains(trL, "hapus")
		actOK := r.Status == "dipratinjau" && strings.Contains(r.Pesan, "3 catatan") && !strings.Contains(r.Pesan, "Catering Makmur Jaya")
		if trOK && actOK {
			return true, "Transkrip & penghapusan nomor 4 saja benar (sisa 3 catatan, tidak membatalkan seluruh daftar)."
		}
		return false, fmt.Sprintf("trOK=%v actOK=%v transkrip=%q status=%s pesan=%s", trOK, actOK, r.Transkrip, r.Status, truncateStr(r.Pesan, 200))
	})

	// 7. Koreksi suara #4: "Tambah nota Pojok roti tawar gandum sembilan." (panggilan 7)
	runVoiceCorr(7, "Koreksi suara #4: Tambah nota Pojok roti tawar gandum sembilan.", "/tmp/p6_koreksi_4.mp3", func(r AsistenResponse) (bool, string) {
		trL := strings.ToLower(r.Transkrip)
		trOK := r.Transkrip != "" && strings.Contains(trL, "tambah") && strings.Contains(trL, "pojok")
		actOK := r.Status == "dipratinjau" && strings.Contains(r.Pesan, "4 catatan") && strings.Count(r.Pesan, "Nota Baru Pojok") == 2 && strings.Contains(r.Pesan, "sudah ada nota lain untuk Pojok")
		if trOK && actOK {
			return true, "Transkrip & penambahan nota Pojok ke-2 benar disertai peringatan duplikat dalam daftar."
		}
		return false, fmt.Sprintf("trOK=%v actOK=%v transkrip=%q status=%s pesan=%s", trOK, actOK, r.Transkrip, r.Status, truncateStr(r.Pesan, 200))
	})

	clearAll()

	if rec.callCount > 8 {
		t.Fatalf("melebihi batas 8 panggilan Gemini asli: %d", rec.callCount)
	}

	out := map[string]interface{}{
		"model":          cfg.GeminiModel,
		"fixed_now_wib":  "2026-12-22",
		"total_calls":    rec.callCount,
		"results":        results,
		"generated_time": time.Now().Format(time.RFC3339),
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	_ = os.WriteFile("/tmp/live-gemini-perbaikan-6.json", b, 0644)
	t.Logf("Total panggilan Gemini asli: %d\n%s", rec.callCount, string(b))

	for _, r := range results {
		if r.Hasil != "LULUS" {
			t.Errorf("[%d] %s: %s — %s", r.No, r.Nama, r.Hasil, r.Catatan)
		}
	}
}

func TestLiveGeminiPerbaikan6_Call8LunasSemuaSesi(t *testing.T) {
	if os.Getenv("RUN_LIVE_GEMINI_6_CALL8") != "1" {
		t.Skip("set RUN_LIVE_GEMINI_6_CALL8=1 untuk menjalankan panggilan ke-8 Gemini asli")
	}
	if database.DB == nil {
		database.ConnectDB()
	}
	cfg := LoadConfigFromEnv()
	if !cfg.IsAktif() {
		t.Fatalf("Asisten tidak aktif di environment (model=%q)", cfg.GeminiModel)
	}
	currentConfig = cfg
	rateLimiter.Reset()

	SetNowWIBForTest(func() time.Time { return fixedWIB(2026, 12, 22) })
	defer SetNowWIBForTest(nil)

	realClient := NewGeminiClient(cfg.GeminiAPIKey, cfg.GeminiModel)
	rec := &liveRecordingParser{real: realClient}
	SetIntentParserForTest(rec)
	defer SetIntentParserForTest(nil)

	authSuper, err := GenerateTelegramJWT(database.DB, 1, time.Now())
	if err != nil {
		t.Fatalf("gagal buat JWT: %v", err)
	}
	uc := UserContext{
		AdminID:     authSuper.Admin.ID,
		Role:        authSuper.RoleName,
		Permissions: authSuper.Permissions,
		Token:       authSuper.Token,
		Kanal:       "web",
	}
	ctx := context.Background()

	clearAll := func() {
		CancelActiveSesi(database.DB, uc.AdminID, uc.Kanal)
		CancelActiveBatchDrafts(database.DB, uc.AdminID, uc.Kanal)
		CancelActiveDrafts(database.DB, uc.AdminID, uc.Kanal)
		CancelActivePreviews(database.DB, uc.AdminID, uc.Kanal)
	}
	clearAll()
	defer clearAll()

	// 0 panggilan Gemini: buka sesi tanggal kemarin
	rOpen := HandleAsistenInput(ctx, uc, "mulai input tanggal kemarin.", nil, "")
	if rOpen.Status != "sesi" {
		t.Fatalf("gagal buka sesi: status=%s pesan=%s", rOpen.Status, rOpen.Pesan)
	}

	// 1 panggilan Gemini (#8 dari maks 8): "<toko> lunas semua."
	u := "Bakery Berkah Solo lunas semua."
	rAdd := HandleAsistenInput(ctx, uc, u, nil, "")
	gJSON := "(tidak ada JSON — error/kuota)"
	if rec.lastIntent != nil {
		b, _ := json.Marshal(rec.lastIntent)
		gJSON = string(b)
	}
	// 0 panggilan Gemini: akhiri sesi
	rFin := HandleAsistenInput(ctx, uc, "Selesai.", nil, "")

	if rec.callCount > 1 {
		t.Fatalf("melebihi 1 panggilan Gemini pada tes panggilan ke-8: %d", rec.callCount)
	}

	hasil, catatan := "GAGAL", ""
	if rec.lastErr != nil {
		hasil, catatan = "BELUM TERUJI", rec.lastErr.Error()
	} else if rAdd.Status == "sesi" && rFin.Status == "dipratinjau" &&
		strings.Contains(rFin.Pesan, "Bakery Berkah Solo") &&
		strings.Contains(rFin.Pesan, "Lunas (21 Des 2026)") {
		hasil = "LULUS"
		catatan = "Pelunasan semua nota Bakery Berkah Solo di dalam sesi langsung jadi pratinjau dengan tanggal_lunas 21 Des 2026 tanpa menanyakan tanggal_lunas lagi."
	} else {
		catatan = fmt.Sprintf("addStatus=%s addPesan=%s | finStatus=%s finPesan=%s",
			rAdd.Status, truncateStr(rAdd.Pesan, 180), rFin.Status, truncateStr(rFin.Pesan, 220))
	}

	out := map[string]interface{}{
		"model":          cfg.GeminiModel,
		"fixed_now_wib":  "2026-12-22",
		"total_calls":    rec.callCount,
		"no":             8,
		"nama":           "Ulang Sesi: Bakery Berkah Solo lunas semua. + Selesai.",
		"ucapan":         u,
		"gemini_json":    gJSON,
		"gemini_error":   errStr(rec.lastErr),
		"add_status":     rAdd.Status,
		"add_pesan":      rAdd.Pesan,
		"fin_status":     rFin.Status,
		"fin_pesan":      rFin.Pesan,
		"hasil":          hasil,
		"catatan":        catatan,
		"generated_time": time.Now().Format(time.RFC3339),
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	_ = os.WriteFile("/tmp/live-gemini-perbaikan-6-call8.json", b, 0644)
	t.Logf("Call 8 selesai (calls=%d):\n%s", rec.callCount, string(b))

	if hasil != "LULUS" {
		t.Errorf("Call 8 %s: %s", hasil, catatan)
	}
}
