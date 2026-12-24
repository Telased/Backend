# Perishable Margin Protector

**Dynamic Pricing & HITL Agent Backend** for independent bakeries and cafés.

The system monitors perishable batch expiry, compares live hourly sales velocity against historical patterns, enforces deterministic margin guardrails (max 50% discount, price strictly above packaging cost), and gates all live POS price/bundle mutations behind a **Human-in-the-Loop (HITL) Approval Queue** with automatic closing-time rollback and an immutable audit log.

> Built with **Laravel for Go** (`go.laravel.com@v0.5.0`), **MariaDB**, and **Inertia + React + TypeScript + Tailwind**.

---

## Current Implementation Status

| Module | Status | Notes |
| --- | --- | --- |
| Database schema & migrations | Done | 6 domain tables (`menu_items`, `inventory_batches`, `pos_transactions`, `agent_action_plans`, `active_promotions`, `execution_audit_logs`) |
| Demo seeder (`bakery_demo`) | Done | 6 menu SKUs, 3 active perishable batches, 60 days of hourly POS history |
| Agent read/compute tools API | Done | `/api/tools/*` (expiring batches, sales velocity, high-margin pairings, pricing simulation) |
| HITL plan lifecycle & gated execution | Done | `/api/plans/*` (`stage`, `approve`, `modify`, `reject`) with row locking, guardrails, and audit logging |
| Mock POS, Demo Sandbox & Audit Log API | Done | `/api/pos/*`, `/api/demo/*`, `/api/audit-logs` |
| Automatic rollback scheduler | Done | Runs every minute via `commands/schedule.go` (`actions.RollbackPromotions`) |
| Immutable audit log hooks | Done | Blocks `Update` and `Delete` on `ExecutionAuditLog` |
| OpenAPI 3.1.0 spec | Done | [`docs/openapi.yaml`](docs/openapi.yaml) |
| Feature test suite | Done | 8/8 passing in `tests/feature/` |
| External weather client (Open-Meteo / BMKG) | Planned | Not yet wired |
| LLM agent orchestrator | Planned | Not yet wired |
| Operations dashboard UI (Inertia/React) | Planned | Starter scaffold only |

---

## Project Structure

```text
├── actions/                  # Shared domain logic (guardrails, gated execution, rollback)
├── bootstrap/                # App wiring (routes, middleware, DB driver, scheduler, seeders)
├── commands/                 # Console commands & scheduler (rollback-expired-promotions)
├── database/
│   ├── migrations/           # Forward-only schema migrations
│   └── seeders/              # Database & bakery_demo seeders
├── docs/
│   └── openapi.yaml          # OpenAPI 3.1.0 specification (importable to Postman/Swagger)
├── handlers/                 # Resource-oriented HTTP handlers
│   ├── auditlogs/            # GET /api/audit-logs
│   ├── demoscenarios/        # POST /api/demo/reset-scenario
│   ├── expiringbatches/      # GET /api/tools/expiring-batches
│   ├── highmarginpairings/   # GET /api/tools/high-margin-pairings
│   ├── planapprovals/        # POST /api/plans/{plan}/approve
│   ├── planmodifications/    # POST /api/plans/{plan}/modify
│   ├── planrejections/       # POST /api/plans/{plan}/reject
│   ├── plans/                # GET /api/plans, GET /api/plans/{plan}
│   ├── posmenus/             # GET /api/pos/menu
│   ├── possales/             # POST /api/pos/simulate-sale
│   ├── pricingsimulations/   # POST /api/tools/simulate-pricing
│   ├── promorollbacks/       # POST /api/demo/trigger-rollback
│   ├── salesvelocities/      # GET /api/tools/sales-velocity
│   └── stagedplans/          # POST /api/plans/stage
├── models/                   # ORM models, enums, relationships & immutable hooks
├── routes/
│   └── api.go                # API route definitions (prefixed with /api)
└── tests/feature/            # Isolated HTTP feature tests (RefreshDatabase)
```

---

## Prerequisites

- **Go** (matches `go.mod`)
- **MariaDB** (or MySQL 8 — note the URL scheme below)
- **Node.js & npm** (optional, for frontend assets)
- `laravel` CLI (optional — you can use `go run . <command>` instead)

---

## Getting Started

### 1. Configure `.env`

Copy `.env.example` to `.env`, generate the app key, and set `DATABASE_URL`:

```ini
# For MariaDB (required so upsert syntax matches MariaDB):
DATABASE_URL=mariadb://user:password@127.0.0.1:3306/gdgocipb

# For MySQL 8:
# DATABASE_URL=mysql://user:password@127.0.0.1:3306/gdgocipb
```

> `bootstrap/app.go` uses `mysql.Driver` for both MySQL and MariaDB.

### 2. Run Migrations & Seed Demo Data

```bash
laravel migrate:fresh --seed
```

To run only the bakery demo seeder (6 menu items, 3 active batches, 60 days of `pos_transactions`):

```bash
laravel db:seed --seeder=bakery_demo
```

### 3. Start the API Server

```bash
laravel serve
```

The API will be available at `http://127.0.0.1:8000`.

### 4. Start the Rollback Scheduler (Optional)

In a separate terminal:

```bash
laravel schedule:work
```

This runs `rollback-expired-promotions` every minute, restoring `active_price` for expired `markdown` promos, deactivating expired promotions, and marking plans as `rolled_back`.

---

## API Overview

Full interactive specification: **[`docs/openapi.yaml`](docs/openapi.yaml)** (import into Postman, Insomnia, Apidog, or [Swagger Editor](https://editor.swagger.io)).

All routes in `routes/api.go` are automatically prefixed with `/api`:

### Agent Tools
| Method | Endpoint | Description |
| --- | --- | --- |
| `GET` | `/api/tools/expiring-batches?hours_ahead=6` | Active batches expiring within the window |
| `GET` | `/api/tools/sales-velocity?sku_id=1&lookback_hours=3` | Live vs. historical hourly sales velocity ratio |
| `GET` | `/api/tools/high-margin-pairings?category=beverages&min_margin_pct=60` | Complementary high-margin SKUs for bundling |
| `POST` | `/api/tools/simulate-pricing` | Deterministic margin projection & guardrail check |

### HITL Action Plans
| Method | Endpoint | Description |
| --- | --- | --- |
| `GET` | `/api/plans?status=pending_approval` | List queued action plans |
| `POST` | `/api/plans/stage` | Stage a new plan in `pending_approval` (guardrail-validated) |
| `GET` | `/api/plans/{plan}` | Plan detail with `inventory_batch.menu_item`, `active_promotion`, and `audit_logs` |
| `POST` | `/api/plans/{plan}/approve` | Approve an option and immediately execute POS update + webhook log |
| `POST` | `/api/plans/{plan}/modify` | Edit promo params, re-validate guardrails, and execute |
| `POST` | `/api/plans/{plan}/reject` | Reject a plan with optional reason (POS untouched) |

### Mock POS, Demo & Audit Logs
| Method | Endpoint | Description |
| --- | --- | --- |
| `GET` | `/api/pos/menu` | Live catalog (`base_price` vs `active_price`), stock, and active promos |
| `POST` | `/api/pos/simulate-sale` | Simulate a POS sale with FIFO batch stock deduction |
| `POST` | `/api/demo/trigger-rollback` | Manually trigger rollback (`force_all` defaults to `true`) |
| `POST` | `/api/demo/reset-scenario` | Reset to `rainy_tuesday` or `sunny_saturday` preset |
| `GET` | `/api/audit-logs?action_name=...` | Latest 100 immutable audit log entries |

List all registered routes and scheduled tasks at any time:

```bash
laravel route:list
laravel schedule:list
```

---

## Testing

Tests run against an isolated test database (`<db>_test_1`) using `RefreshDatabase` transaction rollbacks.

If using MariaDB with a non-root user, grant access to test databases once:

```sql
GRANT ALL PRIVILEGES ON `gdgocipb_test_%`.* TO 'your_user'@'localhost';
FLUSH PRIVILEGES;
```

Run the test suite:

```bash
# Run all feature tests
go test ./tests/feature -v

# Run a single test
go test ./tests/feature -v -run TestPlanLifecycleStageApproveAndRollback

# Vet & format checks
go vet ./...
gofmt -w .
```

### Quick Manual Smoke Test

```bash
curl "http://127.0.0.1:8000/api/tools/expiring-batches?hours_ahead=6"

curl -X POST http://127.0.0.1:8000/api/tools/simulate-pricing \
  -H "Content-Type: application/json" \
  -d '{"batch_id":1,"strategy_type":"MARKDOWN","proposed_price":24000}'

curl http://127.0.0.1:8000/api/pos/menu
```

---

## Hard Backend Guardrails

1. **Max Discount Cap:** Proposed discount cannot exceed **50%** of `base_price` (combined base price for bundles).
2. **Packaging Floor:** Final price must be strictly greater than `packaging_cost` (combined for bundles).
3. **Strict Approval Gate:** `actions.ExecuteApprovedPlan` rejects any plan not in `approved` or `modified_and_approved` and logs `unauthorized_execution_blocked`.
4. **Mandatory Rollback Window:** Staged plans default `revert_at` to `21:00 WIB` and cap it at store closing time.
5. **Immutable Audit Trail:** `ExecutionAuditLog` rejects updates and deletes at the model hook level (`Updating` / `Deleting`).
