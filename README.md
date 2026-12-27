# Perishable Margin Protector

**Dynamic Pricing & HITL Agent Backend** for independent bakeries and cafés.

An AI agent analyzes batches that are about to expire using their stock, live vs. historical sales velocity, and the weather. It then stages bundle or markdown options, or holds the full price. The backend computes every amount, enforces deterministic margin guardrails (max 50% discount, price strictly above packaging cost), and gates all live POS price/bundle mutations behind a **Human-in-the-Loop (HITL) Approval Queue** with automatic closing-time rollback and an immutable audit log.

> **Warning:** the API has no authentication. Anyone who can reach it can change prices and start paid LLM runs, so don't expose it publicly as is.

> Built with **Laravel for Go** (`go.laravel.com@v0.5.0`), **MySQL 8**, and **Inertia + React + TypeScript + Tailwind**.

---

## Current Implementation Status

| Module | Status | Notes |
| --- | --- | --- |
| Database schema & migrations | Done | 6 domain tables (`menu_items`, `inventory_batches`, `pos_transactions`, `agent_action_plans`, `active_promotions`, `execution_audit_logs`) |
| Demo seeder (`bakery_demo`) | Done | 6 menu SKUs, 3 active perishable batches, 60 days of hourly POS history |
| Agent read/compute tools API | Done | `/api/tools/*` (expiring batches, sales velocity, pairings, weather, pricing simulation) |
| Weather client (Open-Meteo) | Done | Cached for 20 minutes, with a demo override. The agent keeps working when it is unavailable |
| Clearance agent | Done | `agents/`, one queued job per batch, started by `POST /api/agent/runs` or the schedule |
| Approval cards & HITL plan lifecycle | Done | `/api/approval-cards`, `/api/plans/*` with row locking, guardrails, and audit logging |
| Mock POS, demo sandbox & audit log API | Done | `/api/pos/*`, `/api/demo/*`, `/api/audit-logs` |
| Scheduled tasks | Done | `commands/schedule.go`: promo rollback, stale plans, and clearance analysis |
| Immutable audit log hooks | Done | Blocks `Update` and `Delete` on `ExecutionAuditLog` |
| OpenAPI 3.1.0 spec | Done | [`docs/openapi.yaml`](docs/openapi.yaml) |
| API authentication | Not started | See the warning above |
| WhatsApp promo webhook | Simulated | Only written to the audit log |
| Operations dashboard UI (Inertia/React) | Planned | Starter scaffold only |

---

## Project Structure

```text
├── actions/                  # Shared domain logic (velocity, pricing, staging, approval, rollback)
├── agents/                   # Clearance agent and its audited tools
├── bootstrap/                # App wiring (routes, middleware, DB driver, scheduler, seeders)
├── commands/                 # Console commands & scheduler
├── database/
│   ├── migrations/           # Forward-only schema migrations
│   └── seeders/              # Database & bakery_demo seeders
├── docs/
│   └── openapi.yaml          # OpenAPI 3.1.0 specification (importable to Postman/Swagger)
├── handlers/                 # Resource-oriented HTTP handlers
│   ├── agentruns/            # POST /api/agent/runs
│   ├── approvalcards/        # GET /api/approval-cards
│   ├── auditlogs/            # GET /api/audit-logs
│   ├── democlocks/           # PUT /api/demo/clock
│   ├── demoscenarios/        # POST /api/demo/reset-scenario
│   ├── demoweathers/         # PUT /api/demo/weather-mode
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
│   ├── stagedplans/          # POST /api/plans/stage
│   └── weathercontexts/      # GET /api/tools/weather-context
├── jobs/                     # Queued clearance analysis, one job per batch
├── models/                   # ORM models, enums, relationships & immutable hooks
├── routes/
│   └── api.go                # API route definitions (prefixed with /api)
├── weather/                  # Open-Meteo client, cache, and demo override
└── tests/feature/            # Isolated HTTP feature tests (RefreshDatabase)
```

---

## Prerequisites

- **Go** (matches `go.mod`)
- **MySQL 8** (MariaDB also works, see the URL scheme below)
- An API key for the LLM provider (Gemini by default), only for running the agent
- **Node.js & npm** (optional, for frontend assets)

All commands below use `go run . <command>`. With the Laravel **for Go** CLI installed you may use `laravel <command>` instead. The PHP installer is also called `laravel` and does not work here.

---

## Getting Started

### 1. Configure `.env`

Generate the app key, which also creates `.env` from `.env.example`:

```bash
go run . key:generate
```

Then set:

```ini
# The scheme must match the server: mysql:// for MySQL 8, mariadb:// for MariaDB.
DATABASE_URL=mysql://user:password@127.0.0.1:3306/gdgocipb

# The agent runs in queued jobs.
QUEUE_CONNECTION=database

AI_PROVIDER=gemini
GEMINI_API_KEY=your-key
GEMINI_MODEL=gemini-3.5-flash-lite

WEATHER_BASE_URL=https://api.open-meteo.com
STORE_LATITUDE=-6.5944
STORE_LONGITUDE=106.7892

# Optional store rules, with their defaults. CLEARANCE_HOURS is in WIB.
STORE_MAX_DISCOUNT_PCT=50
CLEARANCE_WINDOW_HOURS=8
CLEARANCE_HOURS=15,17
```

The store location defaults to Bogor. Never commit `.env`.

`gemini-3.5-flash-lite` answered in 4 to 13 seconds per batch when tested. Without `GEMINI_MODEL`, the framework's larger default is used, which took over 20 seconds and often failed with `503 high demand`. The free tier allows 15 requests per minute and one batch needs about 3, so wait a minute between runs.

### 2. Run Migrations & Seed Demo Data

`migrate:fresh` drops every table first:

```bash
go run . migrate:fresh --seed
```

To add only the bakery demo data (6 menu items, 3 active batches, 60 days of `pos_transactions`) to a migrated database:

```bash
go run . db:seed bakery_demo
```

Run it once: every run adds the batches and transactions again.

### 3. Start the Three Processes

Run each in its own terminal:

| Command | Purpose |
| --- | --- |
| `go run . serve` | The API at `http://127.0.0.1:8000` |
| `go run . queue:work` | Runs the agent. Without it, plans stay `analyzing` and fail after 10 minutes |
| `go run . schedule:work` | Rolls back ended promos and closes stale plans every minute, and starts the clearance analysis at 15:00 and 17:00 WIB |

> **Cost:** with `queue:work` running, `schedule:work` calls the real LLM at 15:00 and 17:00 WIB. Each run, scheduled or manual, analyzes **every** batch that expires within 8 hours, one agent run per batch. Batches with an open plan or an active promo are skipped, and so are all batches of a product that is marked down.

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
| `GET` | `/api/tools/weather-context` | Current weather and its traffic multiplier (optional `lat` and `lng`) |
| `POST` | `/api/tools/simulate-pricing` | Deterministic margin projection & guardrail check |

### Agent Runs & Approval Cards
| Method | Endpoint | Description |
| --- | --- | --- |
| `POST` | `/api/agent/runs` | Queue an analysis per expiring batch. Returns `202` with `plan_ids`, or `409` from 21:00 WIB |
| `GET` | `/api/approval-cards` | What a manager needs to decide each open plan, soonest expiry first |

Poll `GET /api/plans/{plan}` until the status is no longer `analyzing`. It becomes `pending_approval`, `no_action` (hold the full price), or `failed`.

### HITL Action Plans
| Method | Endpoint | Description |
| --- | --- | --- |
| `GET` | `/api/plans?status=pending_approval` | List queued action plans |
| `POST` | `/api/plans/stage` | Stage a new plan in `pending_approval`. Needs 2 to 5 different options, the first being the recommendation |
| `GET` | `/api/plans/{plan}` | Plan detail with `inventory_batch.menu_item`, `active_promotion`, and `execution_audit_logs` |
| `POST` | `/api/plans/{plan}/approve` | Approve an option and immediately execute POS update + webhook log |
| `POST` | `/api/plans/{plan}/modify` | Replace the option with your own, re-validate guardrails, and execute |
| `POST` | `/api/plans/{plan}/reject` | Reject a plan with optional reason (POS untouched) |

### Mock POS, Demo & Audit Logs
| Method | Endpoint | Description |
| --- | --- | --- |
| `GET` | `/api/pos/menu` | Live catalog (`base_price` vs `active_price`), stock, and active promos |
| `POST` | `/api/pos/simulate-sale` | Simulate a POS sale with FIFO batch stock deduction |
| `POST` | `/api/demo/trigger-rollback` | Manually trigger rollback (`force_all` defaults to `true`) |
| `POST` | `/api/demo/reset-scenario` | Reset to the `rainy_tuesday` or `sunny_saturday` preset |
| `PUT` | `/api/demo/weather-mode` | Use `heavy_rain`, `sunny`, or `live` weather |
| `PUT` | `/api/demo/clock` | Move the store clock, such as `{"mode":"simulated","time":"15:00"}`, or go back with `{"mode":"live"}` |
| `GET` | `/api/audit-logs?action_name=...` | Latest 100 immutable audit log entries |

List all registered routes and scheduled tasks at any time:

```bash
go run . route:list
go run . schedule:list
```

---

## Demo

It runs at any hour, with `serve` and `queue:work` started. A reset outside 10:00 to 18:00 WIB moves the store clock to 15:00. The commands are for PowerShell.

1. Reset to a scenario:

   ```powershell
   $api = "http://127.0.0.1:8000/api"
   Invoke-RestMethod "$api/demo/reset-scenario" -Method Post -ContentType "application/json" -Body '{"preset":"rainy_tuesday"}'
   ```

2. Start the agent with `Invoke-RestMethod "$api/agent/runs" -Method Post`, then poll the returned plans.
3. Read `GET /api/approval-cards`, then approve, modify, or reject the plan.
4. Check the new price in `GET /api/pos/menu`, then undo it with `POST /api/demo/trigger-rollback`.

| Preset | Almond Croissant batch | Sold in the last 3 hours | Weather | Expected outcome |
| --- | --- | --- | --- | --- |
| `rainy_tuesday` | 14 units, expires in 6 hours | 1 | Heavy rain | `pending_approval` with a bundle first |
| `sunny_saturday` | 14 units, expires in 6 hours | 18 | Sunny | `no_action`, until about 18:45 WIB |

Start the run within two hours of the reset, because only the last 3 hours of sales count. A reset can be repeated: it fails undecided plans (audit action `demo_reset`), rolls back every active promo, and restores all prices.

It does not touch other products' batches, so a run also analyzes those that expire within 8 hours. Right after seeding those are Pain au Chocolat and Cinnamon Roll. They have no sales today, so they can get a promo plan even in `sunny_saturday`. Find the croissant's plan by its `batch_id`.

The reset leaves the weather overridden. Send `{"mode":"live"}` to `PUT /api/demo/weather-mode` to return to Open-Meteo, and to `PUT /api/demo/clock` to return to the real time. A moved clock also returns by itself after 12 hours.

To show the closing-time rollback, set the clock to `21:00` with `schedule:work` running, or call `POST /api/demo/trigger-rollback`.

---

## Testing

Tests run against isolated test databases (`<db>_test_1`, `<db>_test_2`, ...) using `RefreshDatabase` transaction rollbacks. They blank the AI keys and never call a real LLM or Open-Meteo.

A non-root database user needs access to the test databases once:

```sql
GRANT ALL PRIVILEGES ON `gdgocipb_test_%`.* TO 'your_user'@'localhost';
FLUSH PRIVILEGES;
```

Run the test suite:

```bash
# Run everything
go test ./...

# Run a single test
go test ./tests/feature -v -run TestPlanLifecycleStageApproveAndRollback

# Vet & format checks
go vet ./...
gofmt -w .
```

### Quick Manual Smoke Test

In Git Bash, macOS, or Linux. Replace `batch_id` with one from the first response:

```bash
curl "http://127.0.0.1:8000/api/tools/expiring-batches?hours_ahead=6"

curl -X POST http://127.0.0.1:8000/api/tools/simulate-pricing \
  -H "Content-Type: application/json" \
  -d '{"batch_id":1,"strategy_type":"MARKDOWN","proposed_price":24000}'

curl http://127.0.0.1:8000/api/pos/menu
```

---

## Hard Backend Guardrails

1. **Max Discount Cap:** The discount cannot exceed **50%** of `base_price` (combined base price for bundles).
2. **Price Range:** The final price must be above `packaging_cost` and below the base price (both combined for bundles).
3. **Two Options:** A staged plan needs 2 to 5 different options, and a bundle needs another product as its pair.
4. **Hold Full Price:** A product that sells at least as fast as usual (`velocity_ratio >= 1.0`) and is projected to sell out cannot get a staged promo. A manager may still discount it by modifying an open plan.
5. **Sellable Batches Only:** The batch must be active, in stock, and not expired. This is checked again on approval. The agent also needs the store to be open (before 21:00 WIB).
6. **One Plan per Batch:** A batch with an open plan or an active promo can't get another plan, and a product can't have two active markdowns.
7. **Strict Approval Gate:** Only `approved` or `modified_and_approved` plans execute. The agent has no tool to approve plans or change prices.
8. **Mandatory Rollback Window:** `revert_at` defaults to the next **21:00 WIB**, which is also its maximum. A plan staged after closing time runs until 21:00 the next day.
9. **Backend Math:** Projections, weather, and velocity are always computed by the backend, never taken from the client or the LLM.
10. **Immutable Audit Trail:** `ExecutionAuditLog` rejects updates and deletes at the model hook level (`Updating` / `Deleting`).
