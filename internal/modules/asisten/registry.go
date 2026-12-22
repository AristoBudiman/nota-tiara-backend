package asisten

import (
	"context"
	"fmt"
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
		ParamSchema:    `{"tanggal": "YYYY-MM-DD, isi HANYA jika disebut pengguna", "siklus": "HARIAN|SiklusDua|SiklusKamisSenin|SiklusJumatSelasa|SiklusSabtuRabu, isi HANYA jika disebut pengguna"}`,
		PermissionsAny: []string{"view_catatan_besar"},
		Route:          "GET /api/catatan-besar",
		HandlerBaca:    handleBacaCatatanBesar,
	})
	registerAksi(AksiDef{
		Nama:           "baca_rangkuman",
		Jenis:          "baca",
		Label:          "Lihat rangkuman penjualan",
		Deskripsi:      "Melihat rangkuman omzet/pendapatan, kirim, retur, diskon, performa per toko dan per barang dalam rentang tanggal.",
		ParamSchema:    `{"start": "YYYY-MM-DD, isi HANYA jika disebut pengguna", "end": "YYYY-MM-DD, isi HANYA jika disebut pengguna"}`,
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
		ParamSchema:    `{"tanggal": "YYYY-MM-DD, isi HANYA jika disebut pengguna"}`,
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
		ParamSchema:    `{"date": "YYYY-MM-DD tanggal analisis, opsional", "start_date": "YYYY-MM-DD tanggal MULAI PRIVE, isi HANYA jika pengguna menyebut tanggal mulai prive"}`,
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
		ParamSchema:    `{"tanggal": "YYYY-MM-DD, isi HANYA jika disebut pengguna"}`,
		PermissionsAny: []string{"manage_produksi_masak"},
		Route:          "GET /api/produksi/masak",
		HandlerBaca:    handleBacaProduksiMasak,
	})
	registerAksi(AksiDef{
		Nama:           "baca_produksi_matang",
		Jenis:          "baca",
		Label:          "Lihat catatan produksi matang",
		Deskripsi:      "Melihat daftar hasil produksi roti matang pada tanggal tertentu.",
		ParamSchema:    `{"tanggal": "YYYY-MM-DD, isi HANYA jika disebut pengguna"}`,
		PermissionsAny: []string{"manage_produksi_matang"},
		Route:          "GET /api/produksi/matang",
		HandlerBaca:    handleBacaProduksiMatang,
	})
	registerAksi(AksiDef{
		Nama:           "baca_barang_rusak",
		Jenis:          "baca",
		Label:          "Lihat catatan barang rusak/afkir",
		Deskripsi:      "Melihat daftar barang rusak atau afkir pada tanggal tertentu.",
		ParamSchema:    `{"tanggal": "YYYY-MM-DD, isi HANYA jika disebut pengguna"}`,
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
		ParamSchema:    `{"tanggal": "YYYY-MM-DD, isi HANYA jika disebut pengguna"}`,
		PermissionsAny: []string{"view_jurnal_dapur"},
		Route:          "GET /api/produksi/jurnal",
		HandlerBaca:    handleBacaJurnalDapur,
	})
	registerAksi(AksiDef{
		Nama:           "baca_sisa_kemarin",
		Jenis:          "baca",
		Label:          "Lihat sisa layak jual kemarin",
		Deskripsi:      "Melihat daftar roti sisa layak jual dari hari sebelumnya pada tanggal tertentu.",
		ParamSchema:    `{"tanggal": "YYYY-MM-DD, isi HANYA jika disebut pengguna"}`,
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
		ParamSchema:    `{"tanggal": "YYYY-MM-DD, isi HANYA jika disebut pengguna"}`,
		PermissionsAny: []string{"manage_nota_pesanan"},
		Route:          "GET /api/export/catatan-pesanan",
		HandlerBaca:    handleExportCatatanPesanan,
	})
	registerAksi(AksiDef{
		Nama:      "tanya_data",
		Jenis:     "baca",
		Label:     "Tanya jawab bebas & analisis data Tiara",
		Deskripsi: "Menjawab pertanyaan bebas, peringkat, agregasi, perbandingan periode, umur piutang/hutang, tren harian/mingguan/bulanan, stok cukup berapa batch, toko belum ada nota, perbandingan produksi vs penjualan, riwayat harga bahan, atau ringkasan kondisi dari katalog data baca Tiara. Gemini HANYA membuat rencana JSON (tanpa menghitung dan tanpa SQL).",
		ParamSchema: `{"mode": "agregasi|daftar|stok_batch|tanpa_transaksi|kondisi_ringkas|banding_sumber", "sumber": ["maks 5 nama sumber dari katalog"], "start": "YYYY-MM-DD opsional", "end": "YYYY-MM-DD opsional", "date": "YYYY-MM-DD opsional", "banding": {"awal": "YYYY-MM-DD", "akhir": "YYYY-MM-DD"}, "saringan": [{"field": "nama_field", "op": "=|!=|>|>=|<|<=|mengandung|in", "nilai": "nilai"}], "kelompok": ["field"], "tren": "hari|minggu|bulan opsional", "hitungan": [{"fungsi": "count|count_distinct|sum|avg|min|max|pct|avg_per_hari|persentase_retur", "field": "nama_field", "alias": "nama"}], "gabung": {"kunci": "toko|barang|bahan|tanggal", "jenis": "inner|left|full|anti"}, "urutan": {"field": "nama_field_atau_alias", "arah": "desc|asc"}, "batas": 10, "per_kelompok": 0, "resep_nama": "opsional", "topik": "judul singkat"}`,
		PermissionsAny: []string{
			"view_riwayat_nota", "manage_nota_jual", "view_catatan_besar", "view_rangkuman_penjualan",
			"view_dashboard_sales", "manage_nota_pesanan", "view_riwayat_pesanan", "view_rangkuman_pesanan",
			"manage_kas", "view_analisis_aset", "manage_pembelian", "manage_resep", "manage_komposit",
			"manage_produksi_masak", "manage_produksi_matang", "manage_barang_rusak", "manage_pecah_barang",
			"manage_opname", "view_jurnal_dapur", "manage_sampah",
		},
		Route: "GET (katalog baca)",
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

	// === KELOMPOK B: NOTA PESANAN (PO) ===
	registerAksi(AksiDef{
		Nama:           "tulis_buat_pesanan",
		Jenis:          "tulis",
		Label:          "Buat nota pesanan (PO)",
		Deskripsi:      "Membuat nota pesanan baru. Wajib: nama_pemesan, tanggal_kirim (JANGAN diisi default), jenis_pengambilan (PABRIK/MITRA + toko jika MITRA), items [{barang, banyak, harga_jual}].",
		ParamSchema:    `{"nama_pemesan": "wajib", "tanggal_kirim": "YYYY-MM-DD wajib", "jenis_pengambilan": "PABRIK|MITRA wajib", "toko": "wajib jika MITRA", "items": [{"barang": "nama", "banyak": 10, "harga_jual": 17000}], "ongkir": 0, "uang_muka": 0, "total_voucher": 0, "status": "opsional, isi hanya jika disebut", "is_lunas": "bool opsional, isi hanya jika disebut"}`,
		PermissionsAny: []string{"manage_nota_pesanan"},
		Route:          "POST /api/pesanan",
		PrepareTulis:   prepareBuatPesanan,
		AfterSaveTulis: afterSaveBuatPesanan,
	})
	registerAksi(AksiDef{
		Nama:           "tulis_ubah_pesanan",
		Jenis:          "tulis",
		Label:          "Ubah nota pesanan (PO)",
		Deskripsi:      "Mengubah nota pesanan yang sudah ada (status, lunas, DP, ongkir, voucher, nama pemesan, tanggal kirim).",
		ParamSchema:    `{"pesanan_id": "opsional", "no_nota": "opsional", "nama_pemesan": "opsional", "status": "opsional", "is_lunas": "bool opsional", "tanggal_lunas": "YYYY-MM-DD, isi hanya jika pengguna menyebut kapan lunas", "tanggal_kirim_baru": "YYYY-MM-DD, isi hanya jika pengguna mengubah tanggal kirim", "uang_muka": "opsional", "ongkir": "opsional", "total_voucher": "opsional"}`,
		PermissionsAny: []string{"manage_nota_pesanan"},
		Route:          "POST /api/pesanan/:id",
		PrepareTulis:   prepareUbahPesanan,
		RecheckTulis: func(ctx context.Context, uc UserContext, meta map[string]interface{}, _ ReferenceData) (string, *WritePrepareResult, error) {
			return recheckPesananByMeta(ctx, uc, meta)
		},
		AfterSaveTulis: func(ctx context.Context, uc UserContext, _ *InternalAPIResponse, meta map[string]interface{}) string {
			return afterSavePesananVerb(ctx, uc, meta, "diperbarui")
		},
	})
	registerAksi(AksiDef{
		Nama:           "tulis_batal_pesanan",
		Jenis:          "tulis",
		Label:          "Batalkan nota pesanan (PO)",
		Deskripsi:      "Membatalkan nota pesanan (PO).",
		ParamSchema:    `{"pesanan_id": "opsional", "no_nota": "opsional", "nama_pemesan": "opsional"}`,
		PermissionsAny: []string{"manage_nota_pesanan"},
		Route:          "PUT /api/pesanan/:id/batal",
		PrepareTulis: func(ctx context.Context, uc UserContext, p map[string]interface{}, _ ReferenceData) WritePrepareResult {
			return prepareBatalPulihkanPesanan(ctx, uc, p, true)
		},
		RecheckTulis: func(ctx context.Context, uc UserContext, meta map[string]interface{}, _ ReferenceData) (string, *WritePrepareResult, error) {
			return recheckPesananByMeta(ctx, uc, meta)
		},
		AfterSaveTulis: func(ctx context.Context, uc UserContext, _ *InternalAPIResponse, meta map[string]interface{}) string {
			return afterSavePesananVerb(ctx, uc, meta, "dibatalkan")
		},
	})
	registerAksi(AksiDef{
		Nama:           "tulis_pulihkan_pesanan",
		Jenis:          "tulis",
		Label:          "Pulihkan nota pesanan (PO)",
		Deskripsi:      "Memulihkan nota pesanan (PO) yang dibatalkan.",
		ParamSchema:    `{"pesanan_id": "opsional", "no_nota": "opsional", "nama_pemesan": "opsional"}`,
		PermissionsAny: []string{"manage_nota_pesanan"},
		Route:          "PUT /api/pesanan/:id/pulihkan",
		PrepareTulis: func(ctx context.Context, uc UserContext, p map[string]interface{}, _ ReferenceData) WritePrepareResult {
			return prepareBatalPulihkanPesanan(ctx, uc, p, false)
		},
		RecheckTulis: func(ctx context.Context, uc UserContext, meta map[string]interface{}, _ ReferenceData) (string, *WritePrepareResult, error) {
			return recheckPesananByMeta(ctx, uc, meta)
		},
		AfterSaveTulis: func(ctx context.Context, uc UserContext, _ *InternalAPIResponse, meta map[string]interface{}) string {
			return afterSavePesananVerb(ctx, uc, meta, "dipulihkan")
		},
	})

	// === KELOMPOK B: PEMBELIAN BAHAN ===
	registerAksi(AksiDef{
		Nama:           "tulis_catat_pembelian",
		Jenis:          "tulis",
		Label:          "Catat pembelian bahan baku",
		Deskripsi:      "Mencatat belanja bahan baku (otomatis konversi satuan dan tambah stok). Wajib: bahan, qty, satuan, harga, tanggal, is_lunas. PENTING: selalu masukkan nominal harga ke field 'harga'. Isi 'jenis_harga'=\"total\" HANYA jika pengguna tegas menyebut kata total/semua/semuanya, atau 'jenis_harga'=\"satuan\" HANYA jika tegas menyebut per/@/masing-masing; jika tidak disebut, JANGAN isi jenis_harga.",
		ParamSchema:    `{"tanggal": "YYYY-MM-DD wajib", "is_lunas": "bool wajib", "keterangan": "opsional", "items": [{"bahan": "nama", "qty": 2, "satuan": "Sak", "harga": 275000, "jenis_harga": "total|satuan (KOSONGKAN jika pengguna tidak tegas menyebut total atau per satuan)"}]}`,
		PermissionsAny: []string{"manage_pembelian"},
		Route:          "POST /api/pembelian",
		PrepareTulis:   prepareCatatPembelian,
		AfterSaveTulis: func(ctx context.Context, uc UserContext, _ *InternalAPIResponse, meta map[string]interface{}) string {
			return afterSaveBahanStockReport(ctx, uc, meta, "✅ Pembelian bahan berhasil dicatat!")
		},
	})
	registerAksi(AksiDef{
		Nama:           "tulis_ubah_status_pembelian",
		Jenis:          "tulis",
		Label:          "Ubah status lunas pembelian",
		Deskripsi:      "Mengubah status lunas/belum lunas pada nota pembelian bahan (bisa dicari dari pembelian_id, tanggal, atau keterangan/bahan).",
		ParamSchema:    `{"pembelian_id": "angka opsional", "tanggal": "YYYY-MM-DD opsional", "keterangan": "opsional", "is_lunas": "bool wajib", "tanggal_lunas": "YYYY-MM-DD wajib jika menjadi lunas"}`,
		PermissionsAny: []string{"manage_pembelian"},
		Route:          "PUT /api/pembelian/:id/status",
		PrepareTulis:   prepareUbahStatusPembelian,
		RecheckTulis: func(ctx context.Context, uc UserContext, meta map[string]interface{}, ref ReferenceData) (string, *WritePrepareResult, error) {
			return recheckPembelianByMeta(ctx, uc, meta, ref, prepareUbahStatusPembelian)
		},
		AfterSaveTulis: func(_ context.Context, _ UserContext, _ *InternalAPIResponse, meta map[string]interface{}) string {
			return fmt.Sprintf("✅ Status pembayaran pembelian #%v berhasil diperbarui!", meta["pembelian_id"])
		},
	})
	registerAksi(AksiDef{
		Nama:           "tulis_hapus_pembelian",
		Jenis:          "tulis",
		Label:          "Hapus/batalkan pembelian bahan",
		Deskripsi:      "Membatalkan nota pembelian bahan dan mengurangi stok kembali (bisa dicari dari pembelian_id, tanggal, atau keterangan/bahan).",
		ParamSchema:    `{"pembelian_id": "angka opsional", "tanggal": "YYYY-MM-DD opsional", "keterangan": "opsional", "bahan": "opsional"}`,
		PermissionsAny: []string{"manage_pembelian"},
		Route:          "DELETE /api/pembelian/:id",
		PrepareTulis: func(ctx context.Context, uc UserContext, p map[string]interface{}, _ ReferenceData) WritePrepareResult {
			return prepareHapusPulihkanPembelian(ctx, uc, p, true)
		},
		RecheckTulis: func(ctx context.Context, uc UserContext, meta map[string]interface{}, ref ReferenceData) (string, *WritePrepareResult, error) {
			return recheckPembelianByMeta(ctx, uc, meta, ref, func(c context.Context, u UserContext, p map[string]interface{}, _ ReferenceData) WritePrepareResult {
				return prepareHapusPulihkanPembelian(c, u, p, true)
			})
		},
		AfterSaveTulis: func(_ context.Context, _ UserContext, _ *InternalAPIResponse, meta map[string]interface{}) string {
			return fmt.Sprintf("✅ Pembelian #%v berhasil dibatalkan dan stok disesuaikan kembali!", meta["pembelian_id"])
		},
	})
	registerAksi(AksiDef{
		Nama:           "tulis_pulihkan_pembelian",
		Jenis:          "tulis",
		Label:          "Pulihkan pembelian bahan",
		Deskripsi:      "Memulihkan nota pembelian bahan yang dibatalkan di tong sampah (bisa dicari dari pembelian_id, tanggal, atau keterangan).",
		ParamSchema:    `{"pembelian_id": "angka opsional", "tanggal": "YYYY-MM-DD opsional", "keterangan": "opsional"}`,
		PermissionsAny: []string{"manage_pembelian"},
		Route:          "PUT /api/pembelian/:id/pulihkan",
		PrepareTulis: func(ctx context.Context, uc UserContext, p map[string]interface{}, _ ReferenceData) WritePrepareResult {
			return prepareHapusPulihkanPembelian(ctx, uc, p, false)
		},
		RecheckTulis: func(ctx context.Context, uc UserContext, meta map[string]interface{}, ref ReferenceData) (string, *WritePrepareResult, error) {
			return recheckPembelianByMeta(ctx, uc, meta, ref, func(c context.Context, u UserContext, p map[string]interface{}, _ ReferenceData) WritePrepareResult {
				return prepareHapusPulihkanPembelian(c, u, p, false)
			})
		},
		AfterSaveTulis: func(_ context.Context, _ UserContext, _ *InternalAPIResponse, meta map[string]interface{}) string {
			return fmt.Sprintf("✅ Pembelian #%v berhasil dipulihkan!", meta["pembelian_id"])
		},
	})

	// === KELOMPOK B: PRODUKSI, BARANG RUSAK, PECAH BARANG, OPNAME, SATUAN FAVORIT ===
	registerAksi(AksiDef{
		Nama:           "tulis_produksi_masak",
		Jenis:          "tulis",
		Label:          "Catat produksi masak (batch)",
		Deskripsi:      "Mencatat produksi masak resep adonan (memotong stok bahan). Wajib: tanggal, resep, jumlah_batch.",
		ParamSchema:    `{"tanggal": "YYYY-MM-DD wajib", "resep": "nama resep wajib", "jumlah_batch": "angka > 0 wajib"}`,
		PermissionsAny: []string{"manage_produksi_masak"},
		Route:          "POST /api/produksi/masak",
		PrepareTulis:   prepareProduksiMasak,
		AfterSaveTulis: func(_ context.Context, _ UserContext, _ *InternalAPIResponse, meta map[string]interface{}) string {
			return fmt.Sprintf("✅ Produksi masak (%v) berhasil dicatat dan stok bahan terpotong!", meta["resep"])
		},
	})
	registerAksi(AksiDef{
		Nama:           "tulis_hapus_produksi_masak",
		Jenis:          "tulis",
		Label:          "Hapus catatan produksi masak",
		Deskripsi:      "Membatalkan catatan produksi masak (bisa dicari dari masak_id atau tanggal + resep) dan mengembalikan stok bahan.",
		ParamSchema:    `{"masak_id": "angka opsional", "tanggal": "YYYY-MM-DD opsional", "resep": "nama resep opsional"}`,
		PermissionsAny: []string{"manage_produksi_masak"},
		Route:          "DELETE /api/produksi/masak/:id",
		PrepareTulis:   prepareHapusProduksiMasak,
		RecheckTulis:   recheckHapusMasak,
		AfterSaveTulis: func(_ context.Context, _ UserContext, _ *InternalAPIResponse, meta map[string]interface{}) string {
			return fmt.Sprintf("✅ Catatan produksi masak #%v berhasil dibatalkan dan stok bahan dikembalikan!", meta["id"])
		},
	})
	registerAksi(AksiDef{
		Nama:           "tulis_produksi_matang",
		Jenis:          "tulis",
		Label:          "Catat produksi matang",
		Deskripsi:      "Mencatat hasil roti matang (memotong kemasan/komposit). Wajib: tanggal, barang, qty_matang.",
		ParamSchema:    `{"tanggal": "YYYY-MM-DD wajib", "barang": "nama barang wajib", "qty_matang": "angka > 0 wajib"}`,
		PermissionsAny: []string{"manage_produksi_matang"},
		Route:          "POST /api/produksi/matang",
		PrepareTulis:   prepareProduksiMatang,
		AfterSaveTulis: func(_ context.Context, _ UserContext, _ *InternalAPIResponse, meta map[string]interface{}) string {
			return fmt.Sprintf("✅ Produksi matang (%v) berhasil dicatat!", meta["barang"])
		},
	})
	registerAksi(AksiDef{
		Nama:           "tulis_hapus_produksi_matang",
		Jenis:          "tulis",
		Label:          "Hapus catatan produksi matang",
		Deskripsi:      "Membatalkan catatan produksi matang (bisa dicari dari matang_id atau tanggal + barang) dan mengembalikan stok kemasan.",
		ParamSchema:    `{"matang_id": "angka opsional", "tanggal": "YYYY-MM-DD opsional", "barang": "nama barang opsional"}`,
		PermissionsAny: []string{"manage_produksi_matang"},
		Route:          "DELETE /api/produksi/matang/:id",
		PrepareTulis:   prepareHapusProduksiMatang,
		RecheckTulis:   recheckHapusMatang,
		AfterSaveTulis: func(_ context.Context, _ UserContext, _ *InternalAPIResponse, meta map[string]interface{}) string {
			return fmt.Sprintf("✅ Catatan produksi matang #%v berhasil dibatalkan!", meta["id"])
		},
	})
	registerAksi(AksiDef{
		Nama:           "tulis_barang_rusak",
		Jenis:          "tulis",
		Label:          "Catat barang rusak/afkir",
		Deskripsi:      "Mencatat roti rusak/afkir. Wajib: tanggal, barang, qty, keterangan.",
		ParamSchema:    `{"tanggal": "YYYY-MM-DD wajib", "barang": "nama barang wajib", "qty": "angka > 0 wajib", "keterangan": "string wajib"}`,
		PermissionsAny: []string{"manage_barang_rusak"},
		Route:          "POST /api/inventory/rusak",
		PrepareTulis:   prepareBarangRusak,
		AfterSaveTulis: func(_ context.Context, _ UserContext, _ *InternalAPIResponse, meta map[string]interface{}) string {
			return fmt.Sprintf("✅ Barang rusak/afkir (%v) berhasil dicatat!", meta["barang"])
		},
	})
	registerAksi(AksiDef{
		Nama:           "tulis_hapus_barang_rusak",
		Jenis:          "tulis",
		Label:          "Hapus catatan barang rusak",
		Deskripsi:      "Menghapus catatan barang rusak (bisa dicari dari rusak_id atau tanggal + barang).",
		ParamSchema:    `{"rusak_id": "angka opsional", "tanggal": "YYYY-MM-DD opsional", "barang": "nama barang opsional"}`,
		PermissionsAny: []string{"manage_barang_rusak"},
		Route:          "DELETE /api/inventory/rusak/:id",
		PrepareTulis:   prepareHapusBarangRusak,
		RecheckTulis:   recheckHapusRusak,
		AfterSaveTulis: func(_ context.Context, _ UserContext, _ *InternalAPIResponse, meta map[string]interface{}) string {
			return fmt.Sprintf("✅ Catatan barang rusak #%v berhasil dihapus!", meta["id"])
		},
	})
	registerAksi(AksiDef{
		Nama:           "tulis_pecah_barang",
		Jenis:          "tulis",
		Label:          "Catat pecah barang (konversi)",
		Deskripsi:      "Mencatat pemecahan bahan utuh menjadi bahan hasil. Wajib: tanggal, bahan_asal, qty_asal, hasil [{bahan_hasil, qty_hasil}].",
		ParamSchema:    `{"tanggal": "YYYY-MM-DD wajib", "bahan_asal": "nama bahan", "qty_asal": 1, "hasil": [{"bahan_hasil": "nama", "qty_hasil": 20}], "keterangan": "opsional"}`,
		PermissionsAny: []string{"manage_pecah_barang"},
		Route:          "POST /api/inventory/pecah-barang",
		PrepareTulis:   preparePecahBarang,
		AfterSaveTulis: func(ctx context.Context, uc UserContext, _ *InternalAPIResponse, meta map[string]interface{}) string {
			return afterSaveBahanStockReport(ctx, uc, meta, "✅ Pecah barang berhasil dicatat!")
		},
	})
	registerAksi(AksiDef{
		Nama:           "tulis_hapus_pecah_barang",
		Jenis:          "tulis",
		Label:          "Hapus catatan pecah barang",
		Deskripsi:      "Membatalkan riwayat pecah barang (bisa dicari dari pecah_id, tanggal, atau bahan_asal) dan mengembalikan stok.",
		ParamSchema:    `{"pecah_id": "angka opsional", "tanggal": "YYYY-MM-DD opsional", "bahan_asal": "opsional"}`,
		PermissionsAny: []string{"manage_pecah_barang"},
		Route:          "DELETE /api/inventory/pecah-barang/:id",
		PrepareTulis:   prepareHapusPecahBarang,
		RecheckTulis:   recheckHapusPecah,
		AfterSaveTulis: func(_ context.Context, _ UserContext, _ *InternalAPIResponse, meta map[string]interface{}) string {
			return fmt.Sprintf("✅ Riwayat pecah barang #%v dibatalkan dan stok dikembalikan!", meta["id"])
		},
	})
	registerAksi(AksiDef{
		Nama:           "tulis_opname",
		Jenis:          "tulis",
		Label:          "Catat stock opname bahan",
		Deskripsi:      "Melakukan stock opname fisik bahan baku (otomatis konversi satuan). Wajib: bahan, stok_fisik, satuan.",
		ParamSchema:    `{"bahan": "nama bahan wajib", "stok_fisik": "angka >= 0 wajib", "satuan": "satuan wajib", "keterangan": "opsional"}`,
		PermissionsAny: []string{"manage_opname"},
		Route:          "POST /api/opname",
		PrepareTulis:   prepareOpname,
		RecheckTulis:   recheckOpname,
		AfterSaveTulis: func(ctx context.Context, uc UserContext, _ *InternalAPIResponse, meta map[string]interface{}) string {
			return afterSaveBahanStockReport(ctx, uc, meta, "✅ Stock opname berhasil dicatat!")
		},
	})
	registerAksi(AksiDef{
		Nama:           "tulis_satuan_favorit",
		Jenis:          "tulis",
		Label:          "Ubah satuan favorit bahan",
		Deskripsi:      "Mengubah satuan tampilan favorit untuk sebuah bahan.",
		ParamSchema:    `{"bahan": "nama bahan wajib", "satuan_terpilih": "nama satuan atau 'dasar' wajib"}`,
		PermissionsAny: []string{"manage_master_bahan"},
		Route:          "PUT /api/bahan/:id/satuan-terpilih",
		PrepareTulis:   prepareSatuanFavorit,
		AfterSaveTulis: func(ctx context.Context, uc UserContext, _ *InternalAPIResponse, meta map[string]interface{}) string {
			return afterSaveBahanStockReport(ctx, uc, meta, "✅ Satuan favorit bahan berhasil diubah!")
		},
	})

	// === KELOMPOK B: MASTER TAMBAH/UBAH, SATUAN, SAMPAH, SNAPSHOT ASET ===
	registerAksi(AksiDef{
		Nama:           "tulis_tambah_toko",
		Jenis:          "tulis",
		Label:          "Tambah master toko baru",
		Deskripsi:      "Menambah toko mitra baru. Wajib: nama_toko, alamat, no_telp.",
		ParamSchema:    `{"nama_toko": "wajib", "alamat": "wajib", "no_telp": "wajib", "siklus": "Harian|SiklusDua|KamisSenin|JumatSelasa|SabtuRabu opsional"}`,
		PermissionsAny: []string{"manage_master_toko"},
		Route:          "POST /api/tokos",
		PrepareTulis:   prepareTambahToko,
		AfterSaveTulis: func(_ context.Context, _ UserContext, _ *InternalAPIResponse, meta map[string]interface{}) string {
			return fmt.Sprintf("✅ Toko '%v' berhasil ditambahkan!", meta["nama"])
		},
	})
	registerAksi(AksiDef{
		Nama:           "tulis_ubah_toko",
		Jenis:          "tulis",
		Label:          "Ubah data master toko",
		Deskripsi:      "Mengubah data toko mitra yang sudah ada.",
		ParamSchema:    `{"toko": "nama toko wajib", "nama_baru": "opsional", "alamat": "opsional", "no_telp": "opsional", "siklus": "opsional"}`,
		PermissionsAny: []string{"manage_master_toko"},
		Route:          "PUT /api/tokos/:id",
		PrepareTulis:   prepareUbahToko,
		AfterSaveTulis: func(_ context.Context, _ UserContext, _ *InternalAPIResponse, meta map[string]interface{}) string {
			return fmt.Sprintf("✅ Data toko '%v' berhasil diperbarui!", meta["nama"])
		},
	})
	registerAksi(AksiDef{
		Nama:           "tulis_tambah_barang",
		Jenis:          "tulis",
		Label:          "Tambah master barang baru",
		Deskripsi:      "Menambah produk/roti baru ke master barang. Wajib: nama_barang, harga_default.",
		ParamSchema:    `{"nama_barang": "wajib", "harga_default": "angka > 0 wajib", "masa_simpan": "hari opsional"}`,
		PermissionsAny: []string{"manage_master_barang"},
		Route:          "POST /api/barangs",
		PrepareTulis:   prepareTambahBarang,
		AfterSaveTulis: func(_ context.Context, _ UserContext, _ *InternalAPIResponse, meta map[string]interface{}) string {
			return fmt.Sprintf("✅ Barang '%v' berhasil ditambahkan!", meta["nama"])
		},
	})
	registerAksi(AksiDef{
		Nama:           "tulis_ubah_barang",
		Jenis:          "tulis",
		Label:          "Ubah data master barang",
		Deskripsi:      "Mengubah data master barang (nama, harga default, masa simpan).",
		ParamSchema:    `{"barang": "nama barang wajib", "nama_baru": "opsional", "harga_default": "angka opsional", "masa_simpan": "hari opsional"}`,
		PermissionsAny: []string{"manage_master_barang"},
		Route:          "PUT /api/barangs/:id",
		PrepareTulis:   prepareUbahBarang,
		AfterSaveTulis: func(_ context.Context, _ UserContext, _ *InternalAPIResponse, meta map[string]interface{}) string {
			return fmt.Sprintf("✅ Data barang '%v' berhasil diperbarui!", meta["nama"])
		},
	})
	registerAksi(AksiDef{
		Nama:           "tulis_tambah_bahan",
		Jenis:          "tulis",
		Label:          "Tambah master bahan baku baru",
		Deskripsi:      "Menambah master bahan baku baru. Wajib: nama_bahan, satuan, batas_minimum, harga_saat_ini.",
		ParamSchema:    `{"nama_bahan": "wajib", "satuan": "wajib", "batas_minimum": "angka wajib", "harga_saat_ini": "angka wajib"}`,
		PermissionsAny: []string{"manage_master_bahan"},
		Route:          "POST /api/bahan",
		PrepareTulis:   prepareTambahBahan,
		AfterSaveTulis: func(_ context.Context, _ UserContext, _ *InternalAPIResponse, meta map[string]interface{}) string {
			return fmt.Sprintf("✅ Bahan '%v' berhasil ditambahkan!", meta["nama"])
		},
	})
	registerAksi(AksiDef{
		Nama:           "tulis_ubah_bahan",
		Jenis:          "tulis",
		Label:          "Ubah data master bahan",
		Deskripsi:      "Mengubah data master bahan baku (nama, satuan, batas minimum, harga).",
		ParamSchema:    `{"bahan": "nama bahan wajib", "nama_baru": "opsional", "satuan": "opsional", "batas_minimum": "angka opsional", "harga_saat_ini": "angka opsional"}`,
		PermissionsAny: []string{"manage_master_bahan"},
		Route:          "PUT /api/bahan/:id",
		PrepareTulis:   prepareUbahBahan,
		AfterSaveTulis: func(_ context.Context, _ UserContext, _ *InternalAPIResponse, meta map[string]interface{}) string {
			return fmt.Sprintf("✅ Data bahan '%v' berhasil diperbarui!", meta["nama"])
		},
	})
	registerAksi(AksiDef{
		Nama:           "tulis_tambah_satuan",
		Jenis:          "tulis",
		Label:          "Tambah satuan konversi bahan",
		Deskripsi:      "Menambah satuan konversi baru untuk sebuah bahan. Wajib: bahan, nama_satuan, nilai_konversi.",
		ParamSchema:    `{"bahan": "nama bahan wajib", "nama_satuan": "wajib", "nilai_konversi": "angka > 0 wajib"}`,
		PermissionsAny: []string{"manage_master_bahan"},
		Route:          "POST /api/satuan",
		PrepareTulis:   prepareTambahSatuan,
		AfterSaveTulis: func(_ context.Context, _ UserContext, _ *InternalAPIResponse, meta map[string]interface{}) string {
			return fmt.Sprintf("✅ Satuan konversi '%v' untuk %v berhasil ditambahkan!", meta["satuan"], meta["bahan"])
		},
	})
	registerAksi(AksiDef{
		Nama:           "tulis_pulihkan_sampah",
		Jenis:          "tulis",
		Label:          "Pulihkan data dari tong sampah",
		Deskripsi:      "Memulihkan data terhapus dari tong sampah (toko, barang, bahan, resep, atau komposit).",
		ParamSchema:    `{"type": "toko|barang|bahan|resep|komposit wajib", "id": "angka opsional", "nama": "string opsional"}`,
		PermissionsAny: []string{"manage_sampah"},
		Route:          "PUT /api/sampah/:type/:id",
		PrepareTulis:   preparePulihkanSampah,
		AfterSaveTulis: func(_ context.Context, _ UserContext, _ *InternalAPIResponse, meta map[string]interface{}) string {
			return fmt.Sprintf("✅ Data %v '%v' berhasil dipulihkan dari tong sampah!", meta["type"], meta["nama"])
		},
	})
	registerAksi(AksiDef{
		Nama:           "tulis_snapshot_aset",
		Jenis:          "tulis",
		Label:          "Simpan snapshot aset",
		Deskripsi:      "Mengunci snapshot nilai aset pada tanggal tertentu. Wajib: bulan (YYYY-MM-DD).",
		ParamSchema:    `{"bulan": "YYYY-MM-DD wajib"}`,
		PermissionsAny: []string{"view_analisis_aset"},
		Route:          "POST /api/aset/snapshot",
		PrepareTulis:   prepareSnapshotAset,
		AfterSaveTulis: func(_ context.Context, _ UserContext, _ *InternalAPIResponse, meta map[string]interface{}) string {
			return fmt.Sprintf("✅ Snapshot aset untuk %s berhasil dikunci!", FormatTanggalIndo(fmt.Sprintf("%v", meta["bulan"])))
		},
	})
}
