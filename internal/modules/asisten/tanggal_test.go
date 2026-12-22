package asisten

import (
	"backend/internal/database"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

func fixedWIB(year, month, day int) time.Time {
	loc := time.FixedZone("WIB", 7*3600)
	return time.Date(year, time.Month(month), day, 10, 0, 0, 0, loc)
}

func useMockInternalServer(t *testing.T, srv *httptest.Server) func() {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse mock url: %v", err)
	}
	origCfg := currentConfig
	currentConfig = Config{
		AktifEnv:     "true",
		GeminiAPIKey: "dummy",
		GeminiModel:  "dummy",
		Port:         u.Port(),
	}
	return func() {
		currentConfig = origCfg
	}
}

// =============================================================================
// 1. UNIT TEST TABEL: WAKTU TETAP 22 DES 2026 DAN 5 JAN 2027
//    Meliputi: bulan saja, tanggal+bulan, rentang, tahun disebut, "tahun lalu",
//    "bulan lalu", "kemarin", 29 Februari — baca & tulis untuk
//    nota, kas, pesanan, pembelian, produksi, dan aset.
// =============================================================================
func TestTanggalNormalisasiTabel(t *testing.T) {
	nowDes2026 := fixedWIB(2026, 12, 22)
	nowJan2027 := fixedWIB(2027, 1, 5)

	type tc struct {
		name           string
		aksi           string
		userText       string
		rawParamsDes26 map[string]interface{}
		rawParamsJan27 map[string]interface{} // bila nil, pakai rawParamsDes26
		wantDes26      map[string]string
		wantJan27      map[string]string
		wantMonthOnly  bool
		wantLabelDes26 string
		wantLabelJan27 string
		wantField      string
	}

	cases := []tc{
		// --- BULAN SAJA (BACA) ---
		{
			name:           "aset_live_baca_bulan_saja_november",
			aksi:           "baca_aset_live",
			userText:       "berapa ekuitas bulan november",
			rawParamsDes26: map[string]interface{}{"date": "2025-11-30"},
			wantDes26:      map[string]string{"start_date": "2026-11-01", "date": "2026-11-30"},
			wantJan27:      map[string]string{"start_date": "2026-11-01", "date": "2026-11-30"},
		},
		{
			name:           "nota_rangkuman_baca_bulan_desember_berjalan_vs_lampau",
			aksi:           "baca_rangkuman",
			userText:       "rangkuman penjualan bulan desember",
			rawParamsDes26: map[string]interface{}{"start": "2025-12-01", "end": "2025-12-31"},
			wantDes26:      map[string]string{"start": "2026-12-01", "end": "2026-12-22"}, // bulan berjalan -> sampai hari ini
			wantJan27:      map[string]string{"start": "2026-12-01", "end": "2026-12-31"}, // bulan sudah lewat -> penuh
		},
		{
			name:           "kas_baca_bulan_januari",
			aksi:           "baca_kas",
			userText:       "mutasi kas bulan januari",
			rawParamsDes26: map[string]interface{}{"start_date": "2025-01-01", "end_date": "2025-01-31"},
			wantDes26:      map[string]string{"start_date": "2026-01-01", "end_date": "2026-01-31"},
			wantJan27:      map[string]string{"start_date": "2027-01-01", "end_date": "2027-01-05"}, // bulan berjalan di 5 Jan 2027
		},
		{
			name:           "pesanan_baca_rangkuman_bulan_desember",
			aksi:           "baca_pesanan_rangkuman",
			userText:       "rangkuman pesanan bulan desember",
			rawParamsDes26: map[string]interface{}{"start": "2025-12-01", "end": "2025-12-31"},
			wantDes26:      map[string]string{"start": "2026-12-01", "end": "2026-12-22"},
			wantJan27:      map[string]string{"start": "2026-12-01", "end": "2026-12-31"},
		},
		{
			name:           "pembelian_baca_bulan_november",
			aksi:           "baca_pembelian",
			userText:       "pembelian bahan bulan november",
			rawParamsDes26: map[string]interface{}{"start": "2025-11-01", "end": "2025-11-30"},
			wantDes26:      map[string]string{"start": "2026-11-01", "end": "2026-11-30"},
			wantJan27:      map[string]string{"start": "2026-11-01", "end": "2026-11-30"},
		},
		{
			name:           "produksi_masak_baca_bulan_november",
			aksi:           "baca_produksi_masak",
			userText:       "produksi masak bulan november",
			rawParamsDes26: map[string]interface{}{"tanggal": "2025-11-01"},
			wantDes26:      map[string]string{"tanggal": "2026-11-30"},
			wantJan27:      map[string]string{"tanggal": "2026-11-30"},
		},

		// --- BULAN SAJA (TULIS: kosongkan tanggal, simpan bulan, tanya tanggal berapa) ---
		{
			name:           "nota_tulis_bulan_saja_november",
			aksi:           "tulis_buat_nota",
			userText:       "buat nota Toko A bulan november roti tawar 10",
			rawParamsDes26: map[string]interface{}{"toko": "Toko A", "tanggal_kirim": "2026-11-01"},
			wantMonthOnly:  true,
			wantLabelDes26: "November 2026",
			wantLabelJan27: "November 2026",
			wantField:      "tanggal_kirim",
		},
		{
			name:           "nota_tulis_bulan_saja_januari_terdekat",
			aksi:           "tulis_buat_nota",
			userText:       "buat nota Toko A bulan januari roti tawar 10",
			rawParamsDes26: map[string]interface{}{"toko": "Toko A", "tanggal_kirim": "2026-01-01"},
			wantMonthOnly:  true,
			wantLabelDes26: "Januari 2027", // terdekat dari 22 Des 2026
			wantLabelJan27: "Januari 2027",
			wantField:      "tanggal_kirim",
		},
		{
			name:           "kas_tulis_bulan_saja_desember",
			aksi:           "tulis_catat_kas",
			userText:       "catat kas keluar rumah tangga 50 ribu bulan desember beli galon",
			rawParamsDes26: map[string]interface{}{"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 50000, "tanggal": "2026-12-01", "keterangan": "beli galon"},
			wantMonthOnly:  true,
			wantLabelDes26: "Desember 2026",
			wantLabelJan27: "Desember 2026", // terdekat dari 5 Jan 2027
			wantField:      "tanggal",
		},
		{
			name:           "pesanan_tulis_bulan_saja_januari",
			aksi:           "tulis_buat_pesanan",
			userText:       "buat pesanan Budi bulan januari ambil pabrik roti tawar 5",
			rawParamsDes26: map[string]interface{}{"nama_pemesan": "Budi", "tanggal_kirim": "2026-01-01"},
			wantMonthOnly:  true,
			wantLabelDes26: "Januari 2027",
			wantLabelJan27: "Januari 2027",
			wantField:      "tanggal_kirim",
		},
		{
			name:           "pembelian_tulis_bulan_saja_november",
			aksi:           "tulis_catat_pembelian",
			userText:       "beli tepung 2 sak 275 ribu total bulan november lunas",
			rawParamsDes26: map[string]interface{}{"tanggal": "2026-11-30", "is_lunas": true},
			wantMonthOnly:  true,
			wantLabelDes26: "November 2026",
			wantLabelJan27: "November 2026",
			wantField:      "tanggal",
		},
		{
			name:           "produksi_masak_tulis_bulan_saja_desember",
			aksi:           "tulis_produksi_masak",
			userText:       "catat produksi masak roti manis 2 batch bulan desember",
			rawParamsDes26: map[string]interface{}{"tanggal": "2026-12-01", "resep": "Roti Manis", "jumlah_batch": 2},
			wantMonthOnly:  true,
			wantLabelDes26: "Desember 2026",
			wantLabelJan27: "Desember 2026",
			wantField:      "tanggal",
		},
		{
			name:           "aset_snapshot_tulis_bulan_saja_november",
			aksi:           "tulis_snapshot_aset",
			userText:       "simpan snapshot aset bulan november",
			rawParamsDes26: map[string]interface{}{"bulan": "2025-11-30"},
			wantMonthOnly:  true,
			wantLabelDes26: "November 2026",
			wantLabelJan27: "November 2026",
			wantField:      "bulan",
		},

		// --- TANGGAL + BULAN (BACA & TULIS) ---
		{
			name:           "nota_baca_catatan_besar_2_januari",
			aksi:           "baca_catatan_besar",
			userText:       "catatan besar 2 januari",
			rawParamsDes26: map[string]interface{}{"tanggal": "2025-01-02"},
			wantDes26:      map[string]string{"tanggal": "2026-01-02"},
			wantJan27:      map[string]string{"tanggal": "2027-01-02"},
		},
		{
			name:           "nota_tulis_2_januari_terdekat",
			aksi:           "tulis_buat_nota",
			userText:       "buat nota Toko A 2 januari roti tawar 10",
			rawParamsDes26: map[string]interface{}{"tanggal_kirim": "2026-01-02"},
			wantDes26:      map[string]string{"tanggal_kirim": "2027-01-02"}, // 11 hari ke depan, lebih dekat dari 354 hari lalu
			wantJan27:      map[string]string{"tanggal_kirim": "2027-01-02"},
		},
		{
			name:           "kas_tulis_28_desember_terdekat",
			aksi:           "tulis_catat_kas",
			userText:       "catat kas keluar 50 ribu 28 desember beli galon",
			rawParamsDes26: map[string]interface{}{"tanggal": "2025-12-28"},
			rawParamsJan27: map[string]interface{}{"tanggal": "2027-12-28"},
			wantDes26:      map[string]string{"tanggal": "2026-12-28"},
			wantJan27:      map[string]string{"tanggal": "2026-12-28"}, // 8 hari lalu, jauh lebih dekat dari 357 hari lagi
		},
		{
			name:           "pesanan_tulis_10_november",
			aksi:           "tulis_buat_pesanan",
			userText:       "buat pesanan Budi tanggal 10 november ambil pabrik",
			rawParamsDes26: map[string]interface{}{"tanggal_kirim": "2025-11-10"},
			wantDes26:      map[string]string{"tanggal_kirim": "2026-11-10"},
			wantJan27:      map[string]string{"tanggal_kirim": "2026-11-10"},
		},
		{
			name:           "pembelian_tulis_15_november",
			aksi:           "tulis_catat_pembelian",
			userText:       "beli tepung 2 sak 275 ribu 15 november lunas",
			rawParamsDes26: map[string]interface{}{"tanggal": "2025-11-15"},
			wantDes26:      map[string]string{"tanggal": "2026-11-15"},
			wantJan27:      map[string]string{"tanggal": "2026-11-15"},
		},
		{
			name:           "produksi_matang_baca_15_november",
			aksi:           "baca_produksi_matang",
			userText:       "produksi matang 15 november",
			rawParamsDes26: map[string]interface{}{"tanggal": "2025-11-15"},
			wantDes26:      map[string]string{"tanggal": "2026-11-15"},
			wantJan27:      map[string]string{"tanggal": "2026-11-15"},
		},
		{
			name:           "aset_snapshot_tulis_30_november",
			aksi:           "tulis_snapshot_aset",
			userText:       "simpan snapshot aset 30 november",
			rawParamsDes26: map[string]interface{}{"bulan": "2025-11-30"},
			wantDes26:      map[string]string{"bulan": "2026-11-30"},
			wantJan27:      map[string]string{"bulan": "2026-11-30"},
		},

		// --- RENTANG (TERMASUK PERGANTIAN TAHUN) ---
		{
			name:           "nota_rangkuman_rentang_lintas_tahun_20_des_3_jan",
			aksi:           "baca_rangkuman",
			userText:       "rangkuman 20 desember sampai 3 januari",
			rawParamsDes26: map[string]interface{}{"start": "2025-12-20", "end": "2026-01-03"},
			wantDes26:      map[string]string{"start": "2026-12-20", "end": "2027-01-03"},
			wantJan27:      map[string]string{"start": "2026-12-20", "end": "2027-01-03"},
		},
		{
			name:           "nota_baca_rentang_lintas_tahun_25_des_3_jan",
			aksi:           "baca_notas",
			userText:       "daftar nota 25 desember sampai 3 januari",
			rawParamsDes26: map[string]interface{}{"start_date": "2026-12-25", "end_date": "2027-01-03"},
			wantDes26:      map[string]string{"start_date": "2025-12-25", "end_date": "2026-01-03"}, // 25 Des 2026 belum lewat!
			wantJan27:      map[string]string{"start_date": "2026-12-25", "end_date": "2027-01-03"}, // di 5 Jan 2027 sudah lewat!
		},
		{
			name:           "kas_baca_rentang_november_sampai_desember",
			aksi:           "baca_kas",
			userText:       "mutasi kas november sampai desember",
			rawParamsDes26: map[string]interface{}{"start_date": "2025-11-01", "end_date": "2025-12-31"},
			wantDes26:      map[string]string{"start_date": "2026-11-01", "end_date": "2026-12-22"}, // berakhir di bulan berjalan -> clamp today
			wantJan27:      map[string]string{"start_date": "2026-11-01", "end_date": "2026-12-31"},
		},
		{
			name:           "pembelian_baca_rentang_10_20_november",
			aksi:           "baca_pembelian",
			userText:       "pembelian 10 november sampai 20 november",
			rawParamsDes26: map[string]interface{}{"start": "2025-11-10", "end": "2025-11-20"},
			wantDes26:      map[string]string{"start": "2026-11-10", "end": "2026-11-20"},
			wantJan27:      map[string]string{"start": "2026-11-10", "end": "2026-11-20"},
		},

		// --- TAHUN DISEBUT EKSPLISIT ---
		{
			name:           "aset_baca_tahun_eksplisit_2025",
			aksi:           "baca_aset_live",
			userText:       "berapa ekuitas bulan november 2025",
			rawParamsDes26: map[string]interface{}{"date": "2025-11-30"},
			wantDes26:      map[string]string{"start_date": "2025-11-01", "date": "2025-11-30"},
			wantJan27:      map[string]string{"start_date": "2025-11-01", "date": "2025-11-30"},
		},
		{
			name:           "nota_tulis_tahun_eksplisit_2025",
			aksi:           "tulis_buat_nota",
			userText:       "buat nota Toko A 15 november 2025 roti tawar 10",
			rawParamsDes26: map[string]interface{}{"tanggal_kirim": "2025-11-15"},
			wantDes26:      map[string]string{"tanggal_kirim": "2025-11-15"},
			wantJan27:      map[string]string{"tanggal_kirim": "2025-11-15"},
		},

		// --- "TAHUN LALU" / "TAUN WINGI" ---
		{
			name:           "aset_baca_november_tahun_lalu",
			aksi:           "baca_aset_live",
			userText:       "berapa ekuitas bulan november tahun lalu",
			rawParamsDes26: map[string]interface{}{"date": "2026-11-30"},
			wantDes26:      map[string]string{"start_date": "2025-11-01", "date": "2025-11-30"},
			wantJan27:      map[string]string{"start_date": "2026-11-01", "date": "2026-11-30"},
		},
		{
			name:           "kas_tulis_10_november_taun_wingi",
			aksi:           "tulis_catat_kas",
			userText:       "catat kas keluar 50 ribu 10 november taun wingi beli galon",
			rawParamsDes26: map[string]interface{}{"tanggal": "2025-11-10"},
			rawParamsJan27: map[string]interface{}{"tanggal": "2026-11-10"},
			wantDes26:      map[string]string{"tanggal": "2025-11-10"},
			wantJan27:      map[string]string{"tanggal": "2026-11-10"},
		},

		// --- "BULAN LALU" ---
		{
			name:           "kas_baca_bulan_lalu",
			aksi:           "baca_kas",
			userText:       "mutasi kas bulan lalu",
			rawParamsDes26: map[string]interface{}{"start_date": "2026-11-01", "end_date": "2026-11-30"},
			rawParamsJan27: map[string]interface{}{"start_date": "2026-12-01", "end_date": "2026-12-31"},
			wantDes26:      map[string]string{"start_date": "2026-11-01", "end_date": "2026-11-30"},
			wantJan27:      map[string]string{"start_date": "2026-12-01", "end_date": "2026-12-31"},
		},
		{
			name:           "pembelian_tulis_bulan_lalu",
			aksi:           "tulis_catat_pembelian",
			userText:       "beli tepung 2 sak 275 ribu bulan lalu lunas",
			rawParamsDes26: map[string]interface{}{"tanggal": "2026-11-01"},
			rawParamsJan27: map[string]interface{}{"tanggal": "2026-12-01"},
			wantMonthOnly:  true,
			wantLabelDes26: "November 2026",
			wantLabelJan27: "Desember 2026",
			wantField:      "tanggal",
		},

		// --- "KEMARIN", "HARI INI", "MINGGU LALU", NAMA HARI (TIDAK BERGESER) ---
		{
			name:           "produksi_baca_kemarin",
			aksi:           "baca_produksi_masak",
			userText:       "produksi masak kemarin",
			rawParamsDes26: map[string]interface{}{"tanggal": "2026-12-21"},
			rawParamsJan27: map[string]interface{}{"tanggal": "2027-01-04"},
			wantDes26:      map[string]string{"tanggal": "2026-12-21"},
			wantJan27:      map[string]string{"tanggal": "2027-01-04"},
		},
		{
			name:           "nota_tulis_kemarin",
			aksi:           "tulis_buat_nota",
			userText:       "buat nota Toko A kemarin roti tawar 10",
			rawParamsDes26: map[string]interface{}{"tanggal_kirim": "2026-12-21"},
			rawParamsJan27: map[string]interface{}{"tanggal_kirim": "2027-01-04"},
			wantDes26:      map[string]string{"tanggal_kirim": "2026-12-21"},
			wantJan27:      map[string]string{"tanggal_kirim": "2027-01-04"},
		},
		{
			name:           "rangkuman_baca_minggu_lalu",
			aksi:           "baca_rangkuman",
			userText:       "rangkuman minggu lalu",
			rawParamsDes26: map[string]interface{}{"start": "2026-12-14", "end": "2026-12-20"},
			rawParamsJan27: map[string]interface{}{"start": "2026-12-28", "end": "2027-01-03"},
			wantDes26:      map[string]string{"start": "2026-12-14", "end": "2026-12-20"},
			wantJan27:      map[string]string{"start": "2026-12-28", "end": "2027-01-03"},
		},
		{
			name:           "kas_tulis_nama_hari_senin_lalu",
			aksi:           "tulis_catat_kas",
			userText:       "catat kas keluar Senin lalu 50 ribu beli gas",
			rawParamsDes26: map[string]interface{}{"tanggal": "2026-12-14"},
			rawParamsJan27: map[string]interface{}{"tanggal": "2026-12-28"},
			wantDes26:      map[string]string{"tanggal": "2026-12-14"},
			wantJan27:      map[string]string{"tanggal": "2026-12-28"},
		},

		// --- 29 FEBRUARI ---
		{
			name:           "nota_baca_29_februari_dari_2026_02_29",
			aksi:           "baca_notas",
			userText:       "nota 29 februari",
			rawParamsDes26: map[string]interface{}{"start_date": "2026-02-29", "end_date": "2026-02-29"},
			wantDes26:      map[string]string{"start_date": "2024-02-29", "end_date": "2024-02-29"},
			wantJan27:      map[string]string{"start_date": "2024-02-29", "end_date": "2024-02-29"},
		},
		{
			name:           "nota_baca_29_februari_dari_rollover_03_01",
			aksi:           "baca_catatan_besar",
			userText:       "catatan besar 29 februari",
			rawParamsDes26: map[string]interface{}{"tanggal": "2026-03-01"},
			wantDes26:      map[string]string{"tanggal": "2024-02-29"},
			wantJan27:      map[string]string{"tanggal": "2024-02-29"},
		},
		{
			name:           "rangkuman_baca_rentang_29_februari_sampai_5_maret",
			aksi:           "baca_rangkuman",
			userText:       "rangkuman 29 februari sampai 5 maret",
			rawParamsDes26: map[string]interface{}{"start": "2026-02-29", "end": "2026-03-05"},
			wantDes26:      map[string]string{"start": "2024-02-29", "end": "2024-03-05"},
			wantJan27:      map[string]string{"start": "2024-02-29", "end": "2024-03-05"},
		},
		{
			name:           "nota_tulis_29_februari_kabisat_terdekat",
			aksi:           "tulis_buat_nota",
			userText:       "buat nota Toko A 29 februari roti tawar 10",
			rawParamsDes26: map[string]interface{}{"tanggal_kirim": "2026-02-29"},
			wantDes26:      map[string]string{"tanggal_kirim": "2028-02-29"}, // 2028-02-29 lebih dekat dari 2024-02-29
			wantJan27:      map[string]string{"tanggal_kirim": "2028-02-29"},
		},
	}

	clocks := []struct {
		label string
		now   time.Time
		isJan bool
	}{
		{"22Des2026", nowDes2026, false},
		{"5Jan2027", nowJan2027, true},
	}

	for _, c := range cases {
		aksiDef, ok := GetAction(c.aksi)
		if !ok {
			t.Fatalf("aksi %q tidak ditemukan di registry", c.aksi)
		}
		for _, clk := range clocks {
			t.Run(c.name+"/"+clk.label, func(t *testing.T) {
				raw := c.rawParamsDes26
				if clk.isJan && c.rawParamsJan27 != nil {
					raw = c.rawParamsJan27
				}
				res := NormalizeActionDates(aksiDef, raw, c.userText, clk.now)
				if c.wantMonthOnly {
					if !res.MonthOnlyWrite {
						t.Fatalf("harus MonthOnlyWrite=true, dapat false (params=%v)", res.Params)
					}
					wantLabel := c.wantLabelDes26
					if clk.isJan {
						wantLabel = c.wantLabelJan27
					}
					if res.MonthOnlyLabel != wantLabel {
						t.Fatalf("MonthOnlyLabel: mau %q, dapat %q", wantLabel, res.MonthOnlyLabel)
					}
					if c.wantField != "" && res.MonthOnlyField != c.wantField {
						t.Fatalf("MonthOnlyField: mau %q, dapat %q", c.wantField, res.MonthOnlyField)
					}
					// Pastikan semua field tanggal benar-benar dikosongkan (tidak menebak tgl 1 / akhir bulan)
					for _, f := range AllDateParamFields {
						if v := getParamString(res.Params, f); v != "" {
							t.Fatalf("field tanggal %q seharusnya kosong untuk bulan-saja tulis, dapat %q", f, v)
						}
					}
					return
				}

				if res.MonthOnlyWrite {
					t.Fatalf("tidak seharusnya MonthOnlyWrite=true")
				}
				want := c.wantDes26
				if clk.isJan {
					want = c.wantJan27
				}
				for k, wv := range want {
					got := getParamString(res.Params, k)
					if got != wv {
						t.Fatalf("field %q: mau %q, dapat %q (all params=%v)", k, wv, got, res.Params)
					}
				}
			})
		}
	}
}

// =============================================================================
// 2. END-TO-END DRAF BULAN SAJA -> JAWABAN "20" MELENGKAPI BULAN ITU
//    Diuji pada waktu tetap 22 Des 2026 DAN 5 Jan 2027 untuk
//    nota, kas, pesanan, pembelian, produksi, dan aset.
// =============================================================================
func TestTanggalBulanSajaDrafJawaban20(t *testing.T) {
	db := getTestDB(t)
	origDB := database.DB
	database.DB = db
	defer func() { database.DB = origDB }()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/tokos":
			_, _ = w.Write([]byte(`[{"ID":1,"NamaToko":"Toko A","Alamat":"Jl A","NoTelp":"081"}]`))
		case r.URL.Path == "/api/barangs":
			_, _ = w.Write([]byte(`[{"ID":1,"NamaBarang":"Roti Tawar","HargaDefault":15000,"MasaSimpan":3}]`))
		case r.URL.Path == "/api/bahan":
			_, _ = w.Write([]byte(`[{"id":1,"nama_bahan":"Tepung Terigu","satuan":"Kg","stok":100,"harga_saat_ini":12000,"konversi":[{"nama_satuan":"Sak","nilai_konversi":25}]}]`))
		case r.URL.Path == "/api/resep":
			_, _ = w.Write([]byte(`[{"ID":1,"nama_resep":"Roti Manis","target_gramasi":1000}]`))
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	defer srv.Close()
	defer useMockInternalServer(t, srv)()
	defer SetNowWIBForTest(nil)
	defer SetIntentParserForTest(nil)
	rateLimiter.Reset()

	uc := UserContext{AdminID: 77, Role: "Superadmin", Token: "tok", Kanal: "web"}
	ctx := context.Background()

	type scenario struct {
		name           string
		aksi           string
		userText       string
		params         map[string]interface{}
		wantMonthDes26 string
		wantDateDes26  string
		wantMonthJan27 string
		wantDateJan27  string
	}

	scenarios := []scenario{
		{
			name:           "nota",
			aksi:           "tulis_buat_nota",
			userText:       "buat nota Toko A bulan november roti tawar 10",
			params:         map[string]interface{}{"toko": "Toko A", "tanggal_kirim": "2026-11-01", "items": []interface{}{map[string]interface{}{"barang": "Roti Tawar", "banyak_kirim": 10}}},
			wantMonthDes26: "November 2026", wantDateDes26: "20 Nov 2026",
			wantMonthJan27: "November 2026", wantDateJan27: "20 Nov 2026",
		},
		{
			name:           "kas",
			aksi:           "tulis_catat_kas",
			userText:       "catat kas keluar rumah tangga 50 ribu bulan desember beli galon",
			params:         map[string]interface{}{"jenis": "KELUAR", "kategori": "RUMAH_TANGGA", "nominal": 50000, "tanggal": "2026-12-01", "keterangan": "beli galon"},
			wantMonthDes26: "Desember 2026", wantDateDes26: "20 Des 2026",
			wantMonthJan27: "Desember 2026", wantDateJan27: "20 Des 2026",
		},
		{
			name:           "pesanan",
			aksi:           "tulis_buat_pesanan",
			userText:       "buat pesanan Budi bulan januari ambil pabrik roti tawar 5",
			params:         map[string]interface{}{"nama_pemesan": "Budi", "tanggal_kirim": "2026-01-01", "jenis_pengambilan": "PABRIK", "items": []interface{}{map[string]interface{}{"barang": "Roti Tawar", "banyak": 5, "harga_jual": 15000}}},
			wantMonthDes26: "Januari 2027", wantDateDes26: "20 Jan 2027",
			wantMonthJan27: "Januari 2027", wantDateJan27: "20 Jan 2027",
		},
		{
			name:           "pembelian",
			aksi:           "tulis_catat_pembelian",
			userText:       "beli tepung 2 sak 275 ribu total bulan november lunas",
			params:         map[string]interface{}{"tanggal": "2026-11-01", "is_lunas": true, "items": []interface{}{map[string]interface{}{"bahan": "Tepung Terigu", "qty": 2, "satuan": "Sak", "harga": 275000, "jenis_harga": "total"}}},
			wantMonthDes26: "November 2026", wantDateDes26: "20 Nov 2026",
			wantMonthJan27: "November 2026", wantDateJan27: "20 Nov 2026",
		},
		{
			name:           "produksi",
			aksi:           "tulis_produksi_masak",
			userText:       "catat produksi masak roti manis 2 batch bulan desember",
			params:         map[string]interface{}{"tanggal": "2026-12-01", "resep": "Roti Manis", "jumlah_batch": 2},
			wantMonthDes26: "Desember 2026", wantDateDes26: "20 Des 2026",
			wantMonthJan27: "Desember 2026", wantDateJan27: "20 Des 2026",
		},
		{
			name:           "aset",
			aksi:           "tulis_snapshot_aset",
			userText:       "simpan snapshot aset bulan november",
			params:         map[string]interface{}{"bulan": "2025-11-30"},
			wantMonthDes26: "November 2026", wantDateDes26: "20 Nov 2026",
			wantMonthJan27: "November 2026", wantDateJan27: "20 Nov 2026",
		},
	}

	clocks := []struct {
		label string
		now   time.Time
		isJan bool
	}{
		{"22Des2026", fixedWIB(2026, 12, 22), false},
		{"5Jan2027", fixedWIB(2027, 1, 5), true},
	}

	for _, sc := range scenarios {
		for _, clk := range clocks {
			t.Run(sc.name+"/"+clk.label, func(t *testing.T) {
				CancelActiveDrafts(db, uc.AdminID, uc.Kanal)
				CancelActivePreviews(db, uc.AdminID, uc.Kanal)
				SetNowWIBForTest(func() time.Time { return clk.now })

				SetIntentParserForTest(funcIntentParser(func(_ context.Context, _ string, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
					return &GeminiIntentResult{Aksi: sc.aksi, Params: cloneParams(sc.params)}, nil
				}))

				// Langkah 1: perintah bulan saja -> harus menjadi draf dan bertanya "Tanggal berapa di bulan ...?"
				r1 := HandleAsistenInput(ctx, uc, sc.userText, nil, "")
				wantMonth := sc.wantMonthDes26
				wantDate := sc.wantDateDes26
				if clk.isJan {
					wantMonth = sc.wantMonthJan27
					wantDate = sc.wantDateJan27
				}
				if r1.Status != "draf" || !strings.Contains(r1.Pesan, "Tanggal berapa di bulan "+wantMonth) {
					t.Fatalf("langkah 1 harus tanya tanggal di bulan %s, dapat status=%s pesan=%q", wantMonth, r1.Status, r1.Pesan)
				}

				// Langkah 2: pengguna menjawab "20" -> langsung melengkapi bulan itu tanpa memanggil Gemini
				geminiCalled := false
				SetIntentParserForTest(funcIntentParser(func(_ context.Context, _ string, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
					geminiCalled = true
					return nil, fmt.Errorf("tidak seharusnya memanggil Gemini untuk jawaban '20'")
				}))
				r2 := HandleAsistenInput(ctx, uc, "20", nil, "")
				if geminiCalled {
					t.Fatalf("jawaban '20' seharusnya langsung melengkapi draf lewat TryQuickMergeDraft")
				}
				if r2.Status != "dipratinjau" {
					t.Fatalf("langkah 2 harus menghasilkan pratinjau, dapat status=%s pesan=%q", r2.Status, r2.Pesan)
				}
				if !strings.Contains(r2.Pesan, wantDate) {
					t.Fatalf("pratinjau langkah 2 harus memuat %q, dapat: %s", wantDate, r2.Pesan)
				}
			})
		}
	}
}

// =============================================================================
// 3. TANGGAL DARI DRAF / PRATINJAU LAMA TIDAK DIUBAH
// =============================================================================
func TestTanggalDrafLamaTidakDiubah(t *testing.T) {
	db := getTestDB(t)
	origDB := database.DB
	database.DB = db
	defer func() { database.DB = origDB }()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/tokos":
			_, _ = w.Write([]byte(`[{"ID":1,"NamaToko":"Toko A","Alamat":"Jl A","NoTelp":"081"}]`))
		case "/api/barangs":
			_, _ = w.Write([]byte(`[{"ID":1,"NamaBarang":"Roti Tawar","HargaDefault":15000},{"ID":2,"NamaBarang":"Roti Keju","HargaDefault":18000}]`))
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	defer srv.Close()
	defer useMockInternalServer(t, srv)()
	SetNowWIBForTest(func() time.Time { return fixedWIB(2026, 12, 22) })
	defer SetNowWIBForTest(nil)
	defer SetIntentParserForTest(nil)
	rateLimiter.Reset()

	uc := UserContext{AdminID: 78, Role: "Superadmin", Token: "tok", Kanal: "web"}
	ctx := context.Background()

	// Pratinjau awal memakai tanggal eksplisit 2025-11-15
	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _ string, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
		return &GeminiIntentResult{
			Aksi: "tulis_buat_nota",
			Params: map[string]interface{}{
				"toko":          "Toko A",
				"tanggal_kirim": "2025-11-15",
				"items":         []interface{}{map[string]interface{}{"barang": "Roti Keju", "banyak_kirim": 20}},
			},
		}, nil
	}))
	r1 := HandleAsistenInput(ctx, uc, "buat nota Toko A 15 november 2025 roti keju 20", nil, "")
	if r1.Status != "dipratinjau" || !strings.Contains(r1.Pesan, "15 Nov 2025") {
		t.Fatalf("pratinjau awal gagal: %+v", r1)
	}
	// Karena 15 Nov 2025 > 60 hari dari 22 Des 2026, peringatan tahun 2025 harus muncul
	if !strings.Contains(r1.Pesan, "PERINGATAN TANGGAL JAUH") || !strings.Contains(r1.Pesan, "2025") {
		t.Fatalf("pratinjau >60 hari harus menampilkan peringatan tahun 2025, dapat: %s", r1.Pesan)
	}

	// Koreksi item saja ("keju 10 saja"), bahkan jika Gemini ikut menyalin tanggal_kirim lama "2025-11-15"
	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _ string, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
		return &GeminiIntentResult{
			Aksi:     "tulis_buat_nota",
			Lanjutan: true,
			Params: map[string]interface{}{
				"tanggal_kirim": "2025-11-15", // disalin dari konteks lama
				"items":         []interface{}{map[string]interface{}{"barang": "Roti Keju", "banyak_kirim": 10}},
			},
		}, nil
	}))
	r2 := HandleAsistenInput(ctx, uc, "keju 10 saja", nil, "")
	if r2.Status != "dipratinjau" {
		t.Fatalf("koreksi gagal: %+v", r2)
	}
	if !strings.Contains(r2.Pesan, "15 Nov 2025") || strings.Contains(r2.Pesan, "15 Nov 2026") {
		t.Fatalf("tanggal dari pratinjau lama (2025-11-15) tidak boleh diubah menjadi 2026, dapat: %s", r2.Pesan)
	}
	if !strings.Contains(r2.Pesan, "Roti Keju: 10 pcs") {
		t.Fatalf("qty koreksi tidak terapkan: %s", r2.Pesan)
	}
}

// =============================================================================
// 4. PERINGATAN TANGGAL > 60 HARI PADA PRATINJAU TULIS
// =============================================================================
func TestPeringatanTanggalLebih60Hari(t *testing.T) {
	now := fixedWIB(2026, 12, 22)
	base := "Pratinjau Nota:\n• Toko: Toko A\n\nSilakan klik Simpan untuk mengeksekusi, atau Batal."

	// >60 hari lampau
	outPast := AppendDistantDateWarning(base, map[string]interface{}{"tanggal_kirim": "2025-11-15"}, now)
	if !strings.Contains(outPast, "PERINGATAN TANGGAL JAUH") || !strings.Contains(outPast, "2025") {
		t.Fatalf("tanggal >60 hari lampau harus beri peringatan tahun 2025, dapat: %s", outPast)
	}
	// >60 hari mendatang (29 Feb 2028)
	outFuture := AppendDistantDateWarning(base, map[string]interface{}{"tanggal_kirim": "2028-02-29"}, now)
	if !strings.Contains(outFuture, "PERINGATAN TANGGAL JAUH") || !strings.Contains(outFuture, "2028") {
		t.Fatalf("tanggal >60 hari mendatang harus beri peringatan tahun 2028, dapat: %s", outFuture)
	}
	// <=60 hari (20 Nov 2026 = 32 hari lalu) -> tanpa peringatan
	outNear := AppendDistantDateWarning(base, map[string]interface{}{"tanggal_kirim": "2026-11-20"}, now)
	if strings.Contains(outNear, "PERINGATAN TANGGAL JAUH") {
		t.Fatalf("tanggal <=60 hari tidak boleh diberi peringatan, dapat: %s", outNear)
	}
}

// =============================================================================
// 5. JAWABAN BACA JELAS: PERIODE + TAHUN, "Tidak ada data untuk <periode>",
//    EKUITAS BULAN LAMPAU DARI RIWAYAT TUTUP BUKU & CATATAN PERSEDIAAN LIVE
// =============================================================================
func TestJawabanBacaPeriodeEkuitasDanKosong(t *testing.T) {
	db := getTestDB(t)
	origDB := database.DB
	database.DB = db
	defer func() { database.DB = origDB }()

	var hasSnapshot bool
	var mu sync.Mutex
	var lastQueries []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		lastQueries = append(lastQueries, r.URL.RequestURI())
		snap := hasSnapshot
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/tokos":
			_, _ = w.Write([]byte(`[{"ID":1,"NamaToko":"Toko A"}]`))
		case "/api/aset/riwayat":
			if snap {
				_, _ = w.Write([]byte(`[{"id":1,"bulan":"2026-11-30T00:00:00Z","total_kas":10000000,"total_piutang":5000000,"total_persediaan":3000000,"total_hutang":1000000,"aset_bersih":17000000}]`))
			} else {
				_, _ = w.Write([]byte(`[]`))
			}
		case "/api/aset/live":
			_, _ = w.Write([]byte(`{"tanggal_analisis":"2026-11-30","prive_bulan_ini":500000,"live":{"total_kas":9000000,"total_piutang":4000000,"piutang_reguler":3000000,"piutang_pesanan":1000000,"total_persediaan":2500000,"total_hutang":500000,"aset_bersih":15000000}}`))
		case "/api/aset/rincian":
			_, _ = w.Write([]byte(`{"piutang":[],"hutang":[]}`))
		case "/api/aset/rincian-kas":
			_, _ = w.Write([]byte(`{"saldo_awal":0,"saldo_akhir":0,"mutasi":[]}`))
		case "/api/kas":
			_, _ = w.Write([]byte(`{"saldo_saat_ini":1250000,"saldo_akhir_periode":1250000,"riwayat":[]}`))
		case "/api/rangkuman":
			_, _ = w.Write([]byte(`{"kirim":0,"retur":0,"diskon":0,"pendapatan":0,"persentase":0,"perToko":[]}`))
		case "/api/pesanan/rangkuman-bulanan":
			_, _ = w.Write([]byte(`{"total_pesanan":0,"total_pendapatan":0,"total_diskon":0}`))
		case "/api/produksi/jurnal":
			_, _ = w.Write([]byte(`{"jurnal":[]}`))
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	defer srv.Close()
	defer useMockInternalServer(t, srv)()
	SetNowWIBForTest(func() time.Time { return fixedWIB(2026, 12, 22) })
	defer SetNowWIBForTest(nil)
	defer SetIntentParserForTest(nil)
	rateLimiter.Reset()

	uc := UserContext{AdminID: 79, Role: "Superadmin", Token: "tok", Kanal: "web"}
	ctx := context.Background()

	// 5a. Ekuitas bulan november (ada snapshot tutup buku -> diambil dari /api/aset/riwayat)
	mu.Lock()
	hasSnapshot = true
	lastQueries = nil
	mu.Unlock()
	SetIntentParserForTest(funcIntentParser(func(_ context.Context, _ string, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
		return &GeminiIntentResult{Aksi: "baca_aset_live", Params: map[string]interface{}{"date": "2025-11-30"}}, nil
	}))
	rSnap := HandleAsistenInput(ctx, uc, "berapa ekuitas bulan november", nil, "")
	if rSnap.Status != "dibaca" || !strings.Contains(rSnap.Pesan, "November 2026") || !strings.Contains(rSnap.Pesan, "riwayat tutup buku") || !strings.Contains(rSnap.Pesan, "Rp 17.000.000") {
		t.Fatalf("ekuitas bulan lampau dengan snapshot harus pakai riwayat tutup buku November 2026, dapat: %+v", rSnap)
	}

	// 5b. Ekuitas bulan november (tidak ada snapshot -> fallback live + catatan persediaan dari stok sekarang)
	mu.Lock()
	hasSnapshot = false
	lastQueries = nil
	mu.Unlock()
	rLive := HandleAsistenInput(ctx, uc, "berapa ekuitas bulan november", nil, "")
	if rLive.Status != "dibaca" || !strings.Contains(rLive.Pesan, "November 2026") || !strings.Contains(strings.ToLower(rLive.Pesan), "persediaan dihitung dari stok sekarang") {
		t.Fatalf("ekuitas live tanggal lampau harus menyebut periode lengkap + catatan persediaan stok sekarang, dapat: %+v", rLive)
	}

	// 5c. Semua jawaban baca kosong memakai "Tidak ada data untuk <periode>" (lengkap dengan tahun 2026), BUKAN "belum ada"
	emptyActions := []struct {
		aksi   string
		text   string
		params map[string]interface{}
	}{
		{"baca_notas", "nota bulan november", map[string]interface{}{"start_date": "2025-11-01", "end_date": "2025-11-30"}},
		{"baca_catatan_besar", "catatan besar 15 november", map[string]interface{}{"tanggal": "2025-11-15"}},
		{"baca_rangkuman", "rangkuman bulan november", map[string]interface{}{"start": "2025-11-01", "end": "2025-11-30"}},
		{"baca_rangkuman_per_toko", "rangkuman Toko A bulan november", map[string]interface{}{"toko": "Toko A", "start": "2025-11-01", "end": "2025-11-30"}},
		{"baca_pesanan_catatan", "catatan pesanan 15 november", map[string]interface{}{"tanggal": "2025-11-15"}},
		{"baca_pesanan_riwayat", "riwayat pesanan bulan november", map[string]interface{}{"start_date": "2025-11-01", "end_date": "2025-11-30"}},
		{"baca_pesanan_rangkuman", "rangkuman pesanan bulan november", map[string]interface{}{"start": "2025-11-01", "end": "2025-11-30"}},
		{"baca_kas", "mutasi kas bulan november", map[string]interface{}{"start_date": "2025-11-01", "end_date": "2025-11-30"}},
		{"baca_aset_rincian", "rincian piutang hutang 15 november", map[string]interface{}{"date": "2025-11-15"}},
		{"baca_aset_rincian_kas", "rincian kas aset bulan november", map[string]interface{}{"start_date": "2025-11-01", "end_date": "2025-11-30"}},
		{"baca_aset_riwayat", "riwayat tutup buku bulan november", map[string]interface{}{"start_date": "2025-11-01", "end_date": "2025-11-30"}},
		{"baca_pembelian", "pembelian bulan november", map[string]interface{}{"start": "2025-11-01", "end": "2025-11-30"}},
		{"baca_produksi_masak", "produksi masak 15 november", map[string]interface{}{"tanggal": "2025-11-15"}},
		{"baca_produksi_matang", "produksi matang 15 november", map[string]interface{}{"tanggal": "2025-11-15"}},
		{"baca_barang_rusak", "barang rusak 15 november", map[string]interface{}{"tanggal": "2025-11-15"}},
		{"baca_pecah_barang", "pecah barang bulan november", map[string]interface{}{"start_date": "2025-11-01", "end_date": "2025-11-30"}},
		{"baca_opname", "opname bulan november", map[string]interface{}{"start": "2025-11-01", "end": "2025-11-30"}},
		{"baca_jurnal_dapur", "jurnal dapur 15 november", map[string]interface{}{"tanggal": "2025-11-15"}},
		{"baca_sisa_kemarin", "sisa kemarin 15 november", map[string]interface{}{"tanggal": "2025-11-15"}},
	}
	for _, ea := range emptyActions {
		t.Run("empty_"+ea.aksi, func(t *testing.T) {
			SetIntentParserForTest(funcIntentParser(func(_ context.Context, _ string, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
				return &GeminiIntentResult{Aksi: ea.aksi, Params: cloneParams(ea.params)}, nil
			}))
			resp := HandleAsistenInput(ctx, uc, ea.text, nil, "")
			if resp.Status != "dibaca" {
				t.Fatalf("%s: status mau dibaca, dapat %+v", ea.aksi, resp)
			}
			if !strings.Contains(resp.Pesan, "Tidak ada data untuk") {
				t.Fatalf("%s: pesan kosong harus memuat 'Tidak ada data untuk', dapat: %q", ea.aksi, resp.Pesan)
			}
			if strings.Contains(strings.ToLower(resp.Pesan), "belum ada") {
				t.Fatalf("%s: pesan kosong tidak boleh memakai 'belum ada', dapat: %q", ea.aksi, resp.Pesan)
			}
			if !strings.Contains(resp.Pesan, "2026") {
				t.Fatalf("%s: pesan kosong harus menyebut tahun lengkap (2026), dapat: %q", ea.aksi, resp.Pesan)
			}
		})
	}
}

// =============================================================================
// 6. VERIFIKASI SEMUA AKSI DI REGISTRY YANG PUNYA FIELD TANGGAL LEWAT FUNGSI PUSAT
// =============================================================================
func TestSemuaAksiRegistryBertanggalLewatFungsiPusat(t *testing.T) {
	db := getTestDB(t)
	origDB := database.DB
	database.DB = db
	defer func() { database.DB = origDB }()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()
	defer useMockInternalServer(t, srv)()
	SetNowWIBForTest(func() time.Time { return fixedWIB(2026, 12, 22) })
	defer SetNowWIBForTest(nil)
	defer SetIntentParserForTest(nil)
	rateLimiter.Reset()

	// 6a. Pastikan tidak ada field tanggal baru di ParamSchema mana pun yang lupa dimasukkan ke AllDateParamFields
	allDateSet := map[string]bool{}
	for _, f := range AllDateParamFields {
		allDateSet[f] = true
	}
	reSchemaKey := regexp.MustCompile(`"([a-z0-9_]+)"\s*:`)
	for _, a := range AllActions() {
		for _, m := range reSchemaKey.FindAllStringSubmatch(a.ParamSchema, -1) {
			key := m[1]
			if strings.Contains(key, "tanggal") || strings.Contains(key, "date") || key == "bulan" || key == "start" || key == "end" {
				if !allDateSet[key] {
					t.Fatalf("aksi %s punya field tanggal %q di ParamSchema yang belum terdaftar di AllDateParamFields", a.Nama, key)
				}
			}
		}
	}

	// 6b. Jalankan HandleAsistenInput untuk SETIAP aksi bertanggal di registry dengan tahun lama "2025-11-15",
	// dan pastikan fungsi pusat NormalizeActionDatesWithContext dipanggil dan menormalisasi seluruh field tanggal ke "2026-11-15".
	uc := UserContext{AdminID: 80, Role: "Superadmin", Token: "tok", Kanal: "web"}
	ctx := context.Background()

	testedCount := 0
	for _, a := range AllActions() {
		var dateFields []string
		for _, f := range AllDateParamFields {
			if strings.Contains(a.ParamSchema, `"`+f+`"`) {
				dateFields = append(dateFields, f)
			}
		}
		if len(dateFields) == 0 {
			continue
		}
		testedCount++
		t.Run(a.Nama, func(t *testing.T) {
			CancelActiveDrafts(db, uc.AdminID, uc.Kanal)
			CancelActivePreviews(db, uc.AdminID, uc.Kanal)

			rawParams := map[string]interface{}{}
			for _, f := range dateFields {
				rawParams[f] = "2025-11-15"
			}

			var hookCalled bool
			var hookAksi string
			var hookRes DateNormalizeResult
			SetOnDateNormalizedForTest(func(aksi string, res DateNormalizeResult) {
				hookCalled = true
				hookAksi = aksi
				hookRes = res
			})
			defer SetOnDateNormalizedForTest(nil)

			SetIntentParserForTest(funcIntentParser(func(_ context.Context, _ string, _ string, _ []byte, _ string) (*GeminiIntentResult, error) {
				return &GeminiIntentResult{Aksi: a.Nama, Params: cloneParams(rawParams)}, nil
			}))

			_ = HandleAsistenInput(ctx, uc, "tes "+a.Nama+" 15 november", nil, "")

			if !hookCalled || hookAksi != a.Nama {
				t.Fatalf("aksi %s tidak melewati fungsi pusat NormalizeActionDatesWithContext!", a.Nama)
			}
			for _, f := range dateFields {
				got := getParamString(hookRes.Params, f)
				if got != "2026-11-15" {
					t.Fatalf("aksi %s field %q tidak dinormalisasi oleh fungsi pusat: mau 2026-11-15, dapat %q", a.Nama, f, got)
				}
			}
		})
	}
	if testedCount < 30 {
		t.Fatalf("jumlah aksi bertanggal di registry terlalu sedikit (%d), cek pendeteksian schema", testedCount)
	}
	t.Logf("Total aksi bertanggal di registry yang terverifikasi melewati fungsi pusat: %d aksi", testedCount)
}

// =============================================================================
// 7. UJI GEMINI ASLI PERBAIKAN 4 (MAKS 8 PANGGILAN DARI MODUL BERBEDA-BEDA)
// =============================================================================
func TestLiveGeminiPerbaikan4(t *testing.T) {
	if os.Getenv("RUN_LIVE_GEMINI_4") != "1" {
		t.Skip("set RUN_LIVE_GEMINI_4=1 untuk menjalankan uji Gemini asli Perbaikan 4 (maks 8 panggilan)")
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

	// Waktu tetap 22 Des 2026 agar konsisten dengan kasus masalah asli ("berapa ekuitas bulan november" pada 22 Des 2026)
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

	type live4Res struct {
		No               int                    `json:"no"`
		Modul            string                 `json:"modul"`
		Nama             string                 `json:"nama"`
		Ucapan           string                 `json:"ucapan"`
		GeminiJSON       string                 `json:"gemini_json"`
		NormalizedParams map[string]interface{} `json:"normalized_params,omitempty"`
		GeminiError      string                 `json:"gemini_error,omitempty"`
		StatusResp       string                 `json:"status_resp"`
		PesanResp        string                 `json:"pesan_resp"`
		Hasil            string                 `json:"hasil"`
		Catatan          string                 `json:"catatan"`
	}
	toJSON := func(in *GeminiIntentResult) string {
		if in == nil {
			return "(tidak ada JSON — error/kuota)"
		}
		b, _ := json.Marshal(in)
		return string(b)
	}

	var lastNorm DateNormalizeResult
	SetOnDateNormalizedForTest(func(_ string, res DateNormalizeResult) {
		lastNorm = res
	})
	defer SetOnDateNormalizedForTest(nil)

	clearCtx := func() {
		CancelActiveDrafts(database.DB, uc.AdminID, uc.Kanal)
		CancelActivePreviews(database.DB, uc.AdminID, uc.Kanal)
	}
	callLive := func(ucapan string) (AsistenResponse, *GeminiIntentResult, DateNormalizeResult, error) {
		if rec.callCount > 0 {
			time.Sleep(7 * time.Second)
		}
		rec.lastIntent = nil
		rec.lastErr = nil
		lastNorm = DateNormalizeResult{}
		resp := HandleAsistenInput(ctx, uc, ucapan, nil, "")
		return resp, rec.lastIntent, lastNorm, rec.lastErr
	}

	var results []live4Res

	// 1. Aset (baca, bulan saja): "berapa ekuitas bulan november" pada 22 Des 2026 -> November 2026 (bukan 2025!)
	clearCtx()
	u1 := "berapa ekuitas bulan november"
	r1, g1, n1, e1 := callLive(u1)
	h1, c1 := "GAGAL", ""
	if e1 != nil {
		h1, c1 = "BELUM TERUJI", e1.Error()
	} else if r1.Status == "dibaca" && strings.Contains(r1.Pesan, "November 2026") && !strings.Contains(r1.Pesan, "2025") &&
		(strings.Contains(r1.Pesan, "riwayat tutup buku") || strings.Contains(strings.ToLower(r1.Pesan), "persediaan dihitung dari stok sekarang")) {
		h1, c1 = "LULUS", "Periode November 2026 (bukan 2025), disertai sumber riwayat tutup buku atau catatan persediaan live."
	} else {
		c1 = "Status=" + r1.Status + ", pesan=" + truncateStr(r1.Pesan, 200)
	}
	results = append(results, live4Res{1, "Aset (baca)", "Ekuitas bulan november pada 22 Des 2026", u1, toJSON(g1), n1.Params, errStr(e1), r1.Status, r1.Pesan, h1, c1})

	// 2. Nota / Rangkuman (baca, bulan berjalan): "rangkuman penjualan bulan desember" -> 1 Des 2026 s/d 22 Des 2026
	clearCtx()
	u2 := "rangkuman penjualan bulan desember"
	r2, g2, n2, e2 := callLive(u2)
	h2, c2 := "GAGAL", ""
	if e2 != nil {
		h2, c2 = "BELUM TERUJI", e2.Error()
	} else if r2.Status == "dibaca" && getParamString(n2.Params, "start") == "2026-12-01" && getParamString(n2.Params, "end") == "2026-12-22" &&
		strings.Contains(r2.Pesan, "1 Des 2026") && strings.Contains(r2.Pesan, "22 Des 2026") {
		h2, c2 = "LULUS", "Bulan berjalan dibatasi 1 Des 2026 s/d 22 Des 2026 dan disebut lengkap dengan tahun."
	} else {
		c2 = fmt.Sprintf("norm=%v status=%s pesan=%s", n2.Params, r2.Status, truncateStr(r2.Pesan, 180))
	}
	results = append(results, live4Res{2, "Nota (baca)", "Rangkuman bulan berjalan desember", u2, toJSON(g2), n2.Params, errStr(e2), r2.Status, r2.Pesan, h2, c2})

	// 3. Kas (baca, bulan lalu): "mutasi kas bulan lalu" -> November 2026
	clearCtx()
	u3 := "mutasi kas bulan lalu"
	r3, g3, n3, e3 := callLive(u3)
	h3, c3 := "GAGAL", ""
	if e3 != nil {
		h3, c3 = "BELUM TERUJI", e3.Error()
	} else if r3.Status == "dibaca" && getParamString(n3.Params, "start_date") == "2026-11-01" && getParamString(n3.Params, "end_date") == "2026-11-30" &&
		strings.Contains(r3.Pesan, "November 2026") {
		h3, c3 = "LULUS", "Bulan lalu pada 22 Des 2026 terpetakan penuh ke November 2026."
	} else {
		c3 = fmt.Sprintf("norm=%v status=%s pesan=%s", n3.Params, r3.Status, truncateStr(r3.Pesan, 180))
	}
	results = append(results, live4Res{3, "Kas (baca)", "Mutasi kas bulan lalu", u3, toJSON(g3), n3.Params, errStr(e3), r3.Status, r3.Pesan, h3, c3})

	// 4. Pembelian (baca, tahun eksplisit): "riwayat pembelian bulan november 2025" -> November 2025, kosong pakai "Tidak ada data untuk ..."
	clearCtx()
	u4 := "riwayat pembelian bulan november 2025"
	r4, g4, n4, e4 := callLive(u4)
	h4, c4 := "GAGAL", ""
	if e4 != nil {
		h4, c4 = "BELUM TERUJI", e4.Error()
	} else if r4.Status == "dibaca" && getParamString(n4.Params, "start") == "2025-11-01" && getParamString(n4.Params, "end") == "2025-11-30" &&
		strings.Contains(r4.Pesan, "November 2025") && !strings.Contains(strings.ToLower(r4.Pesan), "belum ada") {
		h4, c4 = "LULUS", "Tahun eksplisit 2025 diikuti (1 Nov 2025 s/d 30 Nov 2025) dan jawaban memakai format jelas."
	} else {
		c4 = fmt.Sprintf("norm=%v status=%s pesan=%s", n4.Params, r4.Status, truncateStr(r4.Pesan, 180))
	}
	results = append(results, live4Res{4, "Pembelian (baca)", "Pembelian tahun eksplisit November 2025", u4, toJSON(g4), n4.Params, errStr(e4), r4.Status, r4.Pesan, h4, c4})

	// 5. Produksi (baca, tanggal + bulan tanpa tahun): "produksi masak 15 november" -> 15 Nov 2026
	clearCtx()
	u5 := "produksi masak 15 november"
	r5, g5, n5, e5 := callLive(u5)
	h5, c5 := "GAGAL", ""
	if e5 != nil {
		h5, c5 = "BELUM TERUJI", e5.Error()
	} else if r5.Status == "dibaca" && getParamString(n5.Params, "tanggal") == "2026-11-15" &&
		strings.Contains(r5.Pesan, "15 Nov 2026") && !strings.Contains(strings.ToLower(r5.Pesan), "belum ada") {
		h5, c5 = "LULUS", "Tanggal 15 Nov 2026 tepat dan jawaban kosong memakai 'Tidak ada data untuk 15 Nov 2026'."
	} else {
		c5 = fmt.Sprintf("norm=%v status=%s pesan=%s", n5.Params, r5.Status, truncateStr(r5.Pesan, 180))
	}
	results = append(results, live4Res{5, "Produksi (baca)", "Produksi masak 15 november", u5, toJSON(g5), n5.Params, errStr(e5), r5.Status, r5.Pesan, h5, c5})

	// 6. Nota (tulis, bulan saja -> tanya tanggal berapa + jawab "20" tanpa panggil Gemini lagi)
	clearCtx()
	u6 := "buat nota Bakery Berkah Solo bulan november roti tawar gandum 10"
	r6, g6, n6, e6 := callLive(u6)
	h6, c6 := "GAGAL", ""
	if e6 != nil {
		h6, c6 = "BELUM TERUJI", e6.Error()
	} else if r6.Status == "draf" && strings.Contains(r6.Pesan, "Tanggal berapa di bulan November 2026") {
		// Jawab "20" langsung melengkapi draf (0 panggilan Gemini tambahan)
		r6b := HandleAsistenInput(ctx, uc, "20", nil, "")
		if r6b.Status == "dipratinjau" && strings.Contains(r6b.Pesan, "20 Nov 2026") && strings.Contains(r6b.Pesan, "Bakery Berkah Solo") {
			h6, c6 = "LULUS", "Menanyakan 'Tanggal berapa di bulan November 2026?', lalu jawaban '20' melengkapi pratinjau menjadi 20 Nov 2026."
			r6.Pesan = r6.Pesan + "\n--- [Balas: 20] ---\n" + r6b.Pesan
		} else {
			c6 = fmt.Sprintf("langkah '20' gagal: status=%s pesan=%s", r6b.Status, truncateStr(r6b.Pesan, 180))
		}
	} else {
		c6 = fmt.Sprintf("norm=%v monthOnly=%v status=%s pesan=%s", n6.Params, n6.MonthOnlyWrite, r6.Status, truncateStr(r6.Pesan, 180))
	}
	results = append(results, live4Res{6, "Nota (tulis)", "Buat nota bulan november + balas '20'", u6, toJSON(g6), n6.Params, errStr(e6), r6.Status, r6.Pesan, h6, c6})

	// 7. Kas (tulis, tanggal + bulan lintas tahun terdekat): "catat kas keluar rumah tangga 50 ribu 2 januari beli galon" -> 2 Jan 2027
	clearCtx()
	u7 := "catat kas keluar rumah tangga 50 ribu 2 januari beli galon"
	r7, g7, n7, e7 := callLive(u7)
	h7, c7 := "GAGAL", ""
	if e7 != nil {
		h7, c7 = "BELUM TERUJI", e7.Error()
	} else if r7.Status == "dipratinjau" && getParamString(n7.Params, "tanggal") == "2027-01-02" && strings.Contains(r7.Pesan, "2 Jan 2027") {
		h7, c7 = "LULUS", "Aksi tulis 2 Januari pada 22 Des 2026 memilih tahun terdekat 2027 (2 Jan 2027)."
	} else {
		c7 = fmt.Sprintf("norm=%v status=%s pesan=%s", n7.Params, r7.Status, truncateStr(r7.Pesan, 180))
	}
	results = append(results, live4Res{7, "Kas (tulis)", "Catat kas 2 januari (tahun terdekat 2027)", u7, toJSON(g7), n7.Params, errStr(e7), r7.Status, r7.Pesan, h7, c7})

	// 8. Pesanan (tulis, tanggal jauh > 60 hari dengan tahun eksplisit): "buat pesanan Budi 15 november 2025 ambil pabrik roti tawar gandum 5"
	clearCtx()
	u8 := "buat pesanan Budi 15 november 2025 ambil pabrik roti tawar gandum 5"
	r8, g8, n8, e8 := callLive(u8)
	h8, c8 := "GAGAL", ""
	if e8 != nil {
		h8, c8 = "BELUM TERUJI", e8.Error()
	} else if r8.Status == "dipratinjau" && getParamString(n8.Params, "tanggal_kirim") == "2025-11-15" &&
		strings.Contains(r8.Pesan, "15 Nov 2025") && strings.Contains(r8.Pesan, "PERINGATAN TANGGAL JAUH") && strings.Contains(r8.Pesan, "2025") {
		h8, c8 = "LULUS", "Tahun eksplisit 2025 diikuti dan pratinjau menampilkan peringatan tanggal jauh dengan tahun 2025."
	} else {
		c8 = fmt.Sprintf("norm=%v status=%s pesan=%s", n8.Params, r8.Status, truncateStr(r8.Pesan, 180))
	}
	results = append(results, live4Res{8, "Pesanan (tulis)", "Buat pesanan 15 november 2025 (>60 hari peringatan)", u8, toJSON(g8), n8.Params, errStr(e8), r8.Status, r8.Pesan, h8, c8})

	clearCtx()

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
	_ = os.WriteFile("/tmp/live-gemini-perbaikan-4.json", b, 0644)
	t.Logf("Total panggilan Gemini asli: %d\n%s", rec.callCount, string(b))

	for _, r := range results {
		if r.Hasil != "LULUS" {
			t.Errorf("[%d] %s (%s): %s — %s", r.No, r.Modul, r.Nama, r.Hasil, r.Catatan)
		}
	}
}
