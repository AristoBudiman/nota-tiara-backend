package asisten

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	reMultiSpace      = regexp.MustCompile(`[ \t\r]+`)
	reTrailingPunct   = regexp.MustCompile(`[.,!?;:]+$`)
	reCommaAfterNomor = regexp.MustCompile(`(?i)\b(nomor|no\.?|#)\s*(\d+)\s*,\s+`)
	reExplicitAddWord = regexp.MustCompile(`(?i)\b(tambah|tambahkan|tambahin|sekalian)\b`)
	reTokoPossessive  = regexp.MustCompile(`(?i)([a-z]{3,})nya\b`)
)

// CleanCommandTranscript adalah SATU fungsi pembersih terpusat untuk semua perintah kontrol,
// balasan draf, dan koreksi (baik teks maupun transkrip suara):
// - membuang tanda baca di akhir tiap baris dan spasi ganda,
// - mengonversi angka kata (mis. "nomor dua jadi dua belas" -> "nomor 2 jadi 12"),
// - mengabaikan koma setelah nomor (mis. "nomor 4, hapus" -> "nomor 4 hapus"),
// - TIDAK merusak 45.000, 1,5, nomor nota (NT/...), tanggal (YYYY-MM-DD), atau nama "Siklus Dua".
func CleanCommandTranscript(raw string) string {
	return CleanCommandTranscriptWithNames(raw, nil)
}

// CleanCommandTranscriptWithRef membersihkan transkrip sekaligus melindungi kata bilangan
// yang berada di dalam nama master toko, barang, bahan, dan resep (mis. "Toko Satu Hati", "Roti Tiga Rasa").
func CleanCommandTranscriptWithRef(raw string, ref ReferenceData) string {
	names := make([]string, 0, len(ref.Tokos)+len(ref.Barangs)+len(ref.Bahans)+len(ref.Reseps))
	for _, t := range ref.Tokos {
		if strings.TrimSpace(t.NamaToko) != "" {
			names = append(names, t.NamaToko)
		}
	}
	for _, b := range ref.Barangs {
		if strings.TrimSpace(b.NamaBarang) != "" {
			names = append(names, b.NamaBarang)
		}
	}
	for _, bh := range ref.Bahans {
		if strings.TrimSpace(bh.NamaBahan) != "" {
			names = append(names, bh.NamaBahan)
		}
	}
	for _, r := range ref.Reseps {
		if strings.TrimSpace(r.NamaResep) != "" {
			names = append(names, r.NamaResep)
		}
	}
	return CleanCommandTranscriptWithNames(raw, names)
}

// CleanCommandTranscriptWithNames membersihkan transkrip sambil melindungi kata bilangan
// yang muncul di dalam daftar nama entitas yang diberikan.
func CleanCommandTranscriptWithNames(raw string, protectedNames []string) string {
	if raw == "" {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	cleanedLines := make([]string, 0, len(lines))
	for _, line := range lines {
		s := reMultiSpace.ReplaceAllString(strings.TrimSpace(line), " ")
		if s == "" {
			continue
		}
		// Buang tanda baca hanya di akhir baris (tidak menyentuh 45.000, 1,5, NT/..., 2026-12-21)
		s = strings.TrimSpace(reTrailingPunct.ReplaceAllString(s, ""))
		if s == "" {
			continue
		}
		// Konversi angka kata (bahasa Indonesia & Jawa) menjadi digit dengan tetap menjaga nama entitas master & token penting
		s = convertSpokenNumbersSafeWithNames(s, protectedNames)
		// Abaikan koma setelah nomor ("nomor 4, hapus" / "nomor 2, jadi 12" -> "nomor 4 hapus" / "nomor 2 jadi 12")
		s = reCommaAfterNomor.ReplaceAllString(s, "$1 $2 ")
		// Rapikan spasi ganda lagi sesudah transformasi
		s = strings.TrimSpace(reMultiSpace.ReplaceAllString(s, " "))
		// Pastikan tidak ada tanda baca tersisa di akhir
		s = strings.TrimSpace(reTrailingPunct.ReplaceAllString(s, ""))
		if s != "" {
			cleanedLines = append(cleanedLines, s)
		}
	}
	return strings.Join(cleanedLines, "\n")
}

var unitWordMap = map[string]int{
	"nol": 0,
	"satu": 1, "siji": 1,
	"dua": 2, "loro": 2,
	"tiga": 3, "telu": 3,
	"empat": 4, "papat": 4,
	"lima": 5,
	"enam": 6, "enem": 6,
	"tujuh": 7, "pitu": 7,
	"delapan": 8, "wolu": 8,
	"sembilan": 9, "sanga": 9,
}

var specialNumberWordMap = map[string]int{
	"sepuluh":  10,
	"sebelas":  11,
	"sewelas":  11,
	"rolas":    12,
	"telulas":  13,
	"patbelas": 14,
	"limalas":  15,
	"nembelas": 16,
	"pitulas":  17,
	"wolulas":  18,
	"sangalas": 19,
	"selikur":  21,
	"rolikur":  22,
	"selawe":   25,
	"seket":    50,
	"seratus":  100,
	"satus":    100,
}

var jawaTensPrefix = map[string]int{
	"rong":   20,
	"telung": 30,
	"patang": 40,
}

func splitTokenPunct(tok string) (lead, core, trail string) {
	runes := []rune(tok)
	start := 0
	for start < len(runes) && strings.ContainsRune(`([{'"`, runes[start]) {
		start++
	}
	end := len(runes)
	for end > start && strings.ContainsRune(`.,!?;:)]}'"`, runes[end-1]) {
		end--
	}
	return string(runes[:start]), string(runes[start:end]), string(runes[end:])
}

func isAnyNumberWord(w string) bool {
	if _, ok := unitWordMap[w]; ok {
		return true
	}
	if _, ok := specialNumberWordMap[w]; ok {
		return true
	}
	if _, ok := jawaTensPrefix[w]; ok {
		return true
	}
	return w == "seribu" || w == "puluh" || w == "belas"
}

// buildProtectedTokenMask menandai indeks token yang menjadi bagian dari nama toko/barang/bahan/resep
// di master sehingga kata bilangan di dalamnya (mis. "Toko Satu Hati", "Roti Tiga Rasa") tidak diubah jadi digit.
func buildProtectedTokenMask(tokens []string, protectedNames []string) []bool {
	mask := make([]bool, len(tokens))
	if len(tokens) == 0 || len(protectedNames) == 0 {
		return mask
	}
	cores := make([]string, len(tokens))
	for i, tok := range tokens {
		_, c, _ := splitTokenPunct(tok)
		cores[i] = strings.ToLower(c)
	}

	// Kumpulkan pola frasa multi-kata dari master yang mengandung kata bilangan
	var phrases [][]string
	seenPhrase := map[string]bool{}
	addPhrase := func(words []string) {
		if len(words) < 2 {
			return
		}
		hasNum := false
		for _, w := range words {
			if isAnyNumberWord(w) {
				hasNum = true
				break
			}
		}
		if !hasNum {
			return
		}
		key := strings.Join(words, " ")
		if !seenPhrase[key] {
			seenPhrase[key] = true
			phrases = append(phrases, words)
		}
	}

	for _, name := range protectedNames {
		norm := NormalizeText(name)
		words := strings.Fields(norm)
		addPhrase(words)
		// Jika diawali awalan umum "toko "/"roti "/"bahan "/"resep " dan sisanya >= 2 kata yang masih memuat kata bilangan,
		// lindungi juga bentuk pendeknya (mis. "Satu Hati" dari "Toko Satu Hati", "Tiga Rasa" dari "Roti Tiga Rasa").
		if len(words) >= 3 && (words[0] == "toko" || words[0] == "roti" || words[0] == "bahan" || words[0] == "resep") {
			addPhrase(words[1:])
		}
	}

	matchWord := func(tokCore, phraseWord string, isLast bool) bool {
		if tokCore == phraseWord {
			return true
		}
		// Toleransi akhiran posesif -nya pada kata terakhir nama entitas (mis. "Roti Tiga Rasanya")
		if isLast && strings.HasSuffix(tokCore, "nya") && strings.TrimSuffix(tokCore, "nya") == phraseWord {
			return true
		}
		return false
	}

	for _, ph := range phrases {
		plen := len(ph)
		for i := 0; i+plen <= len(cores); i++ {
			ok := true
			for k := 0; k < plen; k++ {
				if !matchWord(cores[i+k], ph[k], k == plen-1) {
					ok = false
					break
				}
			}
			if ok {
				for k := 0; k < plen; k++ {
					mask[i+k] = true
				}
			}
		}
	}
	return mask
}

func convertSpokenNumbersSafe(s string) string {
	return convertSpokenNumbersSafeWithNames(s, nil)
}

func convertSpokenNumbersSafeWithNames(s string, protectedNames []string) string {
	tokens := strings.Fields(s)
	if len(tokens) == 0 {
		return s
	}
	protected := buildProtectedTokenMask(tokens, protectedNames)

	out := make([]string, 0, len(tokens))
	n := len(tokens)
	i := 0
	for i < n {
		// Jika token adalah bagian dari nama entitas di master, pertahankan apa adanya!
		if protected[i] {
			out = append(out, tokens[i])
			i++
			continue
		}

		lead, core, trail := splitTokenPunct(tokens[i])
		low := strings.ToLower(core)

		// Jangan sentuh token yang sudah mengandung digit, slash, titik, koma, atau strip (45.000, 1,5, NT/..., 2026-12-21)
		if strings.ContainsAny(core, "0123456789/.-,:") {
			out = append(out, tokens[i])
			i++
			continue
		}

		// 1. "<puluhan jawa> puluh [unit]" (mis. "rong puluh", "rong puluh lima")
		if baseTen, ok := jawaTensPrefix[low]; ok && trail == "" && i+1 < n && !protected[i+1] {
			_, nextCore, nextTrail := splitTokenPunct(tokens[i+1])
			if strings.EqualFold(nextCore, "puluh") {
				if nextTrail == "" && i+2 < n && !protected[i+2] {
					_, uCore, uTrail := splitTokenPunct(tokens[i+2])
					if uVal, okU := unitWordMap[strings.ToLower(uCore)]; okU && uVal >= 1 && uVal <= 9 {
						out = append(out, lead+strconv.Itoa(baseTen+uVal)+uTrail)
						i += 3
						continue
					}
				}
				out = append(out, lead+strconv.Itoa(baseTen)+nextTrail)
				i += 2
				continue
			}
		}

		// 2. "<unit> puluh [unit]" atau "<unit> belas" (mis. "dua belas", "dua puluh dua", "tiga puluh")
		if uVal, ok := unitWordMap[low]; ok && uVal >= 2 && uVal <= 9 && trail == "" && i+1 < n && !protected[i+1] {
			_, nextCore, nextTrail := splitTokenPunct(tokens[i+1])
			nextLow := strings.ToLower(nextCore)
			if nextLow == "belas" {
				out = append(out, lead+strconv.Itoa(10+uVal)+nextTrail)
				i += 2
				continue
			}
			if nextLow == "puluh" {
				if nextTrail == "" && i+2 < n && !protected[i+2] {
					_, u2Core, u2Trail := splitTokenPunct(tokens[i+2])
					if u2Val, ok2 := unitWordMap[strings.ToLower(u2Core)]; ok2 && u2Val >= 1 && u2Val <= 9 {
						out = append(out, lead+strconv.Itoa(uVal*10+u2Val)+u2Trail)
						i += 3
						continue
					}
				}
				out = append(out, lead+strconv.Itoa(uVal*10)+nextTrail)
				i += 2
				continue
			}
		}

		// 3. Kata angka khusus tunggal ("sepuluh", "sebelas", "rolas", "selawe", "seket", "seratus")
		if specVal, ok := specialNumberWordMap[low]; ok {
			out = append(out, lead+strconv.Itoa(specVal)+trail)
			i++
			continue
		}

		// 4. "seribu" -> "1000"
		if low == "seribu" {
			out = append(out, lead+"1000"+trail)
			i++
			continue
		}

		// 5. Angka satuan tunggal ("satu".."sembilan", "nol") — lindungi frasa non-angka ("salah satu", "satu per satu", "Siklus Dua")
		if uVal, ok := unitWordMap[low]; ok {
			prevLow := ""
			if len(out) > 0 {
				_, pc, _ := splitTokenPunct(out[len(out)-1])
				prevLow = strings.ToLower(pc)
			}
			nextLow := ""
			if i+1 < n {
				_, nc, _ := splitTokenPunct(tokens[i+1])
				nextLow = strings.ToLower(nc)
			}
			skip := false
			if low == "satu" && (prevLow == "salah" || prevLow == "tiap" || prevLow == "setiap" || prevLow == "per" || nextLow == "per") {
				skip = true
			}
			if low == "dua" && prevLow == "siklus" {
				skip = true
			}
			if !skip {
				out = append(out, lead+strconv.Itoa(uVal)+trail)
				i++
				continue
			}
		}

		out = append(out, tokens[i])
		i++
	}
	return strings.Join(out, " ")
}

// hasExplicitAddPhrase mengembalikan true HANYA jika pengguna secara tegas meminta menambahkan catatan baru
// ("tambah", "tambahkan", "tambahin", "sekalian").
func hasExplicitAddPhrase(text string) bool {
	return reExplicitAddWord.MatchString(CleanCommandTranscript(text))
}

var (
	reLeadPrefixTanggal = regexp.MustCompile(`(?i)^(?:untuk\s+)?(?:tanggal|tgl\.?)\s+`)
	reLeadYMD           = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})(?:$|(?:[\s,;:\-]+|[.!]+(?:\s+|$))(.*)$)`)
	reLeadDMY           = regexp.MustCompile(`^(\d{1,2}[/-]\d{1,2}(?:[/-]\d{2,4})?)(?:$|(?:[\s,;:\-]+|[.!]+(?:\s+|$))(.*)$)`)
	reLeadRelDay        = regexp.MustCompile(`(?i)^(hari\s+ini|saiki|dina\s+iki|kemarin|kemaren|wingi|besok|sesuk|lusa)(?:$|(?:[\s,;:\-]+|[.!]+(?:\s+|$))(.*)$)`)
	reLeadDayMonth      = regexp.MustCompile(`(?i)^([0-3]?\d\s+(?:januari|january|jan|februari|pebruari|february|feb|maret|march|mar|april|apr|mei|may|juni|june|jun|juli|july|jul|agustus|august|agt|agu|aug|september|sept|sep|oktober|october|okt|oct|november|nopember|nov|nop|desember|december|des|dec)(?:\s+(?:19\d{2}|20\d{2}))?)(?:$|(?:[\s,;:\-]+|[.!]+(?:\s+|$))(.*)$)`)
	reLeadBareDay       = regexp.MustCompile(`^([0-3]?\d)(?:$|(?:[,;:\n]+|\.(?:\s+|$))(.*)$)`)
	reTrimLeadSep       = regexp.MustCompile(`(?i)^(?:[.,!;:\-\s]+|(?:dan|lalu|terus)\s+)+`)
)

// extractLeadingDateAndRemainder memisahkan tanggal pembuka di awal teks dari sisa catatan sesudahnya.
// Contoh:
// - "tanggal 21 Desember 2026. Rumah tangga gas 25 ribu" -> ("2026-12-21", true, "Rumah tangga gas 25 ribu")
// - "tanggal kemarin, gas 25 ribu, parkir 5 ribu"        -> ("2026-12-21", true, "gas 25 ribu, parkir 5 ribu")
// - "2026-12-20, rumah tangga: galon 10 ribu"            -> ("2026-12-20", true, "rumah tangga: galon 10 ribu")
// - "kemarin"                                            -> ("2026-12-21", true, "")
func extractLeadingDateAndRemainder(rest string, nowWIB time.Time) (date string, ok bool, remainder string) {
	s := strings.TrimSpace(rest)
	if s == "" {
		return "", false, ""
	}
	s = strings.TrimSpace(reLeadPrefixTanggal.ReplaceAllString(s, ""))
	if s == "" {
		return "", false, ""
	}

	tryMatch := func(re *regexp.Regexp) (string, string, bool) {
		m := re.FindStringSubmatch(s)
		if len(m) >= 2 {
			rem := ""
			if len(m) >= 3 {
				rem = strings.TrimSpace(reTrimLeadSep.ReplaceAllString(m[2], ""))
			}
			return strings.TrimSpace(m[1]), rem, true
		}
		return "", "", false
	}

	for _, re := range []*regexp.Regexp{reLeadYMD, reLeadDMY, reLeadRelDay, reLeadDayMonth, reLeadBareDay} {
		if tok, rem, matched := tryMatch(re); matched {
			if tgl, valid := parsePhraseDate(tok, nowWIB); valid {
				return tgl, true, rem
			}
		}
	}

	// Fallback: seluruh rest adalah frasa tanggal murni tanpa catatan lanjutan
	if tgl, valid := parsePhraseDate(s, nowWIB); valid {
		return tgl, true, ""
	}
	return "", false, ""
}
