package asisten

import (
	"backend/internal/database"
	"backend/models"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// =============================================================================
// HELPER MOCK SERVER UNTUK UJI MASSAL & SESI HARIAN (b, c, d, e, f)
// =============================================================================
type mockBatchBackend struct {
	mu               sync.Mutex
	srv              *httptest.Server
	saldoKas         float64
	kasSyncOn        bool
	kasRecords       []map[string]interface{}
	pembelianRecords []map[string]interface{}
	notaRecords      map[uint]*notaFullAPI
	createdNotas     []map[string]interface{}
	callLog          []string // "METHOD PATH"
	failOnCallIndex  int      // >0: gagal HTTP 500 pada write call ke-N (1-based)
	timeoutOnCallIdx int      // >0: simulasi timeout pada write call ke-N (1-based)
	timeoutPersisted bool     // jika true, timeout tetap menyimpan data agar GET verifikasi menemukan
	writeCallCount   int
	nextNotaSeq      int
	nextKasID        uint
}

func newMockBatchBackend(t *testing.T, saldoAwal float64, kasSync bool) *mockBatchBackend {
	t.Helper()
	mb := &mockBatchBackend{
		saldoKas:  saldoAwal,
		kasSyncOn: kasSync,
		notaRecords: map[uint]*notaFullAPI{
			101: {
				ID:               101,
				NoNota:           "NT/20260805/1-0001",
				TokoID:           1,
				NamaTokoSnapshot: "Toko A",
				TanggalKirim:     "2026-08-05T00:00:00Z",
				JumlahKirim:      180000,
				JumlahRetur:      0,
				TotalBayar:       180000,
				Status:           "KIRIM",
				IsLunas:          false,
				Details: []struct {
					ID                 uint    `json:"ID"`
					NotaID             uint    `json:"NotaID"`
					BarangID           uint    `json:"BarangID"`
					NamaBarangSnapshot string  `json:"NamaBarangSnapshot"`
					BanyakKirim        int     `json:"BanyakKirim"`
					HargaJual          float64 `json:"HargaJual"`
					HargaKirim         float64 `json:"HargaKirim"`
					BanyakRetur        int     `json:"BanyakRetur"`
					HargaRetur         float64 `json:"HargaRetur"`
				}{
					{ID: 1, NotaID: 101, BarangID: 2, NamaBarangSnapshot: "Roti Keju Coklat", BanyakKirim: 10, HargaJual: 18000, HargaKirim: 180000, BanyakRetur: 0, HargaRetur: 0},
				},
			},
			102: {
				ID:               102,
				NoNota:           "NT/20260808/1-0002",
				TokoID:           1,
				NamaTokoSnapshot: "Toko A",
				TanggalKirim:     "2026-08-08T00:00:00Z",
				JumlahKirim:      150000,
				JumlahRetur:      0,
				TotalBayar:       150000,
				Status:           "SELESAI",
				IsLunas:          false,
				Details: []struct {
					ID                 uint    `json:"ID"`
					NotaID             uint    `json:"NotaID"`
					BarangID           uint    `json:"BarangID"`
					NamaBarangSnapshot string  `json:"NamaBarangSnapshot"`
					BanyakKirim        int     `json:"BanyakKirim"`
					HargaJual          float64 `json:"HargaJual"`
					HargaKirim         float64 `json:"HargaKirim"`
					BanyakRetur        int     `json:"BanyakRetur"`
					HargaRetur         float64 `json:"HargaRetur"`
				}{
					{ID: 2, NotaID: 102, BarangID: 1, NamaBarangSnapshot: "Roti Tawar", BanyakKirim: 10, HargaJual: 15000, HargaKirim: 150000, BanyakRetur: 0, HargaRetur: 0},
				},
			},
			201: {
				ID:               201,
				NoNota:           "NT/20260810/2-0001",
				TokoID:           2,
				NamaTokoSnapshot: "Toko B",
				TanggalKirim:     "2026-08-10T00:00:00Z",
				JumlahKirim:      180000,
				JumlahRetur:      0,
				TotalBayar:       180000,
				Status:           "KIRIM",
				IsLunas:          false,
				Details: []struct {
					ID                 uint    `json:"ID"`
					NotaID             uint    `json:"NotaID"`
					BarangID           uint    `json:"BarangID"`
					NamaBarangSnapshot string  `json:"NamaBarangSnapshot"`
					BanyakKirim        int     `json:"BanyakKirim"`
					HargaJual          float64 `json:"HargaJual"`
					HargaKirim         float64 `json:"HargaKirim"`
					BanyakRetur        int     `json:"BanyakRetur"`
					HargaRetur         float64 `json:"HargaRetur"`
				}{
					{ID: 3, NotaID: 201, BarangID: 2, NamaBarangSnapshot: "Roti Keju Coklat", BanyakKirim: 10, HargaJual: 18000, HargaKirim: 180000, BanyakRetur: 0, HargaRetur: 0},
				},
			},
		},
		nextNotaSeq: 50,
		nextKasID:   500,
	}

	mb.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mb.mu.Lock()
		isWrite := r.Method != http.MethodGet
		var writeIdx int
		if isWrite {
			mb.writeCallCount++
			writeIdx = mb.writeCallCount
			mb.callLog = append(mb.callLog, r.Method+" "+r.URL.Path)
		}
		failAt := mb.failOnCallIndex
		timeoutAt := mb.timeoutOnCallIdx
		timeoutPersist := mb.timeoutPersisted
		mb.mu.Unlock()

		var bodyBytes []byte
		if r.Body != nil {
			bodyBytes, _ = io.ReadAll(r.Body)
		}

		if isWrite && failAt > 0 && writeIdx == failAt {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"simulasi gagal server di item ke-` + fmt.Sprintf("%d", writeIdx) + `"}`))
			return
		}

		if isWrite && timeoutAt > 0 && writeIdx == timeoutAt {
			if timeoutPersist && r.URL.Path == "/api/kas" {
				var m map[string]interface{}
				_ = json.Unmarshal(bodyBytes, &m)
				mb.mu.Lock()
				mb.nextKasID++
				m["id"] = mb.nextKasID
				mb.kasRecords = append(mb.kasRecords, m)
				mb.mu.Unlock()
			}
			time.Sleep(600 * time.Millisecond)
			w.WriteHeader(http.StatusGatewayTimeout)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/tokos":
			_, _ = w.Write([]byte(`[{"ID":1,"NamaToko":"Toko A","Alamat":"Jl A","NoTelp":"081"},{"ID":2,"NamaToko":"Toko B","Alamat":"Jl B","NoTelp":"082"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/barangs":
			_, _ = w.Write([]byte(`[{"ID":1,"NamaBarang":"Roti Tawar","HargaDefault":15000},{"ID":2,"NamaBarang":"Roti Keju Coklat","HargaDefault":18000},{"ID":3,"NamaBarang":"Roti Keju Susu","HargaDefault":19000}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/bahan":
			_, _ = w.Write([]byte(`[{"ID":1,"nama_bahan":"Tepung Terigu","satuan":"gr","stok":50000,"harga_saat_ini":12,"konversi":[{"ID":1,"bahan_id":1,"nama_satuan":"Sak","nilai_konversi":25000},{"ID":2,"bahan_id":1,"nama_satuan":"Kg","nilai_konversi":1000}]},{"ID":2,"nama_bahan":"Gula Pasir","satuan":"gr","stok":10000,"harga_saat_ini":15,"konversi":[{"ID":3,"bahan_id":2,"nama_satuan":"Kg","nilai_konversi":1000}]}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/resep":
			_, _ = w.Write([]byte(`[{"ID":1,"nama_resep":"Adonan Roti Manis","target_gramasi":1000}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/kas":
			mb.mu.Lock()
			resp := map[string]interface{}{"saldo_saat_ini": mb.saldoKas, "riwayat": mb.kasRecords}
			mb.mu.Unlock()
			_ = json.NewEncoder(w).Encode(resp)
		case r.Method == http.MethodPost && r.URL.Path == "/api/kas":
			var m map[string]interface{}
			_ = json.Unmarshal(bodyBytes, &m)
			mb.mu.Lock()
			mb.nextKasID++
			m["id"] = mb.nextKasID
			nom, _ := m["nominal"].(float64)
			if fmt.Sprintf("%v", m["jenis"]) == "MASUK" {
				mb.saldoKas += nom
			} else {
				mb.saldoKas -= nom
			}
			mb.kasRecords = append(mb.kasRecords, m)
			id := mb.nextKasID
			mb.mu.Unlock()
			_, _ = w.Write([]byte(fmt.Sprintf(`{"id":%d}`, id)))
		case r.Method == http.MethodGet && r.URL.Path == "/api/pembelian":
			mb.mu.Lock()
			list := mb.pembelianRecords
			mb.mu.Unlock()
			if list == nil {
				_, _ = w.Write([]byte(`[]`))
			} else {
				_ = json.NewEncoder(w).Encode(list)
			}
		case r.Method == http.MethodPost && r.URL.Path == "/api/pembelian":
			var m map[string]interface{}
			_ = json.Unmarshal(bodyBytes, &m)
			mb.mu.Lock()
			tot := 0.0
			if dets, ok := m["details"].([]interface{}); ok {
				for _, d := range dets {
					if dm, ok := d.(map[string]interface{}); ok {
						if sub, ok := dm["subtotal"].(float64); ok {
							tot += sub
						}
					}
				}
			}
			m["ID"] = len(mb.pembelianRecords) + 1
			m["total_biaya"] = tot
			if lunas, _ := m["is_lunas"].(bool); lunas && mb.kasSyncOn {
				mb.saldoKas -= tot
			}
			mb.pembelianRecords = append(mb.pembelianRecords, m)
			mb.mu.Unlock()
			_, _ = w.Write([]byte(`{"message":"ok"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/notas/next-number":
			mb.mu.Lock()
			mb.nextNotaSeq++
			seq := mb.nextNotaSeq
			mb.mu.Unlock()
			_, _ = w.Write([]byte(fmt.Sprintf(`{"no_nota":"NT/MOCK/%04d"}`, seq)))
		case r.Method == http.MethodGet && r.URL.Path == "/api/pesanan/next-number":
			mb.mu.Lock()
			mb.nextNotaSeq++
			seq := mb.nextNotaSeq
			mb.mu.Unlock()
			_, _ = w.Write([]byte(fmt.Sprintf(`{"no_nota":"PO/MOCK/%04d"}`, seq)))
		case r.Method == http.MethodGet && r.URL.Path == "/api/notas":
			mb.mu.Lock()
			var list []*notaFullAPI
			for _, n := range mb.notaRecords {
				list = append(list, n)
			}
			mb.mu.Unlock()
			_ = json.NewEncoder(w).Encode(list)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/notas/"):
			var id uint
			_, _ = fmt.Sscanf(strings.TrimPrefix(r.URL.Path, "/api/notas/"), "%d", &id)
			mb.mu.Lock()
			n := mb.notaRecords[id]
			mb.mu.Unlock()
			if n == nil {
				w.WriteHeader(404)
				_, _ = w.Write([]byte(`{"error":"not found"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(n)
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/api/notas/"):
			var id uint
			_, _ = fmt.Sscanf(strings.TrimPrefix(r.URL.Path, "/api/notas/"), "%d", &id)
			var body struct {
				TanggalKirim string  `json:"tanggal_kirim"`
				Status       string  `json:"status"`
				IsLunas      bool    `json:"is_lunas"`
				TanggalLunas string  `json:"tanggal_lunas"`
				TotalDiskon  float64 `json:"total_diskon"`
				TotalVoucher float64 `json:"total_voucher"`
				Details      []struct {
					ID          uint    `json:"id"`
					BarangID    uint    `json:"barang_id"`
					BanyakKirim int     `json:"banyak_kirim"`
					BanyakRetur int     `json:"banyak_retur"`
					HargaJual   float64 `json:"harga_jual"`
				} `json:"details"`
			}
			_ = json.Unmarshal(bodyBytes, &body)
			mb.mu.Lock()
			n := mb.notaRecords[id]
			if n != nil {
				oldLunas := n.IsLunas
				n.TanggalKirim = body.TanggalKirim
				n.Status = body.Status
				n.IsLunas = body.IsLunas
				if body.TanggalLunas != "" {
					tl := body.TanggalLunas
					n.TanggalLunas = &tl
				}
				var jk, jr float64
				for i := range body.Details {
					d := body.Details[i]
					jk += float64(d.BanyakKirim) * d.HargaJual
					jr += float64(d.BanyakRetur) * d.HargaJual
					for j := range n.Details {
						if n.Details[j].BarangID == d.BarangID {
							n.Details[j].BanyakKirim = d.BanyakKirim
							n.Details[j].BanyakRetur = d.BanyakRetur
						}
					}
				}
				n.JumlahKirim = jk
				n.JumlahRetur = jr
				n.TotalBayar = jk - jr - body.TotalDiskon - body.TotalVoucher
				if !oldLunas && n.IsLunas && mb.kasSyncOn {
					mb.saldoKas += n.TotalBayar
				}
			}
			mb.mu.Unlock()
			_, _ = w.Write([]byte(`{"message":"updated"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/notas":
			var m map[string]interface{}
			_ = json.Unmarshal(bodyBytes, &m)
			mb.mu.Lock()
			mb.createdNotas = append(mb.createdNotas, m)
			mb.mu.Unlock()
			_, _ = w.Write([]byte(`{"id":900}`))
		default:
			_, _ = w.Write([]byte(`{"id":1,"message":"ok"}`))
		}
	}))
	return mb
}

// =============================================================================
// UJI (b): 10 CATATAN CAMPURAN DALAM SATU PESAN, 40 CATATAN, >40 DITOLAK,
//          AKSI TUNGGAL (HAPUS/BATAL/OPNAME/MASTER) DITOLAK DI MASSAL,
//          DAN PEMECAHAN PESAN TELEGRAM PANJANG
// =============================================================================
func TestMassal_B_10CampuranDan40Catatan(t *testing.T) {
	db := getTestDB(t)
	origDB := database.DB
	database.DB = db
	defer func() { database.DB = origDB }()

	mb := newMockBatchBackend(t, 2000000, true)
	defer mb.srv.Close()
	defer useMockInternalServer(t, mb.srv)()
	SetNowWIBForTest(func() time.Time { return fixedWIB(2026, 12, 22) })
	defer SetNowWIBForTest(nil)
	defer SetIntentParserForTest(nil)
	rateLimiter.Reset()

	// Set ENABLE_KAS_SYNC = true dalam transaksi test
	database.DB.Where("key = ?", "ENABLE_KAS_SYNC").Delete(&models.PengaturanSistem{})
	database.DB.Create(&models.PengaturanSistem{Key: "ENABLE_KAS_SYNC", Value: "true"})

	uc := UserContext{AdminID: 9101, Role: "Superadmin", Token: "tok", Kanal: "web"}
	ctx := context.Background()

	// B1: 10 catatan campuran dalam satu pesan (urutan input sengaja acak -> harus tersimpan berurutan: kas, pembelian, retur/pelunasan, nota baru, lainnya!)
	mixed10 := []GeminiSubAction{
		{Aksi: "tulis_barang_rusak", Params: map[string]interface{}{"tanggal": "2026-12-21", "barang": "Roti Tawar", "qty": 2, "keterangan": "gosong"}},
		{Aksi: "tulis_buat_nota", Params: map[string]interface{}{"toko": "Toko B", "tanggal_kirim": "2026-12-21", "items": []interface{}{map[string]interface{}{"barang": "Roti Tawar", "banyak_kirim": 10}}}},
		{Aksi: "tulis_ubah_nota", Params: map[string]interface{}{"toko": "Toko B", "items": []interface{}{map[string]interface{}{"barang": "Roti Keju Coklat", "banyak_retur": 2}}}},
		{Aksi: "tulis_catat_pembelian", Params: map[string]interface{}{"tanggal": "2026-12-21", "is_lunas": true, "items": []interface{}{map[string]interface{}{"bahan": "Tepung Terigu", "qty": 1, "satuan": "Sak", "harga": 250000, "jenis_harga": "total"}}}},
		{Aksi: "tulis_catat_kas", Params: map[string]interface{}{"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 25000, "tanggal": "2026-12-21", "keterangan": "gas"}},
		{Aksi: "tulis_catat_kas", Params: map[string]interface{}{"jenis": "KELUAR", "kategori": "BAHAN", "nominal": 15000, "tanggal": "2026-12-21", "keterangan": "plastik"}},
		{Aksi: "tulis_ubah_nota", Params: map[string]interface{}{"nota_id": 102, "is_lunas": true, "tanggal_lunas": "2026-12-21"}},
		{Aksi: "tulis_buat_pesanan", Params: map[string]interface{}{"nama_pemesan": "Siti", "tanggal_kirim": "2026-12-21", "jenis_pengambilan": "PABRIK", "items": []interface{}{map[string]interface{}{"barang": "Roti Tawar", "banyak": 5, "harga_jual": 15000}}}},
		{Aksi: "tulis_produksi_masak", Params: map[string]interface{}{"tanggal": "2026-12-21", "resep": "Adonan Roti Manis", "jumlah_batch": 2}},
		{Aksi: "tulis_produksi_matang", Params: map[string]interface{}{"tanggal": "2026-12-21", "barang": "Roti Tawar", "qty_matang": 40}},
	}
	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
		return &GeminiIntentResult{Aksi: "massal", DaftarAksi: mixed10, TanggalUmum: "2026-12-21"}, nil
	}))
	rPrev := HandleAsistenInput(ctx, uc, "input 10 catatan campuran kemarin", nil, "")
	if rPrev.Status != "dipratinjau" || rPrev.PendingID == "" || rPrev.Aksi != AksiMassal {
		t.Fatalf("[B1] pratinjau 10 catatan gagal: %+v", rPrev)
	}
	if !strings.Contains(rPrev.Pesan, "[Kas]") || !strings.Contains(rPrev.Pesan, "[Pembelian Bahan (Stok Bertambah)]") || !strings.Contains(rPrev.Pesan, "[Retur & Pelunasan Nota]") || !strings.Contains(rPrev.Pesan, "[Nota Baru]") || !strings.Contains(rPrev.Pesan, "[Lainnya]") {
		t.Fatalf("[B1] pratinjau harus mengelompokkan semua 5 jenis: %s", rPrev.Pesan)
	}
	if !strings.Contains(rPrev.Pesan, "[Kas BAHAN, stok tidak berubah]") || !strings.Contains(rPrev.Pesan, "[Stok Bertambah]") {
		t.Fatalf("[B1] pratinjau harus membedakan Kas BAHAN vs Pembelian Bahan: %s", rPrev.Pesan)
	}

	rSave := HandleKonfirmasiWithDB(ctx, db, uc, rPrev.PendingID, "simpan", time.Now())
	if rSave.Status != "disimpan" || !strings.Contains(rSave.Pesan, "Semua 10 catatan berhasil disimpan") {
		t.Fatalf("[B1] simpan 10 catatan gagal: %+v", rSave)
	}
	// Verifikasi urutan eksekusi: kas (0,1) -> pembelian (2) -> ubah nota (3,4) -> nota baru (5) -> lainnya (6,7,8,9)
	mb.mu.Lock()
	calls := append([]string{}, mb.callLog...)
	mb.mu.Unlock()
	if len(calls) != 10 {
		t.Fatalf("[B1] harus ada 10 panggilan tulis, dapat %d: %v", len(calls), calls)
	}
	if calls[0] != "POST /api/kas" || calls[1] != "POST /api/kas" || calls[2] != "POST /api/pembelian" ||
		!strings.HasPrefix(calls[3], "PUT /api/notas/") || !strings.HasPrefix(calls[4], "PUT /api/notas/") ||
		calls[5] != "POST /api/notas" {
		t.Fatalf("[B1] urutan simpan salah (harus kas -> pembelian -> retur/pelunasan -> nota baru -> lainnya): %v", calls)
	}
	// Verifikasi asisten_log punya 10 baris tersimpan dengan penanda kelompok MASSAL yang sama
	var logs []models.AsistenLog
	db.Where("admin_id = ? AND status = ? AND input_teks LIKE ?", uc.AdminID, "disimpan", "[MASSAL-%").Find(&logs)
	if len(logs) != 10 {
		t.Fatalf("[B1] asisten_log harus punya 10 baris bertanda kelompok sama, dapat %d", len(logs))
	}
	tag0 := strings.SplitN(logs[0].InputTeks, "]", 2)[0]
	for _, lg := range logs {
		if !strings.HasPrefix(lg.InputTeks, tag0+"]") {
			t.Fatalf("[B1] penanda kelompok log berbeda: %q vs %q", lg.InputTeks, tag0)
		}
	}

	// B2: 40 catatan dalam satu pesan -> LULUS + uji pemecahan pesan Telegram (>3800 karakter)
	items40 := make([]GeminiSubAction, 40)
	for i := 0; i < 40; i++ {
		items40[i] = GeminiSubAction{
			Aksi: "tulis_catat_kas",
			Params: map[string]interface{}{
				"jenis": "KELUAR", "kategori": "RUMAH_TANGGA",
				"nominal": 5000 + i*100, "tanggal": "2026-12-21",
				"keterangan": fmt.Sprintf("pengeluaran harian panjang sekali untuk uji pecah pesan telegram nomor %02d", i+1),
			},
		}
	}
	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
		return &GeminiIntentResult{Aksi: "massal", DaftarAksi: items40}, nil
	}))
	rPrev40 := HandleAsistenInput(ctx, uc, "input 40 catatan sekaligus", nil, "")
	if rPrev40.Status != "dipratinjau" || rPrev40.PendingID == "" {
		t.Fatalf("[B2] pratinjau 40 catatan gagal: %+v", rPrev40)
	}
	// Uji pemecahan pesan Telegram: tombol HANYA di pesan terakhir!
	chunks := SplitTelegramMessage(rPrev40.Pesan, 1200)
	if len(chunks) < 2 {
		t.Fatalf("[B2] teks 40 catatan seharusnya terpecah menjadi >= 2 pesan Telegram")
	}
	for idx, ch := range chunks {
		if len([]rune(ch)) > 1200 {
			t.Fatalf("[B2] chunk %d melebihi batas: %d runes", idx, len([]rune(ch)))
		}
	}
	rSave40 := HandleKonfirmasiWithDB(ctx, db, uc, rPrev40.PendingID, "simpan", time.Now())
	if rSave40.Status != "disimpan" || !strings.Contains(rSave40.Pesan, "Semua 40 catatan berhasil disimpan") {
		t.Fatalf("[B2] simpan 40 catatan gagal: %+v", rSave40)
	}

	// B3: 41 catatan -> DITOLAK (minta dipecah)
	items41 := append(items40, items40[0])
	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
		return &GeminiIntentResult{Aksi: "massal", DaftarAksi: items41}, nil
	}))
	r41 := HandleAsistenInput(ctx, uc, "input 41 catatan", nil, "")
	if r41.Status != "ditolak" || !strings.Contains(r41.Pesan, "40") {
		t.Fatalf("[B3] 41 catatan harus ditolak dan minta dipecah, dapat: %+v", r41)
	}

	// B4: Aksi hapus / batal / opname / master di dalam daftar massal -> DITOLAK
	for _, forbidden := range []string{"tulis_hapus_kas", "tulis_batal_nota", "tulis_pulihkan_nota", "tulis_opname", "tulis_tambah_toko"} {
		SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
			return &GeminiIntentResult{
				Aksi: "massal",
				DaftarAksi: []GeminiSubAction{
					{Aksi: "tulis_catat_kas", Params: map[string]interface{}{"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 10000, "tanggal": "2026-12-21", "keterangan": "tes"}},
					{Aksi: forbidden, Params: map[string]interface{}{}},
				},
			}, nil
		}))
		rf := HandleAsistenInput(ctx, uc, "massal dengan "+forbidden, nil, "")
		if rf.Status != "ditolak" {
			t.Fatalf("[B4] aksi %s harus ditolak di input massal, dapat: %+v", forbidden, rf)
		}
	}
}

// =============================================================================
// UJI (c): RETUR + LUNAS PADA NOTA YANG SAMA -> DIGABUNG JADI SATU PUT,
//          TOTAL SESUDAH RETUR, TANGGAL_KIRIM NOTA LAMA TIDAK BERUBAH,
//          RETUR > JUMLAH KIRIM DITOLAK
// =============================================================================
func TestMassal_C_ReturDanLunasNotaSamaDanTanggalKirimTetap(t *testing.T) {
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

	database.DB.Where("key = ?", "ENABLE_KAS_SYNC").Delete(&models.PengaturanSistem{})
	database.DB.Create(&models.PengaturanSistem{Key: "ENABLE_KAS_SYNC", Value: "true"})

	uc := UserContext{AdminID: 9102, Role: "Superadmin", Token: "tok", Kanal: "web"}
	ctx := context.Background()

	// Nota #101 (Toko A, tanggal_kirim=2026-08-05, Roti Keju Coklat kirim 10 @ 18.000 = Rp 180.000)
	// Sesi tanggal 2026-12-21: retur 2 pcs + lunas nota #101 -> harus digabung jadi SATU PUT /api/notas/101
	// dengan TotalBayar = (10-2)*18.000 = Rp 144.000, tanggal_kirim TETAP 2026-08-05, tanggal_lunas = 2026-12-21!
	rStart := HandleAsistenInput(ctx, uc, "mulai input kemarin", nil, "")
	if rStart.Status != "sesi" || !strings.Contains(rStart.Pesan, "21 Des 2026") {
		t.Fatalf("[C] mulai sesi gagal: %+v", rStart)
	}

	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
		return &GeminiIntentResult{
			Aksi: "tulis_ubah_nota",
			Params: map[string]interface{}{
				"toko":  "Toko A",
				"items": []interface{}{map[string]interface{}{"barang": "Roti Keju Coklat", "banyak_retur": 2}},
			},
		}, nil
	}))
	rAdd1 := HandleAsistenInput(ctx, uc, "retur Toko A roti keju coklat 2", nil, "")
	if rAdd1.Status != "sesi" {
		t.Fatalf("[C] tambah retur ke sesi gagal: %+v", rAdd1)
	}

	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
		return &GeminiIntentResult{
			Aksi: "tulis_ubah_nota",
			Params: map[string]interface{}{
				"nota_id":  101,
				"toko":     "Toko A",
				"is_lunas": true,
			},
		}, nil
	}))
	rAdd2 := HandleAsistenInput(ctx, uc, "Toko A nota 101 lunas", nil, "")
	if rAdd2.Status != "sesi" {
		t.Fatalf("[C] tambah lunas ke sesi gagal: %+v", rAdd2)
	}

	rDone := HandleAsistenInput(ctx, uc, "selesai", nil, "")
	if rDone.Status != "dipratinjau" || rDone.PendingID == "" {
		t.Fatalf("[C] pratinjau selesai gagal: %+v", rDone)
	}
	if !strings.Contains(rDone.Pesan, "1 catatan") || !strings.Contains(rDone.Pesan, "Rp 144.000") {
		t.Fatalf("[C] retur + lunas nota sama harus digabung jadi 1 catatan dengan total sesudah retur Rp 144.000, dapat:\n%s", rDone.Pesan)
	}

	rSave := HandleKonfirmasiWithDB(ctx, db, uc, rDone.PendingID, "simpan", time.Now())
	if rSave.Status != "disimpan" {
		t.Fatalf("[C] simpan gagal: %+v", rSave)
	}
	mb.mu.Lock()
	calls := append([]string{}, mb.callLog...)
	n101 := *mb.notaRecords[101]
	saldoAfter := mb.saldoKas
	mb.mu.Unlock()
	if len(calls) != 1 || calls[0] != "PUT /api/notas/101" {
		t.Fatalf("[C] harus tepat 1 PUT /api/notas/101 (tidak boleh 2 PUT saling menimpa!), dapat: %v", calls)
	}
	if n101.TanggalKirim != "2026-08-05" {
		t.Fatalf("[C] tanggal_kirim nota lama tidak boleh berubah! mau 2026-08-05, dapat %s", n101.TanggalKirim)
	}
	if n101.TanggalLunas == nil || *n101.TanggalLunas != "2026-12-21" {
		t.Fatalf("[C] tanggal_lunas harus memakai tanggal sesi 2026-12-21, dapat %v", n101.TanggalLunas)
	}
	if !n101.IsLunas || n101.Details[0].BanyakRetur != 2 || n101.TotalBayar != 144000 {
		t.Fatalf("[C] nota #101 harus lunas + retur 2 + total 144000, dapat: %+v", n101)
	}
	if saldoAfter != 1144000 {
		t.Fatalf("[C] saldo kas harus 1.000.000 + 144.000 = 1.144.000 (tanpa double kas), dapat %.0f", saldoAfter)
	}

	// Uji retur melebihi jumlah kirim (kirim 10, retur 15) -> DITOLAK!
	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
		return &GeminiIntentResult{
			Aksi: "massal",
			DaftarAksi: []GeminiSubAction{
				{Aksi: "tulis_catat_kas", Params: map[string]interface{}{"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 10000, "tanggal": "2026-12-21", "keterangan": "es"}},
				{Aksi: "tulis_ubah_nota", Params: map[string]interface{}{"toko": "Toko B", "items": []interface{}{map[string]interface{}{"barang": "Roti Keju Coklat", "banyak_retur": 15}}}},
			},
		}, nil
	}))
	rOver := HandleAsistenInput(ctx, uc, "es 10 ribu dan retur Toko B keju coklat 15", nil, "")
	if rOver.Status != "draf" || !strings.Contains(rOver.Pesan, "tidak boleh melebihi jumlah kirim") {
		t.Fatalf("[C] retur > jumlah kirim harus ditolak jelas, dapat: %+v", rOver)
	}
}

// =============================================================================
// UJI (d): DUA KEKURANGAN DITANYAKAN SEKALIGUS + JAWABAN "semua tanggal 22",
//          "nomor 3 keju coklat", DAN SEMUA KOREKSI PRATINJAU
// =============================================================================
func TestMassal_D_DuaKekuranganSekaligusDanSemuaKoreksi(t *testing.T) {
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

	uc := UserContext{AdminID: 9103, Role: "Superadmin", Token: "tok", Kanal: "web"}
	ctx := context.Background()

	// 4 catatan dengan 2 kekurangan/ambiguitas sekaligus:
	// #1 Kas tanpa tanggal
	// #2 Nota Toko A lengkap (Roti Tawar 10)
	// #3 Nota Toko B tanpa tanggal + barang ambigu "keju" (Roti Keju Coklat vs Roti Keju Susu)
	// #4 Kas lengkap (bensin 30 ribu)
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

	rDraft := HandleAsistenInput(ctx, uc, "input 4 catatan ada kekurangan", nil, "")
	if rDraft.Status != "draf" {
		t.Fatalf("[D1] harus jadi draf massal menanyakan semua kekurangan, dapat: %+v", rDraft)
	}
	if !strings.Contains(rDraft.Pesan, "Nomor 1") || !strings.Contains(rDraft.Pesan, "Nomor 3") || !strings.Contains(rDraft.Pesan, "Nomor 4") {
		t.Fatalf("[D1] semua kekurangan harus ditanyakan sekaligus dengan nomornya, dapat:\n%s", rDraft.Pesan)
	}

	// Jawab sekaligus: "semua tanggal 22, nomor 3 keju coklat" -> langsung selesai jadi pratinjau!
	rPrev := HandleAsistenInput(ctx, uc, "semua tanggal 22, nomor 3 keju coklat", nil, "")
	if rPrev.Status != "dipratinjau" || rPrev.PendingID == "" {
		t.Fatalf("[D2] jawaban 'semua tanggal 22, nomor 3 keju coklat' harus melengkapi semua & buat pratinjau, dapat: %+v", rPrev)
	}
	oldPendingID := rPrev.PendingID

	// Koreksi 1: "nomor 2 jadi 45 ribu" -> pratinjau lama batal, pratinjau baru terbit!
	rCorr1 := HandleAsistenInput(ctx, uc, "nomor 2 jadi 45 ribu", nil, "")
	if rCorr1.Status != "dipratinjau" || rCorr1.PendingID == "" || rCorr1.PendingID == oldPendingID || !strings.Contains(rCorr1.Pesan, "Rp 45.000") {
		t.Fatalf("[D3] koreksi 'nomor 2 jadi 45 ribu' gagal: %+v", rCorr1)
	}
	// Pastikan PendingID lama benar-benar dibatalkan!
	rTryOld := HandleKonfirmasiWithDB(ctx, db, uc, oldPendingID, "simpan", time.Now())
	if rTryOld.Status != "ditolak" {
		t.Fatalf("[D3] pratinjau lama harus sudah dibatalkan setelah koreksi, dapat: %+v", rTryOld)
	}

	// Koreksi 2: "Toko B keju 9" -> qty Roti Keju Coklat Toko B jadi 9!
	rCorr2 := HandleAsistenInput(ctx, uc, "Toko B keju 9", nil, "")
	if rCorr2.Status != "dipratinjau" || !strings.Contains(rCorr2.Pesan, "Roti Keju Coklat 9") {
		t.Fatalf("[D4] koreksi 'Toko B keju 9' gagal: %+v", rCorr2)
	}

	// Koreksi 3: "nomor 4 hapus" -> jumlah catatan berkurang dari 4 ke 3!
	rCorr3 := HandleAsistenInput(ctx, uc, "nomor 4 hapus", nil, "")
	if rCorr3.Status != "dipratinjau" || !strings.Contains(rCorr3.Pesan, "3 catatan") || strings.Contains(rCorr3.Pesan, "Toko A") {
		t.Fatalf("[D5] koreksi 'nomor 4 hapus' gagal: %+v", rCorr3)
	}

	// Koreksi 4: "tambah parkir 2 ribu" -> bertambah kembali menjadi 4 catatan dengan parkir Rp 2.000!
	rCorr4 := HandleAsistenInput(ctx, uc, "tambah parkir 2 ribu", nil, "")
	if rCorr4.Status != "dipratinjau" || !strings.Contains(rCorr4.Pesan, "4 catatan") || !strings.Contains(rCorr4.Pesan, "parkir") || !strings.Contains(rCorr4.Pesan, "Rp 2.000") {
		t.Fatalf("[D6] koreksi 'tambah parkir 2 ribu' gagal: %+v", rCorr4)
	}

	// Koreksi 5: koreksi tidak jelas ("nomor 99 jadi abc") -> bertanya, bukan merusak data!
	rUnclear := HandleAsistenInput(ctx, uc, "nomor 99 jadi abc", nil, "")
	if rUnclear.Status != "tanya_balik" {
		t.Fatalf("[D7] koreksi tidak jelas harus bertanya, dapat: %+v", rUnclear)
	}

	// Uji pelunasan multi-nota ("Toko A lunas" tanpa "semua") -> bertanya + tombol "Semua", lalu jawab "semua" -> ekspansi 2 nota!
	CancelActivePreviews(db, uc.AdminID, uc.Kanal)
	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
		return &GeminiIntentResult{
			Aksi: "massal",
			DaftarAksi: []GeminiSubAction{
				{Aksi: "tulis_catat_kas", Params: map[string]interface{}{"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 10000, "tanggal": "2026-12-22", "keterangan": "air"}},
				{Aksi: "tulis_ubah_nota", Params: map[string]interface{}{"toko": "Toko A", "is_lunas": true, "tanggal_lunas": "2026-12-22"}},
			},
		}, nil
	}))
	rMultiLunas := HandleAsistenInput(ctx, uc, "air 10 ribu dan Toko A lunas", nil, "")
	if rMultiLunas.Status != "draf" || !strings.Contains(rMultiLunas.Pesan, "2 nota belum lunas") {
		t.Fatalf("[D8] Toko A lunas (2 nota belum lunas) harus tanya, dapat: %+v", rMultiLunas)
	}
	hasSemuaBtn := false
	for _, b := range rMultiLunas.Tombol {
		if strings.Contains(b.Label, "Semua") && strings.Contains(b.Nilai, "semua_nota:true") {
			hasSemuaBtn = true
		}
	}
	if !hasSemuaBtn {
		t.Fatalf("[D8] tombol 'Semua' wajib disediakan saat pelunasan multi-nota: %+v", rMultiLunas.Tombol)
	}
	rAllExp := HandleAsistenInput(ctx, uc, "nomor 2 semua", nil, "")
	if rAllExp.Status != "dipratinjau" || !strings.Contains(rAllExp.Pesan, "3 catatan") || !strings.Contains(rAllExp.Pesan, "NT/20260805/1-0001") || !strings.Contains(rAllExp.Pesan, "NT/20260808/1-0002") {
		t.Fatalf("[D8] jawab 'nomor 2 semua' harus ekspansi kedua nota Toko A, dapat:\n%s", rAllExp.Pesan)
	}
}

// =============================================================================
// UJI (e): SIMPAN 2x, UPDATE TELEGRAM GANDA, GAGAL DI #4 DARI 10, TIMEOUT CEK GET,
//          RECHECK BERUBAH, SESI KEDALUWARSA, TANPA IZIN, ISOLASI ADMIN & KANAL
// =============================================================================
func TestMassal_E_KeamananKegagalanDanIsolasi(t *testing.T) {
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

	ucA := UserContext{AdminID: 9104, Role: "Superadmin", Token: "tokA", Kanal: "web"}
	ucATg := UserContext{AdminID: 9104, Role: "Superadmin", Token: "tokA", Kanal: "telegram"}
	ucB := UserContext{AdminID: 9105, Role: "Superadmin", Token: "tokB", Kanal: "web"}
	ucKasOnly := UserContext{AdminID: 9106, Role: "Kasir", Permissions: []string{"manage_kas"}, Token: "tokK", Kanal: "web"}
	ctx := context.Background()

	// E1: Simpan ditekan dua kali -> kedua ditolak!
	twoKas := []GeminiSubAction{
		{Aksi: "tulis_catat_kas", Params: map[string]interface{}{"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 10000, "tanggal": "2026-12-21", "keterangan": "item1"}},
		{Aksi: "tulis_catat_kas", Params: map[string]interface{}{"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 20000, "tanggal": "2026-12-21", "keterangan": "item2"}},
	}
	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
		return &GeminiIntentResult{Aksi: "massal", DaftarAksi: twoKas}, nil
	}))
	p1 := HandleAsistenInput(ctx, ucA, "2 kas", nil, "")
	if p1.Status != "dipratinjau" {
		t.Fatalf("[E1] pratinjau gagal: %+v", p1)
	}
	// Admin lain mencoba konfirmasi PendingID milik Admin A -> DITOLAK!
	rOther := HandleKonfirmasiWithDB(ctx, db, ucB, p1.PendingID, "simpan", time.Now())
	if rOther.Status != "ditolak" || !strings.Contains(strings.ToLower(rOther.Pesan), "bukan milik") {
		t.Fatalf("[E1] admin lain tidak boleh konfirmasi pratinjau Admin A: %+v", rOther)
	}
	s1 := HandleKonfirmasiWithDB(ctx, db, ucA, p1.PendingID, "simpan", time.Now())
	s2 := HandleKonfirmasiWithDB(ctx, db, ucA, p1.PendingID, "simpan", time.Now())
	if s1.Status != "disimpan" || s2.Status != "ditolak" {
		t.Fatalf("[E1] simpan 2x harus s1=disimpan s2=ditolak, dapat s1=%+v s2=%+v", s1, s2)
	}

	// E2: Update Telegram ganda (update_id sama dikirim 2x) -> diproses 1x saja!
	dupUpdID := int64(99887766)
	ok1, err1 := MarkUpdateProcessed(db, dupUpdID)
	ok2, err2 := MarkUpdateProcessed(db, dupUpdID)
	if err1 != nil || err2 != nil || !ok1 || ok2 {
		t.Fatalf("[E2] update Telegram ganda harus ok1=true ok2=false, dapat ok1=%v ok2=%v err=%v/%v", ok1, ok2, err1, err2)
	}

	// E3: Gagal di nomor 4 dari 10 -> berhenti di #4, sebutkan 1..3 tersimpan & 4..10 belum, buat pratinjau baru HANYA untuk 7 sisanya!
	tenKas := make([]GeminiSubAction, 10)
	for i := 0; i < 10; i++ {
		tenKas[i] = GeminiSubAction{
			Aksi: "tulis_catat_kas",
			Params: map[string]interface{}{
				"jenis": "KELUAR", "kategori": "RUMAH_TANGGA",
				"nominal": 1000 * (i + 1), "tanggal": "2026-12-21",
				"keterangan": fmt.Sprintf("kas_fail_%d", i+1),
			},
		}
	}
	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
		return &GeminiIntentResult{Aksi: "massal", DaftarAksi: tenKas}, nil
	}))
	p10 := HandleAsistenInput(ctx, ucA, "10 kas uji gagal", nil, "")
	if p10.Status != "dipratinjau" {
		t.Fatalf("[E3] pratinjau 10 kas gagal: %+v", p10)
	}
	mb.mu.Lock()
	mb.writeCallCount = 0
	mb.callLog = nil
	mb.failOnCallIndex = 4
	mb.mu.Unlock()

	rFail := HandleKonfirmasiWithDB(ctx, db, ucA, p10.PendingID, "simpan", time.Now())
	mb.mu.Lock()
	callsAfterFail := len(mb.callLog)
	mb.failOnCallIndex = 0
	mb.mu.Unlock()
	if callsAfterFail != 4 {
		t.Fatalf("[E3] harus BERHENTI di call ke-4 (tidak melanjutkan 5..10), dapat %d calls", callsAfterFail)
	}
	if rFail.Status != "dipratinjau" || rFail.PendingID == "" || rFail.PendingID == p10.PendingID {
		t.Fatalf("[E3] gagal di #4 harus buat pratinjau baru untuk sisanya: %+v", rFail)
	}
	if !strings.Contains(rFail.Pesan, "nomor 1, 2, 3") || !strings.Contains(rFail.Pesan, "nomor 4, 5, 6, 7, 8, 9, 10") || !strings.Contains(rFail.Pesan, "7 catatan") {
		t.Fatalf("[E3] pesan gagal sebagian harus menyebut nomor tersimpan 1..3, belum 4..10, dan pratinjau sisa 7 catatan:\n%s", rFail.Pesan)
	}
	// Simpan pratinjau sisa (7 catatan) -> sekarang sukses 7 catatan tanpa menduplikasi 1..3!
	rRemSave := HandleKonfirmasiWithDB(ctx, db, ucA, rFail.PendingID, "simpan", time.Now())
	if rRemSave.Status != "disimpan" || !strings.Contains(rRemSave.Pesan, "Semua 7 catatan berhasil disimpan") {
		t.Fatalf("[E3] simpan sisa 7 catatan gagal: %+v", rRemSave)
	}

	// E4: Timeout pada step -> cek lewat GET dulu (jika data masuk saat timeout, jangan ulang POST, lanjutkan!)
	origClient := internalHTTPClient
	internalHTTPClient = &http.Client{Timeout: 200 * time.Millisecond}
	defer func() { internalHTTPClient = origClient }()

	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
		return &GeminiIntentResult{Aksi: "massal", DaftarAksi: twoKas}, nil
	}))
	pTo := HandleAsistenInput(ctx, ucA, "2 kas uji timeout", nil, "")
	mb.mu.Lock()
	mb.writeCallCount = 0
	mb.callLog = nil
	mb.timeoutOnCallIdx = 1
	mb.timeoutPersisted = true
	mb.mu.Unlock()
	rTo := HandleKonfirmasiWithDB(ctx, db, ucA, pTo.PendingID, "simpan", time.Now())
	mb.mu.Lock()
	mb.timeoutOnCallIdx = 0
	callsTo := len(mb.callLog)
	mb.mu.Unlock()
	internalHTTPClient = origClient
	if rTo.Status != "disimpan" || callsTo != 2 {
		t.Fatalf("[E4] timeout dengan data terkonfirmasi lewat GET harus lanjut tanpa retry POST ganda, dapat status=%s calls=%d pesan=%s", rTo.Status, callsTo, rTo.Pesan)
	}

	// E5: Data berubah antara pratinjau & simpan -> JANGAN simpan apa pun, buat pratinjau baru!
	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
		return &GeminiIntentResult{
			Aksi: "massal",
			DaftarAksi: []GeminiSubAction{
				{Aksi: "tulis_catat_kas", Params: map[string]interface{}{"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 5000, "tanggal": "2026-12-21", "keterangan": "sebelum_ubah"}},
				{Aksi: "tulis_ubah_nota", Params: map[string]interface{}{"nota_id": 201, "is_lunas": true, "tanggal_lunas": "2026-12-21"}},
			},
		}, nil
	}))
	pRec := HandleAsistenInput(ctx, ucA, "kas + lunas nota 201", nil, "")
	if pRec.Status != "dipratinjau" {
		t.Fatalf("[E5] pratinjau recheck gagal: %+v", pRec)
	}
	// Simulasi data nota #201 berubah di backend sebelum tombol Simpan ditekan
	mb.mu.Lock()
	mb.notaRecords[201].TotalBayar = 175000
	mb.callLog = nil
	mb.mu.Unlock()
	rRec := HandleKonfirmasiWithDB(ctx, db, ucA, pRec.PendingID, "simpan", time.Now())
	mb.mu.Lock()
	callsRec := len(mb.callLog)
	mb.notaRecords[201].TotalBayar = 180000
	mb.mu.Unlock()
	if callsRec != 0 || rRec.Status != "dipratinjau" || !strings.Contains(rRec.Pesan, "Data telah berubah") {
		t.Fatalf("[E5] data berubah harus batal simpan (0 write call) & buat pratinjau baru, dapat calls=%d resp=%+v", callsRec, rRec)
	}

	// E6: Pratinjau massal kedaluwarsa (>15 menit) & Sesi kedaluwarsa (>60 menit)
	rExp := HandleKonfirmasiWithDB(ctx, db, ucA, rRec.PendingID, "simpan", time.Now().Add(16*time.Minute))
	if rExp.Status != "ditolak" || !strings.Contains(rExp.Pesan, "15 menit") {
		t.Fatalf("[E6] pratinjau massal >15 menit harus kedaluwarsa, dapat: %+v", rExp)
	}
	_ = HandleAsistenInput(ctx, ucA, "mulai input kemarin", nil, "")
	sesiRec, _ := GetActiveSesi(db, ucA.AdminID, ucA.Kanal, time.Now())
	if sesiRec == nil {
		t.Fatalf("[E6] sesi harusnya aktif")
	}
	// Mundurkan kedaluwarsa ke masa lampau (>60 menit berlalu)
	db.Model(&models.AsistenPending{}).Where("id = ?", sesiRec.ID).Update("kedaluwarsa", time.Now().Add(-1*time.Minute))
	if _, spAfter := GetActiveSesi(db, ucA.AdminID, ucA.Kanal, time.Now()); spAfter != nil {
		t.Fatalf("[E6] sesi kedaluwarsa tidak boleh aktif lagi")
	}

	// E7: Satu catatan tanpa izin (Kasir hanya punya manage_kas, tidak punya manage_nota_jual) -> ditolak!
	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
		return &GeminiIntentResult{
			Aksi: "massal",
			DaftarAksi: []GeminiSubAction{
				{Aksi: "tulis_catat_kas", Params: map[string]interface{}{"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 10000, "tanggal": "2026-12-21", "keterangan": "ok"}},
				{Aksi: "tulis_buat_nota", Params: map[string]interface{}{"toko": "Toko A", "tanggal_kirim": "2026-12-21", "items": []interface{}{map[string]interface{}{"barang": "Roti Tawar", "banyak_kirim": 5}}}},
			},
		}, nil
	}))
	rNoPerm := HandleAsistenInput(ctx, ucKasOnly, "kas dan buat nota", nil, "")
	if rNoPerm.Status != "ditolak" || !strings.Contains(strings.ToLower(rNoPerm.Pesan), "izin") {
		t.Fatalf("[E7] satu catatan tanpa izin harus menolak seluruh paket, dapat: %+v", rNoPerm)
	}

	// E8: Isolasi sesi milik admin lain & isolasi Web vs Telegram + pertanyaan baca tidak menutup sesi + ganti tanggal ke Y
	_ = HandleAsistenInput(ctx, ucA, "mulai input kemarin", nil, "")
	// Admin B tidak melihat sesi Admin A
	if _, sB := GetActiveSesi(db, ucB.AdminID, ucB.Kanal, time.Now()); sB != nil {
		t.Fatalf("[E8] sesi Admin A tidak boleh terlihat oleh Admin B")
	}
	// Kanal Telegram milik Admin A terpisah dari kanal Web Admin A
	if _, sTg := GetActiveSesi(db, ucATg.AdminID, ucATg.Kanal, time.Now()); sTg != nil {
		t.Fatalf("[E8] sesi Web Admin A harus terpisah dari sesi Telegram Admin A")
	}
	// Pertanyaan baca di dalam sesi TIDAK menutup sesi
	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
		return &GeminiIntentResult{Aksi: "baca_kas", Params: map[string]interface{}{}}, nil
	}))
	rRead := HandleAsistenInput(ctx, ucA, "berapa saldo kas?", nil, "")
	if rRead.Status != "dibaca" {
		t.Fatalf("[E8] pertanyaan baca di dalam sesi harus tetap dibaca: %+v", rRead)
	}
	if _, sStill := GetActiveSesi(db, ucA.AdminID, ucA.Kanal, time.Now()); sStill == nil {
		t.Fatalf("[E8] pertanyaan baca tidak boleh menutup sesi!")
	}
	// Tambah 1 item di tanggal kemarin (2026-12-21), lalu "ganti tanggal ke 2026-12-20", tambah item ke-2 -> hanya item ke-2 yang pakai 2026-12-20!
	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
		return &GeminiIntentResult{Aksi: "tulis_catat_kas", Params: map[string]interface{}{"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 11000, "keterangan": "item_tgl_lama"}}, nil
	}))
	_ = HandleAsistenInput(ctx, ucA, "item lama 11 ribu", nil, "")
	rChg := HandleAsistenInput(ctx, ucA, "ganti tanggal ke 2026-12-20", nil, "")
	if rChg.Status != "sesi" || !strings.Contains(rChg.Pesan, "20 Des 2026") {
		t.Fatalf("[E8] ganti tanggal gagal: %+v", rChg)
	}
	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
		return &GeminiIntentResult{Aksi: "tulis_catat_kas", Params: map[string]interface{}{"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 12000, "keterangan": "item_tgl_baru"}}, nil
	}))
	_ = HandleAsistenInput(ctx, ucA, "item baru 12 ribu", nil, "")
	rFin := HandleAsistenInput(ctx, ucA, "selesai", nil, "")
	if rFin.Status != "dipratinjau" || !strings.Contains(rFin.Pesan, "item_tgl_lama (21 Des 2026)") || !strings.Contains(rFin.Pesan, "item_tgl_baru (20 Des 2026)") {
		t.Fatalf("[E8] ganti tanggal hanya boleh berlaku untuk catatan sesudahnya:\n%s", rFin.Pesan)
	}
}

// =============================================================================
// UJI (f): ENABLE_KAS_SYNC = true DAN false
// =============================================================================
func TestMassal_F_EnableKasSyncTrueDanFalse(t *testing.T) {
	for _, syncOn := range []bool{true, false} {
		name := "KAS_SYNC_FALSE"
		if syncOn {
			name = "KAS_SYNC_TRUE"
		}
		t.Run(name, func(t *testing.T) {
			db := getTestDB(t)
			origDB := database.DB
			database.DB = db
			defer func() { database.DB = origDB }()

			val := "false"
			if syncOn {
				val = "true"
			}
			db.Where("key = ?", "ENABLE_KAS_SYNC").Delete(&models.PengaturanSistem{})
			db.Create(&models.PengaturanSistem{Key: "ENABLE_KAS_SYNC", Value: val})

			mb := newMockBatchBackend(t, 1000000, syncOn)
			defer mb.srv.Close()
			defer useMockInternalServer(t, mb.srv)()
			SetNowWIBForTest(func() time.Time { return fixedWIB(2026, 12, 22) })
			defer SetNowWIBForTest(nil)
			defer SetIntentParserForTest(nil)
			rateLimiter.Reset()

			uc := UserContext{AdminID: 9107, Role: "Superadmin", Token: "tok", Kanal: "web"}
			ctx := context.Background()

			// 1 kas keluar 20.000 + 1 pembelian lunas 250.000 + 1 pelunasan nota #102 (150.000)
			SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
				return &GeminiIntentResult{
					Aksi: "massal",
					DaftarAksi: []GeminiSubAction{
						{Aksi: "tulis_catat_kas", Params: map[string]interface{}{"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 20000, "tanggal": "2026-12-21", "keterangan": "galon"}},
						{Aksi: "tulis_catat_pembelian", Params: map[string]interface{}{"tanggal": "2026-12-21", "is_lunas": true, "items": []interface{}{map[string]interface{}{"bahan": "Tepung Terigu", "qty": 1, "satuan": "Sak", "harga": 250000, "jenis_harga": "total"}}}},
						{Aksi: "tulis_ubah_nota", Params: map[string]interface{}{"nota_id": 102, "is_lunas": true, "tanggal_lunas": "2026-12-21"}},
					},
				}, nil
			}))

			rPrev := HandleAsistenInput(ctx, uc, "galon 20 ribu, beli tepung 1 sak 250 ribu total lunas, nota 102 lunas", nil, "")
			if rPrev.Status != "dipratinjau" {
				t.Fatalf("pratinjau gagal: %+v", rPrev)
			}
			if syncOn {
				// 1.000.000 - 20.000 - 250.000 + 150.000 = 880.000
				if !strings.Contains(rPrev.Pesan, "Rp 880.000") {
					t.Fatalf("ENABLE_KAS_SYNC=true saldo pratinjau harus Rp 880.000:\n%s", rPrev.Pesan)
				}
			} else {
				// Hanya kas manual: 1.000.000 - 20.000 = 980.000
				if !strings.Contains(rPrev.Pesan, "Rp 980.000") || !strings.Contains(rPrev.Pesan, "NONAKTIF") {
					t.Fatalf("ENABLE_KAS_SYNC=false saldo pratinjau harus Rp 980.000 + info nonaktif:\n%s", rPrev.Pesan)
				}
			}

			rSave := HandleKonfirmasiWithDB(ctx, db, uc, rPrev.PendingID, "simpan", time.Now())
			if rSave.Status != "disimpan" {
				t.Fatalf("simpan gagal: %+v", rSave)
			}
			mb.mu.Lock()
			kasCalls := 0
			for _, c := range mb.callLog {
				if c == "POST /api/kas" {
					kasCalls++
				}
			}
			finalSaldo := mb.saldoKas
			mb.mu.Unlock()
			// JANGAN pernah membuat transaksi kas tambahan untuk pelunasan atau pembelian lunas!
			if kasCalls != 1 {
				t.Fatalf("harus tepat 1 POST /api/kas (tidak boleh membuat kas tambahan untuk pembelian/pelunasan), dapat %d", kasCalls)
			}
			wantSaldo := 980000.0
			if syncOn {
				wantSaldo = 880000.0
			}
			if finalSaldo != wantSaldo {
				t.Fatalf("saldo akhir mau %.0f, dapat %.0f", wantSaldo, finalSaldo)
			}
		})
	}
}

// =============================================================================
// UJI (a) INTEGRASI NYATA: SATU SESI PENUH LEWAT 7 PESAN DENGAN TANGGAL KEMARIN
//         BANDINGKAN SEMUA TABEL LAMA DAN SALDO DENGAN INPUT LEWAT ROUTE BIASA
// =============================================================================
func TestMassal_A_SesiHarian7PesanIdentikRouteBiasa(t *testing.T) {
	if os.Getenv("RUN_ASISTEN_INTEGRATION") != "1" {
		t.Skip("set RUN_ASISTEN_INTEGRATION=1 untuk menjalankan uji integrasi penuh 7 pesan vs route biasa")
	}
	if database.DB == nil {
		database.ConnectDB()
	}
	cfg := LoadConfigFromEnv()
	currentConfig = cfg
	rateLimiter.Reset()

	// Gunakan waktu tetap 2026-12-22 sehingga "kemarin" = 2026-12-21
	SetNowWIBForTest(func() time.Time { return fixedWIB(2026, 12, 22) })
	defer SetNowWIBForTest(nil)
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

	// Helper membuat pasangan toko + 2 nota belum lunas + 1 nota KIRIM belum diretur agar bisa dibandingkan head-to-head
	// antara jalur Sesi Harian 7 pesan vs jalur Route Biasa pada data awal yang 100% simetris!
	type snapshotState struct {
		SaldoDelta       float64
		StokTepungDelta  float64
		KasRows          []string
		PembelianRows    []string
		NotaUpdatedRows  []string
		NotaCreatedRows  []string
	}
	reTimePrefix := regexp.MustCompile(`^\[\d{2}:\d{2} WIB\] `)

	setupPair := func(suffix string) (tokoLunasID, tokoReturID, tokoBaruID uint, notaLunas1ID, notaLunas2ID, notaReturID uint) {
		mkToko := func(name string) uint {
			r, err := CallInternalAPI(ctx, http.MethodPost, "/api/tokos", uc.Token, map[string]interface{}{
				"NamaToko": name, "Alamat": "Jl Uji " + suffix, "NoTelp": "08123", "IsHarian": true,
			})
			if err != nil || r.StatusCode >= 300 {
				t.Fatalf("buat toko %s gagal: %v %v", name, err, r)
			}
			var tk models.Toko
			database.DB.Where("nama_toko = ?", name).Order("id desc").First(&tk)
			if tk.ID == 0 {
				t.Fatalf("toko %s tidak tersimpan di DB (body=%s)", name, string(r.Body))
			}
			return tk.ID
		}
		tokoLunasID = mkToko("Toko Uji Lunas " + suffix)
		tokoReturID = mkToko("Toko Uji Retur " + suffix)
		tokoBaruID = mkToko("Toko Uji Baru " + suffix)

		mkNota := func(tokoID uint, noNota, tgl, status string, qty int) uint {
			r, err := CallInternalAPI(ctx, http.MethodPost, "/api/notas", uc.Token, map[string]interface{}{
				"no_nota": noNota, "toko_id": tokoID, "tanggal_kirim": tgl,
				"status": status, "is_lunas": false,
				"details": []map[string]interface{}{{"barang_id": 1, "banyak_kirim": qty, "banyak_retur": 0}},
			})
			if err != nil || r.StatusCode >= 300 {
				t.Fatalf("buat nota %s gagal: %v %v", noNota, err, r)
			}
			var out struct{ ID uint `json:"id"` }
			_ = json.Unmarshal(r.Body, &out)
			return out.ID
		}
		notaLunas1ID = mkNota(tokoLunasID, "NT/20260801/"+suffix+"-01", "2026-08-01", "SELESAI", 10)
		notaLunas2ID = mkNota(tokoLunasID, "NT/20260802/"+suffix+"-02", "2026-08-02", "SELESAI", 5)
		notaReturID = mkNota(tokoReturID, "NT/20260803/"+suffix+"-03", "2026-08-03", "KIRIM", 10)
		return
	}

	captureDelta := func(saldoBefore, stokBefore float64, maxKasIDBefore, maxBeliIDBefore, maxNotaIDBefore uint, notaL1, notaL2, notaR uint, suffix string) snapshotState {
		saldoNow, _, _ := fetchKasListInternal(ctx, uc)
		var bh models.Bahan
		database.DB.First(&bh, 1)

		var kasList []models.TransaksiKas
		database.DB.Where("id > ?", maxKasIDBefore).Order("tanggal asc, kategori asc, jenis asc, nominal asc").Find(&kasList)
		var kasRows []string
		for _, k := range kasList {
			ket := reTimePrefix.ReplaceAllString(k.Keterangan, "")
			ket = strings.ReplaceAll(ket, suffix, "X")
			ket = regexp.MustCompile(`#\d+`).ReplaceAllString(ket, "#N")
			ket = regexp.MustCompile(`NT/\S+`).ReplaceAllString(ket, "NT/X")
			kasRows = append(kasRows, fmt.Sprintf("%s|%s|%s|%.0f|%s", k.Tanggal.Format("2006-01-02"), k.Kategori, k.Jenis, k.Nominal, ket))
		}

		var beliList []models.NotaPembelian
		database.DB.Preload("Details").Where("id > ?", maxBeliIDBefore).Order("id asc").Find(&beliList)
		var beliRows []string
		for _, b := range beliList {
			beliRows = append(beliRows, fmt.Sprintf("%s|%.0f|%v|%d", b.Tanggal.Format("2006-01-02"), b.TotalBiaya, b.IsLunas, len(b.Details)))
		}

		var updatedRows []string
		for _, nid := range []uint{notaL1, notaL2, notaR} {
			var n models.Nota
			database.DB.Preload("Details").First(&n, nid)
			tl := ""
			if n.TanggalLunas != nil {
				tl = n.TanggalLunas.Format("2006-01-02")
			}
			retQty := 0
			if len(n.Details) > 0 {
				retQty = n.Details[0].BanyakRetur
			}
			updatedRows = append(updatedRows, fmt.Sprintf("%s|%s|%v|%s|%.0f|%d", n.TanggalKirim.Format("2006-01-02"), n.Status, n.IsLunas, tl, n.TotalBayar, retQty))
		}

		var newNotas []models.Nota
		database.DB.Preload("Details").Where("id > ?", maxNotaIDBefore).Order("id asc").Find(&newNotas)
		var createdRows []string
		for _, n := range newNotas {
			createdRows = append(createdRows, fmt.Sprintf("%s|%s|%v|%.0f|%d", n.TanggalKirim.Format("2006-01-02"), n.Status, n.IsLunas, n.TotalBayar, len(n.Details)))
		}

		return snapshotState{
			SaldoDelta:      saldoNow - saldoBefore,
			StokTepungDelta: bh.Stok - stokBefore,
			KasRows:         kasRows,
			PembelianRows:   beliRows,
			NotaUpdatedRows: updatedRows,
			NotaCreatedRows: createdRows,
		}
	}

	// ---- JALUR 1: SESI HARIAN LEWAT 7 PESAN ----
	_, _, _, nL1A, nL2A, nRA := setupPair("SESI")
	saldoBefore1, _, _ := fetchKasListInternal(ctx, uc)
	var bh1 models.Bahan
	database.DB.First(&bh1, 1)
	var maxKas1, maxBeli1, maxNota1 uint
	database.DB.Model(&models.TransaksiKas{}).Select("COALESCE(MAX(id),0)").Scan(&maxKas1)
	database.DB.Model(&models.NotaPembelian{}).Select("COALESCE(MAX(id),0)").Scan(&maxBeli1)
	database.DB.Model(&models.Nota{}).Select("COALESCE(MAX(id),0)").Scan(&maxNota1)

	// Pesan 1: mulai
	m1 := HandleAsistenInput(ctx, uc, "mulai input kemarin", nil, "")
	if m1.Status != "sesi" || !strings.Contains(m1.Pesan, "21 Des 2026") {
		t.Fatalf("[A-P1] mulai gagal: %+v", m1)
	}
	// Pesan 2: rumah tangga (2 item terpisah)
	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
		return &GeminiIntentResult{
			Aksi:          "massal",
			KategoriAktif: "RUMAH_TANGGA",
			DaftarAksi: []GeminiSubAction{
				{Aksi: "tulis_catat_kas", Params: map[string]interface{}{"jenis": "KELUAR", "nominal": 25000, "keterangan": "gas SESI"}},
				{Aksi: "tulis_catat_kas", Params: map[string]interface{}{"jenis": "KELUAR", "nominal": 10000, "keterangan": "galon SESI"}},
			},
		}, nil
	}))
	m2 := HandleAsistenInput(ctx, uc, "rumah tangga: gas 25 ribu, galon 10 ribu", nil, "")
	if m2.Status != "sesi" || !strings.Contains(m2.Pesan, "total 2 catatan") {
		t.Fatalf("[A-P2] rumah tangga gagal: %+v", m2)
	}
	// Pesan 3: bahan (1 kas BAHAN tanpa qty/satuan + 1 pembelian bahan dengan 1 Sak di master)
	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
		return &GeminiIntentResult{
			Aksi:          "massal",
			KategoriAktif: "BAHAN",
			DaftarAksi: []GeminiSubAction{
				{Aksi: "tulis_catat_pembelian", Params: map[string]interface{}{"bahan": "plastik SESI", "harga": 15000}}, // otomatis jadi kas KELUAR BAHAN!
				{Aksi: "tulis_catat_pembelian", Params: map[string]interface{}{"is_lunas": true, "keterangan": "beli tepung SESI", "items": []interface{}{map[string]interface{}{"bahan": "Tepung Terigu Cakra", "qty": 1, "satuan": "Sak", "harga": 250000, "jenis_harga": "total"}}}},
			},
		}, nil
	}))
	m3 := HandleAsistenInput(ctx, uc, "bahan: plastik 15 ribu, tepung terigu cakra 1 sak 250 ribu total lunas", nil, "")
	if m3.Status != "sesi" || !strings.Contains(m3.Pesan, "total 4 catatan") {
		t.Fatalf("[A-P3] bahan gagal: %+v", m3)
	}
	// Pesan 4: pelunasan beberapa nota ("lunas semua")
	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
		return &GeminiIntentResult{
			Aksi:   "tulis_ubah_nota",
			Params: map[string]interface{}{"toko": "Toko Uji Lunas SESI", "is_lunas": true, "semua_nota": true},
		}, nil
	}))
	m4 := HandleAsistenInput(ctx, uc, "Toko Uji Lunas SESI lunas semua", nil, "")
	if m4.Status != "sesi" {
		t.Fatalf("[A-P4] pelunasan gagal: %+v", m4)
	}
	// Pesan 5: retur
	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
		return &GeminiIntentResult{
			Aksi:   "tulis_ubah_nota",
			Params: map[string]interface{}{"toko": "Toko Uji Retur SESI", "items": []interface{}{map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_retur": 2}}},
		}, nil
	}))
	m5 := HandleAsistenInput(ctx, uc, "retur Toko Uji Retur SESI roti tawar gandum 2", nil, "")
	if m5.Status != "sesi" {
		t.Fatalf("[A-P5] retur gagal: %+v", m5)
	}
	// Pesan 6: nota baru
	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
		return &GeminiIntentResult{
			Aksi: "tulis_buat_nota",
			Params: map[string]interface{}{
				"toko":  "Toko Uji Baru SESI",
				"items": []interface{}{map[string]interface{}{"barang": "Roti Tawar Gandum", "banyak_kirim": 10}},
			},
		}, nil
	}))
	m6 := HandleAsistenInput(ctx, uc, "nota baru Toko Uji Baru SESI roti tawar gandum 10", nil, "")
	if m6.Status != "sesi" {
		t.Fatalf("[A-P6] nota baru gagal: %+v", m6)
	}
	// Pesan 7: selesai -> pratinjau -> simpan!
	m7 := HandleAsistenInput(ctx, uc, "selesai", nil, "")
	if m7.Status != "dipratinjau" || m7.PendingID == "" {
		t.Fatalf("[A-P7] selesai gagal: %+v", m7)
	}
	mSave := HandleKonfirmasi(ctx, uc, m7.PendingID, "simpan")
	if mSave.Status != "disimpan" {
		t.Fatalf("[A-SAVE] simpan sesi gagal: %+v", mSave)
	}
	stateSesi := captureDelta(saldoBefore1, bh1.Stok, maxKas1, maxBeli1, maxNota1, nL1A, nL2A, nRA, "SESI")

	// ---- JALUR 2: ROUTE BIASA LANGSUNG PADA DATA SIMETRIS ----
	_, _, tokoBaruB, nL1B, nL2B, nRB := setupPair("ROUTE")
	saldoBefore2, _, _ := fetchKasListInternal(ctx, uc)
	var bh2 models.Bahan
	database.DB.First(&bh2, 1)
	var maxKas2, maxBeli2, maxNota2 uint
	database.DB.Model(&models.TransaksiKas{}).Select("COALESCE(MAX(id),0)").Scan(&maxKas2)
	database.DB.Model(&models.NotaPembelian{}).Select("COALESCE(MAX(id),0)").Scan(&maxBeli2)
	database.DB.Model(&models.Nota{}).Select("COALESCE(MAX(id),0)").Scan(&maxNota2)

	// 1-3: Kas manual (gas, galon, plastik)
	for _, k := range []map[string]interface{}{
		{"tanggal": "2026-12-21", "kategori": "RUMAH_TANGGA", "jenis": "KELUAR", "nominal": 25000, "keterangan": "[10:00 WIB] gas ROUTE"},
		{"tanggal": "2026-12-21", "kategori": "RUMAH_TANGGA", "jenis": "KELUAR", "nominal": 10000, "keterangan": "[10:00 WIB] galon ROUTE"},
		{"tanggal": "2026-12-21", "kategori": "BAHAN", "jenis": "KELUAR", "nominal": 15000, "keterangan": "[10:00 WIB] plastik ROUTE"},
	} {
		r, err := CallInternalAPI(ctx, http.MethodPost, "/api/kas", uc.Token, k)
		if err != nil || r.StatusCode >= 300 {
			t.Fatalf("route kas gagal: %v %v", err, r)
		}
	}
	// 4: Pembelian tepung 1 sak (25000 gr) Rp 250.000 lunas
	if r, err := CallInternalAPI(ctx, http.MethodPost, "/api/pembelian", uc.Token, map[string]interface{}{
		"tanggal": "2026-12-21", "tanggal_lunas": "2026-12-21", "keterangan": "beli tepung ROUTE", "is_lunas": true,
		"details": []map[string]interface{}{{"bahan_id": 1, "qty": 25000, "harga_beli_satuan": 10, "subtotal": 250000}},
	}); err != nil || r.StatusCode >= 300 {
		t.Fatalf("route pembelian gagal: %v %v", err, r)
	}
	// 5-6: Pelunasan 2 nota Toko Uji Lunas ROUTE
	for _, nid := range []uint{nL1B, nL2B} {
		n, err := fetchNotaByIDInternal(ctx, uc, nid)
		if err != nil {
			t.Fatalf("get nota %d gagal: %v", nid, err)
		}
		var dets []map[string]interface{}
		for _, d := range n.Details {
			dets = append(dets, map[string]interface{}{
				"id": d.ID, "barang_id": d.BarangID, "banyak_kirim": d.BanyakKirim, "banyak_retur": d.BanyakRetur, "harga_jual": d.HargaJual,
			})
		}
		if r, err := CallInternalAPI(ctx, http.MethodPut, fmt.Sprintf("/api/notas/%d", nid), uc.Token, map[string]interface{}{
			"tanggal_kirim": n.TanggalKirim[:10], "assigned_to": n.AssignedTo, "status": n.Status,
			"is_lunas": true, "tanggal_lunas": "2026-12-21", "total_diskon": n.TotalDiskon, "total_voucher": n.TotalVoucher,
			"details": dets,
		}); err != nil || r.StatusCode >= 300 {
			t.Fatalf("route pelunasan nota %d gagal: %v %v", nid, err, r)
		}
	}
	// 7: Retur nota Toko Uji Retur ROUTE
	nRFull, _ := fetchNotaByIDInternal(ctx, uc, nRB)
	if r, err := CallInternalAPI(ctx, http.MethodPut, fmt.Sprintf("/api/notas/%d", nRB), uc.Token, map[string]interface{}{
		"tanggal_kirim": nRFull.TanggalKirim[:10], "assigned_to": nRFull.AssignedTo, "status": nRFull.Status,
		"is_lunas": false, "tanggal_lunas": "", "total_diskon": 0, "total_voucher": 0,
		"details": []map[string]interface{}{{"id": nRFull.Details[0].ID, "barang_id": 1, "banyak_kirim": 10, "banyak_retur": 2, "harga_jual": nRFull.Details[0].HargaJual}},
	}); err != nil || r.StatusCode >= 300 {
		t.Fatalf("route retur gagal: %v %v", err, r)
	}
	// 8: Nota baru Toko Uji Baru ROUTE
	if r, err := CallInternalAPI(ctx, http.MethodPost, "/api/notas", uc.Token, map[string]interface{}{
		"no_nota": "NT/20261221/ROUTE-NEW", "toko_id": tokoBaruB, "tanggal_kirim": "2026-12-21",
		"status": "KIRIM", "is_lunas": false,
		"details": []map[string]interface{}{{"barang_id": 1, "banyak_kirim": 10, "banyak_retur": 0}},
	}); err != nil || r.StatusCode >= 300 {
		t.Fatalf("route nota baru gagal: %v %v", err, r)
	}
	stateRoute := captureDelta(saldoBefore2, bh2.Stok, maxKas2, maxBeli2, maxNota2, nL1B, nL2B, nRB, "ROUTE")

	// ---- BANDINGKAN: HARUS 100% IDENTIK! ----
	jSesi, _ := json.Marshal(stateSesi)
	jRoute, _ := json.Marshal(stateRoute)
	if string(jSesi) != string(jRoute) {
		t.Fatalf("[UJI A] hasil Sesi Harian 7 pesan TIDAK identik dengan Route Biasa!\nSESI : %s\nROUTE: %s", string(jSesi), string(jRoute))
	}
	t.Logf("[UJI A] IDENTIK 100%%! SaldoDelta=%.0f, StokTepungDelta=%.0f, Kas=%d, Beli=%d, NotaUpd=%d, NotaNew=%d",
		stateSesi.SaldoDelta, stateSesi.StokTepungDelta, len(stateSesi.KasRows), len(stateSesi.PembelianRows), len(stateSesi.NotaUpdatedRows), len(stateSesi.NotaCreatedRows))
}

// =============================================================================
// UJI (g): GEMINI ASLI PERBAIKAN 5 (MAKS 10 PANGGILAN, TERMASUK 1 SUARA PANJANG
//          DAN BAHASA JAWA)
// =============================================================================
func TestLiveGeminiPerbaikan5(t *testing.T) {
	if os.Getenv("RUN_LIVE_GEMINI_5") != "1" {
		t.Skip("set RUN_LIVE_GEMINI_5=1 untuk menjalankan uji Gemini asli Perbaikan 5 (maks 10 panggilan)")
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

	type live5Res struct {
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

	var results []live5Res

	// 1. Buka sesi harian kemarin (deterministik, 0 panggilan Gemini) + Pesan rumah tangga (panggilan 1)
	clearAll()
	_ = HandleAsistenInput(ctx, uc, "mulai input kemarin", nil, "")
	u1 := "rumah tangga: beli gas 25 ribu, galon 10 ribu, sabun cuci 15 ribu"
	r1, g1, e1 := callLive(u1, nil, "")
	h1, c1 := "GAGAL", ""
	if e1 != nil {
		h1, c1 = "BELUM TERUJI", e1.Error()
	} else if r1.Status == "sesi" && strings.Contains(r1.Pesan, "Ditambahkan 3 catatan") && strings.Contains(r1.Pesan, "RUMAH_TANGGA") {
		h1, c1 = "LULUS", "3 pengeluaran rumah tangga terpisah (tidak dijumlahkan), masuk sesi tanggal kemarin."
	} else {
		c1 = "status=" + r1.Status + " pesan=" + truncateStr(r1.Pesan, 180)
	}
	results = append(results, live5Res{1, "Sesi: rumah tangga 3 item terpisah", u1, toJSON(g1), "", errStr(e1), r1.Status, r1.Pesan, h1, c1})

	// 2. Di dalam sesi yang sama: kategori bahan (plastik nominal saja = kas BAHAN, tepung 1 sak = pembelian stok) (panggilan 2)
	u2 := "bahan: plastik kemasan 18 ribu, tepung terigu cakra 1 sak 250 ribu total lunas"
	r2, g2, e2 := callLive(u2, nil, "")
	h2, c2 := "GAGAL", ""
	if e2 != nil {
		h2, c2 = "BELUM TERUJI", e2.Error()
	} else if r2.Status == "sesi" && strings.Contains(r2.Pesan, "total 5 catatan") && strings.Contains(r2.Pesan, "Kas KELUAR [BAHAN]") && strings.Contains(r2.Pesan, "Pembelian") {
		h2, c2 = "LULUS", "Plastik masuk Kas KELUAR [BAHAN] dan tepung 1 sak masuk Pembelian (stok bertambah); total 5 catatan."
	} else {
		c2 = "status=" + r2.Status + " pesan=" + truncateStr(r2.Pesan, 180)
	}
	results = append(results, live5Res{2, "Sesi: bahan kas vs pembelian stok", u2, toJSON(g2), "", errStr(e2), r2.Status, r2.Pesan, h2, c2})

	// 3. Di dalam sesi yang sama: pertanyaan baca tidak menutup sesi (panggilan 3)
	u3 := "berapa saldo kas sekarang?"
	r3, g3, e3 := callLive(u3, nil, "")
	_, sesiStill := GetActiveSesi(database.DB, uc.AdminID, uc.Kanal, time.Now())
	h3, c3 := "GAGAL", ""
	if e3 != nil {
		h3, c3 = "BELUM TERUJI", e3.Error()
	} else if r3.Status == "dibaca" && sesiStill != nil && len(sesiStill.Items) == 5 {
		h3, c3 = "LULUS", "Pertanyaan baca dijawab dan sesi tetap aktif dengan 5 catatan."
	} else {
		c3 = fmt.Sprintf("status=%s sesiStill=%v", r3.Status, sesiStill != nil)
	}
	results = append(results, live5Res{3, "Sesi: pertanyaan baca tidak menutup sesi", u3, toJSON(g3), "", errStr(e3), r3.Status, r3.Pesan, h3, c3})

	// 4. Di dalam sesi yang sama: bahasa Jawa — nota baru + kas keluar (panggilan 4)
	u4 := "gawe nota anyar Bakery Berkah Solo roti tawar gandum sepuluh, karo metu kas rumah tangga parkir limang ewu"
	r4, g4, e4 := callLive(u4, nil, "")
	h4, c4 := "GAGAL", ""
	if e4 != nil {
		h4, c4 = "BELUM TERUJI", e4.Error()
	} else if r4.Status == "sesi" && strings.Contains(r4.Pesan, "total 7 catatan") && strings.Contains(r4.Pesan, "Bakery Berkah Solo") && strings.Contains(r4.Pesan, "Rp 5.000") {
		h4, c4 = "LULUS", "Bahasa Jawa (sepuluh=10, limang ewu=5000) terbaca sebagai 2 catatan terpisah, total 7 catatan."
	} else {
		c4 = "status=" + r4.Status + " pesan=" + truncateStr(r4.Pesan, 180)
	}
	results = append(results, live5Res{4, "Sesi: bahasa Jawa campuran (nota + kas)", u4, toJSON(g4), "", errStr(e4), r4.Status, r4.Pesan, h4, c4})

	// Tutup sesi -> cek pratinjau gabungan (0 panggilan Gemini!)
	rSelesai := HandleAsistenInput(ctx, uc, "selesai", nil, "")
	t.Logf("[Sesi selesai] status=%s pending=%s", rSelesai.Status, rSelesai.PendingID)

	// 5. Satu pesan di luar sesi berisi 4 catatan campuran tanggal kemarin (panggilan 5)
	clearAll()
	u5 := "catat kemarin: rumah tangga bensin 30 ribu, parkir 5 ribu, buat nota Pojok roti sobek susu 12, dan produksi matang roti tawar gandum 40"
	r5, g5, e5 := callLive(u5, nil, "")
	h5, c5 := "GAGAL", ""
	if e5 != nil {
		h5, c5 = "BELUM TERUJI", e5.Error()
	} else if r5.Status == "dipratinjau" && strings.Contains(r5.Pesan, "4 catatan") && strings.Contains(r5.Pesan, "21 Des 2026") && strings.Contains(r5.Pesan, "Pojok") {
		h5, c5 = "LULUS", "4 catatan campuran dari 1 pesan membentuk 1 pratinjau gabungan terkelompok."
	} else {
		c5 = "status=" + r5.Status + " pesan=" + truncateStr(r5.Pesan, 220)
	}
	results = append(results, live5Res{5, "1 pesan: 4 catatan campuran", u5, toJSON(g5), "", errStr(e5), r5.Status, r5.Pesan, h5, c5})

	// 6. Pelunasan "lunas semua" di luar sesi (panggilan 6)
	clearAll()
	u6 := "Bakery Berkah Solo lunas semua tanggal kemarin"
	r6, g6, e6 := callLive(u6, nil, "")
	h6, c6 := "GAGAL", ""
	if e6 != nil {
		h6, c6 = "BELUM TERUJI", e6.Error()
	} else if (r6.Status == "dipratinjau" && strings.Contains(r6.Pesan, "Bakery Berkah Solo") && strings.Contains(r6.Pesan, "21 Des 2026")) ||
		(r6.Status == "draf" && strings.Contains(r6.Pesan, "Tidak ada nota belum lunas")) {
		h6, c6 = "LULUS", "Pelunasan semua nota Bakery Berkah Solo diproses dengan tanggal_lunas 21 Des 2026 tanpa mengubah tanggal kirim lama."
	} else {
		c6 = "status=" + r6.Status + " pesan=" + truncateStr(r6.Pesan, 220)
	}
	results = append(results, live5Res{6, "Pelunasan 'lunas semua' kemarin", u6, toJSON(g6), "", errStr(e6), r6.Status, r6.Pesan, h6, c6})

	// 7. Bahasa Jawa 1 pesan massal (panggilan 7)
	clearAll()
	u7 := "catet wingi: rumah tangga tuku es batu sepuluh ewu, tuku bensin selawe ewu, karo gawe nota Catering Makmur Jaya chiffon rong puluh"
	r7, g7, e7 := callLive(u7, nil, "")
	h7, c7 := "GAGAL", ""
	if e7 != nil {
		h7, c7 = "BELUM TERUJI", e7.Error()
	} else if r7.Status == "dipratinjau" && strings.Contains(r7.Pesan, "3 catatan") && strings.Contains(r7.Pesan, "Rp 10.000") && strings.Contains(r7.Pesan, "Rp 25.000") && strings.Contains(r7.Pesan, "Chiffon 20") {
		h7, c7 = "LULUS", "Bahasa Jawa (wingi=21 Des 2026, sepuluh ewu=10000, selawe ewu=25000, rong puluh=20) tepat untuk seluruh 3 catatan."
	} else {
		c7 = "status=" + r7.Status + " pesan=" + truncateStr(r7.Pesan, 220)
	}
	results = append(results, live5Res{7, "Bahasa Jawa 1 pesan 3 catatan", u7, toJSON(g7), "", errStr(e7), r7.Status, r7.Pesan, h7, c7})

	// 8. Satu catatan tunggal di luar sesi tetap memakai alur lama (panggilan 8)
	clearAll()
	u8 := "catat kas keluar rumah tangga 12 ribu kemarin beli tisu"
	r8, g8, e8 := callLive(u8, nil, "")
	h8, c8 := "GAGAL", ""
	if e8 != nil {
		h8, c8 = "BELUM TERUJI", e8.Error()
	} else if r8.Status == "dipratinjau" && r8.Aksi == "tulis_catat_kas" && strings.Contains(r8.Pesan, "Pratinjau Catat Kas KELUAR") {
		h8, c8 = "LULUS", "Satu catatan di luar sesi tetap memakai alur tunggal lama (aksi=tulis_catat_kas)."
	} else {
		c8 = "aksi=" + r8.Aksi + " status=" + r8.Status + " pesan=" + truncateStr(r8.Pesan, 180)
	}
	results = append(results, live5Res{8, "Satu catatan di luar sesi = alur lama", u8, toJSON(g8), "", errStr(e8), r8.Status, r8.Pesan, h8, c8})

	// 9. Suara panjang (OGG Opus / WAV) berisi banyak catatan sekaligus (panggilan 9)
	// Audio LULUS HANYA kalau transkrip DAN semua catatannya benar!
	clearAll()
	audioPath := os.Getenv("LIVE_AUDIO_PANJANG_PATH")
	audioMime := os.Getenv("LIVE_AUDIO_PANJANG_MIME")
	if audioPath == "" {
		audioPath = "/tmp/suara-panjang-massal.ogg"
		audioMime = "audio/ogg"
	}
	if audioBytes, errRead := os.ReadFile(audioPath); errRead == nil && len(audioBytes) > 0 {
		r9, g9, e9 := callLive("", audioBytes, audioMime)
		h9, c9 := "GAGAL", ""
		transL := strings.ToLower(r9.Transkrip)
		// Audio diharapkan berisi: kemarin, gas 25 ribu, parkir 5 ribu, dan nota Pojok roti tawar gandum 10
		transOK := r9.Transkrip != "" &&
			(strings.Contains(transL, "kemarin") || strings.Contains(transL, "wingi")) &&
			strings.Contains(transL, "gas") &&
			strings.Contains(transL, "parkir") &&
			strings.Contains(transL, "pojok")
		itemsOK := r9.Status == "dipratinjau" &&
			strings.Contains(r9.Pesan, "3 catatan") &&
			strings.Contains(r9.Pesan, "Rp 25.000") &&
			strings.Contains(r9.Pesan, "Rp 5.000") &&
			strings.Contains(r9.Pesan, "Pojok") &&
			strings.Contains(r9.Pesan, "Roti Tawar Gandum 10")
		if e9 != nil {
			h9, c9 = "BELUM TERUJI", e9.Error()
		} else if transOK && itemsOK {
			h9, c9 = "LULUS", "Transkrip DAN seluruh 3 catatan (gas 25rb, parkir 5rb, nota Pojok Roti Tawar Gandum 10 tgl kemarin) benar!"
		} else {
			c9 = fmt.Sprintf("transOK=%v itemsOK=%v transkrip=%q status=%s pesan=%s", transOK, itemsOK, r9.Transkrip, r9.Status, truncateStr(r9.Pesan, 220))
		}
		results = append(results, live5Res{9, "Suara panjang multi-catatan (OGG Opus)", "[audio: " + audioPath + "]", toJSON(g9), r9.Transkrip, errStr(e9), r9.Status, r9.Pesan, h9, c9})
	} else {
		results = append(results, live5Res{9, "Suara panjang multi-catatan (OGG Opus)", "[audio tidak ditemukan: " + audioPath + "]", "", "", "file audio tidak ada", "", "", "BELUM TERUJI", "File audio tidak disiapkan"})
	}

	clearAll()

	if rec.callCount > 10 {
		t.Fatalf("melebihi batas 10 panggilan Gemini asli: %d", rec.callCount)
	}

	out := map[string]interface{}{
		"model":          cfg.GeminiModel,
		"fixed_now_wib":  "2026-12-22",
		"total_calls":    rec.callCount,
		"results":        results,
		"generated_time": time.Now().Format(time.RFC3339),
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	_ = os.WriteFile("/tmp/live-gemini-perbaikan-5.json", b, 0644)
	t.Logf("Total panggilan Gemini asli: %d\n%s", rec.callCount, string(b))

	for _, r := range results {
		if r.Hasil != "LULUS" {
			t.Errorf("[%d] %s: %s — %s", r.No, r.Nama, r.Hasil, r.Catatan)
		}
	}
}

// Uji khusus untuk 2 temuan dari live Gemini run:
// 1. semua_nota=true dengan field "tanggal" (bukan "tanggal_lunas") otomatis memakai "tanggal_lunas" tanpa mengubah tanggal_kirim lama.
// 2. GeminiClient mencoba ulang 1x jika respons pertama menghasilkan JSON cacat.
func TestMassal_FixLiveFindings(t *testing.T) {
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

	uc := UserContext{AdminID: 9108, Role: "Superadmin", Token: "tok", Kanal: "web"}
	ctx := context.Background()

	// 1. semua_nota=true dengan tanggal="2026-12-21" (tanpa tanggal_lunas) -> pratinjau langsung siap untuk kedua nota Toko A!
	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
		return &GeminiIntentResult{
			Aksi: "tulis_ubah_nota",
			Params: map[string]interface{}{
				"toko":       "Toko A",
				"is_lunas":   true,
				"semua_nota": true,
				"tanggal":    "2026-12-21",
			},
		}, nil
	}))
	rPrev := HandleAsistenInput(ctx, uc, "Toko A lunas semua tanggal kemarin", nil, "")
	if rPrev.Status != "dipratinjau" || !strings.Contains(rPrev.Pesan, "2 catatan") || !strings.Contains(rPrev.Pesan, "Lunas (21 Des 2026)") {
		t.Fatalf("semua_nota dengan field tanggal harus langsung jadi pratinjau 2 nota lunas 21 Des 2026, dapat:\n%+v", rPrev)
	}

	// 2. GeminiClient retry 1x ketika respons pertama JSON cacat
	attempts := 0
	gSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		w.Header().Set("Content-Type", "application/json")
		if attempts == 1 {
			_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"{\"aksi\":\"massal\",\"daftar_aksi\":[{\"aksi\":\"tulis_catat_kas\" \"bad\"}]}"}]}}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"{\"aksi\":\"baca_kas\",\"params\":{}}"}]}}]}`))
	}))
	defer gSrv.Close()
	gc := NewGeminiClient("key", "test-model")
	gc.BaseURL = gSrv.URL
	parsed, err := gc.ParseIntent(ctx, "sys", "tes", nil, "")
	if err != nil || parsed == nil || parsed.Aksi != "baca_kas" || attempts != 2 {
		t.Fatalf("retry JSON cacat gagal: attempts=%d parsed=%+v err=%v", attempts, parsed, err)
	}
}

// Panggilan ke-10 (terakhir dari batas maks 10): memverifikasi kasus #2 (bahan: kas BAHAN vs pembelian stok) secara live.
func TestLiveGeminiPerbaikan5_Call10Bahan(t *testing.T) {
	if os.Getenv("RUN_LIVE_GEMINI_5_CALL10") != "1" {
		t.Skip("set RUN_LIVE_GEMINI_5_CALL10=1 untuk menjalankan panggilan ke-10 (kasus bahan)")
	}
	if database.DB == nil {
		database.ConnectDB()
	}
	cfg := LoadConfigFromEnv()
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
	CancelActiveSesi(database.DB, uc.AdminID, uc.Kanal)
	CancelActiveBatchDrafts(database.DB, uc.AdminID, uc.Kanal)
	CancelActiveDrafts(database.DB, uc.AdminID, uc.Kanal)
	CancelActivePreviews(database.DB, uc.AdminID, uc.Kanal)

	_ = HandleAsistenInput(ctx, uc, "mulai input kemarin", nil, "")
	u := "bahan: plastik kemasan 18 ribu, tepung terigu cakra 1 sak 250 ribu total lunas"
	resp := HandleAsistenInput(ctx, uc, u, nil, "")
	bJSON, _ := json.Marshal(rec.lastIntent)
	rFin := HandleAsistenInput(ctx, uc, "selesai", nil, "")
	CancelActiveSesi(database.DB, uc.AdminID, uc.Kanal)
	CancelActiveBatchDrafts(database.DB, uc.AdminID, uc.Kanal)
	CancelActivePreviews(database.DB, uc.AdminID, uc.Kanal)

	out := map[string]interface{}{
		"call_no":       10,
		"calls_used":    rec.callCount,
		"ucapan":        u,
		"gemini_json":   string(bJSON),
		"sesi_status":   resp.Status,
		"sesi_pesan":    resp.Pesan,
		"finish_status": rFin.Status,
		"finish_pesan":  rFin.Pesan,
	}
	ob, _ := json.MarshalIndent(out, "", "  ")
	_ = os.WriteFile("/tmp/live-gemini-perbaikan-5-call10.json", ob, 0644)
	t.Logf("Call 10 result:\n%s", string(ob))

	if rec.callCount > 1 {
		t.Fatalf("hanya boleh 1 panggilan Gemini, terpakai %d", rec.callCount)
	}
	if rFin.Status != "dipratinjau" || !strings.Contains(rFin.Pesan, "[Kas BAHAN, stok tidak berubah]") || !strings.Contains(rFin.Pesan, "[Stok Bertambah]") {
		t.Fatalf("Call 10 gagal membedakan Kas BAHAN vs Pembelian Bahan:\n%s", rFin.Pesan)
	}
}
