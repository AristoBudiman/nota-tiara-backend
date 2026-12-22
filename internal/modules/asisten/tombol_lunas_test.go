package asisten

import (
	"backend/internal/database"
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// Perbaikan 9b: tombol "Hari ini"/"Kemarin" tanggal lunas harus tersimpan persis seperti tanggal di tombolnya.

var (
	tanggalTombol9 = []string{"2026-12-01", "2026-12-05", "2026-12-12", "2026-12-13", "2026-12-21", "2026-12-31", "2027-01-01"}
	aksiLunas9     = []string{"tulis_ubah_nota", "tulis_ubah_status_pembelian", "tulis_ubah_pesanan"}
)

func TestPerbaikan9_TombolTanggalLunas(t *testing.T) {
	now := fixedWIB(2026, 12, 22)
	isu := &BatchItemIssue{Field: "tanggal_lunas"}
	for _, tgl := range tanggalTombol9 {
		nilai := "tanggal_lunas " + tgl
		for _, aksi := range aksiLunas9 {
			it := BatchActionItem{Aksi: aksi, Params: p8{"is_lunas": true}}
			if !applyQuickFixToBatchItem(&it, isu, nilai, ReferenceData{}, now) || it.Params["tanggal_lunas"] != tgl {
				t.Errorf("massal %s tombol %s: %v", aksi, tgl, it.Params)
			}
			p, ok := TryQuickMergeDraft(&DraftPayload{Aksi: aksi, Params: p8{"is_lunas": true}, MissingFields: []string{"tanggal_lunas"}}, nilai, ReferenceData{})
			if !ok || p["tanggal_lunas"] != tgl {
				t.Errorf("tunggal %s tombol %s: %v", aksi, tgl, p)
			}
		}
		// Tombol lama yang ditekan di tempat lain tidak boleh menjadi tanggal lain
		it := BatchActionItem{Aksi: "tulis_catat_kas", Params: p8{}}
		if applyQuickFixToBatchItem(&it, nil, nilai, ReferenceData{}, now) || len(it.Params) != 0 {
			t.Errorf("kas ikut berubah karena tombol %s: %v", tgl, it.Params)
		}
		if d, ok, _ := extractLeadingDateAndRemainder(nilai, now); ok {
			t.Errorf("tombol %s terbaca sebagai tanggal sesi %s", tgl, d)
		}
	}
}

func TestPerbaikan9_TanggalDiketikTetap(t *testing.T) {
	now := fixedWIB(2026, 12, 22)
	// Nilai diambil dari hasil kode sebelum perbaikan tombol (3644ff8).
	for ketik, mau := range map[string]string{
		"kemarin": "2026-12-21", "wingi": "2026-12-21", "hari ini": "2026-12-22", "besok": "2026-12-23",
		"5/12": "2026-12-05", "05/12/2026": "2026-12-05", "5-12-26": "2026-12-05", "31/12": "2026-12-31",
		"5 desember": "2026-12-05", "5 Desember 2026": "2026-12-05", "1 januari": "2027-01-01",
		"21": "2026-12-21", "tanggal 21": "2026-12-21", "tgl 5": "2026-12-05",
		"2026-12-05": "2026-12-05", "tanggal 2026-12-05": "2026-12-05",
	} {
		for _, aksi := range aksiLunas9 {
			it := BatchActionItem{Aksi: aksi, Params: p8{"is_lunas": true}}
			if !applyQuickFixToBatchItem(&it, &BatchItemIssue{Field: "tanggal_lunas"}, ketik, ReferenceData{}, now) || it.Params["tanggal_lunas"] != mau {
				t.Errorf("%s ketik %q: mau %s, dapat %v", aksi, ketik, mau, it.Params["tanggal_lunas"])
			}
		}
		if d, ok, _ := extractLeadingDateAndRemainder(ketik, now); !ok || d != mau {
			t.Errorf("sesi ketik %q: mau %s, dapat %s", ketik, mau, d)
		}
	}
}

func TestPerbaikan9_TombolTanggalLunasSQL(t *testing.T) {
	if os.Getenv("RUN_PERBAIKAN9_SQL") != "1" {
		t.Skip("set RUN_PERBAIKAN9_SQL=1 untuk uji tombol di database salinan")
	}
	uc := siapkanUji9(t)
	defer SetNowWIBForTest(nil)
	ctx := context.Background()
	kirim := func(teks string) AsistenResponse {
		rateLimiter.Reset()
		return HandleAsistenInput(ctx, uc, teks, nil, "")
	}
	gemini := func(d ...GeminiSubAction) {
		SetIntentParserForTest(funcIntentParser(func(context.Context, string, string, []byte, string) (*GeminiIntentResult, error) {
			if len(d) == 1 {
				return &GeminiIntentResult{Aksi: d[0].Aksi, Params: cloneParams(d[0].Params)}, nil
			}
			return &GeminiIntentResult{Aksi: "massal", DaftarAksi: d}, nil
		}))
	}
	tabel := map[string]string{"nota": "nota", "pembelian": "nota_pembelians", "pesanan": "nota_pesanans"}
	aksi := map[string]string{"nota": aksiLunas9[0], "pembelian": aksiLunas9[1], "pesanan": aksiLunas9[2]}
	buat := func(jenis string, id int, lunas bool) {
		switch jenis {
		case "nota":
			sql9(t, fmt.Sprintf(`INSERT INTO nota (id,no_nota,toko_id,nama_toko_snapshot,tanggal_kirim,jumlah_kirim,total_bayar,status,is_lunas) VALUES (%d,'T9/%d',2,'Catering Makmur Jaya','2026-11-20',170000,170000,'SELESAI',%v)`, id, id, lunas))
			sql9(t, fmt.Sprintf(`INSERT INTO nota_details (nota_id,barang_id,nama_barang_snapshot,harga_jual,banyak_kirim,harga_kirim) VALUES (%d,1,'Roti Tawar Gandum',17000,10,170000)`, id))
		case "pembelian":
			sql9(t, fmt.Sprintf(`INSERT INTO nota_pembelians (id,tanggal,total_biaya,keterangan,is_lunas) VALUES (%d,'2026-11-20',25000,'T9 %d',%v)`, id, id, lunas))
			sql9(t, fmt.Sprintf(`INSERT INTO nota_pembelian_details (nota_pembelian_id,bahan_id,qty,harga_beli_satuan,subtotal) VALUES (%d,1,25000,1,25000)`, id))
		case "pesanan":
			sql9(t, fmt.Sprintf(`INSERT INTO nota_pesanans (id,no_nota,nama_pemesan,tanggal_kirim,jenis_pengambilan,nama_toko_snapshot,total_bayar,uang_muka,sisa_tagihan,status,is_lunas,assigned_to,created_by) VALUES (%d,'T9/%d','Tombol %d','2026-11-20','PABRIK','PABRIK',170000,0,170000,'BELUM DIAMBIL',%v,0,1)`, id, id, id, lunas))
			sql9(t, fmt.Sprintf(`INSERT INTO nota_pesanan_details (nota_pesanan_id,barang_id,nama_barang_bebas,harga_jual,banyak,subtotal) VALUES (%d,1,'Roti Tawar Gandum',17000,10,170000)`, id))
		}
	}
	sub := func(jenis string, id int, isi p8) GeminiSubAction {
		isi[jenis+"_id"] = id
		return GeminiSubAction{Aksi: aksi[jenis], Params: isi}
	}
	lunasSQL := func(jenis string, id int) string {
		return baca9(t, fmt.Sprintf(`SELECT is_lunas||'|'||coalesce(to_char(tanggal_lunas AT TIME ZONE 'Asia/Jakarta','YYYY-MM-DD'),'-') FROM %s WHERE id=%d`, tabel[jenis], id))
	}
	simpan := func(t *testing.T, r AsistenResponse, tgl string, kali int) {
		t.Helper()
		if r.Status != "dipratinjau" || strings.Count(r.Pesan, FormatTanggalIndo(tgl)) < kali {
			t.Fatalf("pratinjau tidak memuat %s sebanyak %d kali: %+v", FormatTanggalIndo(tgl), kali, r)
		}
		if h := HandleKonfirmasi(ctx, uc, r.PendingID, "simpan"); h.Status != "disimpan" {
			t.Fatalf("gagal simpan: %+v", h)
		}
	}
	semua := []string{"nota", "pembelian", "pesanan"}
	for i, tgl := range tanggalTombol9 {
		d, _ := time.Parse("2006-01-02", tgl)
		for geser, awal := range []string{"Hari ini", "Kemarin"} {
			hari := d.AddDate(0, 0, geser) // tombol "Kemarin" dibuat sehari sesudahnya
			SetNowWIBForTest(func() time.Time { return fixedWIB(hari.Year(), int(hari.Month()), hari.Day()) })
			label := fmt.Sprintf("%s (%s)", awal, tgl)
			id := 50000 + i*100 + geser*50
			bersih := func() {
				CancelActiveSesi(database.DB, uc.AdminID, uc.Kanal)
				CancelActiveDrafts(database.DB, uc.AdminID, uc.Kanal)
				CancelActivePreviews(database.DB, uc.AdminID, uc.Kanal)
				CancelActiveBatchDrafts(database.DB, uc.AdminID, uc.Kanal)
			}
			t.Run("tunggal "+label, func(t *testing.T) {
				for k, j := range semua {
					bersih()
					buat(j, id+k, false)
					gemini(sub(j, id+k, p8{"is_lunas": true}))
					r := kirim(j + " itu lunas")
					cek8(t, r, "draf", []string{"Kapan tanggal pelunasannya?"}, nil)
					simpan(t, kirim(tombol8(t, r, label)), tgl, 1)
					if s := lunasSQL(j, id+k); s != "true|"+tgl {
						t.Errorf("SQL %s: %s", j, s)
					}
				}
			})
			t.Run("massal "+label, func(t *testing.T) {
				bersih()
				var d []GeminiSubAction
				for k, j := range semua {
					buat(j, id+10+k, false)
					d = append(d, sub(j, id+10+k, p8{"is_lunas": true}))
				}
				gemini(d...)
				r := kirim("nota, pembelian, dan pesanan itu lunas")
				for n := 1; n <= 3; n++ {
					lbl := fmt.Sprintf("#%d %s", n, label)
					if n == 3 {
						lbl = label // tinggal satu kekurangan: tombol tanpa nomor
					}
					cek8(t, r, "draf", nil, nil)
					r = kirim(tombol8(t, r, lbl))
				}
				simpan(t, r, tgl, 3)
				for k, j := range semua {
					if s := lunasSQL(j, id+10+k); s != "true|"+tgl {
						t.Errorf("SQL %s: %s", j, s)
					}
				}
			})
			// Di sesi harian tombol tanggal lunas hanya muncul untuk catatan yang sudah lunas tetapi tanggalnya kosong;
			// catatan lain langsung memakai tanggal sesi, termasuk pembelian.
			t.Run("sesi "+label, func(t *testing.T) {
				bersih()
				buat("nota", id+20, true)
				buat("pesanan", id+21, true)
				buat("pembelian", id+22, false)
				cek8(t, kirim("mulai input tanggal 2026-11-25"), "sesi", nil, nil)
				gemini(sub("nota", id+20, p8{"total_diskon": 1000}), sub("pesanan", id+21, p8{"ongkir": 5000}), sub("pembelian", id+22, p8{"is_lunas": true}))
				cek8(t, kirim("diskon nota, ongkir pesanan, pembelian lunas"), "sesi", []string{"3 catatan"}, nil)
				r := kirim("selesai")
				cek8(t, r, "draf", []string{"Ada 2 dari 3"}, nil)
				for _, b := range r.Tombol {
					if strings.HasSuffix(b.Label, label) {
						r = kirim(b.Nilai)
					}
				}
				simpan(t, r, tgl, 1)
				for j, mau := range map[string]string{"nota": tgl, "pesanan": tgl, "pembelian": "2026-11-25"} {
					n := map[string]int{"nota": 20, "pesanan": 21, "pembelian": 22}[j]
					if s := lunasSQL(j, id+n); s != "true|"+mau {
						t.Errorf("SQL %s: mau %s, dapat %s", j, mau, s)
					}
				}
			})
			t.Run("sesi menunggu tanggal "+label, func(t *testing.T) {
				bersih()
				cek8(t, kirim("mulai input"), "sesi", []string{"Tanggal berapa"}, nil)
				cek8(t, kirim("tanggal_lunas "+tgl), "sesi", []string{"Tanggal sesi belum terbaca"}, []string{"dibuka"})
			})
		}
	}
}
