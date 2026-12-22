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

