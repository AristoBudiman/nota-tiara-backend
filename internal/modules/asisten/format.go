package asisten

import (
	"backend/internal/shared"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

func FormatRupiah(amount float64) string {
	neg := amount < 0
	if neg {
		amount = -amount
	}
	rounded := int64(math.Round(amount))
	s := strconv.FormatInt(rounded, 10)
	var out []byte
	for i, ch := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, '.')
		}
		out = append(out, byte(ch))
	}
	if neg {
		return "-Rp " + string(out)
	}
	return "Rp " + string(out)
}

func FormatAngka(v float64) string {
	if math.Abs(v-math.Round(v)) < 1e-6 {
		neg := v < 0
		if neg {
			v = -v
		}
		s := strconv.FormatInt(int64(math.Round(v)), 10)
		var out []byte
		for i, ch := range s {
			if i > 0 && (len(s)-i)%3 == 0 {
				out = append(out, '.')
			}
			out = append(out, byte(ch))
		}
		if neg {
			return "-" + string(out)
		}
		return string(out)
	}
	s := strconv.FormatFloat(v, 'f', 2, 64)
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	parts := strings.Split(s, ".")
	intPart := parts[0]
	neg := strings.HasPrefix(intPart, "-")
	if neg {
		intPart = intPart[1:]
	}
	var out []byte
	for i, ch := range intPart {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			out = append(out, '.')
		}
		out = append(out, byte(ch))
	}
	res := string(out)
	if len(parts) == 2 {
		res += "," + parts[1]
	}
	if neg {
		return "-" + res
	}
	return res
}

var bulanIndo = []string{
	"", "Jan", "Feb", "Mar", "Apr", "Mei", "Jun",
	"Jul", "Agu", "Sep", "Okt", "Nov", "Des",
}

func FormatTanggalIndo(tglStr string) string {
	if len(tglStr) >= 10 {
		tglStr = tglStr[:10]
	}
	t, err := time.Parse("2006-01-02", tglStr)
	if err != nil {
		return tglStr
	}
	return fmt.Sprintf("%d %s %d", t.Day(), bulanIndo[int(t.Month())], t.Year())
}

func TodayWIB() string {
	return shared.Wib().Format("2006-01-02")
}

func YesterdayWIB() string {
	return shared.Wib().AddDate(0, 0, -1).Format("2006-01-02")
}

func StartOfMonthWIB() string {
	now := shared.Wib()
	return fmt.Sprintf("%04d-%02d-01", now.Year(), now.Month())
}

func NormalizeText(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	replacer := strings.NewReplacer("-", " ", "_", " ", ".", " ", ",", " ", "/", " ", "(", " ", ")", " ")
	s = replacer.Replace(s)
	return strings.Join(strings.Fields(s), " ")
}

func levenshtein(a, b string) int {
	ra := []rune(a)
	rb := []rune(b)
	la, lb := len(ra), len(rb)
	if la == 0 {
		return lb
	}
	if lb == 0 {
		return la
	}
	prev := make([]int, lb+1)
	curr := make([]int, lb+1)
	for j := 0; j <= lb; j++ {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		curr[0] = i
		for j := 1; j <= lb; j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			del := prev[j] + 1
			ins := curr[j-1] + 1
			sub := prev[j-1] + cost
			m := del
			if ins < m {
				m = ins
			}
			if sub < m {
				m = sub
			}
			curr[j] = m
		}
		copy(prev, curr)
	}
	return prev[lb]
}

type MatchCandidate struct {
	ID    uint
	Name  string
	Score float64
}

// MatchEntity mencocokkan query nama terhadap daftar kandidat secara case-insensitive dan toleran typo.
// Mengembalikan (exactOrUnique *MatchCandidate, ambiguous []MatchCandidate).
func MatchEntity(query string, items []MatchCandidate) (*MatchCandidate, []MatchCandidate) {
	nq := NormalizeText(query)
	if nq == "" {
		return nil, nil
	}

	// 1. Cek exact match
	for i := range items {
		if NormalizeText(items[i].Name) == nq {
			c := items[i]
			c.Score = 1.0
			return &c, nil
		}
	}

	// 2. Hitung skor kecocokan (substring, token overlap, levenshtein)
	qTokens := strings.Fields(nq)
	var scored []MatchCandidate
	for _, it := range items {
		nt := NormalizeText(it.Name)
		if nt == "" {
			continue
		}
		score := 0.0
		if strings.Contains(nt, nq) {
			// Makin dekat panjangnya, makin tinggi skornya
			ratio := float64(len(nq)) / float64(len(nt))
			score = 0.78 + 0.18*ratio
		} else if strings.Contains(nq, nt) {
			ratio := float64(len(nt)) / float64(len(nq))
			score = 0.75 + 0.15*ratio
		} else {
			// Token overlap + levenshtein per token
			tTokens := strings.Fields(nt)
			matchedTokens := 0.0
			for _, qt := range qTokens {
				bestTok := 0.0
				for _, tt := range tTokens {
					if qt == tt {
						bestTok = 1.0
						break
					}
					if strings.Contains(tt, qt) || strings.Contains(qt, tt) {
						if 0.85 > bestTok {
							bestTok = 0.85
						}
					} else {
						d := levenshtein(qt, tt)
						maxLen := len([]rune(qt))
						if len([]rune(tt)) > maxLen {
							maxLen = len([]rune(tt))
						}
						if maxLen > 0 {
							sim := 1.0 - float64(d)/float64(maxLen)
							if sim >= 0.65 && sim > bestTok {
								bestTok = sim
							}
						}
					}
				}
				matchedTokens += bestTok
			}
			tokScore := matchedTokens / float64(len(qTokens))
			// Juga cek full string levenshtein
			fullDist := levenshtein(nq, nt)
			maxFull := len([]rune(nq))
			if len([]rune(nt)) > maxFull {
				maxFull = len([]rune(nt))
			}
			fullSim := 0.0
			if maxFull > 0 {
				fullSim = 1.0 - float64(fullDist)/float64(maxFull)
			}
			if tokScore > score {
				score = tokScore * 0.9
			}
			if fullSim > score {
				score = fullSim
			}
		}

		if score >= 0.55 {
			c := it
			c.Score = score
			scored = append(scored, c)
		}
	}

	if len(scored) == 0 {
		return nil, nil
	}

	sort.Slice(scored, func(i, j int) bool {
		if math.Abs(scored[i].Score-scored[j].Score) > 1e-6 {
			return scored[i].Score > scored[j].Score
		}
		return scored[i].Name < scored[j].Name
	})

	if len(scored) == 1 {
		if scored[0].Score >= 0.68 {
			return &scored[0], nil
		}
		return nil, scored
	}

	// Jika kandidat teratas sangat unggul dibanding kedua, pilih otomatis; jika mirip, tanya pilihan!
	if scored[0].Score >= 0.88 && (scored[0].Score-scored[1].Score) >= 0.15 {
		return &scored[0], nil
	}

	// Kumpulkan kandidat yang dekat dengan kandidat teratas (maks 5)
	var amb []MatchCandidate
	for _, c := range scored {
		if scored[0].Score-c.Score <= 0.22 && len(amb) < 5 {
			amb = append(amb, c)
		}
	}
	if len(amb) == 1 && amb[0].Score >= 0.68 {
		return &amb[0], nil
	}
	return nil, amb
}

func getParamString(params map[string]interface{}, keys ...string) string {
	for _, k := range keys {
		if v, ok := params[k]; ok && v != nil {
			switch val := v.(type) {
			case string:
				if strings.TrimSpace(val) != "" {
					return strings.TrimSpace(val)
				}
			case float64:
				if val == math.Trunc(val) {
					return strconv.FormatInt(int64(val), 10)
				}
				return strconv.FormatFloat(val, 'f', -1, 64)
			case int:
				return strconv.Itoa(val)
			case uint:
				return strconv.FormatUint(uint64(val), 10)
			case uint64:
				return strconv.FormatUint(val, 10)
			case int64:
				return strconv.FormatInt(val, 10)
			case bool:
				if val {
					return "true"
				}
				return "false"
			}
		}
	}
	return ""
}

func getParamFloat(params map[string]interface{}, keys ...string) (float64, bool) {
	for _, k := range keys {
		v, ok := params[k]
		if !ok || v == nil {
			continue
		}
		switch val := v.(type) {
		case float64:
			return val, true
		case int:
			return float64(val), true
		case int64:
			return float64(val), true
		case uint:
			return float64(val), true
		case uint64:
			return float64(val), true
		case string:
			s := strings.TrimSpace(val)
			s = strings.ReplaceAll(s, "Rp", "")
			s = strings.ReplaceAll(s, "rp", "")
			s = strings.ReplaceAll(s, " ", "")
			// Jika format ribuan Indonesia seperti "50.000" (titik diikuti 3 digit)
			if strings.Count(s, ".") >= 1 && !strings.Contains(s, ",") {
				parts := strings.Split(s, ".")
				allThree := true
				for i := 1; i < len(parts); i++ {
					if len(parts[i]) != 3 {
						allThree = false
						break
					}
				}
				if allThree {
					s = strings.ReplaceAll(s, ".", "")
				}
			} else if strings.Contains(s, ",") {
				s = strings.ReplaceAll(s, ".", "")
				s = strings.ReplaceAll(s, ",", ".")
			}
			if f, err := strconv.ParseFloat(s, 64); err == nil {
				return f, true
			}
		}
	}
	return 0, false
}

func getParamInt(params map[string]interface{}, keys ...string) (int, bool) {
	f, ok := getParamFloat(params, keys...)
	if !ok {
		return 0, false
	}
	return int(math.Round(f)), true
}

func getParamBool(params map[string]interface{}, keys ...string) (bool, bool) {
	for _, k := range keys {
		v, ok := params[k]
		if !ok || v == nil {
			continue
		}
		switch val := v.(type) {
		case bool:
			return val, true
		case string:
			l := strings.ToLower(strings.TrimSpace(val))
			switch l {
			case "true", "ya", "iya", "lunas", "1", "sudah", "sudah lunas":
				return true, true
			case "false", "tidak", "belum", "0", "belum lunas", "hutang", "ngutang":
				return false, true
			}
		}
	}
	return false, false
}
