package asisten

import (
	"backend/internal/database"
	"backend/models"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
)

const kodeHubungAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

var (
	ErrKodeTidakValid  = errors.New("kode hubung tidak ditemukan")
	ErrKodeSudahDipakai = errors.New("kode hubung sudah pernah dipakai")
	ErrKodeKedaluwarsa = errors.New("kode hubung sudah kedaluwarsa")
)

func generateRandomCode(length int) (string, error) {
	b := make([]byte, length)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	out := make([]byte, length)
	for i := 0; i < length; i++ {
		out[i] = kodeHubungAlphabet[int(b[i])%len(kodeHubungAlphabet)]
	}
	return string(out), nil
}

func generateUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func BuatKodeHubung(db *gorm.DB, adminID uint, now time.Time) (*models.AsistenKodeHubung, error) {
	if db == nil {
		db = database.DB
	}
	for attempt := 0; attempt < 5; attempt++ {
		kode, err := generateRandomCode(6)
		if err != nil {
			return nil, err
		}
		rec := models.AsistenKodeHubung{
			Kode:        kode,
			AdminID:     adminID,
			Kedaluwarsa: now.Add(10 * time.Minute),
			Dipakai:     false,
		}
		if err := db.Create(&rec).Error; err == nil {
			return &rec, nil
		}
	}
	return nil, errors.New("gagal membuat kode hubung unik")
}

func PakaiKodeHubung(db *gorm.DB, telegramUserID int64, kode string, now time.Time) (*models.AsistenTelegramLink, error) {
	if db == nil {
		db = database.DB
	}
	kode = strings.ToUpper(strings.TrimSpace(kode))
	if kode == "" {
		return nil, ErrKodeTidakValid
	}

	var link *models.AsistenTelegramLink
	err := db.Transaction(func(tx *gorm.DB) error {
		var rec models.AsistenKodeHubung
		if err := tx.Where("kode = ?", kode).First(&rec).Error; err != nil {
			return ErrKodeTidakValid
		}
		if rec.Dipakai {
			return ErrKodeSudahDipakai
		}
		if !rec.Kedaluwarsa.After(now) {
			return ErrKodeKedaluwarsa
		}

		res := tx.Model(&models.AsistenKodeHubung{}).
			Where("id = ? AND dipakai = ?", rec.ID, false).
			Update("dipakai", true)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrKodeSudahDipakai
		}

		var existing models.AsistenTelegramLink
		if err := tx.Where("telegram_user_id = ?", telegramUserID).First(&existing).Error; err == nil {
			existing.AdminID = rec.AdminID
			existing.TerakhirDipakai = now
			if err := tx.Save(&existing).Error; err != nil {
				return err
			}
			link = &existing
			return nil
		}

		newLink := models.AsistenTelegramLink{
			TelegramUserID:  telegramUserID,
			AdminID:         rec.AdminID,
			Dibuat:          now,
			TerakhirDipakai: now,
		}
		if err := tx.Create(&newLink).Error; err != nil {
			return err
		}
		link = &newLink
		return nil
	})
	if err != nil {
		return nil, err
	}
	return link, nil
}

func PutusTelegramLink(db *gorm.DB, telegramUserID int64) (bool, error) {
	if db == nil {
		db = database.DB
	}
	res := db.Where("telegram_user_id = ?", telegramUserID).Delete(&models.AsistenTelegramLink{})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

func CariTelegramLink(db *gorm.DB, telegramUserID int64) (*models.AsistenTelegramLink, error) {
	if db == nil {
		db = database.DB
	}
	var link models.AsistenTelegramLink
	if err := db.Where("telegram_user_id = ?", telegramUserID).First(&link).Error; err != nil {
		return nil, err
	}
	return &link, nil
}
