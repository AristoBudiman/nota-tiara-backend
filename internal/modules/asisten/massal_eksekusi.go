package asisten

import (
	"backend/internal/database"
	"backend/models"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"gorm.io/gorm"
)

// HandleKonfirmasiMassal mengeksekusi pratinjau massal (aksi="massal") secara sekali pakai (Req 10):
// 1. Cek izin ulang untuk SEMUA langkah sebelum menyimpan apa pun.
// 2. Cek ulang semua data (RecheckTulis) sebelum menyimpan apa pun; bila ada yang berubah, JANGAN simpan apa pun dan buat pratinjau baru.
// 3. Simpan berurutan: kas -> pembelian -> retur/pelunasan -> nota baru -> lainnya.
// 4. Bila satu gagal: BERHENTI, sebutkan nomor yang sudah dan belum tersimpan, buat pratinjau baru HANYA untuk sisanya.
// 5. Bila timeout: cek lewat GET dulu apakah sudah masuk, jangan mengulang otomatis.
// 6. Catat setiap item tersimpan ke asisten_log dengan penanda kelompok yang sama (bp.BatchTag).
// 7. Balas jumlah tersimpan per jenis dan saldo kas terbaru.
func HandleKonfirmasiMassal(ctx context.Context, db *gorm.DB, uc UserContext, pending models.AsistenPending, aksiTombol string, now time.Time) AsistenResponse {
	if db == nil {
		db = database.DB
	}
	if aksiTombol == "batal" {
		CatatLogAsisten(uc.AdminID, uc.Kanal, "batal:"+pending.ID, AksiMassal, "dibatalkan", 0, "pratinjau massal dibatalkan pengguna")
		return AsistenResponse{Status: "dibatalkan", Aksi: AksiMassal, Pesan: "Pratinjau massal dibatalkan. Tidak ada data yang disimpan."}
	}

	var bp BatchPreviewPayload
	if err := json.Unmarshal([]byte(pending.Payload), &bp); err != nil || len(bp.Steps) == 0 {
		return AsistenResponse{Status: "gagal", Aksi: AksiMassal, Pesan: "Data pratinjau massal rusak atau kosong. Silakan ulangi."}
	}

	// 1. Cek izin ulang untuk SELURUH catatan sebelum mengeksekusi satu pun
	for _, st := range bp.Steps {
		aksiDef, ok := GetAction(st.Aksi)
		if !ok || !UserHasAccess(aksiDef, uc.Role, uc.Permissions) {
			msg := fmt.Sprintf("Maaf, akun Anda tidak memiliki izin untuk menyimpan catatan nomor %d (%s). Tidak ada data yang disimpan.", st.Nomor, st.Aksi)
			CatatLogAsisten(uc.AdminID, uc.Kanal, fmt.Sprintf("[%s] simpan:%s", bp.BatchTag, pending.ID), AksiMassal, "ditolak", 403, msg)
			return AsistenResponse{Status: "ditolak", Aksi: AksiMassal, Pesan: msg}
		}
	}

	// 2. Cek ulang SEMUA data (RecheckTulis) SEBELUM menyimpan apa pun!
	ref := FetchReferenceData(ctx, uc)
	var changedNums []int
	for _, st := range bp.Steps {
		aksiDef, _ := GetAction(st.Aksi)
		if aksiDef.RecheckTulis != nil && st.SidikData != "" {
			curHash, _, err := aksiDef.RecheckTulis(ctx, uc, st.Meta, ref)
			if err != nil || curHash != st.SidikData {
				changedNums = append(changedNums, st.Nomor)
			}
		}
	}
	if len(changedNums) > 0 {
		// Jangan simpan apa pun — bangun pratinjau baru dari data terbaru!
		freshResp := FinalizeBatchItems(ctx, uc, bp.Items, bp.SesiTanggal, bp.ActiveKategori, ref, "recheck:"+pending.ID, "")
		if freshResp.Status == "dipratinjau" {
			freshResp.Pesan = fmt.Sprintf("⚠️ Data telah berubah sejak pratinjau dibuat (catatan nomor %v). Tidak ada data yang disimpan demi keamanan.\n\nBerikut pratinjau terbaru:\n%s", changedNums, freshResp.Pesan)
			return freshResp
		}
		return AsistenResponse{
			Status: "dibatalkan",
			Aksi:   AksiMassal,
			Pesan:  fmt.Sprintf("⚠️ Data telah berubah sejak pratinjau dibuat (catatan nomor %v). Penyimpanan dibatalkan.\n\n%s", changedNums, freshResp.Pesan),
			Tombol: freshResp.Tombol,
		}
	}

	// 3. Eksekusi berurutan (steps sudah terurut: kas -> pembelian -> retur/pelunasan -> nota baru -> lainnya)
	var savedSteps []BatchExecStep
	savedByGroup := map[string]int{}
	var groupOrder []string

	for i, st := range bp.Steps {
		var payloadObj interface{}
		if len(st.Body) > 0 && string(st.Body) != "null" {
			_ = json.Unmarshal(st.Body, &payloadObj)
		}

		// Pastikan nomor nota / pesanan segar tepat sebelum POST agar tidak bentrok antar item massal
		if st.Aksi == "tulis_buat_nota" {
			if m, ok := payloadObj.(map[string]interface{}); ok {
				tokoID := fmt.Sprintf("%v", m["toko_id"])
				tgl := fmt.Sprintf("%v", m["tanggal_kirim"])
				if rNext, err := CallInternalAPI(ctx, http.MethodGet, fmt.Sprintf("/api/notas/next-number?toko_id=%s&tanggal=%s", tokoID, tgl), uc.Token, nil); err == nil && rNext.StatusCode == 200 {
					var nxt map[string]string
					if json.Unmarshal(rNext.Body, &nxt) == nil && nxt["no_nota"] != "" {
						m["no_nota"] = nxt["no_nota"]
						payloadObj = m
					}
				}
			}
		} else if st.Aksi == "tulis_buat_pesanan" {
			if m, ok := payloadObj.(map[string]interface{}); ok {
				tokoID := "0"
				if m["toko_id"] != nil {
					tokoID = fmt.Sprintf("%v", m["toko_id"])
				}
				tgl := fmt.Sprintf("%v", m["tanggal_kirim"])
				if rNext, err := CallInternalAPI(ctx, http.MethodGet, fmt.Sprintf("/api/pesanan/next-number?toko_id=%s&tanggal=%s", tokoID, tgl), uc.Token, nil); err == nil && rNext.StatusCode == 200 {
					var nxt map[string]string
					if json.Unmarshal(rNext.Body, &nxt) == nil && nxt["no_nota"] != "" {
						m["no_nota"] = nxt["no_nota"]
						payloadObj = m
					}
				}
			}
		}

		apiResp, err := CallInternalAPI(ctx, st.Method, st.Path, uc.Token, payloadObj)
		stepOK := false
		failReason := ""
		statusCode := 0

		if err != nil {
			if isTimeoutError(err) {
				// Req 10: Kalau timeout, cek lewat GET dulu — JANGAN mengulang otomatis!
				if verified := verifyStepAppliedViaGET(ctx, uc, st, payloadObj); verified {
					stepOK = true
					statusCode = 200
				} else {
					failReason = "waktu habis (timeout) dan data belum terkonfirmasi tersimpan lewat cek GET"
					statusCode = 504
				}
			} else {
				failReason = "gagal menghubungi server: " + err.Error()
				statusCode = 500
			}
		} else {
			statusCode = apiResp.StatusCode
			if apiResp.StatusCode >= 200 && apiResp.StatusCode < 300 {
				stepOK = true
			} else {
				failReason = extractAPIError(apiResp)
			}
		}

		logTagInput := fmt.Sprintf("[%s] #%d %s", bp.BatchTag, st.Nomor, st.Ringkasan)
		if !stepOK {
			CatatLogAsisten(uc.AdminID, uc.Kanal, logTagInput, st.Aksi, "gagal", statusCode, failReason)
			return buildPartialFailureResponse(ctx, db, uc, bp, savedSteps, i, failReason, now)
		}

		CatatLogAsisten(uc.AdminID, uc.Kanal, logTagInput, st.Aksi, "disimpan", statusCode, fmt.Sprintf("[%s] tersimpan: %s", bp.BatchTag, st.Ringkasan))
		savedSteps = append(savedSteps, st)
		if savedByGroup[st.GroupLabel] == 0 {
			groupOrder = append(groupOrder, st.GroupLabel)
		}
		savedByGroup[st.GroupLabel]++
	}

	// 4. Semua catatan berhasil disimpan -> laporkan jumlah per jenis & saldo kas terbaru
	var b strings.Builder
	b.WriteString(fmt.Sprintf("✅ Semua %d catatan berhasil disimpan! [%s]\n", len(savedSteps), bp.BatchTag))
	for _, g := range groupOrder {
		b.WriteString(fmt.Sprintf("• %s: %d catatan\n", g, savedByGroup[g]))
	}
	if UserHasPermission(uc.Role, uc.Permissions, "manage_kas") {
		if saldo, _, err := fetchKasListInternal(ctx, uc); err == nil {
			b.WriteString(fmt.Sprintf("\n• Saldo Kas Saat Ini: %s", FormatRupiah(saldo)))
		}
	}
	return AsistenResponse{
		Status: "disimpan",
		Aksi:   AksiMassal,
		Pesan:  strings.TrimSpace(b.String()),
	}
}

func isTimeoutError(err error) bool {
	if err == nil {
		return false
	}
	if os.IsTimeout(err) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	l := strings.ToLower(err.Error())
	return strings.Contains(l, "timeout") || strings.Contains(l, "deadline exceeded")
}

// verifyStepAppliedViaGET mengecek lewat GET apakah sebuah transaksi yang terkena timeout sebenarnya sudah tersimpan.
func verifyStepAppliedViaGET(ctx context.Context, uc UserContext, st BatchExecStep, payloadObj interface{}) bool {
	checkCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	bodyMap, _ := payloadObj.(map[string]interface{})
	switch st.Aksi {
	case "tulis_catat_kas":
		if _, list, err := fetchKasListInternal(checkCtx, uc); err == nil && bodyMap != nil {
			tgl := fmt.Sprintf("%v", bodyMap["tanggal"])
			ket := fmt.Sprintf("%v", bodyMap["keterangan"])
			nom, _ := bodyMap["nominal"].(float64)
			for _, k := range list {
				if strings.HasPrefix(k.Tanggal, tgl) && k.Keterangan == ket && k.Nominal == nom {
					return true
				}
			}
		}
	case "tulis_buat_nota":
		if list, err := fetchAllNotasInternal(checkCtx, uc); err == nil && bodyMap != nil {
			noNota := fmt.Sprintf("%v", bodyMap["no_nota"])
			if noNota != "" {
				for _, n := range list {
					if strings.EqualFold(n.NoNota, noNota) {
						return true
					}
				}
			}
		}
	case "tulis_ubah_nota":
		if nid, ok := getParamInt(st.Meta, "nota_id"); ok && nid > 0 {
			if n, err := fetchNotaByIDInternal(checkCtx, uc, uint(nid)); err == nil {
				// Bandingkan sidik data terbaru; bila sudah berubah dari sidik sebelum simpan, berarti perubahan masuk
				if st.SidikData != "" && HashFingerprint(n) != st.SidikData {
					return true
				}
			}
		}
	case "tulis_catat_pembelian":
		if list, err := fetchPembelianListInternal(checkCtx, uc, false, getParamString(st.Params, "tanggal")); err == nil && bodyMap != nil {
			ket := fmt.Sprintf("%v", bodyMap["keterangan"])
			for _, p := range list {
				if ket != "" && p.Keterangan == ket {
					return true
				}
			}
		}
	}
	return false
}

// buildPartialFailureResponse menyusun laporan berhenti-di-tengah + membuat pratinjau baru HANYA untuk sisa yang belum tersimpan.
func buildPartialFailureResponse(ctx context.Context, db *gorm.DB, uc UserContext, bp BatchPreviewPayload, saved []BatchExecStep, failIdx int, failReason string, now time.Time) AsistenResponse {
	failedStep := bp.Steps[failIdx]
	remainingSteps := bp.Steps[failIdx:]

	var savedNums, unsavedNums []string
	for _, s := range saved {
		savedNums = append(savedNums, fmt.Sprintf("%d", s.Nomor))
	}
	for _, u := range remainingSteps {
		unsavedNums = append(unsavedNums, fmt.Sprintf("%d", u.Nomor))
	}

	// Kumpulkan item mentah HANYA untuk sisa yang belum tersimpan
	var remItems []BatchActionItem
	for _, u := range remainingSteps {
		if u.ItemIndex >= 0 && u.ItemIndex < len(bp.Items) {
			remItems = append(remItems, bp.Items[u.ItemIndex])
		} else {
			remItems = append(remItems, BatchActionItem{Aksi: u.Aksi, Params: u.Params})
		}
	}

	// Re-number remaining steps 1..len(remainingSteps) dan buat pratinjau baru HANYA untuk sisanya
	newSteps := make([]BatchExecStep, len(remainingSteps))
	totM, totK := 0.0, 0.0
	for i, rs := range remainingSteps {
		rs.Nomor = i + 1
		rs.ItemIndex = i
		newSteps[i] = rs
		totM += rs.UangMasuk
		totK += rs.UangKeluar
	}

	saldoNow := 0.0
	hasSaldo := false
	if UserHasPermission(uc.Role, uc.Permissions, "manage_kas") {
		if s, _, err := fetchKasListInternal(ctx, uc); err == nil {
			saldoNow = s
			hasSaldo = true
		}
	}
	kasSyncOn := ReadKasSyncEnabled()
	remPreviewText := formatBatchPreviewText(newSteps, totM, totK, saldoNow, saldoNow+totM-totK, hasSaldo, kasSyncOn, nil)

	remBP := BatchPreviewPayload{
		BatchTag:       bp.BatchTag + "-SISA",
		SesiTanggal:    bp.SesiTanggal,
		ActiveKategori: bp.ActiveKategori,
		Items:          remItems,
		Steps:          newSteps,
		PreviewText:    remPreviewText,
		TotalMasuk:     totM,
		TotalKeluar:    totK,
		SaldoSebelum:   saldoNow,
		SaldoSesudah:   saldoNow + totM - totK,
		HasSaldo:       hasSaldo,
	}
	newPendingID, _ := SaveBatchPreview(db, uc, remBP, now)

	var b strings.Builder
	b.WriteString(fmt.Sprintf("⚠️ Penyimpanan dihentikan pada catatan nomor %d (%s): %s\n", failedStep.Nomor, failedStep.Ringkasan, failReason))
	if len(savedNums) > 0 {
		b.WriteString(fmt.Sprintf("• Sudah tersimpan: nomor %s (%d catatan)\n", strings.Join(savedNums, ", "), len(savedNums)))
	} else {
		b.WriteString("• Sudah tersimpan: belum ada (0 catatan)\n")
	}
	b.WriteString(fmt.Sprintf("• Belum tersimpan: nomor %s (%d catatan)\n", strings.Join(unsavedNums, ", "), len(unsavedNums)))
	if hasSaldo {
		b.WriteString(fmt.Sprintf("• Saldo Kas Saat Ini: %s\n", FormatRupiah(saldoNow)))
	}
	b.WriteString("\nPratinjau baru dibuat HANYA untuk sisa yang belum tersimpan:\n\n" + remPreviewText)

	return AsistenResponse{
		Status:    "dipratinjau",
		Aksi:      AksiMassal,
		PendingID: newPendingID,
		Pesan:     b.String(),
	}
}

// SplitTelegramMessage memecah teks panjang menjadi beberapa potongan aman <= maxRunes (default 3800)
// pada batas baris baru agar tidak melampaui batas 4096 karakter Telegram (Req 9).
func SplitTelegramMessage(text string, maxRunes int) []string {
	if maxRunes <= 0 {
		maxRunes = 3800
	}
	runes := []rune(text)
	if len(runes) <= maxRunes {
		return []string{text}
	}
	var chunks []string
	lines := strings.Split(text, "\n")
	var cur strings.Builder
	curLen := 0

	flush := func() {
		if curLen > 0 {
			chunks = append(chunks, strings.TrimRight(cur.String(), "\n"))
			cur.Reset()
			curLen = 0
		}
	}

	for _, line := range lines {
		lRunes := []rune(line)
		// Jika satu baris sendiri lebih panjang dari maxRunes, potong per maxRunes
		if len(lRunes) > maxRunes {
			flush()
			for len(lRunes) > maxRunes {
				chunks = append(chunks, string(lRunes[:maxRunes]))
				lRunes = lRunes[maxRunes:]
			}
			if len(lRunes) > 0 {
				cur.WriteString(string(lRunes))
				curLen = len(lRunes)
			}
			continue
		}
		need := len(lRunes)
		if curLen > 0 {
			need++ // untuk '\n'
		}
		if curLen+need > maxRunes {
			flush()
		}
		if curLen > 0 {
			cur.WriteByte('\n')
			curLen++
		}
		cur.WriteString(line)
		curLen += len(lRunes)
	}
	flush()
	if len(chunks) == 0 {
		return []string{text}
	}
	return chunks
}
