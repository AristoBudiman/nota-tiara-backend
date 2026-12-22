package asisten

import (
	"backend/internal/database"
	"backend/models"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type InternalAPIResponse struct {
	StatusCode  int
	Body        []byte
	ContentType string
	Filename    string
}

var internalHTTPClient = &http.Client{Timeout: 30 * time.Second}

func CallInternalAPI(ctx context.Context, method, path, token string, payload interface{}) (*InternalAPIResponse, error) {
	baseURL := currentConfig.InternalBaseURL()
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	fullURL := baseURL + path

	var bodyReader io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		bodyReader = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := internalHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, 15*1024*1024))
	if err != nil {
		return nil, err
	}

	filename := ""
	cd := resp.Header.Get("Content-Disposition")
	if idx := strings.Index(cd, "filename="); idx >= 0 {
		fn := strings.TrimSpace(cd[idx+len("filename="):])
		fn = strings.Trim(fn, `"'`)
		if semi := strings.Index(fn, ";"); semi > 0 {
			fn = strings.TrimSpace(fn[:semi])
		}
		filename = fn
	}

	return &InternalAPIResponse{
		StatusCode:  resp.StatusCode,
		Body:        data,
		ContentType: resp.Header.Get("Content-Type"),
		Filename:    filename,
	}, nil
}

// ReadKasSyncEnabled membaca pengaturan ENABLE_KAS_SYNC langsung dari tabel pengaturan_sistems (hanya baca, sesuai D1).
func ReadKasSyncEnabled() bool {
	if database.DB == nil {
		return false
	}
	var setting models.PengaturanSistem
	if err := database.DB.Where("key = ?", "ENABLE_KAS_SYNC").First(&setting).Error; err != nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(setting.Value), "true")
}

type RefToko struct {
	ID                uint   `json:"ID"`
	NamaToko          string `json:"NamaToko"`
	Alamat            string `json:"Alamat"`
	NoTelp            string `json:"NoTelp"`
	IsHarian          bool   `json:"IsHarian"`
	SiklusDua         bool   `json:"SiklusDua"`
	SiklusKamisSenin  bool   `json:"SiklusKamisSenin"`
	SiklusJumatSelasa bool   `json:"SiklusJumatSelasa"`
	SiklusSabtuRabu   bool   `json:"SiklusSabtuRabu"`
}

type RefBarang struct {
	ID              uint    `json:"ID"`
	NamaBarang      string  `json:"NamaBarang"`
	HargaDefault    float64 `json:"HargaDefault"`
	ResepID         *uint   `json:"resep_id"`
	MetodeKonversi  string  `json:"metode_konversi"`
	KebutuhanAdonan float64 `json:"kebutuhan_adonan"`
	MasaSimpan      int     `json:"masa_simpan"`
}

type RefKonversi struct {
	ID            uint    `json:"ID"`
	BahanID       uint    `json:"bahan_id"`
	NamaSatuan    string  `json:"nama_satuan"`
	NilaiKonversi float64 `json:"nilai_konversi"`
}

type RefBahan struct {
	ID             uint          `json:"ID"`
	NamaBahan      string        `json:"nama_bahan"`
	Satuan         string        `json:"satuan"`
	SatuanTerpilih string        `json:"satuan_terpilih"`
	Stok           float64       `json:"stok"`
	BatasMinimum   float64       `json:"batas_minimum"`
	HargaSaatIni   float64       `json:"harga_saat_ini"`
	Konversi       []RefKonversi `json:"konversi"`
}

type RefResep struct {
	ID            uint    `json:"ID"`
	NamaResep     string  `json:"nama_resep"`
	TargetGramasi float64 `json:"target_gramasi"`
}

type ReferenceData struct {
	Tokos   []RefToko
	Barangs []RefBarang
	Bahans  []RefBahan
	Reseps  []RefResep
}

func FetchReferenceData(ctx context.Context, uc UserContext) ReferenceData {
	var ref ReferenceData
	if r, err := CallInternalAPI(ctx, http.MethodGet, "/api/tokos", uc.Token, nil); err == nil && r.StatusCode == 200 {
		_ = json.Unmarshal(r.Body, &ref.Tokos)
	}
	if r, err := CallInternalAPI(ctx, http.MethodGet, "/api/barangs", uc.Token, nil); err == nil && r.StatusCode == 200 {
		_ = json.Unmarshal(r.Body, &ref.Barangs)
	}
	if r, err := CallInternalAPI(ctx, http.MethodGet, "/api/bahan", uc.Token, nil); err == nil && r.StatusCode == 200 {
		_ = json.Unmarshal(r.Body, &ref.Bahans)
	}
	if UserHasPermission(uc.Role, uc.Permissions, "manage_resep") {
		if r, err := CallInternalAPI(ctx, http.MethodGet, "/api/resep", uc.Token, nil); err == nil && r.StatusCode == 200 {
			_ = json.Unmarshal(r.Body, &ref.Reseps)
		}
	}
	return ref
}

func extractAPIError(resp *InternalAPIResponse) string {
	if resp == nil {
		return "tidak ada respons dari server"
	}
	var m map[string]interface{}
	if err := json.Unmarshal(resp.Body, &m); err == nil {
		if e, ok := m["error"].(string); ok && e != "" {
			return e
		}
		if msg, ok := m["message"].(string); ok && msg != "" {
			return msg
		}
	}
	return fmt.Sprintf("kesalahan server (HTTP %d)", resp.StatusCode)
}
