# Railway Deployment

This app now runs as a Railway web service with Neon Postgres for durable state.

```text
Attio webhook -> Gin server on Railway -> WhatsApp Cloud API template message
```

Neon is the storage backend when `DATABASE_URL` is set. The app creates its own tables for sync state, OAuth tokens, product stock snapshots, record hashes, customer status, and background sync run status.

## Railway Setup

Create a Railway service from the GitHub repository or deploy from the Railway CLI. The repo includes `railway.json` and a Dockerfile, so Railway builds `./cmd/server`, starts the compiled server binary, and checks `/healthz` before promoting a deployment.

Railway injects `PORT`; the server already reads it, so do not hard-code `HTTP_ADDR` unless you need a local override.

## Required Variables

Set these on the Railway service:

```bash
DATABASE_URL=postgres://USER:PASSWORD@HOST/DB?sslmode=require
ATTIO_API_KEY=...
WEB_ADMIN_TOKEN=...
ATTIO_WEBHOOK_TOKEN=...
WHATSAPP_TOKEN=...
WHATSAPP_PHONE_NUMBER_ID=...
WHATSAPP_GRAPH_VERSION=v25.0
WHATSAPP_VERIFY_TOKEN=...
WHATSAPP_TEMPLATE_NAME=
WHATSAPP_TEMPLATE_LANGUAGE=en
WHATSAPP_TEMPLATE_PARAM_KEYS=name
TWILIO_ACCOUNT_SID=
TWILIO_AUTH_TOKEN=
TWILIO_WHATSAPP_FROM=whatsapp:+14155238886
TWILIO_CONTENT_SID=
TWILIO_CONTENT_SIDS=
TWILIO_WEBHOOK_AUTH_TOKEN=
VAPI_API_KEY=
VAPI_WEBHOOK_SECRET=
VAPI_ASSISTANT_ID=
VAPI_PHONE_NUMBER_ID=
VAPI_CUSTOMER_JOIN_TIMEOUT_SECONDS=60
ATTIO_CUSTOMER_ACTION_OBJECT=customers
ZOHO_CLIENT_ID=...
ZOHO_CLIENT_SECRET=...
ZOHO_REFRESH_TOKEN=...
ZOHO_ORG_ID=...
LOW_STOCK_THRESHOLD=10
FORCE_FULL_SYNC=false
```

Use the Neon connection string for `DATABASE_URL`. Keep `sslmode=require` in the URL.

## Running Sync

Start a sync from the dashboard or call:

```text
POST https://YOUR_RAILWAY_DOMAIN/sync
Authorization: Bearer WEB_ADMIN_TOKEN
```

The sync runs in the background. Check progress and the latest result with:

```text
GET https://YOUR_RAILWAY_DOMAIN/api/status
```

Only one sync can run at a time. The database enforces this with the `sync_runs` table, so a second request returns `409 Conflict` while one is already running.

Product sync also updates product sales metrics from paid Zoho invoices:

- `units_sold`: total quantity sold
- `sales_count`: number of paid orders containing the product
- `sales_revenue`: paid invoice revenue attributed to that product

Customer sync also builds a curated customer product profile:

- `invoice_count`: number of paid invoices/orders
- `product_line_item_count`: number of invoice product rows
- `distinct_products_bought`: number of unique products bought
- `units_bought`: total quantity bought
- `all_products_bought`: readable summary such as `iPhone 13, iPhone Charger, Phone Case`
- `top_products_bought`: top products with quantity and spend
- `recent_products_bought`: recent purchase dates and product names

For structured profile views, sync creates one `customer_purchases` record per paid invoice line item and links it to the customer and product when record IDs are available.

## Attio WhatsApp Webhook

Configure the Attio workflow to call:

```text
POST https://YOUR_RAILWAY_DOMAIN/attio/whatsapp
Authorization: Bearer ATTIO_WEBHOOK_TOKEN
```

Minimal JSON payload:

```json
{
  "name": "Jane Customer",
  "phone": "2547XXXXXXXX",
  "status": "lapsed"
}
```

Status maps to WhatsApp templates:

- `lapsed` -> `lapsed_reactivation`
- `risky` or `at risk` -> `risky_checkin`
- `active`, `warm`, or `new` -> `active_upsell`

Leave `WHATSAPP_TEMPLATE_NAME` blank to use this status mapping. Set it only if every webhook should use the same template.

## Attio Customer Action Check

Configure an Attio workflow HTTP step to call:

```text
POST https://YOUR_RAILWAY_DOMAIN/customer-action-check
Authorization: Bearer ATTIO_WEBHOOK_TOKEN
```

Recommended JSON payload:

```json
{
  "attio_record_id": "ATTIO_RECORD_ID",
  "attio_object": "customers",
  "zoho_customer_id": "ZOHO_CUSTOMER_ID",
  "name": "Jane Customer",
  "phone": "2547XXXXXXXX",
  "email": "jane@example.com",
  "ltv": 75000,
  "customer_status": "At Risk",
  "do_not_contact": "No",
  "last_whatsapp_reply_at": "2026-05-01T10:00:00Z"
}
```

The backend enriches the customer from Zoho invoices, chooses a recommendation, updates the Attio record when the target fields exist, and returns JSON for Attio workflow branching.

## Twilio WhatsApp Webhook

Set the Twilio WhatsApp inbound message webhook to:

```text
POST https://YOUR_RAILWAY_DOMAIN/webhooks/twilio/whatsapp
```

The backend validates `X-Twilio-Signature` when `TWILIO_WEBHOOK_AUTH_TOKEN` or `TWILIO_AUTH_TOKEN` is set, classifies the reply intent, updates Attio, and creates a WhatsApp reply note.

## Vapi Web Call Testing

When `VAPI_API_KEY` is set but `VAPI_PHONE_NUMBER_ID` is blank, `/voice/calls/enqueue` creates a Vapi web call and returns a `web_call_url`. The backend sends `customerJoinTimeoutSeconds` in `assistantOverrides`; it defaults to `60` seconds and can be tuned with `VAPI_CUSTOMER_JOIN_TIMEOUT_SECONDS`.

## Local Development

For local work, either set `DATABASE_URL` to Neon or leave it blank to use the SQLite fallback at `STATE_DB_PATH`.

```bash
source .env.local
go run ./cmd/server
```

For Twilio Content API template sends, prefer `TWILIO_CONTENT_SIDS` as a JSON object keyed by workflow, for example `{"risk_customer_recovery":"HX..."}`. `TWILIO_CONTENT_SID` remains a single-template fallback for local smoke tests. The app fills `ContentVariables` from customer/workflow data at send time.
