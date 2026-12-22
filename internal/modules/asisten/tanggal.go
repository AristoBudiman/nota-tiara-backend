package asisten

import (
	"backend/internal/shared"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// AllDateParamFields adalah daftar seluruh field tanggal pada seluruh aksi di registry.
var AllDateParamFields = []string{
	"tanggal",
	"tanggal_kirim",
	"tanggal_kirim_baru",
	"tanggal_lunas",
	"date",
	"bulan",
	"start",
	"end",
	"start_date",
	"end_date",
	"acc_start_date",
}

var namaBulanPenuh = []string{
	"", "Januari", "Februari", "Maret", "April", "Mei", "Juni",
	"Juli", "Agustus", "September", "Oktober", "November", "Desember",
}

var monthNameToNum = map[string]int{
	"januari": 1, "jan": 1, "january": 1,
	"februari": 2, "feb": 2, "pebruari": 2, "february": 2,
	"maret": 3, "mar": 3, "march": 3,
	"april": 4, "apr": 4,
	"mei": 5, "may": 5,
	"juni": 6, "jun": 6, "june": 6,
	"juli": 7, "jul": 7, "july": 7,
	"agustus": 8, "agu": 8, "agt": 8, "august": 8, "aug": 8,
	"september": 9, "sep": 9, "sept": 9,
	"oktober": 10, "okt": 10, "october": 10, "oct": 10,
	"november": 11, "nov": 11, "nopember": 11, "nop": 11,
	"desember": 12, "des": 12, "december": 12, "dec": 12,
}

// nowWIBFunc memungkinkan unit test menetapkan waktu WIB tetap (misal 22 Des 2026 & 5 Jan 2027).
var nowWIBFunc = func() time.Time {
	return shared.Wib()
}

func NowWIB() time.Time {
	return nowWIBFunc()
}

func SetNowWIBForTest(fn func() time.Time) {
	if fn == nil {
		nowWIBFunc = func() time.Time { return shared.Wib() }
		return
	}
	nowWIBFunc = fn
}

func isLeapYear(y int) bool {
	return (y%4 == 0 && y%100 != 0) || (y%400 == 0)
}

func daysInMonth(year, month int) int {
	if month < 1 || month > 12 {
		return 30
	}
	return time.Date(year, time.Month(month)+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

func isValidCalendarDate(y, m, d int) bool {
	if y < 1900 || y > 2200 || m < 1 || m > 12 || d < 1 {
		return false
	}
	return d <= daysInMonth(y, m)
}

func makeDateUTC(y, m, d int) time.Time {
	return time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
}

func formatYMD(y, m, d int) string {
	return fmt.Sprintf("%04d-%02d-%02d", y, m, d)
}

// parseYMDLenient mem-parsing YYYY-MM-DD (atau YYYY-MM) secara numerik,
// termasuk tanggal 29 Februari pada tahun non-kabisat (misal "2026-02-29") agar bisa diselesaikan ke tahun kabisat yang tepat.
func parseYMDLenient(s string) (y, m, d int, hasDay bool, ok bool) {
	s = strings.TrimSpace(s)
	if len(s) >= 10 && s[4] == '-' && s[7] == '-' {
		yi, e1 := strconv.Atoi(s[0:4])
		mi, e2 := strconv.Atoi(s[5:7])
		di, e3 := strconv.Atoi(s[8:10])
		if e1 == nil && e2 == nil && e3 == nil && mi >= 1 && mi <= 12 && di >= 1 && di <= 31 {
			return yi, mi, di, true, true
		}
	}
	if len(s) == 7 && s[4] == '-' {
		yi, e1 := strconv.Atoi(s[0:4])
		mi, e2 := strconv.Atoi(s[5:7])
		if e1 == nil && e2 == nil && mi >= 1 && mi <= 12 {
			return yi, mi, 0, false, true
		}
	}
	return 0, 0, 0, false, false
}

var (
	reExplicitYear4    = regexp.MustCompile(`\b(19\d{2}|20\d{2})\b`)
	reExplicitRelYear  = regexp.MustCompile(`(?i)\b(tahun\s+lalu|taun\s+lalu|thn\s+lalu|tahun\s+kemarin|taun\s+wingi|tahun\s+wingi|tahun\s+sebelumnya|tahun\s+depan|taun\s+ngarep|thn\s+depan|tahun\s+besok|tahun\s+ini|taun\s+iki|thn\s+ini|tahun\s+sekarang)\b`)
	reRelativeDayWeek  = regexp.MustCompile(`(?i)\b(hari\s+ini|saiki|dina\s+iki|kemarin|kemaren|wingi|besok|sesuk|lusa|minggu\s+lalu|minggu\s+kemarin|pekan\s+lalu|minggu\s+ini|pekan\s+ini|minggu\s+depan|senin|selasa|rabu|kamis|jumat|jum'at|sabtu|ahad)\b`)
	reRelativeMonth    = regexp.MustCompile(`(?i)\b(bulan\s+lalu|bulan\s+kemarin|wulan\s+wingi|bulan\s+ini|wulan\s+iki|bulan\s+depan|wulan\s+ngarep)\b`)
	reRelativeCount    = regexp.MustCompile(`(?i)\b\d+\s+(hari|minggu|pekan|bulan)\s+(lalu|kemarin|lagi|ke\s+depan)\b`)
	reMonthWord        = regexp.MustCompile(`(?i)\b(januari|january|jan|februari|pebruari|february|feb|maret|march|mar|april|apr|mei|may|juni|june|jun|juli|july|jul|agustus|august|agt|agu|aug|september|sept|sep|oktober|october|okt|oct|november|nopember|nov|nop|desember|december|des|dec)\b`)
	reDayBeforeMonth   = regexp.MustCompile(`(?i)\b([0-3]?\d)\s+(januari|january|jan|februari|pebruari|february|feb|maret|march|mar|april|apr|mei|may|juni|june|jun|juli|july|jul|agustus|august|agt|agu|aug|september|sept|sep|oktober|october|okt|oct|november|nopember|nov|nop|desember|december|des|dec)\b`)
	reMonthThenTglDay  = regexp.MustCompile(`(?i)\b(januari|january|jan|februari|pebruari|february|feb|maret|march|mar|april|apr|mei|may|juni|june|jun|juli|july|jul|agustus|august|agt|agu|aug|september|sept|sep|oktober|october|okt|oct|november|nopember|nov|nop|desember|december|des|dec)\s+(?:tanggal|tgl\.?)\s+([0-3]?\d)\b`)
	reMonthThenBareDay = regexp.MustCompile(`(?i)\b(januari|january|jan|februari|pebruari|february|feb|maret|march|mar|april|apr|mei|may|juni|june|jun|juli|july|jul|agustus|august|agt|agu|aug|september|sept|sep|oktober|october|okt|oct|november|nopember|nov|nop|desember|december|des|dec)\s+([0-3]?\d)(?:\s+(pcs|sak|kg|gr|gram|ribu|rb|jt|juta|batch|dus|box|pack|lmbr|lembar|butir|buah))?\b`)
	reNumericDate      = regexp.MustCompile(`\b(\d{4}-\d{2}-\d{2}|\d{1,2}[/-]\d{1,2}(?:[/-]\d{2,4})?)\b`)
	reTglNumber        = regexp.MustCompile(`(?i)\b(?:tanggal|tgl\.?)\s+([0-3]?\d)\b`)
	reMingguBare       = regexp.MustCompile(`(?i)\bminggu\b`)
	reSisaKemarinNoun  = regexp.MustCompile(`(?i)\bsisa\s+(?:roti\s+)?kemarin\b`)
)

type textDateSignals struct {
	HasExplicitYear     bool
	ExplicitYears       []int
	HasExplicitRelYear  bool
	HasRelativeDayWeek  bool
	HasRelativeMonth    bool
	RelativeMonthOffset int // -1 lalu, 0 ini, +1 depan
	HasDayMentioned     bool
	MentionedMonths     []int
	MentionedDayMonths  [][2]int // (month, day)
	IsMonthOnly         bool
	OnlyMonth           int
}

func analyzeUserDateText(text string, nowWIB time.Time) textDateSignals {
	var sig textDateSignals
	t := strings.TrimSpace(text)
	if t == "" {
		return sig
	}

	// Tahun eksplisit (4 digit)
	for _, m := range reExplicitYear4.FindAllStringSubmatch(t, -1) {
		if y, err := strconv.Atoi(m[1]); err == nil {
			sig.HasExplicitYear = true
			sig.ExplicitYears = append(sig.ExplicitYears, y)
		}
	}
	if reExplicitRelYear.MatchString(t) {
		sig.HasExplicitRelYear = true
	}

	// Kata waktu relatif hari/pekan/nama hari (abaikan frasa domain "sisa kemarin" yang merupakan nama fitur)
	tForRel := reSisaKemarinNoun.ReplaceAllString(t, " ")
	if reRelativeDayWeek.MatchString(tForRel) || reRelativeCount.MatchString(tForRel) {
		sig.HasRelativeDayWeek = true
		sig.HasDayMentioned = true
	}
	// Khusus kata "minggu" sendiri sebagai nama hari (misal "minggu lalu" sudah tertangkap di atas, "hari minggu" juga)
	if reMingguBare.MatchString(tForRel) && !reRelativeCount.MatchString(tForRel) {
		sig.HasRelativeDayWeek = true
		sig.HasDayMentioned = true
	}

	// Bulan relatif ("bulan lalu", "bulan ini", "bulan depan")
	if m := reRelativeMonth.FindStringSubmatch(t); len(m) >= 2 {
		sig.HasRelativeMonth = true
		ml := strings.ToLower(m[1])
		switch {
		case strings.Contains(ml, "lalu") || strings.Contains(ml, "kemarin") || strings.Contains(ml, "wingi"):
			sig.RelativeMonthOffset = -1
		case strings.Contains(ml, "depan") || strings.Contains(ml, "ngarep"):
			sig.RelativeMonthOffset = 1
		default:
			sig.RelativeMonthOffset = 0
		}
	}

	// Daftar bulan yang disebut di teks
	for _, m := range reMonthWord.FindAllStringSubmatch(t, -1) {
		if num, ok := monthNameToNum[strings.ToLower(m[1])]; ok {
			sig.MentionedMonths = append(sig.MentionedMonths, num)
		}
	}

	// Cek apakah ada hari spesifik
	if reNumericDate.MatchString(t) || reTglNumber.MatchString(t) {
		sig.HasDayMentioned = true
	}
	for _, m := range reDayBeforeMonth.FindAllStringSubmatch(t, -1) {
		d, err := strconv.Atoi(m[1])
		mon := monthNameToNum[strings.ToLower(m[2])]
		if err == nil && d >= 1 && d <= 31 && mon >= 1 {
			sig.HasDayMentioned = true
			sig.MentionedDayMonths = append(sig.MentionedDayMonths, [2]int{mon, d})
		}
	}
	for _, m := range reMonthThenTglDay.FindAllStringSubmatch(t, -1) {
		mon := monthNameToNum[strings.ToLower(m[1])]
		d, err := strconv.Atoi(m[2])
		if err == nil && d >= 1 && d <= 31 && mon >= 1 {
			sig.HasDayMentioned = true
			sig.MentionedDayMonths = append(sig.MentionedDayMonths, [2]int{mon, d})
		}
	}
	for _, m := range reMonthThenBareDay.FindAllStringSubmatch(t, -1) {
		// Abaikan jika angka diikuti satuan barang/nominal (misal "november 10 pcs" atau "november 50 ribu")
		if m[3] != "" {
			continue
		}
		mon := monthNameToNum[strings.ToLower(m[1])]
		d, err := strconv.Atoi(m[2])
		if err == nil && d >= 1 && d <= 31 && mon >= 1 {
			sig.HasDayMentioned = true
			sig.MentionedDayMonths = append(sig.MentionedDayMonths, [2]int{mon, d})
		}
	}

	// Deteksi hanya menyebut bulan (tanpa hari spesifik)
	if !sig.HasDayMentioned {
		if len(sig.MentionedMonths) == 1 {
			sig.IsMonthOnly = true
			sig.OnlyMonth = sig.MentionedMonths[0]
		} else if len(sig.MentionedMonths) == 0 && sig.HasRelativeMonth {
			ref := time.Date(nowWIB.Year(), nowWIB.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, sig.RelativeMonthOffset, 0)
			sig.IsMonthOnly = true
			sig.OnlyMonth = int(ref.Month())
		}
	}

	return sig
}

func (s textDateSignals) HasAnyDateMention() bool {
	return s.HasExplicitYear || s.HasExplicitRelYear || s.HasRelativeDayWeek ||
		s.HasRelativeMonth || s.HasDayMentioned || len(s.MentionedMonths) > 0
}

func resolveExplicitRelYear(userText string, nowWIB time.Time) int {
	l := strings.ToLower(userText)
	switch {
	case strings.Contains(l, "lalu") || strings.Contains(l, "kemarin") || strings.Contains(l, "wingi") || strings.Contains(l, "sebelum"):
		return nowWIB.Year() - 1
	case strings.Contains(l, "depan") || strings.Contains(l, "ngarep") || strings.Contains(l, "besok"):
		return nowWIB.Year() + 1
	default:
		return nowWIB.Year()
	}
}

// resolveMonthYear menentukan tahun untuk bulan M (1..12) ketika tahun tidak disebut eksplisit.
func resolveMonthYear(month int, isRead bool, nowWIB time.Time) int {
	todayY := nowWIB.Year()
	todayM := int(nowWIB.Month())
	if isRead {
		if month <= todayM {
			return todayY
		}
		return todayY - 1
	}
	// Aksi tulis: tahun yang paling dekat dengan hari ini (pakai titik tengah bulan / tanggal 15)
	today := makeDateUTC(todayY, todayM, nowWIB.Day())
	bestY := todayY
	bestDiff := time.Duration(math.MaxInt64)
	for y := todayY - 1; y <= todayY+1; y++ {
		mid := makeDateUTC(y, month, 15)
		diff := mid.Sub(today)
		if diff < 0 {
			diff = -diff
		}
		if diff < bestDiff {
			bestDiff = diff
			bestY = y
		}
	}
	return bestY
}

// resolveSingleDate menentukan tanggal (y, m, d) yang valid sesuai aturan baca/tulis ketika tahun tidak disebut.
func resolveSingleDate(m, d int, isRead bool, nowWIB time.Time) (int, int, int) {
	today := makeDateUTC(nowWIB.Year(), int(nowWIB.Month()), nowWIB.Day())

	if isRead {
		for y := today.Year(); y >= today.Year()-8; y-- {
			if !isValidCalendarDate(y, m, d) {
				continue
			}
			cand := makeDateUTC(y, m, d)
			if !cand.After(today) {
				return y, m, d
			}
		}
		return today.Year(), m, minInt(d, daysInMonth(today.Year(), m))
	}

	// Aksi tulis: tahun yang paling dekat dengan hari ini (tangani 29 Februari pada rentang +-4 tahun)
	bestY := today.Year()
	bestDiff := time.Duration(math.MaxInt64)
	found := false
	for y := today.Year() - 4; y <= today.Year()+4; y++ {
		if !isValidCalendarDate(y, m, d) {
			continue
		}
		cand := makeDateUTC(y, m, d)
		diff := cand.Sub(today)
		if diff < 0 {
			diff = -diff
		}
		if !found || diff < bestDiff {
			bestDiff = diff
			bestY = y
			found = true
		}
	}
	if found {
		return bestY, m, d
	}
	return today.Year(), m, minInt(d, daysInMonth(today.Year(), m))
}

// resolveDateRange menggeser awal dan akhir rentang BERSAMA sehingga tetap berpasangan
// (termasuk yang melewati pergantian tahun dan 29 Februari).
func resolveDateRange(sY, sM, sD, eY, eM, eD int, isRead bool, nowWIB time.Time, endIsMonthEnd bool) (string, string) {
	today := makeDateUTC(nowWIB.Year(), int(nowWIB.Month()), nowWIB.Day())

	yearSpan := 0
	if eM < sM || (eM == sM && eD < sD) {
		yearSpan = 1
	} else if eY > sY {
		yearSpan = eY - sY
	}

	if isRead {
		// Cari tahun awal terbesar yang valid untuk kedua ujung sehingga start <= today
		for baseY := today.Year(); baseY >= today.Year()-8; baseY-- {
			endY := baseY + yearSpan
			curED := eD
			if endIsMonthEnd {
				curED = daysInMonth(endY, eM)
			}
			if !isValidCalendarDate(baseY, sM, sD) || !isValidCalendarDate(endY, eM, curED) {
				continue
			}
			startT := makeDateUTC(baseY, sM, sD)
			if !startT.After(today) {
				return formatYMD(baseY, sM, sD), formatYMD(endY, eM, curED)
			}
		}
	} else {
		bestBaseY := today.Year()
		bestDiff := time.Duration(math.MaxInt64)
		found := false
		for baseY := today.Year() - 4; baseY <= today.Year()+4; baseY++ {
			endY := baseY + yearSpan
			curED := eD
			if endIsMonthEnd {
				curED = daysInMonth(endY, eM)
			}
			if !isValidCalendarDate(baseY, sM, sD) || !isValidCalendarDate(endY, eM, curED) {
				continue
			}
			startT := makeDateUTC(baseY, sM, sD)
			diff := startT.Sub(today)
			if diff < 0 {
				diff = -diff
			}
			if !found || diff < bestDiff {
				bestDiff = diff
				bestBaseY = baseY
				found = true
			}
		}
		if found {
			endY := bestBaseY + yearSpan
			curED := eD
			if endIsMonthEnd {
				curED = daysInMonth(endY, eM)
			}
			return formatYMD(bestBaseY, sM, sD), formatYMD(endY, eM, curED)
		}
	}

	// Fallback aman
	sClamp := minInt(sD, daysInMonth(sY, sM))
	eClamp := minInt(eD, daysInMonth(eY, eM))
	return formatYMD(sY, sM, sClamp), formatYMD(eY, eM, eClamp)
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func monthRangeForRead(year, month int, nowWIB time.Time) (string, string) {
	first := formatYMD(year, month, 1)
	lastDay := daysInMonth(year, month)
	if year == nowWIB.Year() && month == int(nowWIB.Month()) && nowWIB.Day() < lastDay {
		lastDay = nowWIB.Day()
	}
	last := formatYMD(year, month, lastDay)
	return first, last
}

// pickPrimaryWriteDateField menentukan field tanggal utama untuk suatu aksi tulis berdasarkan params & ParamSchema.
func pickPrimaryWriteDateField(aksiDef AksiDef, params map[string]interface{}) string {
	if getParamString(params, "tanggal_kirim_baru") != "" {
		return "tanggal_kirim_baru"
	}
	if getParamString(params, "tanggal_lunas") != "" {
		return "tanggal_lunas"
	}
	// Jika pengguna sedang mengisi tanggal_lunas (is_lunas=true pada ubah nota/pembelian)
	if v, ok := getParamBool(params, "is_lunas", "lunas"); ok && v &&
		(aksiDef.Nama == "tulis_ubah_nota" || aksiDef.Nama == "tulis_ubah_status_pembelian" || aksiDef.Nama == "tulis_ubah_pesanan") {
		return "tanggal_lunas"
	}
	if strings.Contains(aksiDef.ParamSchema, `"tanggal_kirim"`) {
		return "tanggal_kirim"
	}
	if strings.Contains(aksiDef.ParamSchema, `"bulan"`) {
		return "bulan"
	}
	if strings.Contains(aksiDef.ParamSchema, `"tanggal"`) {
		return "tanggal"
	}
	return "tanggal"
}

type DateNormalizeResult struct {
	Params         map[string]interface{}
	MonthOnlyWrite bool
	MonthOnlyYear  int
	MonthOnlyMonth int
	MonthOnlyLabel string
	MonthOnlyField string
	ClearedFields  []string
}

// onDateNormalizedForTest adalah hook opsional khusus unit test untuk memverifikasi
// bahwa setiap aksi bertanggal di registry benar-benar melewati fungsi pusat ini.
var onDateNormalizedForTest func(aksi string, res DateNormalizeResult)

func SetOnDateNormalizedForTest(fn func(aksi string, res DateNormalizeResult)) {
	onDateNormalizedForTest = fn
}

func emitDateNormHook(aksi string, res DateNormalizeResult) DateNormalizeResult {
	if onDateNormalizedForTest != nil {
		onDateNormalizedForTest(aksi, res)
	}
	return res
}

// NormalizeActionDates adalah SATU fungsi pusat untuk menormalisasi seluruh field tanggal
// (tanggal, tanggal_kirim, tanggal_kirim_baru, tanggal_lunas, date, bulan, start, end, start_date, end_date, acc_start_date)
// pada SEMUA aksi baca dan tulis. Dipanggil di satu tempat di asisten.go sebelum penggabungan draf/pratinjau dan sebelum handler mana pun.
func NormalizeActionDates(aksiDef AksiDef, rawParams map[string]interface{}, userText string, nowWIB time.Time) DateNormalizeResult {
	return NormalizeActionDatesWithContext(aksiDef, rawParams, userText, nowWIB, nil)
}

// NormalizeActionDatesWithContext sama seperti NormalizeActionDates, namun juga melindungi
// tanggal yang berasal dari draf/pratinjau lama agar tidak pernah diubah ketika pengguna tidak menyebut tanggal baru.
func NormalizeActionDatesWithContext(aksiDef AksiDef, rawParams map[string]interface{}, userText string, nowWIB time.Time, oldCtxParams map[string]interface{}) DateNormalizeResult {
	params := cloneParams(rawParams)
	res := DateNormalizeResult{Params: params}
	isRead := aksiDef.Jenis == "baca"

	sig := analyzeUserDateText(userText, nowWIB)

	// Lindungi tanggal yang berasal dari draf/pratinjau lama:
	// Jika pengguna tidak menyebut tanggal/bulan sama sekali di pesan baru, field tanggal yang sama persis dengan konteks lama tidak diubah.
	preserved := map[string]bool{}
	if oldCtxParams != nil && !sig.HasAnyDateMention() {
		for _, f := range AllDateParamFields {
			v := getParamString(params, f)
			if v != "" && getParamString(oldCtxParams, f) == v {
				preserved[f] = true
			}
		}
		if len(preserved) > 0 {
			// Semua tanggal yang ada berasal dari draf/pratinjau lama
			allPreserved := true
			for _, f := range AllDateParamFields {
				if getParamString(params, f) != "" && !preserved[f] {
					allPreserved = false
					break
				}
			}
			if allPreserved {
				return emitDateNormHook(aksiDef.Nama, res)
			}
		}
	}

	// Deteksi apakah ada field tanggal yang nilainya YYYY-MM (tanpa hari)
	ymOnlyField := ""
	ymOnlyY, ymOnlyM := 0, 0
	for _, f := range AllDateParamFields {
		if preserved[f] {
			continue
		}
		if raw := getParamString(params, f); raw != "" {
			if y, m, _, hasDay, ok := parseYMDLenient(raw); ok && !hasDay {
				ymOnlyField = f
				ymOnlyY, ymOnlyM = y, m
				break
			}
		}
	}

	isMonthOnly := sig.IsMonthOnly || (ymOnlyField != "" && !sig.HasDayMentioned)
	onlyMonth := sig.OnlyMonth
	if onlyMonth == 0 && ymOnlyM > 0 {
		onlyMonth = ymOnlyM
	}

	// Cek apakah tahun boleh digeser oleh kode (bukan tahun eksplisit / "tahun lalu" / kata relatif hari/pekan/bulan).
	// Jika pengguna menyebut nama bulan kalender secara eksplisit tanpa tahun (misal "Senin 15 November"), tahun tetap dinormalisasi.
	canResolveYear := !sig.HasExplicitYear && !sig.HasExplicitRelYear && (!sig.HasRelativeDayWeek || len(sig.MentionedMonths) > 0) && !sig.HasRelativeMonth

	// =========================================================================
	// KASUS 1: HANYA MENYEBUT BULAN (tanpa hari spesifik)
	// =========================================================================
	if isMonthOnly && onlyMonth >= 1 && onlyMonth <= 12 {
		// Tentukan tahun bulan tersebut
		var year int
		switch {
		case sig.HasExplicitYear && len(sig.ExplicitYears) > 0:
			year = sig.ExplicitYears[0]
		case sig.HasExplicitRelYear:
			year = resolveExplicitRelYear(userText, nowWIB)
		case sig.HasRelativeMonth:
			ref := time.Date(nowWIB.Year(), nowWIB.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, sig.RelativeMonthOffset, 0)
			year = ref.Year()
		default:
			year = resolveMonthYear(onlyMonth, isRead, nowWIB)
		}

		if isRead {
			firstDay, lastDay := monthRangeForRead(year, onlyMonth, nowWIB)
			schema := aksiDef.ParamSchema
			// Isi field tanggal yang sesuai dengan skema aksi baca ini
			applied := false
			if strings.Contains(schema, `"start_date"`) && strings.Contains(schema, `"end_date"`) {
				params["start_date"] = firstDay
				params["end_date"] = lastDay
				if strings.Contains(schema, `"acc_start_date"`) {
					params["acc_start_date"] = firstDay
				}
				if strings.Contains(schema, `"tanggal"`) {
					params["tanggal"] = firstDay
				}
				applied = true
			}
			if strings.Contains(schema, `"start"`) && strings.Contains(schema, `"end"`) {
				params["start"] = firstDay
				params["end"] = lastDay
				applied = true
			}
			if strings.Contains(schema, `"date"`) {
				// start_date di sini adalah tanggal mulai prive: tidak boleh diisi dari tanggal analisis (Perbaikan 8)
				params["date"] = lastDay
				applied = true
			}
			if !applied && strings.Contains(schema, `"tanggal"`) {
				params["tanggal"] = lastDay
				applied = true
			}
			// Normalisasi jika Gemini mengisi field tanggal lain di luar skema
			if !applied {
				for _, f := range AllDateParamFields {
					if _, exists := params[f]; exists {
						if f == "start" || f == "start_date" || f == "acc_start_date" {
							params[f] = firstDay
						} else {
							params[f] = lastDay
						}
					}
				}
			}
			res.Params = params
			return emitDateNormHook(aksiDef.Nama, res)
		}

		// Aksi TULIS hanya menyebut bulan -> JANGAN menebak tanggal 1 atau akhir bulan!
		// Kosongkan field tanggalnya, simpan bulan di hasil agar draf menanyakan "tanggal berapa di bulan ...?"
		if ymOnlyField != "" && ymOnlyY > 0 && (sig.HasExplicitYear || sig.HasExplicitRelYear) {
			year = ymOnlyY
		}
		targetField := pickPrimaryWriteDateField(aksiDef, params)
		for _, f := range AllDateParamFields {
			if _, exists := params[f]; exists {
				delete(params, f)
				res.ClearedFields = append(res.ClearedFields, f)
			}
		}
		res.Params = params
		res.MonthOnlyWrite = true
		res.MonthOnlyYear = year
		res.MonthOnlyMonth = onlyMonth
		res.MonthOnlyLabel = fmt.Sprintf("%s %d", namaBulanPenuh[onlyMonth], year)
		res.MonthOnlyField = targetField
		return emitDateNormHook(aksiDef.Nama, res)
	}

	// =========================================================================
	// KASUS 2: NORMALISASI RENTANG & TANGGAL TUNGGAL
	// =========================================================================

	// Jika ada tahun eksplisit / "tahun lalu" / kata relatif hari/pekan/bulan -> IKUTI PENGGUNA (jangan geser tahun)!
	if !canResolveYear {
		// Khusus "tahun lalu"/"taun wingi" tanpa 4-digit tahun eksplisit: pastikan tahunnya sesuai (nowWIB.Year()-1/+1)
		if sig.HasExplicitRelYear && !sig.HasExplicitYear && !sig.HasRelativeDayWeek {
			targetY := resolveExplicitRelYear(userText, nowWIB)
			for _, f := range AllDateParamFields {
				if preserved[f] {
					continue
				}
				v := getParamString(params, f)
				if v == "" {
					continue
				}
				_, m, d, hasD, ok := parseYMDLenient(v)
				if ok && hasD {
					params[f] = formatYMD(targetY, m, minInt(d, daysInMonth(targetY, m)))
				}
			}
			res.Params = params
		}
		return emitDateNormHook(aksiDef.Nama, res)
	}

	// Jika teks menyebut 29 Februari eksplisit (misal "29 februari"), pastikan tidak hilang walau Gemini mengirim "2026-02-28" / "2026-03-01"
	hasTextFeb29 := false
	for _, dm := range sig.MentionedDayMonths {
		if dm[0] == 2 && dm[1] == 29 {
			hasTextFeb29 = true
			break
		}
	}

	processed := map[string]bool{}
	for k, v := range preserved {
		processed[k] = v
	}

	// 2a. Tangani pasangan rentang bersama-sama agar awal & akhir tetap berpasangan
	rangePairs := [][2]string{
		{"start", "end"},
		{"start_date", "end_date"},
		{"start_date", "date"},
	}
	for _, pair := range rangePairs {
		kStart, kEnd := pair[0], pair[1]
		if processed[kStart] || processed[kEnd] {
			continue
		}
		vStart := getParamString(params, kStart)
		vEnd := getParamString(params, kEnd)
		if vStart == "" || vEnd == "" {
			continue
		}
		sY, sM, sD, sHasD, sOK := parseYMDLenient(vStart)
		eY, eM, eD, eHasD, eOK := parseYMDLenient(vEnd)
		if !sOK || !eOK {
			continue
		}
		endIsMonthEnd := !sig.HasDayMentioned && (!eHasD || eD == daysInMonth(eY, eM))
		if !sHasD {
			sD = 1
		}
		if !eHasD {
			eD = daysInMonth(eY, eM)
		}
		if hasTextFeb29 {
			if eM == 2 && (eD == 28 || eD == 29) {
				eD = 29
				endIsMonthEnd = false
			} else if eM == 3 && eD == 1 && len(sig.MentionedMonths) == 1 && sig.MentionedMonths[0] == 2 {
				eM, eD = 2, 29
				endIsMonthEnd = false
			}
			if sM == 2 && (sD == 28 || sD == 29) {
				sD = 29
			} else if sM == 3 && sD == 1 {
				sM, sD = 2, 29
			}
		}
		newStart, newEnd := resolveDateRange(sY, sM, sD, eY, eM, eD, isRead, nowWIB, endIsMonthEnd)

		// Untuk aksi baca rentang yang berakhir pada bulan berjalan tanpa hari spesifik di bulan akhir (misal "november sampai desember")
		if isRead && !sig.HasDayMentioned && len(sig.MentionedMonths) >= 2 {
			if ny, nm, _, _, ok2 := parseYMDLenient(newEnd); ok2 && ny == nowWIB.Year() && nm == int(nowWIB.Month()) {
				newEnd = formatYMD(ny, nm, nowWIB.Day())
			}
		}

		params[kStart] = newStart
		params[kEnd] = newEnd
		processed[kStart] = true
		processed[kEnd] = true
	}

	// 2b. Tangani seluruh field tanggal tunggal lainnya yang belum diproses
	for _, f := range AllDateParamFields {
		if processed[f] {
			continue
		}
		v := getParamString(params, f)
		if v == "" {
			continue
		}
		_, m, d, hasD, ok := parseYMDLenient(v)
		if !ok {
			continue
		}
		if !hasD {
			d = 1
		}
		if hasTextFeb29 {
			if m == 2 && (d == 28 || d == 29) {
				d = 29
			} else if m == 3 && d == 1 && len(sig.MentionedMonths) == 1 && sig.MentionedMonths[0] == 2 {
				m, d = 2, 29
			}
		}
		ny, nm, nd := resolveSingleDate(m, d, isRead, nowWIB)
		params[f] = formatYMD(ny, nm, nd)
		processed[f] = true
	}

	res.Params = params
	return emitDateNormHook(aksiDef.Nama, res)
}

// FormatPeriodeIndo memformat periode tanggal lengkap dengan tahun.
func FormatPeriodeIndo(start, end string) string {
	start = normalizeDateOnly(start)
	end = normalizeDateOnly(end)
	if start == "" && end == "" {
		return ""
	}
	if start == "" {
		return FormatTanggalIndo(end)
	}
	if end == "" || start == end {
		return FormatTanggalIndo(start)
	}
	sy, sm, sd, _, ok1 := parseYMDLenient(start)
	ey, em, ed, _, ok2 := parseYMDLenient(end)
	if ok1 && ok2 && sy == ey && sm == em && sd == 1 && ed == daysInMonth(ey, em) {
		return fmt.Sprintf("%s %d (%s s/d %s)", namaBulanPenuh[sm], sy, FormatTanggalIndo(start), FormatTanggalIndo(end))
	}
	return fmt.Sprintf("%s s/d %s", FormatTanggalIndo(start), FormatTanggalIndo(end))
}

// AppendDistantDateWarning menambahkan peringatan dengan tahun pada pratinjau tulis
// apabila ada tanggal yang berjarak lebih dari 60 hari dari hari ini.
func AppendDistantDateWarning(previewText string, params map[string]interface{}, nowWIB time.Time) string {
	if previewText == "" || params == nil {
		return previewText
	}
	today := makeDateUTC(nowWIB.Year(), int(nowWIB.Month()), nowWIB.Day())
	todayStr := formatYMD(today.Year(), int(today.Month()), today.Day())

	seen := map[string]bool{}
	var warns []string
	for _, f := range AllDateParamFields {
		v := getParamString(params, f)
		if v == "" {
			continue
		}
		y, m, d, hasD, ok := parseYMDLenient(v)
		if !ok || !hasD || !isValidCalendarDate(y, m, d) {
			continue
		}
		ymd := formatYMD(y, m, d)
		if seen[ymd] {
			continue
		}
		seen[ymd] = true
		dt := makeDateUTC(y, m, d)
		diffDays := int(math.Abs(dt.Sub(today).Hours() / 24.0))
		if diffDays > 60 {
			warns = append(warns, fmt.Sprintf("⚠️ PERINGATAN TANGGAL JAUH: Tanggal %s (tahun %d) berjarak %d hari dari hari ini (%s). Pastikan tahun %d sudah benar sebelum menyimpan!",
				FormatTanggalIndo(ymd), y, diffDays, FormatTanggalIndo(todayStr), y))
		}
	}
	if len(warns) == 0 {
		return previewText
	}
	warnBlock := strings.Join(warns, "\n")
	if idx := strings.LastIndex(previewText, "\n\nSilakan klik Simpan"); idx > 0 {
		return previewText[:idx] + "\n\n" + warnBlock + previewText[idx:]
	}
	return previewText + "\n\n" + warnBlock
}
