package asisten

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Test hook untuk memverifikasi bahwa tanya_data HANYA memakai HTTP GET.
var (
	tanyaHTTPHookMu sync.RWMutex
	onTanyaHTTPCall func(method, path string)
)

func SetOnTanyaHTTPCallForTest(fn func(method, path string)) {
	tanyaHTTPHookMu.Lock()
	onTanyaHTTPCall = fn
	tanyaHTTPHookMu.Unlock()
}

// callReadOnlyGET memastikan mesin tanya_data HANYA pernah memanggil HTTP GET ke route baca yang ada.
func callReadOnlyGET(ctx context.Context, path, token string) (*InternalAPIResponse, error) {
	tanyaHTTPHookMu.RLock()
	hook := onTanyaHTTPCall
	tanyaHTTPHookMu.RUnlock()
	if hook != nil {
		hook(http.MethodGet, path)
	}
	return CallInternalAPI(ctx, http.MethodGet, path, token, nil)
}

type dataRow map[string]interface{}

type fetchedSource struct {
	Rows []dataRow
	Meta map[string]interface{}
	Note string
}

// ExecuteTanyaData menjalankan rencana tanya_data yang sudah tervalidasi secara murni di kode Go.
func ExecuteTanyaData(ctx context.Context, uc UserContext, plan *TanyaDataPlan, valRes PlanValidationResult, ref ReferenceData) (*TanyaResult, int) {
	nowWIB := NowWIB()
	res := &TanyaResult{
		Judul:        defaultJudulPlan(plan),
		Mode:         plan.Mode,
		PeriodeStart: plan.Start,
		PeriodeEnd:   plan.End,
		PeriodeLabel: buildPeriodeLabelForPlan(plan, nowWIB),
		IsKenapa:     plan.IsKenapa,
	}
	if plan.Banding != nil {
		res.BandingStart = plan.Banding.Awal
		res.BandingEnd = plan.Banding.Akhir
		res.BandingLabel = FormatPeriodeIndo(plan.Banding.Awal, plan.Banding.Akhir)
	}
	res.AddAllowedDate(plan.Start)
	res.AddAllowedDate(plan.End)
	res.AddAllowedDate(plan.Date)
	if plan.Banding != nil {
		res.AddAllowedDate(plan.Banding.Awal)
		res.AddAllowedDate(plan.Banding.Akhir)
	}
	if len(valRes.SkippedSources) > 0 {
		res.Catatan = append(res.Catatan, fmt.Sprintf("Sebagian data tidak disertakan karena di luar izin akun Anda: %s.", strings.Join(valRes.SkippedSources, ", ")))
	}

	switch plan.Mode {
	case "stok_batch":
		return executeModeStokBatch(ctx, uc, plan, res)
	case "tanpa_transaksi":
		return executeModeTanpaTransaksi(ctx, uc, plan, res)
	case "banding_sumber":
		return executeModeBandingSumber(ctx, uc, plan, res)
	case "kondisi_ringkas":
		return executeModeKondisiRingkas(ctx, uc, plan, res, nowWIB)
	case "daftar":
		return executeModeDaftar(ctx, uc, plan, res)
	default:
		return executeModeAgregasi(ctx, uc, plan, res)
	}
}

func defaultJudulPlan(plan *TanyaDataPlan) string {
	if strings.TrimSpace(plan.Topik) != "" {
		return strings.TrimSpace(plan.Topik)
	}
	switch plan.Mode {
	case "stok_batch":
		return "Perhitungan Stok Cukup Berapa Batch"
	case "tanpa_transaksi":
		return "Data Tanpa Transaksi"
	case "banding_sumber":
		return "Perbandingan Antar Sumber Data"
	case "kondisi_ringkas":
		return "Ringkasan Kondisi Usaha Tiara"
	}
	if len(plan.Sumber) > 0 {
		if src, ok := GetCatalogSource(plan.Sumber[0]); ok {
			return src.Label
		}
	}
	return "Hasil Data Tiara"
}

func buildPeriodeLabelForPlan(plan *TanyaDataPlan, nowWIB time.Time) string {
	if plan.Start != "" && plan.End != "" {
		return FormatPeriodeIndo(plan.Start, plan.End)
	}
	if plan.Date != "" && (containsStr(plan.Sumber, "aset") || containsStr(plan.Sumber, "aset_rincian")) {
		return "per " + FormatTanggalIndo(plan.Date)
	}
	for _, s := range plan.Sumber {
		if _, ada := sumberBerperiode[s]; ada {
			return "semua tanggal"
		}
	}
	todayStr := formatYMD(nowWIB.Year(), int(nowWIB.Month()), nowWIB.Day())
	return "per " + FormatTanggalIndo(todayStr)
}

func containsStr(list []string, target string) bool {
	for _, x := range list {
		if x == target {
			return true
		}
	}
	return false
}

// =============================================================================
// PENGAMBILAN DATA PER SUMBER (HANYA LEWAT ROUTE GET ASLI + JWT PENGGUNA)
// =============================================================================

var errPerluPeriode = errors.New("periode belum disebutkan")

// awalSumber: untuk sumber aset, awal berarti TANGGAL MULAI PRIVE (dari pengguna), bukan awal periode.
func awalSumber(plan *TanyaDataPlan, sumber string) string {
	if sumber == "aset" {
		return plan.PriveMulai
	}
	return plan.Start
}

func fetchCatalogSource(ctx context.Context, uc UserContext, sourceName, start, end, refDate string, sertakanBatal bool) (*fetchedSource, int, error) {
	if refDate == "" {
		refDate = TodayWIB()
	}
	refTime, errT := time.Parse("2006-01-02", normalizeDateOnly(refDate))
	if errT != nil {
		refTime = NowWIB()
	}
	calcAge := func(tglStr string) int {
		d := normalizeDateOnly(tglStr)
		t, err := time.Parse("2006-01-02", d)
		if err != nil {
			return 0
		}
		return int(math.Floor(refTime.Sub(t).Hours() / 24.0))
	}

	switch sourceName {
	case "nota", "nota_detail":
		path := "/api/notas"
		if start != "" && end != "" {
			path += fmt.Sprintf("?start_date=%s&end_date=%s", url.QueryEscape(start), url.QueryEscape(end))
		}
		resp, err := callReadOnlyGET(ctx, path, uc.Token)
		if err != nil {
			return nil, 500, err
		}
		if resp.StatusCode != 200 {
			return nil, resp.StatusCode, fmt.Errorf("%s", extractAPIError(resp))
		}
		var list []struct {
			ID               uint    `json:"ID"`
			NoNota           string  `json:"NoNota"`
			TokoID           uint    `json:"TokoID"`
			NamaTokoSnapshot string  `json:"NamaTokoSnapshot"`
			SiklusSnapshot   string  `json:"SiklusSnapshot"`
			IsHarianSnapshot bool    `json:"IsHarianSnapshot"`
			TanggalKirim     string  `json:"TanggalKirim"`
			JumlahKirim      float64 `json:"JumlahKirim"`
			JumlahRetur      float64 `json:"JumlahRetur"`
			TotalDiskon      float64 `json:"total_diskon"`
			TotalVoucher     float64 `json:"total_voucher"`
			TotalBayar       float64 `json:"TotalBayar"`
			Status           string  `json:"Status"`
			IsLunas          bool    `json:"is_lunas"`
			TanggalLunas     *string `json:"tanggal_lunas"`
			Toko             struct {
				NamaToko string `json:"NamaToko"`
			} `json:"Toko"`
			Details []struct {
				ID                 uint    `json:"ID"`
				BarangID           uint    `json:"BarangID"`
				NamaBarangSnapshot string  `json:"NamaBarangSnapshot"`
				BanyakKirim        int     `json:"BanyakKirim"`
				BanyakRetur        int     `json:"BanyakRetur"`
				HargaJual          float64 `json:"HargaJual"`
				HargaKirim         float64 `json:"HargaKirim"`
				HargaRetur         float64 `json:"HargaRetur"`
				Barang             struct {
					NamaBarang string `json:"NamaBarang"`
				} `json:"Barang"`
			} `json:"Details"`
		}
		_ = json.Unmarshal(resp.Body, &list)

		var rows []dataRow
		for _, n := range list {
			if !sertakanBatal && strings.EqualFold(n.Status, "DIBATALKAN") {
				continue
			}
			namaToko := n.NamaTokoSnapshot
			if namaToko == "" {
				namaToko = n.Toko.NamaToko
			}
			tgl := normalizeDateOnly(n.TanggalKirim)
			tglLunas := ""
			if n.TanggalLunas != nil {
				tglLunas = normalizeDateOnly(*n.TanggalLunas)
			}
			umur := 0
			if !n.IsLunas && !strings.EqualFold(n.Status, "DIBATALKAN") {
				umur = calcAge(tgl)
			}
			if sourceName == "nota" {
				persenRet := calcReturnPct(n.JumlahRetur, n.JumlahKirim)
				rows = append(rows, dataRow{
					"id":               float64(n.ID),
					"no_nota":          n.NoNota,
					"toko_id":          float64(n.TokoID),
					"nama_toko":        namaToko,
					"tanggal_kirim":    tgl,
					"siklus":           n.SiklusSnapshot,
					"is_harian":        n.IsHarianSnapshot,
					"jumlah_kirim":     n.JumlahKirim,
					"jumlah_retur":     n.JumlahRetur,
					"total_diskon":     n.TotalDiskon,
					"total_voucher":    n.TotalVoucher,
					"diskon_total":     n.TotalDiskon + n.TotalVoucher,
					"total_bayar":      n.TotalBayar,
					"persentase_retur": persenRet,
					"status":           strings.ToUpper(n.Status),
					"is_lunas":         n.IsLunas,
					"tanggal_lunas":    tglLunas,
					"umur_hari":        float64(umur),
				})
			} else {
				for _, d := range n.Details {
					namaBrg := d.NamaBarangSnapshot
					if namaBrg == "" {
						namaBrg = d.Barang.NamaBarang
					}
					qtyLaku := float64(d.BanyakKirim - d.BanyakRetur)
					nilaiLaku := d.HargaKirim - d.HargaRetur
					persenRet := calcReturnPct(float64(d.BanyakRetur), float64(d.BanyakKirim))
					rows = append(rows, dataRow{
						"nota_id":          float64(n.ID),
						"no_nota":          n.NoNota,
						"toko_id":          float64(n.TokoID),
						"nama_toko":        namaToko,
						"tanggal_kirim":    tgl,
						"status":           strings.ToUpper(n.Status),
						"is_lunas":         n.IsLunas,
						"barang_id":        float64(d.BarangID),
						"nama_barang":      namaBrg,
						"banyak_kirim":     float64(d.BanyakKirim),
						"banyak_retur":     float64(d.BanyakRetur),
						"qty_laku":         qtyLaku,
						"harga_jual":       d.HargaJual,
						"harga_kirim":      d.HargaKirim,
						"harga_retur":      d.HargaRetur,
						"nilai_laku":       nilaiLaku,
						"persentase_retur": persenRet,
					})
				}
			}
		}
		return &fetchedSource{Rows: rows}, 200, nil

	case "pesanan", "pesanan_detail":
		path := "/api/pesanan/riwayat"
		if start != "" && end != "" {
			path += fmt.Sprintf("?start_date=%s&end_date=%s", url.QueryEscape(start), url.QueryEscape(end))
		}
		resp, err := callReadOnlyGET(ctx, path, uc.Token)
		if err != nil {
			return nil, 500, err
		}
		if resp.StatusCode != 200 {
			return nil, resp.StatusCode, fmt.Errorf("%s", extractAPIError(resp))
		}
		var list []struct {
			ID               uint    `json:"ID"`
			NoNota           string  `json:"NoNota"`
			NamaPemesan      string  `json:"NamaPemesan"`
			TokoID           *uint   `json:"TokoID"`
			NamaTokoSnapshot string  `json:"NamaTokoSnapshot"`
			JenisPengambilan string  `json:"JenisPengambilan"`
			TanggalKirim     string  `json:"TanggalKirim"`
			TotalBayar       float64 `json:"TotalBayar"`
			Ongkir           float64 `json:"ongkir"`
			UangMuka         float64 `json:"uang_muka"`
			TotalVoucher     float64 `json:"total_voucher"`
			SisaTagihan      float64 `json:"sisa_tagihan"`
			Status           string  `json:"Status"`
			IsLunas          bool    `json:"is_lunas"`
			TanggalLunas     *string `json:"tanggal_lunas"`
			Details          []struct {
				BarangID        *uint   `json:"BarangID"`
				NamaBarangBebas string  `json:"NamaBarangBebas"`
				Banyak          int     `json:"Banyak"`
				HargaJual       float64 `json:"HargaJual"`
				Subtotal        float64 `json:"Subtotal"`
			} `json:"Details"`
		}
		_ = json.Unmarshal(resp.Body, &list)

		var rows []dataRow
		for _, p := range list {
			if !sertakanBatal && strings.EqualFold(p.Status, "DIBATALKAN") {
				continue
			}
			tgl := normalizeDateOnly(p.TanggalKirim)
			tglLunas := ""
			if p.TanggalLunas != nil {
				tglLunas = normalizeDateOnly(*p.TanggalLunas)
			}
			var tid float64
			if p.TokoID != nil {
				tid = float64(*p.TokoID)
			}
			umur := 0
			if !p.IsLunas && !strings.EqualFold(p.Status, "DIBATALKAN") {
				umur = calcAge(tgl)
			}
			if sourceName == "pesanan" {
				rows = append(rows, dataRow{
					"id":                float64(p.ID),
					"no_nota":           p.NoNota,
					"nama_pemesan":      p.NamaPemesan,
					"toko_id":           tid,
					"nama_toko":         p.NamaTokoSnapshot,
					"jenis_pengambilan": strings.ToUpper(p.JenisPengambilan),
					"tanggal_kirim":     tgl,
					"total_bayar":       p.TotalBayar,
					"ongkir":            p.Ongkir,
					"uang_muka":         p.UangMuka,
					"total_voucher":     p.TotalVoucher,
					"pendapatan":        p.TotalBayar - p.TotalVoucher,
					"sisa_tagihan":      p.SisaTagihan,
					"status":            strings.ToUpper(p.Status),
					"is_lunas":          p.IsLunas,
					"tanggal_lunas":     tglLunas,
					"umur_hari":         float64(umur),
				})
			} else {
				for _, d := range p.Details {
					var bid float64
					if d.BarangID != nil {
						bid = float64(*d.BarangID)
					}
					rows = append(rows, dataRow{
						"pesanan_id":    float64(p.ID),
						"no_nota":       p.NoNota,
						"nama_pemesan":  p.NamaPemesan,
						"toko_id":       tid,
						"nama_toko":     p.NamaTokoSnapshot,
						"tanggal_kirim": tgl,
						"status":        strings.ToUpper(p.Status),
						"is_lunas":      p.IsLunas,
						"barang_id":     bid,
						"nama_barang":   d.NamaBarangBebas,
						"banyak":        float64(d.Banyak),
						"harga_jual":    d.HargaJual,
						"subtotal":      d.Subtotal,
					})
				}
			}
		}
		return &fetchedSource{Rows: rows}, 200, nil

	case "kas":
		path := "/api/kas"
		if start != "" && end != "" {
			path += fmt.Sprintf("?start_date=%s&end_date=%s", url.QueryEscape(start), url.QueryEscape(end))
		}
		resp, err := callReadOnlyGET(ctx, path, uc.Token)
		if err != nil {
			return nil, 500, err
		}
		if resp.StatusCode != 200 {
			return nil, resp.StatusCode, fmt.Errorf("%s", extractAPIError(resp))
		}
		var data struct {
			SaldoSaatIni      float64 `json:"saldo_saat_ini"`
			SaldoAkhirPeriode float64 `json:"saldo_akhir_periode"`
			Riwayat           []struct {
				ID         uint    `json:"id"`
				Tanggal    string  `json:"tanggal"`
				Kategori   string  `json:"kategori"`
				Jenis      string  `json:"jenis"`
				Nominal    float64 `json:"nominal"`
				Keterangan string  `json:"keterangan"`
				NoNotaRef  string  `json:"no_nota_ref"`
			} `json:"riwayat"`
		}
		_ = json.Unmarshal(resp.Body, &data)

		rows := make([]dataRow, 0, len(data.Riwayat))
		for _, k := range data.Riwayat {
			rows = append(rows, dataRow{
				"id":                  float64(k.ID),
				"tanggal":             normalizeDateOnly(k.Tanggal),
				"kategori":            strings.ToUpper(k.Kategori),
				"jenis":               strings.ToUpper(k.Jenis),
				"nominal":             k.Nominal,
				"keterangan":          k.Keterangan,
				"no_nota_ref":         k.NoNotaRef,
				"saldo_saat_ini":      data.SaldoSaatIni,
				"saldo_akhir_periode": data.SaldoAkhirPeriode,
			})
		}
		return &fetchedSource{
			Rows: rows,
			Meta: map[string]interface{}{
				"saldo_saat_ini":      data.SaldoSaatIni,
				"saldo_akhir_periode": data.SaldoAkhirPeriode,
			},
		}, 200, nil

	case "pembelian", "pembelian_detail":
		path := "/api/pembelian"
		if start != "" && end != "" {
			path += fmt.Sprintf("?start=%s&end=%s", url.QueryEscape(start), url.QueryEscape(end))
		}
		resp, err := callReadOnlyGET(ctx, path, uc.Token)
		if err != nil {
			return nil, 500, err
		}
		if resp.StatusCode != 200 {
			return nil, resp.StatusCode, fmt.Errorf("%s", extractAPIError(resp))
		}
		var list []struct {
			ID           uint    `json:"ID"`
			Tanggal      string  `json:"tanggal"`
			TotalBiaya   float64 `json:"total_biaya"`
			Keterangan   string  `json:"keterangan"`
			IsLunas      bool    `json:"is_lunas"`
			TanggalLunas *string `json:"tanggal_lunas"`
			Details      []struct {
				BahanID         uint    `json:"bahan_id"`
				Qty             float64 `json:"qty"`
				HargaBeliSatuan float64 `json:"harga_beli_satuan"`
				Subtotal        float64 `json:"subtotal"`
				Bahan           struct {
					NamaBahan string `json:"nama_bahan"`
					Satuan    string `json:"satuan"`
				} `json:"bahan"`
			} `json:"details"`
		}
		_ = json.Unmarshal(resp.Body, &list)

		var rows []dataRow
		for _, p := range list {
			tgl := normalizeDateOnly(p.Tanggal)
			tglLunas := ""
			if p.TanggalLunas != nil {
				tglLunas = normalizeDateOnly(*p.TanggalLunas)
			}
			umur := 0
			if !p.IsLunas {
				umur = calcAge(tgl)
			}
			if sourceName == "pembelian" {
				rows = append(rows, dataRow{
					"id":            float64(p.ID),
					"tanggal":       tgl,
					"total_biaya":   p.TotalBiaya,
					"keterangan":    p.Keterangan,
					"is_lunas":      p.IsLunas,
					"tanggal_lunas": tglLunas,
					"umur_hari":     float64(umur),
					"jumlah_item":   float64(len(p.Details)),
				})
			} else {
				for _, d := range p.Details {
					rows = append(rows, dataRow{
						"pembelian_id":      float64(p.ID),
						"tanggal":           tgl,
						"is_lunas":          p.IsLunas,
						"keterangan":        p.Keterangan,
						"bahan_id":          float64(d.BahanID),
						"nama_bahan":        d.Bahan.NamaBahan,
						"satuan":            d.Bahan.Satuan,
						"qty":               d.Qty,
						"harga_beli_satuan": d.HargaBeliSatuan,
						"subtotal":          d.Subtotal,
					})
				}
			}
		}
		return &fetchedSource{Rows: rows}, 200, nil

	case "bahan", "konversi_satuan":
		resp, err := callReadOnlyGET(ctx, "/api/bahan", uc.Token)
		if err != nil {
			return nil, 500, err
		}
		if resp.StatusCode != 200 {
			return nil, resp.StatusCode, fmt.Errorf("%s", extractAPIError(resp))
		}
		var list []RefBahan
		_ = json.Unmarshal(resp.Body, &list)
		var rows []dataRow
		if sourceName == "bahan" {
			for _, b := range list {
				menipis := b.BatasMinimum > 0 && b.Stok <= b.BatasMinimum
				rows = append(rows, dataRow{
					"id":               float64(b.ID),
					"nama_bahan":       b.NamaBahan,
					"satuan":           b.Satuan,
					"satuan_terpilih":  b.SatuanTerpilih,
					"stok":             b.Stok,
					"batas_minimum":    b.BatasMinimum,
					"harga_saat_ini":   b.HargaSaatIni,
					"nilai_persediaan": b.Stok * b.HargaSaatIni,
					"selisih_minimum":  b.Stok - b.BatasMinimum,
					"menipis":          menipis,
					"stok_habis":       b.Stok <= 0,
				})
			}
		} else {
			for _, b := range list {
				for _, k := range b.Konversi {
					stokSat := 0.0
					if k.NilaiKonversi > 0 {
						stokSat = b.Stok / k.NilaiKonversi
					}
					rows = append(rows, dataRow{
						"id":                        float64(k.ID),
						"bahan_id":                  float64(b.ID),
						"nama_bahan":                b.NamaBahan,
						"satuan_dasar":              b.Satuan,
						"nama_satuan":               k.NamaSatuan,
						"nilai_konversi":            k.NilaiKonversi,
						"harga_per_satuan_konversi": b.HargaSaatIni * k.NilaiKonversi,
						"stok_dalam_satuan":         stokSat,
					})
				}
			}
		}
		return &fetchedSource{Rows: rows}, 200, nil

	case "produksi_masak", "produksi_matang", "barang_rusak":
		return fetchPerDayInventorySource(ctx, uc, sourceName, start, end)

	case "pecah_barang":
		path := "/api/inventory/pecah-barang"
		if start != "" && end != "" {
			path += fmt.Sprintf("?start_date=%s&end_date=%s", url.QueryEscape(start), url.QueryEscape(end))
		}
		resp, err := callReadOnlyGET(ctx, path, uc.Token)
		if err != nil {
			return nil, 500, err
		}
		if resp.StatusCode != 200 {
			return nil, resp.StatusCode, fmt.Errorf("%s", extractAPIError(resp))
		}
		var list []struct {
			ID          uint    `json:"ID"`
			Tanggal     string  `json:"tanggal"`
			BahanAsalID uint    `json:"bahan_asal_id"`
			QtyAsal     float64 `json:"qty_asal"`
			Keterangan  string  `json:"keterangan"`
			BahanAsal   struct {
				NamaBahan string `json:"nama_bahan"`
			} `json:"bahan_asal"`
			Details []struct {
				BahanHasilID uint    `json:"bahan_hasil_id"`
				QtyHasil     float64 `json:"qty_hasil"`
				BahanHasil   struct {
					NamaBahan string `json:"nama_bahan"`
				} `json:"bahan_hasil"`
			} `json:"details"`
		}
		_ = json.Unmarshal(resp.Body, &list)
		var rows []dataRow
		for _, k := range list {
			tgl := normalizeDateOnly(k.Tanggal)
			if len(k.Details) == 0 {
				rows = append(rows, dataRow{
					"id":               float64(k.ID),
					"tanggal":          tgl,
					"bahan_asal_id":    float64(k.BahanAsalID),
					"nama_bahan_asal":  k.BahanAsal.NamaBahan,
					"qty_asal":         k.QtyAsal,
					"bahan_hasil_id":   0.0,
					"nama_bahan_hasil": "",
					"qty_hasil":        0.0,
					"keterangan":       k.Keterangan,
				})
				continue
			}
			for _, d := range k.Details {
				rows = append(rows, dataRow{
					"id":               float64(k.ID),
					"tanggal":          tgl,
					"bahan_asal_id":    float64(k.BahanAsalID),
					"nama_bahan_asal":  k.BahanAsal.NamaBahan,
					"qty_asal":         k.QtyAsal,
					"bahan_hasil_id":   float64(d.BahanHasilID),
					"nama_bahan_hasil": d.BahanHasil.NamaBahan,
					"qty_hasil":        d.QtyHasil,
					"keterangan":       k.Keterangan,
				})
			}
		}
		return &fetchedSource{Rows: rows}, 200, nil

	case "opname":
		path := "/api/opname"
		if start != "" && end != "" {
			path += fmt.Sprintf("?start=%s&end=%s", url.QueryEscape(start), url.QueryEscape(end))
		}
		resp, err := callReadOnlyGET(ctx, path, uc.Token)
		if err != nil {
			return nil, 500, err
		}
		if resp.StatusCode != 200 {
			return nil, resp.StatusCode, fmt.Errorf("%s", extractAPIError(resp))
		}
		var list []struct {
			ID         uint    `json:"ID"`
			Tanggal    string  `json:"tanggal"`
			BahanID    uint    `json:"bahan_id"`
			StokSistem float64 `json:"stok_sistem"`
			StokFisik  float64 `json:"stok_fisik"`
			Selisih    float64 `json:"selisih"`
			Keterangan string  `json:"keterangan"`
			Bahan      struct {
				NamaBahan string `json:"nama_bahan"`
				Satuan    string `json:"satuan"`
			} `json:"bahan"`
		}
		_ = json.Unmarshal(resp.Body, &list)
		rows := make([]dataRow, 0, len(list))
		for _, o := range list {
			rows = append(rows, dataRow{
				"id":          float64(o.ID),
				"tanggal":     normalizeDateOnly(o.Tanggal),
				"bahan_id":    float64(o.BahanID),
				"nama_bahan":  o.Bahan.NamaBahan,
				"satuan":      o.Bahan.Satuan,
				"stok_sistem": o.StokSistem,
				"stok_fisik":  o.StokFisik,
				"selisih":     o.Selisih,
				"keterangan":  o.Keterangan,
			})
		}
		return &fetchedSource{Rows: rows}, 200, nil

	case "resep":
		respR, err := callReadOnlyGET(ctx, "/api/resep", uc.Token)
		if err != nil {
			return nil, 500, err
		}
		if respR.StatusCode != 200 {
			return nil, respR.StatusCode, fmt.Errorf("%s", extractAPIError(respR))
		}
		var reseps []struct {
			ID            uint    `json:"ID"`
			NamaResep     string  `json:"nama_resep"`
			TargetGramasi float64 `json:"target_gramasi"`
			BahanDetail   []struct {
				BahanID   uint    `json:"bahan_id"`
				Kebutuhan float64 `json:"kebutuhan"`
				Bahan     struct {
					NamaBahan string  `json:"nama_bahan"`
					Satuan    string  `json:"satuan"`
					Stok      float64 `json:"stok"`
				} `json:"bahan"`
			} `json:"bahan_detail"`
		}
		_ = json.Unmarshal(respR.Body, &reseps)

		// Perbarui stok terbaru dari /api/bahan (jika tersedia)
		stokByID := map[uint]float64{}
		if respB, errB := callReadOnlyGET(ctx, "/api/bahan", uc.Token); errB == nil && respB.StatusCode == 200 {
			var bs []RefBahan
			_ = json.Unmarshal(respB.Body, &bs)
			for _, b := range bs {
				stokByID[b.ID] = b.Stok
			}
		}

		var rows []dataRow
		for _, r := range reseps {
			for _, bd := range r.BahanDetail {
				stok := bd.Bahan.Stok
				if s, ok := stokByID[bd.BahanID]; ok {
					stok = s
				}
				cukup := 0.0
				if bd.Kebutuhan > 0 && stok > 0 {
					cukup = math.Floor(stok / bd.Kebutuhan)
				}
				rows = append(rows, dataRow{
					"resep_id":       float64(r.ID),
					"nama_resep":     r.NamaResep,
					"target_gramasi": r.TargetGramasi,
					"bahan_id":       float64(bd.BahanID),
					"nama_bahan":     bd.Bahan.NamaBahan,
					"satuan":         bd.Bahan.Satuan,
					"kebutuhan":      bd.Kebutuhan,
					"stok_bahan":     stok,
					"cukup_batch":    cukup,
				})
			}
		}
		return &fetchedSource{Rows: rows}, 200, nil

	case "kemasan", "barang":
		resp, err := callReadOnlyGET(ctx, "/api/barangs", uc.Token)
		if err != nil {
			return nil, 500, err
		}
		if resp.StatusCode != 200 {
			return nil, resp.StatusCode, fmt.Errorf("%s", extractAPIError(resp))
		}
		var list []struct {
			ID              uint    `json:"ID"`
			NamaBarang      string  `json:"NamaBarang"`
			HargaDefault    float64 `json:"HargaDefault"`
			ResepID         *uint   `json:"resep_id"`
			MetodeKonversi  string  `json:"metode_konversi"`
			KebutuhanAdonan float64 `json:"kebutuhan_adonan"`
			MasaSimpan      int     `json:"masa_simpan"`
			KemasanDetail   []struct {
				BahanID   uint    `json:"bahan_id"`
				Kebutuhan float64 `json:"kebutuhan"`
				Bahan     struct {
					NamaBahan string  `json:"nama_bahan"`
					Satuan    string  `json:"satuan"`
					Stok      float64 `json:"stok"`
				} `json:"bahan"`
			} `json:"kemasan_detail"`
		}
		_ = json.Unmarshal(resp.Body, &list)
		var rows []dataRow
		if sourceName == "barang" {
			for _, br := range list {
				var rid float64
				if br.ResepID != nil {
					rid = float64(*br.ResepID)
				}
				rows = append(rows, dataRow{
					"id":               float64(br.ID),
					"nama_barang":      br.NamaBarang,
					"harga_default":    br.HargaDefault,
					"resep_id":         rid,
					"metode_konversi":  br.MetodeKonversi,
					"kebutuhan_adonan": br.KebutuhanAdonan,
					"masa_simpan":      float64(br.MasaSimpan),
				})
			}
		} else {
			for _, br := range list {
				for _, k := range br.KemasanDetail {
					rows = append(rows, dataRow{
						"barang_id":   float64(br.ID),
						"nama_barang": br.NamaBarang,
						"bahan_id":    float64(k.BahanID),
						"nama_bahan":  k.Bahan.NamaBahan,
						"satuan":      k.Bahan.Satuan,
						"kebutuhan":   k.Kebutuhan,
						"stok_bahan":  k.Bahan.Stok,
					})
				}
			}
		}
		return &fetchedSource{Rows: rows}, 200, nil

	case "komposit":
		resp, err := callReadOnlyGET(ctx, "/api/komposit", uc.Token)
		if err != nil {
			return nil, 500, err
		}
		if resp.StatusCode != 200 {
			return nil, resp.StatusCode, fmt.Errorf("%s", extractAPIError(resp))
		}
		var list []struct {
			ID           uint   `json:"id"`
			NamaKomposit string `json:"nama_komposit"`
			Details      []struct {
				BahanID uint    `json:"bahan_id"`
				Rasio   float64 `json:"rasio"`
				Bahan   struct {
					NamaBahan string `json:"nama_bahan"`
					Satuan    string `json:"satuan"`
				} `json:"bahan"`
			} `json:"details"`
		}
		_ = json.Unmarshal(resp.Body, &list)
		var rows []dataRow
		for _, k := range list {
			for _, d := range k.Details {
				rows = append(rows, dataRow{
					"komposit_id":   float64(k.ID),
					"nama_komposit": k.NamaKomposit,
					"bahan_id":      float64(d.BahanID),
					"nama_bahan":    d.Bahan.NamaBahan,
					"satuan":        d.Bahan.Satuan,
					"rasio":         d.Rasio,
				})
			}
		}
		return &fetchedSource{Rows: rows}, 200, nil

	case "kunjungan_toko":
		respT, err := callReadOnlyGET(ctx, "/api/tokos", uc.Token)
		if err != nil {
			return nil, 500, err
		}
		if respT.StatusCode != 200 {
			return nil, respT.StatusCode, fmt.Errorf("%s", extractAPIError(respT))
		}
		var tokos []RefToko
		_ = json.Unmarshal(respT.Body, &tokos)
		var rows []dataRow
		for _, tk := range tokos {
			respK, errK := callReadOnlyGET(ctx, fmt.Sprintf("/api/sales/kunjungan/%d", tk.ID), uc.Token)
			if errK != nil {
				continue
			}
			if respK.StatusCode == 403 {
				return nil, 403, fmt.Errorf("%s", extractAPIError(respK))
			}
			if respK.StatusCode != 200 {
				continue
			}
			var notas []struct {
				ID           uint    `json:"ID"`
				NoNota       string  `json:"NoNota"`
				TanggalKirim string  `json:"TanggalKirim"`
				TotalBayar   float64 `json:"TotalBayar"`
				Status       string  `json:"Status"`
				IsLunas      bool    `json:"is_lunas"`
			}
			_ = json.Unmarshal(respK.Body, &notas)
			for _, n := range notas {
				rows = append(rows, dataRow{
					"toko_id":       float64(tk.ID),
					"nama_toko":     tk.NamaToko,
					"nota_id":       float64(n.ID),
					"no_nota":       n.NoNota,
					"tanggal_kirim": normalizeDateOnly(n.TanggalKirim),
					"total_bayar":   n.TotalBayar,
					"status":        strings.ToUpper(n.Status),
					"is_lunas":      n.IsLunas,
				})
			}
		}
		return &fetchedSource{Rows: rows}, 200, nil

	case "rangkuman", "rangkuman_toko", "rangkuman_barang":
		if start == "" || end == "" {
			return nil, 400, errPerluPeriode
		}
		path := fmt.Sprintf("/api/rangkuman?start=%s&end=%s", url.QueryEscape(start), url.QueryEscape(end))
		resp, err := callReadOnlyGET(ctx, path, uc.Token)
		if err != nil {
			return nil, 500, err
		}
		if resp.StatusCode != 200 {
			return nil, resp.StatusCode, fmt.Errorf("%s", extractAPIError(resp))
		}
		var data struct {
			Kirim      float64 `json:"kirim"`
			Retur      float64 `json:"retur"`
			Diskon     float64 `json:"diskon"`
			Pendapatan float64 `json:"pendapatan"`
			Persentase float64 `json:"persentase"`
			PerToko    []struct {
				ID         uint    `json:"id"`
				Nama       string  `json:"nama"`
				Kirim      float64 `json:"kirim"`
				Retur      float64 `json:"retur"`
				Diskon     float64 `json:"diskon"`
				Pendapatan float64 `json:"pendapatan"`
				Persentase float64 `json:"persentase"`
			} `json:"perToko"`
			PerBarang []struct {
				Nama       string  `json:"nama"`
				QtyKirim   float64 `json:"qty_kirim"`
				QtyRetur   float64 `json:"qty_retur"`
				QtyLaku    float64 `json:"qty_laku"`
				Persentase float64 `json:"persentase"`
			} `json:"perBarang"`
		}
		_ = json.Unmarshal(resp.Body, &data)

		if sourceName == "rangkuman" {
			var rows []dataRow
			if data.Kirim != 0 || data.Retur != 0 || data.Diskon != 0 || data.Pendapatan != 0 {
				rows = append(rows, dataRow{
					"kirim":            data.Kirim,
					"retur":            data.Retur,
					"diskon":           data.Diskon,
					"pendapatan":       data.Pendapatan,
					"persentase_retur": data.Persentase,
				})
			}
			return &fetchedSource{Rows: rows, Meta: map[string]interface{}{"per_toko": len(data.PerToko), "per_barang": len(data.PerBarang)}}, 200, nil
		}
		if sourceName == "rangkuman_toko" {
			var rows []dataRow
			for _, t := range data.PerToko {
				if t.Kirim == 0 && t.Retur == 0 && t.Diskon == 0 && t.Pendapatan == 0 {
					continue
				}
				rows = append(rows, dataRow{
					"toko_id":          float64(t.ID),
					"nama_toko":        t.Nama,
					"kirim":            t.Kirim,
					"retur":            t.Retur,
					"diskon":           t.Diskon,
					"pendapatan":       t.Pendapatan,
					"persentase_retur": t.Persentase,
				})
			}
			return &fetchedSource{Rows: rows}, 200, nil
		}
		var rows []dataRow
		for _, b := range data.PerBarang {
			rows = append(rows, dataRow{
				"nama_barang":      b.Nama,
				"qty_kirim":        b.QtyKirim,
				"qty_retur":        b.QtyRetur,
				"qty_laku":         b.QtyLaku,
				"persentase_retur": b.Persentase,
			})
		}
		return &fetchedSource{Rows: rows}, 200, nil

	case "rangkuman_pesanan":
		if start == "" || end == "" {
			return nil, 400, errPerluPeriode
		}
		path := fmt.Sprintf("/api/pesanan/rangkuman-bulanan?start=%s&end=%s", url.QueryEscape(start), url.QueryEscape(end))
		resp, err := callReadOnlyGET(ctx, path, uc.Token)
		if err != nil {
			return nil, 500, err
		}
		if resp.StatusCode != 200 {
			return nil, resp.StatusCode, fmt.Errorf("%s", extractAPIError(resp))
		}
		var data struct {
			TotalPendapatan float64 `json:"total_pendapatan"`
			TotalPesanan    int     `json:"total_pesanan"`
			TotalDiskon     float64 `json:"total_diskon"`
			PerTitik        []struct {
				NamaTitik  string  `json:"nama_titik"`
				Pendapatan float64 `json:"pendapatan"`
				Diskon     float64 `json:"diskon"`
				TotalNota  int     `json:"total_nota"`
			} `json:"per_titik"`
		}
		_ = json.Unmarshal(resp.Body, &data)
		var rows []dataRow
		for _, t := range data.PerTitik {
			rows = append(rows, dataRow{
				"nama_titik":       t.NamaTitik,
				"pendapatan":       t.Pendapatan,
				"diskon":           t.Diskon,
				"total_nota":       float64(t.TotalNota),
				"total_pendapatan": data.TotalPendapatan,
				"total_pesanan":    float64(data.TotalPesanan),
				"total_diskon":     data.TotalDiskon,
			})
		}
		return &fetchedSource{
			Rows: rows,
			Meta: map[string]interface{}{
				"total_pendapatan": data.TotalPendapatan,
				"total_pesanan":    float64(data.TotalPesanan),
				"total_diskon":     data.TotalDiskon,
			},
		}, 200, nil

	case "aset":
		targetDate := refDate
		if end != "" {
			targetDate = end
		}
		startPrive := start
		path := "/api/aset/live?date=" + url.QueryEscape(targetDate)
		if startPrive != "" {
			path += "&start_date=" + url.QueryEscape(startPrive)
		}
		resp, err := callReadOnlyGET(ctx, path, uc.Token)
		if err != nil {
			return nil, 500, err
		}
		if resp.StatusCode != 200 {
			return nil, resp.StatusCode, fmt.Errorf("%s", extractAPIError(resp))
		}
		var data struct {
			TanggalAnalisis string  `json:"tanggal_analisis"`
			AwalPrive       string  `json:"awal_prive"`
			PriveBulanIni   float64 `json:"prive_bulan_ini"`
			Live            struct {
				TotalKas        float64 `json:"total_kas"`
				TotalPiutang    float64 `json:"total_piutang"`
				PiutangReguler  float64 `json:"piutang_reguler"`
				PiutangPesanan  float64 `json:"piutang_pesanan"`
				TotalPersediaan float64 `json:"total_persediaan"`
				TotalHutang     float64 `json:"total_hutang"`
				AsetBersih      float64 `json:"aset_bersih"`
			} `json:"live"`
			BulanLalu struct {
				AsetBersih float64 `json:"aset_bersih"`
			} `json:"bulan_lalu"`
		}
		_ = json.Unmarshal(resp.Body, &data)
		row := dataRow{
			"tanggal_analisis": normalizeDateOnly(data.TanggalAnalisis),
			"total_kas":        data.Live.TotalKas,
			"total_piutang":    data.Live.TotalPiutang,
			"piutang_reguler":  data.Live.PiutangReguler,
			"piutang_pesanan":  data.Live.PiutangPesanan,
			"total_persediaan": data.Live.TotalPersediaan,
			"total_hutang":     data.Live.TotalHutang,
			"aset_bersih":      data.Live.AsetBersih,
		}
		// Prive, pertumbuhan, dan laba riil hanya bila tanggal mulainya dari pengguna.
		if startPrive != "" {
			pertumbuhan := data.Live.AsetBersih - data.BulanLalu.AsetBersih
			row["awal_prive"] = normalizeDateOnly(data.AwalPrive)
			row["prive_bulan_ini"] = data.PriveBulanIni
			row["aset_bulan_lalu"] = data.BulanLalu.AsetBersih
			row["pertumbuhan_aset"] = pertumbuhan
			row["laba_rugi_riil"] = pertumbuhan + data.PriveBulanIni
		}
		rows := []dataRow{row}
		note := ""
		if normalizeDateOnly(targetDate) < TodayWIB() {
			note = "Nilai persediaan pada analisis aset live dihitung dari stok bahan sekarang."
		}
		return &fetchedSource{Rows: rows, Note: note}, 200, nil

	case "aset_rincian":
		targetDate := refDate
		if end != "" {
			targetDate = end
		}
		path := "/api/aset/rincian?date=" + url.QueryEscape(targetDate)
		resp, err := callReadOnlyGET(ctx, path, uc.Token)
		if err != nil {
			return nil, 500, err
		}
		if resp.StatusCode != 200 {
			return nil, resp.StatusCode, fmt.Errorf("%s", extractAPIError(resp))
		}
		var data struct {
			Piutang []struct {
				Jenis        string  `json:"jenis"`
				NoNota       string  `json:"no_nota"`
				Mitra        string  `json:"mitra"`
				Tanggal      string  `json:"tanggal"`
				TanggalLunas string  `json:"tanggal_lunas"`
				Nominal      float64 `json:"nominal"`
			} `json:"piutang"`
			Hutang []struct {
				Jenis        string  `json:"jenis"`
				NoNota       string  `json:"no_nota"`
				Mitra        string  `json:"mitra"`
				Tanggal      string  `json:"tanggal"`
				TanggalLunas string  `json:"tanggal_lunas"`
				Nominal      float64 `json:"nominal"`
			} `json:"hutang"`
		}
		_ = json.Unmarshal(resp.Body, &data)
		var rows []dataRow
		for _, p := range data.Piutang {
			tgl := normalizeDateOnly(p.Tanggal)
			rows = append(rows, dataRow{
				"tipe":          "PIUTANG",
				"jenis":         strings.ToUpper(p.Jenis),
				"no_nota":       p.NoNota,
				"mitra":         p.Mitra,
				"tanggal":       tgl,
				"tanggal_lunas": normalizeDateOnly(p.TanggalLunas),
				"nominal":       p.Nominal,
				"umur_hari":     float64(calcAge(tgl)),
			})
		}
		for _, h := range data.Hutang {
			tgl := normalizeDateOnly(h.Tanggal)
			rows = append(rows, dataRow{
				"tipe":          "HUTANG",
				"jenis":         strings.ToUpper(h.Jenis),
				"no_nota":       h.NoNota,
				"mitra":         h.Mitra,
				"tanggal":       tgl,
				"tanggal_lunas": normalizeDateOnly(h.TanggalLunas),
				"nominal":       h.Nominal,
				"umur_hari":     float64(calcAge(tgl)),
			})
		}
		return &fetchedSource{Rows: rows}, 200, nil

	case "aset_riwayat":
		path := "/api/aset/riwayat"
		if start != "" && end != "" {
			path += fmt.Sprintf("?start_date=%s&end_date=%s", url.QueryEscape(start), url.QueryEscape(end))
		}
		resp, err := callReadOnlyGET(ctx, path, uc.Token)
		if err != nil {
			return nil, 500, err
		}
		if resp.StatusCode != 200 {
			return nil, resp.StatusCode, fmt.Errorf("%s", extractAPIError(resp))
		}
		var list []struct {
			Bulan           string  `json:"bulan"`
			TotalKas        float64 `json:"total_kas"`
			TotalPiutang    float64 `json:"total_piutang"`
			TotalPersediaan float64 `json:"total_persediaan"`
			TotalHutang     float64 `json:"total_hutang"`
			AsetBersih      float64 `json:"aset_bersih"`
		}
		_ = json.Unmarshal(resp.Body, &list)
		rows := make([]dataRow, 0, len(list))
		for _, s := range list {
			rows = append(rows, dataRow{
				"bulan":            normalizeDateOnly(s.Bulan),
				"total_kas":        s.TotalKas,
				"total_piutang":    s.TotalPiutang,
				"total_persediaan": s.TotalPersediaan,
				"total_hutang":     s.TotalHutang,
				"aset_bersih":      s.AsetBersih,
			})
		}
		return &fetchedSource{Rows: rows}, 200, nil

	case "toko":
		resp, err := callReadOnlyGET(ctx, "/api/tokos", uc.Token)
		if err != nil {
			return nil, 500, err
		}
		if resp.StatusCode != 200 {
			return nil, resp.StatusCode, fmt.Errorf("%s", extractAPIError(resp))
		}
		var list []RefToko
		_ = json.Unmarshal(resp.Body, &list)
		rows := make([]dataRow, 0, len(list))
		for _, t := range list {
			rows = append(rows, dataRow{
				"id":                  float64(t.ID),
				"nama_toko":           t.NamaToko,
				"alamat":              t.Alamat,
				"no_telp":             t.NoTelp,
				"is_harian":           t.IsHarian,
				"siklus_dua":          t.SiklusDua,
				"siklus_kamis_senin":  t.SiklusKamisSenin,
				"siklus_jumat_selasa": t.SiklusJumatSelasa,
				"siklus_sabtu_rabu":   t.SiklusSabtuRabu,
			})
		}
		return &fetchedSource{Rows: rows}, 200, nil
	}

	return nil, 400, fmt.Errorf("sumber '%s' belum didukung", sourceName)
}

func fetchPerDayInventorySource(ctx context.Context, uc UserContext, sourceName, start, end string) (*fetchedSource, int, error) {
	if start == "" || end == "" {
		return nil, 400, errPerluPeriode
	}
	sT, err1 := time.Parse("2006-01-02", normalizeDateOnly(start))
	eT, err2 := time.Parse("2006-01-02", normalizeDateOnly(end))
	if err1 != nil || err2 != nil || eT.Before(sT) {
		return &fetchedSource{}, 200, nil
	}

	var dates []string
	note := ""
	for d := sT; !d.After(eT); d = d.AddDate(0, 0, 1) {
		dates = append(dates, d.Format("2006-01-02"))
		if len(dates) >= 95 {
			note = "Rentang produksi/barang rusak per hari dibatasi maksimal 95 hari."
			break
		}
	}

	basePath := "/api/produksi/masak"
	if sourceName == "produksi_matang" {
		basePath = "/api/produksi/matang"
	} else if sourceName == "barang_rusak" {
		basePath = "/api/inventory/rusak"
	}

	type dayResult struct {
		rows       []dataRow
		statusCode int
		err        error
	}
	results := make([]dayResult, len(dates))
	sem := make(chan struct{}, 5)
	var wg sync.WaitGroup

	for idx, day := range dates {
		wg.Add(1)
		go func(i int, tgl string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			resp, err := callReadOnlyGET(ctx, basePath+"?tanggal="+url.QueryEscape(tgl), uc.Token)
			if err != nil {
				results[i] = dayResult{statusCode: 500, err: err}
				return
			}
			if resp.StatusCode != 200 {
				results[i] = dayResult{statusCode: resp.StatusCode, err: fmt.Errorf("%s", extractAPIError(resp))}
				return
			}
			var rows []dataRow
			switch sourceName {
			case "produksi_masak":
				var list []struct {
					ID          uint    `json:"ID"`
					Tanggal     string  `json:"tanggal"`
					ResepID     uint    `json:"resep_id"`
					JumlahBatch float64 `json:"jumlah_batch"`
					TotalAdonan float64 `json:"total_adonan"`
					Resep       struct {
						NamaResep string `json:"nama_resep"`
					} `json:"resep"`
				}
				_ = json.Unmarshal(resp.Body, &list)
				for _, m := range list {
					rows = append(rows, dataRow{
						"id":           float64(m.ID),
						"tanggal":      normalizeDateOnly(m.Tanggal),
						"resep_id":     float64(m.ResepID),
						"nama_resep":   m.Resep.NamaResep,
						"jumlah_batch": m.JumlahBatch,
						"total_adonan": m.TotalAdonan,
					})
				}
			case "produksi_matang":
				var list []struct {
					ID        uint    `json:"ID"`
					Tanggal   string  `json:"tanggal"`
					BarangID  uint    `json:"barang_id"`
					QtyMatang float64 `json:"qty_matang"`
					Barang    struct {
						NamaBarang string `json:"NamaBarang"`
					} `json:"barang"`
				}
				_ = json.Unmarshal(resp.Body, &list)
				for _, m := range list {
					rows = append(rows, dataRow{
						"id":          float64(m.ID),
						"tanggal":     normalizeDateOnly(m.Tanggal),
						"barang_id":   float64(m.BarangID),
						"nama_barang": m.Barang.NamaBarang,
						"qty_matang":  m.QtyMatang,
					})
				}
			case "barang_rusak":
				var list []struct {
					ID         uint    `json:"ID"`
					Tanggal    string  `json:"tanggal"`
					BarangID   uint    `json:"barang_id"`
					Qty        float64 `json:"qty"`
					Keterangan string  `json:"keterangan"`
					Barang     struct {
						NamaBarang string `json:"NamaBarang"`
					} `json:"barang"`
				}
				_ = json.Unmarshal(resp.Body, &list)
				for _, m := range list {
					rows = append(rows, dataRow{
						"id":          float64(m.ID),
						"tanggal":     normalizeDateOnly(m.Tanggal),
						"barang_id":   float64(m.BarangID),
						"nama_barang": m.Barang.NamaBarang,
						"qty":         m.Qty,
						"keterangan":  m.Keterangan,
					})
				}
			}
			results[i] = dayResult{rows: rows, statusCode: 200}
		}(idx, day)
	}
	wg.Wait()

	var allRows []dataRow
	for _, r := range results {
		if r.statusCode == 403 {
			return nil, 403, r.err
		}
		if r.err != nil {
			continue
		}
		allRows = append(allRows, r.rows...)
	}
	return &fetchedSource{Rows: allRows, Note: note}, 200, nil
}

func calcReturnPct(retur, kirim float64) float64 {
	if kirim > 0 {
		return (retur / kirim) * 100
	}
	if retur > 0 {
		return 100
	}
	return 0
}

// =============================================================================
// MESIN SARINGAN (FILTER)
// =============================================================================

func applyFilters(rows []dataRow, filters []TanyaFilter, sourceName string) []dataRow {
	if len(filters) == 0 {
		return rows
	}
	var out []dataRow
	for _, r := range rows {
		okAll := true
		for _, f := range filters {
			if f.Sumber != "" && sourceName != "" && f.Sumber != sourceName {
				continue
			}
			val, exists := r[f.Field]
			if !exists {
				continue
			}
			if !matchFilterCondition(val, f.Op, f.Nilai) {
				okAll = false
				break
			}
		}
		if okAll {
			out = append(out, r)
		}
	}
	return out
}

func matchFilterCondition(rowVal interface{}, op string, target interface{}) bool {
	// Boolean comparison
	if rb, ok := rowVal.(bool); ok {
		tb, okT := toBool(target)
		if !okT {
			return false
		}
		if op == "!=" {
			return rb != tb
		}
		return rb == tb
	}

	// Numeric comparison
	if rf, ok := toFloat(rowVal); ok {
		if op == "in" {
			if list, okL := target.([]interface{}); okL {
				for _, item := range list {
					if tf, okT := toFloat(item); okT && math.Abs(rf-tf) < 1e-6 {
						return true
					}
				}
				return false
			}
		}
		if tf, okT := toFloat(target); okT {
			switch op {
			case "=":
				return math.Abs(rf-tf) < 1e-6
			case "!=":
				return math.Abs(rf-tf) >= 1e-6
			case ">":
				return rf > tf
			case ">=":
				return rf >= tf
			case "<":
				return rf < tf
			case "<=":
				return rf <= tf
			}
		}
	}

	// String / Date comparison
	rs := strings.ToLower(strings.TrimSpace(fmt.Sprintf("%v", rowVal)))
	if op == "in" {
		if list, okL := target.([]interface{}); okL {
			for _, item := range list {
				if rs == strings.ToLower(strings.TrimSpace(fmt.Sprintf("%v", item))) {
					return true
				}
			}
			return false
		}
	}
	ts := strings.ToLower(strings.TrimSpace(fmt.Sprintf("%v", target)))
	switch op {
	case "=":
		return rs == ts
	case "!=":
		return rs != ts
	case "mengandung":
		return strings.Contains(rs, ts)
	case ">":
		return rs > ts
	case ">=":
		return rs >= ts
	case "<":
		return rs < ts
	case "<=":
		return rs <= ts
	}
	return false
}

func toFloat(v interface{}) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case uint:
		return float64(x), true
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(x), 64); err == nil {
			return f, true
		}
	}
	return 0, false
}

func toBool(v interface{}) (bool, bool) {
	switch x := v.(type) {
	case bool:
		return x, true
	case string:
		l := strings.ToLower(strings.TrimSpace(x))
		if l == "true" || l == "ya" || l == "1" || l == "lunas" {
			return true, true
		}
		if l == "false" || l == "tidak" || l == "0" || l == "belum" {
			return false, true
		}
	}
	return false, false
}

func rowString(r dataRow, key string) string {
	v, ok := r[key]
	if !ok || v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprintf("%v", v))
}

func rowFloat(r dataRow, key string) float64 {
	f, _ := toFloat(r[key])
	return f
}

func hasExplicitBatalFilter(plan *TanyaDataPlan) bool {
	if plan.SertakanBatal {
		return true
	}
	for _, f := range plan.Saringan {
		if f.Field == "status" {
			s := strings.ToUpper(fmt.Sprintf("%v", f.Nilai))
			if strings.Contains(s, "BATAL") {
				return true
			}
		}
	}
	return false
}

// =============================================================================
// MODE 1: STOK CUKUP BERAPA BATCH (RESEP + BAHAN)
// =============================================================================

func executeModeStokBatch(ctx context.Context, uc UserContext, plan *TanyaDataPlan, res *TanyaResult) (*TanyaResult, int) {
	fs, code, err := fetchCatalogSource(ctx, uc, "resep", "", "", plan.Date, false)
	if err != nil {
		res.Kosong = true
		res.Catatan = append(res.Catatan, "Gagal mengambil data resep/bahan: "+err.Error())
		return res, code
	}
	rows := applyFilters(fs.Rows, plan.Saringan, "resep")
	if plan.ResepNama != "" {
		q := strings.ToLower(strings.TrimSpace(plan.ResepNama))
		var filtered []dataRow
		for _, r := range rows {
			if strings.ToLower(strings.TrimSpace(rowString(r, "nama_resep"))) == q {
				filtered = append(filtered, r)
			}
		}
		rows = filtered
	}
	if len(rows) == 0 {
		res.Kosong = true
		return res, 200
	}

	type ingInfo struct {
		nama      string
		satuan    string
		kebutuhan float64
		stok      float64
		batch     float64
	}
	byResep := map[string][]ingInfo{}
	resepOrder := []string{}
	for _, r := range rows {
		rn := rowString(r, "nama_resep")
		if _, ok := byResep[rn]; !ok {
			resepOrder = append(resepOrder, rn)
		}
		byResep[rn] = append(byResep[rn], ingInfo{
			nama:      rowString(r, "nama_bahan"),
			satuan:    rowString(r, "satuan"),
			kebutuhan: rowFloat(r, "kebutuhan"),
			stok:      rowFloat(r, "stok_bahan"),
			batch:     rowFloat(r, "cukup_batch"),
		})
	}
	sort.Strings(resepOrder)

	for idx, rn := range resepOrder {
		ings := byResep[rn]
		minBatch := math.MaxFloat64
		pembatas := ""
		var parts []string
		for _, ing := range ings {
			if ing.kebutuhan <= 0 {
				continue
			}
			if ing.batch < minBatch {
				minBatch = ing.batch
				pembatas = ing.nama
			}
			res.AddAllowedEntity(ing.nama)
			res.AddAllowedNumber(ing.stok)
			res.AddAllowedNumber(ing.kebutuhan)
			res.AddAllowedNumber(ing.batch)
			parts = append(parts, fmt.Sprintf("%s: stok %s %s / %s %s = %s batch",
				ing.nama, FormatAngka(ing.stok), ing.satuan, FormatAngka(ing.kebutuhan), ing.satuan, FormatAngka(ing.batch)))
		}
		if minBatch == math.MaxFloat64 {
			minBatch = 0
		}
		res.AddAllowedEntity(rn)
		res.AddAllowedNumber(minBatch)
		res.Ringkasan = append(res.Ringkasan, TanyaKV{
			Label:   rn,
			Nilai:   minBatch,
			IsAngka: true,
			Jenis:   "batch",
			Teks:    fmt.Sprintf("cukup untuk %s batch (bahan pembatas: %s)", FormatAngka(minBatch), pembatas),
		})
		res.Baris = append(res.Baris, TanyaResultRow{
			Peringkat: idx + 1,
			Label:     rn,
			Nilai:     map[string]float64{"cukup_batch": minBatch},
			Display:   fmt.Sprintf("%s: %s batch (pembatas: %s) — %s", rn, FormatAngka(minBatch), pembatas, strings.Join(parts, "; ")),
		})
	}
	res.TotalBarisAsli = len(res.Baris)
	res.Ditampilkan = len(res.Baris)
	res.Asumsi = "Dihitung langsung dari stok bahan saat ini dibagi kebutuhan per 1 batch pada resep aktif, tanpa memperhitungkan pemakaian resep lain, bahan kemasan, atau waste dapur."
	return res, 200
}

// =============================================================================
// MODE 2: TANPA TRANSAKSI (ANTI-JOIN, MIS. TOKO BELUM ADA NOTA BULAN INI)
// =============================================================================

func executeModeTanpaTransaksi(ctx context.Context, uc UserContext, plan *TanyaDataPlan, res *TanyaResult) (*TanyaResult, int) {
	masterSrc := "toko"
	txSrc := "nota"
	if len(plan.Sumber) >= 2 {
		masterSrc = plan.Sumber[0]
		txSrc = plan.Sumber[1]
	} else if len(plan.Sumber) == 1 && plan.Sumber[0] != "toko" {
		txSrc = plan.Sumber[0]
	}
	// Pastikan sisi master selalu di masterSrc
	if (txSrc == "toko" || txSrc == "barang" || txSrc == "bahan") && (masterSrc != "toko" && masterSrc != "barang" && masterSrc != "bahan") {
		masterSrc, txSrc = txSrc, masterSrc
	}

	mData, code1, err1 := fetchCatalogSource(ctx, uc, masterSrc, "", "", plan.Date, false)
	if err1 != nil {
		res.Kosong = true
		res.Catatan = append(res.Catatan, err1.Error())
		return res, code1
	}
	tData, code2, err2 := fetchCatalogSource(ctx, uc, txSrc, awalSumber(plan, txSrc), plan.End, plan.Date, hasExplicitBatalFilter(plan))
	if err2 != nil {
		res.Kosong = true
		res.Catatan = append(res.Catatan, err2.Error())
		return res, code2
	}

	mRows := applyFilters(mData.Rows, plan.Saringan, masterSrc)
	tRows := applyFilters(tData.Rows, plan.Saringan, txSrc)

	keyID, keyName := "toko_id", "nama_toko"
	switch masterSrc {
	case "barang":
		keyID, keyName = "barang_id", "nama_barang"
	case "bahan":
		keyID, keyName = "bahan_id", "nama_bahan"
	}

	seenIDs := map[int]bool{}
	seenNames := map[string]bool{}
	for _, r := range tRows {
		if id := int(rowFloat(r, keyID)); id > 0 {
			seenIDs[id] = true
		}
		if nm := strings.ToLower(rowString(r, keyName)); nm != "" {
			seenNames[nm] = true
		}
	}

	var missing []dataRow
	for _, m := range mRows {
		id := int(rowFloat(m, "id"))
		nm := rowString(m, keyName)
		if (id > 0 && seenIDs[id]) || seenNames[strings.ToLower(nm)] {
			continue
		}
		missing = append(missing, m)
	}

	sort.Slice(missing, func(i, j int) bool {
		return rowString(missing[i], keyName) < rowString(missing[j], keyName)
	})

	res.TotalBarisAsli = len(missing)
	res.AddAllowedNumber(float64(len(missing)))
	res.AddAllowedNumber(float64(len(mRows)))
	if len(missing) == 0 {
		res.Ringkasan = append(res.Ringkasan, TanyaKV{
			Label:   "Jumlah tanpa transaksi",
			Nilai:   0,
			IsAngka: true,
			Teks:    fmt.Sprintf("0 dari %d %s aktif (semua sudah memiliki transaksi pada periode ini)", len(mRows), masterSrc),
		})
		return res, 200
	}

	res.Ringkasan = append(res.Ringkasan, TanyaKV{
		Label:   "Jumlah belum ada transaksi",
		Nilai:   float64(len(missing)),
		IsAngka: true,
		Teks:    fmt.Sprintf("%d dari %d %s aktif", len(missing), len(mRows), masterSrc),
	})

	limit := plan.Batas
	if limit <= 0 {
		limit = 10
	}
	for i, m := range missing {
		if i >= limit {
			break
		}
		nm := rowString(m, keyName)
		res.AddAllowedEntity(nm)
		res.Baris = append(res.Baris, TanyaResultRow{
			Peringkat: i + 1,
			Label:     nm,
			Display:   nm,
		})
	}
	res.Ditampilkan = len(res.Baris)
	return res, 200
}

// =============================================================================
// MODE 3: BANDING ANTAR SUMBER (JOIN LEWAT TOKO / BARANG / BAHAN / TANGGAL)
// =============================================================================

func executeModeBandingSumber(ctx context.Context, uc UserContext, plan *TanyaDataPlan, res *TanyaResult) (*TanyaResult, int) {
	if len(plan.Sumber) < 2 {
		return executeModeAgregasi(ctx, uc, plan, res)
	}
	s1Name, s2Name := plan.Sumber[0], plan.Sumber[1]
	d1, code1, err1 := fetchCatalogSource(ctx, uc, s1Name, awalSumber(plan, s1Name), plan.End, plan.Date, hasExplicitBatalFilter(plan))
	if err1 != nil {
		res.Kosong = true
		res.Catatan = append(res.Catatan, err1.Error())
		return res, code1
	}
	d2, code2, err2 := fetchCatalogSource(ctx, uc, s2Name, awalSumber(plan, s2Name), plan.End, plan.Date, hasExplicitBatalFilter(plan))
	if err2 != nil {
		res.Kosong = true
		res.Catatan = append(res.Catatan, err2.Error())
		return res, code2
	}
	if d1.Note != "" {
		res.Catatan = append(res.Catatan, d1.Note)
	}
	if d2.Note != "" {
		res.Catatan = append(res.Catatan, d2.Note)
	}

	r1 := applyFilters(d1.Rows, plan.Saringan, s1Name)
	r2 := applyFilters(d2.Rows, plan.Saringan, s2Name)
	if len(r1) == 0 && len(r2) == 0 {
		res.Kosong = true
		return res, 200
	}

	joinKey := "barang"
	if plan.Gabung != nil && plan.Gabung.Kunci != "" {
		joinKey = plan.Gabung.Kunci
	} else {
		// Infer kunci gabungan alami
		if (s1Name == "produksi_matang" || s2Name == "produksi_matang") && (s1Name == "nota_detail" || s2Name == "nota_detail" || s1Name == "rangkuman_barang" || s2Name == "rangkuman_barang") {
			joinKey = "barang"
		} else if s1Name == "toko" || s2Name == "toko" || s1Name == "nota" || s2Name == "nota" {
			joinKey = "toko"
		} else if s1Name == "bahan" || s2Name == "bahan" || s1Name == "pembelian_detail" || s2Name == "pembelian_detail" {
			joinKey = "bahan"
		} else {
			joinKey = "tanggal"
		}
	}

	// Kasus khusus utama: produksi_matang dibanding penjualan (nota_detail / rangkuman_barang)
	if (s1Name == "produksi_matang" && (s2Name == "nota_detail" || s2Name == "rangkuman_barang")) ||
		(s2Name == "produksi_matang" && (s1Name == "nota_detail" || s1Name == "rangkuman_barang")) {
		prodRows, salesRows := r1, r2
		salesSrc := s2Name
		if s2Name == "produksi_matang" {
			prodRows, salesRows = r2, r1
			salesSrc = s1Name
		}
		type cmpItem struct {
			nama   string
			matang float64
			kirim  float64
			retur  float64
			laku   float64
		}
		byBarang := map[string]*cmpItem{}
		getOrCreate := func(name string) *cmpItem {
			k := strings.ToLower(strings.TrimSpace(name))
			if it, ok := byBarang[k]; ok {
				return it
			}
			it := &cmpItem{nama: name}
			byBarang[k] = it
			return it
		}
		for _, r := range prodRows {
			nm := rowString(r, "nama_barang")
			if nm == "" {
				continue
			}
			getOrCreate(nm).matang += rowFloat(r, "qty_matang")
		}
		for _, r := range salesRows {
			nm := rowString(r, "nama_barang")
			if nm == "" {
				continue
			}
			it := getOrCreate(nm)
			if salesSrc == "rangkuman_barang" {
				it.kirim += rowFloat(r, "qty_kirim")
				it.retur += rowFloat(r, "qty_retur")
				it.laku += rowFloat(r, "qty_laku")
			} else {
				it.kirim += rowFloat(r, "banyak_kirim")
				it.retur += rowFloat(r, "banyak_retur")
				it.laku += rowFloat(r, "qty_laku")
			}
		}

		items := make([]*cmpItem, 0, len(byBarang))
		var totMatang, totKirim, totRetur, totLaku float64
		for _, it := range byBarang {
			items = append(items, it)
			totMatang += it.matang
			totKirim += it.kirim
			totRetur += it.retur
			totLaku += it.laku
		}
		sort.Slice(items, func(i, j int) bool {
			if items[i].matang != items[j].matang {
				return items[i].matang > items[j].matang
			}
			return items[i].laku > items[j].laku
		})

		selKirim := totMatang - totKirim
		selLaku := totMatang - totLaku
		res.AddAllowedNumber(totMatang)
		res.AddAllowedNumber(totKirim)
		res.AddAllowedNumber(totRetur)
		res.AddAllowedNumber(totLaku)
		res.AddAllowedNumber(selKirim)
		res.AddAllowedNumber(selLaku)

		res.Ringkasan = []TanyaKV{
			{Label: "Total Produksi Matang", Nilai: totMatang, IsAngka: true, Teks: FormatAngka(totMatang) + " pcs"},
			{Label: "Total Kirim Penjualan", Nilai: totKirim, IsAngka: true, Teks: FormatAngka(totKirim) + " pcs"},
			{Label: "Total Retur", Nilai: totRetur, IsAngka: true, Teks: FormatAngka(totRetur) + " pcs"},
			{Label: "Total Laku Terjual", Nilai: totLaku, IsAngka: true, Teks: FormatAngka(totLaku) + " pcs"},
			{Label: "Selisih Matang - Laku", Nilai: selLaku, IsAngka: true, Teks: FormatAngka(selLaku) + " pcs"},
		}
		limit := plan.Batas
		if limit <= 0 {
			limit = 10
		}
		res.TotalBarisAsli = len(items)
		for i, it := range items {
			if i >= limit {
				break
			}
			sel := it.matang - it.laku
			res.AddAllowedEntity(it.nama)
			res.AddAllowedNumber(it.matang)
			res.AddAllowedNumber(it.kirim)
			res.AddAllowedNumber(it.laku)
			res.AddAllowedNumber(sel)
			res.Baris = append(res.Baris, TanyaResultRow{
				Peringkat: i + 1,
				Label:     it.nama,
				Nilai:     map[string]float64{"qty_matang": it.matang, "qty_kirim": it.kirim, "qty_laku": it.laku, "selisih": sel},
				Display:   fmt.Sprintf("%s: matang %s pcs, kirim %s pcs, laku %s pcs (selisih matang-laku: %s pcs)", it.nama, FormatAngka(it.matang), FormatAngka(it.kirim), FormatAngka(it.laku), FormatAngka(sel)),
			})
		}
		res.Ditampilkan = len(res.Baris)
		return res, 200
	}

	// Gabungan umum 2 sumber lewat kunci toko/barang/bahan/tanggal
	keyField1 := resolveJoinKeyField(s1Name, joinKey)
	keyField2 := resolveJoinKeyField(s2Name, joinKey)
	valField1 := defaultNumericFieldForSource(s1Name)
	valField2 := defaultNumericFieldForSource(s2Name)

	type genJoin struct {
		label string
		v1    float64
		v2    float64
		c1    int
		c2    int
	}
	joined := map[string]*genJoin{}
	getOr := func(lbl string) *genJoin {
		k := strings.ToLower(strings.TrimSpace(lbl))
		if g, ok := joined[k]; ok {
			return g
		}
		g := &genJoin{label: lbl}
		joined[k] = g
		return g
	}
	for _, r := range r1 {
		lbl := rowString(r, keyField1)
		if lbl == "" {
			continue
		}
		g := getOr(lbl)
		g.v1 += rowFloat(r, valField1)
		g.c1++
	}
	for _, r := range r2 {
		lbl := rowString(r, keyField2)
		if lbl == "" {
			continue
		}
		g := getOr(lbl)
		g.v2 += rowFloat(r, valField2)
		g.c2++
	}

	var list []*genJoin
	for _, g := range joined {
		if plan.Gabung != nil && plan.Gabung.Jenis == "inner" && (g.c1 == 0 || g.c2 == 0) {
			continue
		}
		list = append(list, g)
	}
	if len(list) == 0 {
		res.Kosong = true
		return res, 200
	}
	sort.Slice(list, func(i, j int) bool { return list[i].v1 > list[j].v1 })

	var sum1, sum2 float64
	for _, g := range list {
		sum1 += g.v1
		sum2 += g.v2
	}
	res.AddAllowedNumber(sum1)
	res.AddAllowedNumber(sum2)
	res.AddAllowedNumber(sum1 - sum2)
	res.Ringkasan = []TanyaKV{
		{Label: fmt.Sprintf("Total %s (%s)", s1Name, valField1), Nilai: sum1, IsAngka: true, Teks: formatFieldValue(valField1, sum1)},
		{Label: fmt.Sprintf("Total %s (%s)", s2Name, valField2), Nilai: sum2, IsAngka: true, Teks: formatFieldValue(valField2, sum2)},
		{Label: "Selisih", Nilai: sum1 - sum2, IsAngka: true, Teks: formatFieldValue(valField1, sum1-sum2)},
	}
	limit := plan.Batas
	if limit <= 0 {
		limit = 10
	}
	res.TotalBarisAsli = len(list)
	for i, g := range list {
		if i >= limit {
			break
		}
		res.AddAllowedEntity(g.label)
		res.AddAllowedNumber(g.v1)
		res.AddAllowedNumber(g.v2)
		res.AddAllowedNumber(g.v1 - g.v2)
		res.Baris = append(res.Baris, TanyaResultRow{
			Peringkat: i + 1,
			Label:     g.label,
			Nilai:     map[string]float64{"nilai_1": g.v1, "nilai_2": g.v2, "selisih": g.v1 - g.v2},
			Display:   fmt.Sprintf("%s: %s=%s vs %s=%s (selisih %s)", g.label, s1Name, formatFieldValue(valField1, g.v1), s2Name, formatFieldValue(valField2, g.v2), formatFieldValue(valField1, g.v1-g.v2)),
		})
	}
	res.Ditampilkan = len(res.Baris)
	return res, 200
}

func resolveJoinKeyField(sourceName, joinKey string) string {
	switch joinKey {
	case "toko":
		if sourceName == "rangkuman_pesanan" {
			return "nama_titik"
		}
		return "nama_toko"
	case "barang":
		return "nama_barang"
	case "bahan":
		if sourceName == "pecah_barang" {
			return "nama_bahan_asal"
		}
		return "nama_bahan"
	case "tanggal":
		if src, ok := GetCatalogSource(sourceName); ok && src.DateField != "" {
			return src.DateField
		}
		return "tanggal"
	}
	return "tanggal"
}

// =============================================================================
// MODE 4: KONDISI RINGKAS ("GIMANA KONDISI MINGGU INI" / "KENAPA ...")
// =============================================================================

func executeModeKondisiRingkas(ctx context.Context, uc UserContext, plan *TanyaDataPlan, res *TanyaResult, nowWIB time.Time) (*TanyaResult, int) {
	hasAny := false
	start, end := plan.Start, plan.End

	// Jika "kenapa" tanpa periode pembanding eksplisit, hitung periode pembanding sebelumnya dengan durasi sama
	var prevStart, prevEnd string
	if plan.Banding != nil {
		prevStart, prevEnd = plan.Banding.Awal, plan.Banding.Akhir
	} else if plan.IsKenapa && start != "" && end != "" {
		prevStart, prevEnd = computePreviousSameDurationPeriod(start, end)
		if prevStart != "" {
			res.BandingStart = prevStart
			res.BandingEnd = prevEnd
			res.BandingLabel = FormatPeriodeIndo(prevStart, prevEnd)
			res.AddAllowedDate(prevStart)
			res.AddAllowedDate(prevEnd)
		}
	}

	// 1. Rangkuman Penjualan
	if containsStr(plan.Sumber, "rangkuman") || containsStr(plan.Sumber, "rangkuman_toko") {
		if fs, code, err := fetchCatalogSource(ctx, uc, "rangkuman", start, end, end, false); err == nil && code == 200 {
			var kirim, retur, diskon, pend, pct float64
			if len(fs.Rows) > 0 {
				hasAny = true
				r := fs.Rows[0]
				kirim = rowFloat(r, "kirim")
				retur = rowFloat(r, "retur")
				diskon = rowFloat(r, "diskon")
				pend = rowFloat(r, "pendapatan")
				pct = rowFloat(r, "persentase_retur")
			}
			res.AddAllowedNumber(kirim)
			res.AddAllowedNumber(retur)
			res.AddAllowedNumber(diskon)
			res.AddAllowedNumber(pend)
			res.AddAllowedNumber(pct)
			res.Ringkasan = append(res.Ringkasan, TanyaKV{
				Label:   "Penjualan Reguler (Pendapatan Bersih)",
				Nilai:   pend,
				IsAngka: true,
				Teks:    fmt.Sprintf("%s (kirim %s, retur %s / %.1f%%, diskon %s)", FormatRupiah(pend), FormatRupiah(kirim), FormatRupiah(retur), pct, FormatRupiah(diskon)),
			})

			if prevStart != "" && prevEnd != "" {
				if pfs, pcode, perr := fetchCatalogSource(ctx, uc, "rangkuman", prevStart, prevEnd, prevEnd, false); perr == nil && pcode == 200 {
					var pKirim, pRetur, pPend float64
					if len(pfs.Rows) > 0 {
						pKirim = rowFloat(pfs.Rows[0], "kirim")
						pRetur = rowFloat(pfs.Rows[0], "retur")
						pPend = rowFloat(pfs.Rows[0], "pendapatan")
					}
					addComparisonKV(res, "Pendapatan Reguler", pend, pPend, "rupiah")
					addComparisonKV(res, "Total Kirim", kirim, pKirim, "rupiah")
					addComparisonKV(res, "Total Retur", retur, pRetur, "rupiah")
				}
			}
		}
	}

	// 2. Kas
	if containsStr(plan.Sumber, "kas") {
		if fs, code, err := fetchCatalogSource(ctx, uc, "kas", start, end, end, false); err == nil && code == 200 {
			var masuk, keluar float64
			for _, r := range fs.Rows {
				if rowString(r, "jenis") == "MASUK" {
					masuk += rowFloat(r, "nominal")
				} else {
					keluar += rowFloat(r, "nominal")
				}
			}
			saldoNow := rowFloat(fs.Meta, "saldo_saat_ini")
			if len(fs.Rows) > 0 || saldoNow != 0 {
				hasAny = true
			}
			res.AddAllowedNumber(masuk)
			res.AddAllowedNumber(keluar)
			res.AddAllowedNumber(saldoNow)
			res.Ringkasan = append(res.Ringkasan, TanyaKV{
				Label:   "Arus Kas Periode",
				Nilai:   masuk - keluar,
				IsAngka: true,
				Teks:    fmt.Sprintf("Masuk %s, Keluar %s (Saldo kas saat ini: %s)", FormatRupiah(masuk), FormatRupiah(keluar), FormatRupiah(saldoNow)),
			})
			if prevStart != "" && prevEnd != "" {
				if pfs, pcode, perr := fetchCatalogSource(ctx, uc, "kas", prevStart, prevEnd, prevEnd, false); perr == nil && pcode == 200 {
					var pMasuk, pKeluar float64
					for _, r := range pfs.Rows {
						if rowString(r, "jenis") == "MASUK" {
							pMasuk += rowFloat(r, "nominal")
						} else {
							pKeluar += rowFloat(r, "nominal")
						}
					}
					addComparisonKV(res, "Kas Masuk", masuk, pMasuk, "rupiah")
					addComparisonKV(res, "Kas Keluar", keluar, pKeluar, "rupiah")
				}
			}
		}
	}

	// 3. Aset (Piutang, Hutang, Persediaan, Ekuitas)
	if containsStr(plan.Sumber, "aset") {
		if fs, code, err := fetchCatalogSource(ctx, uc, "aset", "", end, end, false); err == nil && code == 200 && len(fs.Rows) > 0 {
			hasAny = true
			a := fs.Rows[0]
			piutang := rowFloat(a, "total_piutang")
			hutang := rowFloat(a, "total_hutang")
			persediaan := rowFloat(a, "total_persediaan")
			ekuitas := rowFloat(a, "aset_bersih")
			res.AddAllowedNumber(piutang)
			res.AddAllowedNumber(hutang)
			res.AddAllowedNumber(persediaan)
			res.AddAllowedNumber(ekuitas)
			res.Ringkasan = append(res.Ringkasan, TanyaKV{
				Label:   "Posisi Piutang & Hutang",
				Nilai:   piutang,
				IsAngka: true,
				Teks:    fmt.Sprintf("Piutang %s | Hutang %s | Persediaan %s | Ekuitas %s", FormatRupiah(piutang), FormatRupiah(hutang), FormatRupiah(persediaan), FormatRupiah(ekuitas)),
			})
			if fs.Note != "" {
				res.Catatan = append(res.Catatan, fs.Note)
			}
		}
	}

	// 4. Pesanan (PO)
	if containsStr(plan.Sumber, "pesanan") {
		if fs, code, err := fetchCatalogSource(ctx, uc, "pesanan", start, end, end, false); err == nil && code == 200 {
			var omzetPO, sisaBelumLunas float64
			belumLunasCnt := 0
			for _, r := range fs.Rows {
				omzetPO += rowFloat(r, "pendapatan")
				if b, _ := r["is_lunas"].(bool); !b {
					belumLunasCnt++
					sisaBelumLunas += rowFloat(r, "sisa_tagihan")
				}
			}
			if len(fs.Rows) > 0 {
				hasAny = true
			}
			res.AddAllowedNumber(float64(len(fs.Rows)))
			res.AddAllowedNumber(omzetPO)
			res.AddAllowedNumber(float64(belumLunasCnt))
			res.AddAllowedNumber(sisaBelumLunas)
			res.Ringkasan = append(res.Ringkasan, TanyaKV{
				Label:   "Pesanan (PO)",
				Nilai:   omzetPO,
				IsAngka: true,
				Teks:    fmt.Sprintf("%d pesanan, omzet %s (%d belum lunas, sisa %s)", len(fs.Rows), FormatRupiah(omzetPO), belumLunasCnt, FormatRupiah(sisaBelumLunas)),
			})
		}
	}

	// 5. Bahan Stok Menipis
	if containsStr(plan.Sumber, "bahan") {
		if fs, code, err := fetchCatalogSource(ctx, uc, "bahan", "", "", end, false); err == nil && code == 200 {
			var lowNames []string
			for _, r := range fs.Rows {
				if m, _ := r["menipis"].(bool); m {
					nm := rowString(r, "nama_bahan")
					lowNames = append(lowNames, fmt.Sprintf("%s (%s/%s %s)", nm, FormatAngka(rowFloat(r, "stok")), FormatAngka(rowFloat(r, "batas_minimum")), rowString(r, "satuan")))
					res.AddAllowedEntity(nm)
					res.AddAllowedNumber(rowFloat(r, "stok"))
					res.AddAllowedNumber(rowFloat(r, "batas_minimum"))
				}
			}
			if len(lowNames) > 0 {
				hasAny = true
				res.AddAllowedNumber(float64(len(lowNames)))
				res.Ringkasan = append(res.Ringkasan, TanyaKV{
					Label:   "Bahan Stok Menipis",
					Nilai:   float64(len(lowNames)),
					IsAngka: true,
					Teks:    fmt.Sprintf("%d bahan: %s", len(lowNames), strings.Join(lowNames, ", ")),
				})
			} else {
				res.Ringkasan = append(res.Ringkasan, TanyaKV{
					Label: "Bahan Stok Menipis",
					Teks:  "0 bahan menipis (semua bahan berbatas minimum aman)",
				})
				res.AddAllowedNumber(0)
			}
		}
	}

	if !hasAny {
		res.Kosong = true
	}
	res.TotalBarisAsli = len(res.Ringkasan)
	res.Ditampilkan = len(res.Ringkasan)
	return res, 200
}

func computePreviousSameDurationPeriod(start, end string) (string, string) {
	sT, err1 := time.Parse("2006-01-02", normalizeDateOnly(start))
	eT, err2 := time.Parse("2006-01-02", normalizeDateOnly(end))
	if err1 != nil || err2 != nil || eT.Before(sT) {
		return "", ""
	}
	// Jika 1 bulan penuh, geser mundur 1 bulan penuh
	if sT.Day() == 1 && eT.Day() == daysInMonth(eT.Year(), int(eT.Month())) && sT.Month() == eT.Month() && sT.Year() == eT.Year() {
		ps := sT.AddDate(0, -1, 0)
		pe := time.Date(ps.Year(), ps.Month(), daysInMonth(ps.Year(), int(ps.Month())), 0, 0, 0, 0, time.UTC)
		return ps.Format("2006-01-02"), pe.Format("2006-01-02")
	}
	days := int(eT.Sub(sT).Hours()/24.0) + 1
	pe := sT.AddDate(0, 0, -1)
	ps := pe.AddDate(0, 0, -(days - 1))
	return ps.Format("2006-01-02"), pe.Format("2006-01-02")
}

func addComparisonKV(res *TanyaResult, label string, curVal, prevVal float64, jenis string) {
	diff := curVal - prevVal
	res.AddAllowedNumber(curVal)
	res.AddAllowedNumber(prevVal)
	res.AddAllowedNumber(diff)
	fmtVal := func(v float64) string {
		if jenis == "rupiah" {
			return FormatRupiah(v)
		}
		return FormatAngka(v)
	}
	sign := "+"
	if diff < 0 {
		sign = ""
	}
	pctStr := "tidak dapat dihitung persennya (periode pembanding 0)"
	if math.Abs(prevVal) > 1e-9 {
		pct := (diff / prevVal) * 100
		res.AddAllowedNumber(pct)
		pSign := "+"
		if pct < 0 {
			pSign = ""
		}
		pctStr = fmt.Sprintf("%s%.1f%%", pSign, pct)
	}
	res.Perbandingan = append(res.Perbandingan, TanyaKV{
		Label:   label,
		Nilai:   diff,
		IsAngka: true,
		Teks:    fmt.Sprintf("%s vs pembanding %s (selisih %s%s, %s)", fmtVal(curVal), fmtVal(prevVal), sign, fmtVal(diff), pctStr),
	})
}

// =============================================================================
// MODE 5: DAFTAR BARIS TERSARING (PIUTANG > 14 HARI, PESANAN BELUM LUNAS, RIWAYAT HARGA, DLL)
// =============================================================================

func executeModeDaftar(ctx context.Context, uc UserContext, plan *TanyaDataPlan, res *TanyaResult) (*TanyaResult, int) {
	srcName := plan.Sumber[0]
	fs, code, err := fetchCatalogSource(ctx, uc, srcName, awalSumber(plan, srcName), plan.End, plan.Date, hasExplicitBatalFilter(plan))
	if err != nil {
		res.Kosong = true
		res.Catatan = append(res.Catatan, err.Error())
		return res, code
	}
	if fs.Note != "" {
		res.Catatan = append(res.Catatan, fs.Note)
	}
	rows := applyFilters(fs.Rows, plan.Saringan, srcName)
	if len(rows) == 0 {
		res.Kosong = true
		return res, 200
	}

	// Urutkan
	sortField := ""
	sortDir := "desc"
	if plan.Urutan != nil && plan.Urutan.Field != "" {
		sortField = plan.Urutan.Field
		sortDir = plan.Urutan.Arah
	} else {
		sortField = defaultSortFieldForDaftar(srcName)
	}
	sortRowsByField(rows, sortField, sortDir)

	res.TotalBarisAsli = len(rows)
	res.AddAllowedNumber(float64(len(rows)))

	// Ringkasan numerik otomatis sesuai sumber
	numField := defaultNumericFieldForSource(srcName)
	if numField != "" {
		var sumV, minV, maxV float64
		minV = math.MaxFloat64
		maxV = -math.MaxFloat64
		for _, r := range rows {
			v := rowFloat(r, numField)
			sumV += v
			if v < minV {
				minV = v
			}
			if v > maxV {
				maxV = v
			}
		}
		avgV := sumV / float64(len(rows))
		res.AddAllowedNumber(sumV)
		res.AddAllowedNumber(minV)
		res.AddAllowedNumber(maxV)
		res.AddAllowedNumber(avgV)

		res.Ringkasan = append(res.Ringkasan, TanyaKV{
			Label:   "Jumlah Data",
			Nilai:   float64(len(rows)),
			IsAngka: true,
			Teks:    fmt.Sprintf("%d data", len(rows)),
		})
		if srcName == "pembelian_detail" && sortField == "tanggal" || strings.Contains(strings.ToLower(plan.Topik), "harga") {
			// Riwayat harga bahan: tampilkan min, max, rata-rata, dan harga terbaru vs terlama
			res.Ringkasan = append(res.Ringkasan,
				TanyaKV{Label: "Harga Terendah", Nilai: minV, IsAngka: true, Teks: formatFieldValue(numField, minV)},
				TanyaKV{Label: "Harga Tertinggi", Nilai: maxV, IsAngka: true, Teks: formatFieldValue(numField, maxV)},
				TanyaKV{Label: "Harga Rata-rata", Nilai: avgV, IsAngka: true, Teks: formatFieldValue(numField, avgV)},
			)
		} else if srcName == "bahan" {
			var totPersediaan float64
			for _, r := range rows {
				totPersediaan += rowFloat(r, "nilai_persediaan")
			}
			res.AddAllowedNumber(totPersediaan)
			res.Ringkasan = append(res.Ringkasan, TanyaKV{
				Label:   "Total Nilai Persediaan (tersaring)",
				Nilai:   totPersediaan,
				IsAngka: true,
				Teks:    FormatRupiah(totPersediaan),
			})
		} else {
			res.Ringkasan = append(res.Ringkasan, TanyaKV{
				Label:   "Total " + humanFieldName(numField),
				Nilai:   sumV,
				IsAngka: true,
				Teks:    formatFieldValue(numField, sumV),
			})
		}
	} else {
		res.Ringkasan = append(res.Ringkasan, TanyaKV{
			Label:   "Jumlah Data",
			Nilai:   float64(len(rows)),
			IsAngka: true,
			Teks:    fmt.Sprintf("%d data", len(rows)),
		})
	}

	limit := plan.Batas
	if limit <= 0 {
		limit = 10
	}
	for i, r := range rows {
		if i >= limit {
			break
		}
		row := buildDaftarDisplayRow(srcName, i+1, r, res)
		res.Baris = append(res.Baris, row)
	}
	res.Ditampilkan = len(res.Baris)
	return res, 200
}

func buildDaftarDisplayRow(srcName string, rank int, r dataRow, res *TanyaResult) TanyaResultRow {
	var display, label, tgl string
	vals := map[string]float64{}
	recordNum := func(k string, v float64) {
		vals[k] = v
		res.AddAllowedNumber(v)
	}

	switch srcName {
	case "aset_rincian":
		label = rowString(r, "mitra")
		tgl = rowString(r, "tanggal")
		nom := rowFloat(r, "nominal")
		umur := rowFloat(r, "umur_hari")
		noNota := rowString(r, "no_nota")
		jenis := rowString(r, "jenis")
		res.AddAllowedEntity(label)
		res.AddAllowedEntity(noNota)
		res.AddAllowedDate(tgl)
		recordNum("nominal", nom)
		recordNum("umur_hari", umur)
		display = fmt.Sprintf("%s — %s (%s, %s): %s (umur %s hari)", noNota, label, jenis, FormatTanggalIndo(tgl), FormatRupiah(nom), FormatAngka(umur))

	case "nota":
		label = rowString(r, "nama_toko")
		tgl = rowString(r, "tanggal_kirim")
		noNota := rowString(r, "no_nota")
		tb := rowFloat(r, "total_bayar")
		umur := rowFloat(r, "umur_hari")
		lunas := "Belum Lunas"
		if b, _ := r["is_lunas"].(bool); b {
			lunas = "Lunas"
		}
		res.AddAllowedEntity(label)
		res.AddAllowedEntity(noNota)
		res.AddAllowedDate(tgl)
		recordNum("total_bayar", tb)
		if umur > 0 {
			recordNum("umur_hari", umur)
			display = fmt.Sprintf("%s — %s (%s): %s [%s, umur %s hari]", noNota, label, FormatTanggalIndo(tgl), FormatRupiah(tb), lunas, FormatAngka(umur))
		} else {
			display = fmt.Sprintf("%s — %s (%s): %s [%s]", noNota, label, FormatTanggalIndo(tgl), FormatRupiah(tb), lunas)
		}

	case "pesanan":
		label = rowString(r, "nama_pemesan")
		tgl = rowString(r, "tanggal_kirim")
		noNota := rowString(r, "no_nota")
		tb := rowFloat(r, "total_bayar")
		sisa := rowFloat(r, "sisa_tagihan")
		dp := rowFloat(r, "uang_muka")
		st := rowString(r, "status")
		res.AddAllowedEntity(label)
		res.AddAllowedEntity(noNota)
		res.AddAllowedEntity(rowString(r, "nama_toko"))
		res.AddAllowedDate(tgl)
		recordNum("total_bayar", tb)
		recordNum("sisa_tagihan", sisa)
		recordNum("uang_muka", dp)
		display = fmt.Sprintf("%s — %s (%s, %s): total %s, DP %s, sisa tagihan %s [%s]", noNota, label, FormatTanggalIndo(tgl), rowString(r, "nama_toko"), FormatRupiah(tb), FormatRupiah(dp), FormatRupiah(sisa), st)

	case "bahan":
		label = rowString(r, "nama_bahan")
		sat := rowString(r, "satuan")
		stok := rowFloat(r, "stok")
		bmin := rowFloat(r, "batas_minimum")
		harga := rowFloat(r, "harga_saat_ini")
		nilai := rowFloat(r, "nilai_persediaan")
		res.AddAllowedEntity(label)
		recordNum("stok", stok)
		recordNum("batas_minimum", bmin)
		recordNum("harga_saat_ini", harga)
		recordNum("nilai_persediaan", nilai)
		display = fmt.Sprintf("%s: stok %s %s (minimum %s %s), harga %s/%s, nilai persediaan %s", label, FormatAngka(stok), sat, FormatAngka(bmin), sat, FormatRupiah(harga), sat, FormatRupiah(nilai))

	case "pembelian_detail":
		label = rowString(r, "nama_bahan")
		tgl = rowString(r, "tanggal")
		sat := rowString(r, "satuan")
		qty := rowFloat(r, "qty")
		hrg := rowFloat(r, "harga_beli_satuan")
		sub := rowFloat(r, "subtotal")
		res.AddAllowedEntity(label)
		res.AddAllowedDate(tgl)
		recordNum("qty", qty)
		recordNum("harga_beli_satuan", hrg)
		recordNum("subtotal", sub)
		display = fmt.Sprintf("%s — %s: %s/%s (qty %s %s, subtotal %s)", FormatTanggalIndo(tgl), label, FormatRupiah(hrg), sat, FormatAngka(qty), sat, FormatRupiah(sub))

	case "pembelian":
		label = rowString(r, "keterangan")
		tgl = rowString(r, "tanggal")
		biaya := rowFloat(r, "total_biaya")
		lunas := "Belum Lunas"
		if b, _ := r["is_lunas"].(bool); b {
			lunas = "Lunas"
		}
		res.AddAllowedDate(tgl)
		recordNum("total_biaya", biaya)
		display = fmt.Sprintf("Pembelian #%s (%s): %s [%s] — %s", FormatAngka(rowFloat(r, "id")), FormatTanggalIndo(tgl), FormatRupiah(biaya), lunas, sanitizeFreeTextForSummary(label))
		recordNum("id", rowFloat(r, "id"))

	case "kas":
		label = rowString(r, "kategori")
		tgl = rowString(r, "tanggal")
		nom := rowFloat(r, "nominal")
		jenis := rowString(r, "jenis")
		ket := sanitizeFreeTextForSummary(rowString(r, "keterangan"))
		res.AddAllowedDate(tgl)
		recordNum("nominal", nom)
		display = fmt.Sprintf("%s [%s %s]: %s — %s", FormatTanggalIndo(tgl), jenis, label, FormatRupiah(nom), ket)

	case "opname":
		label = rowString(r, "nama_bahan")
		tgl = rowString(r, "tanggal")
		sat := rowString(r, "satuan")
		sis := rowFloat(r, "stok_sistem")
		fis := rowFloat(r, "stok_fisik")
		sel := rowFloat(r, "selisih")
		res.AddAllowedEntity(label)
		res.AddAllowedDate(tgl)
		recordNum("stok_sistem", sis)
		recordNum("stok_fisik", fis)
		recordNum("selisih", sel)
		display = fmt.Sprintf("%s — %s: sistem %s %s, fisik %s %s (selisih %s %s)", FormatTanggalIndo(tgl), label, FormatAngka(sis), sat, FormatAngka(fis), sat, FormatAngka(sel), sat)

	case "barang_rusak":
		label = rowString(r, "nama_barang")
		tgl = rowString(r, "tanggal")
		qty := rowFloat(r, "qty")
		ket := sanitizeFreeTextForSummary(rowString(r, "keterangan"))
		res.AddAllowedEntity(label)
		res.AddAllowedDate(tgl)
		recordNum("qty", qty)
		display = fmt.Sprintf("%s — %s: %s pcs (%s)", FormatTanggalIndo(tgl), label, FormatAngka(qty), ket)

	case "pecah_barang":
		label = rowString(r, "nama_bahan_asal")
		tgl = rowString(r, "tanggal")
		qa := rowFloat(r, "qty_asal")
		qh := rowFloat(r, "qty_hasil")
		hasil := rowString(r, "nama_bahan_hasil")
		res.AddAllowedEntity(label)
		res.AddAllowedEntity(hasil)
		res.AddAllowedDate(tgl)
		recordNum("qty_asal", qa)
		recordNum("qty_hasil", qh)
		display = fmt.Sprintf("%s — %s (%s) → %s (%s)", FormatTanggalIndo(tgl), label, FormatAngka(qa), hasil, FormatAngka(qh))

	case "konversi_satuan":
		label = rowString(r, "nama_bahan")
		sat := rowString(r, "nama_satuan")
		ds := rowString(r, "satuan_dasar")
		nk := rowFloat(r, "nilai_konversi")
		hs := rowFloat(r, "harga_per_satuan_konversi")
		res.AddAllowedEntity(label)
		recordNum("nilai_konversi", nk)
		recordNum("harga_per_satuan_konversi", hs)
		display = fmt.Sprintf("%s: 1 %s = %s %s (estimasi %s/%s)", label, sat, FormatAngka(nk), ds, FormatRupiah(hs), sat)

	case "kemasan":
		label = rowString(r, "nama_barang")
		bh := rowString(r, "nama_bahan")
		keb := rowFloat(r, "kebutuhan")
		sat := rowString(r, "satuan")
		res.AddAllowedEntity(label)
		res.AddAllowedEntity(bh)
		recordNum("kebutuhan", keb)
		display = fmt.Sprintf("%s butuh %s %s %s per pcs", label, FormatAngka(keb), sat, bh)

	case "komposit":
		label = rowString(r, "nama_komposit")
		bh := rowString(r, "nama_bahan")
		ras := rowFloat(r, "rasio")
		res.AddAllowedEntity(label)
		res.AddAllowedEntity(bh)
		recordNum("rasio", ras)
		display = fmt.Sprintf("%s — %s: rasio %s", label, bh, FormatAngka(ras))

	case "kunjungan_toko":
		label = rowString(r, "nama_toko")
		tgl = rowString(r, "tanggal_kirim")
		noNota := rowString(r, "no_nota")
		tb := rowFloat(r, "total_bayar")
		res.AddAllowedEntity(label)
		res.AddAllowedEntity(noNota)
		res.AddAllowedDate(tgl)
		recordNum("total_bayar", tb)
		display = fmt.Sprintf("%s — %s (%s): %s [belum retur]", label, noNota, FormatTanggalIndo(tgl), FormatRupiah(tb))

	case "toko":
		label = rowString(r, "nama_toko")
		res.AddAllowedEntity(label)
		display = fmt.Sprintf("%s (%s)", label, rowString(r, "alamat"))

	case "barang":
		label = rowString(r, "nama_barang")
		hrg := rowFloat(r, "harga_default")
		res.AddAllowedEntity(label)
		recordNum("harga_default", hrg)
		display = fmt.Sprintf("%s: %s", label, FormatRupiah(hrg))

	case "aset_riwayat":
		tgl = rowString(r, "bulan")
		ab := rowFloat(r, "aset_bersih")
		kas := rowFloat(r, "total_kas")
		piu := rowFloat(r, "total_piutang")
		pers := rowFloat(r, "total_persediaan")
		hut := rowFloat(r, "total_hutang")
		res.AddAllowedDate(tgl)
		recordNum("aset_bersih", ab)
		recordNum("total_kas", kas)
		recordNum("total_piutang", piu)
		recordNum("total_persediaan", pers)
		recordNum("total_hutang", hut)
		label = FormatTanggalIndo(tgl)
		display = fmt.Sprintf("%s: Ekuitas %s (Kas %s, Piutang %s, Persediaan %s, Hutang %s)", label, FormatRupiah(ab), FormatRupiah(kas), FormatRupiah(piu), FormatRupiah(pers), FormatRupiah(hut))

	default:
		// Format generik aman
		keys := make([]string, 0, len(r))
		for k := range r {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var parts []string
		for _, k := range keys {
			if f, ok := toFloat(r[k]); ok {
				recordNum(k, f)
				parts = append(parts, fmt.Sprintf("%s=%s", k, formatFieldValue(k, f)))
			} else {
				s := sanitizeFreeTextForSummary(rowString(r, k))
				if s != "" {
					parts = append(parts, fmt.Sprintf("%s=%s", k, s))
				}
			}
		}
		display = strings.Join(parts, ", ")
		label = display
	}

	return TanyaResultRow{
		Peringkat: rank,
		Label:     label,
		Tanggal:   tgl,
		Nilai:     vals,
		Display:   display,
	}
}

// =============================================================================
// MODE 6: AGREGASI, PENGELOMPOKAN, TREN, PERINGKAT, DAN PERBANDINGAN PERIODE
// =============================================================================

func executeModeAgregasi(ctx context.Context, uc UserContext, plan *TanyaDataPlan, res *TanyaResult) (*TanyaResult, int) {
	srcName := plan.Sumber[0]
	fs, code, err := fetchCatalogSource(ctx, uc, srcName, awalSumber(plan, srcName), plan.End, plan.Date, hasExplicitBatalFilter(plan))
	if err != nil {
		res.Kosong = true
		res.Catatan = append(res.Catatan, err.Error())
		return res, code
	}
	if fs.Note != "" {
		res.Catatan = append(res.Catatan, fs.Note)
	}
	rows := applyFilters(fs.Rows, plan.Saringan, srcName)

	// Siapkan metrik default bila Gemini tidak mengisi plan.Hitungan
	metrics := plan.Hitungan
	if len(metrics) == 0 {
		metrics = defaultMetricsForSource(srcName)
	}

	// Khusus sumber tunggal rangkuman / aset tanpa kelompok & tanpa tren
	if len(rows) == 0 && plan.Banding == nil {
		res.Kosong = true
		return res, 200
	}

	// Jika sumber adalah `aset` (1 baris ringkasan langsung dari /api/aset/live), tampilkan seluruh metrik resmi
	if srcName == "aset" && len(rows) > 0 && len(plan.Kelompok) == 0 && plan.Tren == "" {
		a := rows[0]
		fields := []struct {
			k, lbl string
		}{
			{"total_kas", "Kas"},
			{"total_piutang", "Piutang Total"},
			{"piutang_reguler", "Piutang Reguler"},
			{"piutang_pesanan", "Piutang Pesanan"},
			{"total_persediaan", "Persediaan"},
			{"total_hutang", "Hutang"},
			{"aset_bersih", "Ekuitas / Aset Bersih"},
			{"prive_bulan_ini", "Prive / Rumah Tangga"},
			{"aset_bulan_lalu", "Ekuitas Snapshot Lalu"},
			{"pertumbuhan_aset", "Pertumbuhan Ekuitas"},
			{"laba_rugi_riil", "Laba Rugi Riil (Pertumbuhan + Prive)"},
		}
		for _, f := range fields {
			if _, ada := a[f.k]; !ada {
				continue
			}
			if f.k == "prive_bulan_ini" {
				f.lbl = "Prive (" + FormatRentangPenuh(rowString(a, "awal_prive"), rowString(a, "tanggal_analisis")) + ")"
			}
			v := rowFloat(a, f.k)
			res.AddAllowedNumber(v)
			res.Ringkasan = append(res.Ringkasan, TanyaKV{
				Label:   f.lbl,
				Nilai:   v,
				IsAngka: true,
				Jenis:   "rupiah",
				Teks:    FormatRupiah(v),
			})
		}
		res.TotalBarisAsli = 1
		res.Ditampilkan = 1
		return res, 200
	}

	// Khusus sumber `rangkuman` (1 baris ringkasan resmi dari /api/rangkuman)
	if srcName == "rangkuman" && len(plan.Kelompok) == 0 && plan.Tren == "" {
		var curRow dataRow
		if len(rows) > 0 {
			curRow = rows[0]
		} else {
			curRow = dataRow{"kirim": 0.0, "retur": 0.0, "diskon": 0.0, "pendapatan": 0.0, "persentase_retur": 0.0}
		}
		kirim := rowFloat(curRow, "kirim")
		retur := rowFloat(curRow, "retur")
		diskon := rowFloat(curRow, "diskon")
		pend := rowFloat(curRow, "pendapatan")
		pct := rowFloat(curRow, "persentase_retur")
		res.AddAllowedNumber(kirim)
		res.AddAllowedNumber(retur)
		res.AddAllowedNumber(diskon)
		res.AddAllowedNumber(pend)
		res.AddAllowedNumber(pct)
		res.Ringkasan = []TanyaKV{
			{Label: "Total Kirim", Nilai: kirim, IsAngka: true, Jenis: "rupiah", Teks: FormatRupiah(kirim)},
			{Label: "Total Retur", Nilai: retur, IsAngka: true, Jenis: "rupiah", Teks: FormatRupiah(retur)},
			{Label: "Persentase Retur", Nilai: pct, IsAngka: true, Jenis: "persen", Teks: fmt.Sprintf("%.2f%%", pct)},
			{Label: "Diskon & Voucher", Nilai: diskon, IsAngka: true, Jenis: "rupiah", Teks: FormatRupiah(diskon)},
			{Label: "Pendapatan Bersih", Nilai: pend, IsAngka: true, Jenis: "rupiah", Teks: FormatRupiah(pend)},
		}
		if plan.Banding != nil {
			if pfs, pcode, perr := fetchCatalogSource(ctx, uc, srcName, plan.Banding.Awal, plan.Banding.Akhir, plan.Banding.Akhir, false); perr == nil && pcode == 200 {
				var pPend, pKirim, pRetur float64
				if len(pfs.Rows) > 0 {
					pPend = rowFloat(pfs.Rows[0], "pendapatan")
					pKirim = rowFloat(pfs.Rows[0], "kirim")
					pRetur = rowFloat(pfs.Rows[0], "retur")
				}
				addComparisonKV(res, "Pendapatan Bersih", pend, pPend, "rupiah")
				addComparisonKV(res, "Total Kirim", kirim, pKirim, "rupiah")
				addComparisonKV(res, "Total Retur", retur, pRetur, "rupiah")
			}
		}
		res.TotalBarisAsli = 1
		res.Ditampilkan = 1
		return res, 200
	}

	// Hitung ringkasan global (tanpa pengelompokan)
	globalVals := computeMetricsOnRows(rows, metrics, srcName, plan.Start, plan.End)
	for _, m := range metrics {
		alias := metricAlias(m)
		v := globalVals[alias]
		res.AddAllowedNumber(v)
		if m.Fungsi == "avg_per_hari" {
			calAvg := globalVals[alias+"_kalender"]
			activeDays := globalVals[alias+"_hari_aktif"]
			calDays := globalVals[alias+"_hari_kalender"]
			res.AddAllowedNumber(calAvg)
			res.AddAllowedNumber(activeDays)
			res.AddAllowedNumber(calDays)
			res.Ringkasan = append(res.Ringkasan, TanyaKV{
				Label:   "Rata-rata per Hari Aktif (" + humanFieldName(m.Field) + ")",
				Nilai:   v,
				IsAngka: true,
				Teks:    fmt.Sprintf("%s (%s hari aktif bertransaksi)", formatFieldValue(m.Field, v), FormatAngka(activeDays)),
			})
			if calDays > 0 {
				res.Ringkasan = append(res.Ringkasan, TanyaKV{
					Label:   "Rata-rata per Hari Kalender (" + humanFieldName(m.Field) + ")",
					Nilai:   calAvg,
					IsAngka: true,
					Teks:    fmt.Sprintf("%s (%s hari kalender)", formatFieldValue(m.Field, calAvg), FormatAngka(calDays)),
				})
			}
		} else {
			res.Ringkasan = append(res.Ringkasan, TanyaKV{
				Label:   humanMetricLabel(m),
				Nilai:   v,
				IsAngka: true,
				Teks:    formatMetricValue(m, v),
			})
		}
	}

	// Perbandingan periode jika diminta
	if plan.Banding != nil {
		pfs, pcode, perr := fetchCatalogSource(ctx, uc, srcName, plan.Banding.Awal, plan.Banding.Akhir, plan.Banding.Akhir, hasExplicitBatalFilter(plan))
		if perr == nil && pcode == 200 {
			pRows := applyFilters(pfs.Rows, plan.Saringan, srcName)
			prevVals := computeMetricsOnRows(pRows, metrics, srcName, plan.Banding.Awal, plan.Banding.Akhir)
			for _, m := range metrics {
				alias := metricAlias(m)
				jenis := "angka"
				if isRupiahField(m.Field) && m.Fungsi != "count" && m.Fungsi != "count_distinct" && m.Fungsi != "pct" && m.Fungsi != "persentase_retur" {
					jenis = "rupiah"
				}
				addComparisonKV(res, humanMetricLabel(m), globalVals[alias], prevVals[alias], jenis)
			}
		}
	}

	// Pengelompokan (Kelompok dan/atau Tren)
	groupKeys := append([]string(nil), plan.Kelompok...)
	if plan.Tren != "" {
		groupKeys = append([]string{"__tren__"}, groupKeys...)
	}
	if len(groupKeys) == 0 {
		if len(rows) == 0 && plan.Banding == nil {
			res.Kosong = true
		}
		res.TotalBarisAsli = len(rows)
		res.Ditampilkan = len(res.Ringkasan)
		return res, 200
	}

	srcDef, _ := GetCatalogSource(srcName)
	dateField := srcDef.DateField

	type groupBucket struct {
		keyParts []string
		rows     []dataRow
	}
	buckets := map[string]*groupBucket{}
	for _, r := range rows {
		parts := make([]string, 0, len(groupKeys))
		for _, gk := range groupKeys {
			if gk == "__tren__" {
				d := rowString(r, dateField)
				parts = append(parts, bucketDateByTrend(d, plan.Tren))
			} else {
				v := rowString(r, gk)
				if v == "" {
					v = "(Kosong)"
				}
				parts = append(parts, v)
			}
		}
		composite := strings.Join(parts, " || ")
		b, ok := buckets[composite]
		if !ok {
			b = &groupBucket{keyParts: parts}
			buckets[composite] = b
		}
		b.rows = append(b.rows, r)
	}

	type groupedResult struct {
		keyParts []string
		label    string
		vals     map[string]float64
	}
	grouped := make([]groupedResult, 0, len(buckets))
	for _, b := range buckets {
		vals := computeMetricsOnRows(b.rows, metrics, srcName, plan.Start, plan.End)
		// Hitung persentase kontribusi terhadap total global jika ada fungsi pct tanpa pembagi_field
		for _, m := range metrics {
			if m.Fungsi == "pct" && m.PembagiField == "" && m.Field != "" {
				al := metricAlias(m)
				totGlobal := sumField(rows, m.Field)
				if totGlobal > 0 {
					vals[al] = (sumField(b.rows, m.Field) / totGlobal) * 100
				} else {
					vals[al] = 0
				}
			}
		}
		lbl := strings.Join(b.keyParts, " — ")
		grouped = append(grouped, groupedResult{keyParts: b.keyParts, label: lbl, vals: vals})
	}

	// Urutkan hasil kelompok
	sortField := ""
	sortDir := "desc"
	if plan.Urutan != nil && plan.Urutan.Field != "" {
		sortField = plan.Urutan.Field
		sortDir = plan.Urutan.Arah
	} else if plan.Tren != "" {
		sortField = "periode"
		sortDir = "asc"
	} else if len(metrics) > 0 {
		sortField = metricAlias(metrics[0])
		sortDir = "desc"
	}

	sort.Slice(grouped, func(i, j int) bool {
		if sortField == "periode" || (plan.Tren != "" && sortField == dateField) {
			if sortDir == "desc" {
				return grouped[i].keyParts[0] > grouped[j].keyParts[0]
			}
			return grouped[i].keyParts[0] < grouped[j].keyParts[0]
		}
		vi, okI := lookupMetricVal(grouped[i].vals, sortField, metrics)
		vj, okJ := lookupMetricVal(grouped[j].vals, sortField, metrics)
		if okI && okJ && math.Abs(vi-vj) > 1e-9 {
			if sortDir == "asc" {
				return vi < vj
			}
			return vi > vj
		}
		if sortDir == "asc" {
			return grouped[i].label < grouped[j].label
		}
		return grouped[i].label > grouped[j].label
	})

	// Jika per_kelompok > 0 dan ada >= 2 kunci kelompok (mis. "barang terlaris per toko"), ambil top N per kelompok pertama!
	if plan.PerKelompok > 0 && len(groupKeys) >= 2 {
		seenCount := map[string]int{}
		var picked []groupedResult
		for _, g := range grouped {
			primary := g.keyParts[0]
			if seenCount[primary] >= plan.PerKelompok {
				continue
			}
			seenCount[primary]++
			picked = append(picked, g)
		}
		sort.Slice(picked, func(i, j int) bool {
			return picked[i].keyParts[0] < picked[j].keyParts[0]
		})
		grouped = picked
	}

	res.TotalBarisAsli = len(grouped)
	limit := plan.Batas
	if limit <= 0 {
		limit = 10
	}
	for i, g := range grouped {
		if i >= limit {
			break
		}
		for _, kp := range g.keyParts {
			res.AddAllowedEntity(kp)
			if len(kp) == 10 && kp[4] == '-' && kp[7] == '-' {
				res.AddAllowedDate(kp)
			}
		}
		var mParts []string
		for _, m := range metrics {
			al := metricAlias(m)
			v := g.vals[al]
			res.AddAllowedNumber(v)
			mParts = append(mParts, fmt.Sprintf("%s %s", humanMetricShort(m), formatMetricValue(m, v)))
		}
		res.Baris = append(res.Baris, TanyaResultRow{
			Peringkat: i + 1,
			Label:     g.label,
			Nilai:     g.vals,
			Display:   fmt.Sprintf("%s: %s", g.label, strings.Join(mParts, ", ")),
		})
	}
	res.Ditampilkan = len(res.Baris)
	return res, 200
}

// =============================================================================
// FUNGSI HITUNG METRIK & FORMATTER
// =============================================================================

func computeMetricsOnRows(rows []dataRow, metrics []TanyaMetric, srcName, start, end string) map[string]float64 {
	out := map[string]float64{}
	srcDef, _ := GetCatalogSource(srcName)
	dateField := srcDef.DateField

	for _, m := range metrics {
		al := metricAlias(m)
		switch m.Fungsi {
		case "count":
			out[al] = float64(len(rows))
		case "count_distinct":
			seen := map[string]bool{}
			for _, r := range rows {
				s := rowString(r, m.Field)
				if s != "" {
					seen[s] = true
				}
			}
			out[al] = float64(len(seen))
		case "sum":
			out[al] = sumField(rows, m.Field)
		case "avg":
			if len(rows) > 0 {
				out[al] = sumField(rows, m.Field) / float64(len(rows))
			}
		case "min":
			if len(rows) > 0 {
				mn := math.MaxFloat64
				for _, r := range rows {
					v := rowFloat(r, m.Field)
					if v < mn {
						mn = v
					}
				}
				if mn != math.MaxFloat64 {
					out[al] = mn
				}
			}
		case "max":
			if len(rows) > 0 {
				mx := -math.MaxFloat64
				for _, r := range rows {
					v := rowFloat(r, m.Field)
					if v > mx {
						mx = v
					}
				}
				if mx != -math.MaxFloat64 {
					out[al] = mx
				}
			}
		case "pct":
			if m.PembagiField != "" {
				num := sumField(rows, m.Field)
				den := sumField(rows, m.PembagiField)
				if den > 0 {
					out[al] = (num / den) * 100
				}
			} else {
				out[al] = 100
			}
		case "persentase_retur":
			var ret, kir float64
			switch srcName {
			case "nota":
				ret = sumField(rows, "jumlah_retur")
				kir = sumField(rows, "jumlah_kirim")
			case "nota_detail":
				ret = sumField(rows, "banyak_retur")
				kir = sumField(rows, "banyak_kirim")
			case "rangkuman", "rangkuman_toko":
				ret = sumField(rows, "retur")
				kir = sumField(rows, "kirim")
			case "rangkuman_barang":
				ret = sumField(rows, "qty_retur")
				kir = sumField(rows, "qty_kirim")
			default:
				if m.Field != "" && m.PembagiField != "" {
					ret = sumField(rows, m.Field)
					kir = sumField(rows, m.PembagiField)
				}
			}
			out[al] = calcReturnPct(ret, kir)
		case "avg_per_hari":
			total := sumField(rows, m.Field)
			activeDays := map[string]bool{}
			for _, r := range rows {
				if d := rowString(r, dateField); d != "" {
					activeDays[d] = true
				}
			}
			nActive := float64(len(activeDays))
			if nActive > 0 {
				out[al] = total / nActive
			}
			out[al+"_hari_aktif"] = nActive
			calDays := calendarDaysBetween(start, end)
			out[al+"_hari_kalender"] = calDays
			if calDays > 0 {
				out[al+"_kalender"] = total / calDays
			}
		}
	}
	return out
}

func sumField(rows []dataRow, field string) float64 {
	var s float64
	for _, r := range rows {
		s += rowFloat(r, field)
	}
	return s
}

func calendarDaysBetween(start, end string) float64 {
	sT, e1 := time.Parse("2006-01-02", normalizeDateOnly(start))
	eT, e2 := time.Parse("2006-01-02", normalizeDateOnly(end))
	if e1 != nil || e2 != nil || eT.Before(sT) {
		return 0
	}
	return math.Round(eT.Sub(sT).Hours()/24.0) + 1
}

func bucketDateByTrend(ymd, tren string) string {
	d := normalizeDateOnly(ymd)
	t, err := time.Parse("2006-01-02", d)
	if err != nil {
		return d
	}
	switch tren {
	case "hari":
		return d
	case "minggu":
		_, w := t.ISOWeek()
		// Tampilkan tanggal Senin awal minggu ISO agar jelas dengan tahun
		wd := int(t.Weekday())
		if wd == 0 {
			wd = 7
		}
		mon := t.AddDate(0, 0, -(wd - 1))
		return fmt.Sprintf("Minggu %02d (%s)", w, mon.Format("2006-01-02"))
	case "bulan":
		return fmt.Sprintf("%s %d", namaBulanPenuh[int(t.Month())], t.Year())
	}
	return d
}

func metricAlias(m TanyaMetric) string {
	if m.Alias != "" {
		return m.Alias
	}
	if m.Fungsi == "persentase_retur" {
		return "persentase_retur"
	}
	if m.Field == "" || m.Field == "*" {
		return m.Fungsi
	}
	return m.Fungsi + "_" + m.Field
}

func lookupMetricVal(vals map[string]float64, field string, metrics []TanyaMetric) (float64, bool) {
	if v, ok := vals[field]; ok {
		return v, true
	}
	for _, m := range metrics {
		if m.Field == field || m.Alias == field {
			if v, ok := vals[metricAlias(m)]; ok {
				return v, true
			}
		}
	}
	if len(metrics) > 0 {
		if v, ok := vals[metricAlias(metrics[0])]; ok {
			return v, true
		}
	}
	return 0, false
}

func defaultMetricsForSource(srcName string) []TanyaMetric {
	switch srcName {
	case "nota":
		return []TanyaMetric{{Fungsi: "count", Field: "id", Alias: "jumlah_nota"}, {Fungsi: "sum", Field: "total_bayar", Alias: "total_pendapatan"}}
	case "nota_detail":
		return []TanyaMetric{{Fungsi: "sum", Field: "qty_laku", Alias: "total_laku"}, {Fungsi: "sum", Field: "nilai_laku", Alias: "total_nilai"}}
	case "pesanan":
		return []TanyaMetric{{Fungsi: "count", Field: "id", Alias: "jumlah_pesanan"}, {Fungsi: "sum", Field: "pendapatan", Alias: "total_pendapatan"}}
	case "pesanan_detail":
		return []TanyaMetric{{Fungsi: "sum", Field: "banyak", Alias: "total_qty"}, {Fungsi: "sum", Field: "subtotal", Alias: "total_rupiah"}}
	case "kas":
		return []TanyaMetric{{Fungsi: "sum", Field: "nominal", Alias: "total_nominal"}, {Fungsi: "count", Field: "id", Alias: "jumlah_transaksi"}}
	case "pembelian":
		return []TanyaMetric{{Fungsi: "sum", Field: "total_biaya", Alias: "total_biaya"}, {Fungsi: "count", Field: "id", Alias: "jumlah_pembelian"}}
	case "pembelian_detail":
		return []TanyaMetric{{Fungsi: "sum", Field: "subtotal", Alias: "total_biaya"}, {Fungsi: "avg", Field: "harga_beli_satuan", Alias: "rata_harga"}}
	case "bahan":
		return []TanyaMetric{{Fungsi: "sum", Field: "nilai_persediaan", Alias: "total_persediaan"}, {Fungsi: "count", Field: "id", Alias: "jumlah_bahan"}}
	case "produksi_masak":
		return []TanyaMetric{{Fungsi: "sum", Field: "jumlah_batch", Alias: "total_batch"}, {Fungsi: "sum", Field: "total_adonan", Alias: "total_adonan"}}
	case "produksi_matang":
		return []TanyaMetric{{Fungsi: "sum", Field: "qty_matang", Alias: "total_matang"}}
	case "barang_rusak":
		return []TanyaMetric{{Fungsi: "sum", Field: "qty", Alias: "total_rusak"}}
	case "rangkuman_toko":
		return []TanyaMetric{{Fungsi: "sum", Field: "pendapatan", Alias: "pendapatan"}, {Fungsi: "persentase_retur", Alias: "persentase_retur"}}
	case "rangkuman_barang":
		return []TanyaMetric{{Fungsi: "sum", Field: "qty_laku", Alias: "qty_laku"}, {Fungsi: "persentase_retur", Alias: "persentase_retur"}}
	case "rangkuman_pesanan":
		return []TanyaMetric{{Fungsi: "sum", Field: "pendapatan", Alias: "pendapatan"}, {Fungsi: "sum", Field: "total_nota", Alias: "total_nota"}}
	case "aset_rincian":
		return []TanyaMetric{{Fungsi: "sum", Field: "nominal", Alias: "total_nominal"}, {Fungsi: "count", Field: "no_nota", Alias: "jumlah_nota"}}
	default:
		return []TanyaMetric{{Fungsi: "count", Field: "*", Alias: "jumlah"}}
	}
}

func defaultSortFieldForDaftar(srcName string) string {
	switch srcName {
	case "aset_rincian":
		return "umur_hari"
	case "bahan":
		return "harga_saat_ini"
	case "pembelian_detail":
		return "tanggal"
	case "nota", "pesanan", "kunjungan_toko":
		return "tanggal_kirim"
	case "kas", "pembelian", "opname", "barang_rusak", "pecah_barang", "produksi_masak", "produksi_matang":
		return "tanggal"
	case "aset_riwayat":
		return "bulan"
	default:
		return "id"
	}
}

func defaultNumericFieldForSource(srcName string) string {
	switch srcName {
	case "nota":
		return "total_bayar"
	case "nota_detail":
		return "nilai_laku"
	case "pesanan":
		return "sisa_tagihan"
	case "pesanan_detail":
		return "subtotal"
	case "kas":
		return "nominal"
	case "pembelian":
		return "total_biaya"
	case "pembelian_detail":
		return "harga_beli_satuan"
	case "bahan":
		return "harga_saat_ini"
	case "aset_rincian":
		return "nominal"
	case "produksi_masak":
		return "jumlah_batch"
	case "produksi_matang":
		return "qty_matang"
	case "barang_rusak":
		return "qty"
	case "opname":
		return "selisih"
	case "rangkuman_toko", "rangkuman_pesanan":
		return "pendapatan"
	case "rangkuman_barang":
		return "qty_laku"
	case "kunjungan_toko":
		return "total_bayar"
	}
	return ""
}

func sortRowsByField(rows []dataRow, field, dir string) {
	if field == "" {
		return
	}
	sort.SliceStable(rows, func(i, j int) bool {
		fi, okI := toFloat(rows[i][field])
		fj, okJ := toFloat(rows[j][field])
		if okI && okJ {
			if dir == "asc" {
				return fi < fj
			}
			return fi > fj
		}
		si := strings.ToLower(rowString(rows[i], field))
		sj := strings.ToLower(rowString(rows[j], field))
		if dir == "asc" {
			return si < sj
		}
		return si > sj
	})
}

func isRupiahField(field string) bool {
	f := strings.ToLower(field)
	for _, kw := range []string{"bayar", "nominal", "biaya", "harga", "subtotal", "pendapatan", "kirim", "retur", "diskon", "voucher", "kas", "piutang", "hutang", "persediaan", "aset", "prive", "laba", "ongkir", "uang_muka", "sisa_tagihan", "nilai_laku"} {
		if f == kw || strings.Contains(f, kw) {
			// Kecualikan field qty_kirim, qty_retur, banyak_kirim, banyak_retur, persentase_retur
			if strings.HasPrefix(f, "qty_") || strings.HasPrefix(f, "banyak_") || strings.Contains(f, "persentase") {
				return false
			}
			return true
		}
	}
	return false
}

func formatFieldValue(field string, v float64) string {
	f := strings.ToLower(field)
	if strings.Contains(f, "persentase") || strings.Contains(f, "persen") {
		return fmt.Sprintf("%.2f%%", v)
	}
	if isRupiahField(f) {
		return FormatRupiah(v)
	}
	if strings.Contains(f, "umur_hari") {
		return FormatAngka(v) + " hari"
	}
	if strings.Contains(f, "batch") {
		return FormatAngka(v) + " batch"
	}
	return FormatAngka(v)
}

func formatMetricValue(m TanyaMetric, v float64) string {
	switch m.Fungsi {
	case "count", "count_distinct":
		return FormatAngka(v)
	case "pct", "persentase_retur":
		return fmt.Sprintf("%.2f%%", v)
	default:
		return formatFieldValue(m.Field, v)
	}
}

func humanFieldName(f string) string {
	return strings.ReplaceAll(strings.TrimSpace(f), "_", " ")
}

func humanMetricLabel(m TanyaMetric) string {
	if m.Fungsi == "persentase_retur" {
		return "Persentase Retur"
	}
	prefix := map[string]string{
		"count":          "Jumlah",
		"count_distinct": "Jumlah Unik",
		"sum":            "Total",
		"avg":            "Rata-rata",
		"min":            "Minimum",
		"max":            "Maksimum",
		"pct":            "Persentase",
		"avg_per_hari":   "Rata-rata per Hari",
	}[m.Fungsi]
	if m.Field == "" || m.Field == "*" {
		return prefix
	}
	return strings.TrimSpace(prefix + " " + humanFieldName(m.Field))
}

func humanMetricShort(m TanyaMetric) string {
	if m.Alias != "" {
		return humanFieldName(m.Alias)
	}
	return humanMetricLabel(m)
}
