package main

import (
	"backend/internal/database"
	"backend/internal/middleware"
	"backend/internal/modules/asisten"
	"backend/internal/modules/auth"
	"backend/internal/modules/export"
	"backend/internal/modules/inventory"
	"backend/internal/modules/kas"
	"backend/internal/modules/laporan"
	"backend/internal/modules/master"
	"backend/internal/modules/nota"
	"backend/internal/modules/pesanan"
	"backend/models"
	"log"
	"os"
	"time"
	_ "time/tzdata" // Embed timezone database to the binary

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/cors"
	"github.com/gofiber/fiber/v2/middleware/limiter"
	"github.com/gofiber/fiber/v2/middleware/recover"
	"github.com/gofiber/swagger"

	_ "backend/docs"
)

// MAIN
//
// @title Tiara Bakery Master API
// @version 1.0
// @description Dokumentasi API Internal untuk Sistem Inventory, Nota, dan Kas.
// @contact.name Aristo Budiman
// @host localhost:3000
// @BasePath /
//
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Masukkan token dengan format: "Bearer {token_jwt}"
//
// === DAFTAR ISI SWAGGER (MENGUNCI URUTAN) ===
// @tag.name 01. Authentication
// @tag.name 02. Master Profil
// @tag.name 03. Master Barang
// @tag.name 04. Master Toko
// @tag.name 05. Master Bahan Baku
// @tag.name 06. Master Resep
// @tag.name 07. Master Sampah
// @tag.name 08. Nota Reguler
// @tag.name 09. Nota Pesanan (PO)
// @tag.name 10. Laporan & Rangkuman
// @tag.name 11. Operasional Inventory
// @tag.name 12. Produksi & Dapur
// @tag.name 13. Laporan Penutup (End of Day)
// @tag.name 14. Kas & Keuangan
// @tag.name 15. Analisis & Aset
// @tag.name 16. Distribusi Lapangan
func main() {
	database.ConnectDB()

	app := fiber.New()

	// Tambahkan recover agar jika ada panic, server tidak crash dan tetap mengirimkan header CORS
	app.Use(recover.New())

	app.Use(cors.New(cors.Config{
		AllowOrigins: "http://localhost:5173, http://localhost:5174, http://localhost:5175, https://nota-tiara-frontend.vercel.app, https://tiara-inventory.vercel.app, https://kas-tiara.vercel.app",
		AllowHeaders: "Origin, Content-Type, Accept, Authorization",
		AllowMethods: "GET, POST, HEAD, PUT, DELETE, PATCH, OPTIONS",
	}))

	app.Get("/", func(c *fiber.Ctx) error {
		return c.SendString("Backend Tiara Connected with Env!")
	})

	if os.Getenv("APP_ENV") == "development" {
		app.Get("/swagger/*", swagger.New(swagger.Config{
			TagsSorter: "'alpha'",
		}))
		log.Println("⚠️ SWAGGER AKTIF: http://localhost:3000/swagger/index.html")
	}

	// Limitasi Login (Maks 5 per menit)
	loginLimiter := limiter.New(limiter.Config{
		Max:        5,
		Expiration: 1 * time.Minute,
		LimitReached: func(c *fiber.Ctx) error {
			return c.Status(fiber.StatusTooManyRequests).JSON(fiber.Map{
				"error": "Terlalu banyak percobaan login. Silakan tunggu 1 menit.",
			})
		},
	})
	app.Post("/login", loginLimiter, auth.LoginAdmin) // Endpoint Publik (Honeypot/Fallback)
	app.Post("/login/google", loginLimiter, auth.LoginGoogle) // Endpoint Google Login

	// Kelompokkan rute yang butuh login
	api := app.Group("/api", middleware.Protected)

	// Profil (Dapat diakses oleh semua Role yang sudah login)
	api.Get("/profile", auth.GetProfile)
	api.Put("/profile", auth.UpdateProfile)

	api.Get("/admins", func(c *fiber.Ctx) error {
		var admins []models.Admin
		// Ambil semua admin, lalu kirim ke Vue (Sembunyikan Password)
		if err := database.DB.Preload("Role").Select("id, username, email, role_id, failed_login_attempts, locked_until").Find(&admins).Error; err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(admins)
	})
	api.Post("/admins", middleware.RequirePermission("manage_admin"), auth.CreateAdmin)
	api.Put("/admins/:id", middleware.RequirePermission("manage_admin"), auth.UpdateAdmin)
	api.Delete("/admins/:id", middleware.RequirePermission("manage_admin"), auth.DeleteAdmin)

	// ROLES & PERMISSIONS
	api.Get("/roles", middleware.RequirePermission("manage_admin"), auth.GetRoles)
	api.Post("/roles", middleware.RequirePermission("manage_admin"), auth.CreateRole)
	api.Put("/roles/:id", middleware.RequirePermission("manage_admin"), auth.UpdateRole)
	api.Delete("/roles/:id", middleware.RequirePermission("manage_admin"), auth.DeleteRole)
	
	api.Get("/permissions", middleware.RequirePermission("manage_admin"), auth.GetPermissions)

	// BAHAN
	api.Get("/bahan", inventory.GetBahan)
	api.Put("/bahan/reorder", middleware.RequirePermission("manage_master_bahan"), inventory.UpdateUrutanBahan)
	api.Post("/bahan", middleware.RequirePermission("manage_master_bahan"), inventory.CreateBahan)
	api.Put("/bahan/:id", middleware.RequirePermission("manage_master_bahan"), inventory.UpdateBahan)
	api.Put("/bahan/:id/satuan-terpilih", middleware.RequirePermission("manage_master_bahan"), inventory.UpdateSatuanTerpilihBahan)
	api.Delete("/bahan/:id", middleware.RequirePermission("manage_master_bahan"), inventory.DeleteBahan)
	
	api.Post("/satuan", middleware.RequirePermission("manage_master_bahan"), inventory.CreateKonversiSatuan)
	api.Delete("/satuan/:id", middleware.RequirePermission("manage_master_bahan"), inventory.DeleteKonversiSatuan)

	// PEMBELIAN
	api.Get("/pembelian", middleware.RequirePermission("manage_pembelian"), inventory.GetPembelianBahan)
	api.Post("/pembelian", middleware.RequirePermission("manage_pembelian"), inventory.CreatePembelianBahan)
	api.Put("/pembelian/:id/status", middleware.RequirePermission("manage_pembelian"), inventory.UpdateStatusPembelian)
	api.Delete("/pembelian/:id", middleware.RequirePermission("manage_pembelian"), inventory.DeletePembelianBahan)
	api.Put("/pembelian/:id/pulihkan", middleware.RequirePermission("manage_pembelian"), inventory.RestorePembelianBahan)

	// RESEP
	api.Get("/resep", middleware.RequirePermission("manage_resep"), inventory.GetResep)
	api.Post("/resep", middleware.RequirePermission("manage_resep"), inventory.CreateResep)
	api.Put("/resep/:id", middleware.RequirePermission("manage_resep"), inventory.UpdateResep)
	api.Delete("/resep/:id", middleware.RequirePermission("manage_resep"), inventory.DeleteResep)

	// KOMPOSIT
	api.Get("/komposit", middleware.RequirePermission("manage_komposit"), inventory.GetKomposit)
	api.Post("/komposit", middleware.RequirePermission("manage_komposit"), inventory.CreateKomposit)
	api.Put("/komposit/:id", middleware.RequirePermission("manage_komposit"), inventory.UpdateKomposit)
	api.Delete("/komposit/:id", middleware.RequirePermission("manage_komposit"), inventory.DeleteKomposit)

	// PRODUKSI HARIAN
	api.Get("/produksi/masak", middleware.RequirePermission("manage_produksi_masak"), inventory.GetProduksiMasak)
	api.Post("/produksi/masak", middleware.RequirePermission("manage_produksi_masak"), inventory.CreateProduksiMasak)
	api.Delete("/produksi/masak/:id", middleware.RequirePermission("manage_produksi_masak"), inventory.DeleteProduksiMasak)
	api.Get("/produksi/matang", middleware.RequirePermission("manage_produksi_matang"), inventory.GetProduksiMatang)
	api.Post("/produksi/matang", middleware.RequirePermission("manage_produksi_matang"), inventory.CreateProduksiMatang)
	api.Delete("/produksi/matang/:id", middleware.RequirePermission("manage_produksi_matang"), inventory.DeleteProduksiMatang)

	// AFKIR / BARANG RUSAK
	api.Get("/inventory/rusak", middleware.RequirePermission("manage_barang_rusak"), inventory.GetBarangRusak)
	api.Post("/inventory/rusak", middleware.RequirePermission("manage_barang_rusak"), inventory.CreateBarangRusak)
	api.Delete("/inventory/rusak/:id", middleware.RequirePermission("manage_barang_rusak"), inventory.DeleteBarangRusak)

	// TUTUP BUKU & OPNAME
	api.Post("/produksi/tutup-buku", middleware.RequirePermission("manage_tutup_buku"), inventory.TutupBukuHarian)
	api.Get("/produksi/jurnal", middleware.RequirePermission("view_jurnal_dapur"), inventory.GetJurnalTutupBuku)
	api.Get("/opname", middleware.RequirePermission("manage_opname"), inventory.GetOpname)
	api.Post("/opname", middleware.RequirePermission("manage_opname"), inventory.CreateOpname)
	api.Get("/konversi/sisa-kemarin", middleware.RequirePermission("view_jurnal_dapur"), inventory.GetSisaLayakJualKemarin)
	api.Get("/inventory/pecah-barang", middleware.RequirePermission("manage_pecah_barang"), inventory.GetKonversiBahan)
	api.Post("/inventory/pecah-barang", middleware.RequirePermission("manage_pecah_barang"), inventory.CreateKonversiBahan)
	api.Delete("/inventory/pecah-barang/:id", middleware.RequirePermission("manage_pecah_barang"), inventory.DeleteKonversiBahan)

	// BARANG
	api.Get("/barangs", master.GetBarangs)
	api.Put("/barangs/reorder", middleware.RequirePermission("manage_master_barang"), master.UpdateUrutanBarang)
	api.Post("/barangs", middleware.RequirePermission("manage_master_barang"), master.CreateBarang)
	api.Put("/barangs/:id", middleware.RequirePermission("manage_master_barang"), master.UpdateBarang)
	api.Delete("/barangs/:id", middleware.RequirePermission("manage_master_barang"), master.DeleteBarang)

	// TOKO
	api.Get("/tokos", master.GetTokos)
	api.Post("/tokos", middleware.RequirePermission("manage_master_toko"), master.CreateToko)
	api.Put("/tokos/:id", middleware.RequirePermission("manage_master_toko"), master.UpdateToko)
	api.Delete("/tokos/:id", middleware.RequirePermission("manage_master_toko"), master.DeleteToko)

	// NOTA
	api.Get("/profil", master.GetProfilTiara)
	api.Get("/notas/next-number", middleware.RequirePermission("manage_nota_jual"), nota.GetNextNotaNumber)
	api.Get("/notas", middleware.RequirePermission("view_riwayat_nota"), nota.GetNotas)
	api.Get("/notas/:id", middleware.RequirePermission("manage_nota_jual"), nota.GetNotaByID)
	api.Post("/notas", middleware.RequirePermission("manage_nota_jual"), nota.CreateNota)
	api.Put("/notas/:id", middleware.RequirePermission("manage_nota_jual"), nota.UpdateNota)
	api.Put("/notas/:id/batal", middleware.RequirePermission("manage_nota_jual"), nota.BatalkanNota)
	api.Put("/notas/:id/pulihkan", middleware.RequirePermission("manage_nota_jual"), nota.PulihkanNota)

	// CATATAN BESAR
	api.Get("/catatan-besar", middleware.RequirePermission("view_catatan_besar"), laporan.GetCatatanBesar)

	// EXPORT EXCEL
	api.Get("/export/catatan-besar", middleware.RequirePermission("view_catatan_besar"), export.ExportCatatanBesar)
	api.Get("/export/catatan-pesanan", middleware.RequirePermission("manage_nota_pesanan"), export.ExportCatatanPesanan)
	api.Get("/export/skripsi", middleware.RequirePermission("view_catatan_besar"), export.ExportSkripsi)

	// RANGKUMAN
	api.Get("/rangkuman", middleware.RequirePermission("view_rangkuman_penjualan"), laporan.GetRangkuman)
	api.Get("/rangkuman-per-toko", middleware.RequirePermission("view_rangkuman_penjualan"), laporan.GetRangkumanPerToko)

	// KAS
	api.Get("/kas", middleware.RequirePermission("manage_kas"), kas.GetKas)
	api.Post("/kas", middleware.RequirePermission("manage_kas"), kas.CreateKas)
	api.Delete("/kas/:id", middleware.RequirePermission("manage_kas"), kas.DeleteKas)

	// SAKLAR KAS (TAMBAHKAN INI)
	api.Get("/pengaturan/kas", middleware.RequirePermission("manage_saklar_kas"), kas.GetPengaturanKas)
	api.Put("/pengaturan/kas", middleware.RequirePermission("manage_saklar_kas"), kas.TogglePengaturanKas)

	// SAMPAH
	api.Get("/sampah", middleware.RequirePermission("manage_sampah"), master.GetTrash)
	api.Put("/sampah/:type/:id", middleware.RequirePermission("manage_sampah"), master.RestoreData)

	// NOTA PESANAN (RUTE STATIS DI ATAS)
	api.Get("/pesanan/next-number", middleware.RequirePermission("manage_nota_pesanan"), pesanan.GetNextNotaPesananNumber)
	api.Get("/pesanan/catatan", middleware.RequirePermission("manage_nota_pesanan"), pesanan.GetCatatanPesanan)
	api.Get("/pesanan/riwayat", middleware.RequirePermission("view_riwayat_pesanan"), pesanan.GetRiwayatPesanan)
	api.Get("/pesanan/rangkuman-bulanan", middleware.RequirePermission("view_rangkuman_pesanan"), laporan.GetRangkumanPesanan)

	// NOTA PESANAN (RUTE DINAMIS DENGAN :id WAJIB DI BAWAH)
	api.Post("/pesanan", middleware.RequirePermission("manage_nota_pesanan"), pesanan.CreateNotaPesanan)
	api.Get("/pesanan/:id", middleware.RequirePermissionAny("manage_nota_pesanan", "view_riwayat_pesanan"), pesanan.GetNotaPesananByID)
	api.Post("/pesanan/:id", middleware.RequirePermission("manage_nota_pesanan"), pesanan.UpdateNotaPesanan)
	api.Put("/pesanan/:id/batal", middleware.RequirePermission("manage_nota_pesanan"), pesanan.BatalkanPesanan)
	api.Put("/pesanan/:id/pulihkan", middleware.RequirePermission("manage_nota_pesanan"), pesanan.PulihkanPesanan)

	// DASHBOARD KUNJUNGAN SALES
	api.Get("/sales/dashboard", middleware.RequirePermission("view_dashboard_sales"), nota.GetDashboardSales)
	api.Get("/sales/kunjungan/:toko_id", middleware.RequirePermission("view_dashboard_sales"), nota.GetKunjunganToko)

	// ANALISIS ASET & PERTUMBUHAN
	api.Get("/aset/live", middleware.RequirePermission("view_analisis_aset"), kas.GetAnalisisAsetLive)
	api.Get("/aset/rincian", middleware.RequirePermission("view_analisis_aset"), kas.GetRincianAset)
	api.Get("/aset/rincian-kas", middleware.RequirePermission("view_analisis_aset"), kas.GetRincianMutasiKas)
	api.Post("/aset/snapshot", middleware.RequirePermission("view_analisis_aset"), kas.SimpanSnapshotAset)
	api.Get("/aset/riwayat", middleware.RequirePermission("view_analisis_aset"), kas.GetRiwayatAset)

	// ASISTEN TIARA
	asisten.RegisterRoutes(app, api)
	asisten.Init()

	appPort := os.Getenv("PORT")
	if appPort == "" {
		appPort = "3000"
	}

	log.Println("Server jalan di port " + appPort)
	log.Fatal(app.Listen(":" + appPort))
}
