package models

import "time"

type AsistenTelegramLink struct {
	ID              uint      `gorm:"primaryKey" json:"id"`
	TelegramUserID  int64     `gorm:"uniqueIndex;not null" json:"telegram_user_id"`
	AdminID         uint      `gorm:"index;not null" json:"admin_id"`
	Dibuat          time.Time `gorm:"not null" json:"dibuat"`
	TerakhirDipakai time.Time `gorm:"not null" json:"terakhir_dipakai"`
}

func (AsistenTelegramLink) TableName() string {
	return "asisten_telegram_link"
}

type AsistenKodeHubung struct {
	ID          uint      `gorm:"primaryKey" json:"id"`
	Kode        string    `gorm:"size:16;uniqueIndex;not null" json:"kode"`
	AdminID     uint      `gorm:"index;not null" json:"admin_id"`
	Kedaluwarsa time.Time `gorm:"not null" json:"kedaluwarsa"`
	Dipakai     bool      `gorm:"default:false;not null" json:"dipakai"`
}

func (AsistenKodeHubung) TableName() string {
	return "asisten_kode_hubung"
}

type AsistenPending struct {
	ID          string    `gorm:"type:varchar(64);primaryKey" json:"id"`
	AdminID     uint      `gorm:"index;not null" json:"admin_id"`
	Kanal       string    `gorm:"size:32;not null" json:"kanal"`
	Status      string    `gorm:"size:32;not null;default:'pratinjau'" json:"status"`
	Aksi        string    `gorm:"size:100;not null" json:"aksi"`
	Payload     string    `gorm:"type:text;not null" json:"payload"`
	SidikData   string    `gorm:"type:text" json:"sidik_data"`
	Kedaluwarsa time.Time `gorm:"index;not null" json:"kedaluwarsa"`
	Dipakai     bool      `gorm:"default:false;not null" json:"dipakai"`
	Dibuat      time.Time `gorm:"not null" json:"dibuat"`
}

func (AsistenPending) TableName() string {
	return "asisten_pending"
}

type AsistenUpdateTelegram struct {
	UpdateID     int64     `gorm:"primaryKey;autoIncrement:false" json:"update_id"`
	DiprosesPada time.Time `gorm:"not null" json:"diproses_pada"`
}

func (AsistenUpdateTelegram) TableName() string {
	return "asisten_update_telegram"
}

type AsistenLog struct {
	ID              uint      `gorm:"primaryKey" json:"id"`
	Waktu           time.Time `gorm:"index;not null" json:"waktu"`
	AdminID         uint      `gorm:"index;not null" json:"admin_id"`
	Kanal           string    `gorm:"size:32;not null" json:"kanal"`
	InputTeks       string    `gorm:"type:text" json:"input_teks"`
	Aksi            string    `gorm:"size:100" json:"aksi"`
	Status          string    `gorm:"size:32;not null" json:"status"`
	KodeStatusRoute int       `gorm:"default:0" json:"kode_status_route"`
	RingkasanHasil  string    `gorm:"type:text" json:"ringkasan_hasil"`
}

func (AsistenLog) TableName() string {
	return "asisten_log"
}
