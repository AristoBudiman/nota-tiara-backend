package auth

import (
	"backend/internal/database"
	"fmt"
	"time"

	"backend/models"
	"github.com/gofiber/fiber/v2"
	"golang.org/x/crypto/bcrypt"
)

// CreateAdmin godoc
// @Summary Buat Akun Pengguna Baru
// @Description Endpoint khusus Superadmin untuk membuat akun pengguna (Admin/Sales/Dapur).
// @Tags 01. Authentication
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param payload body map[string]string true "Data user (username, password, role)"
// @Success 200 {object} models.MessageResponse "Akun berhasil dibuat"
// @Router /api/admins [post]
func CreateAdmin(c *fiber.Ctx) error {
	var input struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Email    string `json:"email"`
		RoleID   uint   `json:"role_id"`
	}

	if err := c.BodyParser(&input); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Format data salah"})
	}

	if input.RoleID == 0 || (input.Email == "" && input.Username == "") {
		return c.Status(400).JSON(fiber.Map{"error": "Minimal Email ATAU Username harus diisi, serta Role wajib dipilih"})
	}

	if input.Username == "" {
		input.Username = fmt.Sprintf("google_user_%d", time.Now().UnixNano())
	}
	if input.Password == "" {
		input.Password = fmt.Sprintf("rand_pass_%d", time.Now().UnixNano())
	}

	// Cek apakah username sudah ada
	var existingAdmin models.Admin
	if err := database.DB.Where("username = ?", input.Username).First(&existingAdmin).Error; err == nil {
		return c.Status(400).JSON(fiber.Map{"error": "Username sudah digunakan"})
	}

	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(input.Password), bcrypt.DefaultCost)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Gagal mengamankan password"})
	}

	admin := models.Admin{
		Username: input.Username,
		Password: string(hashedPassword),
		Email:    input.Email,
		RoleID:   input.RoleID,
	}

	if err := database.DB.Create(&admin).Error; err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Gagal membuat akun: " + err.Error()})
	}

	return c.JSON(fiber.Map{"message": "Akun berhasil dibuat!"})
}

// UpdateAdmin godoc
// @Summary Update Akun Pengguna
// @Description Endpoint khusus Superadmin untuk mengubah role/password pengguna. Kosongkan password jika tidak ingin diganti.
// @Tags 01. Authentication
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path int true "ID Admin"
// @Param payload body map[string]string true "Data user (username, password, role)"
// @Success 200 {object} models.MessageResponse "Akun berhasil diperbarui"
// @Router /api/admins/{id} [put]
func UpdateAdmin(c *fiber.Ctx) error {
	id := c.Params("id")
	var input struct {
		Username string `json:"username"`
		Password string `json:"password"` // Opsional
		Email    string `json:"email"`    // Opsional
		RoleID   uint   `json:"role_id"`
	}

	if err := c.BodyParser(&input); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Format data salah"})
	}

	var admin models.Admin
	if err := database.DB.Preload("Role").First(&admin, id).Error; err != nil {
		return c.Status(404).JSON(fiber.Map{"error": "Akun tidak ditemukan"})
	}

	if input.Username == "" {
		input.Username = admin.Username // Pertahankan username lama jika dikosongkan
	}

	// Cek username bentrok (opsional tapi baik)
	var existingAdmin models.Admin
	if err := database.DB.Where("username = ? AND id != ?", input.Username, id).First(&existingAdmin).Error; err == nil {
		return c.Status(400).JSON(fiber.Map{"error": "Username sudah digunakan akun lain"})
	}

	// Proteksi: Superadmin tidak boleh mengubah / menurunkan rolenya sendiri
	currentUserID := c.Locals("admin_id").(uint)
	if admin.ID == currentUserID && input.RoleID != admin.RoleID {
		return c.Status(400).JSON(fiber.Map{"error": "Anda tidak boleh mengubah role Anda sendiri!"})
	}

	// Update field
	admin.Username = input.Username
	admin.RoleID = input.RoleID
	
	if input.Email != "" {
		admin.Email = input.Email
	}

	// Reset lockout status whenever superadmin updates the account (Manual Unlock)
	admin.FailedLoginAttempts = 0
	admin.LockedUntil = nil

	if input.Password != "" {
		hashedPassword, err := bcrypt.GenerateFromPassword([]byte(input.Password), bcrypt.DefaultCost)
		if err != nil {
			return c.Status(500).JSON(fiber.Map{"error": "Gagal mengamankan password"})
		}
		admin.Password = string(hashedPassword)
	}

	if err := database.DB.Save(&admin).Error; err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Gagal memperbarui akun: " + err.Error()})
	}

	return c.JSON(fiber.Map{"message": "Akun berhasil diperbarui!"})
}

// DeleteAdmin godoc
// @Summary Hapus Akun Pengguna
// @Description Endpoint khusus Superadmin untuk menghapus pengguna.
// @Tags 01. Authentication
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path int true "ID Admin"
// @Success 200 {object} models.MessageResponse "Akun dihapus"
// @Router /api/admins/{id} [delete]
func DeleteAdmin(c *fiber.Ctx) error {
	id := c.Params("id")
	
	// Cegah hapus diri sendiri
	currentUserID := c.Locals("admin_id").(uint)
	
	var admin models.Admin
	if err := database.DB.Preload("Role").First(&admin, id).Error; err != nil {
		return c.Status(404).JSON(fiber.Map{"error": "Akun tidak ditemukan"})
	}

	if admin.Role.NamaRole == "Superadmin" {
		return c.Status(400).JSON(fiber.Map{"error": "Akun dengan role Superadmin tidak boleh dihapus melalui aplikasi!"})
	}

	if admin.ID == currentUserID {
		return c.Status(400).JSON(fiber.Map{"error": "Tidak bisa menghapus akun Anda sendiri!"})
	}

	if err := database.DB.Delete(&admin).Error; err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Gagal menghapus akun: " + err.Error()})
	}

	return c.JSON(fiber.Map{"message": "Akun berhasil dihapus!"})
}

// GetProfile godoc
// @Summary Ambil Profil Diri Sendiri
// @Description Endpoint untuk user mengambil data username dan role nya sendiri.
// @Tags 01. Authentication
// @Accept json
// @Produce json
// @Security BearerAuth
// @Success 200 {object} map[string]interface{}
// @Router /api/profile [get]
func GetProfile(c *fiber.Ctx) error {
	currentUserID := c.Locals("admin_id").(uint)
	var admin models.Admin
	if err := database.DB.Preload("Role").First(&admin, currentUserID).Error; err != nil {
		return c.Status(404).JSON(fiber.Map{"error": "User tidak ditemukan"})
	}

	return c.JSON(fiber.Map{
		"username": admin.Username,
		"email":    admin.Email,
		"role":     admin.Role.NamaRole,
	})
}

// UpdateProfile godoc
// @Summary Ubah Profil Diri Sendiri
// @Description Endpoint untuk user mengubah username atau password nya sendiri.
// @Tags 01. Authentication
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param payload body map[string]string true "Data user (username, password)"
// @Success 200 {object} models.MessageResponse
// @Router /api/profile [put]
func UpdateProfile(c *fiber.Ctx) error {
	currentUserID := c.Locals("admin_id").(uint)
	var input struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}

	if err := c.BodyParser(&input); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Format data salah"})
	}

	// Cek bentrok username
	if input.Username != "" {
		var existing models.Admin
		if err := database.DB.Where("username = ? AND id != ?", input.Username, currentUserID).First(&existing).Error; err == nil {
			return c.Status(400).JSON(fiber.Map{"error": "Username sudah digunakan oleh pengguna lain"})
		}
	}

	var admin models.Admin
	if err := database.DB.First(&admin, currentUserID).Error; err != nil {
		return c.Status(404).JSON(fiber.Map{"error": "User tidak ditemukan"})
	}

	if input.Username != "" {
		admin.Username = input.Username
	}

	if input.Password != "" {
		hashed, err := bcrypt.GenerateFromPassword([]byte(input.Password), bcrypt.DefaultCost)
		if err != nil {
			return c.Status(500).JSON(fiber.Map{"error": "Gagal memproses password"})
		}
		admin.Password = string(hashed)
	}

	if err := database.DB.Save(&admin).Error; err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Gagal menyimpan profil: " + err.Error()})
	}

	return c.JSON(fiber.Map{"message": "Profil Anda berhasil diperbarui! Silakan gunakan kredensial baru saat login."})
}
