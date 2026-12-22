package asisten

import (
	"fmt"
	"sort"
	"strings"
)

// MaxTanyaSources adalah batas maksimal sumber data dalam satu rencana tanya_data.
const MaxTanyaSources = 5

// CatalogField mendeskripsikan satu field yang diizinkan pada sebuah sumber data.
type CatalogField struct {
	Nama      string // Nama field kanonik
	Tipe      string // "string", "number", "bool", "date"
	Deskripsi string // Arti field dalam bahasa Indonesia
}

// CatalogSource mendeskripsikan satu sumber data baca yang diizinkan untuk tanya_data.
// Semua sumber hanya mengambil data melalui route GET yang sudah ada dengan JWT pengguna.
type CatalogSource struct {
	Nama           string
	Label          string
	RouteGET       string
	PermissionsAny []string // Kosong = cukup login; terisi = butuh salah satu permission (Superadmin selalu lolos)
	DateField      string   // Field tanggal utama untuk filter periode / tren (kosong jika data master)
	JoinKeys       []string // Kunci gabungan yang didukung: toko, barang, bahan, tanggal
	Deskripsi      string
	Fields         []CatalogField
}

// ForbiddenCatalogNames berisi nama sumber/field sensitif yang TIDAK PERNAH boleh ada di katalog.
var ForbiddenCatalogNames = []string{
	"admin", "admins", "role", "roles", "permission", "permissions",
	"password", "passwd", "token", "jwt", "secret", "api_key",
	"pengaturan", "pengaturan_sistem", "pengaturan_sistems", "saklar",
	"asisten_log", "asisten_pending", "asisten_telegram_link", "asisten_kode_hubung",
	"failed_login_attempts", "locked_until", "legacy_role",
}

var catalogSources []CatalogSource
var catalogMap map[string]CatalogSource

func init() {
	initDataCatalog()
}

func initDataCatalog() {
	catalogSources = []CatalogSource{
		{
			Nama:           "nota",
			Label:          "Nota Reguler",
			RouteGET:       "GET /api/notas",
			PermissionsAny: []string{"view_riwayat_nota"},
			DateField:      "tanggal_kirim",
			JoinKeys:       []string{"toko", "tanggal"},
			Deskripsi:      "Daftar nota kiriman reguler per toko (default mengecualikan status DIBATALKAN kecuali diminta).",
			Fields: []CatalogField{
				{Nama: "id", Tipe: "number", Deskripsi: "ID unik nota reguler"},
				{Nama: "no_nota", Tipe: "string", Deskripsi: "Nomor nota reguler"},
				{Nama: "toko_id", Tipe: "number", Deskripsi: "ID toko mitra"},
				{Nama: "nama_toko", Tipe: "string", Deskripsi: "Nama toko mitra pada nota"},
				{Nama: "tanggal_kirim", Tipe: "date", Deskripsi: "Tanggal pengiriman nota (YYYY-MM-DD)"},
				{Nama: "siklus", Tipe: "string", Deskripsi: "Siklus pengiriman nota (HARIAN/SiklusDua/dll)"},
				{Nama: "is_harian", Tipe: "bool", Deskripsi: "Penanda apakah toko bertipe harian"},
				{Nama: "jumlah_kirim", Tipe: "number", Deskripsi: "Total nilai rupiah barang dikirim sebelum retur/diskon"},
				{Nama: "jumlah_retur", Tipe: "number", Deskripsi: "Total nilai rupiah barang diretur"},
				{Nama: "total_diskon", Tipe: "number", Deskripsi: "Nilai potongan diskon nota"},
				{Nama: "total_voucher", Tipe: "number", Deskripsi: "Nilai potongan voucher nota"},
				{Nama: "diskon_total", Tipe: "number", Deskripsi: "Gabungan diskon dan voucher (total_diskon + total_voucher)"},
				{Nama: "total_bayar", Tipe: "number", Deskripsi: "Pendapatan bersih nota (jumlah_kirim - jumlah_retur - total_diskon - total_voucher)"},
				{Nama: "persentase_retur", Tipe: "number", Deskripsi: "Persentase retur terhadap kirim (jumlah_retur / jumlah_kirim * 100)"},
				{Nama: "status", Tipe: "string", Deskripsi: "Status nota: KIRIM, SELESAI, atau DIBATALKAN"},
				{Nama: "is_lunas", Tipe: "bool", Deskripsi: "Status pelunasan nota (true=lunas, false=belum lunas/piutang)"},
				{Nama: "tanggal_lunas", Tipe: "date", Deskripsi: "Tanggal pelunasan nota jika sudah lunas"},
				{Nama: "umur_hari", Tipe: "number", Deskripsi: "Umur piutang dalam hari dari tanggal_kirim sampai tanggal acuan"},
			},
		},
		{
			Nama:           "nota_detail",
			Label:          "Detail Barang Nota Reguler",
			RouteGET:       "GET /api/notas",
			PermissionsAny: []string{"view_riwayat_nota"},
			DateField:      "tanggal_kirim",
			JoinKeys:       []string{"toko", "barang", "tanggal"},
			Deskripsi:      "Rincian per barang di dalam setiap nota reguler (default mengecualikan nota DIBATALKAN).",
			Fields: []CatalogField{
				{Nama: "nota_id", Tipe: "number", Deskripsi: "ID induk nota reguler"},
				{Nama: "no_nota", Tipe: "string", Deskripsi: "Nomor nota reguler"},
				{Nama: "toko_id", Tipe: "number", Deskripsi: "ID toko mitra"},
				{Nama: "nama_toko", Tipe: "string", Deskripsi: "Nama toko mitra"},
				{Nama: "tanggal_kirim", Tipe: "date", Deskripsi: "Tanggal kirim nota (YYYY-MM-DD)"},
				{Nama: "status", Tipe: "string", Deskripsi: "Status nota induk"},
				{Nama: "is_lunas", Tipe: "bool", Deskripsi: "Status pelunasan nota induk"},
				{Nama: "barang_id", Tipe: "number", Deskripsi: "ID produk/barang"},
				{Nama: "nama_barang", Tipe: "string", Deskripsi: "Nama produk/roti pada detail nota"},
				{Nama: "banyak_kirim", Tipe: "number", Deskripsi: "Jumlah pcs barang dikirim"},
				{Nama: "banyak_retur", Tipe: "number", Deskripsi: "Jumlah pcs barang diretur"},
				{Nama: "qty_laku", Tipe: "number", Deskripsi: "Jumlah pcs barang laku terjual (banyak_kirim - banyak_retur)"},
				{Nama: "harga_jual", Tipe: "number", Deskripsi: "Harga jual per pcs saat transaksi"},
				{Nama: "harga_kirim", Tipe: "number", Deskripsi: "Nilai rupiah barang dikirim (banyak_kirim * harga_jual)"},
				{Nama: "harga_retur", Tipe: "number", Deskripsi: "Nilai rupiah barang diretur (banyak_retur * harga_jual)"},
				{Nama: "nilai_laku", Tipe: "number", Deskripsi: "Nilai rupiah barang laku (harga_kirim - harga_retur)"},
				{Nama: "persentase_retur", Tipe: "number", Deskripsi: "Persentase qty retur terhadap qty kirim"},
			},
		},
		{
			Nama:           "pesanan",
			Label:          "Nota Pesanan (PO)",
			RouteGET:       "GET /api/pesanan/riwayat",
			PermissionsAny: []string{"view_riwayat_pesanan"},
			DateField:      "tanggal_kirim",
			JoinKeys:       []string{"toko", "tanggal"},
			Deskripsi:      "Daftar nota pesanan/PO beserta DP, ongkir, voucher, sisa tagihan, dan status lunas (default tanpa DIBATALKAN).",
			Fields: []CatalogField{
				{Nama: "id", Tipe: "number", Deskripsi: "ID unik nota pesanan"},
				{Nama: "no_nota", Tipe: "string", Deskripsi: "Nomor nota pesanan (PO/...)"},
				{Nama: "nama_pemesan", Tipe: "string", Deskripsi: "Nama pemesan"},
				{Nama: "toko_id", Tipe: "number", Deskripsi: "ID toko mitra pengambilan (0 jika PABRIK)"},
				{Nama: "nama_toko", Tipe: "string", Deskripsi: "Titik pengambilan (nama toko mitra atau PABRIK)"},
				{Nama: "jenis_pengambilan", Tipe: "string", Deskripsi: "Jenis pengambilan: PABRIK atau MITRA"},
				{Nama: "tanggal_kirim", Tipe: "date", Deskripsi: "Tanggal pengiriman/pengambilan pesanan"},
				{Nama: "total_bayar", Tipe: "number", Deskripsi: "Subtotal nilai barang pesanan sebelum voucher"},
				{Nama: "ongkir", Tipe: "number", Deskripsi: "Biaya ongkos kirim pesanan"},
				{Nama: "uang_muka", Tipe: "number", Deskripsi: "Uang muka / DP yang sudah dibayar"},
				{Nama: "total_voucher", Tipe: "number", Deskripsi: "Nilai potongan voucher pesanan"},
				{Nama: "pendapatan", Tipe: "number", Deskripsi: "Pendapatan pesanan sesuai rumus aplikasi (total_bayar - total_voucher)"},
				{Nama: "sisa_tagihan", Tipe: "number", Deskripsi: "Sisa tagihan pesanan (total_bayar + ongkir - uang_muka - total_voucher)"},
				{Nama: "status", Tipe: "string", Deskripsi: "Status pesanan: MENUNGGU, BELUM DIAMBIL, DIAMBIL, atau DIBATALKAN"},
				{Nama: "is_lunas", Tipe: "bool", Deskripsi: "Status pelunasan pesanan"},
				{Nama: "tanggal_lunas", Tipe: "date", Deskripsi: "Tanggal pelunasan pesanan jika sudah lunas"},
				{Nama: "umur_hari", Tipe: "number", Deskripsi: "Umur piutang pesanan dalam hari sejak tanggal_kirim"},
			},
		},
		{
			Nama:           "pesanan_detail",
			Label:          "Detail Barang Pesanan (PO)",
			RouteGET:       "GET /api/pesanan/riwayat",
			PermissionsAny: []string{"view_riwayat_pesanan"},
			DateField:      "tanggal_kirim",
			JoinKeys:       []string{"toko", "barang", "tanggal"},
			Deskripsi:      "Rincian barang pada tiap nota pesanan/PO (default tanpa DIBATALKAN).",
			Fields: []CatalogField{
				{Nama: "pesanan_id", Tipe: "number", Deskripsi: "ID induk nota pesanan"},
				{Nama: "no_nota", Tipe: "string", Deskripsi: "Nomor nota pesanan"},
				{Nama: "nama_pemesan", Tipe: "string", Deskripsi: "Nama pemesan"},
				{Nama: "toko_id", Tipe: "number", Deskripsi: "ID toko titik ambil (0 jika PABRIK)"},
				{Nama: "nama_toko", Tipe: "string", Deskripsi: "Titik ambil pesanan"},
				{Nama: "tanggal_kirim", Tipe: "date", Deskripsi: "Tanggal kirim pesanan"},
				{Nama: "status", Tipe: "string", Deskripsi: "Status pesanan"},
				{Nama: "is_lunas", Tipe: "bool", Deskripsi: "Status pelunasan pesanan"},
				{Nama: "barang_id", Tipe: "number", Deskripsi: "ID master barang (0 jika barang kustom)"},
				{Nama: "nama_barang", Tipe: "string", Deskripsi: "Nama barang pesanan (master atau kustom)"},
				{Nama: "banyak", Tipe: "number", Deskripsi: "Jumlah pcs dipesan"},
				{Nama: "harga_jual", Tipe: "number", Deskripsi: "Harga jual satuan"},
				{Nama: "subtotal", Tipe: "number", Deskripsi: "Nilai subtotal item (banyak * harga_jual)"},
			},
		},
		{
			Nama:           "kas",
			Label:          "Transaksi & Saldo Kas",
			RouteGET:       "GET /api/kas",
			PermissionsAny: []string{"manage_kas"},
			DateField:      "tanggal",
			JoinKeys:       []string{"tanggal"},
			Deskripsi:      "Riwayat transaksi kas masuk/keluar per kategori beserta saldo saat ini dan saldo akhir periode.",
			Fields: []CatalogField{
				{Nama: "id", Tipe: "number", Deskripsi: "ID transaksi kas"},
				{Nama: "tanggal", Tipe: "date", Deskripsi: "Tanggal transaksi kas (YYYY-MM-DD)"},
				{Nama: "kategori", Tipe: "string", Deskripsi: "Kategori kas: RUMAH_TANGGA, BAHAN, REGULER, PESANAN, GAJIAN, KASBON, SALDO_AWAL"},
				{Nama: "jenis", Tipe: "string", Deskripsi: "Arah arus kas: MASUK atau KELUAR"},
				{Nama: "nominal", Tipe: "number", Deskripsi: "Nominal transaksi dalam rupiah"},
				{Nama: "keterangan", Tipe: "string", Deskripsi: "Catatan uraian transaksi kas"},
				{Nama: "no_nota_ref", Tipe: "string", Deskripsi: "Nomor nota referensi jika hasil sinkronisasi"},
				{Nama: "saldo_saat_ini", Tipe: "number", Deskripsi: "Saldo kas saat ini dari master kas"},
				{Nama: "saldo_akhir_periode", Tipe: "number", Deskripsi: "Saldo kas pada akhir periode yang diminta"},
			},
		},
		{
			Nama:           "pembelian",
			Label:          "Nota Pembelian Bahan",
			RouteGET:       "GET /api/pembelian",
			PermissionsAny: []string{"manage_pembelian"},
			DateField:      "tanggal",
			JoinKeys:       []string{"tanggal"},
			Deskripsi:      "Daftar nota belanja bahan baku (hanya data aktif, tidak termasuk yang dihapus).",
			Fields: []CatalogField{
				{Nama: "id", Tipe: "number", Deskripsi: "ID nota pembelian bahan"},
				{Nama: "tanggal", Tipe: "date", Deskripsi: "Tanggal pembelian bahan (YYYY-MM-DD)"},
				{Nama: "total_biaya", Tipe: "number", Deskripsi: "Grand total biaya satu struk pembelian"},
				{Nama: "keterangan", Tipe: "string", Deskripsi: "Keterangan/supplier nota pembelian"},
				{Nama: "is_lunas", Tipe: "bool", Deskripsi: "Status lunas (false berarti hutang pembelian)"},
				{Nama: "tanggal_lunas", Tipe: "date", Deskripsi: "Tanggal pelunasan pembelian jika sudah lunas"},
				{Nama: "umur_hari", Tipe: "number", Deskripsi: "Umur hutang pembelian dalam hari sejak tanggal pembelian"},
				{Nama: "jumlah_item", Tipe: "number", Deskripsi: "Jumlah macam bahan pada struk pembelian"},
			},
		},
		{
			Nama:           "pembelian_detail",
			Label:          "Rincian & Riwayat Harga Pembelian Bahan",
			RouteGET:       "GET /api/pembelian",
			PermissionsAny: []string{"manage_pembelian"},
			DateField:      "tanggal",
			JoinKeys:       []string{"bahan", "tanggal"},
			Deskripsi:      "Rincian tiap bahan pada pembelian, termasuk riwayat harga beli per satuan dasar dari waktu ke waktu.",
			Fields: []CatalogField{
				{Nama: "pembelian_id", Tipe: "number", Deskripsi: "ID nota pembelian induk"},
				{Nama: "tanggal", Tipe: "date", Deskripsi: "Tanggal pembelian bahan"},
				{Nama: "is_lunas", Tipe: "bool", Deskripsi: "Status lunas nota pembelian"},
				{Nama: "keterangan", Tipe: "string", Deskripsi: "Keterangan struk pembelian"},
				{Nama: "bahan_id", Tipe: "number", Deskripsi: "ID bahan baku"},
				{Nama: "nama_bahan", Tipe: "string", Deskripsi: "Nama bahan baku yang dibeli"},
				{Nama: "satuan", Tipe: "string", Deskripsi: "Satuan dasar bahan (gr/ml/pcs/lmbr)"},
				{Nama: "qty", Tipe: "number", Deskripsi: "Jumlah bahan dibeli dalam satuan dasar"},
				{Nama: "harga_beli_satuan", Tipe: "number", Deskripsi: "Harga beli per 1 satuan dasar pada tanggal pembelian"},
				{Nama: "subtotal", Tipe: "number", Deskripsi: "Subtotal biaya item bahan"},
			},
		},
		{
			Nama:           "bahan",
			Label:          "Master Bahan & Stok Gudang",
			RouteGET:       "GET /api/bahan",
			PermissionsAny: nil,
			DateField:      "",
			JoinKeys:       []string{"bahan"},
			Deskripsi:      "Daftar bahan baku aktif, stok saat ini, batas minimum, harga satuan dasar, dan nilai persediaan.",
			Fields: []CatalogField{
				{Nama: "id", Tipe: "number", Deskripsi: "ID master bahan"},
				{Nama: "nama_bahan", Tipe: "string", Deskripsi: "Nama bahan baku"},
				{Nama: "satuan", Tipe: "string", Deskripsi: "Satuan dasar stok bahan"},
				{Nama: "satuan_terpilih", Tipe: "string", Deskripsi: "Satuan tampilan favorit bahan"},
				{Nama: "stok", Tipe: "number", Deskripsi: "Jumlah stok gudang saat ini dalam satuan dasar"},
				{Nama: "batas_minimum", Tipe: "number", Deskripsi: "Ambang batas minimum stok bahan"},
				{Nama: "harga_saat_ini", Tipe: "number", Deskripsi: "Harga beli terakhir per 1 satuan dasar"},
				{Nama: "nilai_persediaan", Tipe: "number", Deskripsi: "Nilai persediaan bahan (stok * harga_saat_ini)"},
				{Nama: "selisih_minimum", Tipe: "number", Deskripsi: "Selisih stok terhadap batas minimum (stok - batas_minimum)"},
				{Nama: "menipis", Tipe: "bool", Deskripsi: "True jika batas_minimum > 0 dan stok <= batas_minimum"},
				{Nama: "stok_habis", Tipe: "bool", Deskripsi: "True jika stok <= 0"},
			},
		},
		{
			Nama:           "konversi_satuan",
			Label:          "Konversi Satuan Bahan",
			RouteGET:       "GET /api/bahan",
			PermissionsAny: nil,
			DateField:      "",
			JoinKeys:       []string{"bahan"},
			Deskripsi:      "Daftar satuan konversi bahan (misalnya Sak, Dus, Kg) beserta faktor pengali ke satuan dasar.",
			Fields: []CatalogField{
				{Nama: "id", Tipe: "number", Deskripsi: "ID konversi satuan"},
				{Nama: "bahan_id", Tipe: "number", Deskripsi: "ID bahan baku"},
				{Nama: "nama_bahan", Tipe: "string", Deskripsi: "Nama bahan baku"},
				{Nama: "satuan_dasar", Tipe: "string", Deskripsi: "Satuan dasar bahan"},
				{Nama: "nama_satuan", Tipe: "string", Deskripsi: "Nama satuan konversi (mis. Sak)"},
				{Nama: "nilai_konversi", Tipe: "number", Deskripsi: "Jumlah satuan dasar dalam 1 satuan konversi"},
				{Nama: "harga_per_satuan_konversi", Tipe: "number", Deskripsi: "Estimasi harga 1 satuan konversi (harga_saat_ini * nilai_konversi)"},
				{Nama: "stok_dalam_satuan", Tipe: "number", Deskripsi: "Stok saat ini dikonversi ke satuan tersebut (stok / nilai_konversi)"},
			},
		},
		{
			Nama:           "produksi_masak",
			Label:          "Produksi Masak (Adonan)",
			RouteGET:       "GET /api/produksi/masak",
			PermissionsAny: []string{"manage_produksi_masak"},
			DateField:      "tanggal",
			JoinKeys:       []string{"tanggal"},
			Deskripsi:      "Catatan jumlah batch adonan yang dimasak per resep dan tanggal.",
			Fields: []CatalogField{
				{Nama: "id", Tipe: "number", Deskripsi: "ID catatan produksi masak"},
				{Nama: "tanggal", Tipe: "date", Deskripsi: "Tanggal produksi masak"},
				{Nama: "resep_id", Tipe: "number", Deskripsi: "ID resep adonan"},
				{Nama: "nama_resep", Tipe: "string", Deskripsi: "Nama resep adonan"},
				{Nama: "jumlah_batch", Tipe: "number", Deskripsi: "Jumlah batch resep yang dimasak"},
				{Nama: "total_adonan", Tipe: "number", Deskripsi: "Total gramasi adonan (jumlah_batch * target_gramasi)"},
			},
		},
		{
			Nama:           "produksi_matang",
			Label:          "Produksi Matang (Hasil Roti)",
			RouteGET:       "GET /api/produksi/matang",
			PermissionsAny: []string{"manage_produksi_matang"},
			DateField:      "tanggal",
			JoinKeys:       []string{"barang", "tanggal"},
			Deskripsi:      "Catatan jumlah fisik roti matang per barang dan tanggal.",
			Fields: []CatalogField{
				{Nama: "id", Tipe: "number", Deskripsi: "ID catatan produksi matang"},
				{Nama: "tanggal", Tipe: "date", Deskripsi: "Tanggal roti matang"},
				{Nama: "barang_id", Tipe: "number", Deskripsi: "ID produk/barang"},
				{Nama: "nama_barang", Tipe: "string", Deskripsi: "Nama produk/roti matang"},
				{Nama: "qty_matang", Tipe: "number", Deskripsi: "Jumlah pcs roti matang"},
			},
		},
		{
			Nama:           "barang_rusak",
			Label:          "Barang Rusak / Afkir",
			RouteGET:       "GET /api/inventory/rusak",
			PermissionsAny: []string{"manage_barang_rusak"},
			DateField:      "tanggal",
			JoinKeys:       []string{"barang", "tanggal"},
			Deskripsi:      "Catatan roti rusak, basi, tester, atau afkir per barang dan tanggal.",
			Fields: []CatalogField{
				{Nama: "id", Tipe: "number", Deskripsi: "ID catatan barang rusak"},
				{Nama: "tanggal", Tipe: "date", Deskripsi: "Tanggal pencatatan afkir"},
				{Nama: "barang_id", Tipe: "number", Deskripsi: "ID barang"},
				{Nama: "nama_barang", Tipe: "string", Deskripsi: "Nama barang yang rusak/afkir"},
				{Nama: "qty", Tipe: "number", Deskripsi: "Jumlah pcs rusak/afkir"},
				{Nama: "keterangan", Tipe: "string", Deskripsi: "Alasan/keterangan barang rusak"},
			},
		},
		{
			Nama:           "pecah_barang",
			Label:          "Pecah Barang (Konversi Bahan)",
			RouteGET:       "GET /api/inventory/pecah-barang",
			PermissionsAny: []string{"manage_pecah_barang"},
			DateField:      "tanggal",
			JoinKeys:       []string{"bahan", "tanggal"},
			Deskripsi:      "Riwayat pemecahan bahan utuh menjadi bahan pecahan hasil.",
			Fields: []CatalogField{
				{Nama: "id", Tipe: "number", Deskripsi: "ID riwayat pecah barang"},
				{Nama: "tanggal", Tipe: "date", Deskripsi: "Tanggal pecah barang"},
				{Nama: "bahan_asal_id", Tipe: "number", Deskripsi: "ID bahan utuh asal"},
				{Nama: "nama_bahan_asal", Tipe: "string", Deskripsi: "Nama bahan asal yang dipecah"},
				{Nama: "qty_asal", Tipe: "number", Deskripsi: "Jumlah bahan asal yang digunakan"},
				{Nama: "bahan_hasil_id", Tipe: "number", Deskripsi: "ID bahan hasil pecahan"},
				{Nama: "nama_bahan_hasil", Tipe: "string", Deskripsi: "Nama bahan hasil pecahan"},
				{Nama: "qty_hasil", Tipe: "number", Deskripsi: "Jumlah bahan hasil pecahan"},
				{Nama: "keterangan", Tipe: "string", Deskripsi: "Keterangan pecah barang"},
			},
		},
		{
			Nama:           "opname",
			Label:          "Riwayat Stock Opname",
			RouteGET:       "GET /api/opname",
			PermissionsAny: []string{"manage_opname"},
			DateField:      "tanggal",
			JoinKeys:       []string{"bahan", "tanggal"},
			Deskripsi:      "Riwayat penyesuaian stok fisik gudang (stok sistem, stok fisik, selisih).",
			Fields: []CatalogField{
				{Nama: "id", Tipe: "number", Deskripsi: "ID catatan stock opname"},
				{Nama: "tanggal", Tipe: "date", Deskripsi: "Tanggal pelaksanaan stock opname"},
				{Nama: "bahan_id", Tipe: "number", Deskripsi: "ID bahan baku"},
				{Nama: "nama_bahan", Tipe: "string", Deskripsi: "Nama bahan baku yang di-opname"},
				{Nama: "satuan", Tipe: "string", Deskripsi: "Satuan dasar bahan"},
				{Nama: "stok_sistem", Tipe: "number", Deskripsi: "Stok tercatat di sistem sebelum opname"},
				{Nama: "stok_fisik", Tipe: "number", Deskripsi: "Stok hasil hitungan fisik"},
				{Nama: "selisih", Tipe: "number", Deskripsi: "Selisih stok (stok_fisik - stok_sistem)"},
				{Nama: "keterangan", Tipe: "string", Deskripsi: "Keterangan stock opname"},
			},
		},
		{
			Nama:           "resep",
			Label:          "Master Resep & Komposisi Bahan",
			RouteGET:       "GET /api/resep",
			PermissionsAny: []string{"manage_resep"},
			DateField:      "",
			JoinKeys:       []string{"bahan"},
			Deskripsi:      "Komposisi bahan per 1 batch resep adonan beserta hitungan stok cukup berapa batch.",
			Fields: []CatalogField{
				{Nama: "resep_id", Tipe: "number", Deskripsi: "ID master resep"},
				{Nama: "nama_resep", Tipe: "string", Deskripsi: "Nama resep adonan"},
				{Nama: "target_gramasi", Tipe: "number", Deskripsi: "Target berat adonan per 1 batch (gram)"},
				{Nama: "bahan_id", Tipe: "number", Deskripsi: "ID bahan baku pada resep"},
				{Nama: "nama_bahan", Tipe: "string", Deskripsi: "Nama bahan baku pada resep"},
				{Nama: "satuan", Tipe: "string", Deskripsi: "Satuan dasar bahan"},
				{Nama: "kebutuhan", Tipe: "number", Deskripsi: "Kebutuhan bahan per 1 batch resep"},
				{Nama: "stok_bahan", Tipe: "number", Deskripsi: "Stok bahan saat ini di gudang"},
				{Nama: "cukup_batch", Tipe: "number", Deskripsi: "Jumlah batch maksimal untuk bahan ini (floor(stok_bahan / kebutuhan))"},
			},
		},
		{
			Nama:           "kemasan",
			Label:          "Kemasan Produk (Barang-Bahan)",
			RouteGET:       "GET /api/barangs",
			PermissionsAny: nil,
			DateField:      "",
			JoinKeys:       []string{"barang", "bahan"},
			Deskripsi:      "Kebutuhan bahan kemasan (kardus/plastik) per 1 pcs barang.",
			Fields: []CatalogField{
				{Nama: "barang_id", Tipe: "number", Deskripsi: "ID barang"},
				{Nama: "nama_barang", Tipe: "string", Deskripsi: "Nama produk/roti"},
				{Nama: "bahan_id", Tipe: "number", Deskripsi: "ID bahan kemasan"},
				{Nama: "nama_bahan", Tipe: "string", Deskripsi: "Nama bahan kemasan"},
				{Nama: "satuan", Tipe: "string", Deskripsi: "Satuan bahan kemasan"},
				{Nama: "kebutuhan", Tipe: "number", Deskripsi: "Jumlah kemasan per 1 pcs barang"},
				{Nama: "stok_bahan", Tipe: "number", Deskripsi: "Stok bahan kemasan saat ini"},
			},
		},
		{
			Nama:           "komposit",
			Label:          "Resep Komposit / Pre-Mix",
			RouteGET:       "GET /api/komposit",
			PermissionsAny: []string{"manage_komposit"},
			DateField:      "",
			JoinKeys:       []string{"bahan"},
			Deskripsi:      "Daftar resep komposit (olesan/isian campuran) beserta rasio tiap bahan dasarnya.",
			Fields: []CatalogField{
				{Nama: "komposit_id", Tipe: "number", Deskripsi: "ID resep komposit"},
				{Nama: "nama_komposit", Tipe: "string", Deskripsi: "Nama resep komposit"},
				{Nama: "bahan_id", Tipe: "number", Deskripsi: "ID bahan dasar penyusun"},
				{Nama: "nama_bahan", Tipe: "string", Deskripsi: "Nama bahan dasar penyusun"},
				{Nama: "satuan", Tipe: "string", Deskripsi: "Satuan bahan dasar"},
				{Nama: "rasio", Tipe: "number", Deskripsi: "Bagian rasio bahan dalam campuran komposit"},
			},
		},
		{
			Nama:           "kunjungan_toko",
			Label:          "Kunjungan Toko (Nota Belum Retur)",
			RouteGET:       "GET /api/sales/kunjungan/:toko_id",
			PermissionsAny: []string{"view_dashboard_sales"},
			DateField:      "tanggal_kirim",
			JoinKeys:       []string{"toko", "tanggal"},
			Deskripsi:      "Nota berstatus KIRIM dalam 1 bulan terakhir yang belum selesai returnya per toko.",
			Fields: []CatalogField{
				{Nama: "toko_id", Tipe: "number", Deskripsi: "ID toko mitra"},
				{Nama: "nama_toko", Tipe: "string", Deskripsi: "Nama toko mitra"},
				{Nama: "nota_id", Tipe: "number", Deskripsi: "ID nota belum retur"},
				{Nama: "no_nota", Tipe: "string", Deskripsi: "Nomor nota belum retur"},
				{Nama: "tanggal_kirim", Tipe: "date", Deskripsi: "Tanggal kirim nota"},
				{Nama: "total_bayar", Tipe: "number", Deskripsi: "Nilai tagihan nota"},
				{Nama: "status", Tipe: "string", Deskripsi: "Status nota (KIRIM)"},
				{Nama: "is_lunas", Tipe: "bool", Deskripsi: "Status pelunasan nota"},
			},
		},
		{
			Nama:           "rangkuman",
			Label:          "Rangkuman Penjualan Aplikasi",
			RouteGET:       "GET /api/rangkuman",
			PermissionsAny: []string{"view_rangkuman_penjualan"},
			DateField:      "",
			JoinKeys:       nil,
			Deskripsi:      "Ringkasan penjualan resmi aplikasi (rumus hari jangkar siklus): kirim, retur, diskon, pendapatan, dan persentase retur.",
			Fields: []CatalogField{
				{Nama: "kirim", Tipe: "number", Deskripsi: "Total nilai rupiah kirim sesuai rangkuman aplikasi"},
				{Nama: "retur", Tipe: "number", Deskripsi: "Total nilai rupiah retur sesuai rangkuman aplikasi"},
				{Nama: "diskon", Tipe: "number", Deskripsi: "Total diskon dan voucher sesuai rangkuman aplikasi"},
				{Nama: "pendapatan", Tipe: "number", Deskripsi: "Pendapatan bersih aplikasi (kirim - retur - diskon)"},
				{Nama: "persentase_retur", Tipe: "number", Deskripsi: "Persentase retur aplikasi (retur / kirim * 100)"},
			},
		},
		{
			Nama:           "rangkuman_toko",
			Label:          "Rangkuman Penjualan per Toko Aplikasi",
			RouteGET:       "GET /api/rangkuman",
			PermissionsAny: []string{"view_rangkuman_penjualan"},
			DateField:      "",
			JoinKeys:       []string{"toko"},
			Deskripsi:      "Performa penjualan per toko resmi aplikasi (kirim, retur, diskon, pendapatan, persentase retur).",
			Fields: []CatalogField{
				{Nama: "toko_id", Tipe: "number", Deskripsi: "ID toko"},
				{Nama: "nama_toko", Tipe: "string", Deskripsi: "Nama toko"},
				{Nama: "kirim", Tipe: "number", Deskripsi: "Nilai kirim rupiah toko"},
				{Nama: "retur", Tipe: "number", Deskripsi: "Nilai retur rupiah toko"},
				{Nama: "diskon", Tipe: "number", Deskripsi: "Nilai diskon + voucher toko"},
				{Nama: "pendapatan", Tipe: "number", Deskripsi: "Pendapatan bersih toko (kirim - retur - diskon)"},
				{Nama: "persentase_retur", Tipe: "number", Deskripsi: "Persentase retur toko (retur / kirim * 100)"},
			},
		},
		{
			Nama:           "rangkuman_barang",
			Label:          "Rangkuman Penjualan per Barang Aplikasi",
			RouteGET:       "GET /api/rangkuman",
			PermissionsAny: []string{"view_rangkuman_penjualan"},
			DateField:      "",
			JoinKeys:       []string{"barang"},
			Deskripsi:      "Performa penjualan per barang resmi aplikasi (qty kirim, qty retur, qty laku, persentase retur).",
			Fields: []CatalogField{
				{Nama: "nama_barang", Tipe: "string", Deskripsi: "Nama produk/barang"},
				{Nama: "qty_kirim", Tipe: "number", Deskripsi: "Total qty kirim barang"},
				{Nama: "qty_retur", Tipe: "number", Deskripsi: "Total qty retur barang"},
				{Nama: "qty_laku", Tipe: "number", Deskripsi: "Total qty laku terjual (qty_kirim - qty_retur)"},
				{Nama: "persentase_retur", Tipe: "number", Deskripsi: "Persentase retur barang (qty_retur / qty_kirim * 100)"},
			},
		},
		{
			Nama:           "rangkuman_pesanan",
			Label:          "Rangkuman Bulanan Pesanan (PO) Aplikasi",
			RouteGET:       "GET /api/pesanan/rangkuman-bulanan",
			PermissionsAny: []string{"view_rangkuman_pesanan"},
			DateField:      "",
			JoinKeys:       []string{"toko"},
			Deskripsi:      "Ringkasan omzet dan titik ambil pesanan (PO) resmi aplikasi.",
			Fields: []CatalogField{
				{Nama: "nama_titik", Tipe: "string", Deskripsi: "Nama titik pengambilan pesanan (PABRIK atau nama toko)"},
				{Nama: "pendapatan", Tipe: "number", Deskripsi: "Pendapatan pesanan pada titik ambil (total_bayar - total_voucher)"},
				{Nama: "diskon", Tipe: "number", Deskripsi: "Total potongan voucher pesanan"},
				{Nama: "total_nota", Tipe: "number", Deskripsi: "Jumlah nota pesanan pada titik ambil"},
				{Nama: "total_pendapatan", Tipe: "number", Deskripsi: "Total pendapatan seluruh pesanan pada periode"},
				{Nama: "total_pesanan", Tipe: "number", Deskripsi: "Total jumlah pesanan pada periode"},
				{Nama: "total_diskon", Tipe: "number", Deskripsi: "Total voucher seluruh pesanan pada periode"},
			},
		},
		{
			Nama:           "aset",
			Label:          "Analisis Aset, Ekuitas & Laba Riil",
			RouteGET:       "GET /api/aset/live",
			PermissionsAny: []string{"view_analisis_aset"},
			DateField:      "",
			JoinKeys:       nil,
			Deskripsi:      "Posisi keuangan resmi aplikasi (kas, piutang, persediaan, hutang, ekuitas/aset bersih, prive, pertumbuhan aset, laba rugi riil).",
			Fields: []CatalogField{
				{Nama: "tanggal_analisis", Tipe: "date", Deskripsi: "Tanggal acuan posisi aset"},
				{Nama: "awal_prive", Tipe: "date", Deskripsi: "Tanggal awal penghitungan prive rumah tangga"},
				{Nama: "total_kas", Tipe: "number", Deskripsi: "Total kas sampai tanggal analisis"},
				{Nama: "total_piutang", Tipe: "number", Deskripsi: "Total piutang usaha (piutang_reguler + piutang_pesanan)"},
				{Nama: "piutang_reguler", Tipe: "number", Deskripsi: "Total piutang dari nota reguler belum lunas"},
				{Nama: "piutang_pesanan", Tipe: "number", Deskripsi: "Total piutang dari nota pesanan belum lunas"},
				{Nama: "total_persediaan", Tipe: "number", Deskripsi: "Total nilai persediaan bahan (SUM stok * harga_saat_ini)"},
				{Nama: "total_hutang", Tipe: "number", Deskripsi: "Total hutang pembelian bahan belum lunas"},
				{Nama: "aset_bersih", Tipe: "number", Deskripsi: "Ekuitas / aset bersih (total_kas + total_piutang + total_persediaan - total_hutang)"},
				{Nama: "prive_bulan_ini", Tipe: "number", Deskripsi: "Total pengeluaran kas RUMAH_TANGGA (prive) pada periode"},
				{Nama: "aset_bulan_lalu", Tipe: "number", Deskripsi: "Ekuitas / aset bersih dari snapshot tutup buku terakhir sebelumnya"},
				{Nama: "pertumbuhan_aset", Tipe: "number", Deskripsi: "Selisih ekuitas (aset_bersih - aset_bulan_lalu)"},
				{Nama: "laba_rugi_riil", Tipe: "number", Deskripsi: "Laba rugi riil sesuai rumus aplikasi (pertumbuhan_aset + prive_bulan_ini)"},
			},
		},
		{
			Nama:           "aset_rincian",
			Label:          "Rincian Piutang & Hutang Aset",
			RouteGET:       "GET /api/aset/rincian",
			PermissionsAny: []string{"view_analisis_aset"},
			DateField:      "tanggal",
			JoinKeys:       []string{"tanggal"},
			Deskripsi:      "Daftar nota piutang (reguler & pesanan) dan hutang pembelian bahan belum lunas sampai tanggal acuan beserta umur harinya.",
			Fields: []CatalogField{
				{Nama: "tipe", Tipe: "string", Deskripsi: "Kelompok: PIUTANG atau HUTANG"},
				{Nama: "jenis", Tipe: "string", Deskripsi: "Sumber: REGULER, PESANAN, atau BELANJA BAHAN"},
				{Nama: "no_nota", Tipe: "string", Deskripsi: "Nomor nota atau BELI-<id>"},
				{Nama: "mitra", Tipe: "string", Deskripsi: "Nama toko, pemesan, atau keterangan supplier"},
				{Nama: "tanggal", Tipe: "date", Deskripsi: "Tanggal transaksi nota/pembelian"},
				{Nama: "tanggal_lunas", Tipe: "date", Deskripsi: "Tanggal pelunasan jika dilunasi setelah tanggal acuan"},
				{Nama: "nominal", Tipe: "number", Deskripsi: "Nilai nominal piutang atau hutang"},
				{Nama: "umur_hari", Tipe: "number", Deskripsi: "Umur piutang/hutang dalam hari sampai tanggal acuan"},
			},
		},
		{
			Nama:           "aset_riwayat",
			Label:          "Riwayat Snapshot Aset Bulanan",
			RouteGET:       "GET /api/aset/riwayat",
			PermissionsAny: []string{"view_analisis_aset"},
			DateField:      "bulan",
			JoinKeys:       nil,
			Deskripsi:      "Histori snapshot ekuitas/aset bersih yang sudah dikunci per bulan.",
			Fields: []CatalogField{
				{Nama: "bulan", Tipe: "date", Deskripsi: "Tanggal snapshot tutup buku aset"},
				{Nama: "total_kas", Tipe: "number", Deskripsi: "Total kas saat snapshot"},
				{Nama: "total_piutang", Tipe: "number", Deskripsi: "Total piutang saat snapshot"},
				{Nama: "total_persediaan", Tipe: "number", Deskripsi: "Total persediaan saat snapshot"},
				{Nama: "total_hutang", Tipe: "number", Deskripsi: "Total hutang saat snapshot"},
				{Nama: "aset_bersih", Tipe: "number", Deskripsi: "Ekuitas / aset bersih saat snapshot"},
			},
		},
		{
			Nama:           "toko",
			Label:          "Master Toko Mitra",
			RouteGET:       "GET /api/tokos",
			PermissionsAny: nil,
			DateField:      "",
			JoinKeys:       []string{"toko"},
			Deskripsi:      "Daftar seluruh toko mitra aktif beserta alamat, telepon, dan jadwal siklus pengiriman.",
			Fields: []CatalogField{
				{Nama: "id", Tipe: "number", Deskripsi: "ID master toko"},
				{Nama: "nama_toko", Tipe: "string", Deskripsi: "Nama toko mitra"},
				{Nama: "alamat", Tipe: "string", Deskripsi: "Alamat toko"},
				{Nama: "no_telp", Tipe: "string", Deskripsi: "Nomor telepon toko"},
				{Nama: "is_harian", Tipe: "bool", Deskripsi: "Toko kiriman harian"},
				{Nama: "siklus_dua", Tipe: "bool", Deskripsi: "Toko Siklus Dua"},
				{Nama: "siklus_kamis_senin", Tipe: "bool", Deskripsi: "Toko Siklus Kamis-Senin"},
				{Nama: "siklus_jumat_selasa", Tipe: "bool", Deskripsi: "Toko Siklus Jumat-Selasa"},
				{Nama: "siklus_sabtu_rabu", Tipe: "bool", Deskripsi: "Toko Siklus Sabtu-Rabu"},
			},
		},
		{
			Nama:           "barang",
			Label:          "Master Barang / Produk Roti",
			RouteGET:       "GET /api/barangs",
			PermissionsAny: nil,
			DateField:      "",
			JoinKeys:       []string{"barang"},
			Deskripsi:      "Daftar produk roti aktif beserta harga default, kebutuhan adonan, dan masa simpan.",
			Fields: []CatalogField{
				{Nama: "id", Tipe: "number", Deskripsi: "ID master barang"},
				{Nama: "nama_barang", Tipe: "string", Deskripsi: "Nama produk roti"},
				{Nama: "harga_default", Tipe: "number", Deskripsi: "Harga jual bawaan per pcs"},
				{Nama: "resep_id", Tipe: "number", Deskripsi: "ID resep adonan yang terhubung"},
				{Nama: "metode_konversi", Tipe: "string", Deskripsi: "Metode konversi adonan (Gram/Pcs)"},
				{Nama: "kebutuhan_adonan", Tipe: "number", Deskripsi: "Kebutuhan gramasi/fraksi adonan per 1 pcs"},
				{Nama: "masa_simpan", Tipe: "number", Deskripsi: "Masa simpan produk dalam hari"},
			},
		},
	}

	catalogMap = make(map[string]CatalogSource, len(catalogSources))
	for _, s := range catalogSources {
		catalogMap[s.Nama] = s
	}
}

// AllCatalogSources mengembalikan salinan seluruh katalog sumber data yang diizinkan.
func AllCatalogSources() []CatalogSource {
	out := make([]CatalogSource, len(catalogSources))
	copy(out, catalogSources)
	return out
}

// GetCatalogSource mencari definisi sumber data di katalog.
func GetCatalogSource(name string) (CatalogSource, bool) {
	s, ok := catalogMap[strings.ToLower(strings.TrimSpace(name))]
	return s, ok
}

// UserHasSourceAccess memeriksa apakah akun memiliki izin untuk mengakses sumber katalog tertentu.
func UserHasSourceAccess(src CatalogSource, role string, perms []string) bool {
	if role == "Superadmin" {
		return true
	}
	if len(src.PermissionsAny) == 0 {
		return true
	}
	for _, req := range src.PermissionsAny {
		for _, p := range perms {
			if p == req {
				return true
			}
		}
	}
	return false
}

// AllowedCatalogSourcesForUser mengembalikan sumber katalog yang boleh diakses akun tersebut.
func AllowedCatalogSourcesForUser(role string, perms []string) []CatalogSource {
	var out []CatalogSource
	for _, s := range catalogSources {
		if UserHasSourceAccess(s, role, perms) {
			out = append(out, s)
		}
	}
	return out
}

// HasCatalogField memeriksa apakah nama field ada di katalog sumber tersebut.
func (s CatalogSource) HasField(fieldName string) bool {
	f := strings.ToLower(strings.TrimSpace(fieldName))
	for _, cf := range s.Fields {
		if cf.Nama == f {
			return true
		}
	}
	return false
}

// GetCatalogField mengembalikan definisi field dari katalog sumber.
func (s CatalogSource) GetField(fieldName string) (CatalogField, bool) {
	f := strings.ToLower(strings.TrimSpace(fieldName))
	for _, cf := range s.Fields {
		if cf.Nama == f {
			return cf, true
		}
	}
	return CatalogField{}, false
}

// IsForbiddenCatalogIdentifier menolak nama sumber/field sensitif (admin, role, password, token, pengaturan, dll).
func IsForbiddenCatalogIdentifier(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" {
		return false
	}
	for _, bad := range ForbiddenCatalogNames {
		if n == bad || strings.Contains(n, bad) {
			return true
		}
	}
	return false
}

// BuildCatalogPromptSummary menyusun ringkasan katalog yang diizinkan untuk dikirim ke prompt Gemini.
func BuildCatalogPromptSummary(role string, perms []string) string {
	allowed := AllowedCatalogSourcesForUser(role, perms)
	if len(allowed) == 0 {
		return "(Tidak ada sumber data diizinkan)"
	}
	var b strings.Builder
	for _, s := range allowed {
		fNames := make([]string, 0, len(s.Fields))
		for _, f := range s.Fields {
			fNames = append(fNames, f.Nama)
		}
		sort.Strings(fNames)
		b.WriteString(fmt.Sprintf("  * %s: %s | fields: %s\n", s.Nama, s.Deskripsi, strings.Join(fNames, ", ")))
	}
	return b.String()
}
