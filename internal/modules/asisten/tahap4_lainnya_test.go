package asisten

import (
	"backend/internal/database"
	"backend/models"
	"context"
	"fmt"
	"math"
	"os"
	"strings"
	"testing"
	"time"
)

func getBahanStokDB(t *testing.T, id uint) float64 {
	t.Helper()
	var b models.Bahan
	if err := database.DB.First(&b, id).Error; err != nil {
		t.Fatalf("gagal baca bahan #%d: %v", id, err)
	}
	return b.Stok
}

func TestTahap4LainnyaIntegration(t *testing.T) {
	if os.Getenv("RUN_ASISTEN_INTEGRATION") != "1" {
		t.Skip("set RUN_ASISTEN_INTEGRATION=1 untuk menjalankan uji integrasi Tahap 4")
	}

	if database.DB == nil {
		database.ConnectDB()
	}
	currentConfig = LoadConfigFromEnv()
	if currentConfig.Port == "" {
		currentConfig.Port = "3000"
	}

	authSuper, err := GenerateTelegramJWT(database.DB, 1, time.Now())
	if err != nil {
		t.Fatalf("gagal buat JWT superadmin: %v", err)
	}
	ucSuper := UserContext{
		AdminID:     authSuper.Admin.ID,
		Role:        authSuper.RoleName,
		Permissions: authSuper.Permissions,
		Token:       authSuper.Token,
		Kanal:       "web",
	}
	// User tanpa izin apa pun untuk uji tolak izin tiap aksi
	ucNoPerm := UserContext{
		AdminID:     9999,
		Role:        "Tamu",
		Permissions: []string{},
		Token:       authSuper.Token,
		Kanal:       "web",
	}
	ctx := context.Background()

	runAs := func(uc UserContext, userText string, intent *GeminiIntentResult) AsistenResponse {
		SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
			return intent, nil
		}))
		defer SetIntentParserForTest(nil)
		return HandleAsistenInput(ctx, uc, userText, nil, "")
	}

	var rows []string
	rows = append(rows, "| No | Aksi | Uji Sukses | Uji Tolak Izin | Verifikasi Stok / Detail |")
	rows = append(rows, "|---|---|---|---|---|")
	no := 0
	record := func(aksi, okDetail, denyDetail, extra string) {
		no++
		rows = append(rows, fmt.Sprintf("| %d | `%s` | %s | %s | %s |", no, aksi, okDetail, denyDetail, extra))
		t.Logf("[%02d] %s => OK: %s | DENY: %s | EXTRA: %s", no, aksi, okDetail, denyDetail, extra)
	}

	execAndAssert := func(aksi string, params map[string]interface{}, checkPreview func(AsistenResponse)) (AsistenResponse, AsistenResponse) {
		// 1. Uji tolak izin (user tanpa permission harus ditolak SEBELUM route dipanggil)
		rDeny := runAs(ucNoPerm, "uji tolak "+aksi, &GeminiIntentResult{Aksi: aksi, Params: params})
		if rDeny.Status != "ditolak" {
			t.Fatalf("%s: user tanpa izin harus ditolak, dapat: %+v", aksi, rDeny)
		}
		// 2. Uji sukses oleh Superadmin (pratinjau -> simpan)
		rPrev := runAs(ucSuper, "uji sukses "+aksi, &GeminiIntentResult{Aksi: aksi, Params: params})
		if rPrev.Status != "dipratinjau" || rPrev.PendingID == "" {
			t.Fatalf("%s: pratinjau gagal: %+v", aksi, rPrev)
		}
		if checkPreview != nil {
			checkPreview(rPrev)
		}
		rSave := HandleKonfirmasi(ctx, ucSuper, rPrev.PendingID, "simpan")
		if rSave.Status != "disimpan" {
			t.Fatalf("%s: simpan gagal: %+v", aksi, rSave)
		}
		return rPrev, rSave
	}

	// --- D4a uji isian wajib di Tahap 4 (pesanan & pembelian tanpa tanggal) ---
	rD4aPO := runAs(ucSuper, "buat pesanan Budi roti tawar gandum 5", &GeminiIntentResult{
		Aksi: "tulis_buat_pesanan",
		Params: map[string]interface{}{
			"nama_pemesan": "Budi",
			"items":        []interface{}{map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak": 5}},
		},
	})
	if rD4aPO.Status != "draf" || rD4aPO.PendingID != "" {
		t.Fatalf("D4a pesanan tanpa tanggal/pengambilan harus draf, dapat: %+v", rD4aPO)
	}
	_ = HandleAsistenInput(ctx, ucSuper, "batal", nil, "")

	rD4aBeli := runAs(ucSuper, "beli tepung terigu cakra 1 sak 250000", &GeminiIntentResult{
		Aksi: "tulis_catat_pembelian",
		Params: map[string]interface{}{
			"bahan": "Tepung Terigu Cakra", "qty": 1, "satuan": "Sak", "subtotal": 250000,
		},
	})
	if rD4aBeli.Status != "draf" || rD4aBeli.PendingID != "" {
		t.Fatalf("D4a pembelian tanpa tanggal & lunas harus draf, dapat: %+v", rD4aBeli)
	}
	_ = HandleAsistenInput(ctx, ucSuper, "batal", nil, "")

	// 1-4. PESANAN: buat, ubah, batal, pulihkan
	execAndAssert("tulis_buat_pesanan", map[string]interface{}{
		"nama_pemesan":      "Ibu Sari Uji",
		"tanggal_kirim":     "2026-08-15",
		"jenis_pengambilan": "MITRA",
		"toko":              "Bakery Berkah Solo",
		"uang_muka":         50000,
		"items":             []interface{}{map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak": 10, "harga_jual": 17000}},
	}, nil)
	var po models.NotaPesanan
	database.DB.Order("id desc").First(&po)
	record("tulis_buat_pesanan", "LULUS ("+po.NoNota+")", "Ditolak (403)", fmt.Sprintf("Total %s, Sisa %s", FormatRupiah(po.TotalBayar), FormatRupiah(po.SisaTagihan)))

	execAndAssert("tulis_ubah_pesanan", map[string]interface{}{"pesanan_id": po.ID, "status": "DIPROSES"}, nil)
	// Perbaikan 9: lunas tanpa tanggal harus ditanya dulu
	rLunas := runAs(ucSuper, "pesanan Ibu Sari Uji lunas", &GeminiIntentResult{Aksi: "tulis_ubah_pesanan", Params: map[string]interface{}{"pesanan_id": po.ID, "is_lunas": true}})
	if rLunas.Status != "draf" {
		t.Fatalf("PO lunas tanpa tanggal harus ditanya, dapat: %+v", rLunas)
	}
	rLunas = HandleAsistenInput(ctx, ucSuper, "hari ini", nil, "")
	if r := HandleKonfirmasi(ctx, ucSuper, rLunas.PendingID, "simpan"); r.Status != "disimpan" {
		t.Fatalf("PO lunas hari ini gagal disimpan: %+v", r)
	}
	database.DB.First(&po, po.ID)
	record("tulis_ubah_pesanan", "LULUS", "Ditolak (403)", fmt.Sprintf("Status=%s, Lunas=%v", po.Status, po.IsLunas))

	execAndAssert("tulis_batal_pesanan", map[string]interface{}{"pesanan_id": po.ID}, nil)
	database.DB.First(&po, po.ID)
	record("tulis_batal_pesanan", "LULUS", "Ditolak (403)", "Status="+po.Status)

	execAndAssert("tulis_pulihkan_pesanan", map[string]interface{}{"pesanan_id": po.ID}, nil)
	database.DB.First(&po, po.ID)
	record("tulis_pulihkan_pesanan", "LULUS", "Ditolak (403)", "Status="+po.Status)

	// 5-8. PEMBELIAN: catat (satuan Sak = 25000 gr!), ubah status, hapus, pulihkan
	stokTepung0 := getBahanStokDB(t, 1)
	execAndAssert("tulis_catat_pembelian", map[string]interface{}{
		"tanggal": "2026-08-15", "is_lunas": false, "keterangan": "Uji beli 1 Sak",
		"items": []interface{}{map[string]interface{}{"bahan": "Tepung Terigu Cakra", "qty": 1, "satuan": "Sak", "subtotal": 275000}},
	}, nil)
	stokTepung1 := getBahanStokDB(t, 1)
	if math.Abs((stokTepung1-stokTepung0)-25000) > 0.01 {
		t.Fatalf("pembelian 1 Sak harus tambah 25000 gr! before=%v after=%v", stokTepung0, stokTepung1)
	}
	var beli models.NotaPembelian
	database.DB.Order("id desc").First(&beli)
	record("tulis_catat_pembelian", fmt.Sprintf("LULUS (#%d)", beli.ID), "Ditolak (403)", fmt.Sprintf("Stok Tepung: %s → %s gr (+25.000 gr / 1 Sak)", FormatAngka(stokTepung0), FormatAngka(stokTepung1)))

	execAndAssert("tulis_ubah_status_pembelian", map[string]interface{}{"pembelian_id": beli.ID, "is_lunas": true, "tanggal_lunas": "2026-08-15"}, nil)
	database.DB.First(&beli, beli.ID)
	record("tulis_ubah_status_pembelian", "LULUS", "Ditolak (403)", fmt.Sprintf("IsLunas=%v", beli.IsLunas))

	execAndAssert("tulis_hapus_pembelian", map[string]interface{}{"pembelian_id": beli.ID}, nil)
	stokTepung2 := getBahanStokDB(t, 1)
	if math.Abs(stokTepung2-stokTepung0) > 0.01 {
		t.Fatalf("hapus pembelian harus kurangi stok kembali! got=%v want=%v", stokTepung2, stokTepung0)
	}
	record("tulis_hapus_pembelian", "LULUS", "Ditolak (403)", fmt.Sprintf("Stok Tepung: %s → %s gr", FormatAngka(stokTepung1), FormatAngka(stokTepung2)))

	execAndAssert("tulis_pulihkan_pembelian", map[string]interface{}{"pembelian_id": beli.ID}, nil)
	stokTepung3 := getBahanStokDB(t, 1)
	if math.Abs(stokTepung3-stokTepung1) > 0.01 {
		t.Fatalf("pulihkan pembelian harus tambah stok kembali! got=%v want=%v", stokTepung3, stokTepung1)
	}
	record("tulis_pulihkan_pembelian", "LULUS", "Ditolak (403)", fmt.Sprintf("Stok Tepung: %s → %s gr", FormatAngka(stokTepung2), FormatAngka(stokTepung3)))

	// 9-10. PRODUKSI MASAK: catat & hapus (cek stok bahan resep #1)
	var resep1 models.Resep
	database.DB.Preload("BahanDetail").First(&resep1)
	trackedBahanID := resep1.BahanDetail[0].BahanID
	kebutuhan1 := resep1.BahanDetail[0].Kebutuhan
	stokMasak0 := getBahanStokDB(t, trackedBahanID)

	execAndAssert("tulis_produksi_masak", map[string]interface{}{
		"tanggal": "2026-08-15", "resep": resep1.NamaResep, "jumlah_batch": 1,
	}, nil)
	stokMasak1 := getBahanStokDB(t, trackedBahanID)
	if math.Abs((stokMasak0-stokMasak1)-kebutuhan1) > 0.01 {
		t.Fatalf("produksi masak harus potong stok bahan! before=%v after=%v need=%v", stokMasak0, stokMasak1, kebutuhan1)
	}
	var masak models.ProduksiMasak
	database.DB.Order("id desc").First(&masak)
	record("tulis_produksi_masak", fmt.Sprintf("LULUS (#%d)", masak.ID), "Ditolak (403)", fmt.Sprintf("Stok bahan #%d: %s → %s (-%s)", trackedBahanID, FormatAngka(stokMasak0), FormatAngka(stokMasak1), FormatAngka(kebutuhan1)))

	execAndAssert("tulis_hapus_produksi_masak", map[string]interface{}{"masak_id": masak.ID}, nil)
	stokMasak2 := getBahanStokDB(t, trackedBahanID)
	if math.Abs(stokMasak2-stokMasak0) > 0.01 {
		t.Fatalf("hapus masak harus kembalikan stok! got=%v want=%v", stokMasak2, stokMasak0)
	}
	record("tulis_hapus_produksi_masak", "LULUS", "Ditolak (403)", fmt.Sprintf("Stok bahan #%d: %s → %s (dikembalikan)", trackedBahanID, FormatAngka(stokMasak1), FormatAngka(stokMasak2)))

	// 11-12. PRODUKSI MATANG: catat & hapus (cek stok kemasan barang #1)
	var brg1 models.Barang
	database.DB.Preload("Kemasan").First(&brg1, 1)
	var kemID uint
	var kemNeed float64
	if len(brg1.Kemasan) > 0 {
		kemID = brg1.Kemasan[0].BahanID
		kemNeed = brg1.Kemasan[0].Kebutuhan
	}
	stokKem0 := 0.0
	if kemID > 0 {
		stokKem0 = getBahanStokDB(t, kemID)
	}
	execAndAssert("tulis_produksi_matang", map[string]interface{}{
		"tanggal": "2026-08-15", "barang": brg1.NamaBarang, "qty_matang": 10,
	}, nil)
	var matang models.ProduksiMatang
	database.DB.Order("id desc").First(&matang)
	extraMatang := "Qty=10 pcs"
	if kemID > 0 {
		stokKem1 := getBahanStokDB(t, kemID)
		if math.Abs((stokKem0-stokKem1)-(kemNeed*10)) > 0.01 {
			t.Fatalf("matang harus potong kemasan! before=%v after=%v", stokKem0, stokKem1)
		}
		extraMatang = fmt.Sprintf("Kemasan #%d: %s → %s", kemID, FormatAngka(stokKem0), FormatAngka(stokKem1))
	}
	record("tulis_produksi_matang", fmt.Sprintf("LULUS (#%d)", matang.ID), "Ditolak (403)", extraMatang)

	execAndAssert("tulis_hapus_produksi_matang", map[string]interface{}{"matang_id": matang.ID}, nil)
	extraMatangDel := "Dihapus"
	if kemID > 0 {
		stokKem2 := getBahanStokDB(t, kemID)
		if math.Abs(stokKem2-stokKem0) > 0.01 {
			t.Fatalf("hapus matang harus kembalikan kemasan! got=%v want=%v", stokKem2, stokKem0)
		}
		extraMatangDel = fmt.Sprintf("Kemasan #%d kembali ke %s", kemID, FormatAngka(stokKem2))
	}
	record("tulis_hapus_produksi_matang", "LULUS", "Ditolak (403)", extraMatangDel)

	// 13-14. BARANG RUSAK: catat & hapus
	execAndAssert("tulis_barang_rusak", map[string]interface{}{
		"tanggal": "2026-08-15", "barang": "Roti Tawar Gandum", "qty": 3, "keterangan": "Gosong oven uji",
	}, nil)
	var rusak models.BarangRusak
	database.DB.Order("id desc").First(&rusak)
	record("tulis_barang_rusak", fmt.Sprintf("LULUS (#%d)", rusak.ID), "Ditolak (403)", "Qty=3 pcs (Gosong oven uji)")

	execAndAssert("tulis_hapus_barang_rusak", map[string]interface{}{"rusak_id": rusak.ID}, nil)
	record("tulis_hapus_barang_rusak", "LULUS", "Ditolak (403)", "Catatan afkir dihapus")

	// 15-16. PECAH BARANG: catat & hapus (Kertas Perak Utuh #10 -> Kertas Perak 12x12 #11)
	stokAsal0 := getBahanStokDB(t, 10)
	stokHasil0 := getBahanStokDB(t, 11)
	execAndAssert("tulis_pecah_barang", map[string]interface{}{
		"tanggal": "2026-08-15", "bahan_asal": "Kertas Perak Utuh", "qty_asal": 1,
		"hasil":      []interface{}{map[string]interface{}{"bahan_hasil": "Kertas Perak 12x12", "qty_hasil": 20}},
		"keterangan": "Potong kertas uji",
	}, nil)
	stokAsal1 := getBahanStokDB(t, 10)
	stokHasil1 := getBahanStokDB(t, 11)
	if math.Abs((stokAsal0-stokAsal1)-1) > 0.01 || math.Abs((stokHasil1-stokHasil0)-20) > 0.01 {
		t.Fatalf("pecah barang stok salah: asal %v->%v, hasil %v->%v", stokAsal0, stokAsal1, stokHasil0, stokHasil1)
	}
	var pecah models.KonversiBahan
	database.DB.Order("id desc").First(&pecah)
	record("tulis_pecah_barang", fmt.Sprintf("LULUS (#%d)", pecah.ID), "Ditolak (403)", fmt.Sprintf("Asal %s→%s, Hasil %s→%s", FormatAngka(stokAsal0), FormatAngka(stokAsal1), FormatAngka(stokHasil0), FormatAngka(stokHasil1)))

	execAndAssert("tulis_hapus_pecah_barang", map[string]interface{}{"pecah_id": pecah.ID}, nil)
	stokAsal2 := getBahanStokDB(t, 10)
	stokHasil2 := getBahanStokDB(t, 11)
	if math.Abs(stokAsal2-stokAsal0) > 0.01 || math.Abs(stokHasil2-stokHasil0) > 0.01 {
		t.Fatalf("hapus pecah barang harus kembalikan stok!")
	}
	record("tulis_hapus_pecah_barang", "LULUS", "Ditolak (403)", fmt.Sprintf("Stok kembali: Asal=%s, Hasil=%s", FormatAngka(stokAsal2), FormatAngka(stokHasil2)))

	// 17. STOCK OPNAME (satuan favorit Sak! Pratinjau wajib memuat Stok Sistem, Stok Fisik, Selisih!)
	stokOp0 := getBahanStokDB(t, 1)
	execAndAssert("tulis_opname", map[string]interface{}{
		"bahan": "Tepung Terigu Cakra", "stok_fisik": 2, "satuan": "Sak", "keterangan": "Sidak uji 2 sak",
	}, func(prev AsistenResponse) {
		if !strings.Contains(prev.Pesan, "Stok Sistem") || !strings.Contains(prev.Pesan, "Stok Fisik") || !strings.Contains(prev.Pesan, "Selisih") {
			t.Fatalf("pratinjau opname wajib tampilkan Stok Sistem, Stok Fisik, dan Selisih: %s", prev.Pesan)
		}
	})
	stokOp1 := getBahanStokDB(t, 1)
	if math.Abs(stokOp1-50000) > 0.01 {
		t.Fatalf("opname 2 Sak harus jadi 50000 gr, dapat %v", stokOp1)
	}
	record("tulis_opname", "LULUS", "Ditolak (403)", fmt.Sprintf("Stok: %s → %s gr (2 Sak); pratinjau tampilkan Sistem/Fisik/Selisih", FormatAngka(stokOp0), FormatAngka(stokOp1)))

	// 18. TAMBAH SATUAN & 19. SATUAN FAVORIT
	execAndAssert("tulis_tambah_satuan", map[string]interface{}{
		"bahan": "Gula", "nama_satuan": "Kg", "nilai_konversi": 1000,
	}, nil)
	record("tulis_tambah_satuan", "LULUS", "Ditolak (403)", "Gula: 1 Kg = 1.000 gr")

	execAndAssert("tulis_satuan_favorit", map[string]interface{}{
		"bahan": "Gula", "satuan_terpilih": "Kg",
	}, nil)
	var gula models.Bahan
	database.DB.First(&gula, 2)
	if gula.SatuanTerpilih != "Kg" {
		t.Fatalf("satuan favorit Gula seharusnya Kg, dapat %s", gula.SatuanTerpilih)
	}
	record("tulis_satuan_favorit", "LULUS", "Ditolak (403)", "Gula satuan_terpilih = Kg")

	// 20-21. MASTER TOKO: tambah & ubah
	execAndAssert("tulis_tambah_toko", map[string]interface{}{
		"nama_toko": "Toko Uji Asisten", "alamat": "Jl. Mawar 10", "no_telp": "081234567890", "siklus": "Harian",
	}, nil)
	var tokoNew models.Toko
	database.DB.Order("id desc").First(&tokoNew)
	record("tulis_tambah_toko", fmt.Sprintf("LULUS (#%d)", tokoNew.ID), "Ditolak (403)", tokoNew.NamaToko)

	execAndAssert("tulis_ubah_toko", map[string]interface{}{
		"toko": "Toko Uji Asisten", "alamat": "Jl. Melati 99",
	}, nil)
	database.DB.First(&tokoNew, tokoNew.ID)
	if tokoNew.Alamat != "Jl. Melati 99" {
		t.Fatalf("ubah toko alamat gagal: %s", tokoNew.Alamat)
	}
	record("tulis_ubah_toko", "LULUS", "Ditolak (403)", "Alamat → Jl. Melati 99")

	// 22-23. MASTER BARANG: tambah & ubah
	execAndAssert("tulis_tambah_barang", map[string]interface{}{
		"nama_barang": "Roti Uji Asisten", "harga_default": 15000, "masa_simpan": 3,
	}, nil)
	var brgNew models.Barang
	database.DB.Order("id desc").First(&brgNew)
	record("tulis_tambah_barang", fmt.Sprintf("LULUS (#%d)", brgNew.ID), "Ditolak (403)", fmt.Sprintf("%s (%s)", brgNew.NamaBarang, FormatRupiah(brgNew.HargaDefault)))

	execAndAssert("tulis_ubah_barang", map[string]interface{}{
		"barang": "Roti Uji Asisten", "harga_default": 16500,
	}, nil)
	database.DB.First(&brgNew, brgNew.ID)
	if brgNew.HargaDefault != 16500 {
		t.Fatalf("ubah barang gagal: %v", brgNew.HargaDefault)
	}
	record("tulis_ubah_barang", "LULUS", "Ditolak (403)", "Harga → Rp 16.500")

	// 24-25. MASTER BAHAN: tambah & ubah
	execAndAssert("tulis_tambah_bahan", map[string]interface{}{
		"nama_bahan": "Cokelat Bubuk Uji", "satuan": "gr", "batas_minimum": 500, "harga_saat_ini": 80,
	}, nil)
	var bhNew models.Bahan
	database.DB.Order("id desc").First(&bhNew)
	record("tulis_tambah_bahan", fmt.Sprintf("LULUS (#%d)", bhNew.ID), "Ditolak (403)", bhNew.NamaBahan)

	execAndAssert("tulis_ubah_bahan", map[string]interface{}{
		"bahan": "Cokelat Bubuk Uji", "harga_saat_ini": 95,
	}, nil)
	database.DB.First(&bhNew, bhNew.ID)
	if bhNew.HargaSaatIni != 95 {
		t.Fatalf("ubah bahan gagal: %v", bhNew.HargaSaatIni)
	}
	record("tulis_ubah_bahan", "LULUS", "Ditolak (403)", "Harga → Rp 95/gr")

	// 26. PULIHKAN DARI TONG SAMPAH (ambil 1 item toko/barang/bahan dari tong sampah)
	var trashToko models.Toko
	if err := database.DB.Unscoped().Where("deleted_at IS NOT NULL").First(&trashToko).Error; err != nil {
		t.Fatalf("tidak ada toko di tong sampah: %v", err)
	}
	execAndAssert("tulis_pulihkan_sampah", map[string]interface{}{
		"type": "toko", "id": trashToko.ID,
	}, nil)
	var restoredToko models.Toko
	if err := database.DB.First(&restoredToko, trashToko.ID).Error; err != nil {
		t.Fatalf("toko tidak berhasil dipulihkan dari sampah: %v", err)
	}
	record("tulis_pulihkan_sampah", "LULUS", "Ditolak (403)", fmt.Sprintf("Toko #%d (%s) dipulihkan", restoredToko.ID, restoredToko.NamaToko))

	// 27. SIMPAN SNAPSHOT ASET
	execAndAssert("tulis_snapshot_aset", map[string]interface{}{
		"bulan": "2026-08-31",
	}, nil)
	var snap models.AsetSnapshot
	if err := database.DB.Where("bulan = ?", "2026-08-31").First(&snap).Error; err != nil {
		t.Fatalf("snapshot aset tidak tersimpan: %v", err)
	}
	record("tulis_snapshot_aset", "LULUS", "Ditolak (403)", fmt.Sprintf("Aset Bersih %s", FormatRupiah(snap.AsetBersih)))

	if outPath := os.Getenv("OUT_REPORT"); outPath != "" {
		header := fmt.Sprintf("# Uji Aksi Tulis Lainnya (Tahap 4)\n\nTanggal uji: %s\n\n> Uji D4a tambahan (pesanan & pembelian tanpa isian wajib/tanggal): LULUS (memunculkan status `draf`, tidak membuat pratinjau).\n\n", time.Now().Format("2006-01-02 15:04:05"))
		footer := fmt.Sprintf("\n---\n**Ringkasan**: Seluruh **%d/%d** aksi tulis Kelompok B (pesanan, pembelian, produksi, rusak, pecah barang, opname, satuan favorit, master tambah/ubah, tambah satuan, pulihkan sampah, snapshot aset) **LULUS 100%%** (uji sukses, uji tolak izin, dan verifikasi stok satuan dasar).\n", no, no)
		_ = os.WriteFile(outPath, []byte(header+strings.Join(rows, "\n")+footer), 0644)
	}
}
