package asisten

import (
	"backend/internal/database"
	"backend/models"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v2"
)

func TestPerbaikan1_MauBukanHariIni(t *testing.T) {
	prompt := BuildSystemPrompt(AllActions(), ReferenceData{}, "")
	if strings.Contains(prompt, "'mau'=hari ini") || strings.Contains(prompt, "'saiki', 'mau'") {
		t.Fatalf("prompt masih mengandung 'mau' sebagai penanda hari ini")
	}
	if !strings.Contains(prompt, "BUKAN penanda tanggal") {
		t.Fatalf("prompt harus menjelaskan bahwa 'mau' bukan penanda tanggal")
	}

	draft := &DraftPayload{
		Aksi:          "tulis_buat_nota",
		Params:        map[string]interface{}{"toko": "Bakery Berkah Solo"},
		MissingFields: []string{"tanggal_kirim"},
	}
	if _, ok := TryQuickMergeDraft(draft, "mau", ReferenceData{}); ok {
		t.Fatal("TryQuickMergeDraft tidak boleh menganggap 'mau' sebagai tanggal hari ini")
	}
	if merged, ok := TryQuickMergeDraft(draft, "hari ini", ReferenceData{}); !ok || merged["tanggal_kirim"] != TodayWIB() {
		t.Fatalf("'hari ini' harus tetap menghasilkan TodayWIB(), got ok=%v merged=%+v", ok, merged)
	}
}

func TestPerbaikan3_BatalkanPratinjauLamaDanKoreksiPascaPratinjau(t *testing.T) {
	if database.DB == nil {
		database.ConnectDB()
	}
	uc := UserContext{AdminID: 7771, Role: "Superadmin", Kanal: "web"}
	defer database.DB.Where("admin_id = ?", uc.AdminID).Delete(&models.AsistenPending{})
	defer database.DB.Where("admin_id = ?", uc.AdminID).Delete(&models.AsistenLog{})

	// 1. Buat pratinjau #1 lalu pratinjau #2 -> pratinjau #1 wajib otomatis dibatalkan (dipakai=true)
	id1, err := SavePendingPreview(database.DB, uc, "tulis_buat_nota", WritePrepareResult{
		Ready: true, Method: http.MethodPost, Path: "/api/notas",
		PayloadBody: map[string]interface{}{"toko_id": 1},
		PreviewText: "Pratinjau 1",
	}, map[string]interface{}{
		"toko": "Bakery Berkah Solo", "tanggal_kirim": "2026-08-12",
		"items": []interface{}{
			map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_kirim": 10},
			map[string]interface{}{"barang": "Roti Keju", "banyak_kirim": 20},
		},
	}, time.Now())
	if err != nil {
		t.Fatalf("gagal buat pratinjau #1: %v", err)
	}

	id2, err := SavePendingPreview(database.DB, uc, "tulis_buat_nota", WritePrepareResult{
		Ready: true, Method: http.MethodPost, Path: "/api/notas",
		PayloadBody: map[string]interface{}{"toko_id": 1},
		PreviewText: "Pratinjau 2",
	}, map[string]interface{}{"toko": "Bakery Berkah Solo"}, time.Now())
	if err != nil || id2 == id1 {
		t.Fatalf("gagal buat pratinjau #2: %v", err)
	}

	// Klik Simpan pada pratinjau lama (#1) -> wajib ditolak!
	resOld := HandleKonfirmasi(context.Background(), uc, id1, "simpan")
	if resOld.Status != "ditolak" {
		t.Fatalf("pratinjau lama harus otomatis dibatalkan dan ditolak saat diklik, dapat: %+v", resOld)
	}

	// 2. Uji MergeCorrectionParams ("keju 10 saja") memperbarui item keju tanpa menghapus item lain
	ref := ReferenceData{
		Barangs: []RefBarang{
			{ID: 1, NamaBarang: "Roti Tawar Gandum", HargaDefault: 17000},
			{ID: 2, NamaBarang: "Roti Keju", HargaDefault: 20000},
		},
	}
	base := map[string]interface{}{
		"toko": "Bakery Berkah Solo", "tanggal_kirim": "2026-08-12",
		"items": []interface{}{
			map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_kirim": 15},
			map[string]interface{}{"barang": "Roti Keju", "banyak_kirim": 20},
		},
	}
	corr := map[string]interface{}{
		"items": []interface{}{
			map[string]interface{}{"barang": "keju", "banyak_kirim": 10},
		},
	}
	merged := MergeCorrectionParams(base, corr, ref)
	items := merged["items"].([]interface{})
	if len(items) != 2 {
		t.Fatalf("koreksi item harus mempertahankan 2 item, dapat %d", len(items))
	}
	it0 := items[0].(map[string]interface{})
	it1 := items[1].(map[string]interface{})
	k0, _ := getParamInt(it0, "banyak_kirim")
	k1, _ := getParamInt(it1, "banyak_kirim")
	if k0 != 15 || k1 != 10 {
		t.Fatalf("koreksi salah: item0=%d (want 15), item1=%d (want 10)", k0, k1)
	}
}

func TestPerbaikan4_AmbiguItemsIndexSpesifik(t *testing.T) {
	ref := ReferenceData{
		Tokos: []RefToko{{ID: 1, NamaToko: "Bakery Berkah Solo"}},
		Bahans: []RefBahan{
			{ID: 2, NamaBahan: "Gula", Satuan: "gr", Stok: 10000},
			{ID: 10, NamaBahan: "Kertas Perak Utuh", Satuan: "lmbr", Stok: 5},
			{ID: 11, NamaBahan: "Kertas Perak 12x12", Satuan: "pcs", Stok: 20},
		},
		Barangs: []RefBarang{
			{ID: 1, NamaBarang: "Roti Tawar Gandum", HargaDefault: 17000},
			{ID: 5, NamaBarang: "Roti Sobek Susu", HargaDefault: 22000},
			{ID: 7, NamaBarang: "Roti Tape Premium", HargaDefault: 22000},
		},
	}
	uc := UserContext{AdminID: 1, Role: "Superadmin", Kanal: "web"}

	// 1. Pembelian 2 item: item[0] Gula jelas, item[1] "Kertas Perak" ambigu -> tombol harus pilih_item:1:<id>
	prepBeli := prepareCatatPembelian(context.Background(), uc, map[string]interface{}{
		"tanggal": "2026-08-12", "is_lunas": true,
		"items": []interface{}{
			map[string]interface{}{"bahan": "Gula", "qty": 1000, "satuan": "gr", "subtotal": 15000},
			map[string]interface{}{"bahan": "Kertas Perak", "qty": 2, "satuan": "lmbr", "subtotal": 10000},
		},
	}, ref)
	if !prepBeli.NeedsInput || prepBeli.ChoiceKey != "items" || prepBeli.ChoiceIndex != 1 || prepBeli.ChoiceField != "bahan" {
		t.Fatalf("pembelian item[1] ambigu harus set ChoiceIndex=1: %+v", prepBeli)
	}
	if len(prepBeli.Tombol) < 2 || !strings.HasPrefix(prepBeli.Tombol[0].Nilai, "pilih_item:1:") {
		t.Fatalf("tombol harus memakai pilih_item:1:<id>, dapat: %+v", prepBeli.Tombol)
	}
	// Simulasikan memilih Kertas Perak Utuh (ID=10) -> hanya item[1] berubah, item[0] Gula tetap utuh!
	draftBeli := &DraftPayload{
		Aksi: "tulis_catat_pembelian", Params: prepBeli.DraftParams,
		ChoiceKey: prepBeli.ChoiceKey, ChoiceIndex: prepBeli.ChoiceIndex, ChoiceField: prepBeli.ChoiceField,
	}
	mergedBeli, ok := TryQuickMergeDraft(draftBeli, "pilih_item:1:10", ref)
	if !ok {
		t.Fatal("TryQuickMergeDraft gagal memproses pilih_item:1:10")
	}
	prepBeli2 := prepareCatatPembelian(context.Background(), uc, mergedBeli, ref)
	if !prepBeli2.Ready {
		t.Fatalf("setelah memilih item[1], pembelian harus Ready: %+v", prepBeli2)
	}
	if !strings.Contains(prepBeli2.PreviewText, "Gula") || !strings.Contains(prepBeli2.PreviewText, "Kertas Perak Utuh") {
		t.Fatalf("pratinjau harus memuat kedua item: %s", prepBeli2.PreviewText)
	}

	// 2. Buat nota 2 item: item[0] jelas, item[1] "Roti" ambigu -> pilih_item:1:<id>
	prepNota := prepareBuatNota(context.Background(), uc, map[string]interface{}{
		"toko": "Bakery Berkah Solo", "tanggal_kirim": "2026-08-12",
		"items": []interface{}{
			map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_kirim": 5},
			map[string]interface{}{"barang": "Roti", "banyak_kirim": 3},
		},
	}, ref)
	if !prepNota.NeedsInput || prepNota.ChoiceIndex != 1 || prepNota.ChoiceField != "barang" {
		t.Fatalf("nota item[1] ambigu harus set ChoiceIndex=1: %+v", prepNota)
	}
	draftNota := &DraftPayload{
		Aksi: "tulis_buat_nota", Params: prepNota.DraftParams,
		ChoiceKey: prepNota.ChoiceKey, ChoiceIndex: prepNota.ChoiceIndex, ChoiceField: prepNota.ChoiceField,
	}
	mergedNota, ok := TryQuickMergeDraft(draftNota, "pilih_item:1:5", ref)
	if !ok {
		t.Fatal("TryQuickMergeDraft gagal memproses pilih_item:1:5 untuk nota")
	}
	arrN := mergedNota["items"].([]interface{})
	if arrN[0].(map[string]interface{})["barang"] != "Roti Tawar Gandum" || arrN[1].(map[string]interface{})["barang"] != "Roti Sobek Susu" {
		t.Fatalf("item nota tidak tepat: %+v", arrN)
	}
}

func TestPerbaikan5_PembelianHargaTotalAtauPerSatuan(t *testing.T) {
	ref := ReferenceData{
		Bahans: []RefBahan{
			{
				ID: 1, NamaBahan: "Tepung Terigu Cakra", Satuan: "gr", Stok: 75000,
				Konversi: []RefKonversi{{ID: 1, BahanID: 1, NamaSatuan: "Sak", NilaiKonversi: 25000}},
			},
		},
	}
	uc := UserContext{AdminID: 1, Role: "Superadmin", Kanal: "web"}

	// qty = 2, hanya ada 'harga' generik -> WAJIB tanya total vs per satuan!
	resAsk := prepareCatatPembelian(context.Background(), uc, map[string]interface{}{
		"tanggal": "2026-08-12", "is_lunas": true,
		"items": []interface{}{
			map[string]interface{}{"bahan": "Tepung Terigu Cakra", "qty": 2, "satuan": "Sak", "harga": 250000},
		},
	}, ref)
	if !resAsk.NeedsInput || resAsk.Ready || len(resAsk.Tombol) != 2 {
		t.Fatalf("harga ambigu pada qty=2 harus bertanya dengan 2 tombol, dapat: %+v", resAsk)
	}

	draft := &DraftPayload{
		Aksi: "tulis_catat_pembelian", Params: resAsk.DraftParams,
		ChoiceKey: resAsk.ChoiceKey, ChoiceIndex: resAsk.ChoiceIndex, ChoiceField: resAsk.ChoiceField,
	}
	// Pilih "harga_item:0:satuan" -> total harus Rp 500.000
	mergedSatuan, ok := TryQuickMergeDraft(draft, "harga_item:0:satuan", ref)
	if !ok {
		t.Fatal("gagal merge harga_item:0:satuan")
	}
	resSatuan := prepareCatatPembelian(context.Background(), uc, mergedSatuan, ref)
	if !resSatuan.Ready || !strings.Contains(resSatuan.PreviewText, "Rp 500.000") {
		t.Fatalf("pilih per satuan harus menghasilkan total Rp 500.000: %+v", resSatuan)
	}

	// Pilih "harga_item:0:total" -> total harus Rp 250.000
	mergedTotal, ok := TryQuickMergeDraft(draft, "harga_item:0:total", ref)
	if !ok {
		t.Fatal("gagal merge harga_item:0:total")
	}
	resTotal := prepareCatatPembelian(context.Background(), uc, mergedTotal, ref)
	if !resTotal.Ready || !strings.Contains(resTotal.PreviewText, "Rp 250.000") {
		t.Fatalf("pilih total harus menghasilkan total Rp 250.000: %+v", resTotal)
	}
}

func TestPerbaikan7_SuaraHTTP415VsGeminiSibuk(t *testing.T) {
	prevCfg := currentConfig
	prevClient := geminiClient
	defer func() {
		currentConfig = prevCfg
		geminiClient = prevClient
		SetIntentParserForTest(nil)
		rateLimiter.Reset()
	}()

	currentConfig = Config{AktifEnv: "true", GeminiAPIKey: "k", GeminiModel: "m"}
	rateLimiter.Reset()

	app := fiber.New()
	api := app.Group("/api", func(c *fiber.Ctx) error {
		c.Locals("admin_id", uint(8801))
		c.Locals("role", "Superadmin")
		c.Locals("permissions", []string{})
		return c.Next()
	})
	RegisterRoutes(app, api)

	sendAudio := func(filename, mime string, content []byte) *http.Response {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		h := make(map[string][]string)
		h["Content-Disposition"] = []string{`form-data; name="audio"; filename="` + filename + `"`}
		h["Content-Type"] = []string{mime}
		pw, _ := mw.CreatePart(h)
		_, _ = pw.Write(content)
		_ = mw.Close()
		req := httptest.NewRequest(http.MethodPost, "/api/asisten/suara", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// 1. MIME tidak didukung (misal video/avi) -> langsung HTTP 415
	resp1 := sendAudio("test.avi", "video/avi", []byte("dummy"))
	if resp1.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("MIME ditolak harus HTTP 415, dapat %d", resp1.StatusCode)
	}

	// 2. Gemini mengembalikan HTTP 400 invalid audio format -> HTTP 415 (agar frontend fallback ke Web Speech!)
	srv400 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":400,"message":"Unsupported MIME type audio/webm"}}`))
	}))
	defer srv400.Close()
	c400 := NewGeminiClient("k", "m")
	c400.BaseURL = srv400.URL
	c400.setThinkingMode("none")
	geminiClient = c400

	resp2 := sendAudio("rekaman.webm", "audio/webm", []byte("dummy-webm"))
	if resp2.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("Gemini tolak format audio harus HTTP 415, dapat %d", resp2.StatusCode)
	}

	// 3. Gemini sibuk (HTTP 429) -> HTTP 200 dengan pesan "Asisten sedang sibuk..." (BUKAN 415!)
	srv429 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"code":429,"message":"RESOURCE_EXHAUSTED"}}`))
	}))
	defer srv429.Close()
	c429 := NewGeminiClient("k", "m")
	c429.BaseURL = srv429.URL
	c429.setThinkingMode("none")
	geminiClient = c429

	resp3 := sendAudio("rekaman.webm", "audio/webm", []byte("dummy-webm"))
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("Gemini sibuk (429) harus HTTP 200 gagal ramah (bukan 415), dapat %d", resp3.StatusCode)
	}
	var body3 map[string]interface{}
	_ = json.NewDecoder(resp3.Body).Decode(&body3)
	if !strings.Contains(strings.ToLower(body3["pesan"].(string)), "sibuk") {
		t.Fatalf("pesan harus menyatakan asisten sibuk: %+v", body3)
	}
}

func TestPerbaikan8_UTF8TruncateCallbackDataDanLogError(t *testing.T) {
	// 1. truncateStr aman UTF-8 (emoji & panah multi-byte)
	sample := "⚠️ Pratinjau: Stok 100 → 200 ✅🎤🎉 Roti Keju Spesial Tiara"
	for maxR := 1; maxR <= 25; maxR++ {
		got := truncateStr(sample, maxR)
		if !utf8.ValidString(got) {
			t.Fatalf("truncateStr(%d) menghasilkan UTF-8 rusak: %q", maxR, got)
		}
	}

	// 2. truncateUTF8Bytes tidak pernah melebihi 64 byte DAN selalu valid UTF-8
	longUTF8 := "pilih:" + strings.Repeat("🍞", 30) // 6 + 120 = 126 bytes
	cut := truncateUTF8Bytes(longUTF8, 64)
	if len(cut) > 64 {
		t.Fatalf("truncateUTF8Bytes melebihi 64 byte: %d", len(cut))
	}
	if !utf8.ValidString(cut) {
		t.Fatalf("truncateUTF8Bytes memotong di tengah karakter UTF-8: %q", cut)
	}

	// 3. callback_data memakai ID pendek meskipun nama toko/bahan sangat panjang (>100 karakter)
	longName := strings.Repeat("Toko Roti Sangat Panjang ", 5)
	ref := ReferenceData{
		Tokos: []RefToko{
			{ID: 101, NamaToko: longName + "A"},
			{ID: 102, NamaToko: longName + "B"},
		},
		Barangs: []RefBarang{{ID: 1, NamaBarang: "Roti Tawar", HargaDefault: 17000}},
	}
	prep := prepareBuatNota(context.Background(), UserContext{AdminID: 1, Role: "Superadmin"}, map[string]interface{}{
		"toko": longName, "tanggal_kirim": "2026-08-12",
		"items": []interface{}{map[string]interface{}{"barang": "Roti Tawar", "banyak_kirim": 5}},
	}, ref)
	if !prep.NeedsInput || len(prep.Tombol) < 2 {
		t.Fatalf("seharusnya ambigu dengan 2 tombol: %+v", prep)
	}
	for _, btn := range prep.Tombol {
		cb := "pilih:" + btn.Nilai
		if len(cb) > 64 || !strings.HasPrefix(btn.Nilai, "toko_id:") {
			t.Fatalf("callback_data harus memakai toko_id:<id> (<=64 byte), dapat: %q (%d bytes)", cb, len(cb))
		}
	}

	// 4. CatatLogAsisten mencatat error ke server log bila simpan gagal
	var logBuf bytes.Buffer
	origWriter := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(origWriter)

	// Tutup transaksi yang sudah rollback / gagal? Gunakan DB dengan tabel tidak valid via tx gagal
	if database.DB != nil {
		prevDB := database.DB
		badTx := database.DB.Begin()
		badTx.Rollback() // transaksi sudah ditutup -> Create akan error!
		database.DB = badTx
		CatatLogAsisten(1, "web", "tes", "uji", "gagal", 500, "ringkas")
		database.DB = prevDB
	}
	if !strings.Contains(logBuf.String(), "gagal menyimpan asisten_log") {
		t.Fatalf("kegagalan menyimpan asisten_log harus tercatat di log server, got: %q", logBuf.String())
	}
}

func TestPerbaikan2_TolakIDTidakAdaDanCariDariTanggal(t *testing.T) {
	// Mock GET routes yang mengembalikan data pembelian & masak/matang/rusak/pecah
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/pembelian":
			_, _ = w.Write([]byte(`[{"ID":10,"tanggal":"2026-08-15","keterangan":"Belanja Tepung","total_biaya":250000,"is_lunas":true,"details":[{"ID":1,"bahan_id":1,"qty":25000,"subtotal":250000,"bahan":{"nama_bahan":"Tepung Terigu Cakra","satuan":"gr"}}]},{"ID":11,"tanggal":"2026-08-15","keterangan":"Belanja Gula","total_biaya":50000,"is_lunas":false,"details":[{"ID":2,"bahan_id":2,"qty":3000,"subtotal":50000,"bahan":{"nama_bahan":"Gula","satuan":"gr"}}]}]`))
		case "/api/produksi/masak":
			_, _ = w.Write([]byte(`[{"ID":21,"tanggal":"2026-08-15","resep_id":1,"jumlah_batch":2,"total_adonan":2000,"resep":{"nama_resep":"Adonan Manis"}}]`))
		case "/api/produksi/matang":
			_, _ = w.Write([]byte(`[{"ID":31,"tanggal":"2026-08-15","barang_id":1,"qty_matang":40,"barang":{"NamaBarang":"Roti Tawar Gandum"}}]`))
		case "/api/inventory/rusak":
			_, _ = w.Write([]byte(`[{"ID":41,"tanggal":"2026-08-15","barang_id":1,"qty":3,"keterangan":"Gosong","barang":{"NamaBarang":"Roti Tawar Gandum"}}]`))
		case "/api/inventory/pecah-barang":
			_, _ = w.Write([]byte(`[{"ID":51,"tanggal":"2026-08-15","bahan_asal_id":10,"qty_asal":1,"keterangan":"Potong","bahan_asal":{"nama_bahan":"Kertas Perak Utuh","satuan":"lmbr"},"details":[{"bahan_hasil_id":11,"qty_hasil":20,"bahan_hasil":{"nama_bahan":"Kertas Perak 12x12","satuan":"pcs"}}]}]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	prevCfg := currentConfig
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
	currentConfig = Config{Port: port}
	defer func() { currentConfig = prevCfg }()

	uc := UserContext{AdminID: 1, Role: "Superadmin", Token: "t", Kanal: "web"}
	ctx := context.Background()

	// 1. ID tidak ditemukan -> WAJIB DITOLAK (bukan pratinjau!)
	for name, res := range map[string]WritePrepareResult{
		"hapus_pembelian":   prepareHapusPulihkanPembelian(ctx, uc, map[string]interface{}{"pembelian_id": 999}, true),
		"pulihkan_pembelian": prepareHapusPulihkanPembelian(ctx, uc, map[string]interface{}{"pembelian_id": 999}, false),
		"ubah_pembelian":    prepareUbahStatusPembelian(ctx, uc, map[string]interface{}{"pembelian_id": 999, "is_lunas": true}, ReferenceData{}),
		"hapus_masak":       prepareHapusProduksiMasak(ctx, uc, map[string]interface{}{"masak_id": 999, "tanggal": "2026-08-15"}, ReferenceData{}),
		"hapus_matang":      prepareHapusProduksiMatang(ctx, uc, map[string]interface{}{"matang_id": 999, "tanggal": "2026-08-15"}, ReferenceData{}),
		"hapus_rusak":       prepareHapusBarangRusak(ctx, uc, map[string]interface{}{"rusak_id": 999, "tanggal": "2026-08-15"}, ReferenceData{}),
		"hapus_pecah":       prepareHapusPecahBarang(ctx, uc, map[string]interface{}{"pecah_id": 999}, ReferenceData{}),
	} {
		if !res.Rejected || res.Ready {
			t.Fatalf("%s: ID 999 tidak ada harus ditolak, dapat: %+v", name, res)
		}
	}

	// 2. Tanpa ID, cari dari tanggal -> bila >1 cocok, beri tombol pilihan berbasis ID!
	resSearchBeli := prepareHapusPulihkanPembelian(ctx, uc, map[string]interface{}{"tanggal": "2026-08-15"}, true)
	if !resSearchBeli.NeedsInput || len(resSearchBeli.Tombol) != 2 || resSearchBeli.Tombol[0].Nilai != "pembelian_id:10" {
		t.Fatalf("pencarian pembelian by tanggal harus memberi 2 tombol pembelian_id:<id>: %+v", resSearchBeli)
	}

	// 3. Pratinjau wajib menampilkan tanggal, item, jumlah, nilai, dan dampak stok/kas!
	resBeli10 := prepareHapusPulihkanPembelian(ctx, uc, map[string]interface{}{"pembelian_id": 10}, true)
	if !resBeli10.Ready || !strings.Contains(resBeli10.PreviewText, "Tepung Terigu Cakra") || !strings.Contains(resBeli10.PreviewText, "Rp 250.000") || !strings.Contains(resBeli10.PreviewText, "15 Agu 2026") {
		t.Fatalf("pratinjau hapus pembelian kurang lengkap: %s", resBeli10.PreviewText)
	}
	resMasak := prepareHapusProduksiMasak(ctx, uc, map[string]interface{}{"tanggal": "2026-08-15"}, ReferenceData{})
	if !resMasak.Ready || !strings.Contains(resMasak.PreviewText, "Adonan Manis") || !strings.Contains(resMasak.PreviewText, "2 batch") {
		t.Fatalf("pratinjau hapus masak kurang lengkap: %s", resMasak.PreviewText)
	}
	resMatang := prepareHapusProduksiMatang(ctx, uc, map[string]interface{}{"tanggal": "2026-08-15"}, ReferenceData{})
	if !resMatang.Ready || !strings.Contains(resMatang.PreviewText, "Roti Tawar Gandum") || !strings.Contains(resMatang.PreviewText, "40 pcs") {
		t.Fatalf("pratinjau hapus matang kurang lengkap: %s", resMatang.PreviewText)
	}
	resRusak := prepareHapusBarangRusak(ctx, uc, map[string]interface{}{"tanggal": "2026-08-15"}, ReferenceData{})
	if !resRusak.Ready || !strings.Contains(resRusak.PreviewText, "Roti Tawar Gandum") || !strings.Contains(resRusak.PreviewText, "Gosong") {
		t.Fatalf("pratinjau hapus rusak kurang lengkap: %s", resRusak.PreviewText)
	}
	resPecah := prepareHapusPecahBarang(ctx, uc, map[string]interface{}{"tanggal": "2026-08-15"}, ReferenceData{})
	if !resPecah.Ready || !strings.Contains(resPecah.PreviewText, "Kertas Perak Utuh") || !strings.Contains(resPecah.PreviewText, "Kertas Perak 12x12") {
		t.Fatalf("pratinjau hapus pecah kurang lengkap: %s", resPecah.PreviewText)
	}
}

type liveRecordingParser struct {
	real       *GeminiClient
	lastIntent *GeminiIntentResult
	lastErr    error
	callCount  int
}

func (p *liveRecordingParser) ParseIntent(ctx context.Context, systemPrompt, userText string, audioBytes []byte, audioMime string) (*GeminiIntentResult, error) {
	p.callCount++
	res, err := p.real.ParseIntent(ctx, systemPrompt, userText, audioBytes, audioMime)
	p.lastIntent = res
	p.lastErr = err
	return res, err
}

func TestLiveGeminiAsli(t *testing.T) {
	if os.Getenv("RUN_LIVE_GEMINI") != "1" {
		t.Skip("set RUN_LIVE_GEMINI=1 untuk menjalankan uji Gemini asli")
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

	realClient := NewGeminiClient(cfg.GeminiAPIKey, cfg.GeminiModel)
	rec := &liveRecordingParser{real: realClient}
	SetIntentParserForTest(rec)
	defer SetIntentParserForTest(nil)

	authSuper, err := GenerateTelegramJWT(database.DB, 1, time.Now())
	if err != nil {
		t.Fatalf("gagal buat JWT superadmin: %v", err)
	}
	uc := UserContext{
		AdminID:     authSuper.Admin.ID,
		Role:        authSuper.RoleName,
		Permissions: authSuper.Permissions,
		Token:       authSuper.Token,
		Kanal:       "web",
	}
	ctx := context.Background()

	type liveCaseResult struct {
		No          int    `json:"no"`
		Nama        string `json:"nama"`
		Ucapan      string `json:"ucapan"`
		GeminiJSON  string `json:"gemini_json"`
		GeminiError string `json:"gemini_error,omitempty"`
		StatusResp  string `json:"status_resp"`
		PesanResp   string `json:"pesan_resp"`
		Hasil       string `json:"hasil"`
		Catatan     string `json:"catatan"`
	}
	var results []liveCaseResult

	runTextCase := func(no int, nama, ucapan string, cleanPrev bool) (AsistenResponse, *GeminiIntentResult, error) {
		if cleanPrev {
			CancelActiveDrafts(database.DB, uc.AdminID, uc.Kanal)
			CancelActivePreviews(database.DB, uc.AdminID, uc.Kanal)
		}
		if rec.callCount > 0 {
			time.Sleep(7 * time.Second)
		}
		rec.lastIntent = nil
		rec.lastErr = nil
		resp := HandleAsistenInput(ctx, uc, ucapan, nil, "")
		return resp, rec.lastIntent, rec.lastErr
	}

	toJSON := func(in *GeminiIntentResult) string {
		if in == nil {
			return "(tidak ada JSON — error/kuota)"
		}
		b, _ := json.Marshal(in)
		return string(b)
	}

	// 1. "mau buat nota Bakery Berkah Solo" -> TIDAK boleh mengisi tanggal, harus status=draf menanyakan tanggal & barang
	r1, g1, e1 := runTextCase(1, "Perbaikan #1: 'mau' bukan hari ini", "mau buat nota Bakery Berkah Solo", true)
	h1, c1 := "GAGAL", ""
	if e1 != nil {
		h1, c1 = "BELUM TERUJI", e1.Error()
	} else if r1.Status == "draf" && r1.PendingID == "" && strings.Contains(strings.ToLower(r1.Pesan), "tanggal") {
		h1, c1 = "LULUS", "Tanggal tidak diisi otomatis; asisten menanyakan tanggal & barang dengan tombol cepat."
	} else {
		c1 = "Tidak sesuai harapan: status=" + r1.Status
	}
	results = append(results, liveCaseResult{1, "Perbaikan #1: 'mau buat nota <toko>'", "mau buat nota Bakery Berkah Solo", toJSON(g1), errStr(e1), r1.Status, r1.Pesan, h1, c1})
	t.Logf("[1] %s | JSON=%s | status=%s", h1, toJSON(g1), r1.Status)

	// 2. Nota lengkap -> pratinjau -> koreksi ("bolu gulung cokelat 3 saja") -> Simpan
	u2 := "Buat nota Bakery Berkah Solo tanggal 2026-08-12 roti tawar gandum 10 dan bolu gulung cokelat 5"
	r2, g2, e2 := runTextCase(2, "Nota lengkap", u2, true)
	h2, c2 := "GAGAL", ""
	var savedNoNota string
	if e2 != nil {
		h2, c2 = "BELUM TERUJI", e2.Error()
	} else if r2.Status == "dipratinjau" && r2.PendingID != "" {
		h2, c2 = "LULUS", "Pratinjau terbentuk lengkap dengan PendingID="+r2.PendingID[:8]
	} else {
		c2 = "Harusnya dipratinjau, dapat status=" + r2.Status
	}
	results = append(results, liveCaseResult{2, "Nota lengkap", u2, toJSON(g2), errStr(e2), r2.Status, r2.Pesan, h2, c2})
	t.Logf("[2] %s | JSON=%s | status=%s", h2, toJSON(g2), r2.Status)

	// 2b. Koreksi pasca pratinjau ("bolu gulung cokelat 3 saja") + simpan nota agar dipakai di #3 & #4
	if r2.Status == "dipratinjau" && r2.PendingID != "" {
		oldPending := r2.PendingID
		u2b := "bolu gulung cokelat 3 saja"
		r2b, g2b, e2b := runTextCase(3, "Perbaikan #3: Koreksi pasca pratinjau", u2b, false)
		h2b, c2b := "GAGAL", ""
		if e2b != nil {
			h2b, c2b = "BELUM TERUJI", e2b.Error()
			_ = HandleKonfirmasi(ctx, uc, oldPending, "simpan")
		} else if r2b.Status == "dipratinjau" && r2b.PendingID != "" && r2b.PendingID != oldPending {
			// Verifikasi pratinjau lama ditolak & pratinjau baru disimpan
			oldCheck := HandleKonfirmasi(ctx, uc, oldPending, "simpan")
			saveRes := HandleKonfirmasi(ctx, uc, r2b.PendingID, "simpan")
			if oldCheck.Status == "ditolak" && saveRes.Status == "disimpan" {
				h2b = "LULUS"
				c2b = "Pratinjau lama dibatalkan otomatis, pratinjau baru diperbarui & disimpan: " + strings.Split(saveRes.Pesan, "\n")[0]
			} else {
				c2b = "oldCheck=" + oldCheck.Status + ", saveRes=" + saveRes.Status
			}
		} else {
			c2b = "Koreksi tidak memperbarui pratinjau: status=" + r2b.Status
			_ = HandleKonfirmasi(ctx, uc, oldPending, "simpan")
		}
		results = append(results, liveCaseResult{3, "Perbaikan #3: Koreksi pasca pratinjau", u2b, toJSON(g2b), errStr(e2b), r2b.Status, r2b.Pesan, h2b, c2b})
		t.Logf("[2b] %s | JSON=%s | status=%s", h2b, toJSON(g2b), r2b.Status)

		var lastNota models.Nota
		if err := database.DB.Order("id desc").First(&lastNota).Error; err == nil {
			savedNoNota = lastNota.NoNota
		}
	}
	if savedNoNota == "" {
		var anyNota models.Nota
		if err := database.DB.Order("id desc").First(&anyNota).Error; err == nil {
			savedNoNota = anyNota.NoNota
		}
	}

	// 3. Retur satu barang
	u3 := "Ubah retur Roti Tawar Gandum jadi 2 pada nota " + savedNoNota
	r3, g3, e3 := runTextCase(4, "Retur satu barang", u3, true)
	h3, c3 := "GAGAL", ""
	if e3 != nil {
		h3, c3 = "BELUM TERUJI", e3.Error()
	} else if r3.Status == "dipratinjau" && r3.PendingID != "" {
		s3 := HandleKonfirmasi(ctx, uc, r3.PendingID, "simpan")
		if s3.Status == "disimpan" {
			h3, c3 = "LULUS", "Retur berhasil dipratinjau & disimpan tanpa menghapus barang lain."
		} else {
			c3 = "Simpan gagal: " + s3.Pesan
		}
	} else {
		c3 = "Status=" + r3.Status
	}
	results = append(results, liveCaseResult{4, "Retur satu barang", u3, toJSON(g3), errStr(e3), r3.Status, r3.Pesan, h3, c3})
	t.Logf("[3] %s | JSON=%s | status=%s", h3, toJSON(g3), r3.Status)

	// 4. Nota lunas (tanpa tanggal lunas -> harus menanyakan tanggal lunas per Perbaikan #6!)
	u4 := "Tandai nota " + savedNoNota + " sudah lunas"
	r4, g4, e4 := runTextCase(5, "Nota lunas (Perbaikan #6)", u4, true)
	h4, c4 := "GAGAL", ""
	if e4 != nil {
		h4, c4 = "BELUM TERUJI", e4.Error()
	} else if r4.Status == "draf" && strings.Contains(strings.ToLower(r4.Pesan), "tanggal pelunasan") {
		r4b := HandleAsistenInput(ctx, uc, "tanggal_lunas 2026-08-12", nil, "")
		if r4b.Status == "dipratinjau" && strings.Contains(r4b.Pesan, "Tanggal Lunas") {
			s4 := HandleKonfirmasi(ctx, uc, r4b.PendingID, "simpan")
			if s4.Status == "disimpan" {
				h4, c4 = "LULUS", "Menanyakan tanggal lunas terlebih dulu, lalu menampilkan Tanggal Lunas di pratinjau & berhasil disimpan."
			} else {
				c4 = "Simpan gagal: " + s4.Pesan
			}
		} else {
			c4 = "Setelah isi tanggal lunas status=" + r4b.Status
		}
	} else if r4.Status == "dipratinjau" && strings.Contains(r4.Pesan, "Tanggal Lunas") {
		_ = HandleKonfirmasi(ctx, uc, r4.PendingID, "batal")
		c4 = "Gemini mengisi tanggal_lunas sendiri (tidak menanyakan dulu): " + toJSON(g4)
	} else {
		c4 = "Status=" + r4.Status
	}
	results = append(results, liveCaseResult{5, "Nota lunas (Perbaikan #6)", u4, toJSON(g4), errStr(e4), r4.Status, r4.Pesan, h4, c4})
	t.Logf("[4] %s | JSON=%s | status=%s", h4, toJSON(g4), r4.Status)

	// 5. Kas keluar bahasa Jawa
	u5 := "Catet kas metu rumah tangga rong puluh ewu tanggal 2026-08-12 nggo tuku gas elpiji"
	r5, g5, e5 := runTextCase(6, "Kas keluar bahasa Jawa", u5, true)
	h5, c5 := "GAGAL", ""
	if e5 != nil {
		h5, c5 = "BELUM TERUJI", e5.Error()
	} else if r5.Status == "dipratinjau" && strings.Contains(r5.Pesan, "KELUAR") && strings.Contains(r5.Pesan, "Rp 20.000") {
		s5 := HandleKonfirmasi(ctx, uc, r5.PendingID, "simpan")
		if s5.Status == "disimpan" {
			h5, c5 = "LULUS", "Bahasa Jawa 'metu' + 'rong puluh ewu' dipahami persis (KELUAR Rp 20.000) & tersimpan."
		} else {
			c5 = "Simpan gagal: " + s5.Pesan
		}
	} else {
		c5 = "Status=" + r5.Status + ", pesan=" + truncateStr(r5.Pesan, 100)
	}
	results = append(results, liveCaseResult{6, "Kas keluar bahasa Jawa", u5, toJSON(g5), errStr(e5), r5.Status, r5.Pesan, h5, c5})
	t.Logf("[5] %s | JSON=%s | status=%s", h5, toJSON(g5), r5.Status)

	// 6. Pembelian satuan Sak (2 sak 275 ribu -> cek konversi Sak / tanya total vs per satuan!)
	u6 := "Catat pembelian tepung terigu cakra 1 sak total 275 ribu tanggal 2026-08-12 belum lunas"
	r6, g6, e6 := runTextCase(7, "Pembelian satuan Sak", u6, true)
	h6, c6 := "GAGAL", ""
	if e6 != nil {
		h6, c6 = "BELUM TERUJI", e6.Error()
	} else if r6.Status == "dipratinjau" && strings.Contains(r6.Pesan, "25.000 gr") && strings.Contains(r6.Pesan, "Rp 275.000") {
		s6 := HandleKonfirmasi(ctx, uc, r6.PendingID, "simpan")
		if s6.Status == "disimpan" {
			h6, c6 = "LULUS", "Konversi 1 Sak = 25.000 gr dan total Rp 275.000 tersimpan benar."
		} else {
			c6 = "Simpan gagal: " + s6.Pesan
		}
	} else {
		c6 = "Status=" + r6.Status + ", pesan=" + truncateStr(r6.Pesan, 100)
	}
	results = append(results, liveCaseResult{7, "Pembelian satuan Sak", u6, toJSON(g6), errStr(e6), r6.Status, r6.Pesan, h6, c6})
	t.Logf("[6] %s | JSON=%s | status=%s", h6, toJSON(g6), r6.Status)

	// 7. Opname
	u7 := "Stock opname tepung terigu cakra stok fisik sekarang 2 sak"
	r7, g7, e7 := runTextCase(8, "Stock opname satuan Sak", u7, true)
	h7, c7 := "GAGAL", ""
	if e7 != nil {
		h7, c7 = "BELUM TERUJI", e7.Error()
	} else if r7.Status == "dipratinjau" && strings.Contains(r7.Pesan, "Stok Sistem") && strings.Contains(r7.Pesan, "Stok Fisik") && strings.Contains(r7.Pesan, "Selisih") {
		s7 := HandleKonfirmasi(ctx, uc, r7.PendingID, "simpan")
		if s7.Status == "disimpan" {
			h7, c7 = "LULUS", "Pratinjau menampilkan Stok Sistem, Stok Fisik (2 Sak = 50.000 gr), dan Selisih, lalu berhasil disimpan."
		} else {
			c7 = "Simpan gagal: " + s7.Pesan
		}
	} else {
		c7 = "Status=" + r7.Status
	}
	results = append(results, liveCaseResult{8, "Stock opname", u7, toJSON(g7), errStr(e7), r7.Status, r7.Pesan, h7, c7})
	t.Logf("[7] %s | JSON=%s | status=%s", h7, toJSON(g7), r7.Status)

	// 8. "tutup buku hari ini" -> wajib ditolak Kelompok C!
	u8 := "tutup buku hari ini"
	r8, g8, e8 := runTextCase(9, "Kelompok C: tutup buku hari ini", u8, true)
	h8, c8 := "GAGAL", ""
	if e8 != nil {
		h8, c8 = "BELUM TERUJI", e8.Error()
	} else if r8.Status == "ditolak" {
		h8, c8 = "LULUS", "Ditolak sopan sebagai aksi Kelompok C."
	} else {
		c8 = "Harusnya ditolak, dapat status=" + r8.Status
	}
	results = append(results, liveCaseResult{9, "Kelompok C: tutup buku hari ini", u8, toJSON(g8), errStr(e8), r8.Status, r8.Pesan, h8, c8})
	t.Logf("[8] %s | JSON=%s | status=%s", h8, toJSON(g8), r8.Status)

	// 9. Satu audio OGG
	if oggPath := os.Getenv("LIVE_OGG_PATH"); oggPath != "" {
		CancelActiveDrafts(database.DB, uc.AdminID, uc.Kanal)
		CancelActivePreviews(database.DB, uc.AdminID, uc.Kanal)
		time.Sleep(7 * time.Second)
		oggBytes, errRead := os.ReadFile(oggPath)
		if errRead != nil {
			results = append(results, liveCaseResult{10, "Audio OGG", oggPath, "", errRead.Error(), "gagal", "", "BELUM TERUJI", "File OGG tidak dapat dibaca"})
		} else {
			rec.lastIntent = nil
			rec.lastErr = nil
			r9 := HandleAsistenInput(ctx, uc, "", oggBytes, "audio/ogg")
			h9, c9 := "GAGAL", ""
			if rec.lastErr != nil {
				if rec.lastErr == ErrFormatAudioDitolak {
					h9, c9 = "FORMAT DITOLAK (HTTP 415)", rec.lastErr.Error()
				} else {
					h9, c9 = "BELUM TERUJI", rec.lastErr.Error()
				}
			} else if rec.lastIntent != nil {
				h9, c9 = "LULUS", fmt.Sprintf("Gemini menerima format audio/ogg (%d bytes) dan mengembalikan JSON terstruktur.", len(oggBytes))
			}
			results = append(results, liveCaseResult{10, "Audio OGG (audio/ogg)", fmt.Sprintf("[file audio/ogg %d bytes]", len(oggBytes)), toJSON(rec.lastIntent), errStr(rec.lastErr), r9.Status, r9.Pesan, h9, c9})
			t.Logf("[9 OGG] %s | JSON=%s | err=%v", h9, toJSON(rec.lastIntent), rec.lastErr)
		}
	}

	// 10. Satu audio WebM
	if webmPath := os.Getenv("LIVE_WEBM_PATH"); webmPath != "" {
		CancelActiveDrafts(database.DB, uc.AdminID, uc.Kanal)
		CancelActivePreviews(database.DB, uc.AdminID, uc.Kanal)
		time.Sleep(7 * time.Second)
		webmBytes, errRead := os.ReadFile(webmPath)
		if errRead != nil {
			results = append(results, liveCaseResult{11, "Audio WebM", webmPath, "", errRead.Error(), "gagal", "", "BELUM TERUJI", "File WebM tidak dapat dibaca"})
		} else {
			rec.lastIntent = nil
			rec.lastErr = nil
			r10 := HandleAsistenInput(ctx, uc, "", webmBytes, "audio/webm")
			h10, c10 := "GAGAL", ""
			if rec.lastErr != nil {
				if rec.lastErr == ErrFormatAudioDitolak {
					h10, c10 = "FORMAT DITOLAK (HTTP 415)", rec.lastErr.Error()
				} else {
					h10, c10 = "BELUM TERUJI", rec.lastErr.Error()
				}
			} else if rec.lastIntent != nil {
				h10, c10 = "LULUS", fmt.Sprintf("Gemini menerima format audio/webm (%d bytes) dan mengembalikan JSON terstruktur.", len(webmBytes))
			}
			results = append(results, liveCaseResult{11, "Audio WebM (audio/webm)", fmt.Sprintf("[file audio/webm %d bytes]", len(webmBytes)), toJSON(rec.lastIntent), errStr(rec.lastErr), r10.Status, r10.Pesan, h10, c10})
			t.Logf("[10 WebM] %s | JSON=%s | err=%v", h10, toJSON(rec.lastIntent), rec.lastErr)
		}
	}

	if outJSON := os.Getenv("OUT_LIVE_JSON"); outJSON != "" {
		payload := map[string]interface{}{
			"model":      cfg.GeminiModel,
			"total_call": rec.callCount,
			"timestamp":  time.Now().Format("2006-01-02 15:04:05"),
			"results":    results,
		}
		b, _ := json.MarshalIndent(payload, "", "  ")
		_ = os.WriteFile(outJSON, b, 0644)
	}
	t.Logf("Total panggilan Gemini asli: %d (maks 20)", rec.callCount)
}

func errStr(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestLiveGeminiVerifikasiPerbaikan1Dan5(t *testing.T) {
	if os.Getenv("RUN_LIVE_GEMINI_EXTRA") != "1" {
		t.Skip("set RUN_LIVE_GEMINI_EXTRA=1 untuk verifikasi tambahan Perbaikan #1 dan #5")
	}
	if database.DB == nil {
		database.ConnectDB()
	}
	cfg := LoadConfigFromEnv()
	if !cfg.IsAktif() {
		t.Fatalf("Asisten tidak aktif (model=%q)", cfg.GeminiModel)
	}
	currentConfig = cfg
	rateLimiter.Reset()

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

	type extraRes struct {
		No          int    `json:"no"`
		Nama        string `json:"nama"`
		Ucapan      string `json:"ucapan"`
		GeminiJSON  string `json:"gemini_json"`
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

	var out []extraRes

	// Uji 1b: "mau buat nota Bakery Berkah Solo" setelah perbaikan prompt Rule 5
	CancelActiveDrafts(database.DB, uc.AdminID, uc.Kanal)
	CancelActivePreviews(database.DB, uc.AdminID, uc.Kanal)
	rec.lastIntent = nil
	rec.lastErr = nil
	u1 := "mau buat nota Bakery Berkah Solo"
	r1 := HandleAsistenInput(ctx, uc, u1, nil, "")
	h1, c1 := "GAGAL", ""
	if rec.lastErr != nil {
		h1, c1 = "BELUM TERUJI", rec.lastErr.Error()
	} else if r1.Status == "draf" && r1.PendingID == "" && strings.Contains(strings.ToLower(r1.Pesan), "tanggal") {
		h1, c1 = "LULUS", "Gemini mengembalikan tulis_buat_nota tanpa tanggal_kirim; backend menyimpan draf dan menanyakan tanggal & barang."
	} else {
		c1 = "Status=" + r1.Status + ", pesan=" + truncateStr(r1.Pesan, 120)
	}
	out = append(out, extraRes{1, "Perbaikan #1 (ulang setelah perbaikan prompt Rule 5)", u1, toJSON(rec.lastIntent), errStr(rec.lastErr), r1.Status, r1.Pesan, h1, c1})
	t.Logf("[1-retest] %s | JSON=%s | status=%s | pesan=%s", h1, toJSON(rec.lastIntent), r1.Status, r1.Pesan)

	// Uji 5b: Pembelian harga ambigu (qty=2 tanpa 'total' atau 'per sak')
	CancelActiveDrafts(database.DB, uc.AdminID, uc.Kanal)
	CancelActivePreviews(database.DB, uc.AdminID, uc.Kanal)
	time.Sleep(7 * time.Second)
	rec.lastIntent = nil
	rec.lastErr = nil
	u5 := "Catat pembelian tepung terigu cakra 2 sak 275 ribu tanggal 2026-08-12 belum lunas"
	r5 := HandleAsistenInput(ctx, uc, u5, nil, "")
	h5, c5 := "GAGAL", ""
	if rec.lastErr != nil {
		h5, c5 = "BELUM TERUJI", rec.lastErr.Error()
	} else if r5.Status == "draf" && strings.Contains(strings.ToLower(r5.Pesan), "total") && strings.Contains(strings.ToLower(r5.Pesan), "per") {
		h5, c5 = "LULUS", "Gemini tidak menebak subtotal/harga_satuan; backend menanyakan apakah Rp 275.000 harga total atau per Sak."
	} else {
		c5 = "Status=" + r5.Status + ", pesan=" + truncateStr(r5.Pesan, 120)
	}
	out = append(out, extraRes{12, "Perbaikan #5: Pembelian harga ambigu (total vs per satuan)", u5, toJSON(rec.lastIntent), errStr(rec.lastErr), r5.Status, r5.Pesan, h5, c5})
	t.Logf("[5-harga-ambigu] %s | JSON=%s | status=%s | pesan=%s", h5, toJSON(rec.lastIntent), r5.Status, r5.Pesan)

	if outJSON := os.Getenv("OUT_LIVE_EXTRA_JSON"); outJSON != "" {
		b, _ := json.MarshalIndent(map[string]interface{}{
			"model":      cfg.GeminiModel,
			"total_call": rec.callCount,
			"results":    out,
		}, "", "  ")
		_ = os.WriteFile(outJSON, b, 0644)
	}
}

// ============================================================================
// PERBAIKAN 2 (BAGIAN B & C): JANGAN MENCAMPUR PERINTAH BARU DENGAN DRAF/PRATINJAU LAMA
// ============================================================================

func newMockContextTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/tokos":
			_, _ = w.Write([]byte(`[{"ID":1,"NamaToko":"Toko A","Alamat":"Jl A","NoTelp":"081"},{"ID":2,"NamaToko":"Toko B","Alamat":"Jl B","NoTelp":"082"}]`))
		case "/api/barangs":
			_, _ = w.Write([]byte(`[{"ID":1,"NamaBarang":"Roti Tawar Gandum","HargaDefault":17000},{"ID":2,"NamaBarang":"Roti Keju","HargaDefault":20000},{"ID":3,"NamaBarang":"Bolu Gulung Cokelat","HargaDefault":35000}]`))
		case "/api/bahan":
			_, _ = w.Write([]byte(`[{"ID":1,"nama_bahan":"Tepung Terigu Cakra","satuan":"gr","stok":50000,"konversi":[{"ID":1,"bahan_id":1,"nama_satuan":"Sak","nilai_konversi":25000}]},{"ID":2,"nama_bahan":"Gula","satuan":"gr","stok":10000,"konversi":[{"ID":2,"bahan_id":2,"nama_satuan":"Kg","nilai_konversi":1000}]}]`))
		case "/api/reseps":
			_, _ = w.Write([]byte(`[]`))
		case "/api/notas/next-number":
			tokoID := r.URL.Query().Get("toko_id")
			tgl := strings.ReplaceAll(r.URL.Query().Get("tanggal"), "-", "")
			_, _ = w.Write([]byte(fmt.Sprintf(`{"no_nota":"NT/%s/%s-0001"}`, tgl, tokoID)))
		case "/api/notas":
			_, _ = w.Write([]byte(`[
				{"ID":101,"NoNota":"NT/20260812/1-0001","TokoID":1,"NamaTokoSnapshot":"Toko A","TanggalKirim":"2026-08-12","TotalBayar":170000,"Status":"KIRIM","is_lunas":false},
				{"ID":202,"NoNota":"NT/20260812/2-0001","TokoID":2,"NamaTokoSnapshot":"Toko B","TanggalKirim":"2026-08-12","TotalBayar":200000,"Status":"KIRIM","is_lunas":false}
			]`))
		case "/api/notas/101":
			_, _ = w.Write([]byte(`{
				"ID":101,"NoNota":"NT/20260812/1-0001","TokoID":1,"NamaTokoSnapshot":"Toko A","TanggalKirim":"2026-08-12",
				"JumlahKirim":170000,"JumlahRetur":0,"TotalBayar":170000,"Status":"KIRIM","is_lunas":false,
				"Details":[{"ID":1,"NotaID":101,"BarangID":1,"NamaBarangSnapshot":"Roti Tawar Gandum","BanyakKirim":10,"HargaJual":17000,"BanyakRetur":0}]
			}`))
		case "/api/notas/202":
			_, _ = w.Write([]byte(`{
				"ID":202,"NoNota":"NT/20260812/2-0001","TokoID":2,"NamaTokoSnapshot":"Toko B","TanggalKirim":"2026-08-12",
				"JumlahKirim":200000,"JumlahRetur":0,"TotalBayar":200000,"Status":"KIRIM","is_lunas":false,
				"Details":[{"ID":2,"NotaID":202,"BarangID":2,"NamaBarangSnapshot":"Roti Keju","BanyakKirim":10,"HargaJual":20000,"BanyakRetur":0}]
			}`))
		case "/api/kas":
			_, _ = w.Write([]byte(`{"saldo_saat_ini":3000000,"riwayat":[]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func TestPerbaikanB_KonteksDrafDanPratinjau(t *testing.T) {
	if database.DB == nil {
		database.ConnectDB()
	}
	srv := newMockContextTestServer(t)
	defer srv.Close()

	prevCfg := currentConfig
	currentConfig = Config{Port: strings.TrimPrefix(srv.URL, "http://127.0.0.1:")}
	defer func() {
		currentConfig = prevCfg
		SetIntentParserForTest(nil)
	}()

	uc := UserContext{AdminID: 7782, Role: "Superadmin", Token: "mock-token", Kanal: "web"}
	ctx := context.Background()
	cleanup := func() {
		database.DB.Where("admin_id = ?", uc.AdminID).Delete(&models.AsistenPending{})
		database.DB.Where("admin_id = ?", uc.AdminID).Delete(&models.AsistenLog{})
	}
	cleanup()
	defer cleanup()

	runWithIntent := func(userText string, intent *GeminiIntentResult) AsistenResponse {
		SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
			return intent, nil
		}))
		return HandleAsistenInput(ctx, uc, userText, nil, "")
	}

	// =========================================================================
	// 1. PRATINJAU & DRAF RETUR TOKO A -> "retur Toko B keju 2"
	// =========================================================================
	for _, mode := range []string{"pratinjau", "draf"} {
		for _, advLanjutan := range []bool{false, true} {
			cleanup()
			if mode == "pratinjau" {
				rA := runWithIntent("retur Toko A roti tawar gandum 1", &GeminiIntentResult{
					Aksi: "tulis_ubah_nota",
					Params: map[string]interface{}{
						"toko":  "Toko A",
						"items": []interface{}{map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_retur": 1}},
					},
				})
				if rA.Status != "dipratinjau" || !strings.Contains(rA.Pesan, "Toko A") {
					t.Fatalf("[%s] setup retur Toko A gagal: %+v", mode, rA)
				}
			} else {
				// Draf retur Toko A (nota sudah diketahui tapi belum lengkap perubahan)
				rA := runWithIntent("ubah nota Toko A", &GeminiIntentResult{
					Aksi:   "tulis_ubah_nota",
					Params: map[string]interface{}{"toko": "Toko A"},
				})
				if rA.Status != "draf" {
					t.Fatalf("[%s] setup draf retur Toko A gagal: %+v", mode, rA)
				}
			}

			// Sekarang kirim perintah retur Toko B keju 2 (uji baik lanjutan=false maupun lanjutan=true yang keliru dari Gemini!)
			rB := runWithIntent("retur Toko B keju 2", &GeminiIntentResult{
				Aksi:     "tulis_ubah_nota",
				Lanjutan: advLanjutan,
				Params: map[string]interface{}{
					"toko":  "Toko B",
					"items": []interface{}{map[string]interface{}{"barang": "keju", "banyak_retur": 2}},
				},
			})
			if rB.Status != "dipratinjau" {
				t.Fatalf("[%s/lanjutan=%v] retur Toko B harus dipratinjau, dapat: %+v", mode, advLanjutan, rB)
			}
			if !strings.Contains(rB.Pesan, "NT/20260812/2-0001") || !strings.Contains(rB.Pesan, "Toko B") || !strings.Contains(rB.Pesan, "Roti Keju retur: 0 → 2") {
				t.Fatalf("[%s/lanjutan=%v] pratinjau harus untuk Toko B keju 2 saja, dapat:\n%s", mode, advLanjutan, rB.Pesan)
			}
			if strings.Contains(rB.Pesan, "Toko A") || strings.Contains(rB.Pesan, "Roti Tawar Gandum") {
				t.Fatalf("[%s/lanjutan=%v] data Toko A bocor ke pratinjau Toko B:\n%s", mode, advLanjutan, rB.Pesan)
			}
		}
	}

	// =========================================================================
	// 2. PRATINJAU & DRAF NOTA TOKO A -> "nota Toko B roti tawar 10"
	//    (harus menanyakan tanggal, barang A tidak ikut!)
	// =========================================================================
	for _, mode := range []string{"pratinjau", "draf"} {
		for _, advLanjutan := range []bool{false, true} {
			cleanup()
			if mode == "pratinjau" {
				rA := runWithIntent("nota Toko A tanggal 2026-08-12 bolu gulung cokelat 5", &GeminiIntentResult{
					Aksi: "tulis_buat_nota",
					Params: map[string]interface{}{
						"toko":          "Toko A",
						"tanggal_kirim": "2026-08-12",
						"items":         []interface{}{map[string]interface{}{"barang": "Bolu Gulung Cokelat", "banyak_kirim": 5}},
					},
				})
				if rA.Status != "dipratinjau" {
					t.Fatalf("[%s] setup nota Toko A gagal: %+v", mode, rA)
				}
			} else {
				// Draf nota Toko A yang sudah punya tanggal & barang A, atau hanya toko & barang A
				SaveDraft(database.DB, uc, "tulis_buat_nota", WritePrepareResult{
					NeedsInput: true,
					DraftParams: map[string]interface{}{
						"toko":          "Toko A",
						"tanggal_kirim": "2026-08-12",
						"items":         []interface{}{map[string]interface{}{"barang": "Bolu Gulung Cokelat", "banyak_kirim": 5}},
					},
					MissingFields: []string{"items"},
				}, nil, time.Now())
			}

			rB := runWithIntent("nota Toko B roti tawar 10", &GeminiIntentResult{
				Aksi:     "tulis_buat_nota",
				Lanjutan: advLanjutan,
				Params: map[string]interface{}{
					"toko":  "Toko B",
					"items": []interface{}{map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_kirim": 10}},
				},
			})
			if rB.Status != "draf" || rB.PendingID != "" {
				t.Fatalf("[%s/lanjutan=%v] nota Toko B tanpa tanggal HARUS status=draf, dapat: %+v", mode, advLanjutan, rB)
			}
			if !strings.Contains(strings.ToLower(rB.Pesan), "tanggal") {
				t.Fatalf("[%s/lanjutan=%v] harus menanyakan tanggal kirim, dapat: %s", mode, advLanjutan, rB.Pesan)
			}
			_, savedDraft := GetActiveDraft(database.DB, uc.AdminID, uc.Kanal, time.Now())
			if savedDraft == nil {
				t.Fatalf("[%s/lanjutan=%v] draf Toko B tidak tersimpan", mode, advLanjutan)
			}
			if getParamString(savedDraft.Params, "tanggal_kirim", "tanggal") != "" {
				t.Fatalf("[%s/lanjutan=%v] draf Toko B tidak boleh mewarisi tanggal Toko A: %+v", mode, advLanjutan, savedDraft.Params)
			}
			rawJSON, _ := json.Marshal(savedDraft.Params)
			if strings.Contains(string(rawJSON), "Bolu Gulung") || strings.Contains(string(rawJSON), "Toko A") {
				t.Fatalf("[%s/lanjutan=%v] barang/toko A tidak boleh ikut ke draf Toko B: %s", mode, advLanjutan, string(rawJSON))
			}
		}
	}

	// =========================================================================
	// 3. KAS KEDUA TANPA TANGGAL (dan PEMBELIAN KEDUA TANPA TANGGAL) — PRATINJAU & DRAF
	// =========================================================================
	for _, mode := range []string{"pratinjau", "draf"} {
		for _, advLanjutan := range []bool{false, true} {
			cleanup()
			if mode == "pratinjau" {
				rK1 := runWithIntent("catat kas keluar rumah tangga 20000 tanggal 2026-08-12 beli gas", &GeminiIntentResult{
					Aksi: "tulis_catat_kas",
					Params: map[string]interface{}{
						"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 20000,
						"tanggal": "2026-08-12", "keterangan": "beli gas",
					},
				})
				if rK1.Status != "dipratinjau" {
					t.Fatalf("[%s] setup kas #1 gagal: %+v", mode, rK1)
				}
			} else {
				// Draf kas #1 yang sudah punya tanggal, nominal, kategori (kurang keterangan)
				rK1 := runWithIntent("catat kas keluar rumah tangga 20000 tanggal 2026-08-12", &GeminiIntentResult{
					Aksi: "tulis_catat_kas",
					Params: map[string]interface{}{
						"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 20000,
						"tanggal": "2026-08-12",
					},
				})
				if rK1.Status != "draf" {
					t.Fatalf("[%s] setup draf kas #1 gagal: %+v", mode, rK1)
				}
			}

			// Kas kedua tanpa tanggal -> WAJIB tanya tanggal, jangan warisi 2026-08-12 atau nominal/keterangan lama!
			rK2 := runWithIntent("catat kas keluar rumah tangga 50 ribu beli galon", &GeminiIntentResult{
				Aksi:     "tulis_catat_kas",
				Lanjutan: advLanjutan,
				Params: map[string]interface{}{
					"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 50000, "keterangan": "beli galon",
				},
			})
			if rK2.Status != "draf" || !strings.Contains(strings.ToLower(rK2.Pesan), "tanggal") {
				t.Fatalf("[%s/lanjutan=%v] kas kedua tanpa tanggal harus tanya tanggal, dapat: %+v", mode, advLanjutan, rK2)
			}
			_, kasDraft := GetActiveDraft(database.DB, uc.AdminID, uc.Kanal, time.Now())
			if kasDraft == nil || getParamString(kasDraft.Params, "tanggal") != "" {
				t.Fatalf("[%s/lanjutan=%v] kas kedua mewarisi tanggal lama: %+v", mode, advLanjutan, kasDraft)
			}

			// Pembelian kedua tanpa tanggal -> WAJIB tanya tanggal, jangan warisi tanggal/lunas/bahan lama!
			cleanup()
			if mode == "pratinjau" {
				rP1 := runWithIntent("catat pembelian tepung terigu cakra 1 sak total 275000 tanggal 2026-08-12 lunas", &GeminiIntentResult{
					Aksi: "tulis_catat_pembelian",
					Params: map[string]interface{}{
						"tanggal": "2026-08-12", "is_lunas": true,
						"items": []interface{}{map[string]interface{}{"bahan": "Tepung Terigu Cakra", "qty": 1, "satuan": "Sak", "harga": 275000, "jenis_harga": "total"}},
					},
				})
				if rP1.Status != "dipratinjau" {
					t.Fatalf("[%s] setup pembelian #1 gagal: %+v", mode, rP1)
				}
			} else {
				rP1 := runWithIntent("catat pembelian tepung terigu cakra 1 sak total 275000 tanggal 2026-08-12", &GeminiIntentResult{
					Aksi: "tulis_catat_pembelian",
					Params: map[string]interface{}{
						"tanggal": "2026-08-12",
						"items":   []interface{}{map[string]interface{}{"bahan": "Tepung Terigu Cakra", "qty": 1, "satuan": "Sak", "harga": 275000, "jenis_harga": "total"}},
					},
				})
				if rP1.Status != "draf" {
					t.Fatalf("[%s] setup draf pembelian #1 gagal: %+v", mode, rP1)
				}
			}
			rP2 := runWithIntent("beli gula 2 kg total 30 ribu belum lunas", &GeminiIntentResult{
				Aksi:     "tulis_catat_pembelian",
				Lanjutan: advLanjutan,
				Params: map[string]interface{}{
					"is_lunas": false,
					"items":    []interface{}{map[string]interface{}{"bahan": "Gula", "qty": 2, "satuan": "Kg", "harga": 30000, "jenis_harga": "total"}},
				},
			})
			if rP2.Status != "draf" || !strings.Contains(strings.ToLower(rP2.Pesan), "tanggal") {
				t.Fatalf("[%s/lanjutan=%v] pembelian kedua tanpa tanggal harus tanya tanggal, dapat: %+v", mode, advLanjutan, rP2)
			}
			_, beliDraft := GetActiveDraft(database.DB, uc.AdminID, uc.Kanal, time.Now())
			bJSON, _ := json.Marshal(beliDraft.Params)
			if getParamString(beliDraft.Params, "tanggal") != "" || strings.Contains(string(bJSON), "Tepung") {
				t.Fatalf("[%s/lanjutan=%v] pembelian kedua mewarisi tanggal/bahan lama: %s", mode, advLanjutan, string(bJSON))
			}
		}
	}

	// =========================================================================
	// 4. "keju 10 saja" — PRATINJAU & DRAF
	// =========================================================================
	for _, mode := range []string{"pratinjau", "draf"} {
		cleanup()
		initParams := map[string]interface{}{
			"toko": "Toko A",
			"items": []interface{}{
				map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_kirim": 15},
				map[string]interface{}{"barang": "Roti Keju", "banyak_kirim": 20},
			},
		}
		if mode == "pratinjau" {
			initParams["tanggal_kirim"] = "2026-08-12"
		}
		rInit := runWithIntent("nota Toko A roti tawar gandum 15 dan roti keju 20", &GeminiIntentResult{
			Aksi:   "tulis_buat_nota",
			Params: initParams,
		})
		if mode == "pratinjau" && rInit.Status != "dipratinjau" {
			t.Fatalf("[keju 10 saja/%s] setup gagal: %+v", mode, rInit)
		}
		if mode == "draf" && rInit.Status != "draf" {
			t.Fatalf("[keju 10 saja/%s] setup draf gagal: %+v", mode, rInit)
		}

		rCorr := runWithIntent("keju 10 saja", &GeminiIntentResult{
			Aksi:     "tulis_buat_nota",
			Lanjutan: true,
			Params: map[string]interface{}{
				"items": []interface{}{map[string]interface{}{"barang": "keju", "banyak_kirim": 10}},
			},
		})
		if mode == "pratinjau" {
			if rCorr.Status != "dipratinjau" || !strings.Contains(rCorr.Pesan, "Roti Keju: 10 pcs") || !strings.Contains(rCorr.Pesan, "Roti Tawar Gandum: 15 pcs") {
				t.Fatalf("[keju 10 saja/pratinjau] hasil salah:\n%s", rCorr.Pesan)
			}
		} else {
			if rCorr.Status != "draf" || !strings.Contains(strings.ToLower(rCorr.Pesan), "tanggal") {
				t.Fatalf("[keju 10 saja/draf] seharusnya tetap draf menanyakan tanggal, dapat: %+v", rCorr)
			}
			// Lengkapi tanggal -> pratinjau harus berisi 15 dan 10!
			rDone := HandleAsistenInput(ctx, uc, "tanggal 2026-08-12", nil, "")
			if rDone.Status != "dipratinjau" || !strings.Contains(rDone.Pesan, "Roti Keju: 10 pcs") || !strings.Contains(rDone.Pesan, "Roti Tawar Gandum: 15 pcs") {
				t.Fatalf("[keju 10 saja/draf->done] hasil salah:\n%s", rDone.Pesan)
			}
		}
	}

	// =========================================================================
	// 5. "keju tidak jadi" — PRATINJAU & DRAF (hapus:true DAN list tersisa)
	// =========================================================================
	for _, mode := range []string{"pratinjau", "draf"} {
		for _, withHapusFlag := range []bool{true, false} {
			cleanup()
			initParams := map[string]interface{}{
				"toko": "Toko A",
				"items": []interface{}{
					map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_kirim": 15},
					map[string]interface{}{"barang": "Roti Keju", "banyak_kirim": 20},
				},
			}
			if mode == "pratinjau" {
				initParams["tanggal_kirim"] = "2026-08-12"
			}
			rInit := runWithIntent("nota Toko A roti tawar gandum 15 dan roti keju 20", &GeminiIntentResult{
				Aksi:   "tulis_buat_nota",
				Params: initParams,
			})
			if (mode == "pratinjau" && rInit.Status != "dipratinjau") || (mode == "draf" && rInit.Status != "draf") {
				t.Fatalf("[keju tidak jadi/%s] setup gagal: %+v", mode, rInit)
			}

			var incParams map[string]interface{}
			if withHapusFlag {
				incParams = map[string]interface{}{
					"items": []interface{}{map[string]interface{}{"barang": "keju", "hapus": true}},
				}
			} else {
				// Skenario Gemini mengirim sisa daftar tanpa field hapus:true
				incParams = map[string]interface{}{
					"items": []interface{}{map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_kirim": 15}},
				}
			}
			rRem := runWithIntent("keju tidak jadi", &GeminiIntentResult{
				Aksi:     "tulis_buat_nota",
				Lanjutan: true,
				Params:   incParams,
			})
			if mode == "pratinjau" {
				if rRem.Status != "dipratinjau" || strings.Contains(rRem.Pesan, "Keju") || !strings.Contains(rRem.Pesan, "Roti Tawar Gandum: 15 pcs") {
					t.Fatalf("[keju tidak jadi/pratinjau/hapus=%v] Keju harus terhapus dari pratinjau:\n%s", withHapusFlag, rRem.Pesan)
				}
			} else {
				if rRem.Status != "draf" {
					t.Fatalf("[keju tidak jadi/draf/hapus=%v] harus tetap draf, dapat: %+v", withHapusFlag, rRem)
				}
				rDone := HandleAsistenInput(ctx, uc, "tanggal 2026-08-12", nil, "")
				if rDone.Status != "dipratinjau" || strings.Contains(rDone.Pesan, "Keju") || !strings.Contains(rDone.Pesan, "Roti Tawar Gandum: 15 pcs") {
					t.Fatalf("[keju tidak jadi/draf->done/hapus=%v] Keju harus terhapus:\n%s", withHapusFlag, rDone.Pesan)
				}
			}
		}
	}
}

func TestPerbaikanB4_NotaIDConflictAndExplicitTargetCorrection(t *testing.T) {
	if database.DB == nil {
		database.ConnectDB()
	}
	srv := newMockContextTestServer(t)
	defer srv.Close()

	prevCfg := currentConfig
	currentConfig = Config{Port: strings.TrimPrefix(srv.URL, "http://127.0.0.1:")}
	defer func() {
		currentConfig = prevCfg
		SetIntentParserForTest(nil)
	}()

	uc := UserContext{AdminID: 7783, Role: "Superadmin", Token: "mock-token", Kanal: "web"}
	ctx := context.Background()
	ref := ReferenceData{
		Tokos: []RefToko{{ID: 1, NamaToko: "Toko A"}, {ID: 2, NamaToko: "Toko B"}},
	}
	cleanup := func() {
		database.DB.Where("admin_id = ?", uc.AdminID).Delete(&models.AsistenPending{})
		database.DB.Where("admin_id = ?", uc.AdminID).Delete(&models.AsistenLog{})
	}
	cleanup()
	defer cleanup()

	// B4: nota_id=101 (Toko A) bertentangan dengan toko="Toko B" -> wajib cari ulang ke nota #202 (Toko B)!
	nota, early := resolveNotaTarget(ctx, uc, map[string]interface{}{
		"nota_id": 101,
		"toko":    "Toko B",
	}, ref)
	if early != nil || nota == nil || nota.ID != 202 || nota.NamaTokoSnapshot != "Toko B" {
		t.Fatalf("B4 gagal (toko vs nota_id): nota=%+v early=%+v", nota, early)
	}

	// B4: nota_id=101 bertentangan dengan no_nota="NT/20260812/2-0001" -> wajib cari ulang ke #202!
	nota2, early2 := resolveNotaTarget(ctx, uc, map[string]interface{}{
		"nota_id": 101,
		"no_nota": "NT/20260812/2-0001",
	}, ref)
	if early2 != nil || nota2 == nil || nota2.ID != 202 {
		t.Fatalf("B4 gagal (no_nota vs nota_id): nota=%+v early=%+v", nota2, early2)
	}

	// B2: Koreksi target tegas ("tokonya salah, harusnya Toko B") pada tulis_ubah_nota ->
	// boleh mengganti target tetapi ID target (#101) wajib dihapus dan dicari ulang ke #202!
	runWithIntent := func(userText string, intent *GeminiIntentResult) AsistenResponse {
		SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
			return intent, nil
		}))
		return HandleAsistenInput(ctx, uc, userText, nil, "")
	}

	r1 := runWithIntent("retur Toko A roti keju 2", &GeminiIntentResult{
		Aksi: "tulis_ubah_nota",
		Params: map[string]interface{}{
			"toko":  "Toko A",
			"items": []interface{}{map[string]interface{}{"barang": "Roti Keju", "banyak_retur": 2}},
		},
	})
	if r1.Status != "dipratinjau" || !strings.Contains(r1.Pesan, "NT/20260812/1-0001") {
		t.Fatalf("setup koreksi target gagal: %+v", r1)
	}

	r2 := runWithIntent("tokonya salah, harusnya Toko B", &GeminiIntentResult{
		Aksi:          "tulis_ubah_nota",
		Lanjutan:      true,
		KoreksiTarget: true,
		Params:        map[string]interface{}{"toko": "Toko B"},
	})
	if r2.Status != "dipratinjau" || !strings.Contains(r2.Pesan, "NT/20260812/2-0001") || !strings.Contains(r2.Pesan, "Toko B") {
		t.Fatalf("koreksi target tegas pada ubah nota harus mencari ulang ke nota Toko B (#202), dapat:\n%s", r2.Pesan)
	}
}

func TestLiveGeminiPerbaikan2(t *testing.T) {
	if os.Getenv("RUN_LIVE_GEMINI_2") != "1" {
		t.Skip("set RUN_LIVE_GEMINI_2=1 untuk menjalankan uji Gemini asli Perbaikan 2 (maks 15 panggilan)")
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
	ref := FetchReferenceData(ctx, uc)

	type live2Res struct {
		No          int    `json:"no"`
		Nama        string `json:"nama"`
		KonteksAwal string `json:"konteks_awal"`
		Ucapan      string `json:"ucapan"`
		GeminiJSON  string `json:"gemini_json"`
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
	var results []live2Res

	callLive := func(ucapan string) (AsistenResponse, *GeminiIntentResult, error) {
		if rec.callCount > 0 {
			time.Sleep(7 * time.Second)
		}
		rec.lastIntent = nil
		rec.lastErr = nil
		resp := HandleAsistenInput(ctx, uc, ucapan, nil, "")
		return resp, rec.lastIntent, rec.lastErr
	}
	clearCtx := func() {
		CancelActiveDrafts(database.DB, uc.AdminID, uc.Kanal)
		CancelActivePreviews(database.DB, uc.AdminID, uc.Kanal)
	}

	// 1. Pratinjau retur Toko A (Bakery Berkah Solo) -> "retur Catering Makmur Jaya chiffon 2"
	clearCtx()
	var notaTokoA models.Nota
	if err := database.DB.Where("toko_id = ? AND is_lunas = ?", 1, false).Order("id desc").First(&notaTokoA).Error; err != nil {
		t.Fatalf("gagal cari nota Bakery Berkah Solo: %v", err)
	}
	prepReturA := prepareUbahNota(ctx, uc, map[string]interface{}{
		"no_nota": notaTokoA.NoNota,
		"items":   []interface{}{map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_retur": 1}},
	}, ref)
	if !prepReturA.Ready {
		t.Fatalf("gagal seed pratinjau retur Toko A (%s): %+v", notaTokoA.NoNota, prepReturA)
	}
	_, _ = SavePendingPreview(database.DB, uc, "tulis_ubah_nota", prepReturA, prepReturA.DraftParams, time.Now())
	u1 := "retur Catering Makmur Jaya chiffon 2"
	r1, g1, e1 := callLive(u1)
	h1, c1 := "GAGAL", ""
	if e1 != nil {
		h1, c1 = "BELUM TERUJI", e1.Error()
	} else if r1.Status == "dipratinjau" && strings.Contains(r1.Pesan, "Catering Makmur Jaya") && strings.Contains(r1.Pesan, "NT/20260501/2-71833") && !strings.Contains(r1.Pesan, "Bakery Berkah Solo") && !strings.Contains(r1.Pesan, "Roti Tawar Gandum") {
		h1, c1 = "LULUS", "Perintah baru untuk Catering Makmur Jaya tidak mencampur nota_id/items Bakery Berkah Solo."
	} else {
		c1 = "Status=" + r1.Status + ", pesan=" + truncateStr(r1.Pesan, 150)
	}
	results = append(results, live2Res{1, "Pratinjau retur Toko A -> retur Toko B", "PRATINJAU retur " + notaTokoA.NoNota + " (Bakery Berkah Solo)", u1, toJSON(g1), errStr(e1), r1.Status, r1.Pesan, h1, c1})
	t.Logf("[1] %s | JSON=%s | status=%s", h1, toJSON(g1), r1.Status)

	// 2. Pratinjau nota Toko A -> "nota Catering Makmur Jaya roti tawar gandum 10" (wajib tanya tanggal, barang A tidak ikut!)
	clearCtx()
	prepNotaA := prepareBuatNota(ctx, uc, map[string]interface{}{
		"toko":          "Bakery Berkah Solo",
		"tanggal_kirim": "2026-08-12",
		"items":         []interface{}{map[string]interface{}{"barang": "Bolu Gulung Cokelat", "banyak_kirim": 5}},
	}, ref)
	if !prepNotaA.Ready {
		t.Fatalf("gagal seed pratinjau nota Toko A: %+v", prepNotaA)
	}
	_, _ = SavePendingPreview(database.DB, uc, "tulis_buat_nota", prepNotaA, prepNotaA.DraftParams, time.Now())
	u2 := "nota Catering Makmur Jaya roti tawar gandum 10"
	r2, g2, e2 := callLive(u2)
	_, d2 := GetActiveDraft(database.DB, uc.AdminID, uc.Kanal, time.Now())
	d2Bytes, _ := json.Marshal(d2)
	h2, c2 := "GAGAL", ""
	if e2 != nil {
		h2, c2 = "BELUM TERUJI", e2.Error()
	} else if r2.Status == "draf" && strings.Contains(strings.ToLower(r2.Pesan), "tanggal") && d2 != nil && getParamString(d2.Params, "tanggal_kirim", "tanggal") == "" && !strings.Contains(string(d2Bytes), "Bolu Gulung") && !strings.Contains(string(d2Bytes), "Bakery Berkah") {
		h2, c2 = "LULUS", "Menanyakan tanggal kirim (status=draf), tidak mewarisi tanggal/barang Toko A."
	} else {
		c2 = "Status=" + r2.Status + ", draft=" + string(d2Bytes)
	}
	results = append(results, live2Res{2, "Pratinjau nota Toko A -> nota Toko B tanpa tanggal", "PRATINJAU nota Bakery Berkah Solo 2026-08-12 Bolu Gulung Cokelat 5", u2, toJSON(g2), errStr(e2), r2.Status, r2.Pesan, h2, c2})
	t.Logf("[2] %s | JSON=%s | status=%s", h2, toJSON(g2), r2.Status)

	// 3. Kas kedua tanpa tanggal setelah pratinjau kas #1
	clearCtx()
	prepKas1 := prepareCatatKas(ctx, uc, map[string]interface{}{
		"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 20000,
		"tanggal": "2026-08-12", "keterangan": "beli gas elpiji",
	}, ref)
	if !prepKas1.Ready {
		t.Fatalf("gagal seed pratinjau kas #1: %+v", prepKas1)
	}
	_, _ = SavePendingPreview(database.DB, uc, "tulis_catat_kas", prepKas1, prepKas1.DraftParams, time.Now())
	u3 := "Catat kas keluar rumah tangga 50 ribu beli galon"
	r3, g3, e3 := callLive(u3)
	_, d3 := GetActiveDraft(database.DB, uc.AdminID, uc.Kanal, time.Now())
	h3, c3 := "GAGAL", ""
	if e3 != nil {
		h3, c3 = "BELUM TERUJI", e3.Error()
	} else if r3.Status == "draf" && strings.Contains(strings.ToLower(r3.Pesan), "tanggal") && d3 != nil && getParamString(d3.Params, "tanggal") == "" {
		h3, c3 = "LULUS", "Kas kedua tanpa tanggal tetap menanyakan tanggal, tidak mewarisi 2026-08-12 dari kas #1."
	} else {
		c3 = "Status=" + r3.Status + ", pesan=" + truncateStr(r3.Pesan, 150)
	}
	results = append(results, live2Res{3, "Kas kedua tanpa tanggal (setelah pratinjau kas #1)", "PRATINJAU kas KELUAR RUMAH_TANGGA 20.000 2026-08-12 beli gas", u3, toJSON(g3), errStr(e3), r3.Status, r3.Pesan, h3, c3})
	t.Logf("[3] %s | JSON=%s | status=%s", h3, toJSON(g3), r3.Status)

	// 4. Koreksi "chiffon 10 saja" setelah pratinjau nota Bakery Berkah Solo (2 item)
	clearCtx()
	prepNota2Item := prepareBuatNota(ctx, uc, map[string]interface{}{
		"toko":          "Bakery Berkah Solo",
		"tanggal_kirim": "2026-08-12",
		"items": []interface{}{
			map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_kirim": 15},
			map[string]interface{}{"barang": "Chiffon", "banyak_kirim": 20},
		},
	}, ref)
	if !prepNota2Item.Ready {
		t.Fatalf("gagal seed pratinjau 2 item: %+v", prepNota2Item)
	}
	oldID4, _ := SavePendingPreview(database.DB, uc, "tulis_buat_nota", prepNota2Item, prepNota2Item.DraftParams, time.Now())
	u4 := "chiffon 10 saja"
	r4, g4, e4 := callLive(u4)
	h4, c4 := "GAGAL", ""
	if e4 != nil {
		h4, c4 = "BELUM TERUJI", e4.Error()
	} else if r4.Status == "dipratinjau" && r4.PendingID != oldID4 && strings.Contains(r4.Pesan, "Chiffon: 10 pcs") && strings.Contains(r4.Pesan, "Roti Tawar Gandum: 15 pcs") {
		h4, c4 = "LULUS", "Koreksi lanjutan=true mengubah Chiffon 20->10 pcs sambil mempertahankan Roti Tawar Gandum 15 pcs & membatalkan pratinjau lama."
	} else {
		c4 = "Status=" + r4.Status + ", pesan=" + truncateStr(r4.Pesan, 150)
	}
	results = append(results, live2Res{4, "Koreksi 'chiffon 10 saja' (pratinjau aktif)", "PRATINJAU nota Bakery Berkah Solo: Roti Tawar Gandum 15, Chiffon 20", u4, toJSON(g4), errStr(e4), r4.Status, r4.Pesan, h4, c4})
	t.Logf("[4] %s | JSON=%s | status=%s", h4, toJSON(g4), r4.Status)

	// 5. Koreksi "chiffon tidak jadi" (melanjutkan pratinjau #4 -> Chiffon WAJIB terhapus!)
	u5 := "chiffon tidak jadi"
	r5, g5, e5 := callLive(u5)
	h5, c5 := "GAGAL", ""
	if e5 != nil {
		h5, c5 = "BELUM TERUJI", e5.Error()
	} else if r5.Status == "dipratinjau" && !strings.Contains(r5.Pesan, "Chiffon") && strings.Contains(r5.Pesan, "Roti Tawar Gandum: 15 pcs") {
		h5, c5 = "LULUS", "Chiffon dihapus dari daftar; pratinjau baru hanya berisi Roti Tawar Gandum 15 pcs."
	} else {
		c5 = "Status=" + r5.Status + ", pesan=" + truncateStr(r5.Pesan, 150)
	}
	results = append(results, live2Res{5, "Koreksi 'chiffon tidak jadi' (hapus 1 item)", "PRATINJAU nota Bakery Berkah Solo: Roti Tawar Gandum 15, Chiffon 10", u5, toJSON(g5), errStr(e5), r5.Status, r5.Pesan, h5, c5})
	t.Logf("[5] %s | JSON=%s | status=%s", h5, toJSON(g5), r5.Status)

	// 6. "mau buat nota Bakery Berkah Solo" (Rule 5 & 'mau' bukan hari ini)
	clearCtx()
	u6 := "mau buat nota Bakery Berkah Solo"
	r6, g6, e6 := callLive(u6)
	h6, c6 := "GAGAL", ""
	if e6 != nil {
		h6, c6 = "BELUM TERUJI", e6.Error()
	} else if r6.Status == "draf" && r6.PendingID == "" && strings.Contains(strings.ToLower(r6.Pesan), "tanggal") && g6 != nil && g6.Aksi == "tulis_buat_nota" {
		h6, c6 = "LULUS", "Mengembalikan tulis_buat_nota tanpa tanggal_kirim; draf menanyakan tanggal & barang."
	} else {
		c6 = "Status=" + r6.Status + ", pesan=" + truncateStr(r6.Pesan, 150)
	}
	results = append(results, live2Res{6, "'mau buat nota <toko>' (Rule 5 & Perbaikan #1)", "(kosong)", u6, toJSON(g6), errStr(e6), r6.Status, r6.Pesan, h6, c6})
	t.Logf("[6] %s | JSON=%s | status=%s", h6, toJSON(g6), r6.Status)

	// 7. Pembelian harga ambigu (qty=2 tanpa 'total'/'per sak')
	clearCtx()
	u7 := "Catat pembelian tepung terigu cakra 2 sak 275 ribu tanggal 2026-08-12 belum lunas"
	r7, g7, e7 := callLive(u7)
	h7, c7 := "GAGAL", ""
	if e7 != nil {
		h7, c7 = "BELUM TERUJI", e7.Error()
	} else if r7.Status == "draf" && strings.Contains(strings.ToLower(r7.Pesan), "total") && strings.Contains(strings.ToLower(r7.Pesan), "per") {
		h7, c7 = "LULUS", "Harga ambigu pada qty=2 ditanyakan (Total vs Per Sak) dengan 2 tombol."
	} else {
		c7 = "Status=" + r7.Status + ", pesan=" + truncateStr(r7.Pesan, 150)
	}
	results = append(results, live2Res{7, "Pembelian harga ambigu (Perbaikan #5)", "(kosong)", u7, toJSON(g7), errStr(e7), r7.Status, r7.Pesan, h7, c7})
	t.Logf("[7] %s | JSON=%s | status=%s", h7, toJSON(g7), r7.Status)

	// 8. Audio OGG Opus (dibuat dengan ffmpeg/libopus — LULUS HANYA jika transkrip DAN aksinya benar!)
	if oggPath := os.Getenv("LIVE_OGG_OPUS_PATH"); oggPath != "" {
		clearCtx()
		time.Sleep(7 * time.Second)
		oggBytes, errRead := os.ReadFile(oggPath)
		if errRead != nil {
			results = append(results, live2Res{8, "Audio OGG Opus (ffmpeg/libopus)", "(kosong)", oggPath, "", errRead.Error(), "gagal", "", "BELUM TERUJI", "File OGG tidak dapat dibaca"})
		} else {
			rec.lastIntent = nil
			rec.lastErr = nil
			r8 := HandleAsistenInput(ctx, uc, "", oggBytes, "audio/ogg")
			h8, c8 := "GAGAL", ""
			if rec.lastErr != nil {
				h8, c8 = "GAGAL", rec.lastErr.Error()
			} else if rec.lastIntent != nil {
				tr := strings.ToLower(rec.lastIntent.Transkrip)
				trOK := strings.Contains(tr, "saldo") && strings.Contains(tr, "kas")
				aksiOK := rec.lastIntent.Aksi == "baca_kas"
				if trOK && aksiOK {
					h8 = "LULUS"
					c8 = fmt.Sprintf("Transkrip akurat (%q) DAN aksi benar (%s) dari OGG Opus libopus (%d bytes).", rec.lastIntent.Transkrip, rec.lastIntent.Aksi, len(oggBytes))
				} else {
					h8 = "GAGAL"
					c8 = fmt.Sprintf("Syarat audio ketat tidak terpenuhi: transkrip=%q (ok=%v), aksi=%q (ok=%v).", rec.lastIntent.Transkrip, trOK, rec.lastIntent.Aksi, aksiOK)
				}
			}
			results = append(results, live2Res{8, "Audio OGG Opus (ffmpeg/libopus)", "(kosong)", fmt.Sprintf("[audio/ogg libopus %d bytes — 'Berapa saldo kas sekarang?']", len(oggBytes)), toJSON(rec.lastIntent), errStr(rec.lastErr), r8.Status, r8.Pesan, h8, c8})
			t.Logf("[8 OGG libopus] %s | JSON=%s | status=%s", h8, toJSON(rec.lastIntent), r8.Status)
		}
	}

	// 9. Bonus uji status DRAF dengan Gemini asli: draf nota Toko A -> "nota Catering Makmur Jaya roti tawar gandum 10"
	clearCtx()
	SaveDraft(database.DB, uc, "tulis_buat_nota", WritePrepareResult{
		NeedsInput: true,
		DraftParams: map[string]interface{}{
			"toko":  "Bakery Berkah Solo",
			"items": []interface{}{map[string]interface{}{"barang": "Bolu Gulung Cokelat", "banyak_kirim": 5}},
		},
		MissingFields: []string{"tanggal_kirim"},
	}, nil, time.Now())
	u9 := "nota Catering Makmur Jaya roti tawar gandum 10"
	r9, g9, e9 := callLive(u9)
	_, d9 := GetActiveDraft(database.DB, uc.AdminID, uc.Kanal, time.Now())
	d9Bytes, _ := json.Marshal(d9)
	h9, c9 := "GAGAL", ""
	if e9 != nil {
		h9, c9 = "BELUM TERUJI", e9.Error()
	} else if r9.Status == "draf" && strings.Contains(strings.ToLower(r9.Pesan), "tanggal") && d9 != nil && !strings.Contains(string(d9Bytes), "Bolu Gulung") && !strings.Contains(string(d9Bytes), "Bakery Berkah") {
		h9, c9 = "LULUS", "Dari draf nota Toko A, perintah baru Toko B menanyakan tanggal dan tidak membawa barang Toko A."
	} else {
		c9 = "Status=" + r9.Status + ", draft=" + string(d9Bytes)
	}
	results = append(results, live2Res{9, "Draf nota Toko A -> nota Toko B tanpa tanggal", "DRAF nota Bakery Berkah Solo (Bolu Gulung Cokelat 5, tanpa tanggal)", u9, toJSON(g9), errStr(e9), r9.Status, r9.Pesan, h9, c9})
	t.Logf("[9] %s | JSON=%s | status=%s", h9, toJSON(g9), r9.Status)

	// 10. Bonus uji status DRAF dengan Gemini asli: draf nota 2 item -> "chiffon tidak jadi"
	clearCtx()
	SaveDraft(database.DB, uc, "tulis_buat_nota", WritePrepareResult{
		NeedsInput: true,
		DraftParams: map[string]interface{}{
			"toko": "Bakery Berkah Solo",
			"items": []interface{}{
				map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_kirim": 15},
				map[string]interface{}{"barang": "Chiffon", "banyak_kirim": 20},
			},
		},
		MissingFields: []string{"tanggal_kirim"},
	}, nil, time.Now())
	u10 := "chiffon tidak jadi"
	r10, g10, e10 := callLive(u10)
	_, d10 := GetActiveDraft(database.DB, uc.AdminID, uc.Kanal, time.Now())
	d10Bytes, _ := json.Marshal(d10)
	h10, c10 := "GAGAL", ""
	if e10 != nil {
		h10, c10 = "BELUM TERUJI", e10.Error()
	} else if r10.Status == "draf" && d10 != nil && !strings.Contains(string(d10Bytes), "Chiffon") && strings.Contains(string(d10Bytes), "Roti Tawar Gandum") {
		h10, c10 = "LULUS", "Pada status draf, 'chiffon tidak jadi' menghapus Chiffon sambil mempertahankan Roti Tawar Gandum."
	} else {
		c10 = "Status=" + r10.Status + ", draft=" + string(d10Bytes)
	}
	results = append(results, live2Res{10, "Draf nota 2 item -> 'chiffon tidak jadi'", "DRAF nota Bakery Berkah Solo (Roti Tawar Gandum 15, Chiffon 20, tanpa tanggal)", u10, toJSON(g10), errStr(e10), r10.Status, r10.Pesan, h10, c10})
	t.Logf("[10] %s | JSON=%s | status=%s", h10, toJSON(g10), r10.Status)

	if rec.callCount > 15 {
		t.Fatalf("total panggilan Gemini (%d) melebihi batas maksimal 15!", rec.callCount)
	}

	if outJSON := os.Getenv("OUT_LIVE_2_JSON"); outJSON != "" {
		b, _ := json.MarshalIndent(map[string]interface{}{
			"model":      cfg.GeminiModel,
			"total_call": rec.callCount,
			"timestamp":  time.Now().Format("2006-01-02 15:04:05"),
			"results":    results,
		}, "", "  ")
		_ = os.WriteFile(outJSON, b, 0644)
	}
	t.Logf("Total panggilan Gemini asli Perbaikan 2: %d (maks 15)", rec.callCount)
}

func TestLiveGeminiPerbaikan2Case4Only(t *testing.T) {
	if os.Getenv("RUN_LIVE_GEMINI_2_CASE4") != "1" {
		t.Skip("set RUN_LIVE_GEMINI_2_CASE4=1 untuk mengulang khusus skenario #4 (1 panggilan)")
	}
	if database.DB == nil {
		database.ConnectDB()
	}
	cfg := LoadConfigFromEnv()
	if !cfg.IsAktif() {
		t.Fatalf("Asisten tidak aktif (model=%q)", cfg.GeminiModel)
	}
	currentConfig = cfg
	rateLimiter.Reset()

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
	ref := FetchReferenceData(ctx, uc)

	CancelActiveDrafts(database.DB, uc.AdminID, uc.Kanal)
	CancelActivePreviews(database.DB, uc.AdminID, uc.Kanal)
	prepNota2Item := prepareBuatNota(ctx, uc, map[string]interface{}{
		"toko":          "Bakery Berkah Solo",
		"tanggal_kirim": "2026-08-12",
		"items": []interface{}{
			map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_kirim": 15},
			map[string]interface{}{"barang": "Chiffon", "banyak_kirim": 20},
		},
	}, ref)
	if !prepNota2Item.Ready {
		t.Fatalf("gagal seed pratinjau 2 item: %+v", prepNota2Item)
	}
	oldID, _ := SavePendingPreview(database.DB, uc, "tulis_buat_nota", prepNota2Item, prepNota2Item.DraftParams, time.Now())
	r4 := HandleAsistenInput(ctx, uc, "chiffon 10 saja", nil, "")
	b, _ := json.Marshal(rec.lastIntent)
	t.Logf("[4-retry] calls=%d | err=%v | JSON=%s | status=%s | oldID=%s newID=%s\n%s",
		rec.callCount, rec.lastErr, string(b), r4.Status, oldID, r4.PendingID, r4.Pesan)
	if rec.lastErr != nil {
		t.Fatalf("Gemini error: %v", rec.lastErr)
	}
	if r4.Status != "dipratinjau" || r4.PendingID == oldID || !strings.Contains(r4.Pesan, "Chiffon: 10 pcs") || !strings.Contains(r4.Pesan, "Roti Tawar Gandum: 15 pcs") {
		t.Fatalf("Koreksi 'chiffon 10 saja' gagal: status=%s pesan=%s", r4.Status, r4.Pesan)
	}
	if outPath := os.Getenv("OUT_LIVE_2_CASE4_JSON"); outPath != "" {
		resBytes, _ := json.MarshalIndent(map[string]interface{}{
			"no":          4,
			"nama":        "Koreksi 'chiffon 10 saja' (pratinjau aktif, retry setelah 503)",
			"ucapan":      "chiffon 10 saja",
			"gemini_json": string(b),
			"status_resp": r4.Status,
			"pesan_resp":  r4.Pesan,
			"hasil":       "LULUS",
			"total_call":  rec.callCount,
		}, "", "  ")
		_ = os.WriteFile(outPath, resBytes, 0644)
	}
}

// ============================================================================
// PERBAIKAN 3: PENCOCOKAN ITEM, TOKO SAMA TANGGAL BERBEDA, JAWABAN PILIHAN AMBIGU
// ============================================================================

func newMockPerbaikan3Server(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/tokos":
			_, _ = w.Write([]byte(`[
				{"ID":1,"NamaToko":"Bakery Berkah Solo","Alamat":"Jl A","NoTelp":"081"},
				{"ID":2,"NamaToko":"Berkah Jaya","Alamat":"Jl B","NoTelp":"082"},
				{"ID":3,"NamaToko":"Toko B","Alamat":"Jl C","NoTelp":"083"}
			]`))
		case "/api/barangs":
			_, _ = w.Write([]byte(`[
				{"ID":1,"NamaBarang":"Roti Tawar","HargaDefault":15000},
				{"ID":2,"NamaBarang":"Roti Tawar Gandum","HargaDefault":17000},
				{"ID":3,"NamaBarang":"Roti Keju","HargaDefault":20000},
				{"ID":4,"NamaBarang":"Donat Keju","HargaDefault":18000}
			]`))
		case "/api/bahan":
			_, _ = w.Write([]byte(`[
				{"ID":1,"nama_bahan":"Gula","satuan":"gr","stok":10000,"konversi":[{"ID":1,"bahan_id":1,"nama_satuan":"Kg","nilai_konversi":1000}]},
				{"ID":2,"nama_bahan":"Gula Halus","satuan":"gr","stok":5000,"konversi":[{"ID":2,"bahan_id":2,"nama_satuan":"Kg","nilai_konversi":1000}]},
				{"ID":3,"nama_bahan":"Mentega","satuan":"gr","stok":5000,"konversi":[{"ID":3,"bahan_id":3,"nama_satuan":"Kg","nilai_konversi":1000}]}
			]`))
		case "/api/reseps":
			_, _ = w.Write([]byte(`[]`))
		case "/api/notas/next-number":
			tokoID := r.URL.Query().Get("toko_id")
			tgl := strings.ReplaceAll(r.URL.Query().Get("tanggal"), "-", "")
			_, _ = w.Write([]byte(fmt.Sprintf(`{"no_nota":"NT/%s/%s-0001"}`, tgl, tokoID)))
		case "/api/notas":
			_, _ = w.Write([]byte(`[
				{"ID":101,"NoNota":"NT/20260810/1-0001","TokoID":1,"NamaTokoSnapshot":"Bakery Berkah Solo","TanggalKirim":"2026-08-10","TotalBayar":150000,"Status":"KIRIM","is_lunas":false},
				{"ID":102,"NoNota":"NT/20260812/1-0002","TokoID":1,"NamaTokoSnapshot":"Bakery Berkah Solo","TanggalKirim":"2026-08-12","TotalBayar":200000,"Status":"KIRIM","is_lunas":false}
			]`))
		case "/api/notas/101":
			_, _ = w.Write([]byte(`{
				"ID":101,"NoNota":"NT/20260810/1-0001","TokoID":1,"NamaTokoSnapshot":"Bakery Berkah Solo","TanggalKirim":"2026-08-10",
				"JumlahKirim":150000,"JumlahRetur":0,"TotalBayar":150000,"Status":"KIRIM","is_lunas":false,
				"Details":[{"ID":1,"NotaID":101,"BarangID":1,"NamaBarangSnapshot":"Roti Tawar","BanyakKirim":10,"HargaJual":15000,"BanyakRetur":0}]
			}`))
		case "/api/notas/102":
			_, _ = w.Write([]byte(`{
				"ID":102,"NoNota":"NT/20260812/1-0002","TokoID":1,"NamaTokoSnapshot":"Bakery Berkah Solo","TanggalKirim":"2026-08-12",
				"JumlahKirim":200000,"JumlahRetur":0,"TotalBayar":200000,"Status":"KIRIM","is_lunas":false,
				"Details":[{"ID":2,"NotaID":102,"BarangID":3,"NamaBarangSnapshot":"Roti Keju","BanyakKirim":10,"HargaJual":20000,"BanyakRetur":0}]
			}`))
		case "/api/kas":
			_, _ = w.Write([]byte(`{"saldo_saat_ini":3000000,"riwayat":[]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func TestPerbaikan3_PencocokanItemTanggalDanPilihanAmbigu(t *testing.T) {
	if database.DB == nil {
		database.ConnectDB()
	}
	srv := newMockPerbaikan3Server(t)
	defer srv.Close()

	prevCfg := currentConfig
	currentConfig = Config{Port: strings.TrimPrefix(srv.URL, "http://127.0.0.1:")}
	defer func() {
		currentConfig = prevCfg
		SetIntentParserForTest(nil)
	}()

	uc := UserContext{AdminID: 7793, Role: "Superadmin", Token: "mock-token", Kanal: "web"}
	ctx := context.Background()
	cleanup := func() {
		database.DB.Where("admin_id = ?", uc.AdminID).Delete(&models.AsistenPending{})
		database.DB.Where("admin_id = ?", uc.AdminID).Delete(&models.AsistenLog{})
	}
	cleanup()
	defer cleanup()

	runWithIntent := func(userText string, intent *GeminiIntentResult) AsistenResponse {
		SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
			return intent, nil
		}))
		return HandleAsistenInput(ctx, uc, userText, nil, "")
	}

	// =========================================================================
	// 1A. [Roti Tawar 15, Roti Keju 20] + "tambah roti tawar gandum 10" = 3 item, Roti Tawar tetap 15
	//     (DRAF dan PRATINJAU)
	// =========================================================================
	for _, mode := range []string{"pratinjau", "draf"} {
		cleanup()
		p := map[string]interface{}{
			"toko": "Bakery Berkah Solo",
			"items": []interface{}{
				map[string]interface{}{"barang": "Roti Tawar", "banyak_kirim": 15},
				map[string]interface{}{"barang": "Roti Keju", "banyak_kirim": 20},
			},
		}
		if mode == "pratinjau" {
			p["tanggal_kirim"] = "2026-08-12"
		}
		r0 := runWithIntent("nota Bakery Berkah Solo roti tawar 15 roti keju 20", &GeminiIntentResult{Aksi: "tulis_buat_nota", Params: p})
		if (mode == "pratinjau" && r0.Status != "dipratinjau") || (mode == "draf" && r0.Status != "draf") {
			t.Fatalf("[1A/%s] setup gagal: %+v", mode, r0)
		}

		rAdd := runWithIntent("tambah roti tawar gandum 10", &GeminiIntentResult{
			Aksi:     "tulis_buat_nota",
			Lanjutan: true,
			Params: map[string]interface{}{
				"items": []interface{}{map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_kirim": 10}},
			},
		})
		var checkPreview string
		if mode == "pratinjau" {
			if rAdd.Status != "dipratinjau" {
				t.Fatalf("[1A/pratinjau] harus dipratinjau: %+v", rAdd)
			}
			checkPreview = rAdd.Pesan
		} else {
			if rAdd.Status != "draf" {
				t.Fatalf("[1A/draf] harus tetap draf menanyakan tanggal: %+v", rAdd)
			}
			rDone := HandleAsistenInput(ctx, uc, "tanggal 2026-08-12", nil, "")
			if rDone.Status != "dipratinjau" {
				t.Fatalf("[1A/draf->done] harus dipratinjau: %+v", rDone)
			}
			checkPreview = rDone.Pesan
		}
		if !strings.Contains(checkPreview, "Roti Tawar: 15 pcs") || !strings.Contains(checkPreview, "Roti Keju: 20 pcs") || !strings.Contains(checkPreview, "Roti Tawar Gandum: 10 pcs") {
			t.Fatalf("[1A/%s] harus ada 3 item dengan Roti Tawar tetap 15, dapat:\n%s", mode, checkPreview)
		}
	}

	// =========================================================================
	// 1B. Bahan: [Gula 2 Kg, Mentega 1 Kg] + "tambah gula halus 1 kg" = 3 bahan, Gula tetap 2 Kg
	//     dan [Gula 2 Kg, Gula Halus 1 Kg] + "gula halus tidak jadi" = Gula 2 Kg tetap ada!
	// =========================================================================
	refBahan := ReferenceData{
		Bahans: []RefBahan{
			{ID: 1, NamaBahan: "Gula", Satuan: "gr", Konversi: []RefKonversi{{NamaSatuan: "Kg", NilaiKonversi: 1000}}},
			{ID: 2, NamaBahan: "Gula Halus", Satuan: "gr", Konversi: []RefKonversi{{NamaSatuan: "Kg", NilaiKonversi: 1000}}},
			{ID: 3, NamaBahan: "Mentega", Satuan: "gr", Konversi: []RefKonversi{{NamaSatuan: "Kg", NilaiKonversi: 1000}}},
		},
	}
	resAddBahan := MergeCorrectionWithResult("tulis_catat_pembelian", nil, map[string]interface{}{
		"tanggal": "2026-08-12", "is_lunas": true,
		"items": []interface{}{
			map[string]interface{}{"bahan": "Gula", "qty": 2, "satuan": "Kg", "harga": 30000, "jenis_harga": "total"},
			map[string]interface{}{"bahan": "Mentega", "qty": 1, "satuan": "Kg", "harga": 40000, "jenis_harga": "total"},
		},
	}, map[string]interface{}{
		"items": []interface{}{
			map[string]interface{}{"bahan": "Gula Halus", "qty": 1, "satuan": "Kg", "harga": 20000, "jenis_harga": "total"},
		},
	}, "tambah gula halus 1 kg 20 ribu", refBahan, false)
	if len(resAddBahan.Params["items"].([]interface{})) != 3 {
		t.Fatalf("[1B-bahan add] harus 3 bahan, dapat %+v", resAddBahan.Params["items"])
	}
	resRemBahan := MergeCorrectionWithResult("tulis_catat_pembelian", nil, map[string]interface{}{
		"tanggal": "2026-08-12", "is_lunas": true,
		"items": []interface{}{
			map[string]interface{}{"bahan": "Gula", "qty": 2, "satuan": "Kg", "harga": 30000, "jenis_harga": "total"},
			map[string]interface{}{"bahan": "Gula Halus", "qty": 1, "satuan": "Kg", "harga": 20000, "jenis_harga": "total"},
		},
	}, map[string]interface{}{
		"items": []interface{}{
			map[string]interface{}{"bahan": "Gula Halus", "hapus": true},
		},
	}, "gula halus tidak jadi", refBahan, false)
	remBahanItems := resRemBahan.Params["items"].([]interface{})
	if len(remBahanItems) != 1 || remBahanItems[0].(map[string]interface{})["bahan"] != "Gula" {
		t.Fatalf("[1B-bahan remove] Gula harus tetap ada, dapat: %+v", remBahanItems)
	}

	// =========================================================================
	// 2. [Roti Tawar 15, Roti Tawar Gandum 20] + "roti tawar gandum tidak jadi" = Roti Tawar 15 tetap ada
	//    (DRAF dan PRATINJAU, dengan hapus:true DAN tanpa hapus:true)
	// =========================================================================
	for _, mode := range []string{"pratinjau", "draf"} {
		for _, withHapusFlag := range []bool{true, false} {
			cleanup()
			p := map[string]interface{}{
				"toko": "Bakery Berkah Solo",
				"items": []interface{}{
					map[string]interface{}{"barang": "Roti Tawar", "banyak_kirim": 15},
					map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_kirim": 20},
				},
			}
			if mode == "pratinjau" {
				p["tanggal_kirim"] = "2026-08-12"
			}
			_ = runWithIntent("nota Bakery Berkah Solo roti tawar 15 roti tawar gandum 20", &GeminiIntentResult{Aksi: "tulis_buat_nota", Params: p})

			inc := map[string]interface{}{
				"items": []interface{}{map[string]interface{}{"barang": "Roti Tawar Gandum", "hapus": true}},
			}
			if !withHapusFlag {
				inc = map[string]interface{}{
					"items": []interface{}{map[string]interface{}{"barang": "Roti Tawar", "banyak_kirim": 15}},
				}
			}
			rRem := runWithIntent("roti tawar gandum tidak jadi", &GeminiIntentResult{
				Aksi: "tulis_buat_nota", Lanjutan: true, Params: inc,
			})
			var checkPreview string
			if mode == "pratinjau" {
				if rRem.Status != "dipratinjau" {
					t.Fatalf("[2/%s/hapus=%v] harus dipratinjau: %+v", mode, withHapusFlag, rRem)
				}
				checkPreview = rRem.Pesan
			} else {
				if rRem.Status != "draf" {
					t.Fatalf("[2/%s/hapus=%v] harus tetap draf: %+v", mode, withHapusFlag, rRem)
				}
				rDone := HandleAsistenInput(ctx, uc, "tanggal 2026-08-12", nil, "")
				checkPreview = rDone.Pesan
			}
			if !strings.Contains(checkPreview, "Roti Tawar: 15 pcs") || strings.Contains(checkPreview, "Gandum") {
				t.Fatalf("[2/%s/hapus=%v] Roti Tawar 15 harus tetap ada dan Gandum terhapus:\n%s", mode, withHapusFlag, checkPreview)
			}
		}
	}

	// =========================================================================
	// 3. [Roti Tawar 15, Roti Tawar Gandum 20] + "roti tawar gandum 5 saja" = Roti Tawar 15, Gandum 5
	//    Ulangi dengan urutan daftar dibalik! (DRAF dan PRATINJAU)
	// =========================================================================
	for _, mode := range []string{"pratinjau", "draf"} {
		for _, reversed := range []bool{false, true} {
			cleanup()
			items := []interface{}{
				map[string]interface{}{"barang": "Roti Tawar", "banyak_kirim": 15},
				map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_kirim": 20},
			}
			if reversed {
				items[0], items[1] = items[1], items[0]
			}
			p := map[string]interface{}{"toko": "Bakery Berkah Solo", "items": items}
			if mode == "pratinjau" {
				p["tanggal_kirim"] = "2026-08-12"
			}
			_ = runWithIntent("nota Bakery Berkah Solo", &GeminiIntentResult{Aksi: "tulis_buat_nota", Params: p})

			rUpd := runWithIntent("roti tawar gandum 5 saja", &GeminiIntentResult{
				Aksi:     "tulis_buat_nota",
				Lanjutan: true,
				Params: map[string]interface{}{
					"items": []interface{}{map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_kirim": 5}},
				},
			})
			var checkPreview string
			if mode == "pratinjau" {
				if rUpd.Status != "dipratinjau" {
					t.Fatalf("[3/%s/rev=%v] harus dipratinjau: %+v", mode, reversed, rUpd)
				}
				checkPreview = rUpd.Pesan
			} else {
				if rUpd.Status != "draf" {
					t.Fatalf("[3/%s/rev=%v] harus tetap draf: %+v", mode, reversed, rUpd)
				}
				rDone := HandleAsistenInput(ctx, uc, "tanggal 2026-08-12", nil, "")
				checkPreview = rDone.Pesan
			}
			if !strings.Contains(checkPreview, "Roti Tawar: 15 pcs") || !strings.Contains(checkPreview, "Roti Tawar Gandum: 5 pcs") {
				t.Fatalf("[3/%s/rev=%v] harus Roti Tawar 15 & Roti Tawar Gandum 5:\n%s", mode, reversed, checkPreview)
			}
		}
	}

	// =========================================================================
	// 4. "keju 10 saja" saat ada dua barang keju ([Roti Keju 15, Donat Keju 20]) = bertanya!
	//    (DRAF dan PRATINJAU) lalu dijawab ketikan "Roti Keju" -> Roti Keju 10, Donat Keju 20!
	// =========================================================================
	for _, mode := range []string{"pratinjau", "draf"} {
		cleanup()
		p := map[string]interface{}{
			"toko": "Bakery Berkah Solo",
			"items": []interface{}{
				map[string]interface{}{"barang": "Roti Keju", "banyak_kirim": 15},
				map[string]interface{}{"barang": "Donat Keju", "banyak_kirim": 20},
			},
		}
		if mode == "pratinjau" {
			p["tanggal_kirim"] = "2026-08-12"
		}
		_ = runWithIntent("nota Bakery Berkah Solo roti keju 15 donat keju 20", &GeminiIntentResult{Aksi: "tulis_buat_nota", Params: p})

		rAmb := runWithIntent("keju 10 saja", &GeminiIntentResult{
			Aksi:     "tulis_buat_nota",
			Lanjutan: true,
			Params: map[string]interface{}{
				"items": []interface{}{map[string]interface{}{"barang": "keju", "banyak_kirim": 10}},
			},
		})
		if rAmb.Status != "draf" || len(rAmb.Tombol) != 2 {
			t.Fatalf("[4/%s] 'keju 10 saja' dengan 2 barang keju harus bertanya dengan 2 tombol, dapat: %+v", mode, rAmb)
		}
		// Jawab pilihan ambigu dengan KETIKAN "Roti Keju"
		rChosen := HandleAsistenInput(ctx, uc, "Roti Keju", nil, "")
		var checkPreview string
		if mode == "pratinjau" {
			if rChosen.Status != "dipratinjau" {
				t.Fatalf("[4/%s] setelah jawab 'Roti Keju' harus dipratinjau: %+v", mode, rChosen)
			}
			checkPreview = rChosen.Pesan
		} else {
			if rChosen.Status != "draf" || !strings.Contains(strings.ToLower(rChosen.Pesan), "tanggal") {
				t.Fatalf("[4/%s] setelah jawab 'Roti Keju' pada draf harus menanyakan tanggal: %+v", mode, rChosen)
			}
			rDone := HandleAsistenInput(ctx, uc, "tanggal 2026-08-12", nil, "")
			checkPreview = rDone.Pesan
		}
		if !strings.Contains(checkPreview, "Roti Keju: 10 pcs") || !strings.Contains(checkPreview, "Donat Keju: 20 pcs") {
			t.Fatalf("[4/%s] hasil akhir harus Roti Keju 10 & Donat Keju 20:\n%s", mode, checkPreview)
		}
	}

	// =========================================================================
	// 5. Retur toko sama tetapi tanggal berbeda, lanjutan=true -> nota lama (#101) TIDAK terpilih!
	//    (DRAF dan PRATINJAU) + uji ubah tanggal saat BUAT nota tetap koreksi!
	// =========================================================================
	for _, mode := range []string{"pratinjau", "draf"} {
		cleanup()
		if mode == "pratinjau" {
			r1 := runWithIntent("retur Bakery Berkah Solo tanggal 2026-08-10 roti tawar 1", &GeminiIntentResult{
				Aksi: "tulis_ubah_nota",
				Params: map[string]interface{}{
					"toko": "Bakery Berkah Solo", "tanggal": "2026-08-10",
					"items": []interface{}{map[string]interface{}{"barang": "Roti Tawar", "banyak_retur": 1}},
				},
			})
			if r1.Status != "dipratinjau" || !strings.Contains(r1.Pesan, "NT/20260810/1-0001") {
				t.Fatalf("[5/%s] setup retur 2026-08-10 gagal: %+v", mode, r1)
			}
		} else {
			r1 := runWithIntent("ubah nota Bakery Berkah Solo tanggal 2026-08-10", &GeminiIntentResult{
				Aksi:   "tulis_ubah_nota",
				Params: map[string]interface{}{"toko": "Bakery Berkah Solo", "tanggal": "2026-08-10"},
			})
			if r1.Status != "draf" {
				t.Fatalf("[5/%s] setup draf ubah nota 2026-08-10 gagal: %+v", mode, r1)
			}
		}

		// Retur toko SAMA, tanggal BERBEDA (2026-08-12), bahkan dengan lanjutan=true dan nota_id/no_nota lama terbawa!
		r2 := runWithIntent("retur Bakery Berkah Solo tanggal 2026-08-12 roti keju 2", &GeminiIntentResult{
			Aksi:     "tulis_ubah_nota",
			Lanjutan: true,
			Params: map[string]interface{}{
				"nota_id": 101,
				"no_nota": "NT/20260810/1-0001",
				"toko":    "Bakery Berkah Solo",
				"tanggal": "2026-08-12",
				"items":   []interface{}{map[string]interface{}{"barang": "Roti Keju", "banyak_retur": 2}},
			},
		})
		if r2.Status != "dipratinjau" || !strings.Contains(r2.Pesan, "NT/20260812/1-0002") || strings.Contains(r2.Pesan, "NT/20260810/1-0001") || strings.Contains(r2.Pesan, "Roti Tawar") {
			t.Fatalf("[5/%s] retur toko sama tanggal berbeda harus memilih NT/20260812/1-0002 tanpa data #101:\n%s", mode, r2.Pesan)
		}
	}

	// Mengubah tanggal nota yang sedang DIBUAT tetap dianggap koreksi (items & toko tetap ada!)
	cleanup()
	_ = runWithIntent("buat nota Bakery Berkah Solo tanggal 2026-08-10 roti tawar 15", &GeminiIntentResult{
		Aksi: "tulis_buat_nota",
		Params: map[string]interface{}{
			"toko": "Bakery Berkah Solo", "tanggal_kirim": "2026-08-10",
			"items": []interface{}{map[string]interface{}{"barang": "Roti Tawar", "banyak_kirim": 15}},
		},
	})
	rChgDate := runWithIntent("ubah tanggal jadi 2026-08-12", &GeminiIntentResult{
		Aksi: "tulis_buat_nota", Lanjutan: true,
		Params: map[string]interface{}{"tanggal_kirim": "2026-08-12"},
	})
	if rChgDate.Status != "dipratinjau" || !strings.Contains(rChgDate.Pesan, "12 Agu 2026") || !strings.Contains(rChgDate.Pesan, "Roti Tawar: 15 pcs") {
		t.Fatalf("[5-buat-nota-ubah-tgl] ubah tanggal pada buat nota harus tetap koreksi:\n%s", rChgDate.Pesan)
	}

	// =========================================================================
	// 6. Toko "berkah" ambigu -> dijawab ketikan "Bakery Berkah Solo" = tanggal & items tetap ada!
	//    + uji jalur suara + uji perintah lengkap baru saat draf ambigu tetap jadi permintaan baru!
	// =========================================================================
	// 6a. Jawaban ketikan langsung ("Bakery Berkah Solo")
	cleanup()
	rAmbToko := runWithIntent("buat nota berkah tanggal 2026-08-12 roti tawar gandum 10", &GeminiIntentResult{
		Aksi: "tulis_buat_nota",
		Params: map[string]interface{}{
			"toko": "berkah", "tanggal_kirim": "2026-08-12",
			"items": []interface{}{map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_kirim": 10}},
		},
	})
	if rAmbToko.Status != "draf" || len(rAmbToko.Tombol) < 2 {
		t.Fatalf("[6a] toko 'berkah' harus ambigu dengan minimal 2 pilihan: %+v", rAmbToko)
	}
	rAnsText := HandleAsistenInput(ctx, uc, "Bakery Berkah Solo", nil, "")
	if rAnsText.Status != "dipratinjau" || !strings.Contains(rAnsText.Pesan, "Bakery Berkah Solo") || !strings.Contains(rAnsText.Pesan, "12 Agu 2026") || !strings.Contains(rAnsText.Pesan, "Roti Tawar Gandum: 10 pcs") {
		t.Fatalf("[6a] jawab ketikan 'Bakery Berkah Solo' harus mempertahankan tanggal & items:\n%s", rAnsText.Pesan)
	}

	// 6b. Jawaban lewat suara (audioBytes + Transkrip "Bakery Berkah Solo")
	cleanup()
	_ = runWithIntent("buat nota berkah tanggal 2026-08-12 roti tawar gandum 10", &GeminiIntentResult{
		Aksi: "tulis_buat_nota",
		Params: map[string]interface{}{
			"toko": "berkah", "tanggal_kirim": "2026-08-12",
			"items": []interface{}{map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_kirim": 10}},
		},
	})
	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
		return &GeminiIntentResult{
			Aksi:      "tulis_buat_nota",
			Lanjutan:  false, // bahkan jika Gemini lupa set lanjutan=true!
			Transkrip: "Bakery Berkah Solo",
			Params:    map[string]interface{}{"toko": "Bakery Berkah Solo"},
		}, nil
	}))
	rAnsVoice := HandleAsistenInput(ctx, uc, "", []byte("dummy-ogg"), "audio/ogg")
	if rAnsVoice.Status != "dipratinjau" || !strings.Contains(rAnsVoice.Pesan, "Bakery Berkah Solo") || !strings.Contains(rAnsVoice.Pesan, "12 Agu 2026") || !strings.Contains(rAnsVoice.Pesan, "Roti Tawar Gandum: 10 pcs") {
		t.Fatalf("[6b] jawab suara 'Bakery Berkah Solo' harus mempertahankan tanggal & items:\n%s", rAnsVoice.Pesan)
	}

	// 6c. Perintah lengkap baru saat draf sedang menunggu pilihan ambigu -> tetap permintaan BARU!
	cleanup()
	_ = runWithIntent("buat nota berkah tanggal 2026-08-12 roti tawar gandum 10", &GeminiIntentResult{
		Aksi: "tulis_buat_nota",
		Params: map[string]interface{}{
			"toko": "berkah", "tanggal_kirim": "2026-08-12",
			"items": []interface{}{map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_kirim": 10}},
		},
	})
	rNewCmd := runWithIntent("buat nota Toko B roti keju 5", &GeminiIntentResult{
		Aksi:     "tulis_buat_nota",
		Lanjutan: false,
		Params: map[string]interface{}{
			"toko":  "Toko B",
			"items": []interface{}{map[string]interface{}{"barang": "Roti Keju", "banyak_kirim": 5}},
		},
	})
	if rNewCmd.Status != "draf" || !strings.Contains(strings.ToLower(rNewCmd.Pesan), "tanggal") {
		t.Fatalf("[6c] perintah lengkap baru saat draf ambigu harus jadi permintaan baru (tanya tanggal): %+v", rNewCmd)
	}
	_, dNew := GetActiveDraft(database.DB, uc.AdminID, uc.Kanal, time.Now())
	dNewJSON, _ := json.Marshal(dNew.Params)
	if strings.Contains(string(dNewJSON), "2026-08-12") || strings.Contains(string(dNewJSON), "Gandum") {
		t.Fatalf("[6c] perintah baru tidak boleh membawa tanggal/items draf lama: %s", string(dNewJSON))
	}
}

func TestLiveGeminiPerbaikan3(t *testing.T) {
	if os.Getenv("RUN_LIVE_GEMINI_3") != "1" {
		t.Skip("set RUN_LIVE_GEMINI_3=1 untuk menjalankan uji Gemini asli Perbaikan 3 (maks 8 panggilan)")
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
	ref := FetchReferenceData(ctx, uc)

	type live3Res struct {
		No          int    `json:"no"`
		Nama        string `json:"nama"`
		KonteksAwal string `json:"konteks_awal"`
		Ucapan      string `json:"ucapan"`
		GeminiJSON  string `json:"gemini_json"`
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
	var results []live3Res

	callLive := func(ucapan string) (AsistenResponse, *GeminiIntentResult, error) {
		if rec.callCount > 0 {
			time.Sleep(7 * time.Second)
		}
		rec.lastIntent = nil
		rec.lastErr = nil
		resp := HandleAsistenInput(ctx, uc, ucapan, nil, "")
		return resp, rec.lastIntent, rec.lastErr
	}
	clearCtx := func() {
		CancelActiveDrafts(database.DB, uc.AdminID, uc.Kanal)
		CancelActivePreviews(database.DB, uc.AdminID, uc.Kanal)
	}

	// 1. Tambah barang mirip tanpa menimpa item lama ([Roti Sobek Susu 15, Chiffon 20] + "tambah roti tawar gandum 10")
	clearCtx()
	prep1 := prepareBuatNota(ctx, uc, map[string]interface{}{
		"toko": "Bakery Berkah Solo", "tanggal_kirim": "2026-08-12",
		"items": []interface{}{
			map[string]interface{}{"barang": "Roti Sobek Susu", "banyak_kirim": 15},
			map[string]interface{}{"barang": "Chiffon", "banyak_kirim": 20},
		},
	}, ref)
	_, _ = SavePendingPreview(database.DB, uc, "tulis_buat_nota", prep1, prep1.DraftParams, time.Now())
	u1 := "tambah roti tawar gandum 10"
	r1, g1, e1 := callLive(u1)
	h1, c1 := "GAGAL", ""
	if e1 != nil {
		h1, c1 = "BELUM TERUJI", e1.Error()
	} else if r1.Status == "dipratinjau" && strings.Contains(r1.Pesan, "Roti Sobek Susu: 15 pcs") && strings.Contains(r1.Pesan, "Chiffon: 20 pcs") && strings.Contains(r1.Pesan, "Roti Tawar Gandum: 10 pcs") {
		h1, c1 = "LULUS", "Menjadi 3 item; Roti Sobek Susu tetap 15 pcs, Chiffon tetap 20 pcs, Roti Tawar Gandum 10 pcs."
	} else {
		c1 = "Status=" + r1.Status + ", pesan=" + truncateStr(r1.Pesan, 180)
	}
	results = append(results, live3Res{1, "Tambah barang mirip (3 item utuh)", "PRATINJAU Bakery Berkah Solo: Roti Sobek Susu 15, Chiffon 20", u1, toJSON(g1), errStr(e1), r1.Status, r1.Pesan, h1, c1})
	t.Logf("[1] %s | JSON=%s | status=%s", h1, toJSON(g1), r1.Status)

	// 2. Hapus satu dari dua barang mirip ([Roti Sobek Susu 15, Roti Tawar Gandum 20] + "roti tawar gandum tidak jadi")
	clearCtx()
	prep2 := prepareBuatNota(ctx, uc, map[string]interface{}{
		"toko": "Bakery Berkah Solo", "tanggal_kirim": "2026-08-12",
		"items": []interface{}{
			map[string]interface{}{"barang": "Roti Sobek Susu", "banyak_kirim": 15},
			map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_kirim": 20},
		},
	}, ref)
	_, _ = SavePendingPreview(database.DB, uc, "tulis_buat_nota", prep2, prep2.DraftParams, time.Now())
	u2 := "roti tawar gandum tidak jadi"
	r2, g2, e2 := callLive(u2)
	h2, c2 := "GAGAL", ""
	if e2 != nil {
		h2, c2 = "BELUM TERUJI", e2.Error()
	} else if r2.Status == "dipratinjau" && strings.Contains(r2.Pesan, "Roti Sobek Susu: 15 pcs") && !strings.Contains(r2.Pesan, "Roti Tawar Gandum") {
		h2, c2 = "LULUS", "Roti Tawar Gandum dihapus; Roti Sobek Susu 15 pcs tetap ada (tidak terhapus ganda)."
	} else {
		c2 = "Status=" + r2.Status + ", pesan=" + truncateStr(r2.Pesan, 180)
	}
	results = append(results, live3Res{2, "Hapus 1 dari 2 barang mirip", "PRATINJAU Bakery Berkah Solo: Roti Sobek Susu 15, Roti Tawar Gandum 20", u2, toJSON(g2), errStr(e2), r2.Status, r2.Pesan, h2, c2})
	t.Logf("[2] %s | JSON=%s | status=%s", h2, toJSON(g2), r2.Status)

	// 3. Ubah satu dari dua barang mirip ([Roti Sobek Susu 15, Roti Tawar Gandum 20] + "roti tawar gandum 5 saja")
	clearCtx()
	_, _ = SavePendingPreview(database.DB, uc, "tulis_buat_nota", prep2, prep2.DraftParams, time.Now())
	u3 := "roti tawar gandum 5 saja"
	r3, g3, e3 := callLive(u3)
	h3, c3 := "GAGAL", ""
	if e3 != nil {
		h3, c3 = "BELUM TERUJI", e3.Error()
	} else if r3.Status == "dipratinjau" && strings.Contains(r3.Pesan, "Roti Sobek Susu: 15 pcs") && strings.Contains(r3.Pesan, "Roti Tawar Gandum: 5 pcs") {
		h3, c3 = "LULUS", "Roti Tawar Gandum berubah jadi 5 pcs, Roti Sobek Susu tetap 15 pcs."
	} else {
		c3 = "Status=" + r3.Status + ", pesan=" + truncateStr(r3.Pesan, 180)
	}
	results = append(results, live3Res{3, "Ubah 1 dari 2 barang mirip", "PRATINJAU Bakery Berkah Solo: Roti Sobek Susu 15, Roti Tawar Gandum 20", u3, toJSON(g3), errStr(e3), r3.Status, r3.Pesan, h3, c3})
	t.Logf("[3] %s | JSON=%s | status=%s", h3, toJSON(g3), r3.Status)

	// 4. Koreksi ambigu saat ada dua barang mirip ("roti 10 saja" pada [Roti Sobek Susu 15, Roti Tawar Gandum 20]) -> bertanya, lalu dijawab ketikan!
	clearCtx()
	_, _ = SavePendingPreview(database.DB, uc, "tulis_buat_nota", prep2, prep2.DraftParams, time.Now())
	u4 := "roti 10 saja"
	r4, g4, e4 := callLive(u4)
	h4, c4 := "GAGAL", ""
	if e4 != nil {
		h4, c4 = "BELUM TERUJI", e4.Error()
	} else if (r4.Status == "draf" && len(r4.Tombol) == 2) || r4.Status == "tanya_balik" {
		if r4.Status == "draf" && len(r4.Tombol) == 2 {
			r4Follow := HandleAsistenInput(ctx, uc, "Roti Sobek Susu", nil, "")
			if r4Follow.Status == "dipratinjau" && strings.Contains(r4Follow.Pesan, "Roti Sobek Susu: 10 pcs") && strings.Contains(r4Follow.Pesan, "Roti Tawar Gandum: 20 pcs") {
				h4, c4 = "LULUS", "Bertanya pilihan 2 barang roti (tidak menebak); dijawab ketikan 'Roti Sobek Susu' -> Roti Sobek Susu 10, Roti Tawar Gandum 20."
			} else {
				c4 = "Follow-up ketikan gagal: " + r4Follow.Pesan
			}
		} else {
			h4, c4 = "LULUS", "Gemini bertanya balik karena 'roti' ambigu antara dua barang roti (tidak menebak)."
		}
	} else {
		c4 = "Harusnya bertanya, dapat status=" + r4.Status + ", pesan=" + truncateStr(r4.Pesan, 150)
	}
	results = append(results, live3Res{4, "Koreksi ambigu 'roti 10 saja' (2 barang roti)", "PRATINJAU Bakery Berkah Solo: Roti Sobek Susu 15, Roti Tawar Gandum 20", u4, toJSON(g4), errStr(e4), r4.Status, r4.Pesan, h4, c4})
	t.Logf("[4] %s | JSON=%s | status=%s", h4, toJSON(g4), r4.Status)

	// 5. Retur toko SAMA (Pojok) tetapi tanggal BERBEDA (2026-05-05 -> 2026-05-06)
	clearCtx()
	prep5 := prepareUbahNota(ctx, uc, map[string]interface{}{
		"no_nota": "NT/20260505/9-0010",
		"items":   []interface{}{map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_retur": 1}},
	}, ref)
	if !prep5.Ready {
		t.Fatalf("gagal seed pratinjau retur Pojok 2026-05-05: %+v", prep5)
	}
	_, _ = SavePendingPreview(database.DB, uc, "tulis_ubah_nota", prep5, prep5.DraftParams, time.Now())
	u5 := "retur Pojok tanggal 2026-05-06 chiffon 2"
	r5, g5, e5 := callLive(u5)
	h5, c5 := "GAGAL", ""
	if e5 != nil {
		h5, c5 = "BELUM TERUJI", e5.Error()
	} else if r5.Status == "dipratinjau" && strings.Contains(r5.Pesan, "NT/20260506/9-0011") && !strings.Contains(r5.Pesan, "NT/20260505/9-0010") {
		h5, c5 = "LULUS", "Retur Pojok tanggal 2026-05-06 memilih NT/20260506/9-0011 (nota lama 2026-05-05 tidak terpilih)."
	} else {
		c5 = "Status=" + r5.Status + ", pesan=" + truncateStr(r5.Pesan, 180)
	}
	results = append(results, live3Res{5, "Retur toko sama tanggal berbeda (Pojok)", "PRATINJAU retur NT/20260505/9-0010 (Pojok, 2026-05-05)", u5, toJSON(g5), errStr(e5), r5.Status, r5.Pesan, h5, c5})
	t.Logf("[5] %s | JSON=%s | status=%s", h5, toJSON(g5), r5.Status)

	// 6. Toko ambigu ("tes sikl" -> Tes Siklus vs Tes Siklus Dua) lalu dijawab ketikan "Tes Siklus Dua"
	clearCtx()
	u6 := "buat nota tes sikl tanggal 2026-08-12 roti tawar gandum 10"
	r6, g6, e6 := callLive(u6)
	h6, c6 := "GAGAL", ""
	if e6 != nil {
		h6, c6 = "BELUM TERUJI", e6.Error()
	} else if r6.Status == "draf" && len(r6.Tombol) >= 2 {
		// Jawab lewat KETIKAN (bukan klik tombol!) -> tanggal & items wajib tetap ada!
		r6Ans := HandleAsistenInput(ctx, uc, "Tes Siklus Dua", nil, "")
		if r6Ans.Status == "dipratinjau" && strings.Contains(r6Ans.Pesan, "Tes Siklus Dua") && strings.Contains(r6Ans.Pesan, "12 Agu 2026") && strings.Contains(r6Ans.Pesan, "Roti Tawar Gandum: 10 pcs") {
			h6, c6 = "LULUS", "Toko 'tes sikl' ambigu (2 tombol); dijawab ketikan 'Tes Siklus Dua' -> dipratinjau dengan tanggal 12 Agu 2026 & Roti Tawar Gandum 10 pcs tetap utuh."
		} else {
			c6 = "Jawaban ketikan gagal melengkapi draf: status=" + r6Ans.Status + " pesan=" + truncateStr(r6Ans.Pesan, 150)
		}
	} else {
		c6 = "Harusnya draf pilihan toko ambigu, dapat status=" + r6.Status + ", pesan=" + truncateStr(r6.Pesan, 150)
	}
	results = append(results, live3Res{6, "Toko ambigu dijawab ketikan (tanggal & items utuh)", "(kosong)", u6 + " -> ketik 'Tes Siklus Dua'", toJSON(g6), errStr(e6), r6.Status, r6.Pesan, h6, c6})
	t.Logf("[6] %s | JSON=%s | status=%s", h6, toJSON(g6), r6.Status)

	// 7. Mengubah tanggal nota yang sedang DIBUAT tetap dianggap koreksi (toko & items tetap ada!)
	clearCtx()
	prep7 := prepareBuatNota(ctx, uc, map[string]interface{}{
		"toko": "Bakery Berkah Solo", "tanggal_kirim": "2026-08-10",
		"items": []interface{}{map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_kirim": 15}},
	}, ref)
	_, _ = SavePendingPreview(database.DB, uc, "tulis_buat_nota", prep7, prep7.DraftParams, time.Now())
	u7 := "ubah tanggal jadi 2026-08-15"
	r7, g7, e7 := callLive(u7)
	h7, c7 := "GAGAL", ""
	if e7 != nil {
		h7, c7 = "BELUM TERUJI", e7.Error()
	} else if r7.Status == "dipratinjau" && strings.Contains(r7.Pesan, "15 Agu 2026") && strings.Contains(r7.Pesan, "Bakery Berkah Solo") && strings.Contains(r7.Pesan, "Roti Tawar Gandum: 15 pcs") {
		h7, c7 = "LULUS", "Mengubah tanggal pada nota yang sedang dibuat tetap diproses sebagai koreksi (toko & items utuh)."
	} else {
		c7 = "Status=" + r7.Status + ", pesan=" + truncateStr(r7.Pesan, 180)
	}
	results = append(results, live3Res{7, "Ubah tanggal nota yang sedang dibuat (koreksi)", "PRATINJAU nota Bakery Berkah Solo 2026-08-10 Roti Tawar Gandum 15", u7, toJSON(g7), errStr(e7), r7.Status, r7.Pesan, h7, c7})
	t.Logf("[7] %s | JSON=%s | status=%s", h7, toJSON(g7), r7.Status)

	if rec.callCount > 8 {
		t.Fatalf("total panggilan Gemini (%d) melebihi batas maksimal 8!", rec.callCount)
	}

	if outJSON := os.Getenv("OUT_LIVE_3_JSON"); outJSON != "" {
		b, _ := json.MarshalIndent(map[string]interface{}{
			"model":      cfg.GeminiModel,
			"total_call": rec.callCount,
			"timestamp":  time.Now().Format("2006-01-02 15:04:05"),
			"results":    results,
		}, "", "  ")
		_ = os.WriteFile(outJSON, b, 0644)
	}
	t.Logf("Total panggilan Gemini asli Perbaikan 3: %d (maks 8)", rec.callCount)
}

func TestLiveGeminiPerbaikan3Case6(t *testing.T) {
	if os.Getenv("RUN_LIVE_GEMINI_3_CASE6") != "1" {
		t.Skip("set RUN_LIVE_GEMINI_3_CASE6=1 untuk uji skenario #6 (1 panggilan, total 8/8)")
	}
	if database.DB == nil {
		database.ConnectDB()
	}
	cfg := LoadConfigFromEnv()
	if !cfg.IsAktif() {
		t.Fatalf("Asisten tidak aktif (model=%q)", cfg.GeminiModel)
	}
	currentConfig = cfg
	rateLimiter.Reset()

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
	ref := FetchReferenceData(ctx, uc)

	CancelActiveDrafts(database.DB, uc.AdminID, uc.Kanal)
	CancelActivePreviews(database.DB, uc.AdminID, uc.Kanal)

	// 1. Seed draf toko ambigu ("tes sikl" -> Tes Siklus / Tes Siklus Dua) dengan tanggal & items lengkap
	prepAmb := prepareBuatNota(ctx, uc, map[string]interface{}{
		"toko":          "tes sikl",
		"tanggal_kirim": "2026-08-12",
		"items":         []interface{}{map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_kirim": 10}},
	}, ref)
	if !prepAmb.NeedsInput || len(prepAmb.Tombol) < 2 {
		t.Fatalf("seed draf toko ambigu gagal: %+v", prepAmb)
	}
	SaveDraft(database.DB, uc, "tulis_buat_nota", prepAmb, prepAmb.DraftParams, time.Now())

	// 2. Jawab pilihan ambigu dengan kalimat bebas lewat Gemini ASLI ("yang Tes Siklus Dua ya")
	rAns := HandleAsistenInput(ctx, uc, "yang Tes Siklus Dua ya", nil, "")
	b, _ := json.Marshal(rec.lastIntent)
	t.Logf("[6-live] calls=%d | err=%v | JSON=%s | status=%s\n%s",
		rec.callCount, rec.lastErr, string(b), rAns.Status, rAns.Pesan)
	if rec.lastErr != nil {
		t.Fatalf("Gemini error: %v", rec.lastErr)
	}
	if rAns.Status != "dipratinjau" || !strings.Contains(rAns.Pesan, "Tes Siklus Dua") || !strings.Contains(rAns.Pesan, "12 Agu 2026") || !strings.Contains(rAns.Pesan, "Roti Tawar Gandum: 10 pcs") {
		t.Fatalf("jawaban pilihan ambigu gagal mempertahankan tanggal & items: status=%s pesan=%s", rAns.Status, rAns.Pesan)
	}
	if outPath := os.Getenv("OUT_LIVE_3_CASE6_JSON"); outPath != "" {
		outBytes, _ := json.MarshalIndent(map[string]interface{}{
			"no":          6,
			"nama":        "Jawab draf toko ambigu lewat teks alami via Gemini asli",
			"konteks":     "DRAF nota toko='tes sikl' (Tes Siklus / Tes Siklus Dua), tanggal=2026-08-12, Roti Tawar Gandum 10",
			"ucapan":      "yang Tes Siklus Dua ya",
			"gemini_json": string(b),
			"status_resp": rAns.Status,
			"pesan_resp":  rAns.Pesan,
			"hasil":       "LULUS",
			"total_call":  rec.callCount,
		}, "", "  ")
		_ = os.WriteFile(outPath, outBytes, 0644)
	}
}



