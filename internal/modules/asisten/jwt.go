package asisten

import (
	"backend/internal/config"
	"backend/internal/database"
	"backend/models"
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v4"
	"gorm.io/gorm"
)

var (
	ErrAkunTidakDitemukan = errors.New("akun tidak ditemukan atau sudah dihapus")
	ErrAkunTerkunci       = errors.New("akun sedang terkunci")
)

type AdminAuthInfo struct {
	Admin       models.Admin
	RoleName    string
	Permissions []string
	Token       string
}

// GenerateTelegramJWT membuat token JWT berumur 5 menit untuk admin dengan klaim persis sama seperti LoginAdmin.
func GenerateTelegramJWT(db *gorm.DB, adminID uint, now time.Time) (*AdminAuthInfo, error) {
	if db == nil {
		db = database.DB
	}
	var admin models.Admin
	if err := db.Preload("Role").Preload("Role.Permissions").First(&admin, adminID).Error; err != nil {
		return nil, ErrAkunTidakDitemukan
	}
	if admin.LockedUntil != nil && admin.LockedUntil.After(now) {
		return nil, ErrAkunTerkunci
	}

	perms := make([]string, 0, len(admin.Role.Permissions))
	for _, p := range admin.Role.Permissions {
		perms = append(perms, p.Kode)
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"admin_id":    admin.ID,
		"role":        admin.Role.NamaRole,
		"permissions": perms,
		"exp":         now.Add(5 * time.Minute).Unix(),
	})

	tokenString, err := token.SignedString(config.JwtSecret)
	if err != nil {
		return nil, err
	}

	return &AdminAuthInfo{
		Admin:       admin,
		RoleName:    admin.Role.NamaRole,
		Permissions: perms,
		Token:       tokenString,
	}, nil
}
