package asisten

import (
	"context"
	"strings"
)

type AksiHandlerBaca func(ctx context.Context, uc UserContext, params map[string]interface{}, ref ReferenceData) (AsistenResponse, int)

type AksiDef struct {
	Nama           string
	Jenis          string // "baca" atau "tulis"
	Label          string // Ringkasan pendek untuk /bantuan
	Deskripsi      string // Penjelasan untuk Gemini
	ParamSchema    string // Skema parameter ringkas untuk Gemini
	PermissionsAny []string // Kosong = cukup login; terisi = butuh salah satu permission (Superadmin selalu lolos)
	Route          string
	HandlerBaca    AksiHandlerBaca
	PrepareTulis   AksiHandlerTulisPrepare
	RecheckTulis   AksiHandlerTulisRecheck
	AfterSaveTulis AksiHandlerTulisAfterSave
}

// UserHasPermission memeriksa apakah pemakai punya permission tertentu (Superadmin selalu lolos sesuai middleware).
func UserHasPermission(role string, userPerms []string, required string) bool {
	if role == "Superadmin" {
		return true
	}
	for _, p := range userPerms {
		if p == required {
			return true
		}
	}
	return false
}

// UserHasAccess memeriksa izin aksi (persis seperti RequirePermission / RequirePermissionAny di middleware).
func UserHasAccess(aksi AksiDef, role string, userPerms []string) bool {
	if role == "Superadmin" {
		return true
	}
	if len(aksi.PermissionsAny) == 0 {
		return true
	}
	for _, req := range aksi.PermissionsAny {
		for _, p := range userPerms {
			if p == req {
				return true
			}
		}
	}
	return false
}

// ForbiddenKelompokCRoutes berisi daftar pola route Kelompok C yang TIDAK PERNAH boleh ada di registry.
var ForbiddenKelompokCRoutes = []string{
	"/api/produksi/tutup-buku",
	"/api/pengaturan/kas",
	"/api/admins",
	"/api/roles",
	"/api/permissions",
	"PUT /api/profile",
	"/login",
	"DELETE /api/tokos",
	"DELETE /api/barangs",
	"DELETE /api/bahan",
	"DELETE /api/satuan",
	"DELETE /api/resep",
	"DELETE /api/komposit",
	"POST /api/resep",
	"PUT /api/resep",
	"POST /api/komposit",
	"PUT /api/komposit",
	"/reorder",
	"/api/export/skripsi",
}

var registryMap map[string]AksiDef
var registryOrder []AksiDef

func init() {
	initRegistry()
}

func registerAksi(a AksiDef) {
	if registryMap == nil {
		registryMap = make(map[string]AksiDef)
	}
	registryMap[a.Nama] = a
	registryOrder = append(registryOrder, a)
}

func AllActions() []AksiDef {
	out := make([]AksiDef, len(registryOrder))
	copy(out, registryOrder)
	return out
}

func GetAction(nama string) (AksiDef, bool) {
	a, ok := registryMap[strings.TrimSpace(nama)]
	return a, ok
}

func FilterActionsForUser(role string, userPerms []string) []AksiDef {
	var allowed []AksiDef
	for _, a := range registryOrder {
		if UserHasAccess(a, role, userPerms) {
			allowed = append(allowed, a)
		}
	}
	return allowed
}

func initRegistry() {
	registryMap = make(map[string]AksiDef)
	registryOrder = nil

	// === KELOMPOK A: AKSI BACA ===
	registerAksi(AksiDef{
		Nama:           "baca_notas",
		Jenis:          "baca",
		Label:          "Lihat/cari riwayat nota reguler",
		Deskripsi:      "Melihat daftar atau mencari nota reguler (bisa difilter berdasarkan nama toko, tanggal start_date..end_date, status lunas/belum lunas, atau status KIRIM/SELESAI/DIBATALKAN).",
		ParamSchema:    `{"toko": "string opsional", "start_date": "YYYY-MM-DD opsional", "end_date": "YYYY-MM-DD opsional", "is_lunas": "bool opsional (false untuk belum lunas)", "status": "KIRIM|SELESAI|DIBATALKAN opsional"}`,
		PermissionsAny: []string{"view_riwayat_nota"},
		Route:          "GET /api/notas",
		HandlerBaca:    handleBacaNotas,
	})
	registerAksi(AksiDef{
		Nama:           "baca_detail_nota",
		Jenis:          "baca",
		Label:          "Lihat detail nota reguler",
		Deskripsi:      "Melihat rincian lengkap satu nota reguler beserta daftar barang, qty kirim, retur, diskon, voucher, total bayar, dan status lunas.",
		ParamSchema:    `{"nota_id": "angka opsional", "no_nota": "string opsional", "toko": "string opsional", "tanggal": "YYYY-MM-DD opsional"}`,
		PermissionsAny: []string{"manage_nota_jual"},
		Route:          "GET /api/notas/:id",
		HandlerBaca:    handleBacaDetailNota,
	})
	registerAksi(AksiDef{
		Nama:           "baca_catatan_besar",
		Jenis:          "baca",
		Label:          "Lihat catatan besar harian/siklus",
		Deskripsi:      "Melihat rekap kirim dan retur catatan besar pada tanggal dan siklus tertentu.",
		ParamSchema:    `{"tanggal": "YYYY-MM-DD opsional (default hari ini)", "siklus": "HARIAN|SiklusDua|SiklusKamisSenin|SiklusJumatSelasa|SiklusSabtuRabu opsional"}`,
		PermissionsAny: []string{"view_catatan_besar"},
		Route:          "GET /api/catatan-besar",
		HandlerBaca:    handleBacaCatatanBesar,
	})
	registerAksi(AksiDef{
		Nama:           "baca_rangkuman",
		Jenis:          "baca",
		Label:          "Lihat rangkuman penjualan",
		Deskripsi:      "Melihat rangkuman omzet/pendapatan, kirim, retur, diskon, performa per toko dan per barang dalam rentang tanggal.",
		ParamSchema:    `{"start": "YYYY-MM-DD opsional (default awal bulan ini)", "end": "YYYY-MM-DD opsional (default hari ini)"}`,
		PermissionsAny: []string{"view_rangkuman_penjualan"},
		Route:          "GET /api/rangkuman",
		HandlerBaca:    handleBacaRangkuman,
	})
	registerAksi(AksiDef{
		Nama:           "baca_rangkuman_per_toko",
		Jenis:          "baca",
		Label:          "Lihat rangkuman per toko",
		Deskripsi:      "Melihat rangkuman penjualan khusus untuk satu toko pada rentang tanggal tertentu.",
		ParamSchema:    `{"toko": "nama toko wajib", "start": "YYYY-MM-DD opsional", "end": "YYYY-MM-DD opsional"}`,
		PermissionsAny: []string{"view_rangkuman_penjualan"},
		Route:          "GET /api/rangkuman-per-toko",
		HandlerBaca:    handleBacaRangkumanPerToko,
	})
	registerAksi(AksiDef{
		Nama:           "baca_dashboard_sales",
		Jenis:          "baca",
		Label:          "Lihat dashboard tugas sales",
		Deskripsi:      "Melihat nota aktif 8 jam terakhir, tugas retur reguler, dan tugas pengiriman pesanan (PO) milik sales yang login.",
		ParamSchema:    `{}`,
		PermissionsAny: []string{"view_dashboard_sales"},
		Route:          "GET /api/sales/dashboard",
		HandlerBaca:    handleBacaDashboardSales,
	})
	registerAksi(AksiDef{
		Nama:           "baca_kunjungan_toko",
		Jenis:          "baca",
		Label:          "Cek kunjungan/tagihan retur toko",
		Deskripsi:      "Mengecek nota berstatus KIRIM yang belum diselesaikan returnya untuk satu toko.",
		ParamSchema:    `{"toko": "nama toko wajib"}`,
		PermissionsAny: []string{"view_dashboard_sales"},
		Route:          "GET /api/sales/kunjungan/:toko_id",
		HandlerBaca:    handleBacaKunjunganToko,
	})
	registerAksi(AksiDef{
		Nama:           "baca_pesanan_catatan",
		Jenis:          "baca",
		Label:          "Lihat catatan pesanan harian",
		Deskripsi:      "Melihat daftar rekap pesanan (PO) untuk tanggal kirim tertentu.",
		ParamSchema:    `{"tanggal": "YYYY-MM-DD opsional (default hari ini)"}`,
		PermissionsAny: []string{"manage_nota_pesanan"},
		Route:          "GET /api/pesanan/catatan",
		HandlerBaca:    handleBacaPesananCatatan,
	})
	registerAksi(AksiDef{
		Nama:           "baca_pesanan_riwayat",
		Jenis:          "baca",
		Label:          "Lihat riwayat nota pesanan (PO)",
		Deskripsi:      "Melihat daftar riwayat nota pesanan (PO), bisa difilter berdasarkan tanggal, nama pemesan/toko, atau status lunas.",
		ParamSchema:    `{"start_date": "YYYY-MM-DD opsional", "end_date": "YYYY-MM-DD opsional", "pemesan": "string opsional", "is_lunas": "bool opsional"}`,
		PermissionsAny: []string{"view_riwayat_pesanan"},
		Route:          "GET /api/pesanan/riwayat",
		HandlerBaca:    handleBacaPesananRiwayat,
	})
	registerAksi(AksiDef{
		Nama:           "baca_pesanan_rangkuman",
		Jenis:          "baca",
		Label:          "Lihat rangkuman bulanan pesanan",
		Deskripsi:      "Melihat rangkuman omzet dan rincian nota pesanan (PO) pada rentang tanggal.",
		ParamSchema:    `{"start": "YYYY-MM-DD opsional", "end": "YYYY-MM-DD opsional"}`,
		PermissionsAny: []string{"view_rangkuman_pesanan"},
		Route:          "GET /api/pesanan/rangkuman-bulanan",
		HandlerBaca:    handleBacaPesananRangkuman,
	})
	registerAksi(AksiDef{
		Nama:           "baca_pesanan_detail",
		Jenis:          "baca",
		Label:          "Lihat detail satu nota pesanan",
		Deskripsi:      "Melihat rincian lengkap satu nota pesanan (PO) berdasarkan ID, nomor nota, atau nama pemesan.",
		ParamSchema:    `{"pesanan_id": "angka opsional", "no_nota": "string opsional", "pemesan": "string opsional"}`,
		PermissionsAny: []string{"manage_nota_pesanan", "view_riwayat_pesanan"},
		Route:          "GET /api/pesanan/:id",
		HandlerBaca:    handleBacaPesananDetail,
	})
	registerAksi(AksiDef{
		Nama:           "baca_kas",
		Jenis:          "baca",
		Label:          "Lihat saldo dan mutasi kas",
		Deskripsi:      "Melihat saldo kas saat ini dan riwayat transaksi kas masuk/keluar (bisa difilter tanggal/kategori/jenis).",
		ParamSchema:    `{"start_date": "YYYY-MM-DD opsional", "end_date": "YYYY-MM-DD opsional", "jenis": "MASUK|KELUAR opsional", "kategori": "string opsional"}`,
		PermissionsAny: []string{"manage_kas"},
		Route:          "GET /api/kas",
		HandlerBaca:    handleBacaKas,
	})
	registerAksi(AksiDef{
		Nama:           "baca_aset_live",
		Jenis:          "baca",
		Label:          "Lihat analisis aset live",
		Deskripsi:      "Melihat total aset bersih live (kas, piutang, persediaan, hutang, prive) dibanding bulan lalu.",
		ParamSchema:    `{"date": "YYYY-MM-DD opsional", "start_date": "YYYY-MM-DD opsional"}`,
		PermissionsAny: []string{"view_analisis_aset"},
		Route:          "GET /api/aset/live",
		HandlerBaca:    handleBacaAsetLive,
	})
	registerAksi(AksiDef{
		Nama:           "baca_aset_rincian",
		Jenis:          "baca",
		Label:          "Lihat rincian piutang & hutang aset",
		Deskripsi:      "Melihat rincian daftar piutang dan hutang hingga tanggal tertentu.",
		ParamSchema:    `{"date": "YYYY-MM-DD opsional"}`,
		PermissionsAny: []string{"view_analisis_aset"},
		Route:          "GET /api/aset/rincian",
		HandlerBaca:    handleBacaAsetRincian,
	})
	registerAksi(AksiDef{
		Nama:           "baca_aset_rincian_kas",
		Jenis:          "baca",
		Label:          "Lihat rincian mutasi kas analisis aset",
		Deskripsi:      "Melihat saldo awal, mutasi berjalan, dan saldo akhir kas pada rentang tanggal.",
		ParamSchema:    `{"start_date": "YYYY-MM-DD opsional", "end_date": "YYYY-MM-DD opsional"}`,
		PermissionsAny: []string{"view_analisis_aset"},
		Route:          "GET /api/aset/rincian-kas",
		HandlerBaca:    handleBacaAsetRincianKas,
	})
	registerAksi(AksiDef{
		Nama:           "baca_aset_riwayat",
		Jenis:          "baca",
		Label:          "Lihat riwayat snapshot aset",
		Deskripsi:      "Melihat histori snapshot aset bulanan.",
		ParamSchema:    `{"start_date": "YYYY-MM-DD opsional", "end_date": "YYYY-MM-DD opsional"}`,
		PermissionsAny: []string{"view_analisis_aset"},
		Route:          "GET /api/aset/riwayat",
		HandlerBaca:    handleBacaAsetRiwayat,
	})
	registerAksi(AksiDef{
		Nama:           "baca_bahan",
		Jenis:          "baca",
		Label:          "Lihat daftar bahan dan stok",
		Deskripsi:      "Melihat daftar bahan baku beserta stok saat ini, satuan, batas minimum, dan harga (bisa difilter nama bahan atau stok menipis).",
		ParamSchema:    `{"bahan": "nama bahan opsional", "menipis_saja": "bool opsional"}`,
		PermissionsAny: nil,
		Route:          "GET /api/bahan",
		HandlerBaca:    handleBacaBahan,
	})
	registerAksi(AksiDef{
		Nama:           "baca_pembelian",
		Jenis:          "baca",
		Label:          "Lihat riwayat pembelian bahan",
		Deskripsi:      "Melihat riwayat pembelian bahan baku (bisa difilter tanggal start..end atau status belum lunas).",
		ParamSchema:    `{"start": "YYYY-MM-DD opsional", "end": "YYYY-MM-DD opsional", "is_lunas": "bool opsional"}`,
		PermissionsAny: []string{"manage_pembelian"},
		Route:          "GET /api/pembelian",
		HandlerBaca:    handleBacaPembelian,
	})
	registerAksi(AksiDef{
		Nama:           "baca_resep",
		Jenis:          "baca",
		Label:          "Lihat daftar resep",
		Deskripsi:      "Melihat daftar resep adonan dan komposisi bahannya.",
		ParamSchema:    `{"resep": "nama resep opsional"}`,
		PermissionsAny: []string{"manage_resep"},
		Route:          "GET /api/resep",
		HandlerBaca:    handleBacaResep,
	})
	registerAksi(AksiDef{
		Nama:           "baca_komposit",
		Jenis:          "baca",
		Label:          "Lihat daftar resep komposit",
		Deskripsi:      "Melihat daftar bahan/resep komposit beserta rincian bahannya.",
		ParamSchema:    `{"komposit": "nama komposit opsional"}`,
		PermissionsAny: []string{"manage_komposit"},
		Route:          "GET /api/komposit",
		HandlerBaca:    handleBacaKomposit,
	})
	registerAksi(AksiDef{
		Nama:           "baca_produksi_masak",
		Jenis:          "baca",
		Label:          "Lihat catatan produksi masak",
		Deskripsi:      "Melihat daftar produksi masak (batch adonan) pada tanggal tertentu.",
		ParamSchema:    `{"tanggal": "YYYY-MM-DD opsional (default hari ini)"}`,
		PermissionsAny: []string{"manage_produksi_masak"},
		Route:          "GET /api/produksi/masak",
		HandlerBaca:    handleBacaProduksiMasak,
	})
	registerAksi(AksiDef{
		Nama:           "baca_produksi_matang",
		Jenis:          "baca",
		Label:          "Lihat catatan produksi matang",
		Deskripsi:      "Melihat daftar hasil produksi roti matang pada tanggal tertentu.",
		ParamSchema:    `{"tanggal": "YYYY-MM-DD opsional (default hari ini)"}`,
		PermissionsAny: []string{"manage_produksi_matang"},
		Route:          "GET /api/produksi/matang",
		HandlerBaca:    handleBacaProduksiMatang,
	})
	registerAksi(AksiDef{
		Nama:           "baca_barang_rusak",
		Jenis:          "baca",
		Label:          "Lihat catatan barang rusak/afkir",
		Deskripsi:      "Melihat daftar barang rusak atau afkir pada tanggal tertentu.",
		ParamSchema:    `{"tanggal": "YYYY-MM-DD opsional (default hari ini)"}`,
		PermissionsAny: []string{"manage_barang_rusak"},
		Route:          "GET /api/inventory/rusak",
		HandlerBaca:    handleBacaBarangRusak,
	})
	registerAksi(AksiDef{
		Nama:           "baca_pecah_barang",
		Jenis:          "baca",
		Label:          "Lihat riwayat pecah barang",
		Deskripsi:      "Melihat riwayat konversi/pecah barang pada rentang tanggal.",
		ParamSchema:    `{"start_date": "YYYY-MM-DD opsional", "end_date": "YYYY-MM-DD opsional"}`,
		PermissionsAny: []string{"manage_pecah_barang"},
		Route:          "GET /api/inventory/pecah-barang",
		HandlerBaca:    handleBacaPecahBarang,
	})
	registerAksi(AksiDef{
		Nama:           "baca_opname",
		Jenis:          "baca",
		Label:          "Lihat riwayat stock opname",
		Deskripsi:      "Melihat riwayat stock opname bahan baku pada rentang tanggal.",
		ParamSchema:    `{"start": "YYYY-MM-DD opsional", "end": "YYYY-MM-DD opsional"}`,
		PermissionsAny: []string{"manage_opname"},
		Route:          "GET /api/opname",
		HandlerBaca:    handleBacaOpname,
	})
	registerAksi(AksiDef{
		Nama:           "baca_jurnal_dapur",
		Jenis:          "baca",
		Label:          "Lihat jurnal dapur & efisiensi",
		Deskripsi:      "Melihat jurnal tutup buku dapur (modal adonan, hasil roti, selisih waste, dan sisa roti) pada tanggal tertentu.",
		ParamSchema:    `{"tanggal": "YYYY-MM-DD opsional (default hari ini)"}`,
		PermissionsAny: []string{"view_jurnal_dapur"},
		Route:          "GET /api/produksi/jurnal",
		HandlerBaca:    handleBacaJurnalDapur,
	})
	registerAksi(AksiDef{
		Nama:           "baca_sisa_kemarin",
		Jenis:          "baca",
		Label:          "Lihat sisa layak jual kemarin",
		Deskripsi:      "Melihat daftar roti sisa layak jual dari hari sebelumnya pada tanggal tertentu.",
		ParamSchema:    `{"tanggal": "YYYY-MM-DD opsional (default hari ini)"}`,
		PermissionsAny: []string{"view_jurnal_dapur"},
		Route:          "GET /api/konversi/sisa-kemarin",
		HandlerBaca:    handleBacaSisaKemarin,
	})
	registerAksi(AksiDef{
		Nama:           "baca_toko",
		Jenis:          "baca",
		Label:          "Lihat daftar toko mitra",
		Deskripsi:      "Melihat daftar toko mitra aktif beserta alamat, telepon, dan siklus pengiriman.",
		ParamSchema:    `{"toko": "nama toko opsional"}`,
		PermissionsAny: nil,
		Route:          "GET /api/tokos",
		HandlerBaca:    handleBacaToko,
	})
	registerAksi(AksiDef{
		Nama:           "baca_barang",
		Jenis:          "baca",
		Label:          "Lihat daftar barang/roti",
		Deskripsi:      "Melihat daftar master barang/produk roti beserta harga default.",
		ParamSchema:    `{"barang": "nama barang opsional"}`,
		PermissionsAny: nil,
		Route:          "GET /api/barangs",
		HandlerBaca:    handleBacaBarang,
	})
	registerAksi(AksiDef{
		Nama:           "baca_profil_usaha",
		Jenis:          "baca",
		Label:          "Lihat profil usaha Tiara",
		Deskripsi:      "Melihat informasi profil usaha Tiara (nama, alamat, nomor telepon/HP).",
		ParamSchema:    `{}`,
		PermissionsAny: nil,
		Route:          "GET /api/profil",
		HandlerBaca:    handleBacaProfilUsaha,
	})
	registerAksi(AksiDef{
		Nama:           "baca_sampah",
		Jenis:          "baca",
		Label:          "Lihat isi tong sampah",
		Deskripsi:      "Melihat data terhapus (soft delete) di tong sampah: toko, barang, bahan, resep, komposit.",
		ParamSchema:    `{}`,
		PermissionsAny: []string{"manage_sampah"},
		Route:          "GET /api/sampah",
		HandlerBaca:    handleBacaSampah,
	})
	registerAksi(AksiDef{
		Nama:           "export_catatan_besar",
		Jenis:          "baca",
		Label:          "Export Excel catatan besar",
		Deskripsi:      "Mengunduh file Excel laporan catatan besar untuk tanggal atau rentang tanggal tertentu.",
		ParamSchema:    `{"tanggal": "YYYY-MM-DD opsional", "start_date": "YYYY-MM-DD opsional", "end_date": "YYYY-MM-DD opsional", "acc_start_date": "YYYY-MM-DD opsional"}`,
		PermissionsAny: []string{"view_catatan_besar"},
		Route:          "GET /api/export/catatan-besar",
		HandlerBaca:    handleExportCatatanBesar,
	})
	registerAksi(AksiDef{
		Nama:           "export_catatan_pesanan",
		Jenis:          "baca",
		Label:          "Export Excel catatan pesanan",
		Deskripsi:      "Mengunduh file Excel catatan pesanan (PO) untuk tanggal tertentu.",
		ParamSchema:    `{"tanggal": "YYYY-MM-DD opsional (default hari ini)"}`,
		PermissionsAny: []string{"manage_nota_pesanan"},
		Route:          "GET /api/export/catatan-pesanan",
		HandlerBaca:    handleExportCatatanPesanan,
	})

	// === KELOMPOK B: AKSI TULIS (NOTA REGULER & KAS) ===
	registerAksi(AksiDef{
		Nama:           "tulis_buat_nota",
		Jenis:          "tulis",
		Label:          "Buat nota reguler baru",
		Deskripsi:      "Membuat nota pengiriman reguler baru untuk toko mitra. JANGAN mengisi tanggal_kirim jika pengguna tidak menyebut tanggal/hari ini/kemarin.",
		ParamSchema:    `{"toko": "nama toko wajib", "tanggal_kirim": "YYYY-MM-DD wajib (hanya isi jika disebut pengguna)", "items": [{"barang": "nama barang", "banyak_kirim": 10, "banyak_retur": 0}], "is_lunas": "bool opsional", "total_diskon": "angka opsional", "total_voucher": "angka opsional"}`,
		PermissionsAny: []string{"manage_nota_jual"},
		Route:          "POST /api/notas",
		PrepareTulis:   prepareBuatNota,
		AfterSaveTulis: afterSaveBuatNota,
	})
	registerAksi(AksiDef{
		Nama:           "tulis_ubah_nota",
		Jenis:          "tulis",
		Label:          "Ubah nota reguler (retur, qty, lunas, diskon, voucher)",
		Deskripsi:      "Mengubah nota reguler yang sudah ada (misal input retur barang, ubah qty kirim, tandai lunas/belum lunas, ubah diskon/voucher/status).",
		ParamSchema:    `{"nota_id": "angka opsional", "no_nota": "string opsional", "toko": "nama toko opsional", "tanggal": "YYYY-MM-DD opsional", "items": [{"barang": "nama barang", "banyak_kirim": "opsional", "banyak_retur": "opsional"}], "is_lunas": "bool opsional", "tanggal_lunas": "YYYY-MM-DD opsional", "status": "KIRIM|SELESAI opsional", "total_diskon": "angka opsional", "total_voucher": "angka opsional"}`,
		PermissionsAny: []string{"manage_nota_jual"},
		Route:          "PUT /api/notas/:id",
		PrepareTulis:   prepareUbahNota,
		RecheckTulis: func(ctx context.Context, uc UserContext, meta map[string]interface{}, ref ReferenceData) (string, *WritePrepareResult, error) {
			return recheckNotaByMeta(ctx, uc, meta, ref, prepareUbahNota)
		},
		AfterSaveTulis: func(ctx context.Context, uc UserContext, apiResp *InternalAPIResponse, meta map[string]interface{}) string {
			return afterSaveNotaByMeta(ctx, uc, apiResp, meta, "diperbarui")
		},
	})
	registerAksi(AksiDef{
		Nama:           "tulis_batal_nota",
		Jenis:          "tulis",
		Label:          "Batalkan nota reguler",
		Deskripsi:      "Membatalkan nota reguler (status menjadi DIBATALKAN dan menarik kas bila sudah lunas).",
		ParamSchema:    `{"nota_id": "angka opsional", "no_nota": "string opsional", "toko": "nama toko opsional", "tanggal": "YYYY-MM-DD opsional"}`,
		PermissionsAny: []string{"manage_nota_jual"},
		Route:          "PUT /api/notas/:id/batal",
		PrepareTulis:   prepareBatalNota,
		RecheckTulis: func(ctx context.Context, uc UserContext, meta map[string]interface{}, ref ReferenceData) (string, *WritePrepareResult, error) {
			return recheckNotaByMeta(ctx, uc, meta, ref, prepareBatalNota)
		},
		AfterSaveTulis: func(ctx context.Context, uc UserContext, apiResp *InternalAPIResponse, meta map[string]interface{}) string {
			return afterSaveNotaByMeta(ctx, uc, apiResp, meta, "dibatalkan")
		},
	})
	registerAksi(AksiDef{
		Nama:           "tulis_pulihkan_nota",
		Jenis:          "tulis",
		Label:          "Pulihkan nota reguler",
		Deskripsi:      "Memulihkan nota reguler yang sebelumnya dibatalkan.",
		ParamSchema:    `{"nota_id": "angka opsional", "no_nota": "string opsional", "toko": "nama toko opsional", "tanggal": "YYYY-MM-DD opsional"}`,
		PermissionsAny: []string{"manage_nota_jual"},
		Route:          "PUT /api/notas/:id/pulihkan",
		PrepareTulis:   preparePulihkanNota,
		RecheckTulis: func(ctx context.Context, uc UserContext, meta map[string]interface{}, ref ReferenceData) (string, *WritePrepareResult, error) {
			return recheckNotaByMeta(ctx, uc, meta, ref, preparePulihkanNota)
		},
		AfterSaveTulis: func(ctx context.Context, uc UserContext, apiResp *InternalAPIResponse, meta map[string]interface{}) string {
			return afterSaveNotaByMeta(ctx, uc, apiResp, meta, "dipulihkan")
		},
	})
	registerAksi(AksiDef{
		Nama:           "tulis_catat_kas",
		Jenis:          "tulis",
		Label:          "Catat transaksi kas masuk/keluar",
		Deskripsi:      "Mencatat transaksi kas manual. Wajib lengkap: jenis (MASUK/KELUAR), kategori (RUMAH_TANGGA/GAJIAN/KASBON/BAHAN/REGULER/PESANAN/SALDO_AWAL), nominal, tanggal (JANGAN diisi jika tidak disebut), keterangan.",
		ParamSchema:    `{"jenis": "MASUK|KELUAR wajib", "kategori": "RUMAH_TANGGA|GAJIAN|KASBON|BAHAN|REGULER|PESANAN|SALDO_AWAL wajib", "nominal": "angka > 0 wajib", "tanggal": "YYYY-MM-DD wajib (hanya isi jika disebut)", "keterangan": "string wajib", "no_nota_ref": "string opsional"}`,
		PermissionsAny: []string{"manage_kas"},
		Route:          "POST /api/kas",
		PrepareTulis:   prepareCatatKas,
		AfterSaveTulis: func(ctx context.Context, uc UserContext, apiResp *InternalAPIResponse, meta map[string]interface{}) string {
			return afterSaveKas(ctx, uc, apiResp, meta, "dicatat")
		},
	})
	registerAksi(AksiDef{
		Nama:           "tulis_hapus_kas",
		Jenis:          "tulis",
		Label:          "Hapus transaksi kas",
		Deskripsi:      "Menghapus catatan transaksi kas tertentu dan menyesuaikan saldo kembali.",
		ParamSchema:    `{"kas_id": "angka opsional", "tanggal": "YYYY-MM-DD opsional", "keterangan": "string opsional", "nominal": "angka opsional"}`,
		PermissionsAny: []string{"manage_kas"},
		Route:          "DELETE /api/kas/:id",
		PrepareTulis:   prepareHapusKas,
		RecheckTulis:   recheckHapusKas,
		AfterSaveTulis: func(ctx context.Context, uc UserContext, apiResp *InternalAPIResponse, meta map[string]interface{}) string {
			return afterSaveKas(ctx, uc, apiResp, meta, "dihapus")
		},
	})
}
