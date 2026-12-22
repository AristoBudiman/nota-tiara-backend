package asisten

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Perbaikan 9: tanggal lunas pesanan (PO) berasal dari pengguna, data lama, atau tanggal sesi. Tidak pernah ditebak.

// kunciLunasSesi menyimpan tanggal sesi sebagai usulan. Tanggal lunas lama selalu didahulukan darinya.
const kunciLunasSesi = "tanggal_lunas_sesi"

// tanggalLunasWIB membaca waktu lunas dari API sebagai tanggal WIB. API bisa mengirim jam UTC,
// sehingga memotong 10 huruf pertama memundurkan pelunasan pukul 00:00-06:59 WIB sebanyak satu hari.
func tanggalLunasWIB(s *string) string {
	if s == nil {
		return ""
	}
	v := strings.TrimSpace(*s)
	if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
		return t.In(time.FixedZone("WIB", 7*3600)).Format("2006-01-02")
	}
	return normalizeDateOnly(v)
}

var (
	reKataLunas  = regexp.MustCompile(`(?i)\b(?:lunas(?:nya|kan|in)?|dilunas(?:i|kan)|pelunasan(?:nya)?|dibayar)\b`)
	reKataKirim  = regexp.MustCompile(`(?i)\b(?:di)?(?:kirim|ambil)(?:nya|kan)?\b|\bpengiriman\b|\bpengambilan\b`)
	reBukanLunas = regexp.MustCompile(`(?i)\b(?:belum|durung|batal|bukan)\s+(?:di)?lunas`)
)

// rapikanLunasPesanan mencocokkan isian Gemini untuk tulis_ubah_pesanan dengan ucapan pengguna:
//   - "lunas kemarin" hanya mengisi tanggal lunas, bukan tanggal kirim;
//   - tanggal lunas yang tidak disebut pengguna dibuang supaya ditanyakan.
//
// satuCatatan=false bila teks berisi banyak transaksi, sehingga tanggal di teks belum tentu milik PO ini.
// konteksLunas=true bila pesan ini mengoreksi PO yang di draf/pratinjaunya sudah lunas; di luar itu tanggal
// lunas tanpa kata "lunas" diabaikan, supaya PO tidak ikut ditandai lunas.
// Hasilnya true bila tanggal lunas jelas disebut pengguna untuk PO ini.
func rapikanLunasPesanan(aksi string, params map[string]interface{}, teks string, satuCatatan, menungguTanggal, konteksLunas bool, nowWIB time.Time) bool {
	if aksi != "tulis_ubah_pesanan" || params == nil {
		return false
	}
	lunas, adaLunas := getParamBool(params, "is_lunas", "lunas")
	if adaLunas && !lunas {
		delete(params, "tanggal_lunas")
		return false
	}
	sebutKirim := reKataKirim.MatchString(teks)
	if menungguTanggal && !sebutKirim {
		if tgl, ok := parsePhraseDate(teks, nowWIB); ok {
			for _, f := range []string{"tanggal", "tanggal_kirim", "tanggal_kirim_baru"} {
				delete(params, f)
			}
			params["tanggal_lunas"] = tgl
			return true
		}
	}
	if !analyzeUserDateText(teks, nowWIB).HasAnyDateMention() {
		delete(params, "tanggal_lunas")
		return false
	}
	loc := reKataLunas.FindStringIndex(teks)
	if !konteksLunas {
		buangLunasLiar(aksi, params, teks, satuCatatan)
	}
	if loc == nil || reBukanLunas.MatchString(teks) {
		return false
	}
	if satuCatatan {
		ekor := teks[loc[1]:]
		if k := reKataKirim.FindStringIndex(ekor); k != nil {
			ekor = ekor[:k[0]]
		}
		if tgl, ok := parsePhraseDate(strings.Trim(ekor, " ,.:;!?"), nowWIB); ok {
			params["tanggal_lunas"] = tgl
			params["is_lunas"] = true
			if !sebutKirim {
				delete(params, "tanggal_kirim_baru")
			}
			return true
		}
	}
	if !sebutKirim {
		if t := getParamString(params, "tanggal_kirim_baru"); t != "" {
			if getParamString(params, "tanggal_lunas") == "" {
				params["tanggal_lunas"] = t
			}
			delete(params, "tanggal_kirim_baru")
		}
	} else if satuCatatan {
		// Tanggal yang disebut adalah tanggal kirim, bukan tanggal lunas.
		delete(params, "tanggal_lunas")
	}
	return false
}

// buangLunasLiar membuang tanggal lunas yang diisi Gemini padahal pengguna tidak membicarakan pelunasan PO ini.
func buangLunasLiar(aksi string, params map[string]interface{}, teks string, satuCatatan bool) {
	if lunas, _ := getParamBool(params, "is_lunas", "lunas"); aksi == "tulis_ubah_pesanan" && !lunas && (!satuCatatan || !reKataLunas.MatchString(teks)) {
		delete(params, "tanggal_lunas")
	}
}

// konteksPesananLunas memeriksa apakah draf/pratinjau PO yang sedang aktif memang tentang pelunasan.
func konteksPesananLunas(aksi string, d *DraftPayload, p *PendingWritePayload) bool {
	if d != nil && d.Aksi == aksi {
		lunas, _ := getParamBool(d.Params, "is_lunas", "lunas")
		return lunas
	}
	if p != nil && p.Aksi == aksi {
		lunas, _ := getParamBool(p.OriginalParams, "is_lunas", "lunas")
		return lunas
	}
	return false
}

func draftMenungguTanggalLunas(d *DraftPayload, aksi string) bool {
	return d != nil && d.Aksi == aksi && draftAwaitsField(d, "tanggal_lunas")
}

func labelLunas(lunas bool) string {
	if lunas {
		return "Lunas"
	}
	return "Belum Lunas"
}

// rincianBarangPesanan menulis tiap barang dari payload route: nama jumlah × harga = subtotal.
func rincianBarangPesanan(body map[string]interface{}) (baris []string, subtotal float64) {
	dets, _ := body["details"].([]interface{})
	for _, d := range dets {
		m, ok := d.(map[string]interface{})
		if !ok {
			continue
		}
		n, _ := m["banyak"].(float64)
		h, _ := m["harga_jual"].(float64)
		subtotal += n * h
		baris = append(baris, fmt.Sprintf("%s %s × %s = %s", getParamString(m, "nama_barang_bebas"), FormatAngka(n), FormatRupiah(h), FormatRupiah(n*h)))
	}
	return baris, subtotal
}

// ringkasPesananBaru menulis semua rincian PO baru di pratinjau massal dari payload yang akan dikirim.
func ringkasPesananBaru(body map[string]interface{}, prep WritePrepareResult) string {
	f := func(k string) float64 { v, _ := body[k].(float64); return v }
	lunas, _ := body["is_lunas"].(bool)
	barang, sub := rincianBarangPesanan(body)
	ambil := getParamString(body, "jenis_pengambilan")
	if toko := getParamString(prep.Meta, "nama_toko"); toko != "" && ambil == "MITRA" {
		ambil += " " + toko
	}
	s := fmt.Sprintf("Pesanan Baru %s (kirim %s)\n   • %s\n   • Subtotal: %s | Ongkir: %s | DP: %s | Voucher: %s\n   • Sisa Tagihan: %s\n   • Pengambilan: %s | Status: %s | Pembayaran: %s",
		getParamString(body, "nama_pemesan"), FormatTanggalIndo(getParamString(body, "tanggal_kirim")), strings.Join(barang, "\n   • "),
		FormatRupiah(sub), FormatRupiah(f("ongkir")), FormatRupiah(f("uang_muka")), FormatRupiah(f("total_voucher")),
		FormatRupiah(sub+f("ongkir")-f("uang_muka")-f("total_voucher")), ambil, getParamString(body, "status"), labelLunas(lunas))
	if f("uang_muka") > 0 && ReadKasSyncEnabled() {
		s += "\n   • " + catatanKasDPBaru
	}
	return s
}

const catatanKasDPBaru = "ℹ️ Kas DP dicatat hari ini."

// ringkasUbahPesanan memindahkan isi pratinjau tunggal (daftar perubahan) ke ringkasan massal.
func ringkasUbahPesanan(prep WritePrepareResult) string {
	nama := getParamString(prep.DraftParams, "nama_pemesan")
	var isi []string
	for i, l := range strings.Split(prep.PreviewText, "\n") {
		l = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "•"))
		if i > 0 && l != "" && !strings.HasPrefix(l, "Silakan klik") {
			isi = append(isi, l)
		}
	}
	return fmt.Sprintf("Ubah Pesanan %s (%s)\n   • %s", getParamString(prep.DraftParams, "no_nota"), nama, strings.Join(isi, "\n   • "))
}

// dampakKasPesanan memperkirakan kas dari PO persis seperti route: DP dan pelunasan sisa menyesuaikan
// baris kas yang sudah ada untuk nota itu.
func dampakKasPesanan(aksi string, body map[string]interface{}, prep WritePrepareResult, cache existingDataCache) (masuk, keluar float64) {
	if !cache.KasSyncOn {
		return 0, 0
	}
	f := func(k string) float64 { v, _ := body[k].(float64); return v }
	lunas, _ := body["is_lunas"].(bool)
	_, sub := rincianBarangPesanan(body)
	dp, sisa := f("uang_muka"), sub+f("ongkir")-f("uang_muka")-f("total_voucher")
	if !lunas || sisa < 0 {
		sisa = 0
	}
	if aksi == "tulis_buat_pesanan" {
		return dp + sisa, 0
	}
	dpLama, _ := getParamFloat(prep.Meta, "dp_lama")
	sisaLama, _ := getParamFloat(prep.Meta, "lunas_lama")
	if cache.HasSaldo {
		cari := func(awalan string) float64 {
			var id uint
			nominal := 0.0
			for _, k := range cache.KasList {
				if k.NoNotaRef == getParamString(body, "no_nota") && strings.HasPrefix(k.Keterangan, awalan) && (id == 0 || k.ID < id) {
					id, nominal = k.ID, k.Nominal
				}
			}
			return nominal
		}
		dpLama, sisaLama = cari("DP Pesanan"), cari("Pelunasan Sisa PO")
	}
	for _, s := range []float64{dp - dpLama, sisa - sisaLama} {
		if s > 0 {
			masuk += s
		} else {
			keluar -= s
		}
	}
	return masuk, keluar
}

func barisPertama(s string) string {
	return strings.SplitN(s, "\n", 2)[0]
}

// reHargaSatuanPratinjau mengambil harga satuan tiap barang dari pratinjau nota baru ("10 pcs × Rp 17.000 = ...").
var reHargaSatuanPratinjau = regexp.MustCompile(` pcs × (Rp [0-9.,]+) = `)
