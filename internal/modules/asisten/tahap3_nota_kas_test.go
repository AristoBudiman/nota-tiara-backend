package asisten

import (
	"backend/internal/database"
	"backend/models"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

type funcIntentParser func(ctx context.Context, systemPrompt, userText string, audioBytes []byte, audioMime string) (*GeminiIntentResult, error)

func (f funcIntentParser) ParseIntent(ctx context.Context, systemPrompt, userText string, audioBytes []byte, audioMime string) (*GeminiIntentResult, error) {
	return f(ctx, systemPrompt, userText, audioBytes, audioMime)
}

func TestTahap3D4aUnit(t *testing.T) {
	ref := ReferenceData{
		Tokos: []RefToko{
			{ID: 1, NamaToko: "Toko Maju Jaya"},
			{ID: 2, NamaToko: "Toko Maju Bersama"},
			{ID: 3, NamaToko: "Bakery Berkah Solo"},
		},
		Barangs: []RefBarang{
			{ID: 1, NamaBarang: "Roti Tawar Gandum", HargaDefault: 17000},
		},
	}
	uc := UserContext{AdminID: 1, Role: "Superadmin", Kanal: "web"}

	// 1. Ucapan hanya menyebut toko ("nota Toko Maju") -> wajib tanya tanggal & barang, BUKAN pratinjau
	res1 := prepareBuatNota(context.Background(), uc, map[string]interface{}{"toko": "Toko Maju"}, ref)
	if !res1.NeedsInput || res1.Ready {
		t.Fatalf("harus NeedsInput (tanya tanggal & barang), bukan Ready: %+v", res1)
	}
	if !strings.Contains(strings.ToLower(res1.Message), "tanggal") || !strings.Contains(strings.ToLower(res1.Message), "barang") {
		t.Fatalf("pesan harus menanyakan tanggal dan barang: %s", res1.Message)
	}
	if len(res1.Tombol) < 3 {
		t.Fatalf("harus menampilkan tombol cepat tanggal (Hari ini, Kemarin, Tanggal lain), dapat %d", len(res1.Tombol))
	}

	// 2. Ucapan menyebut toko + barang TANPA tanggal -> DILARANG otomatis memakai hari ini!
	res2 := prepareBuatNota(context.Background(), uc, map[string]interface{}{
		"toko": "Bakery Berkah Solo",
		"items": []interface{}{
			map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_kirim": 10},
		},
	}, ref)
	if !res2.NeedsInput || res2.Ready {
		t.Fatalf("tanpa tanggal tidak boleh otomatis memakai hari ini: %+v", res2)
	}
	if !strings.Contains(strings.ToLower(res2.Message), "tanggal") {
		t.Fatalf("harus menanyakan tanggal: %s", res2.Message)
	}

	// 3. Ucapan ambigu (dua toko mirip "Toko Maju") saat tanggal & barang lengkap -> tanya pilihan toko!
	res3 := prepareBuatNota(context.Background(), uc, map[string]interface{}{
		"toko":          "Toko Maju",
		"tanggal_kirim": "2026-08-10",
		"items": []interface{}{
			map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_kirim": 10},
		},
	}, ref)
	if !res3.NeedsInput || res3.Ready || len(res3.Tombol) < 2 {
		t.Fatalf("toko ambigu harus menampilkan tombol pilihan toko: %+v", res3)
	}

	// 4. Kas tanpa tanggal/keterangan/kategori -> tidak boleh otomatis mengisi
	res4 := prepareCatatKas(context.Background(), uc, map[string]interface{}{
		"jenis":   "KELUAR",
		"nominal": 50000,
	}, ref)
	if !res4.NeedsInput || res4.Ready {
		t.Fatalf("kas kurang isian wajib harus NeedsInput: %+v", res4)
	}

	// 5. Angka negatif ditolak
	res5 := prepareCatatKas(context.Background(), uc, map[string]interface{}{
		"jenis":      "KELUAR",
		"kategori":   "RUMAH_TANGGA",
		"nominal":    -5000,
		"tanggal":    "2026-08-10",
		"keterangan": "tes negatif",
	}, ref)
	if !res5.Rejected {
		t.Fatalf("nominal negatif harus ditolak: %+v", res5)
	}
}

func getMasterKasSaldo(t *testing.T) float64 {
	t.Helper()
	var mk models.MasterKas
	if err := database.DB.First(&mk, 1).Error; err != nil {
		t.Fatalf("gagal baca master_kas: %v", err)
	}
	return mk.Saldo
}

func setKasSync(t *testing.T, enabled bool) {
	t.Helper()
	val := "false"
	if enabled {
		val = "true"
	}
	if err := database.DB.Model(&models.PengaturanSistem{}).Where("key = ?", "ENABLE_KAS_SYNC").Update("value", val).Error; err != nil {
		t.Fatalf("gagal ubah ENABLE_KAS_SYNC: %v", err)
	}
}

func TestTahap3NotaKasIntegration(t *testing.T) {
	if os.Getenv("RUN_ASISTEN_INTEGRATION") != "1" {
		t.Skip("set RUN_ASISTEN_INTEGRATION=1 untuk menjalankan uji integrasi Tahap 3")
	}

	if database.DB == nil {
		database.ConnectDB()
	}
	currentConfig = LoadConfigFromEnv()
	if currentConfig.Port == "" {
		currentConfig.Port = "3000"
	}

	// Ambil admin Superadmin #1 dan buat JWT segar
	authInfo, err := GenerateTelegramJWT(database.DB, 1, time.Now())
	if err != nil {
		t.Fatalf("gagal buat JWT admin #1: %v", err)
	}
	uc := UserContext{
		AdminID:     authInfo.Admin.ID,
		Role:        authInfo.RoleName,
		Permissions: authInfo.Permissions,
		Token:       authInfo.Token,
		Kanal:       "web",
	}
	ctx := context.Background()

	var report []string
	logStep := func(title, detail string) {
		report = append(report, fmt.Sprintf("## %s\n%s\n", title, detail))
		t.Logf("[%s] %s", title, detail)
	}

	// Helper menjalankan satu aksi tulis melalui HandleAsistenInput dengan intent deterministik
	runIntent := func(userText string, intent *GeminiIntentResult) AsistenResponse {
		SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
			return intent, nil
		}))
		defer SetIntentParserForTest(nil)
		return HandleAsistenInput(ctx, uc, userText, nil, "")
	}

	// ================================================================
	// SKENARIO 1: D4a — Ucapan tidak lengkap (hanya toko, dan tanpa tanggal) + draf + batal
	// ================================================================
	r1a := runIntent("nota Bakery Berkah Solo", &GeminiIntentResult{
		Aksi:   "tulis_buat_nota",
		Params: map[string]interface{}{"toko": "Bakery Berkah Solo"},
	})
	if r1a.Status != "draf" || r1a.PendingID != "" {
		t.Fatalf("S1a harus status=draf tanpa pending_id pratinjau, dapat: %+v", r1a)
	}
	if len(r1a.Tombol) < 3 {
		t.Fatalf("S1a harus menampilkan tombol cepat tanggal, dapat: %+v", r1a.Tombol)
	}
	// Batalkan draf
	r1Cancel := HandleAsistenInput(ctx, uc, "batal", nil, "")
	if r1Cancel.Status != "dibatalkan" {
		t.Fatalf("S1a batal draf harus status=dibatalkan, dapat: %+v", r1Cancel)
	}

	// Ucapan dengan barang tapi TANPA tanggal -> tidak boleh otomatis memakai hari ini
	r1b := runIntent("nota Bakery Berkah Solo roti tawar gandum 10", &GeminiIntentResult{
		Aksi: "tulis_buat_nota",
		Params: map[string]interface{}{
			"toko":  "Bakery Berkah Solo",
			"items": []interface{}{map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_kirim": 10}},
		},
	})
	if r1b.Status != "draf" || !strings.Contains(strings.ToLower(r1b.Pesan), "tanggal") {
		t.Fatalf("S1b tanpa tanggal harus menanyakan tanggal, dapat: %+v", r1b)
	}
	// Gabungkan jawaban tombol cepat tanggal -> harus langsung jadi pratinjau!
	r1c := HandleAsistenInput(ctx, uc, "tanggal 2026-08-12", nil, "")
	if r1c.Status != "dipratinjau" || r1c.PendingID == "" {
		t.Fatalf("S1c setelah melengkapi tanggal harus menjadi pratinjau, dapat: %+v", r1c)
	}
	_ = HandleKonfirmasi(ctx, uc, r1c.PendingID, "batal")
	logStep("1. D4a Isian Wajib & Draf", fmt.Sprintf(
		"- Input hanya toko (`nota Bakery Berkah Solo`) → status `%s`, pesan: `%s`, tombol cepat tanggal: %d buah.\n- Batal draf → status `%s`.\n- Input toko+barang tanpa tanggal → status `%s`, pesan: `%s` (tidak otomatis hari ini).\n- Jawab tombol cepat `tanggal 2026-08-12` → digabung ke draf menjadi status `%s` (LULUS).",
		r1a.Status, r1a.Pesan, len(r1a.Tombol), r1Cancel.Status, r1b.Status, r1b.Pesan, r1c.Status))

	// ================================================================
	// SKENARIO 2: Buat nota lewat asisten vs route langsung (total & detail harus sama)
	// ================================================================
	setKasSync(t, false)
	r2Prev := runIntent("Buat nota Bakery Berkah Solo tanggal 2026-08-12 roti tawar gandum 10 dan bolu gulung cokelat 5", &GeminiIntentResult{
		Aksi: "tulis_buat_nota",
		Params: map[string]interface{}{
			"toko":          "Bakery Berkah Solo",
			"tanggal_kirim": "2026-08-12",
			"items": []interface{}{
				map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_kirim": 10},
				map[string]interface{}{"barang": "Bolu Gulung Cokelat", "banyak_kirim": 5},
			},
		},
	})
	if r2Prev.Status != "dipratinjau" || r2Prev.PendingID == "" {
		t.Fatalf("S2 pratinjau gagal: %+v", r2Prev)
	}
	r2Save := HandleKonfirmasi(ctx, uc, r2Prev.PendingID, "simpan")
	if r2Save.Status != "disimpan" {
		t.Fatalf("S2 simpan gagal: %+v", r2Save)
	}
	// Ambil nota terbaru yang dibuat asisten
	var notaAsisten models.Nota
	if err := database.DB.Preload("Details").Order("id desc").First(&notaAsisten).Error; err != nil {
		t.Fatalf("gagal ambil notaAsisten: %v", err)
	}

	// Buat nota pembanding lewat route langsung POST /api/notas
	rNext, _ := CallInternalAPI(ctx, http.MethodGet, "/api/notas/next-number?toko_id=1&tanggal=2026-08-12", uc.Token, nil)
	var nxt map[string]string
	_ = json.Unmarshal(rNext.Body, &nxt)
	rDirect, err := CallInternalAPI(ctx, http.MethodPost, "/api/notas", uc.Token, map[string]interface{}{
		"no_nota":       nxt["no_nota"],
		"toko_id":       1,
		"tanggal_kirim": "2026-08-12",
		"assigned_to":   0,
		"status":        "KIRIM",
		"is_lunas":      false,
		"total_diskon":  0,
		"total_voucher": 0,
		"details": []map[string]interface{}{
			{"barang_id": 1, "banyak_kirim": 10, "banyak_retur": 0},
			{"barang_id": 2, "banyak_kirim": 5, "banyak_retur": 0},
		},
	})
	if err != nil || rDirect.StatusCode != 200 {
		t.Fatalf("S2 direct POST gagal: %v %+v", err, rDirect)
	}
	var notaLangsung models.Nota
	database.DB.Preload("Details").Order("id desc").First(&notaLangsung)

	if notaAsisten.TotalBayar != notaLangsung.TotalBayar || notaAsisten.JumlahKirim != notaLangsung.JumlahKirim || len(notaAsisten.Details) != len(notaLangsung.Details) {
		t.Fatalf("S2 mismatch! asisten=%+v langsung=%+v", notaAsisten, notaLangsung)
	}
	logStep("2. Buat Nota Asisten vs Route Langsung", fmt.Sprintf(
		"- Nota Asisten: `%s` (#%d), Total Kirim `%s`, Total Bayar `%s`, Detail `%d` item.\n- Nota Langsung: `%s` (#%d), Total Kirim `%s`, Total Bayar `%s`, Detail `%d` item.\n- Perbandingan total & detail: **IDENTIK** (LULUS).",
		notaAsisten.NoNota, notaAsisten.ID, FormatRupiah(notaAsisten.JumlahKirim), FormatRupiah(notaAsisten.TotalBayar), len(notaAsisten.Details),
		notaLangsung.NoNota, notaLangsung.ID, FormatRupiah(notaLangsung.JumlahKirim), FormatRupiah(notaLangsung.TotalBayar), len(notaLangsung.Details)))

	// ================================================================
	// SKENARIO 3: Ubah retur satu barang (barang lain TIDAK hilang, field lain TIDAK berubah)
	// ================================================================
	// Set dulu diskon=2000 & voucher=1000 & status=KIRIM pada notaAsisten untuk membuktikan tidak tertimpa!
	database.DB.Model(&models.Nota{}).Where("id = ?", notaAsisten.ID).Updates(map[string]interface{}{
		"total_diskon":  2000,
		"total_voucher": 1000,
		"total_bayar":   notaAsisten.JumlahKirim - 3000,
	})

	r3Prev := runIntent("Ubah retur Roti Tawar Gandum jadi 2 pada nota "+notaAsisten.NoNota, &GeminiIntentResult{
		Aksi: "tulis_ubah_nota",
		Params: map[string]interface{}{
			"no_nota": notaAsisten.NoNota,
			"items":   []interface{}{map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_retur": 2}},
		},
	})
	if r3Prev.Status != "dipratinjau" {
		t.Fatalf("S3 pratinjau gagal: %+v", r3Prev)
	}
	r3Save := HandleKonfirmasi(ctx, uc, r3Prev.PendingID, "simpan")
	if r3Save.Status != "disimpan" {
		t.Fatalf("S3 simpan gagal: %+v", r3Save)
	}
	var afterRetur models.Nota
	database.DB.Preload("Details").First(&afterRetur, notaAsisten.ID)
	if len(afterRetur.Details) != 2 {
		t.Fatalf("S3 detail hilang! seharusnya 2, dapat %d", len(afterRetur.Details))
	}
	if afterRetur.Status != "KIRIM" || afterRetur.IsLunas != false || afterRetur.TotalDiskon != 2000 || afterRetur.TotalVoucher != 1000 {
		t.Fatalf("S3 header berubah tidak semestinya: status=%s lunas=%v diskon=%v voucher=%v",
			afterRetur.Status, afterRetur.IsLunas, afterRetur.TotalDiskon, afterRetur.TotalVoucher)
	}
	if afterRetur.JumlahRetur != 34000 || afterRetur.TotalBayar != (afterRetur.JumlahKirim-34000-2000-1000) {
		t.Fatalf("S3 hitungan retur/total salah: retur=%v total=%v", afterRetur.JumlahRetur, afterRetur.TotalBayar)
	}
	logStep("3. Ubah Retur 1 Barang (Keutuhan Nota)", fmt.Sprintf(
		"- Retur Roti Tawar Gandum diubah `0 → 2` pada `%s`.\n- Jumlah detail tetap `%d` (Bolu Gulung Cokelat tidak hilang).\n- Header utuh: `status=%s`, `is_lunas=%v`, `diskon=%s`, `voucher=%s`.\n- Total bayar terhitung benar: `%s` (LULUS).",
		afterRetur.NoNota, len(afterRetur.Details), afterRetur.Status, afterRetur.IsLunas,
		FormatRupiah(afterRetur.TotalDiskon), FormatRupiah(afterRetur.TotalVoucher), FormatRupiah(afterRetur.TotalBayar)))

	// ================================================================
	// SKENARIO 4: Lunasi, batalkan, pulihkan nota (ENABLE_KAS_SYNC true & false)
	// ================================================================
	// 4a. ENABLE_KAS_SYNC = true
	setKasSync(t, true)
	saldo0 := getMasterKasSaldo(t)
	// Lunasi (Perbaikan #6: wajib menyertakan tanggal_lunas, dan cek pratinjau menampilkannya)
	r4LunAsk := runIntent("Lunasi nota "+afterRetur.NoNota, &GeminiIntentResult{
		Aksi:   "tulis_ubah_nota",
		Params: map[string]interface{}{"nota_id": afterRetur.ID, "is_lunas": true},
	})
	if r4LunAsk.Status != "draf" || !strings.Contains(strings.ToLower(r4LunAsk.Pesan), "tanggal pelunasan") {
		t.Fatalf("S4a lunasi tanpa tanggal_lunas harus menanyakan tanggal lunas: %+v", r4LunAsk)
	}
	r4LunP := HandleAsistenInput(ctx, uc, "tanggal_lunas 2026-08-12", nil, "")
	if r4LunP.Status != "dipratinjau" || !strings.Contains(r4LunP.Pesan, "Tanggal Lunas") {
		t.Fatalf("S4a pratinjau lunasi harus menampilkan Tanggal Lunas: %+v", r4LunP)
	}
	r4LunS := HandleKonfirmasi(ctx, uc, r4LunP.PendingID, "simpan")
	if r4LunS.Status != "disimpan" {
		t.Fatalf("S4a lunasi gagal: %+v", r4LunS)
	}
	saldoSetelahLunas := getMasterKasSaldo(t)
	if math.Abs((saldoSetelahLunas-saldo0)-afterRetur.TotalBayar) > 0.01 {
		t.Fatalf("S4a saldo kas tidak bertambah sebesar TotalBayar! before=%v after=%v expectedDiff=%v", saldo0, saldoSetelahLunas, afterRetur.TotalBayar)
	}
	// Batalkan
	r4BatP := runIntent("Batalkan nota "+afterRetur.NoNota, &GeminiIntentResult{
		Aksi:   "tulis_batal_nota",
		Params: map[string]interface{}{"nota_id": afterRetur.ID},
	})
	r4BatS := HandleKonfirmasi(ctx, uc, r4BatP.PendingID, "simpan")
	if r4BatS.Status != "disimpan" {
		t.Fatalf("S4a batal gagal: %+v", r4BatS)
	}
	saldoSetelahBatal := getMasterKasSaldo(t)
	if math.Abs(saldoSetelahBatal-saldo0) > 0.01 {
		t.Fatalf("S4a saldo setelah batal harus kembali ke saldo0! got=%v want=%v", saldoSetelahBatal, saldo0)
	}
	// Pulihkan
	r4PulP := runIntent("Pulihkan nota "+afterRetur.NoNota, &GeminiIntentResult{
		Aksi:   "tulis_pulihkan_nota",
		Params: map[string]interface{}{"nota_id": afterRetur.ID},
	})
	r4PulS := HandleKonfirmasi(ctx, uc, r4PulP.PendingID, "simpan")
	if r4PulS.Status != "disimpan" {
		t.Fatalf("S4a pulihkan gagal: %+v", r4PulS)
	}
	saldoSetelahPulih := getMasterKasSaldo(t)
	if math.Abs((saldoSetelahPulih-saldo0)-afterRetur.TotalBayar) > 0.01 {
		t.Fatalf("S4a saldo setelah pulih harus bertambah lagi! got=%v want=%v", saldoSetelahPulih, saldo0+afterRetur.TotalBayar)
	}

	// 4b. ENABLE_KAS_SYNC = false pada notaLangsung
	setKasSync(t, false)
	saldoOff0 := getMasterKasSaldo(t)
	r4OffLunP := runIntent("Lunasi nota "+notaLangsung.NoNota+" tanggal 2026-08-12", &GeminiIntentResult{
		Aksi:   "tulis_ubah_nota",
		Params: map[string]interface{}{"nota_id": notaLangsung.ID, "is_lunas": true, "tanggal_lunas": "2026-08-12"},
	})
	r4OffLunS := HandleKonfirmasi(ctx, uc, r4OffLunP.PendingID, "simpan")
	if r4OffLunS.Status != "disimpan" {
		t.Fatalf("S4b lunasi gagal: %+v", r4OffLunS)
	}
	saldoOff1 := getMasterKasSaldo(t)
	if math.Abs(saldoOff1-saldoOff0) > 0.01 {
		t.Fatalf("S4b saat ENABLE_KAS_SYNC=false saldo tidak boleh berubah! before=%v after=%v", saldoOff0, saldoOff1)
	}
	// Batal & pulihkan saat false
	r4OffBatP := runIntent("Batalkan nota "+notaLangsung.NoNota, &GeminiIntentResult{Aksi: "tulis_batal_nota", Params: map[string]interface{}{"nota_id": notaLangsung.ID}})
	_ = HandleKonfirmasi(ctx, uc, r4OffBatP.PendingID, "simpan")
	r4OffPulP := runIntent("Pulihkan nota "+notaLangsung.NoNota, &GeminiIntentResult{Aksi: "tulis_pulihkan_nota", Params: map[string]interface{}{"nota_id": notaLangsung.ID}})
	_ = HandleKonfirmasi(ctx, uc, r4OffPulP.PendingID, "simpan")
	saldoOff2 := getMasterKasSaldo(t)
	if math.Abs(saldoOff2-saldoOff0) > 0.01 {
		t.Fatalf("S4b setelah batal+pulih saat false saldo tidak boleh berubah! before=%v after=%v", saldoOff0, saldoOff2)
	}
	logStep("4. Lunasi, Batal, Pulihkan Nota (ENABLE_KAS_SYNC true & false)", fmt.Sprintf(
		"- `ENABLE_KAS_SYNC = true`: saldo awal `%s` → setelah lunas `%s` (+%s) → setelah batal `%s` → setelah pulihkan `%s` (LULUS).\n- `ENABLE_KAS_SYNC = false`: saldo tetap `%s` sepanjang lunas, batal, dan pulihkan (LULUS).",
		FormatRupiah(saldo0), FormatRupiah(saldoSetelahLunas), FormatRupiah(afterRetur.TotalBayar),
		FormatRupiah(saldoSetelahBatal), FormatRupiah(saldoSetelahPulih), FormatRupiah(saldoOff0)))

	// ================================================================
	// SKENARIO 5: Catat dan hapus kas + cek peringatan kas sync + saldo master_kas
	// ================================================================
	setKasSync(t, true)
	saldoKas0 := getMasterKasSaldo(t)
	r5Prev := runIntent("Catat kas masuk reguler pelunasan nota 125000 tanggal 2026-08-12", &GeminiIntentResult{
		Aksi: "tulis_catat_kas",
		Params: map[string]interface{}{
			"jenis":      "MASUK",
			"kategori":   "REGULER",
			"nominal":    125000,
			"tanggal":    "2026-08-12",
			"keterangan": "Pelunasan nota uji",
		},
	})
	if r5Prev.Status != "dipratinjau" || !strings.Contains(r5Prev.Pesan, "tercatat dua kali") {
		t.Fatalf("S5 harus memunculkan peringatan duplikasi kas sync: %+v", r5Prev)
	}
	r5Save := HandleKonfirmasi(ctx, uc, r5Prev.PendingID, "simpan")
	if r5Save.Status != "disimpan" {
		t.Fatalf("S5 simpan kas gagal: %+v", r5Save)
	}
	saldoKas1 := getMasterKasSaldo(t)
	if math.Abs((saldoKas1-saldoKas0)-125000) > 0.01 {
		t.Fatalf("S5 saldo kas tidak bertambah 125000: before=%v after=%v", saldoKas0, saldoKas1)
	}
	var lastKas models.TransaksiKas
	database.DB.Order("id desc").First(&lastKas)

	r5DelP := runIntent("Hapus kas tersebut", &GeminiIntentResult{
		Aksi:   "tulis_hapus_kas",
		Params: map[string]interface{}{"kas_id": lastKas.ID},
	})
	r5DelS := HandleKonfirmasi(ctx, uc, r5DelP.PendingID, "simpan")
	if r5DelS.Status != "disimpan" {
		t.Fatalf("S5 hapus kas gagal: %+v", r5DelS)
	}
	saldoKas2 := getMasterKasSaldo(t)
	if math.Abs(saldoKas2-saldoKas0) > 0.01 {
		t.Fatalf("S5 saldo setelah hapus kas harus kembali ke awal! got=%v want=%v", saldoKas2, saldoKas0)
	}
	logStep("5. Catat & Hapus Kas + Peringatan Kas Sync", fmt.Sprintf(
		"- Pratinjau kas masuk mirip pelunasan saat `ENABLE_KAS_SYNC=true`: memunculkan peringatan risiko tercatat dua kali.\n- Saldo `master_kas`: awal `%s` → setelah catat masuk Rp 125.000 menjadi `%s` → setelah hapus kas #%d kembali ke `%s` (LULUS).",
		FormatRupiah(saldoKas0), FormatRupiah(saldoKas1), lastKas.ID, FormatRupiah(saldoKas2)))

	// ================================================================
	// SKENARIO 6: Edge cases konfirmasi (double click, expired, milik admin lain, data berubah!)
	// ================================================================
	// 6a. Double click tombol Simpan
	r6DoubleP := runIntent("Catat kas keluar rumah tangga 10000 tanggal 2026-08-12 beli gas", &GeminiIntentResult{
		Aksi: "tulis_catat_kas",
		Params: map[string]interface{}{
			"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 10000,
			"tanggal": "2026-08-12", "keterangan": "Beli gas uji double click",
		},
	})
	r6Click1 := HandleKonfirmasi(ctx, uc, r6DoubleP.PendingID, "simpan")
	r6Click2 := HandleKonfirmasi(ctx, uc, r6DoubleP.PendingID, "simpan")
	if r6Click1.Status != "disimpan" || r6Click2.Status != "ditolak" {
		t.Fatalf("S6a double click gagal: click1=%+v click2=%+v", r6Click1, r6Click2)
	}

	// 6b. Tombol kedaluwarsa (lewat 5 menit)
	r6ExpP := runIntent("Catat kas keluar rumah tangga 15000 tanggal 2026-08-12 beli plastik", &GeminiIntentResult{
		Aksi: "tulis_catat_kas",
		Params: map[string]interface{}{
			"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 15000,
			"tanggal": "2026-08-12", "keterangan": "Uji kedaluwarsa",
		},
	})
	r6ExpRes := HandleKonfirmasiWithDB(ctx, database.DB, uc, r6ExpP.PendingID, "simpan", time.Now().Add(6*time.Minute))
	if r6ExpRes.Status != "ditolak" || !strings.Contains(strings.ToLower(r6ExpRes.Pesan), "kedaluwarsa") {
		t.Fatalf("S6b kedaluwarsa harus ditolak: %+v", r6ExpRes)
	}

	// 6c. Pending milik admin lain
	r6OtherP := runIntent("Catat kas keluar rumah tangga 12000 tanggal 2026-08-12 uji admin lain", &GeminiIntentResult{
		Aksi: "tulis_catat_kas",
		Params: map[string]interface{}{
			"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 12000,
			"tanggal": "2026-08-12", "keterangan": "Uji admin lain",
		},
	})
	otherUC := uc
	otherUC.AdminID = uc.AdminID + 999
	r6OtherRes := HandleKonfirmasi(ctx, otherUC, r6OtherP.PendingID, "simpan")
	if r6OtherRes.Status != "ditolak" || !strings.Contains(strings.ToLower(r6OtherRes.Pesan), "bukan milik") {
		t.Fatalf("S6c admin lain harus ditolak: %+v", r6OtherRes)
	}
	_ = HandleKonfirmasi(ctx, uc, r6OtherP.PendingID, "batal")

	// 6d. Data berubah antara pratinjau dan simpan -> batal & tampilkan pratinjau baru!
	r6StaleP := runIntent("Ubah diskon nota "+afterRetur.NoNota+" jadi 5000", &GeminiIntentResult{
		Aksi:   "tulis_ubah_nota",
		Params: map[string]interface{}{"nota_id": afterRetur.ID, "total_diskon": 5000},
	})
	if r6StaleP.Status != "dipratinjau" {
		t.Fatalf("S6d pratinjau awal gagal: %+v", r6StaleP)
	}
	// Simulasikan perubahan lewat web di tengah jalan (ubah voucher nota)
	database.DB.Model(&models.Nota{}).Where("id = ?", afterRetur.ID).Update("total_voucher", 7500)
	r6StaleRes := HandleKonfirmasi(ctx, uc, r6StaleP.PendingID, "simpan")
	if r6StaleRes.Status != "dipratinjau" || r6StaleRes.PendingID == "" || r6StaleRes.PendingID == r6StaleP.PendingID || !strings.Contains(r6StaleRes.Pesan, "Data telah berubah") {
		t.Fatalf("S6d cek ulang harus membatalkan simpan & memberi pratinjau baru: %+v", r6StaleRes)
	}
	_ = HandleKonfirmasi(ctx, uc, r6StaleRes.PendingID, "batal")
	logStep("6. Keamanan & Edge Case Konfirmasi", fmt.Sprintf(
		"- Simpan ditekan 2×: klik 1 `%s`, klik 2 `%s` (`%s`).\n- Tombol kedaluwarsa (>5 menit): `%s` (`%s`).\n- Pending milik admin lain: `%s` (`%s`).\n- Data berubah antara pratinjau & simpan: penyimpanan dibatalkan, status `%s` dengan `pending_id` baru (`%s` ≠ `%s`) (LULUS).",
		r6Click1.Status, r6Click2.Status, r6Click2.Pesan,
		r6ExpRes.Status, r6ExpRes.Pesan,
		r6OtherRes.Status, r6OtherRes.Pesan,
		r6StaleRes.Status, r6StaleRes.PendingID[:8], r6StaleP.PendingID[:8]))

	// ================================================================
	// SKENARIO 7: Ucapan ambigu (dua toko mirip: "Tes Siklus" vs "Tes Siklus Dua")
	// ================================================================
	r7Amb := runIntent("Buat nota Tes Siklus tanggal 2026-08-12 roti tawar gandum 5", &GeminiIntentResult{
		Aksi: "tulis_buat_nota",
		Params: map[string]interface{}{
			"toko":          "Tes Sikl",
			"tanggal_kirim": "2026-08-12",
			"items":         []interface{}{map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_kirim": 5}},
		},
	})
	if r7Amb.Status != "draf" || len(r7Amb.Tombol) < 2 {
		t.Fatalf("S7 ucapan ambigu harus memunculkan pertanyaan pilihan toko: %+v", r7Amb)
	}
	var labels []string
	for _, btn := range r7Amb.Tombol {
		labels = append(labels, btn.Label)
	}
	_ = HandleAsistenInput(ctx, uc, "batal", nil, "")
	logStep("7. Pencocokan Ambigu (Dua Toko Mirip)", fmt.Sprintf(
		"- Input toko mirip (`Tes Sikl`) → status `%s`, tidak menebak, memunculkan tombol pilihan: `%s` (LULUS).",
		r7Amb.Status, strings.Join(labels, "`, `")))

	// Tulis laporan ke file jika OUT_REPORT diset
	if outPath := os.Getenv("OUT_REPORT"); outPath != "" {
		header := fmt.Sprintf("# Uji Tulis Nota Reguler, Kas, dan Mesin Konfirmasi (Tahap 3)\n\nTanggal uji: %s\n\n", time.Now().Format("2006-01-02 15:04:05"))
		footer := "\n---\n**Ringkasan**: Seluruh 7 kelompok skenario Tahap 3 (termasuk D4a isian wajib) **LULUS 100%**.\n"
		_ = os.WriteFile(outPath, []byte(header+strings.Join(report, "\n")+footer), 0644)
	}
}
