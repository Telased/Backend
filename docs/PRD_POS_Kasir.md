# Product Requirements Document (PRD): Modul Kasir (Multi-Item POS)

| Field | Details |
| --- | --- |
| **Modul** | Live Mock POS & Multi-Item Checkout (Kasir) |
| **Produk Induk** | Perishable Margin Protector (Telased) |
| **Versi Dokumen** | 2.0 (selaras dengan Backend v2 AI Run Snapshot) |
| **API Spec** | [`docs/openapi.yaml`](openapi.yaml) |
| **Status Backend** | Implemented (`POST /api/pos/checkout`, `GET /api/pos/orders`, `GET /api/pos/orders/{order}`) |

---

## 1. Latar Belakang & Tujuan

Pada versi MVP awal (`POST /api/pos/simulate-sale`), kasir hanya dapat mencatat **1 jenis SKU per transaksi**. Dalam skenario nyata toko bakery & café—dan terutama saat AI Agent (DeepSeek) mengusulkan promo **BUNDLE** maupun **MARKDOWN** untuk beberapa batch sekaligus seperti terlihat pada [`016_Backend_v2_AI_Run_Snapshot copy.txt`](../016_Backend_v2_AI_Run_Snapshot%20copy.txt) (3 batch aktif sekaligus: *Pain au Chocolat*, *Almond Croissant*, dan *Cinnamon Roll*)—pelanggan sering membeli **beberapa menu berbeda dalam 1 nota/struk**.

Modul Kasir ini bertujuan untuk:
1. Memungkinkan kasir menambahkan banyak menu berbeda ke dalam **1 keranjang & 1 nota (`pos_orders`)**.
2. Memotong stok batch mudah basi secara **FIFO otomatis** (`expires_at` paling awal, tie-breaker `id` terkecil) tanpa kasir perlu memilih `batch_id`.
3. Menjaga transaksi tetap **atomic** (jika 1 item di keranjang stoknya kurang, seluruh nota dibatalkan).
4. Memisahkan tanggung jawab cuaca: **kasir tidak pernah menginput `weather_condition`**; prediksi & rekomendasi harga berbasis cuaca sepenuhnya dijalankan lewat `GET /api/tools/weather-context` pada alur AI Agent.

---

## 2. User Stories

| ID | User Story | Acceptance Criteria |
| --- | --- | --- |
| **POS-01** | Sebagai kasir, saya ingin melihat katalog menu live (`base_price` vs `active_price`), sisa stok batch aktif, dan **seluruh promo aktif** yang sudah disetujui manager. | `GET /api/pos/menu` menampilkan seluruh menu (`pastry` / `beverages`), `is_discounted`, `remaining_stock` (khusus `is_perishable`), seluruh `active_promotions`, serta ringkasan `recovered_revenue_rp` dan `promo_sold_count` hari ini. |
| **POS-02** | Sebagai kasir, saya ingin menggabungkan beberapa menu berbeda (mis. 2 Almond Croissant + 1 Iced Latte) dalam **1 nota/struk**. | `POST /api/pos/checkout` membuat 1 record `pos_orders` dengan `receipt_no` unik (`RCP-YYYYMMDD-HHMMSS-xxxx`), menghitung `total_amount` di server, dan menyimpan tiap baris sebagai `pos_transactions` yang terhubung lewat `order_id`. |
| **POS-03** | Sebagai kasir, saya ingin stok roti otomatis berkurang dari batch yang paling cepat kedaluwarsa (FIFO) tanpa memilih `batch_id`. | Untuk item `is_perishable: true`, backend mengurangi `inventory_batches` berstatus `active` urut `expires_at ASC, id ASC`. Batch dengan `remaining_qty == 0` otomatis berubah status menjadi `cleared`. |
| **POS-04** | Sebagai kasir, saya tidak ingin stok terpotong setengah jika salah satu item di keranjang stoknya habis. | Seluruh proses checkout berjalan dalam 1 `db.Transaction`. Jika ada 1 baris gagal validasi stok, seluruh transaksi di-rollback dan API mengembalikan `422 Unprocessable Entity`. |
| **POS-05** | Sebagai kasir, saya ingin melihat riwayat nota dan membuka detail struk per transaksi. | `GET /api/pos/orders` mengembalikan 50 nota terbaru beserta item-itemnya; `GET /api/pos/orders/{order}` mengembalikan detail 1 nota lengkap dengan `items.menu_item` dan `items.active_promotion`. |
| **POS-06** | Sebagai kasir/demo presenter, saya ingin melihat semua promo aktif saat lebih dari 1 plan di-approve bersamaan (seperti 3 plan pada AI Run Snapshot). | Jika `active_promotions.length > 1`, UI Kasir menyediakan **promo switcher / carousel horizontal** agar seluruh promo aktif dapat dilihat dan dipilih (tidak hanya `active_promotions[0]`). |

---

## 3. Scope & Non-Goals

| In Scope | Out of Scope |
| --- | --- |
| Keranjang multi-item dalam 1 nota (`pos_orders` + `pos_transactions.order_id`) | Pembayaran eksternal (QRIS / EDC / payment gateway) |
| Pemotongan stok FIFO otomatis pada `inventory_batches` | Pemilihan `batch_id` manual oleh kasir |
| Dukungan `promo_id` per baris item (untuk harga `active_promotion`) | Split bill, pajak PPN/service charge, dan refund parsial |
| Ringkasan `recovered_revenue_rp` & `promo_sold_count` persisten di backend | Pencetakan printer thermal fisik |
| Kompatibilitas penuh dengan `POST /api/pos/simulate-sale` lama | Input `weather_condition` manual dari layar kasir |

---

## 4. Kontrak Data & API

### 4.1 Skema Database

#### Tabel `pos_orders` (baru)
| Kolom | Tipe | Keterangan |
| --- | --- | --- |
| `id` | `BIGINT` PK | Auto-increment |
| `receipt_no` | `VARCHAR(64)` UNIQUE | Format `RCP-YYYYMMDD-HHMMSS-xxxx` |
| `total_amount` | `DECIMAL(12,2)` | Total harga seluruh item dalam nota (dihitung server) |
| `sold_at` | `DATETIME` | Waktu transaksi (`Asia/Jakarta`), ter-index |
| `created_at`, `updated_at` | `DATETIME` | Timestamps |

#### Tabel `pos_transactions` (tambahan kolom)
| Kolom Baru | Tipe | Keterangan |
| --- | --- | --- |
| `order_id` | `BIGINT` NULLABLE FK | Referensi ke `pos_orders.id` (`ON DELETE SET NULL`) |

> Kolom `weather_condition` di `pos_transactions` tetap dibiarkan nullable (diisi `NULL` saat checkout kasir) agar data historis seeder `BakeryDemo.go` dan endpoint lama `POST /api/pos/simulate-sale` tetap berjalan tanpa perubahan.

### 4.2 Daftar Endpoint Kasir

| Method | Endpoint | Fungsi |
| --- | --- | --- |
| `GET` | `/api/pos/menu` | Katalog live, stok sisa perishable, `active_promotions`, `recovered_revenue_rp`, `promo_sold_count` |
| `POST` | `/api/pos/checkout` | Checkout keranjang multi-item menjadi 1 nota (`201 Created`, `422` jika stok kurang) |
| `GET` | `/api/pos/orders` | Daftar 50 nota terbaru beserta `items.menu_item` |
| `GET` | `/api/pos/orders/{order}` | Detail 1 nota beserta `items.menu_item` & `items.active_promotion` |
| `POST` | `/api/pos/simulate-sale` | Endpoint single-item lama (tetap didukung untuk backward compatibility) |

#### Contoh Request `POST /api/pos/checkout`
```json
{
  "items": [
    { "sku_id": 1, "qty": 2 },
    { "sku_id": 4, "qty": 1 }
  ]
}
```
> Tambahkan `"promo_id": <id>` pada baris item jika menggunakan harga dari `active_promotions`.

#### Contoh Response `201 Created`
```json
{
  "message": "Nota RCP-20261231-190500-a1b2 (2 item) berhasil dibuat.",
  "order": {
    "id": 1,
    "receipt_no": "RCP-20261231-190500-a1b2",
    "total_amount": "89000.00",
    "sold_at": "2026-12-31T19:05:00+07:00",
    "items": [
      { "id": 101, "order_id": 1, "sku_id": 1, "qty": 2, "unit_price_sold": "32000.00", "promo_id": null },
      { "id": 102, "order_id": 1, "sku_id": 4, "qty": 1, "unit_price_sold": "25000.00", "promo_id": null }
    ]
  }
}
```

---

## 5. Aturan Bisnis & Integrasi dengan AI Agent

1. **Multi-Promo dari AI Run:** Satu kali `POST /api/agent/runs` dapat menghasilkan beberapa plan `pending_approval` sekaligus (mis. 3 batch pastry pada snapshot v2). Setelah manager menyetujui beberapa plan, seluruh promo aktif muncul bersama di `GET /api/pos/menu` (`active_promotions`).
2. **Harga Jual Otomatis:**
   - Jika baris item mengirim `promo_id` yang masih aktif (`is_active = true`), `unit_price_sold` memakai `active_promotions.promo_price`.
   - Jika tidak ada `promo_id` (atau promo sudah kedaluwarsa), `unit_price_sold` memakai `menu_items.active_price` saat ini.
3. **Rollback Terpisah dari Kasir:** Saat `revert_at` tercapai (scheduler tiap menit) atau tombol rollback demo ditekan (`POST /api/demo/trigger-rollback`), harga `markdown` kembali ke `base_price` dan promo dinonaktifkan. Nota lama di `pos_orders` dan `pos_transactions` **tidak berubah** karena menyimpan snapshot `unit_price_sold`.
4. **Tanpa Input Cuaca di Kasir:** Analisis cuaca untuk rekomendasi harga tetap berasal dari `GET /api/tools/weather-context` (`open-meteo` / demo override) dan disimpan pada `agent_action_plans.weather_snapshot`.

---

## 6. Kebutuhan UI Mobile / Web (Tab Kasir)

1. **Promo Status Card:** tampilkan seluruh `active_promotions` (gunakan **horizontal switcher / carousel** jika > 1 promo aktif) agar jumlah promo pada badge hijau selalu cocok dengan kartu yang bisa dilihat.
2. **Keranjang Kasir:** kasir dapat menambah/mengurangi `qty` beberapa menu berbeda sebelum menekan tombol **"Bayar / Simpan Nota"** (`POST /api/pos/checkout`).
3. **Struk Ringkas:** setelah checkout berhasil, tampilkan `receipt_no`, daftar item, dan `total_amount` dari response server.
4. **Riwayat Nota:** list nota dari `GET /api/pos/orders` yang dapat diklik untuk membuka detail struk (`GET /api/pos/orders/{order}`).
5. **KPI Ringkasan:** `recovered_revenue_rp` dan `promo_sold_count` diambil langsung dari `GET /api/pos/menu` sehingga tetap persisten saat aplikasi di-restart.

---

## 7. Checklist Verifikasi

- [x] Migrasi `pos_orders` & `pos_transactions.order_id`
- [x] Model `PosOrder` & relasi `Items` pada `PosTransaction`
- [x] Endpoint `POST /api/pos/checkout`, `GET /api/pos/orders`, `GET /api/pos/orders/{order}`
- [x] Pemotongan stok FIFO & atomic rollback saat stok 1 item tidak cukup (`422`)
- [x] Tanpa `weather_condition` di request/tabel `pos_orders`
- [x] OpenAPI spec diperbarui di `docs/openapi.yaml`
- [x] Feature test `TestPosMultiItemCheckoutCreatesOneOrderAndRollsBackOnShortage` (ter-compile & siap dijalankan terhadap MariaDB)
- [ ] UI mobile: Promo switcher di `PromoStatusCard` + keranjang checkout multi-item
