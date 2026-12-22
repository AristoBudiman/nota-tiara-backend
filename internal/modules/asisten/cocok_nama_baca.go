package asisten

import (
	"sort"
	"strings"
	"unicode"
)

// Pencocokan nama KHUSUS aksi baca. Nama dicari dari kata asli pengguna; nama dari Gemini
// hanya petunjuk. MatchEntity (dipakai jalur catat) sengaja tidak diubah.

// KandidatNama adalah satu nama yang bisa dipilih pada pertanyaan baca.
type KandidatNama struct {
	ID       uint   `json:"id,omitempty"`
	Nama     string `json:"nama"`
	NamaKini string `json:"nama_kini,omitempty"` // diisi bila nama ini adalah nama lama toko yang sudah berganti
	Terhapus bool   `json:"terhapus,omitempty"`  // toko tidak ada lagi di daftar toko aktif
}

// Label adalah nama yang ditampilkan ke pengguna.
func (k KandidatNama) Label() string {
	if k.NamaKini != "" && !strings.EqualFold(k.NamaKini, k.Nama) {
		return k.Nama + " (sekarang " + k.NamaKini + ")"
	}
	if k.Terhapus {
		return k.Nama + " (toko sudah dihapus)"
	}
	return k.Nama
}

type hasilCocokNama struct {
	Cocok     []KandidatNama // kandidat terbaik
	Pasti     bool           // nama lengkap memang diucapkan (boleh lebih dari satu)
	Meragukan bool           // hanya cocok sebagian atau salah ketik: wajib dikonfirmasi
	Tersebut  bool           // pengguna memang menyebut sebuah nama
	Frasa     string         // kata pengguna yang dianggap nama
	Skor      float64
}

func himpunan(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

// kataBiasa tidak pernah dianggap sebagai bagian nama.
var kataBiasa = himpunan(`
a ada adalah agar aja akan aku anda apa apakah atau atas awal akhir bagaimana gimana bagi baik banding dibanding bandingkan
banyak terbanyak barang bahan baru terbaru batch bayar dibayar bawah belanja beli pembelian belum beberapa berapa berapaan berdasarkan bersih besar terbesar
bisa boleh bon buat buka bulan bulanan cek coba cukup daftar data dalam dan dapat dari daripada dengan di dia dina dong detail
diskon dulu export excel file gak ga nggak tidak ndak hari harian harga harganya hasil hingga hutang utang piutang iki ini iku itu
ingin iya ya yah jadi jangan jenis jual penjualan terjual jumlah juga kah kalau kalo kami kamu kapan kas kasih kategori kecil terkecil ke
keluar kemarin kemaren kenapa kepada khusus kira kirim dikirim pengiriman kita kok kondisi kunjungan kurang laba laku terlaku laporan laris terlaris
lagi lain lainnya lalu lama lebih lihat liat lunas dilunasi pelunasan mana maksud maksudnya masak masih masing masuk matang mau melihat menipis menit minggu mingguan minta
mohon mulai mutasi naik nah namun nilai nota nomor no nunggak nya oleh omzet omset opname pada paling pakai pcs pecah pekan pemesan pendapatan pengeluaran pemasukan per periode
perbandingan persen persentase pesan pesanan po prive produksi punya punyanya qty rangkuman rata rekap rendah retur returnya diretur riwayat rincian rugi riil rupiah rusak
saat saiki saja sama sampai sampe sd satu saya sebutkan sedang sejak sekarang selama selesai semua semuanya seluruh sering sesuai setiap setor siklus sisa stok status statusnya
sudah udah sudahkah supaya tagihan tahun taun tampilkan tampilin tanggal tgl tanpa terakhir terhadap terima terlalu tertinggi terendah tertunda terus teratas tiap tinggal tinggi tolong toko tokonya total transaksi tren
tunggakan turun untuk uang voucher vs waktu wib wingi wulan yaitu yang yg umur untung top urut urutkan ekuitas aset persediaan saldo analisis live kabar info informasi jurnal dapur catatan
dua duanya keduanya kedua ketiganya cabang tersebut kan sih deh nih loh lho kak min bot tiara pak bu mas mbak mbok
januari jan februari pebruari feb maret mar april apr mei juni jun juli jul agustus agt agu september sept sep oktober okt november nopember nov nop desember des
senin selasa rabu kamis jumat sabtu ahad pagi siang sore malam besok lusa kapankah mengapa siapa dimana mitra pabrik batal dibatalkan aktif nyetor bayarnya totalnya notanya
resep adonan komposit gudang alamat telepon telp kontak hubungi kg gram sak gr satuan minimum hampir habis pernah dilihat ditampilkan dicek carikan cari temukan tunjukkan perlihatkan`)

// kataLemah hanya memperkuat, tidak cukup sendirian untuk dianggap menyebut nama.
var kataLemahPerJenis = map[string]map[string]bool{
	"barang": himpunan("roti kue"),
	"bahan":  himpunan("roti kue"),
	"resep":  himpunan("roti kue"),
}

func tokenNama(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

func semuaAngka(s string) bool {
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return s != ""
}

// nilaiToken memberi skor kemiripan satu kata pengguna dengan satu kata nama.
func nilaiToken(u, n string) float64 {
	if u == n {
		return 1
	}
	if semuaAngka(u) || semuaAngka(n) {
		return 0
	}
	pu, pn := len([]rune(u)), len([]rune(n))
	if pu >= 4 && strings.HasPrefix(n, u) {
		return 0.9
	}
	// "adimasnya" -> "adimas"
	if pn >= 4 && strings.TrimSuffix(u, "nya") == n {
		return 1
	}
	if pu < 5 || pn < 5 {
		return 0
	}
	batas := 1
	if pu >= 8 && pn >= 8 {
		batas = 2
	}
	if levenshtein(u, n) <= batas {
		return 0.7
	}
	return 0
}

type posisiNama struct {
	awal, akhir int
	k           KandidatNama
}

func cariNamaLengkap(tu []string, kand []KandidatNama) []posisiNama {
	var out []posisiNama
	for _, k := range kand {
		tn := tokenNama(k.Nama)
		if len(tn) == 0 {
			continue
		}
		for i := 0; i+len(tn) <= len(tu); i++ {
			sama := true
			for j := range tn {
				if tu[i+j] != tn[j] {
					sama = false
					break
				}
			}
			if sama {
				out = append(out, posisiNama{i, i + len(tn), k})
				break
			}
		}
	}
	// Buang nama yang merupakan bagian dari nama lebih panjang di tempat yang sama
	// ("Tes Siklus" di dalam "Tes Siklus Dua").
	var bersih []posisiNama
	for i, a := range out {
		tertutup := false
		for j, b := range out {
			if i != j && b.awal <= a.awal && b.akhir >= a.akhir && (b.akhir-b.awal) > (a.akhir-a.awal) {
				tertutup = true
				break
			}
		}
		if !tertutup {
			bersih = append(bersih, a)
		}
	}
	sort.SliceStable(bersih, func(i, j int) bool { return bersih[i].awal < bersih[j].awal })
	return bersih
}

// cocokkanNama mencari nama yang disebut pengguna. kataLain berisi kata dari daftar nama jenis lain
// (mis. nama barang saat mencari toko) supaya tidak dikira bagian nama.
func cocokkanNama(ucapan, petunjuk string, kand []KandidatNama, jenis string, kataLain map[string]bool) hasilCocokNama {
	tu := tokenNama(ucapan)
	lemah := kataLemahPerJenis[jenis]

	// 1. Nama lengkap yang memang diucapkan langsung dipakai.
	if penuh := cariNamaLengkap(tu, kand); len(penuh) > 0 {
		h := hasilCocokNama{Tersebut: true, Pasti: true, Skor: 100}
		posisi := map[int]int{}
		for _, p := range penuh {
			h.Cocok = append(h.Cocok, p.k)
			posisi[p.awal]++
			if posisi[p.awal] > 1 {
				h.Pasti = false // dua entri bernama persis sama
			}
		}
		h.Frasa = strings.Join(tu[penuh[0].awal:penuh[0].akhir], " ")
		return h
	}

	// 2. Cocokkan per kata.
	skor := make([]float64, len(kand))
	kuat := make([]bool, len(kand))
	cocokDi := make([]map[int]bool, len(kand))
	for i := range kand {
		cocokDi[i] = map[int]bool{}
	}
	adaKuat := false
	for ui, u := range tu {
		if kataBiasa[u] || (semuaAngka(u) && jenis == "toko") {
			continue
		}
		nilai := make([]float64, len(kand))
		terbaik := 0.0
		for ki, k := range kand {
			for _, n := range tokenNama(k.Nama) {
				if n == "toko" {
					continue
				}
				if v := nilaiToken(u, n); v > nilai[ki] {
					nilai[ki] = v
				}
			}
			if nilai[ki] > terbaik {
				terbaik = nilai[ki]
			}
		}
		if terbaik == 0 || (terbaik < 0.9 && kataLain[u]) {
			continue
		}
		for ki := range kand {
			// Kata yang cocok persis di satu nama tidak ikut dicocokkan longgar ke nama lain.
			if nilai[ki] == 0 || (terbaik == 1 && nilai[ki] < 0.9) {
				continue
			}
			skor[ki] += nilai[ki]
			cocokDi[ki][ui] = true
			if nilai[ki] >= 0.9 {
				kuat[ki] = true
			}
		}
		if !lemah[u] && !semuaAngka(u) {
			adaKuat = true
		}
	}

	if !adaKuat {
		return namaTakCocok(tu, petunjuk, jenis, lemah, kataLain)
	}

	h := hasilCocokNama{Tersebut: true}
	for i := range kand {
		if skor[i] > h.Skor {
			h.Skor = skor[i]
		}
	}
	kena := map[int]bool{}
	adaYangKuat := false
	for i, k := range kand {
		if skor[i] > 0 && h.Skor-skor[i] < 0.25 {
			h.Cocok = append(h.Cocok, k)
			adaYangKuat = adaYangKuat || kuat[i]
			for ui := range cocokDi[i] {
				kena[ui] = true
			}
		}
	}
	// Kata asing yang menempel pada nama berarti pengguna menyebut nama lain ("adimas jaya").
	asing := func(i int) bool {
		if i < 0 || i >= len(tu) || kena[i] {
			return false
		}
		u := tu[i]
		return !kataBiasa[u] && !semuaAngka(u) && !kataLain[u] && len([]rune(u)) >= 3
	}
	var idx []int
	for ui := range kena {
		idx = append(idx, ui)
	}
	sort.Ints(idx)
	frasa := map[int]bool{}
	for _, ui := range idx {
		frasa[ui] = true
		for _, t := range []int{ui - 1, ui + 1} {
			if asing(t) {
				frasa[t] = true
				h.Meragukan = true
			}
		}
	}
	if !adaYangKuat {
		h.Meragukan = true
	}
	var kata []string
	for i, u := range tu {
		if frasa[i] {
			kata = append(kata, u)
		}
	}
	h.Frasa = strings.Join(kata, " ")
	return h
}

func namaTakCocok(tu []string, petunjuk, jenis string, lemah, kataLain map[string]bool) hasilCocokNama {
	// Kata petunjuk Gemini yang memang diucapkan pengguna, tetapi tidak ada di daftar.
	diucapkan := map[string]bool{}
	for _, u := range tu {
		diucapkan[u] = true
	}
	var kata []string
	hanyaLemah := false
	for _, p := range tokenNama(petunjuk) {
		if kataBiasa[p] || !diucapkan[p] {
			continue
		}
		if lemah[p] {
			hanyaLemah = true
			continue
		}
		kata = append(kata, p)
	}
	// "toko xyz": kata sesudah "toko" yang bukan kata biasa adalah nama toko.
	if len(kata) == 0 && jenis == "toko" {
		for i := 0; i+1 < len(tu); i++ {
			if tu[i] != "toko" {
				continue
			}
			for j := i + 1; j < len(tu) && !kataBiasa[tu[j]] && !semuaAngka(tu[j]) && !kataLain[tu[j]]; j++ {
				kata = append(kata, tu[j])
			}
			break
		}
	}
	if len(kata) > 0 {
		return hasilCocokNama{Tersebut: true, Frasa: strings.Join(kata, " ")}
	}
	if hanyaLemah {
		return hasilCocokNama{Frasa: "-"} // hanya kata umum seperti "roti": bukan nama
	}
	return hasilCocokNama{}
}

// namaTerdekat memberi maksimal 3 nama yang mirip untuk pesan "tidak ditemukan".
func namaTerdekat(frasa string, kand []KandidatNama) []KandidatNama {
	type n struct {
		k KandidatNama
		s float64
	}
	var semua []n
	tf := tokenNama(frasa)
	for _, k := range kand {
		best := 0.0
		for _, u := range tf {
			for _, t := range tokenNama(k.Nama) {
				maks := len([]rune(u))
				if l := len([]rune(t)); l > maks {
					maks = l
				}
				if t == "toko" || maks < 4 {
					continue
				}
				if s := 1 - float64(levenshtein(u, t))/float64(maks); s > best {
					best = s
				}
			}
		}
		if best >= 0.6 {
			semua = append(semua, n{k, best})
		}
	}
	sort.SliceStable(semua, func(i, j int) bool { return semua[i].s > semua[j].s })
	var out []KandidatNama
	for i := 0; i < len(semua) && i < 3; i++ {
		out = append(out, semua[i].k)
	}
	return out
}

func kataDariNama(daftar ...[]KandidatNama) map[string]bool {
	m := map[string]bool{}
	for _, d := range daftar {
		for _, k := range d {
			for _, t := range tokenNama(k.Nama) {
				m[t] = true
			}
		}
	}
	return m
}
