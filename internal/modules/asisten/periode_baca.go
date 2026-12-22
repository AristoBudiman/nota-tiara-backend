package asisten

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Perhitungan periode untuk aksi baca. Semua kata waktu dihitung di sini (WIB, minggu mulai Senin),
// bukan dipercayakan ke Gemini.

type itemWaktu struct {
	Awal, Akhir string
	Pos, Ujung  int
	Hari        bool // menunjuk satu hari
	Eksplisit   bool // tanggal kalender (bukan "hari ini", "bulan ini")
	Rentang     bool // rentang yang ditulis pengguna ("1-15 November")
}

const polaBulan = `(januari|january|jan|februari|pebruari|february|feb|maret|march|mar|april|apr|mei|may|juni|june|jun|juli|july|jul|agustus|august|agt|agu|aug|september|sept|sep|oktober|october|okt|oct|november|nopember|nov|nop|desember|december|des|dec)`
const polaTahun = `(?:\s+(20\d{2}|tahun\s+lalu|taun\s+lalu|taun\s+wingi|tahun\s+kemarin|tahun\s+ini))?`

var (
	reBuangWaktu = regexp.MustCompile(`(?i)\b(?:nt|po)/\S+|\bsisa\s+(?:roti\s+|layak\s+jual\s+)*kemarin\b|\b(?:per|tiap|setiap|se\s?tiap)\s+(?:hari|minggu|pekan|bulan|tahun|tanggal)\b|\b(?:lebih|kurang)\s+dari\s+\d+\s+(?:hari|minggu|pekan|bulan|tahun)\b|[<>]=?\s*\d+\s*(?:hari|minggu|bulan)\b|\b(?:umur|usia)\s+\d+\s+(?:hari|minggu|bulan)\b|\b(?:siklus\s+)?(?:kamis|jumat|sabtu)\s*(?:-|dan)?\s*(?:senin|selasa|rabu)\b|\bhari\s+aktif\b`)

	reWaktuIso      = regexp.MustCompile(`\b(20\d{2})-(\d{2})-(\d{2})\b`)
	reWaktuGaris    = regexp.MustCompile(`\b(\d{1,2})[/-](\d{1,2})[/-](20\d{2}|\d{2})\b`)
	reWaktuGaris2   = regexp.MustCompile(`\b(\d{1,2})/(\d{1,2})\b`)
	reWaktuRentang  = regexp.MustCompile(`(?i)\b(\d{1,2})\s*(?:-|–|sampai(?:\s+dengan)?|sampe|s/d|s\.d\.?|sd|hingga)\s*(?:tanggal\s+|tgl\s+)?(\d{1,2})\s+` + polaBulan + `\b` + polaTahun)
	reWaktuTgl      = regexp.MustCompile(`(?i)\b(\d{1,2})\s+` + polaBulan + `\b` + polaTahun)
	reWaktuBlnTgl   = regexp.MustCompile(`(?i)\b` + polaBulan + `\s+(?:tanggal|tgl\.?)\s+(\d{1,2})\b`)
	reWaktuAwalBln  = regexp.MustCompile(`(?i)\b(awal|akhir)\s+bulan(?:\s+(ini|lalu|kemarin))?\b`)
	reWaktuNTerakhr = regexp.MustCompile(`(?i)\b(\d{1,3}|se|satu|dua|tiga|empat|lima|enam|tujuh|sepuluh)\s*(hari|minggu|pekan|bulan)\s+(?:terakhir|belakangan|ke\s*belakang)\b`)
	reWaktuNLalu    = regexp.MustCompile(`(?i)\b(\d{1,3}|dua|tiga|empat|lima|enam|tujuh)\s+hari\s+(?:yang\s+)?(?:lalu|kemarin)\b`)
	reWaktuMinggu   = regexp.MustCompile(`(?i)\b(?:minggu|pekan)\s+(ini|iki|lalu|kemarin|kemaren|wingi|sebelumnya)\b`)
	reWaktuBulan    = regexp.MustCompile(`(?i)\b(?:bulan|wulan|sasi)\s+(ini|iki|lalu|kemarin|kemaren|wingi|sebelumnya)\b`)
	reWaktuTahun    = regexp.MustCompile(`(?i)\b(?:tahun|taun)\s+(ini|iki|lalu|kemarin|wingi|sebelumnya|20\d{2})\b`)
	reWaktuHariIni  = regexp.MustCompile(`(?i)\b(?:hari\s+ini|harini|saiki|dina\s+iki)\b`)
	reWaktuKemarin  = regexp.MustCompile(`(?i)\b(?:kemarin|kemaren|wingi)\b`)
	reWaktuBlnSaja  = regexp.MustCompile(`(?i)\b(?:bulan\s+)?` + polaBulan + `\b` + polaTahun)
	reWaktuTglSaja  = regexp.MustCompile(`(?i)\b(?:tanggal|tgl\.?)\s+(\d{1,2})\b`)

	reSambung    = regexp.MustCompile(`(?i)(?:\bsampai\b|\bsampe\b|\bhingga\b|\bs/d\b|\bs\.d|\bsd\b|^\s*[-–]\s*$)`)
	reMulaiDari  = regexp.MustCompile(`(?i)\b(?:mulai|dari|sejak|terhitung)\b`)
	reSejak      = regexp.MustCompile(`(?i)\b(?:mulai|sejak|terhitung)\b`)
	reBanding    = regexp.MustCompile(`(?i)\b(?:banding\w*|dibanding\w*|perbandingan|vs|versus|daripada|lawan)\b`)
	reNaikTurun  = regexp.MustCompile(`(?i)\b(?:naik|turun|selisih|beda\w*|perubahan|kenapa|mengapa|penyebab|merosot|meningkat|menurun)\b`)
	reSemuaWaktu = regexp.MustCompile(`(?i)\b(?:semua\s+(?:tanggal|periode|waktu|hari|bulan)|sepanjang\s+(?:waktu|masa)|selama\s+ini|dari\s+awal|sejak\s+awal|sejak\s+(?:buka|berdiri)|keseluruhan|seluruh\s+(?:periode|waktu|tanggal))\b`)
)

func angkaKata(s string) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return map[string]int{"se": 1, "satu": 1, "dua": 2, "tiga": 3, "empat": 4, "lima": 5, "enam": 6, "tujuh": 7, "sepuluh": 10}[strings.ToLower(s)]
}

func ymd(t time.Time) string { return formatYMD(t.Year(), int(t.Month()), t.Day()) }

func tanggalKe(s string) time.Time {
	y, m, d, _, _ := parseYMDLenient(s)
	return makeDateUTC(y, m, d)
}

// cariItemWaktu menemukan semua penyebutan waktu. now dipakai untuk kata relatif,
// acuan untuk menentukan tahun tanggal kalender tanpa tahun (tanggal terakhir yang <= acuan).
// Hasil kedua adalah teks dengan bagian waktu dikosongkan.
func cariItemWaktu(teks string, now, acuan time.Time) ([]itemWaktu, string) {
	t := []byte(reBuangWaktu.ReplaceAllStringFunc(strings.ToLower(teks), func(m string) string { return strings.Repeat(" ", len(m)) }))
	var items []itemWaktu
	hariIni := makeDateUTC(now.Year(), int(now.Month()), now.Day())

	ambil := func(re *regexp.Regexp, f func(g []string) (string, string, bool, bool, bool)) {
		for _, loc := range re.FindAllSubmatchIndex(t, -1) {
			g := make([]string, len(loc)/2)
			for i := range g {
				if loc[2*i] >= 0 {
					g[i] = string(t[loc[2*i]:loc[2*i+1]])
				}
			}
			awal, akhir, hari, eks, ok := f(g)
			if !ok {
				continue
			}
			items = append(items, itemWaktu{Awal: awal, Akhir: akhir, Pos: loc[0], Ujung: loc[1], Hari: hari, Eksplisit: eks})
			for i := loc[0]; i < loc[1]; i++ {
				t[i] = ' '
			}
		}
	}
	tahunDari := func(s string) int {
		s = strings.TrimSpace(s)
		if s == "" {
			return 0
		}
		if y, err := strconv.Atoi(s); err == nil {
			return y
		}
		return resolveExplicitRelYear(s, now)
	}
	satuHari := func(d, m int, thn string) (string, bool) {
		if m < 1 || m > 12 || d < 1 || d > 31 {
			return "", false
		}
		if y := tahunDari(thn); y > 0 {
			if !isValidCalendarDate(y, m, d) {
				return "", false
			}
			return formatYMD(y, m, d), true
		}
		if !isValidCalendarDate(2024, m, d) {
			return "", false
		}
		y, mm, dd := resolveSingleDate(m, d, true, acuan)
		return formatYMD(y, mm, dd), true
	}
	hari := func(d, m int, thn string) (string, string, bool, bool, bool) {
		s, ok := satuHari(d, m, thn)
		return s, s, true, true, ok
	}

	ambil(reWaktuIso, func(g []string) (string, string, bool, bool, bool) {
		return hari(angkaKata(g[3]), angkaKata(g[2]), g[1])
	})
	ambil(reWaktuGaris, func(g []string) (string, string, bool, bool, bool) {
		th := g[3]
		if len(th) == 2 {
			th = "20" + th
		}
		return hari(angkaKata(g[1]), angkaKata(g[2]), th)
	})
	ambil(reWaktuGaris2, func(g []string) (string, string, bool, bool, bool) {
		return hari(angkaKata(g[1]), angkaKata(g[2]), "")
	})
	ambil(reWaktuRentang, func(g []string) (string, string, bool, bool, bool) {
		m := monthNameToNum[g[3]]
		b, ok := satuHari(angkaKata(g[2]), m, g[4])
		if !ok {
			return "", "", false, false, false
		}
		y, _, _, _, _ := parseYMDLenient(b)
		a, ok := satuHari(angkaKata(g[1]), m, strconv.Itoa(y))
		return a, b, false, true, ok && a <= b
	})
	for i := range items {
		items[i].Rentang = items[i].Awal != items[i].Akhir
	}
	ambil(reWaktuTgl, func(g []string) (string, string, bool, bool, bool) {
		return hari(angkaKata(g[1]), monthNameToNum[g[2]], g[3])
	})
	ambil(reWaktuBlnTgl, func(g []string) (string, string, bool, bool, bool) {
		return hari(angkaKata(g[2]), monthNameToNum[g[1]], "")
	})
	ambil(reWaktuAwalBln, func(g []string) (string, string, bool, bool, bool) {
		b := makeDateUTC(hariIni.Year(), int(hariIni.Month()), 1)
		if g[2] == "lalu" || g[2] == "kemarin" {
			b = b.AddDate(0, -1, 0)
		}
		if g[1] == "akhir" {
			b = b.AddDate(0, 1, -1)
		}
		return ymd(b), ymd(b), true, true, true
	})
	ambil(reWaktuNTerakhr, func(g []string) (string, string, bool, bool, bool) {
		n := angkaKata(g[1])
		if n <= 0 {
			return "", "", false, false, false
		}
		var a time.Time
		switch g[2] {
		case "hari":
			a = hariIni.AddDate(0, 0, -(n - 1))
		case "bulan":
			a = hariIni.AddDate(0, -n, 1)
		default:
			a = hariIni.AddDate(0, 0, -(7*n - 1))
		}
		return ymd(a), ymd(hariIni), false, false, true
	})
	ambil(reWaktuNLalu, func(g []string) (string, string, bool, bool, bool) {
		d := ymd(hariIni.AddDate(0, 0, -angkaKata(g[1])))
		return d, d, true, false, true
	})
	kini := func(s string) bool { return s == "ini" || s == "iki" }
	ambil(reWaktuMinggu, func(g []string) (string, string, bool, bool, bool) {
		a, b := currentWeekRangeWIB(now)
		if !kini(g[1]) {
			senin := tanggalKe(a)
			a, b = ymd(senin.AddDate(0, 0, -7)), ymd(senin.AddDate(0, 0, -1))
		}
		return a, b, false, false, true
	})
	ambil(reWaktuBulan, func(g []string) (string, string, bool, bool, bool) {
		b := makeDateUTC(hariIni.Year(), int(hariIni.Month()), 1)
		if !kini(g[1]) {
			b = b.AddDate(0, -1, 0)
		}
		a, z := monthRangeForRead(b.Year(), int(b.Month()), now)
		return a, z, false, false, true
	})
	ambil(reWaktuHariIni, func(g []string) (string, string, bool, bool, bool) {
		return ymd(hariIni), ymd(hariIni), true, false, true
	})
	ambil(reWaktuBlnSaja, func(g []string) (string, string, bool, bool, bool) {
		m := monthNameToNum[g[1]]
		y := tahunDari(g[2])
		if y == 0 {
			y = resolveMonthYear(m, true, acuan)
		}
		a, b := monthRangeForRead(y, m, now)
		return a, b, false, true, true
	})
	ambil(reWaktuTahun, func(g []string) (string, string, bool, bool, bool) {
		y, err := strconv.Atoi(g[1])
		if err != nil {
			y = now.Year()
			if !kini(g[1]) {
				y--
			}
		}
		b := formatYMD(y, 12, 31)
		if y == now.Year() {
			b = ymd(hariIni)
		}
		return formatYMD(y, 1, 1), b, false, false, true
	})
	ambil(reWaktuKemarin, func(g []string) (string, string, bool, bool, bool) {
		d := ymd(hariIni.AddDate(0, 0, -1))
		return d, d, true, false, true
	})
	ambil(reWaktuTglSaja, func(g []string) (string, string, bool, bool, bool) {
		s, ok := hariKeDariAcuan(angkaKata(g[1]), acuan)
		return s, s, true, true, ok
	})
	sort.SliceStable(items, func(i, j int) bool { return items[i].Pos < items[j].Pos })
	return items, string(t)
}

// hariKeDariAcuan memberi tanggal terakhir (<= acuan) yang harinya = d.
func hariKeDariAcuan(d int, acuan time.Time) (string, bool) {
	if d < 1 || d > 31 {
		return "", false
	}
	b := makeDateUTC(acuan.Year(), int(acuan.Month()), 1)
	batas := makeDateUTC(acuan.Year(), int(acuan.Month()), acuan.Day())
	for i := 0; i < 3; i++ {
		if isValidCalendarDate(b.Year(), int(b.Month()), d) {
			c := makeDateUTC(b.Year(), int(b.Month()), d)
			if !c.After(batas) {
				return ymd(c), true
			}
		}
		b = b.AddDate(0, -1, 0)
	}
	return "", false
}

type hasilPeriode struct {
	OK                        bool
	Awal, Akhir               string
	BandingAwal, BandingAkhir string
	Disebut                   bool   // pengguna menyebut waktu apa pun
	Semua                     bool   // pengguna meminta semua tanggal
	SisaTeks                  string // teks tanpa bagian waktu
}

// uraikanPeriode menghitung periode dari kata-kata pengguna.
func uraikanPeriode(teks string, now time.Time) hasilPeriode {
	items, sisa := cariItemWaktu(teks, now, now)
	h := hasilPeriode{SisaTeks: sisa}
	if reSemuaWaktu.MatchString(sisa) {
		h.Disebut, h.Semua = true, true
		h.SisaTeks = reSemuaWaktu.ReplaceAllString(sisa, " ")
		if len(items) == 0 {
			return h
		}
		h.Semua = false
	}
	if len(items) == 0 {
		h.Disebut = analyzeUserDateText(sisa, now).HasAnyDateMention()
		return h
	}
	h.Disebut = true
	hariIni := ymd(now)
	switch len(items) {
	case 1:
		it := items[0]
		h.OK, h.Awal, h.Akhir = true, it.Awal, it.Akhir
		depan := sisa[:it.Pos]
		if len(depan) > 14 {
			depan = depan[len(depan)-14:]
		}
		terbuka := reSejak.MatchString(depan) || (it.Eksplisit && !it.Rentang && reMulaiDari.MatchString(depan))
		if terbuka && it.Awal <= hariIni {
			h.Akhir = hariIni
		}
	case 2:
		a, b := items[0], items[1]
		antara := sisa[a.Ujung:b.Pos]
		switch {
		case reSambung.MatchString(antara):
			awal, akhir := a.Awal, b.Akhir
			if awal > akhir { // "27 Desember sampai 3 Januari": mundurkan awal ke sebelum akhir
				ulang, _ := cariItemWaktu(teks, now, tanggalKe(akhir))
				if len(ulang) == 2 {
					awal = ulang[0].Awal
				}
			}
			if awal <= akhir {
				h.OK, h.Awal, h.Akhir = true, awal, akhir
			}
		case reBanding.MatchString(sisa):
			h.OK = true
			h.Awal, h.Akhir, h.BandingAwal, h.BandingAkhir = a.Awal, a.Akhir, b.Awal, b.Akhir
		}
	}
	return h
}

// periodeSebelumnya memberi periode pembanding tepat sebelum periode utama.
func periodeSebelumnya(awal, akhir string) (string, string) {
	a, b := tanggalKe(awal), tanggalKe(akhir)
	if a.Day() == 1 && a.Year() == b.Year() && a.Month() == b.Month() {
		p := a.AddDate(0, -1, 0)
		return ymd(p), ymd(a.AddDate(0, 0, -1))
	}
	return computePreviousSameDurationPeriod(awal, akhir)
}

// FormatRentangPenuh menulis rentang dengan nama bulan penuh: "27 November - 22 Desember 2026".
func FormatRentangPenuh(awal, akhir string) string {
	y1, m1, d1, _, ok1 := parseYMDLenient(awal)
	y2, m2, d2, _, ok2 := parseYMDLenient(akhir)
	if !ok1 || !ok2 {
		return FormatPeriodeIndo(awal, akhir)
	}
	if awal == akhir {
		return fmt.Sprintf("%d %s %d", d2, namaBulanPenuh[m2], y2)
	}
	if y1 != y2 {
		return fmt.Sprintf("%d %s %d - %d %s %d", d1, namaBulanPenuh[m1], y1, d2, namaBulanPenuh[m2], y2)
	}
	return fmt.Sprintf("%d %s - %d %s %d", d1, namaBulanPenuh[m1], d2, namaBulanPenuh[m2], y2)
}

func tanggalPenuh(s string) string { return FormatRentangPenuh(s, s) }

// ============================================================================
// TANGGAL MULAI PRIVE
// ============================================================================

var (
	reKataPrive = regexp.MustCompile(`(?i)\b(?:prive|laba\s+(?:rugi\s+)?(?:riil|real)|laba\s+rugi|laba|pertumbuhan)\b`)
	reTanpaPrv  = regexp.MustCompile(`(?i)\b(?:tanpa|tidak\s+pakai|ga\s+pakai|gak\s+pakai|nggak\s+pakai|tidak\s+usah|ga\s+usah|gak\s+usah|nggak\s+usah)\s+prive\b`)
	reAsetBersh = regexp.MustCompile(`(?i)\b(?:aset|kekayaan|modal)\s+bersih(?:nya)?\b`)
	reAsetUmum  = regexp.MustCompile(`(?i)\b(?:aset|analisis|analisa)\b`)
	reSatuAngka = regexp.MustCompile(`(?i)\b(?:ekuitas\w*|piutang\w*|hutang\w*|utang\w*|persediaan\w*|modal\w*|saldo|kas)\b`)
)

type hasilPrive struct {
	Mulai     string // tanggal mulai yang benar-benar disebut pengguna
	Analisis  string // tanggal analisis yang disebut pengguna (kosong = hari ini)
	Tawaran   string // tanggal yang disebut tetapi maksudnya belum pasti
	Tanpa     bool
	Murni     bool // yang ditanya memang prive / laba riil / pertumbuhan
	SatuAngka bool
}

// uraikanPrive memisahkan tanggal analisis dari tanggal mulai prive.
func uraikanPrive(ucapan string, now time.Time) hasilPrive {
	l := strings.ToLower(ucapan)
	h := hasilPrive{Tanpa: reTanpaPrv.MatchString(l)}
	if h.Tanpa {
		l = reTanpaPrv.ReplaceAllStringFunc(l, func(m string) string { return strings.Repeat(" ", len(m)) })
	}
	h.Murni = reKataPrive.MatchString(l) && !reAsetUmum.MatchString(reAsetBersh.ReplaceAllString(l, " "))
	tanpaBersih := reAsetBersh.ReplaceAllString(l, " ekuitas ")
	h.SatuAngka = !reKataPrive.MatchString(l) && reSatuAngka.MatchString(tanpaBersih) && !reAsetUmum.MatchString(tanpaBersih)

	depan, belakang := l, ""
	if loc := reKataPrive.FindStringIndex(l); loc != nil {
		depan, belakang = l[:loc[0]], l[loc[1]:]
	}
	itDepan, sisaDepan := cariItemWaktu(depan, now, now)
	itBelakang, sisaBelakang := cariItemWaktu(belakang, now, now)

	mulai := itemWaktu{}
	adaMulai, dariBelakang := false, false
	switch {
	case len(itBelakang) == 1 && itBelakang[0].Rentang:
		mulai, adaMulai, dariBelakang = itBelakang[0], true, true
		h.Analisis = itBelakang[0].Akhir
	case len(itBelakang) >= 2 && itBelakang[0].Hari && reSambung.MatchString(sisaBelakang[itBelakang[0].Ujung:itBelakang[1].Pos]):
		mulai, adaMulai, dariBelakang = itBelakang[0], true, true
		h.Analisis = itBelakang[1].Akhir
	case len(itBelakang) >= 1 && itBelakang[0].Hari && reMulaiDari.MatchString(sisaBelakang[:itBelakang[0].Pos]):
		mulai, adaMulai, dariBelakang = itBelakang[0], true, true
		if len(itBelakang) > 1 {
			h.Analisis = itBelakang[1].Akhir
		}
	case len(itBelakang) >= 1 && itBelakang[0].Hari && itBelakang[0].Eksplisit && len(itDepan) > 0:
		mulai, adaMulai, dariBelakang = itBelakang[0], true, true // "aset hari ini, prive 27 November"
	case len(itBelakang) >= 1 && itBelakang[0].Hari && itBelakang[0].Eksplisit:
		h.Tawaran = itBelakang[0].Awal
	case len(itBelakang) >= 1 && reMulaiDari.MatchString(sisaBelakang[:itBelakang[0].Pos]):
		h.Tawaran = itBelakang[0].Awal // "prive sejak bulan lalu": tanggal pastinya tetap ditanya
	case len(itBelakang) >= 1 && len(itDepan) == 0:
		h.Analisis = itBelakang[0].Akhir
	}
	if len(itDepan) > 0 {
		a := itDepan[0]
		switch {
		case !adaMulai && a.Rentang:
			mulai, adaMulai = a, true
			h.Analisis = a.Akhir
		case !adaMulai && len(itDepan) >= 2 && a.Hari && reSambung.MatchString(sisaDepan[a.Ujung:itDepan[1].Pos]):
			mulai, adaMulai = a, true
			h.Analisis = itDepan[1].Akhir
		case !adaMulai && a.Hari && a.Eksplisit && reMulaiDari.MatchString(sisaDepan[:a.Pos]):
			mulai, adaMulai = a, true
			if len(itDepan) > 1 {
				h.Analisis = itDepan[1].Akhir
			}
		default:
			h.Analisis = itDepan[len(itDepan)-1].Akhir
		}
	}
	if adaMulai {
		h.Mulai = mulai.Awal
		batas := h.Analisis
		if batas == "" {
			batas = ymd(now)
		}
		if h.Mulai > batas { // tahun tidak disebut: pakai yang terakhir sebelum tanggal analisis
			teks := depan
			if dariBelakang {
				teks = belakang
			}
			if ulang, _ := cariItemWaktu(teks, now, tanggalKe(batas)); len(ulang) > 0 && ulang[0].Awal <= batas {
				h.Mulai = ulang[0].Awal
			}
		}
	}
	return h
}
