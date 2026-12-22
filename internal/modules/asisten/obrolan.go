package asisten

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	reSapaanMurni = regexp.MustCompile(`(?i)^(?:halo+|hallo+|hai+|hi+|hey+|hei+|pagi|siang|sore|malam|selamat\s+(?:pagi|siang|sore|malam)|ass?alam+u'?alaikum(?:\s+wr\.?\s*wb\.?)?|sugeng\s+(?:enjang|siang|sonten|ndalu)|permisi|kulonuwun|p)(?:\s+(?:tiara|asisten|bot|kak|min|admin))?$`)
	reTerimaKasih = regexp.MustCompile(`(?i)^(?:(?:oke|ok|sip|siap|baik|mantap|bagus|wah)\s+)?(?:terima\s*kasih|terimakasih|makasih|makasi|trims|thanks|thank\s*you|thx|matur\s*nuwun|maturnuwun)(?:\s+(?:banyak|ya|yah|tiara|asisten|bot|kak|min))?$`)
	reBisaApa     = regexp.MustCompile(`(?i)^(?:kamu|anda|asisten|bot|tiara)\s+(?:bisa|dapat|mampu)\s+(?:apa(?:\s+aja|\s+saja)?|ngapain(?:\s+aja)?|bantu\s+apa(?:\s+aja|\s+saja)?)$|^(?:aku|saya|gue|kita)\s+(?:bisa|boleh)\s+(?:tanya|minta|cek)\s+apa(?:\s+aja|\s+saja)?$|^(?:bisa\s+(?:apa|tanya\s+apa)(?:\s+aja|\s+saja)?|apa\s+saja\s+yang\s+bisa\s+(?:kamu|anda)\s+(?:lakukan|bantu|jawab)|bantuan|help|menu|panduan)$`)
)

// BuildContohPertanyaanSesuaiIzin mengembalikan 3-5 contoh pertanyaan singkat yang benar-benar sesuai izin akun.
func BuildContohPertanyaanSesuaiIzin(role string, perms []string) []string {
	var contoh []string
	has := func(p string) bool { return UserHasPermission(role, perms, p) }

	if has("view_rangkuman_penjualan") {
		contoh = append(contoh, "Berapa omzet dan persentase retur bulan ini?")
	}
	if has("view_riwayat_nota") {
		contoh = append(contoh, "Barang terlaris per toko atau nota yang belum lunas")
	}
	if has("manage_kas") {
		contoh = append(contoh, "Berapa saldo kas dan rincian kas masuk/keluar per kategori?")
	}
	if has("view_analisis_aset") {
		contoh = append(contoh, "Berapa ekuitas bulan ini atau piutang lebih dari 2 minggu?")
	}
	if has("manage_pembelian") {
		contoh = append(contoh, "Riwayat harga beli tepung atau pembelian belum lunas")
	}
	if has("manage_resep") {
		contoh = append(contoh, "Stok bahan sekarang cukup untuk berapa batch resep?")
	}
	if has("view_riwayat_pesanan") {
		contoh = append(contoh, "Pesanan (PO) mana yang belum lunas?")
	}
	if has("manage_produksi_matang") && has("view_riwayat_nota") {
		contoh = append(contoh, "Perbandingan produksi matang dengan penjualan bulan ini")
	}
	// Sumber publik-auth (selalu tersedia bagi akun login)
	contoh = append(contoh, "Bahan apa saja yang stoknya menipis atau paling mahal?")
	contoh = append(contoh, "Daftar toko mitra aktif atau daftar harga barang")

	if len(contoh) > 4 {
		return contoh[:4]
	}
	return contoh
}

// BuildContohTulisSesuaiIzin mengembalikan ringkasan singkat contoh perintah catat jika pengguna punya izin tulis.
func BuildContohTulisSesuaiIzin(role string, perms []string) []string {
	var contoh []string
	has := func(p string) bool { return UserHasPermission(role, perms, p) }
	if has("manage_nota_jual") {
		contoh = append(contoh, "Buat nota atau catat retur/pelunasan toko")
	}
	if has("manage_kas") {
		contoh = append(contoh, "Catat kas masuk/keluar harian")
	}
	if has("manage_pembelian") {
		contoh = append(contoh, "Catat pembelian bahan baku")
	}
	if has("manage_nota_pesanan") {
		contoh = append(contoh, "Buat atau ubah nota pesanan (PO)")
	}
	if len(contoh) > 2 {
		return contoh[:2]
	}
	return contoh
}

func formatDaftarContoh(items []string, maks int) string {
	if len(items) == 0 {
		return ""
	}
	if maks > 0 && len(items) > maks {
		items = items[:maks]
	}
	var b strings.Builder
	for _, it := range items {
		b.WriteString("\n• \"" + it + "\"")
	}
	return b.String()
}

// TryHandleObrolanDeterministik menangani sapaan, terima kasih, dan pertanyaan bantuan secara ramah
// tanpa menghabiskan panggilan Gemini dan tanpa pernah menjawab "tidak memiliki izin".
func TryHandleObrolanDeterministik(uc UserContext, rawText string) (AsistenResponse, bool) {
	cleaned := strings.TrimSpace(reTrailingPunct.ReplaceAllString(strings.TrimSpace(rawText), ""))
	cleaned = reMultiSpace.ReplaceAllString(cleaned, " ")
	if cleaned == "" {
		return AsistenResponse{}, false
	}

	contohBaca := BuildContohPertanyaanSesuaiIzin(uc.Role, uc.Permissions)
	contohTulis := BuildContohTulisSesuaiIzin(uc.Role, uc.Permissions)

	if reSapaanMurni.MatchString(cleaned) {
		msg := "Halo! Saya Asisten Tiara. Saya siap membantu menjawab pertanyaan dari data usaha roti Tiara sesuai izin akun Anda."
		if len(contohBaca) > 0 {
			msg += "\n\nContoh yang bisa ditanyakan:" + formatDaftarContoh(contohBaca, 3)
		}
		CatatLogAsisten(uc.AdminID, uc.Kanal, rawText, "obrolan", "dibaca", 0, truncateStr(msg, 300))
		return AsistenResponse{Status: "dibaca", Aksi: "obrolan", Pesan: msg}, true
	}

	if reTerimaKasih.MatchString(cleaned) {
		msg := "Sama-sama! Silakan tanyakan lagi kapan saja jika butuh cek data atau mencatat transaksi Tiara."
		CatatLogAsisten(uc.AdminID, uc.Kanal, rawText, "obrolan", "dibaca", 0, truncateStr(msg, 300))
		return AsistenResponse{Status: "dibaca", Aksi: "obrolan", Pesan: msg}, true
	}

	if reBisaApa.MatchString(cleaned) {
		var b strings.Builder
		b.WriteString("Saya Asisten Tiara. Sesuai hak akses akun Anda, saya bisa membantu:")
		if len(contohBaca) > 0 {
			b.WriteString("\n\nCek & tanya data Tiara:" + formatDaftarContoh(contohBaca, 4))
		}
		if len(contohTulis) > 0 {
			b.WriteString("\n\nMencatat transaksi (dengan pratinjau konfirmasi):" + formatDaftarContoh(contohTulis, 2))
		}
		b.WriteString("\n\nAnda juga bisa bertanya lanjutan seperti \"kalau bulan sebelumnya?\" atau \"yang Toko A saja\".")
		msg := b.String()
		CatatLogAsisten(uc.AdminID, uc.Kanal, rawText, "obrolan", "dibaca", 0, truncateStr(msg, 300))
		return AsistenResponse{Status: "dibaca", Aksi: "obrolan", Pesan: msg}, true
	}

	return AsistenResponse{}, false
}

// HandleObrolanFromGemini menangani intent "obrolan" dari Gemini untuk sapaan/bantuan non-standar.
func HandleObrolanFromGemini(uc UserContext, rawText, geminiMsg, transkrip string) AsistenResponse {
	contohBaca := BuildContohPertanyaanSesuaiIzin(uc.Role, uc.Permissions)
	msg := strings.TrimSpace(geminiMsg)
	if msg == "" {
		msg = "Halo! Ada yang bisa saya bantu dari data usaha roti Tiara?"
	}
	if !strings.Contains(msg, "•") && len(contohBaca) > 0 {
		msg += "\n\nContoh yang bisa ditanyakan:" + formatDaftarContoh(contohBaca, 3)
	}
	CatatLogAsisten(uc.AdminID, uc.Kanal, rawText, "obrolan", "dibaca", 0, truncateStr(msg, 300))
	return AsistenResponse{Status: "dibaca", Aksi: "obrolan", Transkrip: transkrip, Pesan: msg}
}

// HandleLuarCakupan menjawab singkat topik di luar data usaha roti Tiara.
func HandleLuarCakupan(uc UserContext, rawText, transkrip string) AsistenResponse {
	contohBaca := BuildContohPertanyaanSesuaiIzin(uc.Role, uc.Permissions)
	msg := "Maaf, saya hanya membantu berdasarkan data usaha roti Tiara dan tidak menggunakan sumber dari luar."
	if len(contohBaca) > 0 {
		msg += "\n\nContoh pertanyaan data Tiara yang bisa dicoba:" + formatDaftarContoh(contohBaca, 2)
	}
	CatatLogAsisten(uc.AdminID, uc.Kanal, rawText, "luar_cakupan", "dibaca", 0, truncateStr(msg, 300))
	return AsistenResponse{Status: "dibaca", Aksi: "luar_cakupan", Transkrip: transkrip, Pesan: msg}
}

// FormatTanyaBalikDenganContoh memastikan pertanyaan balik saat maksud kurang jelas menyertakan 2-3 contoh sesuai izin.
func FormatTanyaBalikDenganContoh(uc UserContext, pertanyaan string) string {
	q := strings.TrimSpace(pertanyaan)
	if q == "" {
		q = "Maaf, maksudnya masih kurang jelas. Bisa diperjelas yang ingin dicek atau dicatat?"
	}
	if strings.Contains(q, "•") {
		return q
	}
	contoh := BuildContohPertanyaanSesuaiIzin(uc.Role, uc.Permissions)
	if len(contoh) == 0 {
		return q
	}
	return fmt.Sprintf("%s\n\nContoh sesuai izin akun Anda:%s", q, formatDaftarContoh(contoh, 3))
}
