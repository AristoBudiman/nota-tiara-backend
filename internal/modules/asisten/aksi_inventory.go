package asisten

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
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
	// Juga dukung "kg" otomatis jika satuan dasar "gr" dan belum ada di konversi?
	// HATI-HATI: D3 meminta konversi persis seperti MasterBahan.vue & StockOpname.vue (hanya satuan dasar atau yang terdaftar di konversi)!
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

func prepareCatatPembelian(_ context.Context, _ UserContext, params map[string]interface{}, ref ReferenceData) WritePrepareResult {
	tgl := getParamString(params, "tanggal")
	isLunas, hasLunas := getParamBool(params, "is_lunas", "lunas")
	keterangan := getParamString(params, "keterangan")

	// Dukung items[] atau single-item (bahan, qty, satuan, harga/subtotal)
	rawItems, _ := params["items"].([]interface{})
	if len(rawItems) == 0 {
		if b := getParamString(params, "bahan", "nama_bahan"); b != "" {
			rawItems = []interface{}{params}
		}
	}

	var missing, labels []string
	var buttons []TombolPilihan

	if len(rawItems) == 0 {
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
			DraftParams:   params,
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

	for _, el := range rawItems {
		m, ok := el.(map[string]interface{})
		if !ok {
			continue
		}
		bahanQ := getParamString(m, "bahan", "nama_bahan")
		qtyIn, hasQty := getParamFloat(m, "qty", "jumlah")
		satIn := getParamString(m, "satuan")
		subtotal, hasSub := getParamFloat(m, "subtotal", "total", "harga_total", "harga")
		hargaSat, hasHS := getParamFloat(m, "harga_satuan")

		if hasQty && qtyIn <= 0 {
			return WritePrepareResult{Rejected: true, Message: "Jumlah pembelian bahan harus lebih besar dari 0."}
		}
		if (hasSub && subtotal < 0) || (hasHS && hargaSat < 0) {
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
		if !hasSub && !hasHS {
			itemMiss = append(itemMiss, "harga")
		}
		if len(itemMiss) > 0 {
			return WritePrepareResult{
				NeedsInput:    true,
				Message:       "Mohon lengkapi rincian bahan pembelian: " + strings.Join(itemMiss, ", ") + ".",
				DraftParams:   params,
				MissingFields: []string{"items"},
			}
		}

		bh, amb := matchBahanFromRef(bahanQ, ref)
		if bh == nil {
			if len(amb) > 0 {
				btns := make([]TombolPilihan, 0, len(amb))
				for _, x := range amb {
					btns = append(btns, TombolPilihan{Label: x.NamaBahan, Nilai: "bahan:" + x.NamaBahan})
				}
				return WritePrepareResult{NeedsInput: true, Message: "Pilih bahan yang dimaksud:", Tombol: btns, DraftParams: params, MissingFields: []string{"bahan"}}
			}
			return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Bahan '%s' tidak ditemukan di master bahan.", bahanQ)}
		}

		satName, konv, okSat := resolveSatuanBahan(*bh, satIn)
		if !okSat {
			return WritePrepareResult{
				Rejected: true,
				Message:  fmt.Sprintf("Satuan '%s' tidak terdaftar untuk %s. Satuan tersedia: %s.", satIn, bh.NamaBahan, daftarSatuanBahan(*bh)),
			}
		}

		qtyDasar := qtyIn * konv
		if !hasSub && hasHS {
			subtotal = hargaSat * qtyIn
		}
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
		stLunas = "Lunas"
	}
	msg := fmt.Sprintf("Pratinjau Catat Pembelian Bahan:\n• Tanggal: %s\n• Pembayaran: %s\n• Keterangan: %s\n\nRincian:\n%s\n\n• Total Biaya: %s\n\nSilakan klik Simpan atau Batal.",
		FormatTanggalIndo(tgl), stLunas, keterangan, strings.Join(lines, "\n"), FormatRupiah(grandTotal))

	return WritePrepareResult{
		Ready: true, Method: http.MethodPost, Path: "/api/pembelian",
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
	id, hasID := getParamInt(params, "pembelian_id", "id")
	isLunas, hasLunas := getParamBool(params, "is_lunas", "lunas")
	if !hasID || id <= 0 {
		return WritePrepareResult{NeedsInput: true, Message: "ID nota pembelian mana yang ingin diubah status pembayarannya?", DraftParams: params, MissingFields: []string{"pembelian_id"}}
	}
	if !hasLunas {
		return WritePrepareResult{NeedsInput: true, Message: fmt.Sprintf("Ubah status pembelian #%d menjadi Lunas atau Belum Lunas?", id), Tombol: LunasButtons(), DraftParams: params, MissingFields: []string{"is_lunas"}}
	}
	tglLunas := getParamString(params, "tanggal_lunas")
	if isLunas && tglLunas == "" {
		tglLunas = TodayWIB()
	}
	payload := map[string]interface{}{"is_lunas": isLunas, "tanggal_lunas": tglLunas}
	stTxt := "Belum Lunas"
	if isLunas {
		stTxt = "Lunas"
	}
	msg := fmt.Sprintf("Pratinjau Ubah Status Pembelian #%d:\n• Status Pembayaran → %s\n\nSilakan klik Simpan atau Batal.", id, stTxt)
	return WritePrepareResult{
		Ready: true, Method: http.MethodPut, Path: fmt.Sprintf("/api/pembelian/%d/status", id),
		PayloadBody: payload, SidikData: HashFingerprint(map[string]interface{}{"id": id, "lunas": isLunas}), PreviewText: msg,
		Meta: map[string]interface{}{"pembelian_id": id},
	}
}

func prepareHapusPulihkanPembelian(_ context.Context, _ UserContext, params map[string]interface{}, isHapus bool) WritePrepareResult {
	id, hasID := getParamInt(params, "pembelian_id", "id")
	if !hasID || id <= 0 {
		return WritePrepareResult{NeedsInput: true, Message: "ID nota pembelian mana yang dimaksud?", DraftParams: params, MissingFields: []string{"pembelian_id"}}
	}
	if isHapus {
		msg := fmt.Sprintf("Pratinjau Hapus/Batalkan Pembelian #%d:\n• Stok bahan dari nota belanja ini akan dikurangi kembali, dan kas (jika lunas & sinkron aktif) akan dikembalikan.\n\nSilakan klik Simpan atau Batal.", id)
		return WritePrepareResult{
			Ready: true, Method: http.MethodDelete, Path: fmt.Sprintf("/api/pembelian/%d", id),
			PayloadBody: nil, SidikData: HashFingerprint(id), PreviewText: msg,
			Meta: map[string]interface{}{"pembelian_id": id},
		}
	}
	msg := fmt.Sprintf("Pratinjau Pulihkan Pembelian #%d:\n• Stok bahan akan ditambahkan kembali dan kas (jika lunas & sinkron aktif) akan dipotong kembali.\n\nSilakan klik Simpan atau Batal.", id)
	return WritePrepareResult{
		Ready: true, Method: http.MethodPut, Path: fmt.Sprintf("/api/pembelian/%d/pulihkan", id),
		PayloadBody: nil, SidikData: HashFingerprint(id), PreviewText: msg,
		Meta: map[string]interface{}{"pembelian_id": id},
	}
}

// ============================================================================
// 2. PRODUKSI MASAK & MATANG (CATAT & HAPUS)
// ============================================================================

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
			names := make([]string, 0, len(amb))
			for _, x := range amb {
				names = append(names, x.NamaResep)
			}
			return WritePrepareResult{NeedsInput: true, Message: "Resep mirip beberapa nama (" + strings.Join(names, ", ") + "). Pilih nama resep yang tepat:", DraftParams: params, MissingFields: []string{"resep"}}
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

func prepareHapusByID(params map[string]interface{}, idKey, label, pathPrefix string) WritePrepareResult {
	id, hasID := getParamInt(params, idKey, "id")
	if !hasID || id <= 0 {
		return WritePrepareResult{NeedsInput: true, Message: fmt.Sprintf("ID catatan %s mana yang ingin dihapus?", label), DraftParams: params, MissingFields: []string{idKey}}
	}
	msg := fmt.Sprintf("Pratinjau Hapus %s #%d:\n• Catatan ini akan dihapus dan dampak stok terkait akan dikembalikan otomatis.\n\nSilakan klik Simpan atau Batal.", label, id)
	return WritePrepareResult{
		Ready: true, Method: http.MethodDelete, Path: fmt.Sprintf("%s/%d", pathPrefix, id),
		PayloadBody: nil, SidikData: HashFingerprint(id), PreviewText: msg,
		Meta: map[string]interface{}{"id": id},
	}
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
				btns = append(btns, TombolPilihan{Label: x.NamaBarang, Nilai: "barang:" + x.NamaBarang})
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

// ============================================================================
// 3. BARANG RUSAK / AFKIR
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
				btns = append(btns, TombolPilihan{Label: x.NamaBarang, Nilai: "barang:" + x.NamaBarang})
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

// ============================================================================
// 4. PECAH BARANG (KONVERSI BAHAN)
// ============================================================================

func preparePecahBarang(_ context.Context, _ UserContext, params map[string]interface{}, ref ReferenceData) WritePrepareResult {
	tgl := getParamString(params, "tanggal")
	asalQ := getParamString(params, "bahan_asal", "asal")
	qtyAsal, hasQtyAsal := getParamFloat(params, "qty_asal", "jumlah_asal")
	ket := getParamString(params, "keterangan")
	rawHasil, _ := params["details"].([]interface{})
	if len(rawHasil) == 0 {
		rawHasil, _ = params["hasil"].([]interface{})
	}
	if len(rawHasil) == 0 {
		if h := getParamString(params, "bahan_hasil"); h != "" {
			if qh, ok := getParamFloat(params, "qty_hasil"); ok {
				rawHasil = []interface{}{map[string]interface{}{"bahan_hasil": h, "qty_hasil": qh}}
			}
		}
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
	if len(rawHasil) == 0 {
		missing = append(missing, "hasil")
		labels = append(labels, "bahan hasil pecahan dan jumlahnya")
	}
	if len(missing) > 0 {
		return WritePrepareResult{NeedsInput: true, Message: "Untuk mencatat pecah barang, mohon lengkapi: " + strings.Join(labels, ", ") + ".", Tombol: buttons, DraftParams: params, MissingFields: missing}
	}

	asal, _ := matchBahanFromRef(asalQ, ref)
	if asal == nil {
		return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Bahan asal '%s' tidak ditemukan.", asalQ)}
	}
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

	for _, el := range rawHasil {
		m, ok := el.(map[string]interface{})
		if !ok {
			continue
		}
		hQ := getParamString(m, "bahan_hasil", "bahan", "nama_bahan")
		qh, hasQH := getParamFloat(m, "qty_hasil", "qty", "jumlah")
		if !hasQH || qh <= 0 {
			return WritePrepareResult{Rejected: true, Message: "Jumlah bahan hasil harus lebih besar dari 0."}
		}
		bh, _ := matchBahanFromRef(hQ, ref)
		if bh == nil {
			return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Bahan hasil '%s' tidak ditemukan.", hQ)}
		}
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
		Ready: true, Method: http.MethodPost, Path: "/api/inventory/pecah-barang",
		PayloadBody: payload, SidikData: HashFingerprint(asal), PreviewText: msg,
		Meta: map[string]interface{}{"bahan_ids": tracked},
	}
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
				btns = append(btns, TombolPilihan{Label: x.NamaBahan, Nilai: "bahan:" + x.NamaBahan})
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

	// Tahap 4.3: Pratinjau wajib menampilkan stok sistem, stok fisik, dan selisih!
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
				btns = append(btns, TombolPilihan{Label: x.NamaBahan, Nilai: "bahan:" + x.NamaBahan})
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
