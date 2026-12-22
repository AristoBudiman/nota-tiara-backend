package auth

import (
	"backend/internal/config"
	"backend/internal/database"
	"backend/models"
	"encoding/json"
	"net/http"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/golang-jwt/jwt/v4"
	"golang.org/x/crypto/bcrypt"
)

// LoginAdmin godoc
// @Summary Autentikasi User (Login)
// @Description Endpoint publik untuk mendapatkan JWT Token berdasarkan kredensial Superadmin atau Sales.
// @Tags 01. Authentication
// @Accept json
// @Produce json
// @Param payload body map[string]string true "Format JSON dengan key: username, password"
// @Success 200 {object} map[string]interface{} "Login sukses beserta token"
// @Failure 401 {object} map[string]interface{} "Username atau Password salah"
// @Router /login [post]
func LoginAdmin(c *fiber.Ctx) error {
	var input struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}

	if err := c.BodyParser(&input); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Input tidak valid"})
	}

	var admin models.Admin
	if err := database.DB.Preload("Role").Preload("Role.Permissions").Where("username = ?", input.Username).First(&admin).Error; err != nil {
		time.Sleep(1 * time.Second) // Honeypot delay
		return c.Status(401).JSON(fiber.Map{"error": "Username atau Password salah"})
	}

	// BLOKIR LOGIN MANUAL JIKA AKUN ADALAH AKUN GOOGLE
	if admin.Email != "" {
		time.Sleep(1 * time.Second) // Delay jebakan
		return c.Status(401).JSON(fiber.Map{"error": "Akun ini terdaftar sebagai akun Google. Silakan gunakan tombol Sign in with Google!"})
	}

	// Cek Lockout
	if admin.LockedUntil != nil && admin.LockedUntil.After(time.Now()) {
		return c.Status(403).JSON(fiber.Map{"error": "Akun terkunci karena banyak percobaan gagal. Hubungi Superadmin."})
	}

	// Cek Password Hash vs Password Input
	if err := bcrypt.CompareHashAndPassword([]byte(admin.Password), []byte(input.Password)); err != nil {
		admin.FailedLoginAttempts += 1
		if admin.FailedLoginAttempts >= 5 {
			lockTime := time.Now().Add(24 * time.Hour)
			admin.LockedUntil = &lockTime
		}
		database.DB.Save(&admin)
		time.Sleep(1 * time.Second) // Honeypot delay
		return c.Status(401).JSON(fiber.Map{"error": "Username atau Password salah"})
	}

	// Reset Lockout jika sukses
	if admin.FailedLoginAttempts > 0 || admin.LockedUntil != nil {
		admin.FailedLoginAttempts = 0
		admin.LockedUntil = nil
		database.DB.Save(&admin)
	}

	// Ekstrak list permissions
	var perms []string
	for _, p := range admin.Role.Permissions {
		perms = append(perms, p.Kode)
	}

	// Jika sukses, buat token JWT
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"admin_id":    admin.ID,
		"role":        admin.Role.NamaRole, // Pertahankan nama role (opsional untuk frontend)
		"permissions": perms,               // Simpan array permission ke token
		"exp":         time.Now().Add(time.Hour * 24).Unix(), // Berlaku 24 jam
	})

	tokenString, err := token.SignedString(config.JwtSecret)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Gagal membuat token"})
	}

	return c.JSON(fiber.Map{
		"message":     "Login sukses",
		"token":       tokenString,
		"role":        admin.Role.NamaRole,
		"permissions": perms,
	})
}

// LoginGoogle godoc
// @Summary Autentikasi User via Google Sign-In
// @Description Endpoint untuk login menggunakan ID Token dari Google.
// @Tags 01. Authentication
// @Accept json
// @Produce json
// @Param payload body map[string]string true "Format JSON dengan key: token"
// @Success 200 {object} map[string]interface{} "Login sukses beserta token"
// @Failure 401 {object} map[string]interface{} "Akses Ditolak"
// @Router /login/google [post]
func LoginGoogle(c *fiber.Ctx) error {
	var input struct {
		Token string `json:"token"`
	}

	if err := c.BodyParser(&input); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Input tidak valid"})
	}

	// 1. Verifikasi Token ke Google
	resp, err := http.Get("https://oauth2.googleapis.com/tokeninfo?id_token=" + input.Token)
	if err != nil || resp.StatusCode != http.StatusOK {
		return c.Status(401).JSON(fiber.Map{"error": "Token Google tidak valid"})
	}
	defer resp.Body.Close()

	var googleClaims struct {
		Email string `json:"email"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&googleClaims); err != nil || googleClaims.Email == "" {
		return c.Status(401).JSON(fiber.Map{"error": "Gagal membaca email dari Google"})
	}

	// 2. Cari Email di Database (Whitelist)
	var admin models.Admin
	if err := database.DB.Preload("Role").Preload("Role.Permissions").Where("email = ?", googleClaims.Email).First(&admin).Error; err != nil {
		// Logika Bypass: Akun terkunci tidak masalah untuk Google Login!
		return c.Status(401).JSON(fiber.Map{"error": "Akses Ditolak. Email Anda belum didaftarkan oleh Superadmin."})
	}

	// Ekstrak list permissions
	var perms []string
	for _, p := range admin.Role.Permissions {
		perms = append(perms, p.Kode)
	}

	// Jika sukses, buat token JWT aplikasi kita
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"admin_id":    admin.ID,
		"role":        admin.Role.NamaRole,
		"permissions": perms,
		"exp":         time.Now().Add(time.Hour * 24).Unix(),
	})

	tokenString, err := token.SignedString(config.JwtSecret)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Gagal membuat token"})
	}

	return c.JSON(fiber.Map{
		"message":     "Login Google sukses",
		"token":       tokenString,
		"role":        admin.Role.NamaRole,
		"permissions": perms,
	})
}
