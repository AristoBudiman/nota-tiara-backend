package asisten

import (
	"backend/internal/database"
	"backend/models"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
)

// Helper konversi satuan bahan persis seperti MasterBahan.vue & StockOpname.vue (qty * nilai_konversi)
func resolveSatuanBahan(b RefBahan, satuanInput string) (namaSatuan string, nilaiKonversi float64, ok bool) {
	s := strings.TrimSpace(satuanInput)
	if s == "" {
		return "", 0, false
	}
	if strings.EqualFold(s, b.Satuan) ||
		(strings.EqualFold(b.Satuan, "gr") && (strings.EqualFold(s, "gram") || strings.EqualFold(s, "g"))) ||
		(strings.EqualFold(b.Satuan, "pcs") && (strings.EqualFold(s, "butir") || strings.EqualFold(s, "buah") || strings.EqualFold(s, "biji"))) ||
		(strings.EqualFold(b.Satuan, "lmbr") && strings.EqualFold(s, "lembar")) {
		return b.Satuan, 1, true
	}
	for _, k := range b.Konversi {
		if strings.EqualFold(k.NamaSatuan, s) && k.NilaiKonversi > 0 {
			return k.NamaSatuan, k.NilaiKonversi, true
		}
	}
	return "", 0, false
}

func daftarSatuanBahan(b RefBahan) string {
	sats := []string{b.Satuan}
	for _, k := range b.Konversi {
		sats = append(sats, fmt.Sprintf("%s (=%s %s)", k.NamaSatuan, FormatAngka(k.NilaiKonversi), b.Satuan))
	}
	return strings.Join(sats, ", ")
}

func fetchBahanByIDInternal(ctx context.Context, uc UserContext, id uint) (*RefBahan, error) {
	r, err := CallInternalAPI(ctx, http.MethodGet, "/api/bahan", uc.Token, nil)
	if err != nil || r.StatusCode != 200 {
		return nil, fmt.Errorf("gagal mengambil data bahan")
	}
	var list []RefBahan
	_ = json.Unmarshal(r.Body, &list)
	for i := range list {
		if list[i].ID == id {
			return &list[i], nil
		}
	}
	return nil, fmt.Errorf("bahan #%d tidak ditemukan", id)
}

func matchResepFromRef(query string, ref ReferenceData) (*RefResep, []RefResep) {
	cands := make([]MatchCandidate, 0, len(ref.Reseps))
	byID := make(map[uint]RefResep, len(ref.Reseps))
	for _, r := range ref.Reseps {
		cands = append(cands, MatchCandidate{ID: r.ID, Name: r.NamaResep})
		byID[r.ID] = r
	}
	hit, amb := MatchEntity(query, cands)
	if hit != nil {
		r := byID[hit.ID]
		return &r, nil
	}
	var out []RefResep
	for _, a := range amb {
		out = append(out, byID[a.ID])
	}
	return nil, out
}

// ============================================================================
// 1. PEMBELIAN BAHAN: CATAT, UBAH LUNAS, HAPUS, PULIHKAN
// ============================================================================

type pembelianAPI struct {
	ID           uint    `json:"ID"`
	Tanggal      string  `json:"tanggal"`
	Keterangan   string  `json:"keterangan"`
	TotalBiaya   float64 `json:"total_biaya"`
	IsLunas      bool    `json:"is_lunas"`
	TanggalLunas *string `json:"tanggal_lunas"`
	Details      []struct {
		ID              uint    `json:"ID"`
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

func fetchPembelianListInternal(ctx context.Context, uc UserContext, onlySampah bool, tanggal string) ([]pembelianAPI, error) {
	path := "/api/pembelian"
	var qp []string
	if onlySampah {
		qp = append(qp, "status=sampah")
	}
	if tanggal != "" && IsValidDateYYYYMMDD(tanggal) {
		qp = append(qp, "start="+url.QueryEscape(tanggal), "end="+url.QueryEscape(tanggal))
	}
	if len(qp) > 0 {
		path += "?" + strings.Join(qp, "&")
	}
	r, err := CallInternalAPI(ctx, http.MethodGet, path, uc.Token, nil)
	if err != nil {
		return nil, err
	}
	if r.StatusCode != 200 {
		return nil, fmt.Errorf("%s", extractAPIError(r))
	}
	var list []pembelianAPI
	if err := json.Unmarshal(r.Body, &list); err != nil {
		return nil, err
	}
	return list, nil
}

func formatPembelianDetails(p pembelianAPI, arahStok string) string {
	if len(p.Details) == 0 {
		return "• (tanpa rincian item)"
	}
	var lines []string
	for _, d := range p.Details {
		nama := d.Bahan.NamaBahan
		if nama == "" {
			nama = fmt.Sprintf("Bahan #%d", d.BahanID)
		}
		lines = append(lines, fmt.Sprintf("• %s: %s%s %s (%s)",
			nama, arahStok, FormatAngka(d.Qty), d.Bahan.Satuan, FormatRupiah(d.Subtotal)))
	}
	return strings.Join(lines, "\n")
}

func resolvePembelianTarget(ctx context.Context, uc UserContext, params map[string]interface{}, onlySampah bool) (*pembelianAPI, *WritePrepareResult) {
	id, hasID := getParamInt(params, "pembelian_id", "id")
	tgl := getParamString(params, "tanggal")
	ketQ := strings.ToLower(getParamString(params, "keterangan", "bahan", "nama_bahan"))

	if !hasID && tgl == "" && ketQ == "" {
		return nil, &WritePrepareResult{
			NeedsInput:    true,
			Message:       "Nota pembelian mana yang dimaksud? Sebutkan ID pembelian, atau tanggal/nama bahannya.",
			Tombol:        DateQuickButtons(),
			DraftParams:   params,
			MissingFields: []string{"pembelian_id"},
		}
	}

	// Ambil lewat GET /api/pembelian (atau ?status=sampah untuk pulihkan)
	list, err := fetchPembelianListInternal(ctx, uc, onlySampah, "")
	if err != nil {
		return nil, &WritePrepareResult{Rejected: true, Message: "Gagal mengambil daftar pembelian: " + err.Error()}
	}

	if hasID && id > 0 {
		for i := range list {
			if int(list[i].ID) == id {
				return &list[i], nil
			}
		}
		ket := fmt.Sprintf("Nota pembelian #%d tidak ditemukan.", id)
		if onlySampah {
			ket = fmt.Sprintf("Nota pembelian #%d tidak ditemukan di tong sampah.", id)
		}
		return nil, &WritePrepareResult{Rejected: true, Message: ket}
	}

	var matches []pembelianAPI
	for _, p := range list {
		if tgl != "" && !strings.HasPrefix(p.Tanggal, tgl) {
			continue
		}
		if ketQ != "" {
			hay := strings.ToLower(p.Keterangan)
			for _, d := range p.Details {
				hay += " " + strings.ToLower(d.Bahan.NamaBahan)
			}
			if !strings.Contains(hay, ketQ) {
				continue
			}
		}
		matches = append(matches, p)
	}
	if len(matches) == 0 {
		return nil, &WritePrepareResult{Rejected: true, Message: "Nota pembelian yang dimaksud tidak ditemukan."}
	}
	if len(matches) > 1 {
		limit := 5
		if len(matches) < limit {
			limit = len(matches)
		}
		btns := make([]TombolPilihan, 0, limit)
		for i := 0; i < limit; i++ {
			m := matches[i]
			btns = append(btns, TombolPilihan{
				Label: fmt.Sprintf("#%d [%s] %s - %s", m.ID, FormatTanggalIndo(m.Tanggal), FormatRupiah(m.TotalBiaya), truncateStr(m.Keterangan, 20)),
				Nilai: fmt.Sprintf("pembelian_id:%d", m.ID),
			})
		}
		return nil, &WritePrepareResult{
			NeedsInput:    true,
			Message:       fmt.Sprintf("Ditemukan %d nota pembelian yang cocok. Pilih salah satu:", len(matches)),
			Tombol:        btns,
			DraftParams:   params,
			MissingFields: []string{"pembelian_id"},
		}
	}
	return &matches[0], nil
}

func prepareCatatPembelian(_ context.Context, _ UserContext, params map[string]interface{}, ref ReferenceData) WritePrepareResult {
	tgl := getParamString(params, "tanggal")
	isLunas, hasLunas := getParamBool(params, "is_lunas", "lunas")
	keterangan := getParamString(params, "keterangan")

	// Normalisasi single-item shorthand ke items[] agar Perbaikan #4 & #5 selalu konsisten per index
	var normItems []interface{}
	if rawArr, ok := params["items"].([]interface{}); ok && len(rawArr) > 0 {
		for _, el := range rawArr {
			if m, ok := el.(map[string]interface{}); ok {
				normItems = append(normItems, cloneParams(m))
			}
		}
	} else if b := getParamString(params, "bahan", "nama_bahan"); b != "" {
		single := map[string]interface{}{"bahan": b}
		for _, k := range []string{"qty", "jumlah", "satuan", "subtotal", "total", "harga_total", "harga", "harga_satuan", "jenis_harga"} {
			if v, ok := params[k]; ok {
				single[k] = v
			}
		}
		normItems = []interface{}{single}
	}

	normParams := cloneParams(params)
	if len(normItems) > 0 {
		normParams["items"] = normItems
	}

	var missing, labels []string
	var buttons []TombolPilihan

	if len(normItems) == 0 {
		missing = append(missing, "items")
		labels = append(labels, "bahan, jumlah beserta satuannya, dan harga")
	}
	if tgl == "" || !IsValidDateYYYYMMDD(tgl) {
		missing = append(missing, "tanggal")
		labels = append(labels, "tanggal pembelian")
		buttons = append(buttons, DateQuickButtons()...)
	}
	if !hasLunas {
		missing = append(missing, "is_lunas")
		labels = append(labels, "status pembayaran (lunas atau belum lunas)")
		if len(buttons) == 0 {
			buttons = append(buttons, LunasButtons()...)
		}
	}

	if len(missing) > 0 {
		return WritePrepareResult{
			NeedsInput:    true,
			Message:       "Untuk mencatat pembelian bahan, mohon lengkapi dulu: " + strings.Join(labels, ", ") + ".",
			Tombol:        buttons,
			DraftParams:   normParams,
			MissingFields: missing,
		}
	}

	type beliDetail struct {
		BahanID         uint    `json:"bahan_id"`
		Qty             float64 `json:"qty"`
		HargaBeliSatuan float64 `json:"harga_beli_satuan"`
		Subtotal        float64 `json:"subtotal"`
	}
	var details []beliDetail
	var lines []string
	var trackedBahanIDs []uint
	grandTotal := 0.0

	for idx, el := range normItems {
		m, ok := el.(map[string]interface{})
		if !ok {
			continue
		}
		bahanQ := getParamString(m, "bahan", "nama_bahan")
		qtyIn, hasQty := getParamFloat(m, "qty", "jumlah")
		satIn := getParamString(m, "satuan")

		explicitSub, hasExplicitSub := getParamFloat(m, "subtotal", "total", "harga_total")
		explicitUnit, hasExplicitUnit := getParamFloat(m, "harga_satuan")
		genericHarga, hasGenericHarga := getParamFloat(m, "harga")
		jenisHarga := strings.ToLower(strings.TrimSpace(getParamString(m, "jenis_harga")))

		if hasQty && qtyIn <= 0 {
			return WritePrepareResult{Rejected: true, Message: "Jumlah pembelian bahan harus lebih besar dari 0."}
		}
		if (hasExplicitSub && explicitSub < 0) || (hasExplicitUnit && explicitUnit < 0) || (hasGenericHarga && genericHarga < 0) {
			return WritePrepareResult{Rejected: true, Message: "Harga pembelian tidak boleh negatif."}
		}

		var itemMiss []string
		if bahanQ == "" {
			itemMiss = append(itemMiss, "nama bahan")
		}
		if !hasQty || qtyIn <= 0 {
			itemMiss = append(itemMiss, "jumlah")
		}
		if satIn == "" {
			itemMiss = append(itemMiss, "satuan")
		}
		if !hasExplicitSub && !hasExplicitUnit && !hasGenericHarga {
			itemMiss = append(itemMiss, "harga")
		}
		if len(itemMiss) > 0 {
			return WritePrepareResult{
				NeedsInput:    true,
				Message:       fmt.Sprintf("Mohon lengkapi rincian bahan pembelian (item #%d): %s.", idx+1, strings.Join(itemMiss, ", ")),
				DraftParams:   normParams,
				MissingFields: []string{"items"},
			}
		}

		bh, amb := matchBahanFromRef(bahanQ, ref)
		if bh == nil {
			if len(amb) > 0 {
				// Perbaikan #4 & #8: pilihan bahan ambigu mengganti item[idx]["bahan"] berbasis ID!
				btns := make([]TombolPilihan, 0, len(amb))
				for _, x := range amb {
					btns = append(btns, TombolPilihan{
						Label: x.NamaBahan,
						Nilai: fmt.Sprintf("pilih_item:%d:%d", idx, x.ID),
					})
				}
				return WritePrepareResult{
					NeedsInput:    true,
					Message:       fmt.Sprintf("Bahan '%s' (item #%d) mirip dengan beberapa bahan. Pilih bahan yang tepat:", bahanQ, idx+1),
					Tombol:        btns,
					DraftParams:   normParams,
					MissingFields: []string{"items"},
					ChoiceKey:     "items",
					ChoiceIndex:   idx,
					ChoiceField:   "bahan",
				}
			}
			return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Bahan '%s' tidak ditemukan di master bahan.", bahanQ)}
		}
		m["bahan"] = bh.NamaBahan

		satName, konv, okSat := resolveSatuanBahan(*bh, satIn)
		if !okSat {
			return WritePrepareResult{
				Rejected: true,
				Message:  fmt.Sprintf("Satuan '%s' tidak terdaftar untuk %s. Satuan tersedia: %s.", satIn, bh.NamaBahan, daftarSatuanBahan(*bh)),
			}
		}

		// Perbaikan #5: bila hanya ada 'harga' generik tanpa jenis_harga DAN qty != 1, tanyakan apakah harga total atau per satuan!
		var subtotal float64
		if hasExplicitSub {
			subtotal = explicitSub
		} else if hasExplicitUnit {
			subtotal = explicitUnit * qtyIn
		} else if hasGenericHarga {
			if math.Abs(qtyIn-1.0) < 1e-6 || jenisHarga == "total" {
				subtotal = genericHarga
			} else if jenisHarga == "satuan" {
				subtotal = genericHarga * qtyIn
			} else {
				totalJikaSatuan := genericHarga * qtyIn
				return WritePrepareResult{
					NeedsInput: true,
					Message: fmt.Sprintf("Untuk pembelian %s %s %s dengan harga %s — apakah %s itu harga TOTAL semua atau harga PER %s (total %s)?",
						FormatAngka(qtyIn), satName, bh.NamaBahan, FormatRupiah(genericHarga), FormatRupiah(genericHarga), satName, FormatRupiah(totalJikaSatuan)),
					Tombol: []TombolPilihan{
						{Label: fmt.Sprintf("Total semua (%s)", FormatRupiah(genericHarga)), Nilai: fmt.Sprintf("harga_item:%d:total", idx)},
						{Label: fmt.Sprintf("Per %s (Total %s)", satName, FormatRupiah(totalJikaSatuan)), Nilai: fmt.Sprintf("harga_item:%d:satuan", idx)},
					},
					DraftParams:   normParams,
					MissingFields: []string{"jenis_harga"},
					ChoiceKey:     "items",
					ChoiceIndex:   idx,
					ChoiceField:   "jenis_harga",
				}
			}
		}

		qtyDasar := qtyIn * konv
		hargaBeliSatuanDasar := subtotal / qtyDasar
		grandTotal += subtotal
		trackedBahanIDs = append(trackedBahanIDs, bh.ID)

		details = append(details, beliDetail{
			BahanID:         bh.ID,
			Qty:             qtyDasar,
			HargaBeliSatuan: hargaBeliSatuanDasar,
			Subtotal:        subtotal,
		})
		lines = append(lines, fmt.Sprintf("• %s: %s %s (= %s %s) | Total %s | Stok: %s → %s %s",
			bh.NamaBahan, FormatAngka(qtyIn), satName, FormatAngka(qtyDasar), bh.Satuan,
			FormatRupiah(subtotal), FormatAngka(bh.Stok), FormatAngka(bh.Stok+qtyDasar), bh.Satuan))
	}

	tglLunas := ""
	if isLunas {
		tglLunas = getParamString(params, "tanggal_lunas")
		if tglLunas == "" {
			tglLunas = tgl
		}
	}
	if keterangan == "" {
		keterangan = "Belanja bahan via Asisten"
	}

	payload := map[string]interface{}{
		"tanggal":       tgl,
		"keterangan":    keterangan,
		"is_lunas":      isLunas,
		"tanggal_lunas": tglLunas,
		"details":       details,
	}
	stLunas := "Belum Lunas (Hutang)"
	if isLunas {
		stLunas = fmt.Sprintf("Lunas (tanggal lunas %s)", FormatTanggalIndo(tglLunas))
	}
	msg := fmt.Sprintf("Pratinjau Catat Pembelian Bahan:\n• Tanggal: %s\n• Pembayaran: %s\n• Keterangan: %s\n\nRincian:\n%s\n\n• Total Biaya: %s\n\nSilakan klik Simpan atau Batal.",
		FormatTanggalIndo(tgl), stLunas, keterangan, strings.Join(lines, "\n"), FormatRupiah(grandTotal))

	return WritePrepareResult{
		Ready: true, DraftParams: normParams, Method: http.MethodPost, Path: "/api/pembelian",
		PayloadBody: payload, SidikData: HashFingerprint(payload), PreviewText: msg,
		Meta: map[string]interface{}{"bahan_ids": trackedBahanIDs},
	}
}

func afterSaveBahanStockReport(ctx context.Context, uc UserContext, meta map[string]interface{}, header string) string {
	var parts []string
	parts = append(parts, header)
	if id, ok := getParamInt(meta, "bahan_id"); ok && id > 0 {
		if bh, err := fetchBahanByIDInternal(ctx, uc, uint(id)); err == nil {
			parts = append(parts, fmt.Sprintf("• Stok %s sekarang: %s", bh.NamaBahan, formatStokBahan(*bh)))
		}
	}
	if ids, ok := meta["bahan_ids"].([]interface{}); ok {
		for _, raw := range ids {
			if f, ok := raw.(float64); ok && f > 0 {
				if bh, err := fetchBahanByIDInternal(ctx, uc, uint(f)); err == nil {
					parts = append(parts, fmt.Sprintf("• Stok %s sekarang: %s", bh.NamaBahan, formatStokBahan(*bh)))
				}
			}
		}
	}
	return strings.Join(parts, "\n")
}

func prepareUbahStatusPembelian(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) WritePrepareResult {
	target, early := resolvePembelianTarget(ctx, uc, params, false)
	if early != nil {
		return *early
	}
	normParams := MergeDraftParams(params, map[string]interface{}{"pembelian_id": target.ID, "tanggal": normalizeDateOnly(target.Tanggal)})

	isLunas, hasLunas := getParamBool(params, "is_lunas", "lunas")
	if !hasLunas {
		return WritePrepareResult{
			NeedsInput:    true,
			Message:       fmt.Sprintf("Ubah status pembelian #%d (%s, %s) menjadi Lunas atau Belum Lunas?", target.ID, FormatTanggalIndo(target.Tanggal), FormatRupiah(target.TotalBiaya)),
			Tombol:        LunasButtons(),
			DraftParams:   normParams,
			MissingFields: []string{"is_lunas"},
		}
	}

	tglLunas := getParamString(params, "tanggal_lunas")
	if isLunas && !target.IsLunas {
		if tglLunas == "" || !IsValidDateYYYYMMDD(tglLunas) {
			return WritePrepareResult{
				NeedsInput:    true,
				Message:       fmt.Sprintf("Pembelian #%d (%s) akan ditandai Lunas. Kapan tanggal pelunasannya?", target.ID, FormatRupiah(target.TotalBiaya)),
				Tombol:        DateLunasQuickButtons(),
				DraftParams:   normParams,
				MissingFields: []string{"tanggal_lunas"},
			}
		}
	}

	oldSt, newSt := "Belum Lunas", "Lunas"
	if target.IsLunas {
		oldSt = "Lunas"
	}
	if !isLunas {
		newSt = "Belum Lunas"
	}

	dampakKas := "Tidak mengubah saldo kas (sinkronisasi kas nonaktif)."
	if ReadKasSyncEnabled() {
		if !target.IsLunas && isLunas {
			dampakKas = fmt.Sprintf("Sinkronisasi kas aktif: kas akan berkurang %s.", FormatRupiah(target.TotalBiaya))
		} else if target.IsLunas && !isLunas {
			dampakKas = fmt.Sprintf("Sinkronisasi kas aktif: kas akan dikembalikan sebesar %s.", FormatRupiah(target.TotalBiaya))
		} else {
			dampakKas = "Status tidak berubah; saldo kas tidak berubah."
		}
	}

	payload := map[string]interface{}{"is_lunas": isLunas, "tanggal_lunas": tglLunas}
	tglLunasLine := ""
	if isLunas && tglLunas != "" {
		tglLunasLine = fmt.Sprintf("\n• Tanggal Lunas: %s", FormatTanggalIndo(tglLunas))
	}
	msg := fmt.Sprintf("Pratinjau Ubah Status Pembelian #%d:\n• Tanggal: %s\n• Keterangan: %s\n• Rincian Item:\n%s\n• Total Biaya: %s\n• Status: %s → %s%s\n• Dampak Kas: %s\n\nSilakan klik Simpan atau Batal.",
		target.ID, FormatTanggalIndo(target.Tanggal), target.Keterangan, formatPembelianDetails(*target, ""),
		FormatRupiah(target.TotalBiaya), oldSt, newSt, tglLunasLine, dampakKas)

	return WritePrepareResult{
		Ready: true, DraftParams: normParams, Method: http.MethodPut, Path: fmt.Sprintf("/api/pembelian/%d/status", target.ID),
		PayloadBody: payload, SidikData: HashFingerprint(target), PreviewText: msg,
		Meta: map[string]interface{}{"pembelian_id": target.ID, "original_params": normParams},
	}
}

func prepareHapusPulihkanPembelian(ctx context.Context, uc UserContext, params map[string]interface{}, isHapus bool) WritePrepareResult {
	target, early := resolvePembelianTarget(ctx, uc, params, !isHapus)
	if early != nil {
		return *early
	}
	normParams := MergeDraftParams(params, map[string]interface{}{"pembelian_id": target.ID, "tanggal": normalizeDateOnly(target.Tanggal)})

	stLunas := "Belum Lunas"
	if target.IsLunas {
		stLunas = "Lunas"
	}

	if isHapus {
		dampakKas := "Tidak mengubah saldo kas (belum lunas atau sinkronisasi kas nonaktif)."
		if target.IsLunas && ReadKasSyncEnabled() {
			dampakKas = fmt.Sprintf("Sinkronisasi kas aktif & lunas: kas akan dikembalikan sebesar +%s.", FormatRupiah(target.TotalBiaya))
		}
		msg := fmt.Sprintf("Pratinjau Hapus/Batalkan Pembelian #%d:\n• Tanggal: %s\n• Keterangan: %s\n• Total Biaya: %s (%s)\n• Dampak Stok (akan dikurangi):\n%s\n• Dampak Kas: %s\n\nSilakan klik Simpan atau Batal.",
			target.ID, FormatTanggalIndo(target.Tanggal), target.Keterangan, FormatRupiah(target.TotalBiaya), stLunas,
			formatPembelianDetails(*target, "-"), dampakKas)
		return WritePrepareResult{
			Ready: true, DraftParams: normParams, Method: http.MethodDelete, Path: fmt.Sprintf("/api/pembelian/%d", target.ID),
			PayloadBody: nil, SidikData: HashFingerprint(target), PreviewText: msg,
			Meta: map[string]interface{}{"pembelian_id": target.ID, "only_sampah": false, "original_params": normParams},
		}
	}

	dampakKas := "Tidak mengubah saldo kas (belum lunas atau sinkronisasi kas nonaktif)."
	if target.IsLunas && ReadKasSyncEnabled() {
		dampakKas = fmt.Sprintf("Sinkronisasi kas aktif & lunas: kas akan dipotong kembali sebesar -%s.", FormatRupiah(target.TotalBiaya))
	}
	msg := fmt.Sprintf("Pratinjau Pulihkan Pembelian #%d:\n• Tanggal: %s\n• Keterangan: %s\n• Total Biaya: %s (%s)\n• Dampak Stok (akan ditambah kembali):\n%s\n• Dampak Kas: %s\n\nSilakan klik Simpan atau Batal.",
		target.ID, FormatTanggalIndo(target.Tanggal), target.Keterangan, FormatRupiah(target.TotalBiaya), stLunas,
		formatPembelianDetails(*target, "+"), dampakKas)
	return WritePrepareResult{
		Ready: true, DraftParams: normParams, Method: http.MethodPut, Path: fmt.Sprintf("/api/pembelian/%d/pulihkan", target.ID),
		PayloadBody: nil, SidikData: HashFingerprint(target), PreviewText: msg,
		Meta: map[string]interface{}{"pembelian_id": target.ID, "only_sampah": true, "original_params": normParams},
	}
}

func recheckPembelianByMeta(ctx context.Context, uc UserContext, meta map[string]interface{}, ref ReferenceData, rebuild func(context.Context, UserContext, map[string]interface{}, ReferenceData) WritePrepareResult) (string, *WritePrepareResult, error) {
	id, _ := getParamInt(meta, "pembelian_id")
	onlySampah, _ := meta["only_sampah"].(bool)
	list, err := fetchPembelianListInternal(ctx, uc, onlySampah, "")
	if err != nil {
		return "", nil, err
	}
	for i := range list {
		if int(list[i].ID) == id {
			fp := HashFingerprint(&list[i])
			var fresh *WritePrepareResult
			if orig, ok := meta["original_params"].(map[string]interface{}); ok && rebuild != nil {
				r := rebuild(ctx, uc, orig, ref)
				fresh = &r
			}
			return fp, fresh, nil
		}
	}
	return "", nil, fmt.Errorf("nota pembelian #%d sudah tidak tersedia", id)
}

// ============================================================================
// 2. PRODUKSI MASAK & MATANG (CATAT & HAPUS DENGAN GET LOOKUP + RECHECK)
// ============================================================================

type produksiMasakAPI struct {
	ID          uint    `json:"ID"`
	Tanggal     string  `json:"tanggal"`
	ResepID     uint    `json:"resep_id"`
	JumlahBatch float64 `json:"jumlah_batch"`
	TotalAdonan float64 `json:"total_adonan"`
	Resep       struct {
		NamaResep string `json:"nama_resep"`
	} `json:"resep"`
}

type produksiMatangAPI struct {
	ID        uint    `json:"ID"`
	Tanggal   string  `json:"tanggal"`
	BarangID  uint    `json:"barang_id"`
	QtyMatang float64 `json:"qty_matang"`
	Barang    struct {
		NamaBarang string `json:"NamaBarang"`
	} `json:"barang"`
}

type barangRusakAPI struct {
	ID         uint    `json:"ID"`
	Tanggal    string  `json:"tanggal"`
	BarangID   uint    `json:"barang_id"`
	Qty        float64 `json:"qty"`
	Keterangan string  `json:"keterangan"`
	Barang     struct {
		NamaBarang string `json:"NamaBarang"`
	} `json:"barang"`
}

type pecahBarangAPI struct {
	ID          uint    `json:"ID"`
	Tanggal     string  `json:"tanggal"`
	BahanAsalID uint    `json:"bahan_asal_id"`
	QtyAsal     float64 `json:"qty_asal"`
	Keterangan  string  `json:"keterangan"`
	BahanAsal   struct {
		NamaBahan string `json:"nama_bahan"`
		Satuan    string `json:"satuan"`
	} `json:"bahan_asal"`
	Details []struct {
		BahanHasilID uint    `json:"bahan_hasil_id"`
		QtyHasil     float64 `json:"qty_hasil"`
		BahanHasil   struct {
			NamaBahan string `json:"nama_bahan"`
			Satuan    string `json:"satuan"`
		} `json:"bahan_hasil"`
	} `json:"details"`
}

func fetchMasakList(ctx context.Context, uc UserContext, tanggal string) ([]produksiMasakAPI, error) {
	r, err := CallInternalAPI(ctx, http.MethodGet, "/api/produksi/masak?tanggal="+url.QueryEscape(tanggal), uc.Token, nil)
	if err != nil {
		return nil, err
	}
	if r.StatusCode != 200 {
		return nil, fmt.Errorf("%s", extractAPIError(r))
	}
	var list []produksiMasakAPI
	_ = json.Unmarshal(r.Body, &list)
	return list, nil
}

func fetchMatangList(ctx context.Context, uc UserContext, tanggal string) ([]produksiMatangAPI, error) {
	r, err := CallInternalAPI(ctx, http.MethodGet, "/api/produksi/matang?tanggal="+url.QueryEscape(tanggal), uc.Token, nil)
	if err != nil {
		return nil, err
	}
	if r.StatusCode != 200 {
		return nil, fmt.Errorf("%s", extractAPIError(r))
	}
	var list []produksiMatangAPI
	_ = json.Unmarshal(r.Body, &list)
	return list, nil
}

func fetchRusakList(ctx context.Context, uc UserContext, tanggal string) ([]barangRusakAPI, error) {
	r, err := CallInternalAPI(ctx, http.MethodGet, "/api/inventory/rusak?tanggal="+url.QueryEscape(tanggal), uc.Token, nil)
	if err != nil {
		return nil, err
	}
	if r.StatusCode != 200 {
		return nil, fmt.Errorf("%s", extractAPIError(r))
	}
	var list []barangRusakAPI
	_ = json.Unmarshal(r.Body, &list)
	return list, nil
}

func fetchPecahList(ctx context.Context, uc UserContext) ([]pecahBarangAPI, error) {
	r, err := CallInternalAPI(ctx, http.MethodGet, "/api/inventory/pecah-barang", uc.Token, nil)
	if err != nil {
		return nil, err
	}
	if r.StatusCode != 200 {
		return nil, fmt.Errorf("%s", extractAPIError(r))
	}
	var list []pecahBarangAPI
	_ = json.Unmarshal(r.Body, &list)
	return list, nil
}

func prepareProduksiMasak(_ context.Context, _ UserContext, params map[string]interface{}, ref ReferenceData) WritePrepareResult {
	tgl := getParamString(params, "tanggal")
	resepQ := getParamString(params, "resep", "nama_resep")
	batch, hasBatch := getParamFloat(params, "jumlah_batch", "batch", "jumlah", "qty")
	if hasBatch && batch <= 0 {
		return WritePrepareResult{Rejected: true, Message: "Jumlah batch masak harus lebih besar dari 0."}
	}

	var missing, labels []string
	var buttons []TombolPilihan
	if tgl == "" || !IsValidDateYYYYMMDD(tgl) {
		missing = append(missing, "tanggal")
		labels = append(labels, "tanggal produksi")
		buttons = append(buttons, DateQuickButtons()...)
	}
	if resepQ == "" {
		missing = append(missing, "resep")
		labels = append(labels, "nama resep")
	}
	if !hasBatch || batch <= 0 {
		missing = append(missing, "jumlah_batch")
		labels = append(labels, "jumlah batch")
	}
	if len(missing) > 0 {
		return WritePrepareResult{NeedsInput: true, Message: "Untuk mencatat produksi masak, mohon lengkapi: " + strings.Join(labels, ", ") + ".", Tombol: buttons, DraftParams: params, MissingFields: missing}
	}

	rs, amb := matchResepFromRef(resepQ, ref)
	if rs == nil {
		if len(amb) > 0 {
			btns := make([]TombolPilihan, 0, len(amb))
			for _, x := range amb {
				btns = append(btns, TombolPilihan{Label: x.NamaResep, Nilai: fmt.Sprintf("resep_id:%d", x.ID)})
			}
			return WritePrepareResult{NeedsInput: true, Message: "Pilih resep yang tepat:", Tombol: btns, DraftParams: params, MissingFields: []string{"resep"}}
		}
		return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Resep '%s' tidak ditemukan.", resepQ)}
	}

	payload := map[string]interface{}{"tanggal": tgl, "resep_id": rs.ID, "jumlah_batch": batch}
	msg := fmt.Sprintf("Pratinjau Catat Produksi Masak:\n• Tanggal: %s\n• Resep: %s\n• Jumlah Batch: %s batch (perkiraan adonan %s gr)\n• Dampak: Stok bahan baku penyusun resep akan terpotong otomatis.\n\nSilakan klik Simpan atau Batal.",
		FormatTanggalIndo(tgl), rs.NamaResep, FormatAngka(batch), FormatAngka(rs.TargetGramasi*batch))
	return WritePrepareResult{
		Ready: true, Method: http.MethodPost, Path: "/api/produksi/masak",
		PayloadBody: payload, SidikData: HashFingerprint(payload), PreviewText: msg,
		Meta: map[string]interface{}{"resep": rs.NamaResep},
	}
}

func prepareHapusProduksiMasak(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) WritePrepareResult {
	id, hasID := getParamInt(params, "masak_id", "id")
	tgl := getParamString(params, "tanggal")
	resepQ := strings.ToLower(getParamString(params, "resep", "nama_resep"))

	if !hasID && (tgl == "" || !IsValidDateYYYYMMDD(tgl)) {
		return WritePrepareResult{
			NeedsInput:    true,
			Message:       "Catatan produksi masak tanggal berapa yang ingin dihapus?",
			Tombol:        DateQuickButtons(),
			DraftParams:   params,
			MissingFields: []string{"tanggal"},
		}
	}

	if hasID && id > 0 && tgl == "" {
		// Cek tanggal di hari ini lewat GET; jika tidak ada, cari tanggal catatan tsb agar tetap ditarik lewat GET /api/produksi/masak?tanggal=...
		tgl = TodayWIB()
		if listToday, err := fetchMasakList(ctx, uc, tgl); err == nil {
			foundToday := false
			for _, it := range listToday {
				if int(it.ID) == id {
					foundToday = true
					break
				}
			}
			if !foundToday && database.DB != nil {
				var row models.ProduksiMasak
				if err := database.DB.Select("tanggal").First(&row, id).Error; err == nil {
					tgl = row.Tanggal.Format("2006-01-02")
				}
			}
		}
	}

	list, err := fetchMasakList(ctx, uc, tgl)
	if err != nil {
		return WritePrepareResult{Rejected: true, Message: "Gagal mengambil data produksi masak: " + err.Error()}
	}

	var target *produksiMasakAPI
	if hasID && id > 0 {
		for i := range list {
			if int(list[i].ID) == id {
				target = &list[i]
				break
			}
		}
		if target == nil {
			return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Catatan produksi masak #%d tidak ditemukan.", id)}
		}
	} else {
		var matches []produksiMasakAPI
		for _, m := range list {
			if resepQ != "" && !strings.Contains(strings.ToLower(m.Resep.NamaResep), resepQ) {
				continue
			}
			matches = append(matches, m)
		}
		if len(matches) == 0 {
			return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Tidak ditemukan catatan produksi masak pada %s.", FormatTanggalIndo(tgl))}
		}
		if len(matches) > 1 {
			btns := make([]TombolPilihan, 0, len(matches))
			for i, m := range matches {
				if i >= 5 {
					break
				}
				btns = append(btns, TombolPilihan{
					Label: fmt.Sprintf("#%d %s (%s batch)", m.ID, m.Resep.NamaResep, FormatAngka(m.JumlahBatch)),
					Nilai: fmt.Sprintf("masak_id:%d", m.ID),
				})
			}
			return WritePrepareResult{
				NeedsInput:    true,
				Message:       fmt.Sprintf("Ditemukan %d catatan masak pada %s. Pilih yang ingin dihapus:", len(matches), FormatTanggalIndo(tgl)),
				Tombol:        btns,
				DraftParams:   MergeDraftParams(params, map[string]interface{}{"tanggal": tgl}),
				MissingFields: []string{"masak_id"},
			}
		}
		target = &matches[0]
	}

	tglRec := tgl
	if len(target.Tanggal) >= 10 {
		tglRec = target.Tanggal[:10]
	}
	normParams := MergeDraftParams(params, map[string]interface{}{"masak_id": target.ID, "tanggal": tglRec})
	msg := fmt.Sprintf("Pratinjau Hapus Produksi Masak #%d:\n• Tanggal: %s\n• Resep: %s\n• Jumlah: %s batch (Total Adonan %s gr)\n• Dampak Stok: Seluruh bahan mentah penyusun %s batch resep ini akan dikembalikan ke stok gudang.\n\nSilakan klik Simpan atau Batal.",
		target.ID, FormatTanggalIndo(tglRec), target.Resep.NamaResep, FormatAngka(target.JumlahBatch), FormatAngka(target.TotalAdonan), FormatAngka(target.JumlahBatch))
	return WritePrepareResult{
		Ready: true, DraftParams: normParams, Method: http.MethodDelete, Path: fmt.Sprintf("/api/produksi/masak/%d", target.ID),
		PayloadBody: nil, SidikData: HashFingerprint(target), PreviewText: msg,
		Meta: map[string]interface{}{"id": target.ID, "tanggal": tglRec, "original_params": normParams},
	}
}

func recheckHapusMasak(ctx context.Context, uc UserContext, meta map[string]interface{}, ref ReferenceData) (string, *WritePrepareResult, error) {
	id, _ := getParamInt(meta, "id")
	tgl := getParamString(meta, "tanggal")
	list, err := fetchMasakList(ctx, uc, tgl)
	if err != nil {
		return "", nil, err
	}
	for i := range list {
		if int(list[i].ID) == id {
			fp := HashFingerprint(&list[i])
			var fresh *WritePrepareResult
			if orig, ok := meta["original_params"].(map[string]interface{}); ok {
				r := prepareHapusProduksiMasak(ctx, uc, orig, ref)
				fresh = &r
			}
			return fp, fresh, nil
		}
	}
	return "", nil, fmt.Errorf("catatan produksi masak #%d sudah tidak ada", id)
}

func prepareProduksiMatang(_ context.Context, _ UserContext, params map[string]interface{}, ref ReferenceData) WritePrepareResult {
	tgl := getParamString(params, "tanggal")
	brgQ := getParamString(params, "barang", "nama_barang")
	qty, hasQty := getParamFloat(params, "qty_matang", "qty", "jumlah")
	if hasQty && qty <= 0 {
		return WritePrepareResult{Rejected: true, Message: "Jumlah matang harus lebih besar dari 0."}
	}
	var missing, labels []string
	var buttons []TombolPilihan
	if tgl == "" || !IsValidDateYYYYMMDD(tgl) {
		missing = append(missing, "tanggal")
		labels = append(labels, "tanggal produksi")
		buttons = append(buttons, DateQuickButtons()...)
	}
	if brgQ == "" {
		missing = append(missing, "barang")
		labels = append(labels, "nama barang/roti")
	}
	if !hasQty || qty <= 0 {
		missing = append(missing, "qty_matang")
		labels = append(labels, "jumlah matang (pcs)")
	}
	if len(missing) > 0 {
		return WritePrepareResult{NeedsInput: true, Message: "Untuk mencatat produksi matang, mohon lengkapi: " + strings.Join(labels, ", ") + ".", Tombol: buttons, DraftParams: params, MissingFields: missing}
	}
	brg, amb := matchBarangFromRef(brgQ, ref)
	if brg == nil {
		if len(amb) > 0 {
			btns := make([]TombolPilihan, 0, len(amb))
			for _, x := range amb {
				btns = append(btns, TombolPilihan{Label: x.NamaBarang, Nilai: fmt.Sprintf("barang_id:%d", x.ID)})
			}
			return WritePrepareResult{NeedsInput: true, Message: "Pilih barang yang dimaksud:", Tombol: btns, DraftParams: params, MissingFields: []string{"barang"}}
		}
		return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Barang '%s' tidak ditemukan.", brgQ)}
	}
	payload := map[string]interface{}{"tanggal": tgl, "barang_id": brg.ID, "qty_matang": qty}
	msg := fmt.Sprintf("Pratinjau Catat Produksi Matang:\n• Tanggal: %s\n• Barang: %s\n• Qty Matang: %s pcs\n• Dampak: Stok kemasan/komposit terkait akan terpotong otomatis.\n\nSilakan klik Simpan atau Batal.",
		FormatTanggalIndo(tgl), brg.NamaBarang, FormatAngka(qty))
	return WritePrepareResult{
		Ready: true, Method: http.MethodPost, Path: "/api/produksi/matang",
		PayloadBody: payload, SidikData: HashFingerprint(payload), PreviewText: msg,
		Meta: map[string]interface{}{"barang": brg.NamaBarang},
	}
}

func prepareHapusProduksiMatang(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) WritePrepareResult {
	id, hasID := getParamInt(params, "matang_id", "id")
	tgl := getParamString(params, "tanggal")
	brgQ := strings.ToLower(getParamString(params, "barang", "nama_barang"))

	if !hasID && (tgl == "" || !IsValidDateYYYYMMDD(tgl)) {
		return WritePrepareResult{
			NeedsInput:    true,
			Message:       "Catatan produksi matang tanggal berapa yang ingin dihapus?",
			Tombol:        DateQuickButtons(),
			DraftParams:   params,
			MissingFields: []string{"tanggal"},
		}
	}

	if hasID && id > 0 && tgl == "" {
		tgl = TodayWIB()
		if listToday, err := fetchMatangList(ctx, uc, tgl); err == nil {
			foundToday := false
			for _, it := range listToday {
				if int(it.ID) == id {
					foundToday = true
					break
				}
			}
			if !foundToday && database.DB != nil {
				var row models.ProduksiMatang
				if err := database.DB.Select("tanggal").First(&row, id).Error; err == nil {
					tgl = row.Tanggal.Format("2006-01-02")
				}
			}
		}
	}

	list, err := fetchMatangList(ctx, uc, tgl)
	if err != nil {
		return WritePrepareResult{Rejected: true, Message: "Gagal mengambil data produksi matang: " + err.Error()}
	}

	var target *produksiMatangAPI
	if hasID && id > 0 {
		for i := range list {
			if int(list[i].ID) == id {
				target = &list[i]
				break
			}
		}
		if target == nil {
			return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Catatan produksi matang #%d tidak ditemukan.", id)}
		}
	} else {
		var matches []produksiMatangAPI
		for _, m := range list {
			if brgQ != "" && !strings.Contains(strings.ToLower(m.Barang.NamaBarang), brgQ) {
				continue
			}
			matches = append(matches, m)
		}
		if len(matches) == 0 {
			return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Tidak ditemukan catatan produksi matang pada %s.", FormatTanggalIndo(tgl))}
		}
		if len(matches) > 1 {
			btns := make([]TombolPilihan, 0, len(matches))
			for i, m := range matches {
				if i >= 5 {
					break
				}
				btns = append(btns, TombolPilihan{
					Label: fmt.Sprintf("#%d %s (%s pcs)", m.ID, m.Barang.NamaBarang, FormatAngka(m.QtyMatang)),
					Nilai: fmt.Sprintf("matang_id:%d", m.ID),
				})
			}
			return WritePrepareResult{
				NeedsInput:    true,
				Message:       fmt.Sprintf("Ditemukan %d catatan produksi matang pada %s. Pilih yang ingin dihapus:", len(matches), FormatTanggalIndo(tgl)),
				Tombol:        btns,
				DraftParams:   MergeDraftParams(params, map[string]interface{}{"tanggal": tgl}),
				MissingFields: []string{"matang_id"},
			}
		}
		target = &matches[0]
	}

	tglRec := tgl
	if len(target.Tanggal) >= 10 {
		tglRec = target.Tanggal[:10]
	}
	normParams := MergeDraftParams(params, map[string]interface{}{"matang_id": target.ID, "tanggal": tglRec})
	msg := fmt.Sprintf("Pratinjau Hapus Produksi Matang #%d:\n• Tanggal: %s\n• Barang: %s\n• Jumlah Matang: %s pcs\n• Dampak Stok: Stok kemasan dan komposit terkait %s pcs produk ini akan dikembalikan ke gudang.\n\nSilakan klik Simpan atau Batal.",
		target.ID, FormatTanggalIndo(tglRec), target.Barang.NamaBarang, FormatAngka(target.QtyMatang), FormatAngka(target.QtyMatang))
	return WritePrepareResult{
		Ready: true, DraftParams: normParams, Method: http.MethodDelete, Path: fmt.Sprintf("/api/produksi/matang/%d", target.ID),
		PayloadBody: nil, SidikData: HashFingerprint(target), PreviewText: msg,
		Meta: map[string]interface{}{"id": target.ID, "tanggal": tglRec, "original_params": normParams},
	}
}

func recheckHapusMatang(ctx context.Context, uc UserContext, meta map[string]interface{}, ref ReferenceData) (string, *WritePrepareResult, error) {
	id, _ := getParamInt(meta, "id")
	tgl := getParamString(meta, "tanggal")
	list, err := fetchMatangList(ctx, uc, tgl)
	if err != nil {
		return "", nil, err
	}
	for i := range list {
		if int(list[i].ID) == id {
			fp := HashFingerprint(&list[i])
			var fresh *WritePrepareResult
			if orig, ok := meta["original_params"].(map[string]interface{}); ok {
				r := prepareHapusProduksiMatang(ctx, uc, orig, ref)
				fresh = &r
			}
			return fp, fresh, nil
		}
	}
	return "", nil, fmt.Errorf("catatan produksi matang #%d sudah tidak ada", id)
}

// ============================================================================
// 3. BARANG RUSAK / AFKIR (CATAT & HAPUS DENGAN GET LOOKUP + RECHECK)
// ============================================================================

func prepareBarangRusak(_ context.Context, _ UserContext, params map[string]interface{}, ref ReferenceData) WritePrepareResult {
	tgl := getParamString(params, "tanggal")
	brgQ := getParamString(params, "barang", "nama_barang")
	qty, hasQty := getParamFloat(params, "qty", "jumlah")
	ket := getParamString(params, "keterangan", "alasan")
	if hasQty && qty <= 0 {
		return WritePrepareResult{Rejected: true, Message: "Jumlah barang rusak harus lebih besar dari 0."}
	}

	var missing, labels []string
	var buttons []TombolPilihan
	if tgl == "" || !IsValidDateYYYYMMDD(tgl) {
		missing = append(missing, "tanggal")
		labels = append(labels, "tanggal")
		buttons = append(buttons, DateQuickButtons()...)
	}
	if brgQ == "" {
		missing = append(missing, "barang")
		labels = append(labels, "nama barang")
	}
	if !hasQty || qty <= 0 {
		missing = append(missing, "qty")
		labels = append(labels, "jumlah rusak")
	}
	if ket == "" {
		missing = append(missing, "keterangan")
		labels = append(labels, "keterangan kerusakan/alasan")
	}
	if len(missing) > 0 {
		return WritePrepareResult{NeedsInput: true, Message: "Untuk mencatat barang rusak/afkir, mohon lengkapi: " + strings.Join(labels, ", ") + ".", Tombol: buttons, DraftParams: params, MissingFields: missing}
	}

	brg, amb := matchBarangFromRef(brgQ, ref)
	if brg == nil {
		if len(amb) > 0 {
			btns := make([]TombolPilihan, 0, len(amb))
			for _, x := range amb {
				btns = append(btns, TombolPilihan{Label: x.NamaBarang, Nilai: fmt.Sprintf("barang_id:%d", x.ID)})
			}
			return WritePrepareResult{NeedsInput: true, Message: "Pilih barang yang dimaksud:", Tombol: btns, DraftParams: params, MissingFields: []string{"barang"}}
		}
		return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Barang '%s' tidak ditemukan.", brgQ)}
	}

	payload := map[string]interface{}{"tanggal": tgl, "barang_id": brg.ID, "qty": qty, "keterangan": ket}
	msg := fmt.Sprintf("Pratinjau Catat Barang Rusak/Afkir:\n• Tanggal: %s\n• Barang: %s\n• Jumlah: %s pcs\n• Keterangan: %s\n\nSilakan klik Simpan atau Batal.",
		FormatTanggalIndo(tgl), brg.NamaBarang, FormatAngka(qty), ket)
	return WritePrepareResult{
		Ready: true, Method: http.MethodPost, Path: "/api/inventory/rusak",
		PayloadBody: payload, SidikData: HashFingerprint(payload), PreviewText: msg,
		Meta: map[string]interface{}{"barang": brg.NamaBarang},
	}
}

func prepareHapusBarangRusak(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) WritePrepareResult {
	id, hasID := getParamInt(params, "rusak_id", "id")
	tgl := getParamString(params, "tanggal")
	brgQ := strings.ToLower(getParamString(params, "barang", "nama_barang"))

	if !hasID && (tgl == "" || !IsValidDateYYYYMMDD(tgl)) {
		return WritePrepareResult{
			NeedsInput:    true,
			Message:       "Catatan barang rusak tanggal berapa yang ingin dihapus?",
			Tombol:        DateQuickButtons(),
			DraftParams:   params,
			MissingFields: []string{"tanggal"},
		}
	}

	if hasID && id > 0 && tgl == "" {
		tgl = TodayWIB()
		if listToday, err := fetchRusakList(ctx, uc, tgl); err == nil {
			foundToday := false
			for _, it := range listToday {
				if int(it.ID) == id {
					foundToday = true
					break
				}
			}
			if !foundToday && database.DB != nil {
				var row models.BarangRusak
				if err := database.DB.Select("tanggal").First(&row, id).Error; err == nil {
					tgl = row.Tanggal.Format("2006-01-02")
				}
			}
		}
	}

	list, err := fetchRusakList(ctx, uc, tgl)
	if err != nil {
		return WritePrepareResult{Rejected: true, Message: "Gagal mengambil data barang rusak: " + err.Error()}
	}

	var target *barangRusakAPI
	if hasID && id > 0 {
		for i := range list {
			if int(list[i].ID) == id {
				target = &list[i]
				break
			}
		}
		if target == nil {
			return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Catatan barang rusak #%d tidak ditemukan.", id)}
		}
	} else {
		var matches []barangRusakAPI
		for _, r := range list {
			if brgQ != "" && !strings.Contains(strings.ToLower(r.Barang.NamaBarang+" "+r.Keterangan), brgQ) {
				continue
			}
			matches = append(matches, r)
		}
		if len(matches) == 0 {
			return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Tidak ditemukan catatan barang rusak pada %s.", FormatTanggalIndo(tgl))}
		}
		if len(matches) > 1 {
			btns := make([]TombolPilihan, 0, len(matches))
			for i, m := range matches {
				if i >= 5 {
					break
				}
				btns = append(btns, TombolPilihan{
					Label: fmt.Sprintf("#%d %s (%s pcs - %s)", m.ID, m.Barang.NamaBarang, FormatAngka(m.Qty), truncateStr(m.Keterangan, 16)),
					Nilai: fmt.Sprintf("rusak_id:%d", m.ID),
				})
			}
			return WritePrepareResult{
				NeedsInput:    true,
				Message:       fmt.Sprintf("Ditemukan %d catatan barang rusak pada %s. Pilih yang ingin dihapus:", len(matches), FormatTanggalIndo(tgl)),
				Tombol:        btns,
				DraftParams:   MergeDraftParams(params, map[string]interface{}{"tanggal": tgl}),
				MissingFields: []string{"rusak_id"},
			}
		}
		target = &matches[0]
	}

	tglRec := tgl
	if len(target.Tanggal) >= 10 {
		tglRec = target.Tanggal[:10]
	}
	normParams := MergeDraftParams(params, map[string]interface{}{"rusak_id": target.ID, "tanggal": tglRec})
	msg := fmt.Sprintf("Pratinjau Hapus Barang Rusak/Afkir #%d:\n• Tanggal: %s\n• Barang: %s\n• Jumlah: %s pcs\n• Keterangan: %s\n• Dampak: Pengurangan afkir %s pcs ini akan dibatalkan pada perhitungan sisa layak jual.\n\nSilakan klik Simpan atau Batal.",
		target.ID, FormatTanggalIndo(tglRec), target.Barang.NamaBarang, FormatAngka(target.Qty), target.Keterangan, FormatAngka(target.Qty))
	return WritePrepareResult{
		Ready: true, DraftParams: normParams, Method: http.MethodDelete, Path: fmt.Sprintf("/api/inventory/rusak/%d", target.ID),
		PayloadBody: nil, SidikData: HashFingerprint(target), PreviewText: msg,
		Meta: map[string]interface{}{"id": target.ID, "tanggal": tglRec, "original_params": normParams},
	}
}

func recheckHapusRusak(ctx context.Context, uc UserContext, meta map[string]interface{}, ref ReferenceData) (string, *WritePrepareResult, error) {
	id, _ := getParamInt(meta, "id")
	tgl := getParamString(meta, "tanggal")
	list, err := fetchRusakList(ctx, uc, tgl)
	if err != nil {
		return "", nil, err
	}
	for i := range list {
		if int(list[i].ID) == id {
			fp := HashFingerprint(&list[i])
			var fresh *WritePrepareResult
			if orig, ok := meta["original_params"].(map[string]interface{}); ok {
				r := prepareHapusBarangRusak(ctx, uc, orig, ref)
				fresh = &r
			}
			return fp, fresh, nil
		}
	}
	return "", nil, fmt.Errorf("catatan barang rusak #%d sudah tidak ada", id)
}

// ============================================================================
// 4. PECAH BARANG (KONVERSI BAHAN: CATAT & HAPUS DENGAN GET LOOKUP + RECHECK)
// ============================================================================

func preparePecahBarang(_ context.Context, _ UserContext, params map[string]interface{}, ref ReferenceData) WritePrepareResult {
	tgl := getParamString(params, "tanggal")
	asalQ := getParamString(params, "bahan_asal", "asal")
	qtyAsal, hasQtyAsal := getParamFloat(params, "qty_asal", "jumlah_asal")
	ket := getParamString(params, "keterangan")

	var normHasil []interface{}
	rawHasil, _ := params["hasil"].([]interface{})
	if len(rawHasil) == 0 {
		rawHasil, _ = params["details"].([]interface{})
	}
	if len(rawHasil) == 0 {
		if h := getParamString(params, "bahan_hasil"); h != "" {
			if qh, ok := getParamFloat(params, "qty_hasil"); ok {
				rawHasil = []interface{}{map[string]interface{}{"bahan_hasil": h, "qty_hasil": qh}}
			}
		}
	}
	for _, el := range rawHasil {
		if m, ok := el.(map[string]interface{}); ok {
			normHasil = append(normHasil, cloneParams(m))
		}
	}
	normParams := cloneParams(params)
	if len(normHasil) > 0 {
		normParams["hasil"] = normHasil
	}

	if hasQtyAsal && qtyAsal <= 0 {
		return WritePrepareResult{Rejected: true, Message: "Jumlah bahan asal harus lebih besar dari 0."}
	}

	var missing, labels []string
	var buttons []TombolPilihan
	if tgl == "" || !IsValidDateYYYYMMDD(tgl) {
		missing = append(missing, "tanggal")
		labels = append(labels, "tanggal")
		buttons = append(buttons, DateQuickButtons()...)
	}
	if asalQ == "" {
		missing = append(missing, "bahan_asal")
		labels = append(labels, "bahan asal")
	}
	if !hasQtyAsal || qtyAsal <= 0 {
		missing = append(missing, "qty_asal")
		labels = append(labels, "jumlah bahan asal")
	}
	if len(normHasil) == 0 {
		missing = append(missing, "hasil")
		labels = append(labels, "bahan hasil pecahan dan jumlahnya")
	}
	if len(missing) > 0 {
		return WritePrepareResult{NeedsInput: true, Message: "Untuk mencatat pecah barang, mohon lengkapi: " + strings.Join(labels, ", ") + ".", Tombol: buttons, DraftParams: normParams, MissingFields: missing}
	}

	asal, ambAsal := matchBahanFromRef(asalQ, ref)
	if asal == nil {
		if len(ambAsal) > 0 {
			btns := make([]TombolPilihan, 0, len(ambAsal))
			for _, x := range ambAsal {
				btns = append(btns, TombolPilihan{Label: x.NamaBahan, Nilai: fmt.Sprintf("bahan_asal_id:%d", x.ID)})
			}
			return WritePrepareResult{NeedsInput: true, Message: fmt.Sprintf("Bahan asal '%s' mirip beberapa bahan. Pilih bahan asal:", asalQ), Tombol: btns, DraftParams: normParams, MissingFields: []string{"bahan_asal"}}
		}
		return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Bahan asal '%s' tidak ditemukan.", asalQ)}
	}
	normParams["bahan_asal"] = asal.NamaBahan

	if asal.Stok < qtyAsal {
		return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Stok %s tidak cukup (tersedia %s %s, diminta %s %s).", asal.NamaBahan, FormatAngka(asal.Stok), asal.Satuan, FormatAngka(qtyAsal), asal.Satuan)}
	}

	type hasilPayload struct {
		BahanHasilID uint    `json:"bahan_hasil_id"`
		QtyHasil     float64 `json:"qty_hasil"`
	}
	var details []hasilPayload
	var lines []string
	tracked := []uint{asal.ID}

	for idx, el := range normHasil {
		m, ok := el.(map[string]interface{})
		if !ok {
			continue
		}
		hQ := getParamString(m, "bahan_hasil", "bahan", "nama_bahan")
		qh, hasQH := getParamFloat(m, "qty_hasil", "qty", "jumlah")
		if !hasQH || qh <= 0 {
			return WritePrepareResult{Rejected: true, Message: "Jumlah bahan hasil harus lebih besar dari 0."}
		}
		bh, ambBh := matchBahanFromRef(hQ, ref)
		if bh == nil {
			if len(ambBh) > 0 {
				// Perbaikan #4 & #8: pilihan bahan hasil ambigu mengganti hasil[idx]["bahan_hasil"] berbasis ID!
				btns := make([]TombolPilihan, 0, len(ambBh))
				for _, x := range ambBh {
					btns = append(btns, TombolPilihan{Label: x.NamaBahan, Nilai: fmt.Sprintf("pilih_item:%d:%d", idx, x.ID)})
				}
				return WritePrepareResult{
					NeedsInput:    true,
					Message:       fmt.Sprintf("Bahan hasil '%s' (item #%d) mirip beberapa bahan. Pilih yang tepat:", hQ, idx+1),
					Tombol:        btns,
					DraftParams:   normParams,
					MissingFields: []string{"hasil"},
					ChoiceKey:     "hasil",
					ChoiceIndex:   idx,
					ChoiceField:   "bahan_hasil",
				}
			}
			return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Bahan hasil '%s' tidak ditemukan.", hQ)}
		}
		m["bahan_hasil"] = bh.NamaBahan
		details = append(details, hasilPayload{BahanHasilID: bh.ID, QtyHasil: qh})
		tracked = append(tracked, bh.ID)
		lines = append(lines, fmt.Sprintf("• Hasil %s: +%s %s (stok %s → %s %s)",
			bh.NamaBahan, FormatAngka(qh), bh.Satuan, FormatAngka(bh.Stok), FormatAngka(bh.Stok+qh), bh.Satuan))
	}
	if ket == "" {
		ket = "Pecah barang via Asisten"
	}

	payload := map[string]interface{}{
		"tanggal":       tgl,
		"bahan_asal_id": asal.ID,
		"qty_asal":      qtyAsal,
		"keterangan":    ket,
		"details":       details,
	}
	msg := fmt.Sprintf("Pratinjau Pecah Barang:\n• Tanggal: %s\n• Bahan Asal: %s (-%s %s, stok %s → %s %s)\n%s\n\nSilakan klik Simpan atau Batal.",
		FormatTanggalIndo(tgl), asal.NamaBahan, FormatAngka(qtyAsal), asal.Satuan, FormatAngka(asal.Stok), FormatAngka(asal.Stok-qtyAsal), asal.Satuan, strings.Join(lines, "\n"))
	return WritePrepareResult{
		Ready: true, DraftParams: normParams, Method: http.MethodPost, Path: "/api/inventory/pecah-barang",
		PayloadBody: payload, SidikData: HashFingerprint(asal), PreviewText: msg,
		Meta: map[string]interface{}{"bahan_ids": tracked},
	}
}

func prepareHapusPecahBarang(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) WritePrepareResult {
	id, hasID := getParamInt(params, "pecah_id", "id")
	tgl := getParamString(params, "tanggal")
	bahanQ := strings.ToLower(getParamString(params, "bahan_asal", "bahan", "keterangan"))

	if !hasID && tgl == "" && bahanQ == "" {
		return WritePrepareResult{
			NeedsInput:    true,
			Message:       "Catatan pecah barang mana yang ingin dihapus? Sebutkan ID, tanggal, atau nama bahannya.",
			Tombol:        DateQuickButtons(),
			DraftParams:   params,
			MissingFields: []string{"pecah_id"},
		}
	}

	list, err := fetchPecahList(ctx, uc)
	if err != nil {
		return WritePrepareResult{Rejected: true, Message: "Gagal mengambil riwayat pecah barang: " + err.Error()}
	}

	var target *pecahBarangAPI
	if hasID && id > 0 {
		for i := range list {
			if int(list[i].ID) == id {
				target = &list[i]
				break
			}
		}
		if target == nil {
			return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Riwayat pecah barang #%d tidak ditemukan.", id)}
		}
	} else {
		var matches []pecahBarangAPI
		for _, p := range list {
			if tgl != "" && !strings.HasPrefix(p.Tanggal, tgl) {
				continue
			}
			if bahanQ != "" && !strings.Contains(strings.ToLower(p.BahanAsal.NamaBahan+" "+p.Keterangan), bahanQ) {
				continue
			}
			matches = append(matches, p)
		}
		if len(matches) == 0 {
			return WritePrepareResult{Rejected: true, Message: "Riwayat pecah barang yang dimaksud tidak ditemukan."}
		}
		if len(matches) > 1 {
			btns := make([]TombolPilihan, 0, len(matches))
			for i, m := range matches {
				if i >= 5 {
					break
				}
				btns = append(btns, TombolPilihan{
					Label: fmt.Sprintf("#%d [%s] %s (%s %s)", m.ID, FormatTanggalIndo(m.Tanggal), m.BahanAsal.NamaBahan, FormatAngka(m.QtyAsal), m.BahanAsal.Satuan),
					Nilai: fmt.Sprintf("pecah_id:%d", m.ID),
				})
			}
			return WritePrepareResult{
				NeedsInput:    true,
				Message:       fmt.Sprintf("Ditemukan %d riwayat pecah barang. Pilih yang ingin dihapus:", len(matches)),
				Tombol:        btns,
				DraftParams:   params,
				MissingFields: []string{"pecah_id"},
			}
		}
		target = &matches[0]
	}

	var hasilLines []string
	for _, d := range target.Details {
		hasilLines = append(hasilLines, fmt.Sprintf("• %s: -%s %s (ditarik kembali)", d.BahanHasil.NamaBahan, FormatAngka(d.QtyHasil), d.BahanHasil.Satuan))
	}
	normParams := MergeDraftParams(params, map[string]interface{}{"pecah_id": target.ID, "tanggal": normalizeDateOnly(target.Tanggal)})
	msg := fmt.Sprintf("Pratinjau Hapus Pecah Barang #%d:\n• Tanggal: %s\n• Keterangan: %s\n• Dampak Stok:\n  - Bahan Asal %s: +%s %s (dikembalikan)\n%s\n\nSilakan klik Simpan atau Batal.",
		target.ID, FormatTanggalIndo(target.Tanggal), target.Keterangan,
		target.BahanAsal.NamaBahan, FormatAngka(target.QtyAsal), target.BahanAsal.Satuan,
		strings.Join(hasilLines, "\n"))

	return WritePrepareResult{
		Ready: true, DraftParams: normParams, Method: http.MethodDelete, Path: fmt.Sprintf("/api/inventory/pecah-barang/%d", target.ID),
		PayloadBody: nil, SidikData: HashFingerprint(target), PreviewText: msg,
		Meta: map[string]interface{}{"id": target.ID, "original_params": normParams},
	}
}

func recheckHapusPecah(ctx context.Context, uc UserContext, meta map[string]interface{}, ref ReferenceData) (string, *WritePrepareResult, error) {
	id, _ := getParamInt(meta, "id")
	list, err := fetchPecahList(ctx, uc)
	if err != nil {
		return "", nil, err
	}
	for i := range list {
		if int(list[i].ID) == id {
			fp := HashFingerprint(&list[i])
			var fresh *WritePrepareResult
			if orig, ok := meta["original_params"].(map[string]interface{}); ok {
				r := prepareHapusPecahBarang(ctx, uc, orig, ref)
				fresh = &r
			}
			return fp, fresh, nil
		}
	}
	return "", nil, fmt.Errorf("riwayat pecah barang #%d sudah tidak ada", id)
}

// ============================================================================
// 5. STOCK OPNAME (D3 konversi satuan + Tahap 4.3 tampilkan sistem, fisik, selisih)
// ============================================================================

func prepareOpname(_ context.Context, _ UserContext, params map[string]interface{}, ref ReferenceData) WritePrepareResult {
	bahanQ := getParamString(params, "bahan", "nama_bahan")
	stokFisikIn, hasFisik := getParamFloat(params, "stok_fisik", "fisik", "stok")
	satIn := getParamString(params, "satuan")
	ket := getParamString(params, "keterangan")

	if hasFisik && stokFisikIn < 0 {
		return WritePrepareResult{Rejected: true, Message: "Stok fisik tidak boleh negatif."}
	}

	var missing, labels []string
	if bahanQ == "" {
		missing = append(missing, "bahan")
		labels = append(labels, "nama bahan")
	}
	if !hasFisik {
		missing = append(missing, "stok_fisik")
		labels = append(labels, "stok fisik nyata")
	}
	if satIn == "" {
		missing = append(missing, "satuan")
		labels = append(labels, "satuan stok fisik")
	}
	if len(missing) > 0 {
		return WritePrepareResult{
			NeedsInput:    true,
			Message:       "Untuk melakukan stock opname, mohon lengkapi: " + strings.Join(labels, ", ") + ".",
			DraftParams:   params,
			MissingFields: missing,
		}
	}

	bh, amb := matchBahanFromRef(bahanQ, ref)
	if bh == nil {
		if len(amb) > 0 {
			btns := make([]TombolPilihan, 0, len(amb))
			for _, x := range amb {
				btns = append(btns, TombolPilihan{Label: x.NamaBahan, Nilai: fmt.Sprintf("bahan_id:%d", x.ID)})
			}
			return WritePrepareResult{NeedsInput: true, Message: "Pilih bahan untuk opname:", Tombol: btns, DraftParams: params, MissingFields: []string{"bahan"}}
		}
		return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Bahan '%s' tidak ditemukan.", bahanQ)}
	}

	satName, konv, okSat := resolveSatuanBahan(*bh, satIn)
	if !okSat {
		return WritePrepareResult{
			Rejected: true,
			Message:  fmt.Sprintf("Satuan '%s' tidak terdaftar untuk %s. Satuan tersedia: %s.", satIn, bh.NamaBahan, daftarSatuanBahan(*bh)),
		}
	}

	stokFisikDasar := stokFisikIn * konv
	selisihDasar := stokFisikDasar - bh.Stok
	tanda := ""
	if selisihDasar > 0 {
		tanda = "+"
	}
	if ket == "" {
		ket = "Stock opname via Asisten"
	}

	payload := map[string]interface{}{
		"bahan_id":   bh.ID,
		"stok_fisik": stokFisikDasar,
		"keterangan": ket,
	}

	msg := fmt.Sprintf("Pratinjau Stock Opname %s:\n• Stok Sistem: %s %s\n• Stok Fisik: %s %s (= %s %s)\n• Selisih: %s%s %s\n• Keterangan: %s\n\nSilakan klik Simpan untuk menyesuaikan stok atau Batal.",
		bh.NamaBahan,
		FormatAngka(bh.Stok), bh.Satuan,
		FormatAngka(stokFisikIn), satName, FormatAngka(stokFisikDasar), bh.Satuan,
		tanda, FormatAngka(selisihDasar), bh.Satuan,
		ket)

	return WritePrepareResult{
		Ready: true, Method: http.MethodPost, Path: "/api/opname",
		PayloadBody: payload, SidikData: HashFingerprint(bh), PreviewText: msg,
		Meta: map[string]interface{}{
			"bahan_id":        bh.ID,
			"original_params": params,
		},
	}
}

func recheckOpname(ctx context.Context, uc UserContext, meta map[string]interface{}, ref ReferenceData) (string, *WritePrepareResult, error) {
	id, _ := getParamInt(meta, "bahan_id")
	bh, err := fetchBahanByIDInternal(ctx, uc, uint(id))
	if err != nil {
		return "", nil, err
	}
	fp := HashFingerprint(bh)
	var fresh *WritePrepareResult
	if orig, ok := meta["original_params"].(map[string]interface{}); ok {
		r := prepareOpname(ctx, uc, orig, ref)
		fresh = &r
	}
	return fp, fresh, nil
}

// ============================================================================
// 6. SATUAN FAVORIT BAHAN (PUT /api/bahan/:id/satuan-terpilih)
// ============================================================================

func prepareSatuanFavorit(_ context.Context, _ UserContext, params map[string]interface{}, ref ReferenceData) WritePrepareResult {
	bahanQ := getParamString(params, "bahan", "nama_bahan")
	satuanFav := getParamString(params, "satuan_terpilih", "satuan")

	if bahanQ == "" || satuanFav == "" {
		return WritePrepareResult{
			NeedsInput:    true,
			Message:       "Sebutkan nama bahan dan satuan favorit yang diinginkan (atau 'dasar' untuk kembali ke satuan dasar).",
			DraftParams:   params,
			MissingFields: []string{"bahan", "satuan_terpilih"},
		}
	}

	bh, amb := matchBahanFromRef(bahanQ, ref)
	if bh == nil {
		if len(amb) > 0 {
			btns := make([]TombolPilihan, 0, len(amb))
			for _, x := range amb {
				btns = append(btns, TombolPilihan{Label: x.NamaBahan, Nilai: fmt.Sprintf("bahan_id:%d", x.ID)})
			}
			return WritePrepareResult{NeedsInput: true, Message: "Pilih bahan:", Tombol: btns, DraftParams: params, MissingFields: []string{"bahan"}}
		}
		return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Bahan '%s' tidak ditemukan.", bahanQ)}
	}

	satuanToSend := ""
	labelBaru := bh.Satuan + " (satuan dasar)"
	if !strings.EqualFold(satuanFav, "dasar") && !strings.EqualFold(satuanFav, bh.Satuan) {
		matched := ""
		for _, k := range bh.Konversi {
			if strings.EqualFold(k.NamaSatuan, satuanFav) {
				matched = k.NamaSatuan
				break
			}
		}
		if matched == "" {
			return WritePrepareResult{
				Rejected: true,
				Message:  fmt.Sprintf("Satuan '%s' tidak terdaftar untuk %s. Pilihan tersedia: %s.", satuanFav, bh.NamaBahan, daftarSatuanBahan(*bh)),
			}
		}
		satuanToSend = matched
		labelBaru = matched
	}

	labelLama := bh.SatuanTerpilih
	if labelLama == "" {
		labelLama = bh.Satuan + " (satuan dasar)"
	}

	payload := map[string]interface{}{"satuan_terpilih": satuanToSend}
	msg := fmt.Sprintf("Pratinjau Ubah Satuan Favorit %s:\n• Satuan Favorit: %s → %s\n\nSilakan klik Simpan atau Batal.",
		bh.NamaBahan, labelLama, labelBaru)
	return WritePrepareResult{
		Ready: true, Method: http.MethodPut, Path: fmt.Sprintf("/api/bahan/%d/satuan-terpilih", bh.ID),
		PayloadBody: payload, SidikData: HashFingerprint(bh), PreviewText: msg,
		Meta: map[string]interface{}{"bahan_id": bh.ID},
	}
}
