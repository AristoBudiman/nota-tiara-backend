package asisten

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// ============================================================================
// NOTA PESANAN (PO): BUAT, UBAH, BATAL, PULIHKAN
// ============================================================================

type pesananFullAPI struct {
	ID               uint    `json:"ID"`
	NoNota           string  `json:"NoNota"`
	NamaPemesan      string  `json:"NamaPemesan"`
	TanggalKirim     string  `json:"TanggalKirim"`
	JenisPengambilan string  `json:"JenisPengambilan"`
	TokoID           *uint   `json:"TokoID"`
	NamaTokoSnapshot string  `json:"NamaTokoSnapshot"`
	TotalBayar       float64 `json:"TotalBayar"`
	Ongkir           float64 `json:"ongkir"`
	UangMuka         float64 `json:"uang_muka"`
	TotalVoucher     float64 `json:"total_voucher"`
	SisaTagihan      float64 `json:"sisa_tagihan"`
	Status           string  `json:"Status"`
	IsLunas          bool    `json:"is_lunas"`
	TanggalLunas     *string `json:"tanggal_lunas"`
	AssignedTo       uint    `json:"assigned_to"`
	Details          []struct {
		ID              uint    `json:"ID"`
		BarangID        *uint   `json:"BarangID"`
		NamaBarangBebas string  `json:"NamaBarangBebas"`
		Banyak          int     `json:"Banyak"`
		HargaJual       float64 `json:"HargaJual"`
		Subtotal        float64 `json:"Subtotal"`
		ResepID         *uint   `json:"resep_id"`
		Gramasi         float64 `json:"gramasi"`
		KemasanDetail   []struct {
			BahanID   uint    `json:"bahan_id"`
			Kebutuhan float64 `json:"kebutuhan"`
		} `json:"kemasan_detail"`
		KompositDetail []struct {
			ResepKompositID uint    `json:"resep_komposit_id"`
			Kebutuhan       float64 `json:"kebutuhan"`
		} `json:"komposit_detail"`
	} `json:"Details"`
}

func fetchPesananByIDInternal(ctx context.Context, uc UserContext, id uint) (*pesananFullAPI, error) {
	r, err := CallInternalAPI(ctx, http.MethodGet, fmt.Sprintf("/api/pesanan/%d", id), uc.Token, nil)
	if err != nil {
		return nil, err
	}
	if r.StatusCode != 200 {
		return nil, fmt.Errorf("%s", extractAPIError(r))
	}
	var po pesananFullAPI
	if err := json.Unmarshal(r.Body, &po); err != nil {
		return nil, err
	}
	return &po, nil
}

func resolvePesananTarget(ctx context.Context, uc UserContext, params map[string]interface{}) (*pesananFullAPI, *WritePrepareResult) {
	noNota := getParamString(params, "no_nota")
	pemesan := strings.ToLower(getParamString(params, "nama_pemesan", "pemesan"))
	searchParams := cloneParams(params)

	if id, ok := getParamInt(params, "pesanan_id", "id"); ok && id > 0 {
		po, err := fetchPesananByIDInternal(ctx, uc, uint(id))
		if err == nil {
			conflict := false
			if noNota != "" && !strings.EqualFold(strings.TrimSpace(po.NoNota), strings.TrimSpace(noNota)) {
				conflict = true
			}
			if !conflict && pemesan != "" && !strings.Contains(strings.ToLower(po.NamaPemesan), pemesan) && !strings.Contains(pemesan, strings.ToLower(po.NamaPemesan)) {
				conflict = true
			}
			if !conflict {
				return po, nil
			}
			delete(searchParams, "pesanan_id")
			delete(searchParams, "id")
		} else if noNota == "" && pemesan == "" {
			return nil, &WritePrepareResult{Rejected: true, Message: "Pesanan tidak ditemukan: " + err.Error()}
		} else {
			delete(searchParams, "pesanan_id")
			delete(searchParams, "id")
		}
	}
	if noNota == "" && pemesan == "" {
		return nil, &WritePrepareResult{
			NeedsInput:    true,
			Message:       "Nota pesanan mana yang dimaksud? Sebutkan nomor nota PO atau nama pemesannya.",
			DraftParams:   searchParams,
			MissingFields: []string{"pesanan_id"},
		}
	}
	rList, err := CallInternalAPI(ctx, http.MethodGet, "/api/pesanan/riwayat", uc.Token, nil)
	if err != nil || rList.StatusCode != 200 {
		return nil, &WritePrepareResult{Rejected: true, Message: "Gagal mengambil daftar riwayat pesanan."}
	}
	var list []pesananFullAPI
	_ = json.Unmarshal(rList.Body, &list)

	var matches []pesananFullAPI
	for _, p := range list {
		if noNota != "" {
			if strings.EqualFold(p.NoNota, noNota) {
				matches = append(matches, p)
			}
			continue
		}
		if pemesan != "" && strings.Contains(strings.ToLower(p.NamaPemesan), pemesan) {
			matches = append(matches, p)
		}
	}
	if len(matches) == 0 {
		return nil, &WritePrepareResult{Rejected: true, Message: "Nota pesanan tidak ditemukan."}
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
				Label: fmt.Sprintf("%s (%s - %s)", m.NoNota, m.NamaPemesan, FormatTanggalIndo(m.TanggalKirim)),
				Nilai: fmt.Sprintf("pesanan_id:%d", m.ID),
			})
		}
		return nil, &WritePrepareResult{
			NeedsInput:    true,
			Message:       "Ditemukan beberapa pesanan yang cocok. Pilih salah satu:",
			Tombol:        btns,
			DraftParams:   searchParams,
			MissingFields: []string{"pesanan_id"},
		}
	}
	full, err := fetchPesananByIDInternal(ctx, uc, matches[0].ID)
	if err != nil {
		return nil, &WritePrepareResult{Rejected: true, Message: "Gagal mengambil detail pesanan: " + err.Error()}
	}
	return full, nil
}

func prepareBuatPesanan(ctx context.Context, uc UserContext, params map[string]interface{}, ref ReferenceData) WritePrepareResult {
	namaPemesan := getParamString(params, "nama_pemesan", "pemesan")
	tgl := getParamString(params, "tanggal_kirim", "tanggal")
	jenis := strings.ToUpper(getParamString(params, "jenis_pengambilan", "pengambilan"))
	if jenis != "PABRIK" && jenis != "MITRA" {
		jenis = ""
	}
	tokoQ := getParamString(params, "toko", "nama_toko")
	rawItems, _ := params["items"].([]interface{})
	if len(rawItems) == 0 {
		rawItems, _ = params["details"].([]interface{})
	}

	var missing []string
	var missingLabels []string
	var buttons []TombolPilihan

	if namaPemesan == "" {
		missing = append(missing, "nama_pemesan")
		missingLabels = append(missingLabels, "nama pemesan")
	}
	if tgl == "" || !IsValidDateYYYYMMDD(tgl) {
		missing = append(missing, "tanggal_kirim")
		missingLabels = append(missingLabels, "tanggal kirim")
		buttons = append(buttons, DateQuickButtons()...)
	}
	if jenis == "" {
		missing = append(missing, "jenis_pengambilan")
		missingLabels = append(missingLabels, "jenis pengambilan (PABRIK/MITRA)")
		if len(buttons) == 0 {
			buttons = append(buttons, PengambilanButtons()...)
		}
	} else if jenis == "MITRA" && tokoQ == "" {
		missing = append(missing, "toko")
		missingLabels = append(missingLabels, "nama toko mitra")
	}
	if len(rawItems) == 0 {
		missing = append(missing, "items")
		missingLabels = append(missingLabels, "minimal satu barang beserta jumlah dan harganya")
	}

	if len(missing) > 0 {
		return WritePrepareResult{
			NeedsInput:    true,
			Message:       "Untuk membuat nota pesanan (PO), mohon lengkapi dulu: " + strings.Join(missingLabels, ", ") + ".",
			Tombol:        buttons,
			DraftParams:   params,
			MissingFields: missing,
		}
	}

	var tokoID *uint
	tokoName := "PABRIK"
	tokoIDQuery := "0"
	if jenis == "MITRA" {
		hit, amb := matchTokoFromRef(tokoQ, ref)
		if hit == nil {
			if len(amb) > 0 {
				btns := make([]TombolPilihan, 0, len(amb))
				for _, t := range amb {
					btns = append(btns, TombolPilihan{Label: t.NamaToko, Nilai: fmt.Sprintf("toko_id:%d", t.ID)})
				}
				return WritePrepareResult{
					NeedsInput: true, Message: "Pilih toko mitra penitipan:", Tombol: btns,
					DraftParams: params, MissingFields: []string{"toko"},
				}
			}
			return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Toko '%s' tidak ditemukan.", tokoQ)}
		}
		idVal := hit.ID
		tokoID = &idVal
		tokoName = hit.NamaToko
		tokoIDQuery = fmt.Sprintf("%d", hit.ID)
	}

	ongkir, _ := getParamFloat(params, "ongkir")
	dp, _ := getParamFloat(params, "uang_muka", "dp")
	voucher, _ := getParamFloat(params, "total_voucher", "voucher")
	if ongkir < 0 || dp < 0 || voucher < 0 {
		return WritePrepareResult{Rejected: true, Message: "Ongkir, uang muka (DP), atau voucher tidak boleh negatif."}
	}
	isLunas, _ := getParamBool(params, "is_lunas", "lunas")
	status := strings.ToUpper(getParamString(params, "status"))
	if status == "" {
		status = "BELUM DIAMBIL"
	}

	type poDetailPayload struct {
		BarangID        *uint         `json:"barang_id"`
		NamaBarangBebas string        `json:"nama_barang_bebas"`
		Banyak          int           `json:"banyak"`
		HargaJual       float64       `json:"harga_jual"`
		ResepID         *uint         `json:"resep_id"`
		Gramasi         float64       `json:"gramasi"`
		KemasanDetail   []interface{} `json:"kemasan_detail"`
		KompositDetail  []interface{} `json:"komposit_detail"`
	}
	var payloadDetails []poDetailPayload
	var lines []string
	totalBayar := 0.0

	normPOItems := make([]interface{}, 0, len(rawItems))
	for _, el := range rawItems {
		if m, ok := el.(map[string]interface{}); ok {
			normPOItems = append(normPOItems, cloneParams(m))
		}
	}
	normPOParams := cloneParams(params)
	normPOParams["items"] = normPOItems

	for idx, el := range normPOItems {
		m, ok := el.(map[string]interface{})
		if !ok {
			continue
		}
		name := getParamString(m, "barang", "nama_barang", "nama_barang_bebas", "nama")
		qty, hasQty := getParamInt(m, "banyak", "qty", "jumlah")
		harga, hasHarga := getParamFloat(m, "harga_jual", "harga")
		if name == "" || !hasQty || qty <= 0 {
			return WritePrepareResult{Rejected: true, Message: "Setiap barang pesanan wajib memiliki nama dan jumlah lebih dari 0."}
		}
		if hasHarga && harga < 0 {
			return WritePrepareResult{Rejected: true, Message: "Harga barang tidak boleh negatif."}
		}

		var bID *uint
		finalName := name
		brg, ambBrg := matchBarangFromRef(name, ref)
		if brg != nil {
			idCopy := brg.ID
			bID = &idCopy
			finalName = brg.NamaBarang
			m["barang"] = brg.NamaBarang
			if !hasHarga {
				harga = brg.HargaDefault
				hasHarga = true
			}
		} else if len(ambBrg) > 1 && !hasHarga {
			// Jika mirip beberapa barang master dan harga kustom belum disebut, tanyakan pilihan barang pada index ini
			btns := make([]TombolPilihan, 0, len(ambBrg))
			for _, x := range ambBrg {
				btns = append(btns, TombolPilihan{Label: x.NamaBarang, Nilai: fmt.Sprintf("pilih_item:%d:%d", idx, x.ID)})
			}
			return WritePrepareResult{
				NeedsInput:    true,
				Message:       fmt.Sprintf("Barang '%s' (item #%d) mirip dengan beberapa produk master. Pilih barang yang tepat:", name, idx+1),
				Tombol:        btns,
				DraftParams:   normPOParams,
				MissingFields: []string{"items"},
				ChoiceKey:     "items",
				ChoiceIndex:   idx,
				ChoiceField:   "barang",
			}
		}
		if !hasHarga || harga <= 0 {
			return WritePrepareResult{
				NeedsInput:    true,
				Message:       fmt.Sprintf("Harga satuan untuk barang '%s' belum disebut. Berapa harga per pcs-nya?", finalName),
				DraftParams:   normPOParams,
				MissingFields: []string{"harga_jual"},
			}
		}

		sub := float64(qty) * harga
		totalBayar += sub
		payloadDetails = append(payloadDetails, poDetailPayload{
			BarangID:        bID,
			NamaBarangBebas: finalName,
			Banyak:          qty,
			HargaJual:       harga,
			ResepID:         nil,
			Gramasi:         0,
			KemasanDetail:   []interface{}{},
			KompositDetail:  []interface{}{},
		})
		lines = append(lines, fmt.Sprintf("• %s: %d pcs × %s = %s", finalName, qty, FormatRupiah(harga), FormatRupiah(sub)))
	}
	if len(payloadDetails) == 0 {
		return WritePrepareResult{Rejected: true, Message: "Minimal harus ada 1 barang pesanan."}
	}

	if isLunas {
		// Route buat PO tidak menyimpan tanggal lunas, jadi PO baru tidak dibuat langsung lunas.
		return WritePrepareResult{
			NeedsInput: true,
			Message: fmt.Sprintf("PO baru untuk %s belum bisa langsung ditandai Lunas, karena tanggal lunasnya tidak akan tersimpan. Buat sebagai Belum Lunas dulu? Setelah tersimpan, tulis misalnya: 'pesanan %s lunas kemarin'.",
				namaPemesan, namaPemesan),
			Tombol:        []TombolPilihan{{Label: "Buat sebagai Belum Lunas", Nilai: "status belum lunas"}},
			DraftParams:   normPOParams,
			MissingFields: []string{"is_lunas"},
		}
	}

	sisa := totalBayar + ongkir - dp - voucher
	noNota := ""
	if rNext, err := CallInternalAPI(ctx, http.MethodGet, fmt.Sprintf("/api/pesanan/next-number?toko_id=%s&tanggal=%s", tokoIDQuery, tgl), uc.Token, nil); err == nil && rNext.StatusCode == 200 {
		var nxt map[string]string
		if json.Unmarshal(rNext.Body, &nxt) == nil {
			noNota = nxt["no_nota"]
		}
	}

	payload := map[string]interface{}{
		"no_nota":           noNota,
		"nama_pemesan":      namaPemesan,
		"tanggal_kirim":     tgl,
		"jenis_pengambilan": jenis,
		"toko_id":           tokoID,
		"assigned_to":       0,
		"status":            status,
		"is_lunas":          isLunas,
		"ongkir":            ongkir,
		"uang_muka":         dp,
		"total_voucher":     voucher,
		"details":           payloadDetails,
	}

	catatanDP := ""
	if dp > 0 && ReadKasSyncEnabled() {
		catatanDP = "\n" + catatanKasDPBaru
	}
	msg := fmt.Sprintf("Pratinjau Buat Nota Pesanan (PO):\n• No. PO: %s\n• Pemesan: %s\n• Pengambilan: %s (%s)\n• Tanggal Kirim: %s\n• Status Pengambilan: %s\n• Pembayaran: %s\n\nBarang:\n%s\n\n• Subtotal: %s | Ongkir: %s | DP: %s | Voucher: %s\n• Sisa Tagihan: %s%s\n\nSilakan klik Simpan atau Batal.",
		noNota, namaPemesan, jenis, tokoName, FormatTanggalIndo(tgl), status, labelLunas(isLunas), strings.Join(lines, "\n"),
		FormatRupiah(totalBayar), FormatRupiah(ongkir), FormatRupiah(dp), FormatRupiah(voucher), FormatRupiah(sisa), catatanDP)

	return WritePrepareResult{
		Ready:       true,
		DraftParams: normPOParams,
		Method:      http.MethodPost,
		Path:        "/api/pesanan",
		PayloadBody: payload,
		SidikData:   HashFingerprint(map[string]interface{}{"pemesan": namaPemesan, "tgl": tgl, "total": totalBayar}),
		PreviewText: msg,
		Meta:        map[string]interface{}{"pemesan": namaPemesan, "nama_toko": tokoName},
	}
}

func afterSaveBuatPesanan(ctx context.Context, uc UserContext, apiResp *InternalAPIResponse, _ map[string]interface{}) string {
	var created struct {
		ID uint `json:"id"`
	}
	_ = json.Unmarshal(apiResp.Body, &created)
	if created.ID > 0 {
		if po, err := fetchPesananByIDInternal(ctx, uc, created.ID); err == nil {
			return fmt.Sprintf("✅ Nota Pesanan %s (#%d) berhasil dibuat!\n• Pemesan: %s (%s)\n• Total: %s | Sisa Tagihan: %s",
				po.NoNota, po.ID, po.NamaPemesan, po.NamaTokoSnapshot, FormatRupiah(po.TotalBayar), FormatRupiah(po.SisaTagihan))
		}
	}
	return "✅ Nota Pesanan berhasil dibuat!"
}

func prepareUbahPesanan(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) WritePrepareResult {
	po, early := resolvePesananTarget(ctx, uc, params)
	if early != nil {
		return *early
	}

	newNama := getParamString(params, "nama_pemesan_baru")
	newStatus := strings.ToUpper(getParamString(params, "status"))
	newLunas, hasLunas := getParamBool(params, "is_lunas", "lunas")
	newDP, hasDP := getParamFloat(params, "uang_muka", "dp")
	newOngkir, hasOngkir := getParamFloat(params, "ongkir")
	newVoucher, hasVoucher := getParamFloat(params, "total_voucher", "voucher")
	newTgl := getParamString(params, "tanggal_kirim_baru")
	newTglLunas := getParamString(params, "tanggal_lunas")
	if !IsValidDateYYYYMMDD(newTglLunas) {
		newTglLunas = ""
	}

	poTgl := normalizeDateOnly(po.TanggalKirim)
	if newNama == "" && newStatus == "" && !hasLunas && !hasDP && !hasOngkir && !hasVoucher && newTgl == "" && (newTglLunas == "" || !po.IsLunas) {
		return WritePrepareResult{
			NeedsInput:    true,
			Message:       fmt.Sprintf("Bagian apa dari pesanan %s (%s) yang ingin diubah? (misal: status, lunas, DP, ongkir, voucher, atau nama pemesan).", po.NoNota, po.NamaPemesan),
			DraftParams:   MergeDraftParams(params, map[string]interface{}{"pesanan_id": po.ID, "no_nota": po.NoNota, "nama_pemesan": po.NamaPemesan, "tanggal": poTgl}),
			MissingFields: []string{"perubahan"},
		}
	}
	if (hasDP && newDP < 0) || (hasOngkir && newOngkir < 0) || (hasVoucher && newVoucher < 0) {
		return WritePrepareResult{Rejected: true, Message: "DP, ongkir, atau voucher tidak boleh negatif."}
	}

	nama := po.NamaPemesan
	status := po.Status
	isLunas := po.IsLunas
	dp := po.UangMuka
	ongkir := po.Ongkir
	voucher := po.TotalVoucher
	tgl := po.TanggalKirim
	if len(tgl) >= 10 {
		tgl = tgl[:10]
	}

	var changes []string
	if newNama != "" && newNama != nama {
		changes = append(changes, fmt.Sprintf("• Pemesan: %s → %s", nama, newNama))
		nama = newNama
	}
	if newStatus != "" && newStatus != status {
		changes = append(changes, fmt.Sprintf("• Status: %s → %s", status, newStatus))
		status = newStatus
	}
	if hasLunas && newLunas != isLunas {
		changes = append(changes, fmt.Sprintf("• Pembayaran: %s → %s", labelLunas(isLunas), labelLunas(newLunas)))
		isLunas = newLunas
	}
	if hasDP && newDP != dp {
		changes = append(changes, fmt.Sprintf("• DP: %s → %s", FormatRupiah(dp), FormatRupiah(newDP)))
		dp = newDP
	}
	if hasOngkir && newOngkir != ongkir {
		changes = append(changes, fmt.Sprintf("• Ongkir: %s → %s", FormatRupiah(ongkir), FormatRupiah(newOngkir)))
		ongkir = newOngkir
	}
	if hasVoucher && newVoucher != voucher {
		changes = append(changes, fmt.Sprintf("• Voucher: %s → %s", FormatRupiah(voucher), FormatRupiah(newVoucher)))
		voucher = newVoucher
	}
	if newTgl != "" && IsValidDateYYYYMMDD(newTgl) && newTgl != tgl {
		changes = append(changes, fmt.Sprintf("• Tanggal Kirim: %s → %s", FormatTanggalIndo(tgl), FormatTanggalIndo(newTgl)))
		tgl = newTgl
	}

	normPOEdit := MergeDraftParams(params, map[string]interface{}{
		"pesanan_id":   po.ID,
		"no_nota":      po.NoNota,
		"nama_pemesan": po.NamaPemesan,
		"tanggal":      poTgl,
	})

	// Urutan: disebut pengguna -> tanggal lunas lama -> tanggal sesi -> tanya. Tidak pernah diam-diam hari ini.
	tglLunas := ""
	if isLunas {
		tglLunasLama := ""
		if po.IsLunas {
			tglLunasLama = tanggalLunasWIB(po.TanggalLunas)
		}
		tglSesi := getParamString(params, kunciLunasSesi)
		switch {
		case newTglLunas != "":
			tglLunas = newTglLunas
		case tglLunasLama != "":
			tglLunas = tglLunasLama
		case IsValidDateYYYYMMDD(tglSesi):
			tglLunas = tglSesi
		default:
			tanya := fmt.Sprintf("Pesanan %s (%s) akan ditandai Lunas. Kapan tanggal pelunasannya?", po.NoNota, po.NamaPemesan)
			if po.IsLunas {
				tanya = fmt.Sprintf("Pesanan %s (%s) sudah lunas, tetapi tanggal lunasnya kosong. Kapan tanggal pelunasannya?", po.NoNota, po.NamaPemesan)
			}
			return WritePrepareResult{
				NeedsInput:    true,
				Message:       tanya,
				Tombol:        DateLunasQuickButtons(),
				DraftParams:   normPOEdit,
				MissingFields: []string{"tanggal_lunas"},
			}
		}
		if tglLunasLama != "" && tglLunasLama != tglLunas {
			changes = append(changes, fmt.Sprintf("• Tanggal Lunas: %s → %s", FormatTanggalIndo(tglLunasLama), FormatTanggalIndo(tglLunas)))
		} else {
			changes = append(changes, fmt.Sprintf("• Tanggal Lunas: %s", FormatTanggalIndo(tglLunas)))
		}
		if dp > 0 && tglLunas != tglLunasLama && tglLunas != TodayWIB() && ReadKasSyncEnabled() {
			changes = append(changes, fmt.Sprintf("ℹ️ Tanggal kas DP ikut menjadi %s.", FormatTanggalIndo(tglLunas)))
		}
	}
	if len(changes) == 0 {
		changes = append(changes, "• Tidak ada perubahan nilai dari data saat ini.")
	}
	lunasLama := 0.0
	if po.IsLunas && po.SisaTagihan > 0 {
		lunasLama = po.SisaTagihan
	}

	// Kirim ulang seluruh detail pesanan utuh (D3)
	detailsPayload := make([]map[string]interface{}, 0, len(po.Details))
	for _, d := range po.Details {
		kem := make([]map[string]interface{}, 0, len(d.KemasanDetail))
		for _, k := range d.KemasanDetail {
			kem = append(kem, map[string]interface{}{"bahan_id": k.BahanID, "kebutuhan": k.Kebutuhan})
		}
		komp := make([]map[string]interface{}, 0, len(d.KompositDetail))
		for _, k := range d.KompositDetail {
			komp = append(komp, map[string]interface{}{"resep_komposit_id": k.ResepKompositID, "kebutuhan": k.Kebutuhan})
		}
		detailsPayload = append(detailsPayload, map[string]interface{}{
			"barang_id":         d.BarangID,
			"nama_barang_bebas": d.NamaBarangBebas,
			"banyak":            d.Banyak,
			"harga_jual":        d.HargaJual,
			"resep_id":          d.ResepID,
			"gramasi":           d.Gramasi,
			"kemasan_detail":    kem,
			"komposit_detail":   komp,
		})
	}

	payload := map[string]interface{}{
		"no_nota":           po.NoNota,
		"nama_pemesan":      nama,
		"tanggal_kirim":     tgl,
		"jenis_pengambilan": po.JenisPengambilan,
		"toko_id":           po.TokoID,
		"assigned_to":       po.AssignedTo,
		"status":            status,
		"is_lunas":          isLunas,
		"tanggal_lunas":     tglLunas,
		"ongkir":            ongkir,
		"uang_muka":         dp,
		"total_voucher":     voucher,
		"details":           detailsPayload,
	}

	msg := fmt.Sprintf("Pratinjau Ubah Nota Pesanan %s:\n%s\n\nSilakan klik Simpan atau Batal.", po.NoNota, strings.Join(changes, "\n"))
	return WritePrepareResult{
		Ready:       true,
		DraftParams: normPOEdit,
		Method:      http.MethodPost,
		Path:        fmt.Sprintf("/api/pesanan/%d", po.ID),
		PayloadBody: payload,
		SidikData:   HashFingerprint(po),
		PreviewText: msg,
		Meta: map[string]interface{}{
			"pesanan_id":      po.ID,
			"original_params": normPOEdit,
			"dp_lama":         po.UangMuka,
			"lunas_lama":      lunasLama,
		},
	}
}

func prepareBatalPulihkanPesanan(ctx context.Context, uc UserContext, params map[string]interface{}, isBatal bool) WritePrepareResult {
	po, early := resolvePesananTarget(ctx, uc, params)
	if early != nil {
		return *early
	}
	verb, suffix, targetStatus := "Batalkan", "/batal", "DIBATALKAN"
	if !isBatal {
		verb, suffix, targetStatus = "Pulihkan", "/pulihkan", "BELUM DIAMBIL"
	}
	msg := fmt.Sprintf("Pratinjau %s Pesanan %s:\n• Pemesan: %s\n• Total: %s\n• Status: %s → %s\n\nSilakan klik Simpan atau Batal.",
		verb, po.NoNota, po.NamaPemesan, FormatRupiah(po.TotalBayar), po.Status, targetStatus)
	normPOAct := MergeDraftParams(params, map[string]interface{}{
		"pesanan_id":   po.ID,
		"no_nota":      po.NoNota,
		"nama_pemesan": po.NamaPemesan,
		"tanggal":      normalizeDateOnly(po.TanggalKirim),
	})
	return WritePrepareResult{
		Ready:       true,
		DraftParams: normPOAct,
		Method:      http.MethodPut,
		Path:        fmt.Sprintf("/api/pesanan/%d%s", po.ID, suffix),
		PayloadBody: nil,
		SidikData:   HashFingerprint(po),
		PreviewText: msg,
		Meta: map[string]interface{}{
			"pesanan_id":      po.ID,
			"original_params": normPOAct,
		},
	}
}

func recheckPesananByMeta(ctx context.Context, uc UserContext, meta map[string]interface{}) (string, *WritePrepareResult, error) {
	id, _ := getParamInt(meta, "pesanan_id")
	po, err := fetchPesananByIDInternal(ctx, uc, uint(id))
	if err != nil {
		return "", nil, err
	}
	return HashFingerprint(po), nil, nil
}

func afterSavePesananVerb(ctx context.Context, uc UserContext, meta map[string]interface{}, verb string) string {
	id, _ := getParamInt(meta, "pesanan_id")
	if po, err := fetchPesananByIDInternal(ctx, uc, uint(id)); err == nil {
		return fmt.Sprintf("✅ Pesanan %s (%s) berhasil %s! Status: %s | Lunas: %v | Sisa: %s",
			po.NoNota, po.NamaPemesan, verb, po.Status, po.IsLunas, FormatRupiah(po.SisaTagihan))
	}
	return "✅ Pesanan berhasil " + verb + "!"
}

// ============================================================================
// MASTER: TAMBAH/UBAH TOKO, BARANG, BAHAN; TAMBAH SATUAN; SAMPAH; SNAPSHOT ASET
// ============================================================================

func applySiklusToko(siklus string) (harian, dua, ks, js, sr bool, label string) {
	l := strings.ToLower(strings.TrimSpace(siklus))
	switch {
	case strings.Contains(l, "harian"):
		return true, false, false, false, false, "Harian"
	case strings.Contains(l, "dua") || l == "2":
		return false, true, false, false, false, "Siklus Dua"
	case strings.Contains(l, "kamis") || strings.Contains(l, "senin"):
		return false, false, true, false, false, "Kamis-Senin"
	case strings.Contains(l, "jumat") || strings.Contains(l, "selasa"):
		return false, false, false, true, false, "Jumat-Selasa"
	case strings.Contains(l, "sabtu") || strings.Contains(l, "rabu"):
		return false, false, false, false, true, "Sabtu-Rabu"
	}
	return false, false, false, false, false, ""
}

func prepareTambahToko(_ context.Context, _ UserContext, params map[string]interface{}, _ ReferenceData) WritePrepareResult {
	nama := getParamString(params, "nama_toko", "toko", "nama")
	alamat := getParamString(params, "alamat")
	telp := getParamString(params, "no_telp", "telp", "hp")
	siklus := getParamString(params, "siklus")

	var missing, labels []string
	if nama == "" {
		missing = append(missing, "nama_toko")
		labels = append(labels, "nama toko")
	}
	if alamat == "" {
		missing = append(missing, "alamat")
		labels = append(labels, "alamat")
	}
	if telp == "" {
		missing = append(missing, "no_telp")
		labels = append(labels, "nomor telepon")
	}
	if len(missing) > 0 {
		return WritePrepareResult{
			NeedsInput:    true,
			Message:       "Untuk menambah master toko baru, mohon lengkapi dulu: " + strings.Join(labels, ", ") + ".",
			DraftParams:   params,
			MissingFields: missing,
		}
	}

	harian, dua, ks, js, sr, siklusLabel := applySiklusToko(siklus)
	if siklusLabel == "" {
		siklusLabel = "Belum diatur"
	}
	payload := map[string]interface{}{
		"NamaToko":          nama,
		"Alamat":            alamat,
		"NoTelp":            telp,
		"IsHarian":          harian,
		"SiklusDua":         dua,
		"SiklusKamisSenin":  ks,
		"SiklusJumatSelasa": js,
		"SiklusSabtuRabu":   sr,
	}
	msg := fmt.Sprintf("Pratinjau Tambah Toko Baru:\n• Nama Toko: %s\n• Alamat: %s\n• No. Telp: %s\n• Siklus: %s\n\nSilakan klik Simpan atau Batal.",
		nama, alamat, telp, siklusLabel)
	return WritePrepareResult{
		Ready: true, Method: http.MethodPost, Path: "/api/tokos",
		PayloadBody: payload, SidikData: HashFingerprint(payload), PreviewText: msg,
		Meta: map[string]interface{}{"nama": nama},
	}
}

func prepareUbahToko(_ context.Context, _ UserContext, params map[string]interface{}, ref ReferenceData) WritePrepareResult {
	tokoQ := getParamString(params, "toko", "nama_toko")
	if tokoQ == "" {
		return WritePrepareResult{NeedsInput: true, Message: "Toko mana yang ingin diubah?", DraftParams: params, MissingFields: []string{"toko"}}
	}
	hit, amb := matchTokoFromRef(tokoQ, ref)
	if hit == nil {
		if len(amb) > 0 {
			btns := make([]TombolPilihan, 0, len(amb))
			for _, t := range amb {
				btns = append(btns, TombolPilihan{Label: t.NamaToko, Nilai: fmt.Sprintf("toko_id:%d", t.ID)})
			}
			return WritePrepareResult{NeedsInput: true, Message: "Pilih toko yang ingin diubah:", Tombol: btns, DraftParams: params, MissingFields: []string{"toko"}}
		}
		return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Toko '%s' tidak ditemukan.", tokoQ)}
	}

	namaBaru := getParamString(params, "nama_baru")
	alamatBaru := getParamString(params, "alamat")
	telpBaru := getParamString(params, "no_telp", "telp")
	siklusBaru := getParamString(params, "siklus")
	if namaBaru == "" && alamatBaru == "" && telpBaru == "" && siklusBaru == "" {
		return WritePrepareResult{NeedsInput: true, Message: fmt.Sprintf("Data apa dari toko %s yang ingin diubah (nama, alamat, telp, atau siklus)?", hit.NamaToko), DraftParams: params, MissingFields: []string{"perubahan"}}
	}

	nama, alamat, telp := hit.NamaToko, hit.Alamat, hit.NoTelp
	harian, dua, ks, js, sr := hit.IsHarian, hit.SiklusDua, hit.SiklusKamisSenin, hit.SiklusJumatSelasa, hit.SiklusSabtuRabu
	var changes []string
	if namaBaru != "" && namaBaru != nama {
		changes = append(changes, fmt.Sprintf("• Nama: %s → %s", nama, namaBaru))
		nama = namaBaru
	}
	if alamatBaru != "" && alamatBaru != alamat {
		changes = append(changes, fmt.Sprintf("• Alamat: %s → %s", alamat, alamatBaru))
		alamat = alamatBaru
	}
	if telpBaru != "" && telpBaru != telp {
		changes = append(changes, fmt.Sprintf("• No. Telp: %s → %s", telp, telpBaru))
		telp = telpBaru
	}
	if siklusBaru != "" {
		h, d, k, j, s, lbl := applySiklusToko(siklusBaru)
		if lbl != "" {
			harian, dua, ks, js, sr = h, d, k, j, s
			changes = append(changes, fmt.Sprintf("• Siklus → %s", lbl))
		}
	}

	payload := map[string]interface{}{
		"NamaToko": nama, "Alamat": alamat, "NoTelp": telp,
		"IsHarian": harian, "SiklusDua": dua, "SiklusKamisSenin": ks, "SiklusJumatSelasa": js, "SiklusSabtuRabu": sr,
	}
	msg := fmt.Sprintf("Pratinjau Ubah Toko %s:\n%s\n\nSilakan klik Simpan atau Batal.", hit.NamaToko, strings.Join(changes, "\n"))
	return WritePrepareResult{
		Ready: true, Method: http.MethodPut, Path: fmt.Sprintf("/api/tokos/%d", hit.ID),
		PayloadBody: payload, SidikData: HashFingerprint(hit), PreviewText: msg,
		Meta: map[string]interface{}{"nama": nama},
	}
}

func prepareTambahBarang(_ context.Context, _ UserContext, params map[string]interface{}, _ ReferenceData) WritePrepareResult {
	nama := getParamString(params, "nama_barang", "barang", "nama")
	harga, hasHarga := getParamFloat(params, "harga_default", "harga")
	if hasHarga && harga < 0 {
		return WritePrepareResult{Rejected: true, Message: "Harga barang tidak boleh negatif."}
	}
	var missing, labels []string
	if nama == "" {
		missing = append(missing, "nama_barang")
		labels = append(labels, "nama barang")
	}
	if !hasHarga || harga <= 0 {
		missing = append(missing, "harga_default")
		labels = append(labels, "harga default")
	}
	if len(missing) > 0 {
		return WritePrepareResult{NeedsInput: true, Message: "Untuk menambah barang baru, mohon lengkapi: " + strings.Join(labels, ", ") + ".", DraftParams: params, MissingFields: missing}
	}
	masaSimpan, hasMS := getParamInt(params, "masa_simpan")
	if !hasMS || masaSimpan <= 0 {
		masaSimpan = 2
	}
	payload := map[string]interface{}{
		"NamaBarang":      nama,
		"HargaDefault":    harga,
		"metode_konversi": "Gram",
		"kebutuhan_adonan": 0,
		"masa_simpan":     masaSimpan,
		"kemasan_detail":  []interface{}{},
		"komposit_detail": []interface{}{},
	}
	msg := fmt.Sprintf("Pratinjau Tambah Barang Baru:\n• Nama Barang: %s\n• Harga Default: %s\n• Masa Simpan: %d hari\n\nSilakan klik Simpan atau Batal.",
		nama, FormatRupiah(harga), masaSimpan)
	return WritePrepareResult{
		Ready: true, Method: http.MethodPost, Path: "/api/barangs",
		PayloadBody: payload, SidikData: HashFingerprint(payload), PreviewText: msg,
		Meta: map[string]interface{}{"nama": nama},
	}
}

func prepareUbahBarang(ctx context.Context, uc UserContext, params map[string]interface{}, ref ReferenceData) WritePrepareResult {
	brgQ := getParamString(params, "barang", "nama_barang")
	if brgQ == "" {
		return WritePrepareResult{NeedsInput: true, Message: "Barang mana yang ingin diubah?", DraftParams: params, MissingFields: []string{"barang"}}
	}
	hit, amb := matchBarangFromRef(brgQ, ref)
	if hit == nil {
		if len(amb) > 0 {
			btns := make([]TombolPilihan, 0, len(amb))
			for _, b := range amb {
				btns = append(btns, TombolPilihan{Label: b.NamaBarang, Nilai: fmt.Sprintf("barang_id:%d", b.ID)})
			}
			return WritePrepareResult{NeedsInput: true, Message: "Pilih barang yang ingin diubah:", Tombol: btns, DraftParams: params, MissingFields: []string{"barang"}}
		}
		return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Barang '%s' tidak ditemukan.", brgQ)}
	}
	namaBaru := getParamString(params, "nama_baru")
	hargaBaru, hasHarga := getParamFloat(params, "harga_default", "harga")
	masaBaru, hasMasa := getParamInt(params, "masa_simpan")
	if hasHarga && hargaBaru < 0 {
		return WritePrepareResult{Rejected: true, Message: "Harga barang tidak boleh negatif."}
	}
	if namaBaru == "" && !hasHarga && !hasMasa {
		return WritePrepareResult{NeedsInput: true, Message: fmt.Sprintf("Bagian apa dari %s yang ingin diubah (nama, harga, atau masa simpan)?", hit.NamaBarang), DraftParams: params, MissingFields: []string{"perubahan"}}
	}

	// Ambil data lengkap dari GET /api/barangs agar kemasan_detail & komposit_detail tetap utuh!
	var fullBarang map[string]interface{}
	if r, err := CallInternalAPI(ctx, http.MethodGet, "/api/barangs", uc.Token, nil); err == nil && r.StatusCode == 200 {
		var list []map[string]interface{}
		_ = json.Unmarshal(r.Body, &list)
		for _, item := range list {
			if id, ok := item["ID"].(float64); ok && uint(id) == hit.ID {
				fullBarang = item
				break
			}
		}
	}
	nama := hit.NamaBarang
	harga := hit.HargaDefault
	masa := hit.MasaSimpan
	var changes []string
	if namaBaru != "" && namaBaru != nama {
		changes = append(changes, fmt.Sprintf("• Nama: %s → %s", nama, namaBaru))
		nama = namaBaru
	}
	if hasHarga && hargaBaru != harga {
		changes = append(changes, fmt.Sprintf("• Harga Default: %s → %s", FormatRupiah(harga), FormatRupiah(hargaBaru)))
		harga = hargaBaru
	}
	if hasMasa && masaBaru > 0 && masaBaru != masa {
		changes = append(changes, fmt.Sprintf("• Masa Simpan: %d → %d hari", masa, masaBaru))
		masa = masaBaru
	}

	kemasan := []interface{}{}
	komposit := []interface{}{}
	if fullBarang != nil {
		if k, ok := fullBarang["kemasan_detail"].([]interface{}); ok {
			kemasan = k
		}
		if kp, ok := fullBarang["komposit_detail"].([]interface{}); ok {
			komposit = kp
		}
	}
	payload := map[string]interface{}{
		"NamaBarang":       nama,
		"HargaDefault":     harga,
		"resep_id":         hit.ResepID,
		"metode_konversi":  hit.MetodeKonversi,
		"kebutuhan_adonan": hit.KebutuhanAdonan,
		"masa_simpan":      masa,
		"kemasan_detail":   kemasan,
		"komposit_detail":  komposit,
	}
	msg := fmt.Sprintf("Pratinjau Ubah Barang %s:\n%s\n\nSilakan klik Simpan atau Batal.", hit.NamaBarang, strings.Join(changes, "\n"))
	return WritePrepareResult{
		Ready: true, Method: http.MethodPut, Path: fmt.Sprintf("/api/barangs/%d", hit.ID),
		PayloadBody: payload, SidikData: HashFingerprint(hit), PreviewText: msg,
		Meta: map[string]interface{}{"nama": nama},
	}
}

func prepareTambahBahan(_ context.Context, _ UserContext, params map[string]interface{}, _ ReferenceData) WritePrepareResult {
	nama := getParamString(params, "nama_bahan", "bahan", "nama")
	satuan := getParamString(params, "satuan")
	batas, hasBatas := getParamFloat(params, "batas_minimum")
	harga, hasHarga := getParamFloat(params, "harga_saat_ini", "harga")
	if (hasBatas && batas < 0) || (hasHarga && harga < 0) {
		return WritePrepareResult{Rejected: true, Message: "Batas minimum atau harga tidak boleh negatif."}
	}
	var missing, labels []string
	if nama == "" {
		missing = append(missing, "nama_bahan")
		labels = append(labels, "nama bahan")
	}
	if satuan == "" {
		missing = append(missing, "satuan")
		labels = append(labels, "satuan dasar (misal gr, pcs, ml)")
	}
	if !hasBatas {
		missing = append(missing, "batas_minimum")
		labels = append(labels, "batas minimum stok")
	}
	if !hasHarga {
		missing = append(missing, "harga_saat_ini")
		labels = append(labels, "harga satuan dasar")
	}
	if len(missing) > 0 {
		return WritePrepareResult{NeedsInput: true, Message: "Untuk menambah bahan baku baru, mohon lengkapi: " + strings.Join(labels, ", ") + ".", DraftParams: params, MissingFields: missing}
	}
	payload := map[string]interface{}{
		"nama_bahan":     nama,
		"satuan":         satuan,
		"stok":           0,
		"batas_minimum":  batas,
		"harga_saat_ini": harga,
	}
	msg := fmt.Sprintf("Pratinjau Tambah Bahan Baru:\n• Nama Bahan: %s\n• Satuan Dasar: %s\n• Batas Minimum: %s %s\n• Harga Satuan: %s/%s\n\nSilakan klik Simpan atau Batal.",
		nama, satuan, FormatAngka(batas), satuan, FormatRupiah(harga), satuan)
	return WritePrepareResult{
		Ready: true, Method: http.MethodPost, Path: "/api/bahan",
		PayloadBody: payload, SidikData: HashFingerprint(payload), PreviewText: msg,
		Meta: map[string]interface{}{"nama": nama},
	}
}

func prepareUbahBahan(_ context.Context, _ UserContext, params map[string]interface{}, ref ReferenceData) WritePrepareResult {
	bahanQ := getParamString(params, "bahan", "nama_bahan")
	if bahanQ == "" {
		return WritePrepareResult{NeedsInput: true, Message: "Bahan mana yang ingin diubah?", DraftParams: params, MissingFields: []string{"bahan"}}
	}
	hit, amb := matchBahanFromRef(bahanQ, ref)
	if hit == nil {
		if len(amb) > 0 {
			btns := make([]TombolPilihan, 0, len(amb))
			for _, b := range amb {
				btns = append(btns, TombolPilihan{Label: b.NamaBahan, Nilai: fmt.Sprintf("bahan_id:%d", b.ID)})
			}
			return WritePrepareResult{NeedsInput: true, Message: "Pilih bahan yang ingin diubah:", Tombol: btns, DraftParams: params, MissingFields: []string{"bahan"}}
		}
		return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Bahan '%s' tidak ditemukan.", bahanQ)}
	}

	namaBaru := getParamString(params, "nama_baru")
	satuanBaru := getParamString(params, "satuan")
	batasBaru, hasBatas := getParamFloat(params, "batas_minimum")
	hargaBaru, hasHarga := getParamFloat(params, "harga_saat_ini", "harga")
	if (hasBatas && batasBaru < 0) || (hasHarga && hargaBaru < 0) {
		return WritePrepareResult{Rejected: true, Message: "Batas minimum atau harga tidak boleh negatif."}
	}
	if namaBaru == "" && satuanBaru == "" && !hasBatas && !hasHarga {
		return WritePrepareResult{NeedsInput: true, Message: fmt.Sprintf("Bagian apa dari bahan %s yang ingin diubah (nama, satuan, batas minimum, atau harga)?", hit.NamaBahan), DraftParams: params, MissingFields: []string{"perubahan"}}
	}

	nama, satuan, batas, harga := hit.NamaBahan, hit.Satuan, hit.BatasMinimum, hit.HargaSaatIni
	var changes []string
	if namaBaru != "" && namaBaru != nama {
		changes = append(changes, fmt.Sprintf("• Nama: %s → %s", nama, namaBaru))
		nama = namaBaru
	}
	if satuanBaru != "" && satuanBaru != satuan {
		changes = append(changes, fmt.Sprintf("• Satuan: %s → %s", satuan, satuanBaru))
		satuan = satuanBaru
	}
	if hasBatas && batasBaru != batas {
		changes = append(changes, fmt.Sprintf("• Batas Minimum: %s → %s", FormatAngka(batas), FormatAngka(batasBaru)))
		batas = batasBaru
	}
	if hasHarga && hargaBaru != harga {
		changes = append(changes, fmt.Sprintf("• Harga: %s → %s", FormatRupiah(harga), FormatRupiah(hargaBaru)))
		harga = hargaBaru
	}
	payload := map[string]interface{}{
		"nama_bahan":      nama,
		"satuan":          satuan,
		"batas_minimum":   batas,
		"harga_saat_ini":  harga,
		"satuan_terpilih": hit.SatuanTerpilih,
	}
	msg := fmt.Sprintf("Pratinjau Ubah Bahan %s:\n%s\n\nSilakan klik Simpan atau Batal.", hit.NamaBahan, strings.Join(changes, "\n"))
	return WritePrepareResult{
		Ready: true, Method: http.MethodPut, Path: fmt.Sprintf("/api/bahan/%d", hit.ID),
		PayloadBody: payload, SidikData: HashFingerprint(hit), PreviewText: msg,
		Meta: map[string]interface{}{"nama": nama},
	}
}

func prepareTambahSatuan(_ context.Context, _ UserContext, params map[string]interface{}, ref ReferenceData) WritePrepareResult {
	bahanQ := getParamString(params, "bahan", "nama_bahan")
	namaSat := getParamString(params, "nama_satuan", "satuan")
	nilai, hasNilai := getParamFloat(params, "nilai_konversi", "nilai")
	if hasNilai && nilai <= 0 {
		return WritePrepareResult{Rejected: true, Message: "Nilai konversi harus lebih besar dari 0."}
	}
	var missing, labels []string
	if bahanQ == "" {
		missing = append(missing, "bahan")
		labels = append(labels, "nama bahan")
	}
	if namaSat == "" {
		missing = append(missing, "nama_satuan")
		labels = append(labels, "nama satuan baru (misal Kg, Sak, Dus)")
	}
	if !hasNilai || nilai <= 0 {
		missing = append(missing, "nilai_konversi")
		labels = append(labels, "nilai konversi ke satuan dasar")
	}
	if len(missing) > 0 {
		return WritePrepareResult{NeedsInput: true, Message: "Untuk menambah satuan konversi, mohon lengkapi: " + strings.Join(labels, ", ") + ".", DraftParams: params, MissingFields: missing}
	}
	hit, amb := matchBahanFromRef(bahanQ, ref)
	if hit == nil {
		if len(amb) > 0 {
			btns := make([]TombolPilihan, 0, len(amb))
			for _, b := range amb {
				btns = append(btns, TombolPilihan{Label: b.NamaBahan, Nilai: fmt.Sprintf("bahan_id:%d", b.ID)})
			}
			return WritePrepareResult{NeedsInput: true, Message: "Pilih bahan untuk satuan baru:", Tombol: btns, DraftParams: params, MissingFields: []string{"bahan"}}
		}
		return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Bahan '%s' tidak ditemukan.", bahanQ)}
	}
	payload := map[string]interface{}{
		"bahan_id":       hit.ID,
		"nama_satuan":    namaSat,
		"nilai_konversi": nilai,
	}
	msg := fmt.Sprintf("Pratinjau Tambah Satuan Konversi:\n• Bahan: %s\n• Satuan Baru: 1 %s = %s %s\n\nSilakan klik Simpan atau Batal.",
		hit.NamaBahan, namaSat, FormatAngka(nilai), hit.Satuan)
	return WritePrepareResult{
		Ready: true, Method: http.MethodPost, Path: "/api/satuan",
		PayloadBody: payload, SidikData: HashFingerprint(payload), PreviewText: msg,
		Meta: map[string]interface{}{"bahan": hit.NamaBahan, "satuan": namaSat},
	}
}

func preparePulihkanSampah(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) WritePrepareResult {
	jenis := strings.ToLower(strings.TrimSpace(getParamString(params, "type", "jenis")))
	idVal, hasID := getParamInt(params, "id")
	namaQ := strings.ToLower(strings.TrimSpace(getParamString(params, "nama")))

	r, err := CallInternalAPI(ctx, http.MethodGet, "/api/sampah", uc.Token, nil)
	if err != nil || r.StatusCode != 200 {
		return WritePrepareResult{Rejected: true, Message: "Gagal mengambil data tong sampah."}
	}
	var trash struct {
		Tokos     []struct{ ID uint; NamaToko string } `json:"tokos"`
		Barangs   []struct{ ID uint; NamaBarang string } `json:"barangs"`
		Bahans    []struct{ ID uint; NamaBahan string `json:"nama_bahan"` } `json:"bahans"`
		Reseps    []struct{ ID uint; NamaResep string `json:"nama_resep"` } `json:"reseps"`
		Komposits []struct{ ID uint; NamaKomposit string `json:"nama_komposit"` } `json:"komposits"`
	}
	_ = json.Unmarshal(r.Body, &trash)

	type trashItem struct {
		Type string
		ID   uint
		Name string
	}
	var all []trashItem
	for _, t := range trash.Tokos {
		all = append(all, trashItem{"toko", t.ID, t.NamaToko})
	}
	for _, b := range trash.Barangs {
		all = append(all, trashItem{"barang", b.ID, b.NamaBarang})
	}
	for _, b := range trash.Bahans {
		all = append(all, trashItem{"bahan", b.ID, b.NamaBahan})
	}
	for _, rs := range trash.Reseps {
		all = append(all, trashItem{"resep", rs.ID, rs.NamaResep})
	}
	for _, k := range trash.Komposits {
		all = append(all, trashItem{"komposit", k.ID, k.NamaKomposit})
	}

	if jenis == "" && !hasID && namaQ == "" {
		return WritePrepareResult{NeedsInput: true, Message: "Data sampah mana yang ingin dipulihkan? Sebutkan jenis (toko/barang/bahan/resep/komposit) dan nama atau ID-nya.", DraftParams: params, MissingFields: []string{"type", "id"}}
	}

	var found *trashItem
	for i := range all {
		it := all[i]
		if jenis != "" && it.Type != jenis {
			continue
		}
		if hasID && idVal > 0 && int(it.ID) == idVal {
			found = &it
			break
		}
		if namaQ != "" && strings.Contains(strings.ToLower(it.Name), namaQ) {
			found = &it
			break
		}
	}
	if found == nil {
		return WritePrepareResult{Rejected: true, Message: "Data tidak ditemukan di tong sampah."}
	}

	msg := fmt.Sprintf("Pratinjau Pulihkan dari Tong Sampah:\n• Jenis: %s\n• Nama: %s (#%d)\n\nSilakan klik Simpan untuk memulihkan atau Batal.",
		found.Type, found.Name, found.ID)
	return WritePrepareResult{
		Ready: true, Method: http.MethodPut, Path: fmt.Sprintf("/api/sampah/%s/%d", found.Type, found.ID),
		PayloadBody: nil, SidikData: HashFingerprint(found), PreviewText: msg,
		Meta: map[string]interface{}{"type": found.Type, "nama": found.Name},
	}
}

func prepareSnapshotAset(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) WritePrepareResult {
	bulan := getParamString(params, "bulan", "tanggal")
	if bulan == "" || !IsValidDateYYYYMMDD(bulan) {
		return WritePrepareResult{
			NeedsInput:    true,
			Message:       "Untuk tanggal berapa snapshot aset ingin dikunci?",
			Tombol:        DateQuickButtons(),
			DraftParams:   params,
			MissingFields: []string{"bulan"},
		}
	}
	// Ambil preview angka aset live untuk tanggal itu
	previewExtra := ""
	if r, err := CallInternalAPI(ctx, http.MethodGet, "/api/aset/live?date="+bulan, uc.Token, nil); err == nil && r.StatusCode == 200 {
		var live struct {
			Live struct {
				TotalKas        float64 `json:"total_kas"`
				TotalPiutang    float64 `json:"total_piutang"`
				TotalPersediaan float64 `json:"total_persediaan"`
				TotalHutang     float64 `json:"total_hutang"`
				AsetBersih      float64 `json:"aset_bersih"`
			} `json:"live"`
		}
		if json.Unmarshal(r.Body, &live) == nil {
			previewExtra = fmt.Sprintf("\n• Kas: %s | Piutang: %s | Persediaan: %s | Hutang: %s\n• Perkiraan Aset Bersih: %s",
				FormatRupiah(live.Live.TotalKas), FormatRupiah(live.Live.TotalPiutang), FormatRupiah(live.Live.TotalPersediaan), FormatRupiah(live.Live.TotalHutang), FormatRupiah(live.Live.AsetBersih))
		}
	}
	payload := map[string]interface{}{"bulan": bulan}
	msg := fmt.Sprintf("Pratinjau Simpan Snapshot Aset:\n• Tanggal Kunci: %s%s\n\nSilakan klik Simpan untuk mengunci snapshot atau Batal.", FormatTanggalIndo(bulan), previewExtra)
	return WritePrepareResult{
		Ready: true, Method: http.MethodPost, Path: "/api/aset/snapshot",
		PayloadBody: payload, SidikData: HashFingerprint(payload), PreviewText: msg,
		Meta: map[string]interface{}{"bulan": bulan},
	}
}
