package asisten

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const defaultGeminiBaseURL = "https://generativelanguage.googleapis.com/v1beta/models"

var (
	ErrGeminiSibuk        = errors.New("asisten sedang sibuk, coba lagi sebentar atau input lewat aplikasi")
	ErrFormatAudioDitolak = errors.New("format audio tidak didukung oleh server")
)

type GeminiClient struct {
	APIKey     string
	Model      string
	BaseURL    string
	HTTPClient *http.Client

	mu             sync.Mutex
	thinkingModes  map[string]string // model -> "low" | "minimal" | "none"
}

func NewGeminiClient(apiKey, model string) *GeminiClient {
	return &GeminiClient{
		APIKey:        apiKey,
		Model:         model,
		BaseURL:       defaultGeminiBaseURL,
		HTTPClient:    &http.Client{Timeout: 30 * time.Second},
		thinkingModes: make(map[string]string),
	}
}

type GeminiSubAction struct {
	Aksi   string                 `json:"aksi"`
	Params map[string]interface{} `json:"params"`
}

type GeminiIntentResult struct {
	Aksi          string                 `json:"aksi"`
	Params        map[string]interface{} `json:"params"`
	DaftarAksi    []GeminiSubAction      `json:"daftar_aksi,omitempty"`
	TanggalUmum   string                 `json:"tanggal_umum,omitempty"`
	KategoriAktif string                 `json:"kategori_aktif,omitempty"`
	Pertanyaan    string                 `json:"pertanyaan"`
	Transkrip     string                 `json:"transkrip,omitempty"`
	Lanjutan      bool                   `json:"lanjutan,omitempty"`
	KoreksiTarget bool                   `json:"koreksi_target,omitempty"`
}

type geminiRequest struct {
	SystemInstruction *geminiContent         `json:"systemInstruction,omitempty"`
	Contents          []geminiContent        `json:"contents"`
	GenerationConfig  map[string]interface{} `json:"generationConfig,omitempty"`
}

type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

type geminiPart struct {
	Text       string            `json:"text,omitempty"`
	InlineData *geminiInlineData `json:"inlineData,omitempty"`
}

type geminiInlineData struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}

type geminiResponse struct {
	Candidates []struct {
		Content struct {
			Parts []struct {
				Text    string `json:"text"`
				Thought bool   `json:"thought,omitempty"`
			} `json:"parts"`
		} `json:"content"`
	} `json:"candidates"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status"`
	} `json:"error,omitempty"`
}

func (g *GeminiClient) getThinkingSequence() []string {
	g.mu.Lock()
	cached := g.thinkingModes[g.Model]
	g.mu.Unlock()

	switch cached {
	case "low":
		return []string{"low", "minimal", "none"}
	case "minimal":
		return []string{"minimal", "none"}
	case "none":
		return []string{"none"}
	default:
		return []string{"low", "minimal", "none"}
	}
}

func (g *GeminiClient) setThinkingMode(mode string) {
	g.mu.Lock()
	g.thinkingModes[g.Model] = mode
	g.mu.Unlock()
}

func (g *GeminiClient) logHeliumHintIfNeeded(statusCode int, errMsg string) {
	if strings.Contains(strings.ToLower(g.Model), "helium") {
		log.Printf("⚠️ Model Gemini %s gagal atau terkena batas (status=%d: %s). Disarankan mengganti GEMINI_MODEL ke gemini-3.5-flash-lite.",
			g.Model, statusCode, errMsg)
	}
}

// ParseIntent mengirim prompt + teks (atau audio inline) ke Gemini dan mengembalikan niat terstruktur.
func (g *GeminiClient) ParseIntent(ctx context.Context, systemPrompt, userText string, audioBytes []byte, audioMime string) (*GeminiIntentResult, error) {
	if g.APIKey == "" || g.Model == "" {
		return nil, ErrGeminiSibuk
	}

	parts := make([]geminiPart, 0, 2)
	if len(audioBytes) > 0 {
		if audioMime == "" {
			audioMime = "audio/ogg"
		}
		parts = append(parts, geminiPart{
			InlineData: &geminiInlineData{
				MimeType: audioMime,
				Data:     base64.StdEncoding.EncodeToString(audioBytes),
			},
		})
	}
	if strings.TrimSpace(userText) != "" {
		parts = append(parts, geminiPart{Text: userText})
	} else if len(audioBytes) > 0 {
		parts = append(parts, geminiPart{Text: "Dengarkan rekaman suara ini (bahasa Indonesia atau Jawa sehari-hari), tuliskan transkripnya pada field transkrip, lalu pilih satu aksi dan isi parameternya sesuai instruksi sistem."})
	}

	modes := g.getThinkingSequence()
	var lastErr error
	for _, mode := range modes {
		rawText, statusCode, rejectedThinking, err := g.callGenerateContent(ctx, systemPrompt, parts, mode)
		if err == nil {
			g.setThinkingMode(mode)
			parsed, parseErr := parseGeminiIntentJSON(rawText)
			if parseErr == nil {
				return parsed, nil
			}
			log.Printf("⚠️ Asisten Gemini gagal parse JSON (model=%s), mencoba ulang 1x: %v", g.Model, parseErr)
			if rawText2, _, _, err2 := g.callGenerateContent(ctx, systemPrompt, parts, mode); err2 == nil {
				if parsed2, parseErr2 := parseGeminiIntentJSON(rawText2); parseErr2 == nil {
					return parsed2, nil
				}
			}
			return nil, ErrGeminiSibuk
		}
		lastErr = err
		if rejectedThinking {
			log.Printf("ℹ️ Gemini model %s menolak thinkingLevel=%q, mencoba fallback...", g.Model, mode)
			continue
		}
		if len(audioBytes) > 0 && errors.Is(err, ErrFormatAudioDitolak) {
			log.Printf("⚠️ Gemini menolak format audio (model=%s, mime=%s): %v", g.Model, audioMime, err)
			return nil, ErrFormatAudioDitolak
		}
		g.logHeliumHintIfNeeded(statusCode, err.Error())
		return nil, ErrGeminiSibuk
	}

	if lastErr != nil {
		g.logHeliumHintIfNeeded(0, lastErr.Error())
	}
	return nil, ErrGeminiSibuk
}

func (g *GeminiClient) callGenerateContent(ctx context.Context, systemPrompt string, parts []geminiPart, thinkingMode string) (string, int, bool, error) {
	genCfg := map[string]interface{}{
		"temperature":      0.1,
		"responseMimeType": "application/json",
	}
	if thinkingMode != "none" && thinkingMode != "" {
		genCfg["thinkingConfig"] = map[string]interface{}{
			"thinkingLevel": thinkingMode,
		}
	}

	reqBody := geminiRequest{
		SystemInstruction: &geminiContent{
			Parts: []geminiPart{{Text: systemPrompt}},
		},
		Contents: []geminiContent{
			{Role: "user", Parts: parts},
		},
		GenerationConfig: genCfg,
	}

	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		return "", 0, false, err
	}

	url := fmt.Sprintf("%s/%s:generateContent", strings.TrimRight(g.BaseURL, "/"), g.Model)

	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return "", 0, false, ctx.Err()
			case <-time.After(1500 * time.Millisecond):
			}
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(bodyBytes))
		if err != nil {
			return "", 0, false, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-goog-api-key", g.APIKey)

		resp, err := g.HTTPClient.Do(req)
		if err != nil {
			if attempt == 0 {
				continue
			}
			return "", 0, false, fmt.Errorf("request gemini gagal: %v", err)
		}

		respBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
		resp.Body.Close()
		if readErr != nil {
			if attempt == 0 {
				continue
			}
			return "", resp.StatusCode, false, readErr
		}

		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			if attempt == 0 {
				log.Printf("⚠️ Gemini HTTP %d (model=%s), mencoba ulang 1x...", resp.StatusCode, g.Model)
				continue
			}
			return "", resp.StatusCode, false, fmt.Errorf("gemini HTTP %d", resp.StatusCode)
		}

		if resp.StatusCode == http.StatusBadRequest {
			lower := strings.ToLower(string(respBytes))
			if thinkingMode != "none" && (strings.Contains(lower, "thinking") || strings.Contains(lower, "unknown name")) {
				return "", resp.StatusCode, true, fmt.Errorf("thinking rejected: HTTP 400")
			}
			hasAudio := false
			for _, p := range parts {
				if p.InlineData != nil {
					hasAudio = true
					break
				}
			}
			if hasAudio && (strings.Contains(lower, "mime") || strings.Contains(lower, "audio") || strings.Contains(lower, "unsupported") || strings.Contains(lower, "invalid_argument") || strings.Contains(lower, "unable to process input")) {
				return "", resp.StatusCode, false, fmt.Errorf("%w: %s", ErrFormatAudioDitolak, truncateStr(string(respBytes), 200))
			}
			return "", resp.StatusCode, false, fmt.Errorf("gemini HTTP 400: %s", truncateStr(string(respBytes), 200))
		}

		if resp.StatusCode != http.StatusOK {
			return "", resp.StatusCode, false, fmt.Errorf("gemini HTTP %d: %s", resp.StatusCode, truncateStr(string(respBytes), 200))
		}

		var gResp geminiResponse
		if err := json.Unmarshal(respBytes, &gResp); err != nil {
			return "", resp.StatusCode, false, err
		}
		if gResp.Error != nil {
			return "", gResp.Error.Code, false, fmt.Errorf("gemini error: %s", gResp.Error.Message)
		}
		if len(gResp.Candidates) == 0 {
			return "", resp.StatusCode, false, errors.New("gemini mengembalikan kandidat kosong")
		}

		var textParts []string
		for _, p := range gResp.Candidates[0].Content.Parts {
			if !p.Thought && strings.TrimSpace(p.Text) != "" {
				textParts = append(textParts, p.Text)
			}
		}
		if len(textParts) == 0 {
			for _, p := range gResp.Candidates[0].Content.Parts {
				if strings.TrimSpace(p.Text) != "" {
					textParts = append(textParts, p.Text)
				}
			}
		}
		if len(textParts) == 0 {
			return "", resp.StatusCode, false, errors.New("gemini mengembalikan teks kosong")
		}
		return strings.Join(textParts, "\n"), resp.StatusCode, false, nil
	}

	return "", 0, false, errors.New("gemini gagal setelah percobaan ulang")
}

func parseGeminiIntentJSON(raw string) (*GeminiIntentResult, error) {
	cleaned := strings.TrimSpace(raw)
	cleaned = strings.TrimPrefix(cleaned, "```json")
	cleaned = strings.TrimPrefix(cleaned, "```")
	cleaned = strings.TrimSuffix(cleaned, "```")
	cleaned = strings.TrimSpace(cleaned)

	// Jika ada teks tambahan di luar kurung kurawal, ekstrak objek JSON pertama
	start := strings.Index(cleaned, "{")
	end := strings.LastIndex(cleaned, "}")
	if start >= 0 && end > start {
		cleaned = cleaned[start : end+1]
	}

	var res GeminiIntentResult
	if err := json.Unmarshal([]byte(cleaned), &res); err != nil {
		return nil, err
	}
	if res.Params == nil {
		res.Params = map[string]interface{}{}
	}
	res.Aksi = strings.TrimSpace(res.Aksi)
	for i := range res.DaftarAksi {
		res.DaftarAksi[i].Aksi = strings.TrimSpace(res.DaftarAksi[i].Aksi)
		if res.DaftarAksi[i].Params == nil {
			res.DaftarAksi[i].Params = map[string]interface{}{}
		}
	}
	return &res, nil
}

func truncateStr(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "..."
}

// truncateUTF8Bytes memotong string agar tidak melebihi maxBytes tanpa membelah karakter UTF-8 multi-byte.
func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) == 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	byteCount := 0
	for byteCount < len(s) {
		_, size := utf8.DecodeRuneInString(s[byteCount:])
		if byteCount+size > maxBytes {
			break
		}
		byteCount += size
	}
	return s[:byteCount]
}
