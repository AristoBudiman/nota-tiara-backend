package shared

import (
	"backend/models"

	"gorm.io/gorm"
)

// ==========================================
// HELPER SALDO KAS MASTER
// ==========================================

func TambahSaldoKas(tx *gorm.DB, nominal float64) error {
	var master models.MasterKas
	if err := tx.First(&master, 1).Error; err != nil {
		master = models.MasterKas{ID: 1, Saldo: nominal}
		return tx.Create(&master).Error
	}
	return tx.Model(&master).UpdateColumn("saldo", gorm.Expr("saldo + ?", nominal)).Error
}

func KurangiSaldoKas(tx *gorm.DB, nominal float64) error {
	var master models.MasterKas
	if err := tx.First(&master, 1).Error; err != nil {
		master = models.MasterKas{ID: 1, Saldo: -nominal}
		return tx.Create(&master).Error
	}
	return tx.Model(&master).UpdateColumn("saldo", gorm.Expr("saldo - ?", nominal)).Error
}
