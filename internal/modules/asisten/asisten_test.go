package asisten

import (
	"backend/internal/config"
	"backend/internal/database"
	"backend/models"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/golang-jwt/jwt/v4"
	"gorm.io/gorm"
)

var testDBOnce sync.Once

func getTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	testDBOnce.Do(func() {
		if database.DB == nil {
			database.ConnectDB()
		}
	})
	if database.DB == nil {
		t.Fatal("database.DB nil")
	}
	tx := database.DB.Begin()
	if tx.Error != nil {
		t.Fatalf("gagal mulai transaksi test: %v", tx.Error)
	}
	t.Cleanup(func() {
		tx.Rollback()
	})
	return tx
}

func TestVerifyWebhookSecret(t *testing.T) {
	if VerifyWebhookSecret("", "") {
		t.Fatal("secret kosong harus ditolak")
	}
	if VerifyWebhookSecret("abc", "") {
		t.Fatal("expected kosong harus ditolak")
	}
	if VerifyWebhookSecret("", "rahasia123") {
		t.Fatal("provided kosong harus ditolak")
	}
	if VerifyWebhookSecret("salah", "rahasia123") {
		t.Fatal("secret salah harus ditolak")
	}
	if !VerifyWebhookSecret("rahasia123", "rahasia123") {
		t.Fatal("secret benar harus diterima")
	}
}

func TestWebhookHandlerRejectsInvalidSecret(t *testing.T) {
	prev := currentConfig
	defer func() { currentConfig = prev }()

	currentConfig = Config{
		AktifEnv:              "true",
		GeminiAPIKey:          "dummy-key",
		GeminiModel:           "dummy-model",
		TelegramWebhookSecret: "secret-uji-valid",
	}

	app := fiber.New()
	app.Post("/telegram/webhook", PostTelegramWebhookHandler)

	// Tanpa header secret -> 401
	req1 := httptest.NewRequest(http.MethodPost, "/telegram/webhook", strings.NewReader(`{"update_id":1}`))
	req1.Header.Set("Content-Type", "application/json")
	resp1, err := app.Test(req1)
	if err != nil {
		t.Fatal(err)
	}
	if resp1.StatusCode != http.StatusUnauthorized {
		t.Fatalf("tanpa secret harus 401, dapat %d", resp1.StatusCode)
	}

	// Secret salah -> 401
	req2 := httptest.NewRequest(http.MethodPost, "/telegram/webhook", strings.NewReader(`{"update_id":1}`))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("X-Telegram-Bot-Api-Secret-Token", "secret-salah")
	resp2, err := app.Test(req2)
	if err != nil {
		t.Fatal(err)
	}
	if resp2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("secret salah harus 401, dapat %d", resp2.StatusCode)
	}

	// Secret benar -> 200
	req3 := httptest.NewRequest(http.MethodPost, "/telegram/webhook", strings.NewReader(`{"update_id":1}`))
	req3.Header.Set("Content-Type", "application/json")
	req3.Header.Set("X-Telegram-Bot-Api-Secret-Token", "secret-uji-valid")
	resp3, err := app.Test(req3)
	if err != nil {
		t.Fatal(err)
	}
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("secret benar harus 200, dapat %d", resp3.StatusCode)
	}
}

func TestKodeHubungKedaluwarsaDanSekaliPakai(t *testing.T) {
	tx := getTestDB(t)
	now := time.Now()

	// Buat kode valid
	rec, err := BuatKodeHubung(tx, 1, now)
	if err != nil {
		t.Fatalf("BuatKodeHubung gagal: %v", err)
	}
	if len(rec.Kode) != 6 {
		t.Fatalf("panjang kode harus 6, dapat %d", len(rec.Kode))
	}

	// Uji kedaluwarsa (11 menit kemudian)
	if _, err := PakaiKodeHubung(tx, 900001, rec.Kode, now.Add(11*time.Minute)); err != ErrKodeKedaluwarsa {
		t.Fatalf("kode kedaluwarsa harus ErrKodeKedaluwarsa, dapat: %v", err)
	}

	// Pakai pertama kali saat masih berlaku -> sukses
	link, err := PakaiKodeHubung(tx, 900001, rec.Kode, now.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("PakaiKodeHubung pertama gagal: %v", err)
	}
	if link.AdminID != 1 || link.TelegramUserID != 900001 {
		t.Fatalf("link tidak sesuai: %+v", link)
	}

	// Pakai kedua kali -> ditolak (sekali pakai)
	if _, err := PakaiKodeHubung(tx, 900002, rec.Kode, now.Add(3*time.Minute)); err != ErrKodeSudahDipakai {
		t.Fatalf("kode sudah dipakai harus ErrKodeSudahDipakai, dapat: %v", err)
	}

	// Kode tidak ada -> ditolak
	if _, err := PakaiKodeHubung(tx, 900003, "ZZZZZZ", now); err != ErrKodeTidakValid {
		t.Fatalf("kode tidak ada harus ErrKodeTidakValid, dapat: %v", err)
	}
}

func TestGenerateTelegramJWT_KlaimDanPenolakanAkun(t *testing.T) {
	tx := getTestDB(t)
	now := time.Now()

	// Cari role yang ada
	var role models.Role
	if err := tx.Preload("Permissions").Where("nama_role = ?", "Sales").First(&role).Error; err != nil {
		t.Fatalf("role Sales tidak ditemukan: %v", err)
	}

	// 1. Buat akun aktif sementara
	activeAdmin := models.Admin{
		Username: "uji_asisten_jwt_aktif",
		Password: "x",
		Email:    "uji_asisten_jwt_aktif@example.invalid",
		RoleID:   role.ID,
	}
	if err := tx.Create(&activeAdmin).Error; err != nil {
		t.Fatalf("gagal buat admin uji: %v", err)
	}

	info, err := GenerateTelegramJWT(tx, activeAdmin.ID, now)
	if err != nil {
		t.Fatalf("GenerateTelegramJWT gagal untuk akun aktif: %v", err)
	}

	// Parse token dengan config.JwtSecret dan verifikasi klaim persis sama dengan LoginAdmin
	parsed, err := jwt.Parse(info.Token, func(tok *jwt.Token) (interface{}, error) {
		return config.JwtSecret, nil
	})
	if err != nil || !parsed.Valid {
		t.Fatalf("token JWT tidak valid: %v", err)
	}
	claims, ok := parsed.Claims.(jwt.MapClaims)
	if !ok {
		t.Fatal("claims bukan MapClaims")
	}

	// Cek 4 klaim persis: admin_id, role, permissions, exp
	if len(claims) != 4 {
		t.Fatalf("jumlah klaim harus 4 (sama seperti LoginAdmin), dapat %d: %+v", len(claims), claims)
	}
	if uint(claims["admin_id"].(float64)) != activeAdmin.ID {
		t.Fatalf("admin_id tidak cocok: %v", claims["admin_id"])
	}
	if claims["role"].(string) != role.NamaRole {
		t.Fatalf("role tidak cocok: %v", claims["role"])
	}
	permsRaw, ok := claims["permissions"].([]interface{})
	if !ok || len(permsRaw) != len(role.Permissions) {
		t.Fatalf("permissions tidak cocok: got %v, want %d", claims["permissions"], len(role.Permissions))
	}
	expUnix := int64(claims["exp"].(float64))
	wantExp := now.Add(5 * time.Minute).Unix()
	if expUnix != wantExp {
		t.Fatalf("exp harus 5 menit (%d), dapat %d", wantExp, expUnix)
	}

	// 2. Akun terkunci (locked_until di masa depan) -> ditolak
	futureLock := now.Add(2 * time.Hour)
	lockedAdmin := models.Admin{
		Username:    "uji_asisten_jwt_locked",
		Password:    "x",
		Email:       "uji_asisten_jwt_locked@example.invalid",
		RoleID:      role.ID,
		LockedUntil: &futureLock,
	}
	if err := tx.Create(&lockedAdmin).Error; err != nil {
		t.Fatalf("gagal buat admin terkunci: %v", err)
	}
	if _, err := GenerateTelegramJWT(tx, lockedAdmin.ID, now); err != ErrAkunTerkunci {
		t.Fatalf("akun terkunci harus ErrAkunTerkunci, dapat: %v", err)
	}

	// 3. Akun terhapus / tidak ada -> ditolak
	if err := tx.Delete(&activeAdmin).Error; err != nil {
		t.Fatalf("gagal hapus admin uji: %v", err)
	}
	if _, err := GenerateTelegramJWT(tx, activeAdmin.ID, now); err != ErrAkunTidakDitemukan {
		t.Fatalf("akun terhapus harus ErrAkunTidakDitemukan, dapat: %v", err)
	}
}

func TestSaklarAsistenAktif(t *testing.T) {
	prev := currentConfig
	defer func() { currentConfig = prev }()

	// Konfigurasi tidak aktif
	cases := []Config{
		{AktifEnv: "false", GeminiAPIKey: "k", GeminiModel: "m"},
		{AktifEnv: "", GeminiAPIKey: "k", GeminiModel: "m"},
		{AktifEnv: "true", GeminiAPIKey: "", GeminiModel: "m"},
		{AktifEnv: "true", GeminiAPIKey: "k", GeminiModel: ""},
	}
	for i, c := range cases {
		if c.IsAktif() {
			t.Fatalf("case %d harus nonaktif", i)
		}
	}

	validCfg := Config{AktifEnv: "true", GeminiAPIKey: "k", GeminiModel: "m"}
	if !validCfg.IsAktif() {
		t.Fatal("validCfg harus aktif")
	}

	// Uji endpoint saat ASISTEN_AKTIF=false
	currentConfig = Config{
		AktifEnv:              "false",
		GeminiAPIKey:          "k",
		GeminiModel:           "m",
		TelegramWebhookSecret: "sec",
	}

	app := fiber.New()
	api := app.Group("/api", func(c *fiber.Ctx) error {
		c.Locals("admin_id", uint(1))
		c.Locals("role", "Superadmin")
		c.Locals("permissions", []string{})
		return c.Next()
	})
	RegisterRoutes(app, api)

	// /api/asisten/status -> 200 {aktif: false}
	respStatus, _ := app.Test(httptest.NewRequest(http.MethodGet, "/api/asisten/status", nil))
	if respStatus.StatusCode != 200 {
		t.Fatalf("status harus 200, dapat %d", respStatus.StatusCode)
	}
	var st map[string]bool
	_ = json.NewDecoder(respStatus.Body).Decode(&st)
	if st["aktif"] {
		t.Fatal("aktif harus false")
	}

	// Endpoint lain harus menolak dengan 503 "Asisten sedang dimatikan"
	endpoints := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/asisten/pesan", `{"pesan":"halo"}`},
		{http.MethodPost, "/api/asisten/suara", ``},
		{http.MethodPost, "/api/asisten/konfirmasi/abc", `{"aksi":"simpan"}`},
		{http.MethodPost, "/api/asisten/telegram/kode", ``},
	}
	for _, ep := range endpoints {
		req := httptest.NewRequest(ep.method, ep.path, strings.NewReader(ep.body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("%s saat nonaktif harus 503, dapat %d", ep.path, resp.StatusCode)
		}
	}

	// Webhook dengan secret valid saat nonaktif -> 503 dan tidak memproses
	reqW := httptest.NewRequest(http.MethodPost, "/telegram/webhook", strings.NewReader(`{"update_id":99}`))
	reqW.Header.Set("Content-Type", "application/json")
	reqW.Header.Set("X-Telegram-Bot-Api-Secret-Token", "sec")
	respW, _ := app.Test(reqW)
	if respW.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("webhook saat nonaktif harus 503, dapat %d", respW.StatusCode)
	}

	// ProcessTelegramUpdateWith saat nonaktif -> tidak mengirim pesan apa pun
	mock := &mockTelegramSender{}
	ProcessTelegramUpdateWith(context.Background(), nil, currentConfig, mock, TelegramUpdate{
		UpdateID: 12345,
		Message: &TelegramMessage{
			Chat: &TelegramChat{ID: 1, Type: "private"},
			From: &TelegramUser{ID: 1},
			Text: "/start",
		},
	})
	if len(mock.sentMessages) != 0 {
		t.Fatalf("bot tidak boleh memproses pesan saat nonaktif, terkirim %d", len(mock.sentMessages))
	}
}

func TestGeminiThinkingFallback(t *testing.T) {
	var seenLevels []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]interface{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		genCfg, _ := body["generationConfig"].(map[string]interface{})
		tc, hasTC := genCfg["thinkingConfig"].(map[string]interface{})
		level := "none"
		if hasTC {
			level, _ = tc["thinkingLevel"].(string)
		}
		seenLevels = append(seenLevels, level)
		if level == "low" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Invalid thinkingLevel low"}}`))
			return
		}
		if level == "minimal" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Unknown name thinkingConfig"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"{\"aksi\":\"tanya_balik\",\"pertanyaan\":\"Ada yang bisa dibantu?\"}"}]}}]}`))
	}))
	defer srv.Close()

	client := NewGeminiClient("test-key", "test-model")
	client.BaseURL = srv.URL

	res, err := client.ParseIntent(context.Background(), "sys", "halo", nil, "")
	if err != nil {
		t.Fatalf("ParseIntent gagal: %v", err)
	}
	if res.Aksi != "tanya_balik" {
		t.Fatalf("aksi salah: %s", res.Aksi)
	}
	if strings.Join(seenLevels, ",") != "low,minimal,none" {
		t.Fatalf("urutan fallback salah: %v", seenLevels)
	}
}

func TestAdminRateLimiter(t *testing.T) {
	rl := NewAdminRateLimiter(10, time.Minute)
	base := time.Now()
	for i := 0; i < 10; i++ {
		if !rl.Allow(1, base.Add(time.Duration(i)*time.Second)) {
			t.Fatalf("permintaan ke-%d harus diizinkan", i+1)
		}
	}
	if rl.Allow(1, base.Add(20*time.Second)) {
		t.Fatal("permintaan ke-11 dalam 1 menit harus ditolak")
	}
	// Admin lain tetap bisa
	if !rl.Allow(2, base.Add(20*time.Second)) {
		t.Fatal("admin lain harus tetap diizinkan")
	}
	// Setelah lewat 1 menit, diizinkan lagi
	if !rl.Allow(1, base.Add(65*time.Second)) {
		t.Fatal("setelah window lewat harus diizinkan lagi")
	}
}

type mockTelegramSender struct {
	sentMessages []string
	sentDocs     []string
}

func (m *mockTelegramSender) SendMessage(_ context.Context, _ int64, text string, _ *InlineKeyboardMarkup) error {
	m.sentMessages = append(m.sentMessages, text)
	return nil
}
func (m *mockTelegramSender) EditMessageReplyMarkup(_ context.Context, _ int64, _ int64) error { return nil }
func (m *mockTelegramSender) AnswerCallbackQuery(_ context.Context, _, _ string) error         { return nil }
func (m *mockTelegramSender) SendDocument(_ context.Context, _ int64, filename string, _ []byte, _ string) error {
	m.sentDocs = append(m.sentDocs, filename)
	return nil
}
func (m *mockTelegramSender) GetFile(_ context.Context, _ string) (string, error)   { return "", nil }
func (m *mockTelegramSender) DownloadFile(_ context.Context, _ string) ([]byte, error) { return nil, nil }

func TestRegistryTidakMemuatKelompokC(t *testing.T) {
	all := AllActions()
	if len(all) == 0 {
		t.Fatal("registry tidak boleh kosong")
	}
	for _, a := range all {
		upperRoute := strings.ToUpper(a.Route)
		for _, forbidden := range ForbiddenKelompokCRoutes {
			if strings.Contains(upperRoute, strings.ToUpper(forbidden)) {
				t.Fatalf("aksi %s memuat route Kelompok C terlarang: %s (cocok %s)", a.Nama, a.Route, forbidden)
			}
		}
		lowerName := strings.ToLower(a.Nama)
		for _, bad := range []string{"tutup_buku", "saklar", "admin", "role", "permission", "skripsi", "reorder"} {
			if strings.Contains(lowerName, bad) {
				t.Fatalf("nama aksi terlarang ditemukan di registry: %s", a.Nama)
			}
		}
		for _, exactBad := range []string{"tulis_hapus_toko", "tulis_hapus_barang", "tulis_hapus_bahan", "tulis_hapus_satuan", "tulis_hapus_resep", "tulis_hapus_komposit"} {
			if lowerName == exactBad {
				t.Fatalf("nama aksi terlarang ditemukan di registry: %s", a.Nama)
			}
		}
	}
}

func TestRegistryFilterIzin(t *testing.T) {
	all := AllActions()

	// 1. Superadmin -> semua aksi lolos
	superAllowed := FilterActionsForUser("Superadmin", nil)
	if len(superAllowed) != len(all) {
		t.Fatalf("Superadmin harus dapat semua %d aksi, dapat %d", len(all), len(superAllowed))
	}

	// 2. Sales -> hanya sesuai daftar permission Sales + route tanpa RequirePermission
	salesPerms := []string{
		"app_nota", "manage_nota_jual", "view_riwayat_nota",
		"view_riwayat_pesanan", "view_dashboard_sales",
	}
	salesAllowed := FilterActionsForUser("Sales", salesPerms)
	salesMap := map[string]bool{}
	for _, a := range salesAllowed {
		salesMap[a.Nama] = true
	}
	mustAllowSales := []string{
		"baca_notas", "baca_detail_nota", "baca_dashboard_sales",
		"baca_kunjungan_toko", "baca_pesanan_riwayat", "baca_pesanan_detail",
		"baca_bahan", "baca_toko", "baca_barang", "baca_profil_usaha",
	}
	for _, name := range mustAllowSales {
		if !salesMap[name] {
			t.Fatalf("Sales seharusnya boleh mengakses %s", name)
		}
	}
	mustDenySales := []string{
		"baca_kas", "baca_aset_live", "baca_pembelian", "baca_opname",
		"baca_rangkuman", "baca_catatan_besar", "baca_produksi_masak",
		"baca_sampah", "export_catatan_besar", "export_catatan_pesanan",
	}
	for _, name := range mustDenySales {
		if salesMap[name] {
			t.Fatalf("Sales TIDAK boleh mengakses %s", name)
		}
	}

	// 3. Daftar permission kosong -> hanya aksi tanpa RequirePermission
	emptyAllowed := FilterActionsForUser("Tamu", []string{})
	for _, a := range emptyAllowed {
		if len(a.PermissionsAny) > 0 {
			t.Fatalf("User tanpa permission tidak boleh dapat aksi berizin: %s (%v)", a.Nama, a.PermissionsAny)
		}
	}
	if len(emptyAllowed) != 4 {
		t.Fatalf("User tanpa permission seharusnya hanya dapat 4 aksi baca publik-auth, dapat %d", len(emptyAllowed))
	}
}

func TestFormatRupiahDanFuzzyMatch(t *testing.T) {
	if got := FormatRupiah(1250000); got != "Rp 1.250.000" {
		t.Fatalf("FormatRupiah salah: %s", got)
	}
	if got := FormatRupiah(-50000); got != "-Rp 50.000" {
		t.Fatalf("FormatRupiah negatif salah: %s", got)
	}

	cands := []MatchCandidate{
		{ID: 1, Name: "Toko Maju Jaya"},
		{ID: 2, Name: "Toko Maju Bersama"},
		{ID: 3, Name: "Bakery Berkah Solo"},
	}
	// Cocokkan nama toleran salah ketik
	hit, amb := MatchEntity("bakery berkah sloo", cands)
	if hit == nil || hit.ID != 3 {
		t.Fatalf("seharusnya cocok Bakery Berkah Solo, got hit=%+v amb=%+v", hit, amb)
	}
	// Ambigu: dua toko mirip "Toko Maju"
	hit2, amb2 := MatchEntity("Toko Maju", cands)
	if hit2 != nil || len(amb2) < 2 {
		t.Fatalf("seharusnya ambigu untuk 'Toko Maju', got hit=%+v amb=%+v", hit2, amb2)
	}
}

func TestGeminiInlineAudioPayload(t *testing.T) {
	var receivedMime, receivedData string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body geminiRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("gagal decode request: %v", err)
		}
		for _, p := range body.Contents[0].Parts {
			if p.InlineData != nil {
				receivedMime = p.InlineData.MimeType
				receivedData = p.InlineData.Data
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"{\"aksi\":\"baca_kas\",\"params\":{},\"transkrip\":\"Berapa saldo kas sekarang?\"}"}]}}]}`))
	}))
	defer srv.Close()

	client := NewGeminiClient("test-key", "test-model")
	client.BaseURL = srv.URL
	rawOGG := []byte("OggS\x00\x02test-opus")
	res, err := client.ParseIntent(context.Background(), "sys", "", rawOGG, "audio/ogg")
	if err != nil {
		t.Fatalf("ParseIntent audio gagal: %v", err)
	}
	if receivedMime != "audio/ogg" || receivedData == "" {
		t.Fatalf("inlineData audio tidak terkirim benar: mime=%q len=%d", receivedMime, len(receivedData))
	}
	if res.Aksi != "baca_kas" || res.Transkrip != "Berapa saldo kas sekarang?" {
		t.Fatalf("hasil parse audio tidak sesuai: %+v", res)
	}
}


