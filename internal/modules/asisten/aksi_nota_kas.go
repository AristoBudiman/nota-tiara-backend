package asisten

import (
	"backend/internal/shared"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

type notaFullAPI struct {
	ID               uint    `json:"ID"`
	NoNota           string  `json:"NoNota"`
	TokoID           uint    `json:"TokoID"`
	NamaTokoSnapshot string  `json:"NamaTokoSnapshot"`
	TanggalKirim     string  `json:"TanggalKirim"`
	JumlahKirim      float64 `json:"JumlahKirim"`
	JumlahRetur      float64 `json:"JumlahRetur"`
	TotalDiskon      float64 `json:"total_diskon"`
	TotalVoucher     float64 `json:"total_voucher"`
	TotalBayar       float64 `json:"TotalBayar"`
	AssignedTo       uint    `json:"assigned_to"`
	Status           string  `json:"Status"`
	IsLunas          bool    `json:"is_lunas"`
	TanggalLunas     *string `json:"tanggal_lunas"`
	Details          []struct {
		ID                 uint    `json:"ID"`
		NotaID             uint    `json:"NotaID"`
		BarangID           uint    `json:"BarangID"`
		NamaBarangSnapshot string  `json:"NamaBarangSnapshot"`
		BanyakKirim        int     `json:"BanyakKirim"`
		HargaJual          float64 `json:"HargaJual"`
		HargaKirim         float64 `json:"HargaKirim"`
		BanyakRetur        int     `json:"BanyakRetur"`
		HargaRetur         float64 `json:"HargaRetur"`
	} `json:"Details"`
}

func fetchNotaByIDInternal(ctx context.Context, uc UserContext, id uint) (*notaFullAPI, error) {
	r, err := CallInternalAPI(ctx, http.MethodGet, fmt.Sprintf("/api/notas/%d", id), uc.Token, nil)
	if err != nil {
		return nil, err
	}
	if r.StatusCode != 200 {
		return nil, fmt.Errorf("%s", extractAPIError(r))
	}
	var n notaFullAPI
	if err := json.Unmarshal(r.Body, &n); err != nil {
		return nil, err
	}
	return &n, nil
}

func resolveNotaTarget(ctx context.Context, uc UserContext, params map[string]interface{}, ref ReferenceData) (*notaFullAPI, *WritePrepareResult) {
	noNota := getParamString(params, "no_nota")
	tokoQ := getParamString(params, "toko", "nama_toko")
	tglQ := getParamString(params, "tanggal", "tanggal_kirim")

	searchParams := cloneParams(params)

	if id, ok := getParamInt(params, "nota_id", "id"); ok && id > 0 {
		n, err := fetchNotaByIDInternal(ctx, uc, uint(id))
		if err == nil {
			// Aturan B4: nota_id tidak boleh mengalahkan toko/nomor nota/tanggal yang baru disebut. Kalau bertentangan, cari ulang!
			conflict := false
			if noNota != "" && !strings.EqualFold(strings.TrimSpace(n.NoNota), strings.TrimSpace(noNota)) {
				conflict = true
			}
			if !conflict && tokoQ != "" {
				hitToko, _ := matchTokoFromRef(tokoQ, ref)
				if hitToko != nil {
					if hitToko.ID != n.TokoID {
						conflict = true
					}
				} else if NormalizeText(tokoQ) != NormalizeText(n.NamaTokoSnapshot) &&
					!strings.Contains(NormalizeText(n.NamaTokoSnapshot), NormalizeText(tokoQ)) {
					conflict = true
				}
			}
			if !conflict && tglQ != "" && IsValidDateYYYYMMDD(tglQ) && !strings.HasPrefix(n.TanggalKirim, tglQ) {
				conflict = true
			}
			if !conflict {
				return n, nil
			}
			delete(searchParams, "nota_id")
			delete(searchParams, "id")
		} else if noNota == "" && tokoQ == "" {
			return nil, &WritePrepareResult{Rejected: true, Message: "Nota tidak ditemukan: " + err.Error()}
		} else {
			delete(searchParams, "nota_id")
			delete(searchParams, "id")
		}
	}

	if noNota == "" && tokoQ == "" {
		return nil, &WritePrepareResult{
			NeedsInput:    true,
			Message:       "Nota mana yang dimaksud? Sebutkan nomor nota atau nama toko beserta tanggalnya.",
			DraftParams:   searchParams,
			MissingFields: []string{"nota"},
		}
	}

	var matchedToko *RefToko
	if tokoQ != "" {
		hit, amb := matchTokoFromRef(tokoQ, ref)
		if hit == nil {
			if len(amb) > 0 {
				btns := make([]TombolPilihan, 0, len(amb))
				for _, t := range amb {
					btns = append(btns, TombolPilihan{Label: t.NamaToko, Nilai: fmt.Sprintf("toko_id:%d", t.ID)})
				}
				return nil, &WritePrepareResult{
					NeedsInput:    true,
					Message:       fmt.Sprintf("Ada beberapa toko mirip '%s'. Pilih toko yang dimaksud:", tokoQ),
					Tombol:        btns,
					DraftParams:   searchParams,
					MissingFields: []string{"toko"},
				}
			}
			return nil, &WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Toko '%s' tidak ditemukan di master toko.", tokoQ)}
		}
		matchedToko = hit
	}

	rList, err := CallInternalAPI(ctx, http.MethodGet, "/api/notas", uc.Token, nil)
	if err != nil || rList.StatusCode != 200 {
		return nil, &WritePrepareResult{Rejected: true, Message: "Gagal mengambil daftar nota untuk mencari nota tersebut."}
	}
	var list []notaFullAPI
	_ = json.Unmarshal(rList.Body, &list)

	var candidates []notaFullAPI
	for _, n := range list {
		if noNota != "" {
			if strings.EqualFold(strings.TrimSpace(n.NoNota), noNota) {
				candidates = append(candidates, n)
			}
			continue
		}
		if matchedToko != nil && n.TokoID == matchedToko.ID {
			if tglQ == "" || strings.HasPrefix(n.TanggalKirim, tglQ) {
				candidates = append(candidates, n)
			}
		}
	}

	if len(candidates) == 0 {
		return nil, &WritePrepareResult{Rejected: true, Message: "Nota yang dimaksud tidak ditemukan."}
	}
	if len(candidates) > 1 {
		// Khusus retur tanpa nota_id/no_nota: prioritaskan nota KIRIM yang belum diretur (Req 6)
		if isReturRequest(params) {
			var kirimUnreturned []notaFullAPI
			for _, c := range candidates {
				if c.Status == "KIRIM" && c.JumlahRetur == 0 {
					kirimUnreturned = append(kirimUnreturned, c)
				}
			}
			if len(kirimUnreturned) == 1 {
				full, err := fetchNotaByIDInternal(ctx, uc, kirimUnreturned[0].ID)
				if err != nil {
					return nil, &WritePrepareResult{Rejected: true, Message: "Gagal mengambil detail nota: " + err.Error()}
				}
				return full, nil
			}
			if len(kirimUnreturned) > 1 {
				candidates = kirimUnreturned
			}
		} else if isPelunasanRequest(params) {
			// Khusus pelunasan tanpa nota_id/no_nota: prioritaskan nota aktif belum lunas (Req 5)
			var unpaid []notaFullAPI
			for _, c := range candidates {
				if !c.IsLunas && c.Status != "DIBATALKAN" {
					unpaid = append(unpaid, c)
				}
			}
			if len(unpaid) == 1 {
				full, err := fetchNotaByIDInternal(ctx, uc, unpaid[0].ID)
				if err != nil {
					return nil, &WritePrepareResult{Rejected: true, Message: "Gagal mengambil detail nota: " + err.Error()}
				}
				return full, nil
			}
			if len(unpaid) > 1 {
				candidates = unpaid
			}
		}
		limit := 5
		if len(candidates) < limit {
			limit = len(candidates)
		}
		btns := make([]TombolPilihan, 0, limit+1)
		for i := 0; i < limit; i++ {
			c := candidates[i]
			btns = append(btns, TombolPilihan{
				Label: fmt.Sprintf("%s (%s - %s)", c.NoNota, FormatTanggalIndo(c.TanggalKirim), FormatRupiah(c.TotalBayar)),
				Nilai: fmt.Sprintf("nota_id:%d", c.ID),
			})
		}
		if isPelunasanRequest(params) && !isReturRequest(params) {
			btns = append(btns, TombolPilihan{
				Label: fmt.Sprintf("Semua (%d nota)", len(candidates)),
				Nilai: "semua_nota:true",
			})
		}
		return nil, &WritePrepareResult{
			NeedsInput:    true,
			Message:       fmt.Sprintf("Ditemukan %d nota untuk %s. Pilih nota yang dimaksud:", len(candidates), matchedToko.NamaToko),
			Tombol:        btns,
			DraftParams:   searchParams,
			MissingFields: []string{"nota_id"},
		}
	}

	full, err := fetchNotaByIDInternal(ctx, uc, candidates[0].ID)
	if err != nil {
		return nil, &WritePrepareResult{Rejected: true, Message: "Gagal mengambil detail nota: " + err.Error()}
	}
	return full, nil
}

// ============================================================================
// 1. BUAT NOTA REGULER (POST /api/notas)
// ============================================================================

type parsedNotaItem struct {
	BarangName  string
	BanyakKirim int
	BanyakRetur int
	HasKirim    bool
	HasRetur    bool
}

func parseItemsParam(params map[string]interface{}) []parsedNotaItem {
	raw, ok := params["items"]
	if !ok || raw == nil {
		raw, ok = params["details"]
	}
	if !ok || raw == nil {
		// Cek single-item shorthand (barang + qty_kirim/qty_retur)
		brg := getParamString(params, "barang", "nama_barang")
		if brg != "" {
			k, hk := getParamInt(params, "banyak_kirim", "qty_kirim", "qty")
			r, hr := getParamInt(params, "banyak_retur", "qty_retur", "retur")
			if hk || hr {
				return []parsedNotaItem{{BarangName: brg, BanyakKirim: k, BanyakRetur: r, HasKirim: hk, HasRetur: hr}}
			}
		}
		return nil
	}
	arr, ok := raw.([]interface{})
	if !ok {
		return nil
	}
	var out []parsedNotaItem
	for _, el := range arr {
		m, ok := el.(map[string]interface{})
		if !ok {
			continue
		}
		name := getParamString(m, "barang", "nama_barang", "nama")
		k, hk := getParamInt(m, "banyak_kirim", "qty_kirim", "qty", "jumlah")
		r, hr := getParamInt(m, "banyak_retur", "qty_retur", "retur")
		if name != "" {
			out = append(out, parsedNotaItem{
				BarangName:  name,
				BanyakKirim: k,
				BanyakRetur: r,
				HasKirim:    hk,
				HasRetur:    hr,
			})
		}
	}
	return out
}

func prepareBuatNota(ctx context.Context, uc UserContext, params map[string]interface{}, ref ReferenceData) WritePrepareResult {
	tokoQ := getParamString(params, "toko", "nama_toko")
	tgl := getParamString(params, "tanggal_kirim", "tanggal")
	items := parseItemsParam(params)

	// D4a: Cek isian wajib — DILARANG mengisi tanggal atau barang sendiri!
	var missing []string
	var missingLabels []string
	var buttons []TombolPilihan

	if tokoQ == "" {
		missing = append(missing, "toko")
		missingLabels = append(missingLabels, "nama toko mitra")
	}
	if tgl == "" || !IsValidDateYYYYMMDD(tgl) {
		missing = append(missing, "tanggal_kirim")
		missingLabels = append(missingLabels, "tanggal kirim")
		buttons = append(buttons, DateQuickButtons()...)
	}
	if len(items) == 0 {
		missing = append(missing, "items")
		missingLabels = append(missingLabels, "daftar barang dan jumlah kirimnya")
	}

	if len(missing) > 0 {
		msg := "Sebelum membuat nota, mohon lengkapi dulu: " + strings.Join(missingLabels, ", ") + "."
		if tokoQ != "" {
			msg = fmt.Sprintf("Baik, untuk nota %s — mohon lengkapi dulu: %s.", tokoQ, strings.Join(missingLabels, ", "))
		}
		return WritePrepareResult{
			NeedsInput:    true,
			Message:       msg,
			Tombol:        buttons,
			DraftParams:   params,
			MissingFields: missing,
		}
	}

	// Cocokkan toko (D4.3)
	toko, ambToko := matchTokoFromRef(tokoQ, ref)
	if toko == nil {
		if len(ambToko) > 0 {
			btns := make([]TombolPilihan, 0, len(ambToko))
			for _, t := range ambToko {
				btns = append(btns, TombolPilihan{Label: t.NamaToko, Nilai: fmt.Sprintf("toko_id:%d", t.ID)})
			}
			return WritePrepareResult{
				NeedsInput:    true,
				Message:       fmt.Sprintf("Ada beberapa toko yang mirip dengan '%s'. Maksudnya toko yang mana?", tokoQ),
				Tombol:        btns,
				DraftParams:   params,
				MissingFields: []string{"toko"},
			}
		}
		return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Toko '%s' tidak ditemukan di master toko.", tokoQ)}
	}

	diskon, _ := getParamFloat(params, "total_diskon", "diskon")
	voucher, _ := getParamFloat(params, "total_voucher", "voucher")
	if diskon < 0 || voucher < 0 {
		return WritePrepareResult{Rejected: true, Message: "Diskon atau voucher tidak boleh bernilai negatif."}
	}

	isLunas, _ := getParamBool(params, "is_lunas", "lunas")
	status := strings.ToUpper(getParamString(params, "status"))
	if status == "" {
		status = "KIRIM"
	}

	type detailPayload struct {
		BarangID    uint `json:"barang_id"`
		BanyakKirim int  `json:"banyak_kirim"`
		BanyakRetur int  `json:"banyak_retur"`
	}
	var payloadDetails []detailPayload
	var previewItems []string
	var warnings []string
	var totalKirim, totalRetur float64

	// Normalisasi items ke dalam DraftParams["items"] agar pilihan item ambigu & koreksi selalu menarget index yang tepat
	normItems := make([]interface{}, 0, len(items))
	for _, it := range items {
		m := map[string]interface{}{"barang": it.BarangName}
		if it.HasKirim {
			m["banyak_kirim"] = it.BanyakKirim
		}
		if it.HasRetur {
			m["banyak_retur"] = it.BanyakRetur
		}
		normItems = append(normItems, m)
	}
	normParams := cloneParams(params)
	normParams["toko"] = toko.NamaToko
	normParams["tanggal_kirim"] = tgl
	normParams["items"] = normItems

	for idx, it := range items {
		if it.BanyakKirim < 0 || it.BanyakRetur < 0 {
			return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Jumlah kirim/retur untuk '%s' tidak boleh negatif.", it.BarangName)}
		}
		if it.BanyakKirim == 0 && it.BanyakRetur == 0 {
			return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Jumlah kirim untuk '%s' harus lebih dari 0.", it.BarangName)}
		}
		brg, ambBrg := matchBarangFromRef(it.BarangName, ref)
		if brg == nil {
			if len(ambBrg) > 0 {
				btns := make([]TombolPilihan, 0, len(ambBrg))
				for _, x := range ambBrg {
					btns = append(btns, TombolPilihan{Label: x.NamaBarang, Nilai: fmt.Sprintf("pilih_item:%d:%d", idx, x.ID)})
				}
				return WritePrepareResult{
					NeedsInput:    true,
					Message:       fmt.Sprintf("Barang '%s' (item #%d) mirip dengan beberapa produk. Pilih barang yang tepat:", it.BarangName, idx+1),
					Tombol:        btns,
					DraftParams:   normParams,
					MissingFields: []string{"items"},
					ChoiceKey:     "items",
					ChoiceIndex:   idx,
					ChoiceField:   "barang",
				}
			}
			return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Barang '%s' tidak ditemukan di master barang.", it.BarangName)}
		}
		normItems[idx].(map[string]interface{})["barang"] = brg.NamaBarang

		subK := float64(it.BanyakKirim) * brg.HargaDefault
		subR := float64(it.BanyakRetur) * brg.HargaDefault
		totalKirim += subK
		totalRetur += subR

		if it.BanyakKirim > 500 {
			warnings = append(warnings, fmt.Sprintf("⚠️ Jumlah kirim %s (%d pcs) jauh di atas kebiasaan.", brg.NamaBarang, it.BanyakKirim))
		}
		payloadDetails = append(payloadDetails, detailPayload{
			BarangID:    brg.ID,
			BanyakKirim: it.BanyakKirim,
			BanyakRetur: it.BanyakRetur,
		})
		line := fmt.Sprintf("• %s: %d pcs × %s = %s", brg.NamaBarang, it.BanyakKirim, FormatRupiah(brg.HargaDefault), FormatRupiah(subK))
		if it.BanyakRetur > 0 {
			line += fmt.Sprintf(" (retur %d pcs)", it.BanyakRetur)
		}
		previewItems = append(previewItems, line)
	}

	totalBayar := totalKirim - totalRetur - diskon - voucher
	if IsFutureDateWIB(tgl) {
		warnings = append(warnings, fmt.Sprintf("⚠️ Tanggal kirim %s berada di masa depan.", FormatTanggalIndo(tgl)))
	}
	if totalBayar > 20000000 {
		warnings = append(warnings, fmt.Sprintf("⚠️ Total nota (%s) jauh di atas kebiasaan.", FormatRupiah(totalBayar)))
	}
	if isLunas && ReadKasSyncEnabled() {
		warnings = append(warnings, fmt.Sprintf("ℹ️ Sinkronisasi kas aktif: kas akan bertambah %s saat nota lunas disimpan.", FormatRupiah(totalBayar)))
	}

	// Ambil preview nomor nota dari GET /api/notas/next-number
	noNota := ""
	if rNext, err := CallInternalAPI(ctx, http.MethodGet, fmt.Sprintf("/api/notas/next-number?toko_id=%d&tanggal=%s", toko.ID, tgl), uc.Token, nil); err == nil && rNext.StatusCode == 200 {
		var nxt map[string]string
		if json.Unmarshal(rNext.Body, &nxt) == nil {
			noNota = nxt["no_nota"]
		}
	}

	assignedTo := uint(0)
	if strings.EqualFold(uc.Role, "sales") {
		assignedTo = uc.AdminID
	}

	payload := map[string]interface{}{
		"no_nota":       noNota,
		"toko_id":       toko.ID,
		"tanggal_kirim": tgl,
		"assigned_to":   assignedTo,
		"status":        status,
		"is_lunas":      isLunas,
		"total_diskon":  diskon,
		"total_voucher": voucher,
		"details":       payloadDetails,
	}

	stLunas := "Belum Lunas"
	if isLunas {
		stLunas = "Lunas"
	}
	var pb strings.Builder
	pb.WriteString("Pratinjau Buat Nota Reguler:\n")
	if noNota != "" {
		pb.WriteString(fmt.Sprintf("• No. Nota: %s\n", noNota))
	}
	pb.WriteString(fmt.Sprintf("• Toko: %s\n• Tanggal Kirim: %s\n• Status: %s | Pembayaran: %s\n\nRincian Barang:\n%s\n",
		toko.NamaToko, FormatTanggalIndo(tgl), status, stLunas, strings.Join(previewItems, "\n")))
	pb.WriteString(fmt.Sprintf("\n• Total Kirim: %s", FormatRupiah(totalKirim)))
	if totalRetur > 0 {
		pb.WriteString(fmt.Sprintf(" | Retur: %s", FormatRupiah(totalRetur)))
	}
	if diskon > 0 {
		pb.WriteString(fmt.Sprintf(" | Diskon: %s", FormatRupiah(diskon)))
	}
	if voucher > 0 {
		pb.WriteString(fmt.Sprintf(" | Voucher: %s", FormatRupiah(voucher)))
	}
	pb.WriteString(fmt.Sprintf("\n• Total Bayar: %s", FormatRupiah(totalBayar)))
	if len(warnings) > 0 {
		pb.WriteString("\n\n" + strings.Join(warnings, "\n"))
	}
	pb.WriteString("\n\nSilakan klik Simpan untuk menyimpan atau Batal.")

	return WritePrepareResult{
		Ready:       true,
		DraftParams: normParams,
		Method:      http.MethodPost,
		Path:        "/api/notas",
		PayloadBody: payload,
		SidikData:   HashFingerprint(map[string]interface{}{"toko_id": toko.ID, "toko": toko.NamaToko, "total": totalBayar}),
		PreviewText: pb.String(),
		Meta: map[string]interface{}{
			"toko_id": toko.ID,
		},
	}
}

func afterSaveBuatNota(ctx context.Context, uc UserContext, apiResp *InternalAPIResponse, _ map[string]interface{}) string {
	var created struct {
		ID uint `json:"id"`
	}
	_ = json.Unmarshal(apiResp.Body, &created)
	if created.ID > 0 {
		if n, err := fetchNotaByIDInternal(ctx, uc, created.ID); err == nil {
			stLunas := "Belum Lunas"
			if n.IsLunas {
				stLunas = "Lunas"
			}
			return fmt.Sprintf("✅ Nota berhasil disimpan!\n• No. Nota: %s (#%d)\n• Toko: %s\n• Tanggal: %s\n• Total Bayar: %s (%s, %s)",
				n.NoNota, n.ID, n.NamaTokoSnapshot, FormatTanggalIndo(n.TanggalKirim), FormatRupiah(n.TotalBayar), n.Status, stLunas)
		}
	}
	return "✅ Nota berhasil disimpan!"
}

// ============================================================================
// 2. UBAH NOTA REGULER (PUT /api/notas/:id — wajib kirim seluruh payload utuh!)
// ============================================================================

func prepareUbahNota(ctx context.Context, uc UserContext, params map[string]interface{}, ref ReferenceData) WritePrepareResult {
	nota, early := resolveNotaTarget(ctx, uc, params, ref)
	if early != nil {
		return *early
	}

	itemsReq := parseItemsParam(params)
	newLunas, hasLunas := getParamBool(params, "is_lunas", "lunas")
	newStatus := strings.ToUpper(getParamString(params, "status"))
	newDiskon, hasDiskon := getParamFloat(params, "total_diskon", "diskon")
	newVoucher, hasVoucher := getParamFloat(params, "total_voucher", "voucher")
	newTgl := getParamString(params, "tanggal_kirim_baru")
	newTglLunas := getParamString(params, "tanggal_lunas")

	notaTgl := normalizeDateOnly(nota.TanggalKirim)
	if len(itemsReq) == 0 && !hasLunas && newStatus == "" && !hasDiskon && !hasVoucher && newTgl == "" {
		return WritePrepareResult{
			NeedsInput:    true,
			Message:       fmt.Sprintf("Perubahan apa yang ingin dilakukan pada nota %s (%s)? (misal: ubah retur/qty barang, tandai lunas, ubah diskon/voucher, atau ubah status).", nota.NoNota, nota.NamaTokoSnapshot),
			DraftParams:   MergeDraftParams(params, map[string]interface{}{"nota_id": nota.ID, "no_nota": nota.NoNota, "toko": nota.NamaTokoSnapshot, "tanggal": notaTgl}),
			MissingFields: []string{"perubahan"},
		}
	}

	if (hasDiskon && newDiskon < 0) || (hasVoucher && newVoucher < 0) {
		return WritePrepareResult{Rejected: true, Message: "Diskon atau voucher tidak boleh negatif."}
	}

	// Salin seluruh detail lama (D3: jangan sampai detail lain hilang!)
	type editDetail struct {
		ID          uint    `json:"id"`
		BarangID    uint    `json:"barang_id"`
		NamaBarang  string  `json:"-"`
		BanyakKirim int     `json:"banyak_kirim"`
		BanyakRetur int     `json:"banyak_retur"`
		HargaJual   float64 `json:"harga_jual"`
	}
	details := make([]editDetail, 0, len(nota.Details))
	for _, d := range nota.Details {
		details = append(details, editDetail{
			ID:          d.ID,
			BarangID:    d.BarangID,
			NamaBarang:  d.NamaBarangSnapshot,
			BanyakKirim: d.BanyakKirim,
			BanyakRetur: d.BanyakRetur,
			HargaJual:   d.HargaJual,
		})
	}

	var changes []string
	var warnings []string

	if nota.Status == "DIBATALKAN" {
		warnings = append(warnings, "⚠️ PERINGATAN: Nota ini berstatus DIBATALKAN.")
	}

	normEditItems := make([]interface{}, 0, len(itemsReq))
	for _, rq := range itemsReq {
		m := map[string]interface{}{"barang": rq.BarangName}
		if rq.HasKirim {
			m["banyak_kirim"] = rq.BanyakKirim
		}
		if rq.HasRetur {
			m["banyak_retur"] = rq.BanyakRetur
		}
		normEditItems = append(normEditItems, m)
	}
	normEditParams := MergeDraftParams(params, map[string]interface{}{
		"nota_id": nota.ID,
		"no_nota": nota.NoNota,
		"toko":    nota.NamaTokoSnapshot,
		"tanggal": notaTgl,
	})
	if len(normEditItems) > 0 {
		normEditParams["items"] = normEditItems
	}

	for idx, req := range itemsReq {
		if (req.HasKirim && req.BanyakKirim < 0) || (req.HasRetur && req.BanyakRetur < 0) {
			return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Jumlah kirim/retur '%s' tidak boleh negatif.", req.BarangName)}
		}
		brg, ambBrg := matchBarangFromRef(req.BarangName, ref)
		if brg == nil {
			if len(ambBrg) > 0 {
				btns := make([]TombolPilihan, 0, len(ambBrg))
				for _, x := range ambBrg {
					btns = append(btns, TombolPilihan{Label: x.NamaBarang, Nilai: fmt.Sprintf("pilih_item:%d:%d", idx, x.ID)})
				}
				return WritePrepareResult{
					NeedsInput:    true,
					Message:       fmt.Sprintf("Barang '%s' (item #%d) mirip dengan beberapa produk. Pilih barang yang tepat:", req.BarangName, idx+1),
					Tombol:        btns,
					DraftParams:   normEditParams,
					MissingFields: []string{"items"},
					ChoiceKey:     "items",
					ChoiceIndex:   idx,
					ChoiceField:   "barang",
				}
			}
			return WritePrepareResult{Rejected: true, Message: fmt.Sprintf("Barang '%s' tidak ditemukan di master barang.", req.BarangName)}
		}
		normEditItems[idx].(map[string]interface{})["barang"] = brg.NamaBarang

		foundIdx := -1
		for i := range details {
			if details[i].BarangID == brg.ID {
				foundIdx = i
				break
			}
		}
		if foundIdx >= 0 {
			oldK, oldR := details[foundIdx].BanyakKirim, details[foundIdx].BanyakRetur
			if req.HasKirim {
				details[foundIdx].BanyakKirim = req.BanyakKirim
			}
			if req.HasRetur {
				details[foundIdx].BanyakRetur = req.BanyakRetur
			}
			if details[foundIdx].BanyakRetur > details[foundIdx].BanyakKirim {
				return WritePrepareResult{
					Rejected: true,
					Message:  fmt.Sprintf("Retur %s (%d pcs) tidak boleh melebihi jumlah kirim (%d pcs) pada nota %s.", brg.NamaBarang, details[foundIdx].BanyakRetur, details[foundIdx].BanyakKirim, nota.NoNota),
				}
			}
			if details[foundIdx].BanyakKirim != oldK {
				changes = append(changes, fmt.Sprintf("• %s kirim: %d → %d pcs", brg.NamaBarang, oldK, details[foundIdx].BanyakKirim))
			}
			if details[foundIdx].BanyakRetur != oldR {
				changes = append(changes, fmt.Sprintf("• %s retur: %d → %d pcs", brg.NamaBarang, oldR, details[foundIdx].BanyakRetur))
			}
		} else {
			if req.BanyakKirim > 0 && req.BanyakRetur > req.BanyakKirim {
				return WritePrepareResult{
					Rejected: true,
					Message:  fmt.Sprintf("Retur %s (%d pcs) tidak boleh melebihi jumlah kirim (%d pcs) pada nota %s.", brg.NamaBarang, req.BanyakRetur, req.BanyakKirim, nota.NoNota),
				}
			}
			details = append(details, editDetail{
				ID:          0,
				BarangID:    brg.ID,
				NamaBarang:  brg.NamaBarang,
				BanyakKirim: req.BanyakKirim,
				BanyakRetur: req.BanyakRetur,
				HargaJual:   brg.HargaDefault,
			})
			changes = append(changes, fmt.Sprintf("• Tambah %s: kirim %d, retur %d pcs", brg.NamaBarang, req.BanyakKirim, req.BanyakRetur))
		}
	}

	tglKirim := nota.TanggalKirim
	if len(tglKirim) >= 10 {
		tglKirim = tglKirim[:10]
	}
	if newTgl != "" && IsValidDateYYYYMMDD(newTgl) && newTgl != tglKirim {
		changes = append(changes, fmt.Sprintf("• Tanggal kirim: %s → %s", FormatTanggalIndo(tglKirim), FormatTanggalIndo(newTgl)))
		tglKirim = newTgl
		if IsFutureDateWIB(tglKirim) {
			warnings = append(warnings, "⚠️ Tanggal kirim baru berada di masa depan.")
		}
	}

	status := nota.Status
	if newStatus != "" && newStatus != nota.Status {
		changes = append(changes, fmt.Sprintf("• Status: %s → %s", nota.Status, newStatus))
		status = newStatus
	}

	isLunas := nota.IsLunas
	if hasLunas && newLunas != nota.IsLunas {
		oldStr, newStr := "Belum Lunas", "Lunas"
		if nota.IsLunas {
			oldStr, newStr = "Lunas", "Belum Lunas"
		}
		changes = append(changes, fmt.Sprintf("• Pembayaran: %s → %s", oldStr, newStr))
		isLunas = newLunas
	}

	tglLunasStr := ""
	if isLunas {
		if newTglLunas != "" && IsValidDateYYYYMMDD(newTglLunas) {
			tglLunasStr = newTglLunas
		} else if nota.IsLunas && nota.TanggalLunas != nil && len(*nota.TanggalLunas) >= 10 {
			// Nota memang sudah lunas sebelumnya; pertahankan tanggal lunas lama
			tglLunasStr = (*nota.TanggalLunas)[:10]
		} else {
			// Perbaikan #6: ubah nota menjadi lunas WAJIB menyebut tanggal lunas — jangan otomatis hari ini!
			return WritePrepareResult{
				NeedsInput:    true,
				Message:       fmt.Sprintf("Nota %s (%s) akan ditandai Lunas. Kapan tanggal pelunasannya?", nota.NoNota, nota.NamaTokoSnapshot),
				Tombol:        DateLunasQuickButtons(),
				DraftParams:   normEditParams,
				MissingFields: []string{"tanggal_lunas"},
			}
		}
		if !nota.IsLunas || (newTglLunas != "" && (nota.TanggalLunas == nil || !strings.HasPrefix(*nota.TanggalLunas, tglLunasStr))) {
			changes = append(changes, fmt.Sprintf("• Tanggal Lunas: %s", FormatTanggalIndo(tglLunasStr)))
		}
	}

	diskon := nota.TotalDiskon
	if hasDiskon && newDiskon != nota.TotalDiskon {
		changes = append(changes, fmt.Sprintf("• Diskon: %s → %s", FormatRupiah(nota.TotalDiskon), FormatRupiah(newDiskon)))
		diskon = newDiskon
	}

	voucher := nota.TotalVoucher
	if hasVoucher && newVoucher != nota.TotalVoucher {
		changes = append(changes, fmt.Sprintf("• Voucher: %s → %s", FormatRupiah(nota.TotalVoucher), FormatRupiah(newVoucher)))
		voucher = newVoucher
	}

	var totalKirim, totalRetur float64
	for _, d := range details {
		totalKirim += float64(d.BanyakKirim) * d.HargaJual
		totalRetur += float64(d.BanyakRetur) * d.HargaJual
	}
	totalBayarBaru := totalKirim - totalRetur - diskon - voucher
	if totalBayarBaru != nota.TotalBayar {
		changes = append(changes, fmt.Sprintf("• Total Bayar: %s → %s", FormatRupiah(nota.TotalBayar), FormatRupiah(totalBayarBaru)))
	}
	if len(changes) == 0 {
		changes = append(changes, "• Tidak ada perubahan nilai dari data saat ini.")
	}

	if ReadKasSyncEnabled() {
		if !nota.IsLunas && isLunas {
			warnings = append(warnings, fmt.Sprintf("ℹ️ Sinkronisasi kas aktif: kas akan bertambah %s.", FormatRupiah(totalBayarBaru)))
		} else if nota.IsLunas && !isLunas {
			warnings = append(warnings, fmt.Sprintf("ℹ️ Sinkronisasi kas aktif: kas pelunasan (%s) akan ditarik kembali.", FormatRupiah(nota.TotalBayar)))
		} else if nota.IsLunas && isLunas && totalBayarBaru != nota.TotalBayar {
			diff := totalBayarBaru - nota.TotalBayar
			warnings = append(warnings, fmt.Sprintf("ℹ️ Sinkronisasi kas aktif: kas akan disesuaikan sebesar %s.", FormatRupiah(diff)))
		}
	}

	payload := map[string]interface{}{
		"tanggal_kirim": tglKirim,
		"assigned_to":   nota.AssignedTo,
		"status":        status,
		"is_lunas":      isLunas,
		"tanggal_lunas": tglLunasStr,
		"total_diskon":  diskon,
		"total_voucher": voucher,
		"details":       details,
	}

	var pb strings.Builder
	pb.WriteString(fmt.Sprintf("Pratinjau Ubah Nota %s (%s):\n", nota.NoNota, nota.NamaTokoSnapshot))
	pb.WriteString(strings.Join(changes, "\n"))
	pb.WriteString(fmt.Sprintf("\n(Jumlah baris barang tetap utuh: %d item)", len(details)))
	if len(warnings) > 0 {
		pb.WriteString("\n\n" + strings.Join(warnings, "\n"))
	}
	pb.WriteString("\n\nSilakan klik Simpan untuk menerapkan perubahan atau Batal.")

	return WritePrepareResult{
		Ready:       true,
		DraftParams: normEditParams,
		Method:      http.MethodPut,
		Path:        fmt.Sprintf("/api/notas/%d", nota.ID),
		PayloadBody: payload,
		SidikData:   HashFingerprint(nota),
		PreviewText: pb.String(),
		Meta: map[string]interface{}{
			"nota_id":         nota.ID,
			"original_params": normEditParams,
		},
	}
}

func recheckNotaByMeta(ctx context.Context, uc UserContext, meta map[string]interface{}, ref ReferenceData, rebuildFunc func(context.Context, UserContext, map[string]interface{}, ReferenceData) WritePrepareResult) (string, *WritePrepareResult, error) {
	notaID, _ := getParamInt(meta, "nota_id")
	if notaID <= 0 {
		return "", nil, fmt.Errorf("nota_id tidak ditemukan di meta")
	}
	n, err := fetchNotaByIDInternal(ctx, uc, uint(notaID))
	if err != nil {
		return "", nil, err
	}
	fp := HashFingerprint(n)
	var fresh *WritePrepareResult
	if orig, ok := meta["original_params"].(map[string]interface{}); ok && rebuildFunc != nil {
		r := rebuildFunc(ctx, uc, orig, ref)
		fresh = &r
	}
	return fp, fresh, nil
}

func afterSaveNotaByMeta(ctx context.Context, uc UserContext, _ *InternalAPIResponse, meta map[string]interface{}, verb string) string {
	notaID, _ := getParamInt(meta, "nota_id")
	if notaID > 0 {
		if n, err := fetchNotaByIDInternal(ctx, uc, uint(notaID)); err == nil {
			stLunas := "Belum Lunas"
			if n.IsLunas {
				stLunas = "Lunas"
			}
			msg := fmt.Sprintf("✅ Nota %s berhasil %s!\n• Toko: %s\n• Status: %s | Pembayaran: %s\n• Total Kirim: %s | Retur: %s | Total Bayar: %s",
				n.NoNota, verb, n.NamaTokoSnapshot, n.Status, stLunas, FormatRupiah(n.JumlahKirim), FormatRupiah(n.JumlahRetur), FormatRupiah(n.TotalBayar))
			if UserHasPermission(uc.Role, uc.Permissions, "manage_kas") {
				if rKas, err := CallInternalAPI(ctx, http.MethodGet, "/api/kas", uc.Token, nil); err == nil && rKas.StatusCode == 200 {
					var kd struct {
						Saldo float64 `json:"saldo_saat_ini"`
					}
					if json.Unmarshal(rKas.Body, &kd) == nil {
						msg += fmt.Sprintf("\n• Saldo Kas Saat Ini: %s", FormatRupiah(kd.Saldo))
					}
				}
			}
			return msg
		}
	}
	return "✅ Nota berhasil " + verb + "!"
}

// ============================================================================
// 3. BATALKAN NOTA REGULER (PUT /api/notas/:id/batal)
// ============================================================================

func prepareBatalNota(ctx context.Context, uc UserContext, params map[string]interface{}, ref ReferenceData) WritePrepareResult {
	nota, early := resolveNotaTarget(ctx, uc, params, ref)
	if early != nil {
		return *early
	}

	var warnings []string
	if nota.Status == "DIBATALKAN" {
		warnings = append(warnings, "⚠️ Nota ini sudah berstatus DIBATALKAN.")
	}
	dampakKas := "Tidak mengubah saldo kas (nota belum lunas)."
	if nota.IsLunas {
		dampakKas = fmt.Sprintf("Transaksi kas terkait nota ini (sebesar %s jika tercatat di kas) akan ditarik kembali dari saldo kas.", FormatRupiah(nota.TotalBayar))
	}

	var pb strings.Builder
	pb.WriteString(fmt.Sprintf("Pratinjau Batalkan Nota %s:\n• Toko: %s\n• Tanggal: %s\n• Total Bayar: %s\n• Status: %s → DIBATALKAN\n• Dampak Kas: %s",
		nota.NoNota, nota.NamaTokoSnapshot, FormatTanggalIndo(nota.TanggalKirim), FormatRupiah(nota.TotalBayar), nota.Status, dampakKas))
	if len(warnings) > 0 {
		pb.WriteString("\n\n" + strings.Join(warnings, "\n"))
	}
	pb.WriteString("\n\nSilakan klik Simpan untuk membatalkan nota atau Batal.")

	normBatalParams := MergeDraftParams(params, map[string]interface{}{
		"nota_id": nota.ID,
		"no_nota": nota.NoNota,
		"toko":    nota.NamaTokoSnapshot,
		"tanggal": normalizeDateOnly(nota.TanggalKirim),
	})
	return WritePrepareResult{
		Ready:       true,
		DraftParams: normBatalParams,
		Method:      http.MethodPut,
		Path:        fmt.Sprintf("/api/notas/%d/batal", nota.ID),
		PayloadBody: nil,
		SidikData:   HashFingerprint(nota),
		PreviewText: pb.String(),
		Meta: map[string]interface{}{
			"nota_id":         nota.ID,
			"original_params": normBatalParams,
		},
	}
}

// ============================================================================
// 4. PULIHKAN NOTA REGULER (PUT /api/notas/:id/pulihkan)
// ============================================================================

func preparePulihkanNota(ctx context.Context, uc UserContext, params map[string]interface{}, ref ReferenceData) WritePrepareResult {
	nota, early := resolveNotaTarget(ctx, uc, params, ref)
	if early != nil {
		return *early
	}

	dampakKas := "Tidak menambah saldo kas (nota belum lunas atau sinkronisasi kas nonaktif)."
	if nota.IsLunas && ReadKasSyncEnabled() {
		dampakKas = fmt.Sprintf("Sinkronisasi kas aktif & nota lunas: kas akan bertambah kembali sebesar %s.", FormatRupiah(nota.TotalBayar))
	}

	msg := fmt.Sprintf("Pratinjau Pulihkan Nota %s:\n• Toko: %s\n• Tanggal: %s\n• Total Bayar: %s\n• Status: %s → KIRIM\n• Dampak Kas: %s\n\nSilakan klik Simpan untuk memulihkan nota atau Batal.",
		nota.NoNota, nota.NamaTokoSnapshot, FormatTanggalIndo(nota.TanggalKirim), FormatRupiah(nota.TotalBayar), nota.Status, dampakKas)

	normPulihParams := MergeDraftParams(params, map[string]interface{}{
		"nota_id": nota.ID,
		"no_nota": nota.NoNota,
		"toko":    nota.NamaTokoSnapshot,
		"tanggal": normalizeDateOnly(nota.TanggalKirim),
	})
	return WritePrepareResult{
		Ready:       true,
		DraftParams: normPulihParams,
		Method:      http.MethodPut,
		Path:        fmt.Sprintf("/api/notas/%d/pulihkan", nota.ID),
		PayloadBody: nil,
		SidikData:   HashFingerprint(nota),
		PreviewText: msg,
		Meta: map[string]interface{}{
			"nota_id":         nota.ID,
			"original_params": normPulihParams,
		},
	}
}

// ============================================================================
// 5. CATAT KAS (POST /api/kas)
// ============================================================================

var validKategoriKas = map[string]bool{
	"REGULER":      true,
	"PESANAN":      true,
	"BAHAN":        true,
	"RUMAH_TANGGA": true,
	"GAJIAN":       true,
	"KASBON":       true,
	"SALDO_AWAL":   true,
}

func normalizeKategoriKas(raw string) string {
	u := strings.ToUpper(strings.TrimSpace(raw))
	u = strings.ReplaceAll(u, " ", "_")
	switch u {
	case "RT", "RUMAHTANGGA", "PRIVE", "RUMAH_TANGGA":
		return "RUMAH_TANGGA"
	case "GAJI", "GAJIAN", "GAJI_KARYAWAN":
		return "GAJIAN"
	case "PINJAMAN", "KASBON":
		return "KASBON"
	case "BELANJA", "BELANJA_BAHAN", "BAHAN":
		return "BAHAN"
	case "REGULER", "NOTA":
		return "REGULER"
	case "PESANAN", "PO":
		return "PESANAN"
	case "SALDO_AWAL", "OPNAME":
		return "SALDO_AWAL"
	}
	if validKategoriKas[u] {
		return u
	}
	return ""
}

func prepareCatatKas(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) WritePrepareResult {
	jenisRaw := strings.ToUpper(strings.TrimSpace(getParamString(params, "jenis")))
	if jenisRaw == "PENERIMAAN" || jenisRaw == "TERIMA" {
		jenisRaw = "MASUK"
	} else if jenisRaw == "PENGELUARAN" || jenisRaw == "BAYAR" {
		jenisRaw = "KELUAR"
	}
	if jenisRaw != "MASUK" && jenisRaw != "KELUAR" {
		jenisRaw = ""
	}

	kategori := normalizeKategoriKas(getParamString(params, "kategori"))
	nominal, hasNominal := getParamFloat(params, "nominal", "jumlah")
	tgl := getParamString(params, "tanggal")
	keterangan := getParamString(params, "keterangan", "catatan")
	noNotaRef := getParamString(params, "no_nota_ref", "no_nota")

	if hasNominal && nominal <= 0 {
		return WritePrepareResult{Rejected: true, Message: "Nominal kas harus lebih besar dari Rp 0 (tidak boleh nol atau negatif)."}
	}

	// D4a: Wajib semua lengkap (jenis, kategori, nominal, tanggal, keterangan)
	var missing []string
	var missingLabels []string
	var buttons []TombolPilihan

	if jenisRaw == "" {
		missing = append(missing, "jenis")
		missingLabels = append(missingLabels, "jenis kas (MASUK/KELUAR)")
		buttons = append(buttons, JenisKasButtons()...)
	}
	if kategori == "" {
		missing = append(missing, "kategori")
		missingLabels = append(missingLabels, "kategori kas")
		if len(buttons) == 0 {
			buttons = append(buttons, KategoriKasButtons()...)
		}
	}
	if !hasNominal || nominal <= 0 {
		missing = append(missing, "nominal")
		missingLabels = append(missingLabels, "nominal (Rp)")
	}
	if tgl == "" || !IsValidDateYYYYMMDD(tgl) {
		missing = append(missing, "tanggal")
		missingLabels = append(missingLabels, "tanggal transaksi")
		if len(buttons) == 0 {
			buttons = append(buttons, DateQuickButtons()...)
		}
	}
	if keterangan == "" {
		missing = append(missing, "keterangan")
		missingLabels = append(missingLabels, "keterangan")
	}

	if len(missing) > 0 {
		return WritePrepareResult{
			NeedsInput:    true,
			Message:       "Untuk mencatat transaksi kas, mohon lengkapi dulu: " + strings.Join(missingLabels, ", ") + ".",
			Tombol:        buttons,
			DraftParams:   params,
			MissingFields: missing,
		}
	}

	// Cek saldo saat ini untuk pratinjau
	saldoSebelum := 0.0
	hasSaldo := false
	if rKas, err := CallInternalAPI(ctx, http.MethodGet, "/api/kas", uc.Token, nil); err == nil && rKas.StatusCode == 200 {
		var kd struct {
			Saldo float64 `json:"saldo_saat_ini"`
		}
		if json.Unmarshal(rKas.Body, &kd) == nil {
			saldoSebelum = kd.Saldo
			hasSaldo = true
		}
	}

	saldoSesudah := saldoSebelum + nominal
	if jenisRaw == "KELUAR" {
		saldoSesudah = saldoSebelum - nominal
	}

	var warnings []string
	if IsFutureDateWIB(tgl) {
		warnings = append(warnings, fmt.Sprintf("⚠️ Tanggal %s berada di masa depan.", FormatTanggalIndo(tgl)))
	}
	if nominal > 10000000 {
		warnings = append(warnings, fmt.Sprintf("⚠️ Nominal (%s) jauh di atas kebiasaan.", FormatRupiah(nominal)))
	}
	// D4.4: Peringatan kas masuk mirip pelunasan nota saat ENABLE_KAS_SYNC = true
	lowerKet := strings.ToLower(keterangan)
	miripPelunasan := kategori == "REGULER" || kategori == "PESANAN" ||
		strings.Contains(lowerKet, "nota") || strings.Contains(lowerKet, "lunas") || strings.Contains(lowerKet, "pelunasan")
	if jenisRaw == "MASUK" && miripPelunasan && ReadKasSyncEnabled() {
		warnings = append(warnings, "⚠️ PERINGATAN: Sinkronisasi kas otomatis (ENABLE_KAS_SYNC) sedang AKTIF. Mencatat kas masuk mirip pelunasan nota secara manual berisiko tercatat dua kali! Pertimbangkan melunasi lewat nota saja.")
	}

	// Sesuai DashboardKas.vue: sertakan jam WIB di keterangan
	ketAkhir := fmt.Sprintf("[%s WIB] %s", shared.Wib().Format("15:04"), keterangan)
	payload := map[string]interface{}{
		"tanggal":     tgl,
		"kategori":    kategori,
		"jenis":       jenisRaw,
		"nominal":     nominal,
		"keterangan":  ketAkhir,
		"no_nota_ref": noNotaRef,
	}

	var pb strings.Builder
	pb.WriteString(fmt.Sprintf("Pratinjau Catat Kas %s:\n• Tanggal: %s\n• Kategori: %s\n• Nominal: %s\n• Keterangan: %s",
		jenisRaw, FormatTanggalIndo(tgl), kategori, FormatRupiah(nominal), keterangan))
	if hasSaldo {
		pb.WriteString(fmt.Sprintf("\n• Perkiraan Saldo Kas: %s → %s", FormatRupiah(saldoSebelum), FormatRupiah(saldoSesudah)))
	}
	if len(warnings) > 0 {
		pb.WriteString("\n\n" + strings.Join(warnings, "\n"))
	}
	pb.WriteString("\n\nSilakan klik Simpan untuk mencatat kas atau Batal.")

	normKasParams := map[string]interface{}{
		"jenis":      jenisRaw,
		"kategori":   kategori,
		"nominal":    nominal,
		"tanggal":    tgl,
		"keterangan": keterangan,
	}
	if noNotaRef != "" {
		normKasParams["no_nota_ref"] = noNotaRef
	}
	return WritePrepareResult{
		Ready:       true,
		DraftParams: normKasParams,
		Method:      http.MethodPost,
		Path:        "/api/kas",
		PayloadBody: payload,
		SidikData:   HashFingerprint(map[string]interface{}{"saldo": saldoSebelum, "jenis": jenisRaw, "nominal": nominal}),
		PreviewText: pb.String(),
		Meta:        map[string]interface{}{"jenis": jenisRaw, "nominal": nominal},
	}
}

func afterSaveKas(ctx context.Context, uc UserContext, apiResp *InternalAPIResponse, _ map[string]interface{}, verb string) string {
	var created struct {
		ID uint `json:"id"`
	}
	_ = json.Unmarshal(apiResp.Body, &created)
	saldoTxt := ""
	if rKas, err := CallInternalAPI(ctx, http.MethodGet, "/api/kas", uc.Token, nil); err == nil && rKas.StatusCode == 200 {
		var kd struct {
			Saldo float64 `json:"saldo_saat_ini"`
		}
		if json.Unmarshal(rKas.Body, &kd) == nil {
			saldoTxt = fmt.Sprintf("\n• Saldo Kas Saat Ini: %s", FormatRupiah(kd.Saldo))
		}
	}
	if created.ID > 0 {
		return fmt.Sprintf("✅ Transaksi kas #%d berhasil %s!%s", created.ID, verb, saldoTxt)
	}
	return fmt.Sprintf("✅ Transaksi kas berhasil %s!%s", verb, saldoTxt)
}

// ============================================================================
// 6. HAPUS KAS (DELETE /api/kas/:id)
// ============================================================================

type kasItemAPI struct {
	ID         uint    `json:"id"`
	Tanggal    string  `json:"tanggal"`
	Kategori   string  `json:"kategori"`
	Jenis      string  `json:"jenis"`
	Nominal    float64 `json:"nominal"`
	Keterangan string  `json:"keterangan"`
	NoNotaRef  string  `json:"no_nota_ref"`
}

func fetchKasListInternal(ctx context.Context, uc UserContext) (float64, []kasItemAPI, error) {
	r, err := CallInternalAPI(ctx, http.MethodGet, "/api/kas", uc.Token, nil)
	if err != nil {
		return 0, nil, err
	}
	if r.StatusCode != 200 {
		return 0, nil, fmt.Errorf("%s", extractAPIError(r))
	}
	var data struct {
		Saldo   float64      `json:"saldo_saat_ini"`
		Riwayat []kasItemAPI `json:"riwayat"`
	}
	if err := json.Unmarshal(r.Body, &data); err != nil {
		return 0, nil, err
	}
	return data.Saldo, data.Riwayat, nil
}

func prepareHapusKas(ctx context.Context, uc UserContext, params map[string]interface{}, _ ReferenceData) WritePrepareResult {
	saldo, riwayat, err := fetchKasListInternal(ctx, uc)
	if err != nil {
		return WritePrepareResult{Rejected: true, Message: "Gagal mengambil data kas: " + err.Error()}
	}

	kasID, hasID := getParamInt(params, "kas_id", "id")
	tglF := getParamString(params, "tanggal")
	ketF := strings.ToLower(getParamString(params, "keterangan"))
	nomF, hasNom := getParamFloat(params, "nominal")

	if !hasID && tglF == "" && ketF == "" && !hasNom {
		return WritePrepareResult{
			NeedsInput:    true,
			Message:       "Transaksi kas mana yang ingin dihapus? Sebutkan ID kas, atau keterangan/nominal/tanggalnya.",
			DraftParams:   params,
			MissingFields: []string{"kas_id"},
		}
	}

	var matches []kasItemAPI
	for _, k := range riwayat {
		if hasID && kasID > 0 {
			if int(k.ID) == kasID {
				matches = append(matches, k)
				break
			}
			continue
		}
		if tglF != "" && !strings.HasPrefix(k.Tanggal, tglF) {
			continue
		}
		if ketF != "" && !strings.Contains(strings.ToLower(k.Keterangan+" "+k.Kategori), ketF) {
			continue
		}
		if hasNom && k.Nominal != nomF {
			continue
		}
		matches = append(matches, k)
	}

	if len(matches) == 0 {
		return WritePrepareResult{Rejected: true, Message: "Transaksi kas yang dimaksud tidak ditemukan."}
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
				Label: fmt.Sprintf("#%d [%s] %s %s (%s)", m.ID, FormatTanggalIndo(m.Tanggal), m.Jenis, FormatRupiah(m.Nominal), truncateStr(m.Keterangan, 24)),
				Nilai: fmt.Sprintf("kas_id:%d", m.ID),
			})
		}
		return WritePrepareResult{
			NeedsInput:    true,
			Message:       "Ditemukan beberapa transaksi kas yang cocok. Pilih yang ingin dihapus:",
			Tombol:        btns,
			DraftParams:   params,
			MissingFields: []string{"kas_id"},
		}
	}

	target := matches[0]
	saldoBaru := saldo
	if target.Jenis == "MASUK" {
		saldoBaru -= target.Nominal
	} else {
		saldoBaru += target.Nominal
	}

	msg := fmt.Sprintf("Pratinjau Hapus Transaksi Kas #%d:\n• Tanggal: %s\n• Jenis: %s | Kategori: %s\n• Nominal: %s\n• Keterangan: %s\n• Dampak Saldo Kas: %s → %s\n\nSilakan klik Simpan untuk menghapus atau Batal.",
		target.ID, FormatTanggalIndo(target.Tanggal), target.Jenis, target.Kategori, FormatRupiah(target.Nominal), target.Keterangan, FormatRupiah(saldo), FormatRupiah(saldoBaru))

	normHapusKas := MergeDraftParams(params, map[string]interface{}{
		"kas_id":  target.ID,
		"tanggal": normalizeDateOnly(target.Tanggal),
	})
	return WritePrepareResult{
		Ready:       true,
		DraftParams: normHapusKas,
		Method:      http.MethodDelete,
		Path:        fmt.Sprintf("/api/kas/%d", target.ID),
		PayloadBody: nil,
		SidikData:   HashFingerprint(target),
		PreviewText: msg,
		Meta: map[string]interface{}{
			"kas_id":          target.ID,
			"original_params": normHapusKas,
		},
	}
}

func recheckHapusKas(ctx context.Context, uc UserContext, meta map[string]interface{}, ref ReferenceData) (string, *WritePrepareResult, error) {
	kasID, _ := getParamInt(meta, "kas_id")
	_, riwayat, err := fetchKasListInternal(ctx, uc)
	if err != nil {
		return "", nil, err
	}
	for _, k := range riwayat {
		if int(k.ID) == kasID {
			fp := HashFingerprint(k)
			var fresh *WritePrepareResult
			if orig, ok := meta["original_params"].(map[string]interface{}); ok {
				r := prepareHapusKas(ctx, uc, orig, ref)
				fresh = &r
			}
			return fp, fresh, nil
		}
	}
	return "", nil, fmt.Errorf("transaksi kas #%d sudah tidak ada", kasID)
}
