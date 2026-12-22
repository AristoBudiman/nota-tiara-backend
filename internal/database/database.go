package database

import (
	"backend/internal/config"
	"backend/models"
	"fmt"
	"log"
	"os"

	"github.com/joho/godotenv"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

var DB *gorm.DB

// KONEKSI KE DB
func ConnectDB() {
	err := godotenv.Load()
	if err != nil {
		// Gunakan Println agar aplikasi tetap lanjut menyala menggunakan Env Render
		log.Println("Info: File .env fisik tidak ditemukan, menggunakan Environment Variables dari sistem Cloud.")
	}

	config.JwtSecret = []byte(os.Getenv("JWT_SECRET"))

	host := os.Getenv("DB_HOST")
	user := os.Getenv("DB_USER")
	password := os.Getenv("DB_PASSWORD")
	dbname := os.Getenv("DB_NAME")
	port := os.Getenv("DB_PORT")

	// Ambil setting SSL dari .env, kalau kosong anggap disable (untuk development)
	ssl := os.Getenv("DB_SSL")
	if ssl == "" {
		ssl = "disable"
	}

	// Masukkan variabel ssl ke dalam dsn dan paksa TimeZone Asia/Jakarta
	dsn := fmt.Sprintf("host=%s user=%s password=%s dbname=%s port=%s sslmode=%s TimeZone=Asia/Jakarta",
		host, user, password, dbname, port, ssl)

	DB, err = gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		log.Fatal("Gagal koneksi ke database: ", err)
	}

	log.Println("Koneksi Database Berhasil (via .env)! ✅")

	DB.AutoMigrate(
		&models.Role{},
		&models.Permission{},
		&models.ProfilTiara{},
		&models.Toko{},
		&models.Barang{},
		&models.Nota{},
		&models.NotaDetail{},
		&models.Admin{},
		&models.NotaPesanan{},
		&models.NotaPesananDetail{},
		&models.Bahan{},
		&models.NotaPembelian{},
		&models.NotaPembelianDetail{},
		&models.Resep{},
		&models.ResepBahan{},
		&models.ProduksiMasak{},
		&models.ProduksiMatang{},
		&models.SisaLayakJual{},
		&models.JurnalEfisiensi{},
		&models.StockOpname{},
		&models.KonversiSatuan{},
		&models.BarangKemasan{},
		&models.BarangRusak{},
		&models.TransaksiKas{},
		&models.PengaturanSistem{},
		&models.AsetSnapshot{},
		&models.NotaPesananDetailKemasan{},
		&models.NotaPesananDetailKomposit{},
		&models.ResepKomposit{},
		&models.ResepKompositDetail{},
		&models.BarangKomposit{},
		&models.KonversiBahan{},
		&models.KonversiBahanDetail{},
		&models.MasterKas{},
		&models.AsistenTelegramLink{},
		&models.AsistenKodeHubung{},
		&models.AsistenPending{},
		&models.AsistenUpdateTelegram{},
		&models.AsistenLog{},
	)
	log.Println("Database & Tabel Berhasil Disiapkan! 🏗️")

	// Jalankan SeedRBAC (Migrasi RBAC Dinamis)
	SeedRBAC(DB)

	var settingKas models.PengaturanSistem
	if err := DB.Where("key = ?", "ENABLE_KAS_SYNC").First(&settingKas).Error; err != nil {
		// Jika belum ada di database, buat otomatis dengan nilai "false"
		DB.Create(&models.PengaturanSistem{
			Key:   "ENABLE_KAS_SYNC",
			Value: "false",
		})
		log.Println("⚙️ Pengaturan Default ENABLE_KAS_SYNC = false berhasil dibuat!")
	}

	// 1. Cek & Buat Super Admin dari .env
	adminUser := os.Getenv("ADMIN_USER")
	adminPass := os.Getenv("ADMIN_PASS")

	// Pastikan ENV tidak kosong sebelum membuat akun!
	if adminUser != "" && adminPass != "" {
		var adminAccount models.Admin
		if err := DB.Where("username = ?", adminUser).First(&adminAccount).Error; err != nil {
			var superRole models.Role
			DB.Where("nama_role = ?", "Superadmin").First(&superRole)

			hashedAdmin, _ := bcrypt.GenerateFromPassword([]byte(adminPass), bcrypt.DefaultCost)
			DB.Create(&models.Admin{
				Username: adminUser,
				Password: string(hashedAdmin),
				RoleID:   superRole.ID,
			})
			log.Println("✅ Akun Super Admin siap!")
		}
	} else {
		log.Println("⚠️ PERINGATAN: ADMIN_USER atau ADMIN_PASS di .env kosong! Tidak membuat akun Superadmin.")
	}

	// 2. Cek & Buat Akun Sales dari .env
	salesUser := os.Getenv("SALES_USER")
	salesPass := os.Getenv("SALES_PASS")

	if salesUser != "" && salesPass != "" {
		var salesAccount models.Admin
		if err := DB.Where("username = ?", salesUser).First(&salesAccount).Error; err != nil {
			var salesRole models.Role
			DB.Where("nama_role = ?", "Sales").First(&salesRole)

			hashedSales, _ := bcrypt.GenerateFromPassword([]byte(salesPass), bcrypt.DefaultCost)
			DB.Create(&models.Admin{
				Username: salesUser,
				Password: string(hashedSales),
				RoleID:   salesRole.ID,
			})
			log.Println("✅ Akun Sales siap!")
		}
	} else {
		log.Println("⚠️ PERINGATAN: SALES_USER atau SALES_PASS di .env kosong! Tidak membuat akun Sales.")
	}
}
