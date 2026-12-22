package asisten

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

func matchTokoFromRef(query string, ref ReferenceData) (*RefToko, []RefToko) {
	cands := make([]MatchCandidate, 0, len(ref.Tokos))
	byID := make(map[uint]RefToko, len(ref.Tokos))
	for _, t := range ref.Tokos {
		cands = append(cands, MatchCandidate{ID: t.ID, Name: t.NamaToko})
		byID[t.ID] = t
	}
	hit, amb := MatchEntity(query, cands)
	if hit != nil {
		t := byID[hit.ID]
		return &t, nil
	}
	var out []RefToko
	for _, a := range amb {
		out = append(out, byID[a.ID])
	}
	return nil, out
}

func matchBarangFromRef(query string, ref ReferenceData) (*RefBarang, []RefBarang) {
	cands := make([]MatchCandidate, 0, len(ref.Barangs))
	byID := make(map[uint]RefBarang, len(ref.Barangs))
	for _, b := range ref.Barangs {
		cands = append(cands, MatchCandidate{ID: b.ID, Name: b.NamaBarang})
		byID[b.ID] = b
	}
	hit, amb := MatchEntity(query, cands)
	if hit != nil {
		b := byID[hit.ID]
		return &b, nil
	}
	var out []RefBarang
	for _, a := range amb {
		out = append(out, byID[a.ID])
	}
	return nil, out
}

func matchBahanFromRef(query string, ref ReferenceData) (*RefBahan, []RefBahan) {
	cands := make([]MatchCandidate, 0, len(ref.Bahans))
	byID := make(map[uint]RefBahan, len(ref.Bahans))
	for _, b := range ref.Bahans {
		cands = append(cands, MatchCandidate{ID: b.ID, Name: b.NamaBahan})
		byID[b.ID] = b
	}
	hit, amb := MatchEntity(query, cands)
	if hit != nil {
		b := byID[hit.ID]
		return &b, nil
	}
	var out []RefBahan
	for _, a := range amb {
		out = append(out, byID[a.ID])
	}
	return nil, out
}

func formatStokBahan(b RefBahan) string {
	base := fmt.Sprintf("%s %s", FormatAngka(b.Stok), b.Satuan)
	if b.SatuanTerpilih != "" && !strings.EqualFold(b.SatuanTerpilih, b.Satuan) {
		for _, k := range b.Konversi {
			if strings.EqualFold(k.NamaSatuan, b.SatuanTerpilih) && k.NilaiKonversi > 0 {
				converted := b.Stok / k.NilaiKonversi
				return fmt.Sprintf("%s %s (%s)", FormatAngka(converted), k.NamaSatuan, base)
			}
		}
	}
	return base
}

func handleBacaNotas(ctx context.Context, uc UserContext, params map[string]interface{}, ref ReferenceData) (AsistenResponse, int) {
	startDate := getParamString(params, "start_date", "start", "tanggal")
	endDate := getParamString(params, "end_date", "end")
	if startDate != "" && endDate == "" {
		endDate = startDate
	}

	path := "/api/notas"
	if startDate != "" && endDate != "" {
		path += fmt.Sprintf("?start_date=%s&end_date=%s", url.QueryEscape(startDate), url.QueryEscape(endDate))
	}

	resp, err := CallInternalAPI(ctx, http.MethodGet, path, uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil data nota."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}

	var notas []struct {
		ID               uint    `json:"ID"`
		NoNota           string  `json:"NoNota"`
		TokoID           uint    `json:"TokoID"`
		NamaTokoSnapshot string  `json:"NamaTokoSnapshot"`
		TanggalKirim     string  `json:"TanggalKirim"`
		JumlahKirim      float64 `json:"JumlahKirim"`
		JumlahRetur      float64 `json:"JumlahRetur"`
		TotalBayar       float64 `json:"TotalBayar"`
		Status           string  `json:"Status"`
		IsLunas          bool    `json:"is_lunas"`
	}
	_ = json.Unmarshal(resp.Body, &notas)

	tokoFilter := getParamString(params, "toko", "nama_toko")
	var matchedTokoID uint
	var matchedTokoName string
	if tokoFilter != "" {
		hit, amb := matchTokoFromRef(tokoFilter, ref)
		if hit != nil {
			matchedTokoID = hit.ID
			matchedTokoName = hit.NamaToko
		} else if len(amb) > 1 {
			btns := make([]TombolPilihan, 0, len(amb))
			for _, t := range amb {
				btns = append(btns, TombolPilihan{Label: t.NamaToko, Nilai: fmt.Sprintf("baca:notas:toko:%d", t.ID)})
			}
			return AsistenResponse{
				Status: "tanya_balik",
				Pesan:  fmt.Sprintf("Ada beberapa toko yang mirip dengan '%s'. Maksudnya yang mana?", tokoFilter),
				Tombol: btns,
			}, 200
		}
	}

	lunasVal, hasLunas := getParamBool(params, "is_lunas", "lunas")
	statusFilter := strings.ToUpper(getParamString(params, "status"))

	var filtered []struct {
		ID               uint
		NoNota           string
		NamaTokoSnapshot string
		TanggalKirim     string
		TotalBayar       float64
		Status           string
		IsLunas          bool
	}
	totalNominal := 0.0
	for _, n := range notas {
		if matchedTokoID != 0 {
			if n.TokoID != matchedTokoID {
				continue
			}
		} else if tokoFilter != "" {
			if !strings.Contains(strings.ToLower(n.NamaTokoSnapshot), strings.ToLower(tokoFilter)) {
				continue
			}
		}
		if hasLunas {
			if n.IsLunas != lunasVal {
				continue
			}
			if !lunasVal && n.Status == "DIBATALKAN" {
				continue
			}
		}
		if statusFilter != "" && strings.ToUpper(n.Status) != statusFilter {
			continue
		}
		filtered = append(filtered, struct {
			ID               uint
			NoNota           string
			NamaTokoSnapshot string
			TanggalKirim     string
			TotalBayar       float64
			Status           string
			IsLunas          bool
		}{n.ID, n.NoNota, n.NamaTokoSnapshot, n.TanggalKirim, n.TotalBayar, n.Status, n.IsLunas})
		totalNominal += n.TotalBayar
	}

	periode := FormatPeriodeIndo(startDate, endDate)

	if len(filtered) == 0 {
		var filterParts []string
		if matchedTokoName != "" {
			filterParts = append(filterParts, matchedTokoName)
		} else if tokoFilter != "" {
			filterParts = append(filterParts, "'"+tokoFilter+"'")
		}
		if hasLunas && !lunasVal {
			filterParts = append(filterParts, "belum lunas")
		} else if hasLunas && lunasVal {
			filterParts = append(filterParts, "lunas")
		}
		if statusFilter != "" {
			filterParts = append(filterParts, statusFilter)
		}
		if periode != "" {
			msg := fmt.Sprintf("Tidak ada data untuk %s", periode)
			if len(filterParts) > 0 {
				msg += " (" + strings.Join(filterParts, ", ") + ")"
			}
			return AsistenResponse{Status: "dibaca", Aksi: "baca_notas", Pesan: msg + "."}, 200
		}
		ket := "Tidak ada data nota"
		if len(filterParts) > 0 {
			ket += " untuk " + strings.Join(filterParts, ", ")
		}
		return AsistenResponse{Status: "dibaca", Aksi: "baca_notas", Pesan: ket + "."}, 200
	}

	var b strings.Builder
	judul := fmt.Sprintf("Ditemukan %d nota", len(filtered))
	if matchedTokoName != "" {
		judul += " untuk " + matchedTokoName
	}
	if periode != "" {
		judul += " (" + periode + ")"
	}
	if hasLunas && !lunasVal {
		judul += " [belum lunas]"
	} else if hasLunas && lunasVal {
		judul += " [lunas]"
	}
	b.WriteString(judul + fmt.Sprintf(" — Total: %s\n", FormatRupiah(totalNominal)))

	limit := 10
	if len(filtered) < limit {
		limit = len(filtered)
	}
	for i := 0; i < limit; i++ {
		n := filtered[i]
		stLunas := "Belum Lunas"
		if n.IsLunas {
			stLunas = "Lunas"
		}
		b.WriteString(fmt.Sprintf("• %s | %s | %s | %s (%s, %s)\n",
			n.NoNota, n.NamaTokoSnapshot, FormatTanggalIndo(n.TanggalKirim), FormatRupiah(n.TotalBayar), n.Status, stLunas))
	}
	if len(filtered) > limit {
		b.WriteString(fmt.Sprintf("...dan %d nota lainnya.", len(filtered)-limit))
	}
	return AsistenResponse{Status: "dibaca", Aksi: "baca_notas", Pesan: strings.TrimSpace(b.String())}, 200
}

func handleBacaDetailNota(ctx context.Context, uc UserContext, params map[string]interface{}, ref ReferenceData) (AsistenResponse, int) {
	notaID, hasID := getParamInt(params, "nota_id", "id")
	if !hasID || notaID <= 0 {
		// Cari lewat GET /api/notas berdasarkan no_nota atau toko+tanggal
		noNota := getParamString(params, "no_nota")
		toko := getParamString(params, "toko", "nama_toko")
		tgl := getParamString(params, "tanggal", "tanggal_kirim")
		rList, err := CallInternalAPI(ctx, http.MethodGet, "/api/notas", uc.Token, nil)
		if err != nil || rList.StatusCode != 200 {
			return AsistenResponse{Status: "gagal", Pesan: "Gagal mencari nota tersebut."}, 500
		}
		var list []struct {
			ID               uint   `json:"ID"`
			NoNota           string `json:"NoNota"`
			TokoID           uint   `json:"TokoID"`
			NamaTokoSnapshot string `json:"NamaTokoSnapshot"`
			TanggalKirim     string `json:"TanggalKirim"`
		}
		_ = json.Unmarshal(rList.Body, &list)
		var tokoID uint
		if toko != "" {
			if hit, _ := matchTokoFromRef(toko, ref); hit != nil {
				tokoID = hit.ID
			}
		}
		for _, item := range list {
			if noNota != "" && strings.EqualFold(strings.TrimSpace(item.NoNota), noNota) {
				notaID = int(item.ID)
				break
			}
			if tokoID != 0 && item.TokoID == tokoID {
				if tgl == "" || strings.HasPrefix(item.TanggalKirim, tgl) {
					notaID = int(item.ID)
					break
				}
			}
		}
		if notaID <= 0 {
			if tgl != "" {
				return AsistenResponse{Status: "dibaca", Aksi: "baca_detail_nota", Pesan: fmt.Sprintf("Tidak ada data untuk %s (nota yang dimaksud tidak ditemukan).", FormatTanggalIndo(tgl))}, 200
			}
			return AsistenResponse{Status: "dibaca", Aksi: "baca_detail_nota", Pesan: "Nota yang dimaksud tidak ditemukan. Sebutkan nomor nota atau nama toko beserta tanggalnya."}, 200
		}
	}

	resp, err := CallInternalAPI(ctx, http.MethodGet, fmt.Sprintf("/api/notas/%d", notaID), uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil detail nota."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}

	var n struct {
		ID               uint    `json:"ID"`
		NoNota           string  `json:"NoNota"`
		NamaTokoSnapshot string  `json:"NamaTokoSnapshot"`
		TanggalKirim     string  `json:"TanggalKirim"`
		Status           string  `json:"Status"`
		IsLunas          bool    `json:"is_lunas"`
		JumlahKirim      float64 `json:"JumlahKirim"`
		JumlahRetur      float64 `json:"JumlahRetur"`
		TotalDiskon      float64 `json:"total_diskon"`
		TotalVoucher     float64 `json:"total_voucher"`
		TotalBayar       float64 `json:"TotalBayar"`
		Details          []struct {
			NamaBarangSnapshot string  `json:"NamaBarangSnapshot"`
			BanyakKirim        int     `json:"BanyakKirim"`
			BanyakRetur        int     `json:"BanyakRetur"`
			HargaJual          float64 `json:"HargaJual"`
			HargaKirim         float64 `json:"HargaKirim"`
			HargaRetur         float64 `json:"HargaRetur"`
		} `json:"Details"`
	}
	_ = json.Unmarshal(resp.Body, &n)

	stLunas := "Belum Lunas"
	if n.IsLunas {
		stLunas = "Lunas"
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("Detail Nota %s (#%d)\nToko: %s | Tanggal: %s\nStatus: %s | Pembayaran: %s\n\nRincian barang:\n",
		n.NoNota, n.ID, n.NamaTokoSnapshot, FormatTanggalIndo(n.TanggalKirim), n.Status, stLunas))
	for _, d := range n.Details {
		b.WriteString(fmt.Sprintf("• %s: kirim %d, retur %d @ %s\n", d.NamaBarangSnapshot, d.BanyakKirim, d.BanyakRetur, FormatRupiah(d.HargaJual)))
	}
	b.WriteString(fmt.Sprintf("\nKirim: %s | Retur: %s", FormatRupiah(n.JumlahKirim), FormatRupiah(n.JumlahRetur)))
	if n.TotalDiskon > 0 || n.TotalVoucher > 0 {
		b.WriteString(fmt.Sprintf(" | Diskon: %s | Voucher: %s", FormatRupiah(n.TotalDiskon), FormatRupiah(n.TotalVoucher)))
	}
	b.WriteString(fmt.Sprintf("\nTotal Bayar: %s", FormatRupiah(n.TotalBayar)))

	return AsistenResponse{Status: "dibaca", Aksi: "baca_detail_nota", Pesan: b.String()}, 200
}

func handleBacaCatatanBesar(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) (AsistenResponse, int) {
	tgl := getParamString(params, "tanggal")
	if tgl == "" {
		tgl = TodayWIB()
	}
	siklus := getParamString(params, "siklus")
	q := "?tanggal=" + url.QueryEscape(tgl)
	if siklus != "" {
		q += "&siklus=" + url.QueryEscape(siklus)
	}

	resp, err := CallInternalAPI(ctx, http.MethodGet, "/api/catatan-besar"+q, uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil catatan besar."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}

	var rows []struct {
		NamaBarang string  `json:"nama_barang"`
		NamaToko   string  `json:"nama_toko"`
		QtyKirim   int     `json:"qty_kirim"`
		QtyRetur   int     `json:"qty_retur"`
		HargaKirim float64 `json:"harga_kirim"`
		HargaRetur float64 `json:"harga_retur"`
	}
	_ = json.Unmarshal(resp.Body, &rows)

	var totalKirim, totalRetur float64
	var activeRows int
	tokoSum := map[string][2]int{}
	for _, r := range rows {
		if r.QtyKirim == 0 && r.QtyRetur == 0 {
			continue
		}
		activeRows++
		totalKirim += r.HargaKirim
		totalRetur += r.HargaRetur
		v := tokoSum[r.NamaToko]
		v[0] += r.QtyKirim
		v[1] += r.QtyRetur
		tokoSum[r.NamaToko] = v
	}

	if activeRows == 0 {
		return AsistenResponse{Status: "dibaca", Aksi: "baca_catatan_besar", Pesan: fmt.Sprintf("Tidak ada data untuk %s (Catatan Besar).", FormatTanggalIndo(tgl))}, 200
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("Catatan Besar %s:\nTotal Kirim: %s | Total Retur: %s | Bersih: %s\n",
		FormatTanggalIndo(tgl), FormatRupiah(totalKirim), FormatRupiah(totalRetur), FormatRupiah(totalKirim-totalRetur)))
	names := make([]string, 0, len(tokoSum))
	for k := range tokoSum {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, name := range names {
		v := tokoSum[name]
		b.WriteString(fmt.Sprintf("• %s: kirim %d pcs, retur %d pcs\n", name, v[0], v[1]))
	}
	return AsistenResponse{Status: "dibaca", Aksi: "baca_catatan_besar", Pesan: strings.TrimSpace(b.String())}, 200
}

func handleBacaRangkuman(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) (AsistenResponse, int) {
	start := getParamString(params, "start", "start_date")
	end := getParamString(params, "end", "end_date")
	if start == "" {
		start = StartOfMonthWIB()
	}
	if end == "" {
		end = TodayWIB()
	}

	path := fmt.Sprintf("/api/rangkuman?start=%s&end=%s", url.QueryEscape(start), url.QueryEscape(end))
	resp, err := CallInternalAPI(ctx, http.MethodGet, path, uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil rangkuman penjualan."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}

	var data struct {
		Kirim      float64 `json:"kirim"`
		Retur      float64 `json:"retur"`
		Diskon     float64 `json:"diskon"`
		Pendapatan float64 `json:"pendapatan"`
		Persentase float64 `json:"persentase"`
		PerToko    []struct {
			Nama       string  `json:"nama"`
			Pendapatan float64 `json:"pendapatan"`
			Persentase float64 `json:"persentase"`
		} `json:"perToko"`
	}
	_ = json.Unmarshal(resp.Body, &data)

	periode := FormatPeriodeIndo(start, end)
	if data.Kirim == 0 && data.Retur == 0 && data.Diskon == 0 && data.Pendapatan == 0 {
		return AsistenResponse{Status: "dibaca", Aksi: "baca_rangkuman", Pesan: fmt.Sprintf("Tidak ada data untuk %s (Rangkuman Penjualan).", periode)}, 200
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("Rangkuman Penjualan (%s):\n", periode))
	b.WriteString(fmt.Sprintf("• Total Kirim: %s\n• Total Retur: %s (%.1f%%)\n• Diskon/Voucher: %s\n• Pendapatan Bersih: %s",
		FormatRupiah(data.Kirim), FormatRupiah(data.Retur), data.Persentase, FormatRupiah(data.Diskon), FormatRupiah(data.Pendapatan)))

	sort.Slice(data.PerToko, func(i, j int) bool { return data.PerToko[i].Pendapatan > data.PerToko[j].Pendapatan })
	shown := 0
	for _, t := range data.PerToko {
		if t.Pendapatan <= 0 {
			continue
		}
		if shown == 0 {
			b.WriteString("\n\nTop Toko:")
		}
		if shown < 5 {
			b.WriteString(fmt.Sprintf("\n• %s: %s (retur %.1f%%)", t.Nama, FormatRupiah(t.Pendapatan), t.Persentase))
			shown++
		}
	}
	return AsistenResponse{Status: "dibaca", Aksi: "baca_rangkuman", Pesan: b.String()}, 200
}

func handleBacaRangkumanPerToko(ctx context.Context, uc UserContext, params map[string]interface{}, ref ReferenceData) (AsistenResponse, int) {
	tokoQ := getParamString(params, "toko", "nama_toko")
	if tokoQ == "" {
		return AsistenResponse{Status: "tanya_balik", Pesan: "Rangkuman untuk toko mana yang ingin dilihat?"}, 200
	}
	hit, amb := matchTokoFromRef(tokoQ, ref)
	if hit == nil {
		if len(amb) > 0 {
			btns := make([]TombolPilihan, 0, len(amb))
			for _, t := range amb {
				btns = append(btns, TombolPilihan{Label: t.NamaToko, Nilai: fmt.Sprintf("baca:rangkuman_toko:%d", t.ID)})
			}
			return AsistenResponse{Status: "tanya_balik", Pesan: fmt.Sprintf("Toko '%s' mirip dengan beberapa nama. Pilih salah satu:", tokoQ), Tombol: btns}, 200
		}
		return AsistenResponse{Status: "dibaca", Pesan: fmt.Sprintf("Toko '%s' tidak ditemukan.", tokoQ)}, 200
	}

	start := getParamString(params, "start", "start_date")
	end := getParamString(params, "end", "end_date")
	if start == "" {
		start = StartOfMonthWIB()
	}
	if end == "" {
		end = TodayWIB()
	}

	path := fmt.Sprintf("/api/rangkuman-per-toko?start=%s&end=%s&toko_id=%d", url.QueryEscape(start), url.QueryEscape(end), hit.ID)
	resp, err := CallInternalAPI(ctx, http.MethodGet, path, uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil rangkuman toko."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}

	var rows []struct {
		NamaBarang string  `json:"nama_barang"`
		QtyKirim   float64 `json:"total_kirim"`
		QtyRetur   float64 `json:"total_retur"`
		QtyLaku    float64 `json:"total_laku"`
		Persentase float64 `json:"persentase"`
	}
	_ = json.Unmarshal(resp.Body, &rows)
	periode := FormatPeriodeIndo(start, end)
	if len(rows) == 0 {
		return AsistenResponse{Status: "dibaca", Aksi: "baca_rangkuman_per_toko", Pesan: fmt.Sprintf("Tidak ada data untuk %s (%s).", periode, hit.NamaToko)}, 200
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("Rangkuman %s (%s):\n", hit.NamaToko, periode))
	for _, r := range rows {
		b.WriteString(fmt.Sprintf("• %s: kirim %s, retur %s, laku %s (retur %.1f%%)\n",
			r.NamaBarang, FormatAngka(r.QtyKirim), FormatAngka(r.QtyRetur), FormatAngka(r.QtyLaku), r.Persentase))
	}
	return AsistenResponse{Status: "dibaca", Aksi: "baca_rangkuman_per_toko", Pesan: strings.TrimSpace(b.String())}, 200
}

func handleBacaDashboardSales(ctx context.Context, uc UserContext, _ map[string]interface{}, _ ReferenceData) (AsistenResponse, int) {
	resp, err := CallInternalAPI(ctx, http.MethodGet, "/api/sales/dashboard", uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil dashboard sales."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}
	var data struct {
		Aktif   []struct{ NoNota, NamaTokoSnapshot string } `json:"aktif"`
		Tugas   []struct{ NoNota, NamaTokoSnapshot string } `json:"tugas"`
		TugasPO []struct{ NoNota, NamaPemesan string }      `json:"tugas_po"`
	}
	_ = json.Unmarshal(resp.Body, &data)
	msg := fmt.Sprintf("Dashboard Sales:\n• Nota aktif 8 jam terakhir: %d\n• Tugas retur reguler: %d\n• Tugas pesanan (PO): %d",
		len(data.Aktif), len(data.Tugas), len(data.TugasPO))
	return AsistenResponse{Status: "dibaca", Aksi: "baca_dashboard_sales", Pesan: msg}, 200
}

func handleBacaKunjunganToko(ctx context.Context, uc UserContext, params map[string]interface{}, ref ReferenceData) (AsistenResponse, int) {
	tokoQ := getParamString(params, "toko", "nama_toko")
	if tokoQ == "" {
		return AsistenResponse{Status: "tanya_balik", Pesan: "Kunjungan toko mana yang ingin dicek?"}, 200
	}
	hit, amb := matchTokoFromRef(tokoQ, ref)
	if hit == nil {
		if len(amb) > 0 {
			btns := make([]TombolPilihan, 0, len(amb))
			for _, t := range amb {
				btns = append(btns, TombolPilihan{Label: t.NamaToko, Nilai: fmt.Sprintf("baca:kunjungan:%d", t.ID)})
			}
			return AsistenResponse{Status: "tanya_balik", Pesan: "Pilih toko yang dimaksud:", Tombol: btns}, 200
		}
		return AsistenResponse{Status: "dibaca", Pesan: fmt.Sprintf("Toko '%s' tidak ditemukan.", tokoQ)}, 200
	}
	resp, err := CallInternalAPI(ctx, http.MethodGet, fmt.Sprintf("/api/sales/kunjungan/%d", hit.ID), uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengecek kunjungan toko."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}
	var list []struct {
		NoNota       string  `json:"NoNota"`
		TanggalKirim string  `json:"TanggalKirim"`
		TotalBayar   float64 `json:"TotalBayar"`
	}
	_ = json.Unmarshal(resp.Body, &list)
	if len(list) == 0 {
		return AsistenResponse{Status: "dibaca", Aksi: "baca_kunjungan_toko", Pesan: fmt.Sprintf("Toko %s bersih — tidak ada nota KIRIM yang belum retur.", hit.NamaToko)}, 200
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("Toko %s punya %d nota belum selesai retur:\n", hit.NamaToko, len(list)))
	for _, n := range list {
		b.WriteString(fmt.Sprintf("• %s (%s) — %s\n", n.NoNota, FormatTanggalIndo(n.TanggalKirim), FormatRupiah(n.TotalBayar)))
	}
	return AsistenResponse{Status: "dibaca", Aksi: "baca_kunjungan_toko", Pesan: strings.TrimSpace(b.String())}, 200
}

func handleBacaPesananCatatan(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) (AsistenResponse, int) {
	tgl := getParamString(params, "tanggal")
	if tgl == "" {
		tgl = TodayWIB()
	}
	resp, err := CallInternalAPI(ctx, http.MethodGet, "/api/pesanan/catatan?tanggal="+url.QueryEscape(tgl), uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil catatan pesanan."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}
	var rows []struct {
		NamaBarangBebas  string  `json:"nama_barang_bebas"`
		NamaToko         string  `json:"nama_toko"`
		JenisPengambilan string  `json:"jenis_pengambilan"`
		TotalBanyak      int     `json:"total_banyak"`
		TotalRupiah      float64 `json:"total_rupiah"`
	}
	_ = json.Unmarshal(resp.Body, &rows)
	if len(rows) == 0 {
		return AsistenResponse{Status: "dibaca", Aksi: "baca_pesanan_catatan", Pesan: fmt.Sprintf("Tidak ada data untuk %s (Catatan Pesanan).", FormatTanggalIndo(tgl))}, 200
	}
	var b strings.Builder
	total := 0.0
	b.WriteString(fmt.Sprintf("Catatan Pesanan %s:\n", FormatTanggalIndo(tgl)))
	for _, r := range rows {
		total += r.TotalRupiah
		lokasi := r.NamaToko
		if lokasi == "" {
			lokasi = r.JenisPengambilan
		}
		b.WriteString(fmt.Sprintf("• %s (%s): %d pcs — %s\n", r.NamaBarangBebas, lokasi, r.TotalBanyak, FormatRupiah(r.TotalRupiah)))
	}
	b.WriteString("Total: " + FormatRupiah(total))
	return AsistenResponse{Status: "dibaca", Aksi: "baca_pesanan_catatan", Pesan: b.String()}, 200
}

func handleBacaPesananRiwayat(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) (AsistenResponse, int) {
	start := getParamString(params, "start_date", "start")
	end := getParamString(params, "end_date", "end")
	if start != "" && end == "" {
		end = start
	}
	path := "/api/pesanan/riwayat"
	if start != "" && end != "" {
		path += fmt.Sprintf("?start_date=%s&end_date=%s", url.QueryEscape(start), url.QueryEscape(end))
	}
	resp, err := CallInternalAPI(ctx, http.MethodGet, path, uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil riwayat pesanan."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}
	var list []struct {
		ID               uint    `json:"ID"`
		NoNota           string  `json:"NoNota"`
		NamaPemesan      string  `json:"NamaPemesan"`
		NamaTokoSnapshot string  `json:"NamaTokoSnapshot"`
		TanggalKirim     string  `json:"TanggalKirim"`
		TotalBayar       float64 `json:"TotalBayar"`
		Status           string  `json:"Status"`
		IsLunas          bool    `json:"is_lunas"`
	}
	_ = json.Unmarshal(resp.Body, &list)
	pemesanF := strings.ToLower(getParamString(params, "pemesan", "toko"))
	lunasVal, hasLunas := getParamBool(params, "is_lunas", "lunas")

	var filtered []string
	total := 0.0
	for _, p := range list {
		if pemesanF != "" && !strings.Contains(strings.ToLower(p.NamaPemesan+" "+p.NamaTokoSnapshot), pemesanF) {
			continue
		}
		if hasLunas && p.IsLunas != lunasVal {
			continue
		}
		total += p.TotalBayar
		st := "Belum Lunas"
		if p.IsLunas {
			st = "Lunas"
		}
		if len(filtered) < 10 {
			filtered = append(filtered, fmt.Sprintf("• %s | %s (%s) | %s | %s (%s, %s)",
				p.NoNota, p.NamaPemesan, p.NamaTokoSnapshot, FormatTanggalIndo(p.TanggalKirim), FormatRupiah(p.TotalBayar), p.Status, st))
		}
	}
	periode := FormatPeriodeIndo(start, end)
	if len(filtered) == 0 {
		if periode != "" {
			return AsistenResponse{Status: "dibaca", Aksi: "baca_pesanan_riwayat", Pesan: fmt.Sprintf("Tidak ada data untuk %s (Riwayat Pesanan).", periode)}, 200
		}
		return AsistenResponse{Status: "dibaca", Aksi: "baca_pesanan_riwayat", Pesan: "Tidak ada data riwayat pesanan sesuai filter tersebut."}, 200
	}
	header := fmt.Sprintf("Riwayat Pesanan (Total: %s):", FormatRupiah(total))
	if periode != "" {
		header = fmt.Sprintf("Riwayat Pesanan (%s — Total: %s):", periode, FormatRupiah(total))
	}
	return AsistenResponse{
		Status: "dibaca",
		Aksi:   "baca_pesanan_riwayat",
		Pesan:  header + "\n" + strings.Join(filtered, "\n"),
	}, 200
}

func handleBacaPesananRangkuman(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) (AsistenResponse, int) {
	start := getParamString(params, "start", "start_date")
	end := getParamString(params, "end", "end_date")
	if start == "" {
		start = StartOfMonthWIB()
	}
	if end == "" {
		end = TodayWIB()
	}
	path := fmt.Sprintf("/api/pesanan/rangkuman-bulanan?start=%s&end=%s", url.QueryEscape(start), url.QueryEscape(end))
	resp, err := CallInternalAPI(ctx, http.MethodGet, path, uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil rangkuman pesanan."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}
	var data struct {
		TotalPesanan    int     `json:"total_pesanan"`
		TotalPendapatan float64 `json:"total_pendapatan"`
		TotalDiskon     float64 `json:"total_diskon"`
	}
	_ = json.Unmarshal(resp.Body, &data)
	periode := FormatPeriodeIndo(start, end)
	if data.TotalPesanan == 0 && data.TotalPendapatan == 0 && data.TotalDiskon == 0 {
		return AsistenResponse{Status: "dibaca", Aksi: "baca_pesanan_rangkuman", Pesan: fmt.Sprintf("Tidak ada data untuk %s (Rangkuman Pesanan).", periode)}, 200
	}
	msg := fmt.Sprintf("Rangkuman Pesanan (%s):\n• Jumlah Pesanan: %d\n• Total Pendapatan: %s\n• Total Diskon/Voucher: %s",
		periode, data.TotalPesanan, FormatRupiah(data.TotalPendapatan), FormatRupiah(data.TotalDiskon))
	return AsistenResponse{Status: "dibaca", Aksi: "baca_pesanan_rangkuman", Pesan: msg}, 200
}

func handleBacaPesananDetail(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) (AsistenResponse, int) {
	poID, hasID := getParamInt(params, "pesanan_id", "id")
	if !hasID || poID <= 0 {
		noNota := getParamString(params, "no_nota")
		pemesan := strings.ToLower(getParamString(params, "pemesan"))
		rList, err := CallInternalAPI(ctx, http.MethodGet, "/api/pesanan/riwayat", uc.Token, nil)
		if err == nil && rList.StatusCode == 200 {
			var list []struct {
				ID          uint   `json:"ID"`
				NoNota      string `json:"NoNota"`
				NamaPemesan string `json:"NamaPemesan"`
			}
			_ = json.Unmarshal(rList.Body, &list)
			for _, it := range list {
				if (noNota != "" && strings.EqualFold(it.NoNota, noNota)) ||
					(pemesan != "" && strings.Contains(strings.ToLower(it.NamaPemesan), pemesan)) {
					poID = int(it.ID)
					break
				}
			}
		}
		if poID <= 0 {
			return AsistenResponse{Status: "dibaca", Aksi: "baca_pesanan_detail", Pesan: "Nota pesanan tidak ditemukan. Sebutkan nomor nota PO atau nama pemesannya."}, 200
		}
	}
	resp, err := CallInternalAPI(ctx, http.MethodGet, fmt.Sprintf("/api/pesanan/%d", poID), uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil detail pesanan."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}
	var po struct {
		ID               uint    `json:"ID"`
		NoNota           string  `json:"NoNota"`
		NamaPemesan      string  `json:"NamaPemesan"`
		NamaTokoSnapshot string  `json:"NamaTokoSnapshot"`
		JenisPengambilan string  `json:"JenisPengambilan"`
		TanggalKirim     string  `json:"TanggalKirim"`
		TotalBayar       float64 `json:"TotalBayar"`
		Ongkir           float64 `json:"ongkir"`
		UangMuka         float64 `json:"uang_muka"`
		SisaTagihan      float64 `json:"sisa_tagihan"`
		Status           string  `json:"Status"`
		IsLunas          bool    `json:"is_lunas"`
		Details          []struct {
			NamaBarangBebas string  `json:"NamaBarangBebas"`
			Banyak          int     `json:"Banyak"`
			HargaJual       float64 `json:"HargaJual"`
			Subtotal        float64 `json:"Subtotal"`
		} `json:"Details"`
	}
	_ = json.Unmarshal(resp.Body, &po)
	st := "Belum Lunas"
	if po.IsLunas {
		st = "Lunas"
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("Detail Pesanan %s (#%d)\nPemesan: %s | Pengambilan: %s (%s)\nTanggal Kirim: %s | Status: %s (%s)\n\nBarang:\n",
		po.NoNota, po.ID, po.NamaPemesan, po.JenisPengambilan, po.NamaTokoSnapshot, FormatTanggalIndo(po.TanggalKirim), po.Status, st))
	for _, d := range po.Details {
		b.WriteString(fmt.Sprintf("• %s: %d pcs @ %s = %s\n", d.NamaBarangBebas, d.Banyak, FormatRupiah(d.HargaJual), FormatRupiah(d.Subtotal)))
	}
	b.WriteString(fmt.Sprintf("\nOngkir: %s | DP: %s\nTotal Bayar: %s | Sisa Tagihan: %s",
		FormatRupiah(po.Ongkir), FormatRupiah(po.UangMuka), FormatRupiah(po.TotalBayar), FormatRupiah(po.SisaTagihan)))
	return AsistenResponse{Status: "dibaca", Aksi: "baca_pesanan_detail", Pesan: b.String()}, 200
}

func handleBacaKas(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) (AsistenResponse, int) {
	start := getParamString(params, "start_date", "start")
	end := getParamString(params, "end_date", "end")
	if start != "" && end == "" {
		end = start
	}
	path := "/api/kas"
	if start != "" && end != "" {
		path += fmt.Sprintf("?start_date=%s&end_date=%s", url.QueryEscape(start), url.QueryEscape(end))
	}
	resp, err := CallInternalAPI(ctx, http.MethodGet, path, uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil data kas."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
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
		} `json:"riwayat"`
	}
	_ = json.Unmarshal(resp.Body, &data)

	jenisF := strings.ToUpper(getParamString(params, "jenis"))
	katF := strings.ToUpper(getParamString(params, "kategori"))

	var lines []string
	var sumMasuk, sumKeluar float64
	for _, r := range data.Riwayat {
		if jenisF != "" && strings.ToUpper(r.Jenis) != jenisF {
			continue
		}
		if katF != "" && !strings.Contains(strings.ToUpper(r.Kategori), katF) {
			continue
		}
		if r.Jenis == "MASUK" {
			sumMasuk += r.Nominal
		} else {
			sumKeluar += r.Nominal
		}
		if len(lines) < 8 {
			tanda := "+"
			if r.Jenis == "KELUAR" {
				tanda = "-"
			}
			lines = append(lines, fmt.Sprintf("• [%s] %s%s (%s) — %s",
				FormatTanggalIndo(r.Tanggal), tanda, FormatRupiah(r.Nominal), r.Kategori, r.Keterangan))
		}
	}

	periode := FormatPeriodeIndo(start, end)
	if periode != "" && len(lines) == 0 {
		msg := fmt.Sprintf("Tidak ada data untuk %s (Mutasi Kas).\nSaldo Kas Saat Ini: %s (per %s)",
			periode, FormatRupiah(data.SaldoSaatIni), FormatTanggalIndo(TodayWIB()))
		return AsistenResponse{Status: "dibaca", Aksi: "baca_kas", Pesan: msg}, 200
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("Saldo Kas Saat Ini: %s (per %s)", FormatRupiah(data.SaldoSaatIni), FormatTanggalIndo(TodayWIB())))
	if periode != "" {
		b.WriteString(fmt.Sprintf("\nPeriode %s: Masuk %s | Keluar %s",
			periode, FormatRupiah(sumMasuk), FormatRupiah(sumKeluar)))
	}
	if len(lines) > 0 {
		b.WriteString("\n\nTransaksi terbaru:\n" + strings.Join(lines, "\n"))
	}
	return AsistenResponse{Status: "dibaca", Aksi: "baca_kas", Pesan: b.String()}, 200
}

func handleBacaAsetLive(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) (AsistenResponse, int) {
	date := getParamString(params, "date", "tanggal")
	start := getParamString(params, "start_date", "start")
	end := getParamString(params, "end_date", "end")
	if date == "" && end != "" {
		date = end
	}
	today := TodayWIB()
	effectiveDate := date
	if effectiveDate == "" {
		effectiveDate = today
	}

	// Kondisi keuangan bulan lampau (ekuitas/aset bersih) diambil dari riwayat tutup buku terlebih dahulu.
	isPastMonth := len(effectiveDate) >= 7 && len(today) >= 7 && effectiveDate[:7] < today[:7]
	if isPastMonth {
		if ty, tm, _, _, ok := parseYMDLenient(effectiveDate); ok {
			mStart := formatYMD(ty, tm, 1)
			mEnd := formatYMD(ty, tm, daysInMonth(ty, tm))
			riwPath := fmt.Sprintf("/api/aset/riwayat?start_date=%s&end_date=%s", url.QueryEscape(mStart), url.QueryEscape(mEnd))
			riwResp, err := CallInternalAPI(ctx, http.MethodGet, riwPath, uc.Token, nil)
			if err == nil && riwResp.StatusCode == 200 {
				var snaps []struct {
					Bulan           string  `json:"bulan"`
					TotalKas        float64 `json:"total_kas"`
					TotalPiutang    float64 `json:"total_piutang"`
					TotalPersediaan float64 `json:"total_persediaan"`
					TotalHutang     float64 `json:"total_hutang"`
					AsetBersih      float64 `json:"aset_bersih"`
				}
				_ = json.Unmarshal(riwResp.Body, &snaps)
				if len(snaps) > 0 {
					s := snaps[0]
					periodeLabel := fmt.Sprintf("%s %d", namaBulanPenuh[tm], ty)
					msg := fmt.Sprintf("Kondisi Keuangan / Ekuitas %s (riwayat tutup buku per %s):\n• Kas: %s\n• Piutang: %s\n• Persediaan: %s\n• Hutang: %s\n• Ekuitas / Aset Bersih: %s",
						periodeLabel, FormatTanggalIndo(s.Bulan),
						FormatRupiah(s.TotalKas),
						FormatRupiah(s.TotalPiutang),
						FormatRupiah(s.TotalPersediaan),
						FormatRupiah(s.TotalHutang),
						FormatRupiah(s.AsetBersih))
					return AsistenResponse{Status: "dibaca", Aksi: "baca_aset_live", Pesan: msg}, 200
				}
			}
		}
	}

	q := ""
	var qp []string
	if date != "" {
		qp = append(qp, "date="+url.QueryEscape(date))
	}
	if start != "" {
		qp = append(qp, "start_date="+url.QueryEscape(start))
	}
	if len(qp) > 0 {
		q = "?" + strings.Join(qp, "&")
	}
	resp, err := CallInternalAPI(ctx, http.MethodGet, "/api/aset/live"+q, uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil data aset live."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}
	var data struct {
		TanggalAnalisis string  `json:"tanggal_analisis"`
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
	}
	_ = json.Unmarshal(resp.Body, &data)
	tglAnalisis := normalizeDateOnly(data.TanggalAnalisis)
	if tglAnalisis == "" {
		tglAnalisis = effectiveDate
	}
	periodeStr := fmt.Sprintf("per %s", FormatTanggalIndo(tglAnalisis))
	if start != "" && date != "" && start != date {
		periodeStr = FormatPeriodeIndo(start, date)
	}
	msg := fmt.Sprintf("Analisis Aset / Ekuitas Live (%s):\n• Kas: %s\n• Piutang: %s (Reguler %s, Pesanan %s)\n• Persediaan: %s\n• Hutang: %s\n• Prive Periode Ini: %s\n• Ekuitas / Aset Bersih: %s",
		periodeStr,
		FormatRupiah(data.Live.TotalKas),
		FormatRupiah(data.Live.TotalPiutang), FormatRupiah(data.Live.PiutangReguler), FormatRupiah(data.Live.PiutangPesanan),
		FormatRupiah(data.Live.TotalPersediaan),
		FormatRupiah(data.Live.TotalHutang),
		FormatRupiah(data.PriveBulanIni),
		FormatRupiah(data.Live.AsetBersih))
	if tglAnalisis < today {
		if isPastMonth {
			msg += "\n\nCatatan: Tidak ada data tutup buku untuk periode ini sehingga ditampilkan perhitungan live; nilai persediaan dihitung dari stok sekarang."
		} else {
			msg += "\n\nCatatan: Karena memakai data live untuk tanggal lampau, nilai persediaan dihitung dari stok sekarang."
		}
	}
	return AsistenResponse{Status: "dibaca", Aksi: "baca_aset_live", Pesan: msg}, 200
}

func handleBacaAsetRincian(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) (AsistenResponse, int) {
	date := getParamString(params, "date", "tanggal")
	effectiveDate := date
	if effectiveDate == "" {
		effectiveDate = TodayWIB()
	}
	q := ""
	if date != "" {
		q = "?date=" + url.QueryEscape(date)
	}
	resp, err := CallInternalAPI(ctx, http.MethodGet, "/api/aset/rincian"+q, uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil rincian aset."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}
	var data struct {
		Piutang []struct {
			Mitra   string  `json:"mitra"`
			NoNota  string  `json:"no_nota"`
			Nominal float64 `json:"nominal"`
		} `json:"piutang"`
		Hutang []struct {
			Mitra   string  `json:"mitra"`
			Nominal float64 `json:"nominal"`
		} `json:"hutang"`
	}
	_ = json.Unmarshal(resp.Body, &data)
	tglLabel := FormatTanggalIndo(effectiveDate)
	if len(data.Piutang) == 0 && len(data.Hutang) == 0 {
		return AsistenResponse{Status: "dibaca", Aksi: "baca_aset_rincian", Pesan: fmt.Sprintf("Tidak ada data untuk %s (Rincian Piutang & Hutang).", tglLabel)}, 200
	}
	sumP, sumH := 0.0, 0.0
	for _, p := range data.Piutang {
		sumP += p.Nominal
	}
	for _, h := range data.Hutang {
		sumH += h.Nominal
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("Rincian Piutang & Hutang (per %s):\n• Piutang: %d item — Total %s\n• Hutang: %d item — Total %s",
		tglLabel, len(data.Piutang), FormatRupiah(sumP), len(data.Hutang), FormatRupiah(sumH)))
	if len(data.Hutang) > 0 {
		b.WriteString("\n\nDaftar Hutang:")
		for i, h := range data.Hutang {
			if i >= 5 {
				break
			}
			b.WriteString(fmt.Sprintf("\n• %s: %s", h.Mitra, FormatRupiah(h.Nominal)))
		}
	}
	return AsistenResponse{Status: "dibaca", Aksi: "baca_aset_rincian", Pesan: b.String()}, 200
}

func handleBacaAsetRincianKas(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) (AsistenResponse, int) {
	start := getParamString(params, "start_date", "start")
	end := getParamString(params, "end_date", "end")
	if start == "" {
		start = StartOfMonthWIB()
	}
	if end == "" {
		end = TodayWIB()
	}
	path := fmt.Sprintf("/api/aset/rincian-kas?start_date=%s&end_date=%s", url.QueryEscape(start), url.QueryEscape(end))
	resp, err := CallInternalAPI(ctx, http.MethodGet, path, uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil rincian kas aset."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}
	var data struct {
		SaldoAwal  float64 `json:"saldo_awal"`
		SaldoAkhir float64 `json:"saldo_akhir"`
		Mutasi     []struct {
			Tanggal    string  `json:"tanggal"`
			Jenis      string  `json:"jenis"`
			Nominal    float64 `json:"nominal"`
			Keterangan string  `json:"keterangan"`
		} `json:"mutasi"`
	}
	_ = json.Unmarshal(resp.Body, &data)
	periode := FormatPeriodeIndo(start, end)
	if len(data.Mutasi) == 0 && data.SaldoAwal == 0 && data.SaldoAkhir == 0 {
		return AsistenResponse{Status: "dibaca", Aksi: "baca_aset_rincian_kas", Pesan: fmt.Sprintf("Tidak ada data untuk %s (Rincian Mutasi Kas).", periode)}, 200
	}
	msg := fmt.Sprintf("Rincian Mutasi Kas (%s):\n• Saldo Awal: %s\n• Saldo Akhir: %s\n• Jumlah Mutasi: %d transaksi",
		periode, FormatRupiah(data.SaldoAwal), FormatRupiah(data.SaldoAkhir), len(data.Mutasi))
	return AsistenResponse{Status: "dibaca", Aksi: "baca_aset_rincian_kas", Pesan: msg}, 200
}

func handleBacaAsetRiwayat(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) (AsistenResponse, int) {
	start := getParamString(params, "start_date", "start")
	end := getParamString(params, "end_date", "end")
	if start != "" && end == "" {
		end = start
	}
	path := "/api/aset/riwayat"
	if start != "" && end != "" {
		path += fmt.Sprintf("?start_date=%s&end_date=%s", url.QueryEscape(start), url.QueryEscape(end))
	}
	resp, err := CallInternalAPI(ctx, http.MethodGet, path, uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil riwayat aset."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}
	var list []struct {
		Bulan      string  `json:"bulan"`
		AsetBersih float64 `json:"aset_bersih"`
		TotalKas   float64 `json:"total_kas"`
	}
	_ = json.Unmarshal(resp.Body, &list)
	periode := FormatPeriodeIndo(start, end)
	if len(list) == 0 {
		if periode != "" {
			return AsistenResponse{Status: "dibaca", Aksi: "baca_aset_riwayat", Pesan: fmt.Sprintf("Tidak ada data untuk %s (Riwayat Tutup Buku Aset).", periode)}, 200
		}
		return AsistenResponse{Status: "dibaca", Aksi: "baca_aset_riwayat", Pesan: "Tidak ada data riwayat tutup buku aset."}, 200
	}
	var b strings.Builder
	if periode != "" {
		b.WriteString(fmt.Sprintf("Riwayat Tutup Buku Aset (%s):\n", periode))
	} else {
		b.WriteString("Riwayat Tutup Buku Aset:\n")
	}
	for _, r := range list {
		b.WriteString(fmt.Sprintf("• %s: Ekuitas/Aset Bersih %s (Kas %s)\n", FormatTanggalIndo(r.Bulan), FormatRupiah(r.AsetBersih), FormatRupiah(r.TotalKas)))
	}
	return AsistenResponse{Status: "dibaca", Aksi: "baca_aset_riwayat", Pesan: strings.TrimSpace(b.String())}, 200
}

func handleBacaBahan(ctx context.Context, uc UserContext, params map[string]interface{}, ref ReferenceData) (AsistenResponse, int) {
	resp, err := CallInternalAPI(ctx, http.MethodGet, "/api/bahan", uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil data bahan."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}
	var bahans []RefBahan
	_ = json.Unmarshal(resp.Body, &bahans)

	bahanQ := getParamString(params, "bahan", "nama_bahan")
	menipisSaja, _ := getParamBool(params, "menipis_saja")

	if bahanQ != "" {
		hit, amb := matchBahanFromRef(bahanQ, ReferenceData{Bahans: bahans})
		if hit != nil {
			status := "Aman"
			if hit.BatasMinimum > 0 && hit.Stok <= hit.BatasMinimum {
				status = "MENIPIS!"
			}
			msg := fmt.Sprintf("Stok %s: %s\n• Batas minimum: %s %s (%s)\n• Harga satuan dasar: %s/%s",
				hit.NamaBahan, formatStokBahan(*hit), FormatAngka(hit.BatasMinimum), hit.Satuan, status, FormatRupiah(hit.HargaSaatIni), hit.Satuan)
			return AsistenResponse{Status: "dibaca", Aksi: "baca_bahan", Pesan: msg}, 200
		}
		if len(amb) > 0 {
			btns := make([]TombolPilihan, 0, len(amb))
			for _, x := range amb {
				btns = append(btns, TombolPilihan{Label: x.NamaBahan, Nilai: fmt.Sprintf("baca:bahan:%d", x.ID)})
			}
			return AsistenResponse{Status: "tanya_balik", Pesan: fmt.Sprintf("Ada beberapa bahan mirip '%s'. Pilih yang mana?", bahanQ), Tombol: btns}, 200
		}
		return AsistenResponse{Status: "dibaca", Aksi: "baca_bahan", Pesan: fmt.Sprintf("Bahan '%s' tidak ditemukan.", bahanQ)}, 200
	}

	var b strings.Builder
	if menipisSaja {
		b.WriteString("Daftar Bahan Stok Menipis:\n")
	} else {
		b.WriteString(fmt.Sprintf("Daftar Stok Bahan (%d item):\n", len(bahans)))
	}
	count := 0
	for _, bh := range bahans {
		isLow := bh.BatasMinimum > 0 && bh.Stok <= bh.BatasMinimum
		if menipisSaja && !isLow {
			continue
		}
		count++
		flag := ""
		if isLow {
			flag = " ⚠️ MENIPIS"
		}
		b.WriteString(fmt.Sprintf("• %s: %s%s\n", bh.NamaBahan, formatStokBahan(bh), flag))
	}
	if count == 0 {
		return AsistenResponse{Status: "dibaca", Aksi: "baca_bahan", Pesan: "Semua stok bahan saat ini dalam kondisi aman."}, 200
	}
	return AsistenResponse{Status: "dibaca", Aksi: "baca_bahan", Pesan: strings.TrimSpace(b.String())}, 200
}

func handleBacaPembelian(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) (AsistenResponse, int) {
	start := getParamString(params, "start", "start_date")
	end := getParamString(params, "end", "end_date")
	if start != "" && end == "" {
		end = start
	}
	path := "/api/pembelian"
	if start != "" && end != "" {
		path += fmt.Sprintf("?start=%s&end=%s", url.QueryEscape(start), url.QueryEscape(end))
	}
	resp, err := CallInternalAPI(ctx, http.MethodGet, path, uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil data pembelian."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}
	var list []struct {
		ID         uint    `json:"ID"`
		Tanggal    string  `json:"tanggal"`
		Keterangan string  `json:"keterangan"`
		TotalBiaya float64 `json:"total_biaya"`
		IsLunas    bool    `json:"is_lunas"`
	}
	_ = json.Unmarshal(resp.Body, &list)
	lunasVal, hasLunas := getParamBool(params, "is_lunas", "lunas")
	var lines []string
	total := 0.0
	for _, p := range list {
		if hasLunas && p.IsLunas != lunasVal {
			continue
		}
		total += p.TotalBiaya
		if len(lines) < 10 {
			st := "Belum Lunas"
			if p.IsLunas {
				st = "Lunas"
			}
			lines = append(lines, fmt.Sprintf("• #%d [%s] %s — %s (%s)", p.ID, FormatTanggalIndo(p.Tanggal), FormatRupiah(p.TotalBiaya), p.Keterangan, st))
		}
	}
	periode := FormatPeriodeIndo(start, end)
	if len(lines) == 0 {
		if periode != "" {
			return AsistenResponse{Status: "dibaca", Aksi: "baca_pembelian", Pesan: fmt.Sprintf("Tidak ada data untuk %s (Pembelian Bahan).", periode)}, 200
		}
		return AsistenResponse{Status: "dibaca", Aksi: "baca_pembelian", Pesan: "Tidak ada data pembelian bahan sesuai filter."}, 200
	}
	header := fmt.Sprintf("Riwayat Pembelian Bahan (Total: %s):", FormatRupiah(total))
	if periode != "" {
		header = fmt.Sprintf("Riwayat Pembelian Bahan (%s — Total: %s):", periode, FormatRupiah(total))
	}
	return AsistenResponse{
		Status: "dibaca",
		Aksi:   "baca_pembelian",
		Pesan:  header + "\n" + strings.Join(lines, "\n"),
	}, 200
}

func handleBacaResep(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) (AsistenResponse, int) {
	resp, err := CallInternalAPI(ctx, http.MethodGet, "/api/resep", uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil data resep."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}
	var list []struct {
		ID            uint    `json:"ID"`
		NamaResep     string  `json:"nama_resep"`
		TargetGramasi float64 `json:"target_gramasi"`
	}
	_ = json.Unmarshal(resp.Body, &list)
	if len(list) == 0 {
		return AsistenResponse{Status: "dibaca", Aksi: "baca_resep", Pesan: "Belum ada data resep."}, 200
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("Daftar Resep (%d):\n", len(list)))
	for _, r := range list {
		b.WriteString(fmt.Sprintf("• %s (target %s gr)\n", r.NamaResep, FormatAngka(r.TargetGramasi)))
	}
	return AsistenResponse{Status: "dibaca", Aksi: "baca_resep", Pesan: strings.TrimSpace(b.String())}, 200
}

func handleBacaKomposit(ctx context.Context, uc UserContext, _ map[string]interface{}, _ ReferenceData) (AsistenResponse, int) {
	resp, err := CallInternalAPI(ctx, http.MethodGet, "/api/komposit", uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil data komposit."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}
	var list []struct {
		ID           uint   `json:"id"`
		NamaKomposit string `json:"nama_komposit"`
	}
	_ = json.Unmarshal(resp.Body, &list)
	if len(list) == 0 {
		return AsistenResponse{Status: "dibaca", Aksi: "baca_komposit", Pesan: "Belum ada data resep komposit."}, 200
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("Daftar Komposit (%d):\n", len(list)))
	for _, k := range list {
		b.WriteString(fmt.Sprintf("• %s\n", k.NamaKomposit))
	}
	return AsistenResponse{Status: "dibaca", Aksi: "baca_komposit", Pesan: strings.TrimSpace(b.String())}, 200
}

func handleBacaProduksiMasak(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) (AsistenResponse, int) {
	tgl := getParamString(params, "tanggal")
	if tgl == "" {
		tgl = TodayWIB()
	}
	resp, err := CallInternalAPI(ctx, http.MethodGet, "/api/produksi/masak?tanggal="+url.QueryEscape(tgl), uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil data produksi masak."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}
	var list []struct {
		ID          uint    `json:"ID"`
		JumlahBatch float64 `json:"jumlah_batch"`
		TotalAdonan float64 `json:"total_adonan"`
		Resep       struct {
			NamaResep string `json:"nama_resep"`
		} `json:"resep"`
	}
	_ = json.Unmarshal(resp.Body, &list)
	if len(list) == 0 {
		return AsistenResponse{Status: "dibaca", Aksi: "baca_produksi_masak", Pesan: fmt.Sprintf("Tidak ada data untuk %s (Produksi Masak).", FormatTanggalIndo(tgl))}, 200
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("Produksi Masak %s:\n", FormatTanggalIndo(tgl)))
	for _, m := range list {
		b.WriteString(fmt.Sprintf("• #%d %s: %s batch (total %s gr)\n", m.ID, m.Resep.NamaResep, FormatAngka(m.JumlahBatch), FormatAngka(m.TotalAdonan)))
	}
	return AsistenResponse{Status: "dibaca", Aksi: "baca_produksi_masak", Pesan: strings.TrimSpace(b.String())}, 200
}

func handleBacaProduksiMatang(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) (AsistenResponse, int) {
	tgl := getParamString(params, "tanggal")
	if tgl == "" {
		tgl = TodayWIB()
	}
	resp, err := CallInternalAPI(ctx, http.MethodGet, "/api/produksi/matang?tanggal="+url.QueryEscape(tgl), uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil data produksi matang."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}
	var list []struct {
		ID        uint `json:"ID"`
		QtyMatang int  `json:"qty_matang"`
		Barang    struct {
			NamaBarang string `json:"NamaBarang"`
		} `json:"barang"`
	}
	_ = json.Unmarshal(resp.Body, &list)
	if len(list) == 0 {
		return AsistenResponse{Status: "dibaca", Aksi: "baca_produksi_matang", Pesan: fmt.Sprintf("Tidak ada data untuk %s (Produksi Matang).", FormatTanggalIndo(tgl))}, 200
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("Produksi Matang %s:\n", FormatTanggalIndo(tgl)))
	for _, m := range list {
		b.WriteString(fmt.Sprintf("• #%d %s: %d pcs\n", m.ID, m.Barang.NamaBarang, m.QtyMatang))
	}
	return AsistenResponse{Status: "dibaca", Aksi: "baca_produksi_matang", Pesan: strings.TrimSpace(b.String())}, 200
}

func handleBacaBarangRusak(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) (AsistenResponse, int) {
	tgl := getParamString(params, "tanggal")
	if tgl == "" {
		tgl = TodayWIB()
	}
	resp, err := CallInternalAPI(ctx, http.MethodGet, "/api/inventory/rusak?tanggal="+url.QueryEscape(tgl), uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil data barang rusak."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}
	var list []struct {
		ID         uint   `json:"ID"`
		Qty        int    `json:"qty"`
		Keterangan string `json:"keterangan"`
		Barang     struct {
			NamaBarang string `json:"NamaBarang"`
		} `json:"barang"`
	}
	_ = json.Unmarshal(resp.Body, &list)
	if len(list) == 0 {
		return AsistenResponse{Status: "dibaca", Aksi: "baca_barang_rusak", Pesan: fmt.Sprintf("Tidak ada data untuk %s (Barang Rusak/Afkir).", FormatTanggalIndo(tgl))}, 200
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("Barang Rusak/Afkir %s:\n", FormatTanggalIndo(tgl)))
	for _, r := range list {
		b.WriteString(fmt.Sprintf("• #%d %s: %d pcs (%s)\n", r.ID, r.Barang.NamaBarang, r.Qty, r.Keterangan))
	}
	return AsistenResponse{Status: "dibaca", Aksi: "baca_barang_rusak", Pesan: strings.TrimSpace(b.String())}, 200
}

func handleBacaPecahBarang(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) (AsistenResponse, int) {
	start := getParamString(params, "start_date", "start")
	end := getParamString(params, "end_date", "end")
	if start != "" && end == "" {
		end = start
	}
	path := "/api/inventory/pecah-barang"
	if start != "" && end != "" {
		path += fmt.Sprintf("?start_date=%s&end_date=%s", url.QueryEscape(start), url.QueryEscape(end))
	}
	resp, err := CallInternalAPI(ctx, http.MethodGet, path, uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil data pecah barang."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}
	var list []struct {
		ID         uint    `json:"ID"`
		Tanggal    string  `json:"tanggal"`
		QtyAsal    float64 `json:"qty_asal"`
		Keterangan string  `json:"keterangan"`
		BahanAsal  struct {
			NamaBahan string `json:"nama_bahan"`
			Satuan    string `json:"satuan"`
		} `json:"bahan_asal"`
	}
	_ = json.Unmarshal(resp.Body, &list)
	periode := FormatPeriodeIndo(start, end)
	if len(list) == 0 {
		if periode != "" {
			return AsistenResponse{Status: "dibaca", Aksi: "baca_pecah_barang", Pesan: fmt.Sprintf("Tidak ada data untuk %s (Pecah Barang).", periode)}, 200
		}
		return AsistenResponse{Status: "dibaca", Aksi: "baca_pecah_barang", Pesan: "Tidak ada data riwayat pecah barang."}, 200
	}
	var b strings.Builder
	if periode != "" {
		b.WriteString(fmt.Sprintf("Riwayat Pecah Barang (%s):\n", periode))
	} else {
		b.WriteString("Riwayat Pecah Barang:\n")
	}
	for i, p := range list {
		if i >= 10 {
			break
		}
		b.WriteString(fmt.Sprintf("• #%d [%s] %s (%s %s) — %s\n", p.ID, FormatTanggalIndo(p.Tanggal), p.BahanAsal.NamaBahan, FormatAngka(p.QtyAsal), p.BahanAsal.Satuan, p.Keterangan))
	}
	return AsistenResponse{Status: "dibaca", Aksi: "baca_pecah_barang", Pesan: strings.TrimSpace(b.String())}, 200
}

func handleBacaOpname(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) (AsistenResponse, int) {
	start := getParamString(params, "start", "start_date")
	end := getParamString(params, "end", "end_date")
	if start != "" && end == "" {
		end = start
	}
	path := "/api/opname"
	if start != "" && end != "" {
		path += fmt.Sprintf("?start=%s&end=%s", url.QueryEscape(start), url.QueryEscape(end))
	}
	resp, err := CallInternalAPI(ctx, http.MethodGet, path, uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil riwayat opname."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}
	var list []struct {
		ID         uint    `json:"ID"`
		Tanggal    string  `json:"tanggal"`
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
	periode := FormatPeriodeIndo(start, end)
	if len(list) == 0 {
		if periode != "" {
			return AsistenResponse{Status: "dibaca", Aksi: "baca_opname", Pesan: fmt.Sprintf("Tidak ada data untuk %s (Stock Opname).", periode)}, 200
		}
		return AsistenResponse{Status: "dibaca", Aksi: "baca_opname", Pesan: "Tidak ada data riwayat stock opname."}, 200
	}
	var b strings.Builder
	if periode != "" {
		b.WriteString(fmt.Sprintf("Riwayat Stock Opname (%s):\n", periode))
	} else {
		b.WriteString("Riwayat Stock Opname:\n")
	}
	for i, o := range list {
		if i >= 10 {
			break
		}
		b.WriteString(fmt.Sprintf("• [%s] %s: sistem %s → fisik %s (selisih %s %s)\n",
			FormatTanggalIndo(o.Tanggal), o.Bahan.NamaBahan, FormatAngka(o.StokSistem), FormatAngka(o.StokFisik), FormatAngka(o.Selisih), o.Bahan.Satuan))
	}
	return AsistenResponse{Status: "dibaca", Aksi: "baca_opname", Pesan: strings.TrimSpace(b.String())}, 200
}

func handleBacaJurnalDapur(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) (AsistenResponse, int) {
	tgl := getParamString(params, "tanggal")
	if tgl == "" {
		tgl = TodayWIB()
	}
	resp, err := CallInternalAPI(ctx, http.MethodGet, "/api/produksi/jurnal?tanggal="+url.QueryEscape(tgl), uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil jurnal dapur."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}
	var data struct {
		Jurnal []struct {
			ModalAdonan  float64 `json:"modal_adonan"`
			HasilRoti    float64 `json:"hasil_roti"`
			SelisihWaste float64 `json:"selisih_waste"`
			Kinerja      string  `json:"kinerja"`
			Resep        struct {
				NamaResep string `json:"nama_resep"`
			} `json:"resep"`
		} `json:"jurnal"`
	}
	_ = json.Unmarshal(resp.Body, &data)
	if len(data.Jurnal) == 0 {
		return AsistenResponse{Status: "dibaca", Aksi: "baca_jurnal_dapur", Pesan: fmt.Sprintf("Tidak ada data untuk %s (Jurnal Dapur).", FormatTanggalIndo(tgl))}, 200
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("Jurnal Dapur %s:\n", FormatTanggalIndo(tgl)))
	for _, j := range data.Jurnal {
		b.WriteString(fmt.Sprintf("• %s: modal %s gr, hasil %s gr, selisih %s gr (%s)\n",
			j.Resep.NamaResep, FormatAngka(j.ModalAdonan), FormatAngka(j.HasilRoti), FormatAngka(j.SelisihWaste), j.Kinerja))
	}
	return AsistenResponse{Status: "dibaca", Aksi: "baca_jurnal_dapur", Pesan: strings.TrimSpace(b.String())}, 200
}

func handleBacaSisaKemarin(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) (AsistenResponse, int) {
	tgl := getParamString(params, "tanggal")
	if tgl == "" {
		tgl = TodayWIB()
	}
	resp, err := CallInternalAPI(ctx, http.MethodGet, "/api/konversi/sisa-kemarin?tanggal="+url.QueryEscape(tgl), uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil sisa kemarin."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}
	var list []struct {
		QtySisa int `json:"qty_sisa"`
		Barang  struct {
			NamaBarang string `json:"NamaBarang"`
		} `json:"barang"`
	}
	_ = json.Unmarshal(resp.Body, &list)
	var b strings.Builder
	count := 0
	for _, s := range list {
		if s.QtySisa <= 0 {
			continue
		}
		count++
		b.WriteString(fmt.Sprintf("• %s: %d pcs\n", s.Barang.NamaBarang, s.QtySisa))
	}
	if count == 0 {
		return AsistenResponse{Status: "dibaca", Aksi: "baca_sisa_kemarin", Pesan: fmt.Sprintf("Tidak ada data untuk %s (Sisa Roti Layak Jual).", FormatTanggalIndo(tgl))}, 200
	}
	return AsistenResponse{Status: "dibaca", Aksi: "baca_sisa_kemarin", Pesan: fmt.Sprintf("Sisa Layak Jual (%s):\n%s", FormatTanggalIndo(tgl), strings.TrimSpace(b.String()))}, 200
}

func handleBacaToko(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) (AsistenResponse, int) {
	resp, err := CallInternalAPI(ctx, http.MethodGet, "/api/tokos", uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil daftar toko."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}
	var tokos []RefToko
	_ = json.Unmarshal(resp.Body, &tokos)
	tokoQ := getParamString(params, "toko", "nama_toko")
	if tokoQ != "" {
		hit, _ := matchTokoFromRef(tokoQ, ReferenceData{Tokos: tokos})
		if hit != nil {
			msg := fmt.Sprintf("Toko %s (#%d)\n• Alamat: %s\n• Telp: %s", hit.NamaToko, hit.ID, hit.Alamat, hit.NoTelp)
			return AsistenResponse{Status: "dibaca", Aksi: "baca_toko", Pesan: msg}, 200
		}
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("Daftar Toko Mitra (%d toko):\n", len(tokos)))
	for _, t := range tokos {
		b.WriteString(fmt.Sprintf("• %s (%s)\n", t.NamaToko, t.Alamat))
	}
	return AsistenResponse{Status: "dibaca", Aksi: "baca_toko", Pesan: strings.TrimSpace(b.String())}, 200
}

func handleBacaBarang(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) (AsistenResponse, int) {
	resp, err := CallInternalAPI(ctx, http.MethodGet, "/api/barangs", uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil daftar barang."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}
	var barangs []RefBarang
	_ = json.Unmarshal(resp.Body, &barangs)
	brgQ := getParamString(params, "barang", "nama_barang")
	if brgQ != "" {
		hit, _ := matchBarangFromRef(brgQ, ReferenceData{Barangs: barangs})
		if hit != nil {
			msg := fmt.Sprintf("Barang %s (#%d)\n• Harga default: %s\n• Masa simpan: %d hari", hit.NamaBarang, hit.ID, FormatRupiah(hit.HargaDefault), hit.MasaSimpan)
			return AsistenResponse{Status: "dibaca", Aksi: "baca_barang", Pesan: msg}, 200
		}
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("Daftar Barang/Roti (%d item):\n", len(barangs)))
	for _, br := range barangs {
		b.WriteString(fmt.Sprintf("• %s — %s\n", br.NamaBarang, FormatRupiah(br.HargaDefault)))
	}
	return AsistenResponse{Status: "dibaca", Aksi: "baca_barang", Pesan: strings.TrimSpace(b.String())}, 200
}

func handleBacaProfilUsaha(ctx context.Context, uc UserContext, _ map[string]interface{}, _ ReferenceData) (AsistenResponse, int) {
	resp, err := CallInternalAPI(ctx, http.MethodGet, "/api/profil", uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil profil usaha."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}
	var p struct {
		Nama   string `json:"Nama"`
		Alamat string `json:"Alamat"`
		NoTelp string `json:"NoTelp"`
		NoHP   string `json:"NoHP"`
	}
	_ = json.Unmarshal(resp.Body, &p)
	msg := fmt.Sprintf("Profil Usaha: %s\n• Alamat: %s\n• Telp: %s | HP: %s", p.Nama, p.Alamat, p.NoTelp, p.NoHP)
	return AsistenResponse{Status: "dibaca", Aksi: "baca_profil_usaha", Pesan: msg}, 200
}

func handleBacaSampah(ctx context.Context, uc UserContext, _ map[string]interface{}, _ ReferenceData) (AsistenResponse, int) {
	resp, err := CallInternalAPI(ctx, http.MethodGet, "/api/sampah", uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengambil isi tong sampah."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}
	var data struct {
		Tokos     []struct{ ID uint; NamaToko string } `json:"tokos"`
		Barangs   []struct{ ID uint; NamaBarang string } `json:"barangs"`
		Bahans    []struct{ ID uint; NamaBahan string `json:"nama_bahan"` } `json:"bahans"`
		Reseps    []struct{ ID uint; NamaResep string `json:"nama_resep"` } `json:"reseps"`
		Komposits []struct{ ID uint; NamaKomposit string `json:"nama_komposit"` } `json:"komposits"`
	}
	_ = json.Unmarshal(resp.Body, &data)
	var b strings.Builder
	b.WriteString(fmt.Sprintf("Isi Tong Sampah:\n• Toko: %d\n• Barang: %d\n• Bahan: %d\n• Resep: %d\n• Komposit: %d",
		len(data.Tokos), len(data.Barangs), len(data.Bahans), len(data.Reseps), len(data.Komposits)))
	for _, t := range data.Tokos {
		b.WriteString(fmt.Sprintf("\n  - Toko #%d: %s", t.ID, t.NamaToko))
	}
	for _, br := range data.Barangs {
		b.WriteString(fmt.Sprintf("\n  - Barang #%d: %s", br.ID, br.NamaBarang))
	}
	for _, bh := range data.Bahans {
		b.WriteString(fmt.Sprintf("\n  - Bahan #%d: %s", bh.ID, bh.NamaBahan))
	}
	return AsistenResponse{Status: "dibaca", Aksi: "baca_sampah", Pesan: b.String()}, 200
}

func handleExportCatatanBesar(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) (AsistenResponse, int) {
	tgl := getParamString(params, "tanggal")
	start := getParamString(params, "start_date", "start")
	end := getParamString(params, "end_date", "end")
	accStart := getParamString(params, "acc_start_date")
	if start == "" && end == "" {
		if tgl == "" {
			tgl = TodayWIB()
		}
		start, end = tgl, tgl
	}
	if end == "" {
		end = start
	}
	if accStart == "" {
		accStart = start
	}
	if tgl == "" {
		tgl = start
	}
	path := fmt.Sprintf("/api/export/catatan-besar?start_date=%s&end_date=%s&acc_start_date=%s&tanggal=%s",
		url.QueryEscape(start), url.QueryEscape(end), url.QueryEscape(accStart), url.QueryEscape(tgl))
	resp, err := CallInternalAPI(ctx, http.MethodGet, path, uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengunduh file Excel Catatan Besar."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}
	fn := resp.Filename
	if fn == "" {
		fn = fmt.Sprintf("Catatan_Besar_%s_%s.xlsx", start, end)
	}
	return AsistenResponse{
		Status:   "dibaca",
		Aksi:     "export_catatan_besar",
		Pesan:    fmt.Sprintf("File Excel Catatan Besar (%s) siap diunduh.", FormatPeriodeIndo(start, end)),
		FileName: fn,
		FileMime: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
		FileData: resp.Body,
	}, 200
}

func handleExportCatatanPesanan(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) (AsistenResponse, int) {
	tgl := getParamString(params, "tanggal")
	if tgl == "" {
		tgl = TodayWIB()
	}
	path := "/api/export/catatan-pesanan?tanggal=" + url.QueryEscape(tgl)
	resp, err := CallInternalAPI(ctx, http.MethodGet, path, uc.Token, nil)
	if err != nil {
		return AsistenResponse{Status: "gagal", Pesan: "Gagal mengunduh file Excel Catatan Pesanan."}, 500
	}
	if resp.StatusCode != 200 {
		return AsistenResponse{Status: "gagal", Pesan: extractAPIError(resp)}, resp.StatusCode
	}
	fn := resp.Filename
	if fn == "" {
		fn = fmt.Sprintf("Catatan_Pesanan_%s.xlsx", tgl)
	}
	return AsistenResponse{
		Status:   "dibaca",
		Aksi:     "export_catatan_pesanan",
		Pesan:    fmt.Sprintf("File Excel Catatan Pesanan (%s) siap diunduh.", FormatTanggalIndo(tgl)),
		FileName: fn,
		FileMime: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
		FileData: resp.Body,
	}, 200
}
