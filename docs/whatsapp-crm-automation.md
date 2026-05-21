# WhatsApp CRM Automation

This backend is the workflow brain between Attio, Twilio WhatsApp, and Gadget Connect product links.

Flow:

1. Attio sends a customer segment webhook.
2. The Go backend validates the event, opt-in state, phone, cooldown, and idempotency.
3. The backend sends WhatsApp through Twilio.
4. Twilio sends inbound replies and delivery callbacks back to the backend.
5. The backend classifies replies, logs messages, updates Attio, and creates follow-up notes/tasks.

## Required environment

```sh
export TWILIO_ACCOUNT_SID="ACxxx"
export TWILIO_AUTH_TOKEN="xxx"
export TWILIO_WHATSAPP_FROM="whatsapp:+14155238886"
export TWILIO_CONTENT_SIDS='{"risk_customer_recovery":"HXxxx"}'
export ATTIO_WEBHOOK_SECRET="dev-secret"
export ATTIO_API_KEY="attio_xxx"
export APP_BASE_URL="https://your-ngrok-url.ngrok-free.app"
```

For production, `TWILIO_WHATSAPP_FROM` must be the approved Twilio WhatsApp sender.
Set `TWILIO_CONTENT_SIDS` when starting outbound WhatsApp conversations with Twilio approved templates. The backend selects the template by workflow key and fills variables from customer/workflow data.

## Twilio content templates

Create these templates in Twilio Content Template Builder as **Call to action** templates. The backend sends the matching `HX...` SID and fills the variables. Use the button URLs exactly as shown so the variable indexes match the code.

When Twilio opens **Add sample to variable**, enter the sample value for that one variable only. Do not paste the JSON object into a single field. For example, `Sample for: {{1}}` should be `Brian`, and `Sample for: {{2}}` should be `accessories`.

### risk_customer_recovery

Body:

```text
Hi {{1}}, checking in from Gadget Connect. Need help choosing a charger, case, screen protector, or replacement accessory?
```

Button:

```text
Type: URL
Text: Browse options
URL: https://gadgetconnect.co.ke/?s={{2}}
```

Sample variables:

```json
{"1":"Brian","2":"accessories"}
```

Twilio sample fields:

```text
{{1}} = Brian
{{2}} = accessories
```

### lapsed_customer_reactivation

Body:

```text
Hi {{1}}, it's been a while since your last Gadget Connect purchase. We have new phone deals and accessories available for you.
```

Button:

```text
Type: URL
Text: See what's new
URL: https://gadgetconnect.co.ke/?s={{2}}
```

Sample variables:

```json
{"1":"Brian","2":"accessories"}
```

Twilio sample fields:

```text
{{1}} = Brian
{{2}} = accessories
```

### active_customer_upsell

Body:

```text
Hi {{1}}, thanks for shopping with Gadget Connect. We can recommend cases, screen protectors, chargers, and earbuds that match {{2}}.
```

Button:

```text
Type: URL
Text: View matches
URL: https://gadgetconnect.co.ke/?s={{3}}
```

Sample variables:

```json
{"1":"Brian","2":"iPhone 13","3":"screen+protector"}
```

Twilio sample fields:

```text
{{1}} = Brian
{{2}} = iPhone 13
{{3}} = screen+protector
```

### new_customer_welcome

Body:

```text
Hi {{1}}, welcome to Gadget Connect. We can help with phones, accessories, repairs, and recommendations. Reply here if you need anything.
```

Button:

```text
Type: URL
Text: Visit store
URL: https://gadgetconnect.co.ke/?s={{2}}
```

Sample variables:

```json
{"1":"Brian","2":"accessories"}
```

Twilio sample fields:

```text
{{1}} = Brian
{{2}} = accessories
```

### vip_customer_assistance

Body:

```text
Hi {{1}}, this is Gadget Connect. We'd be happy to help you with priority recommendations, accessories, or support whenever you need.
```

Button:

```text
Type: URL
Text: Browse picks
URL: https://gadgetconnect.co.ke/?s={{2}}
```

Sample variables:

```json
{"1":"Brian","2":"accessories"}
```

Twilio sample fields:

```text
{{1}} = Brian
{{2}} = accessories
```

After approval, configure the SIDs:

```sh
export TWILIO_CONTENT_SIDS='{"risk_customer_recovery":"HX...","lapsed_customer_reactivation":"HX...","active_customer_upsell":"HX...","new_customer_welcome":"HX...","vip_customer_assistance":"HX..."}'
```

Optional:

```sh
export TWILIO_STATUS_CALLBACK_URL="https://your-ngrok-url.ngrok-free.app/webhooks/twilio/whatsapp-status"
export TWILIO_INBOUND_WEBHOOK_SECRET="local-shared-secret"
export WHATSAPP_DEFAULT_COUNTRY_CODE="KE"
```

`TWILIO_STATUS_CALLBACK_URL` overrides the default callback URL of:

```text
APP_BASE_URL + /webhooks/twilio/whatsapp-status
```

## Run

The existing server also requires the Zoho sync environment already used by this project (`ZOHO_CLIENT_ID`, `ZOHO_CLIENT_SECRET`, `ZOHO_REFRESH_TOKEN`, and optional `ZOHO_ORG_ID`).

```sh
go run ./cmd/server
```

The server defaults to `:8080`.

## Test Attio segment webhook

```sh
curl -X POST http://localhost:8080/webhooks/attio/customer-segment \
  -H "Content-Type: application/json" \
  -H "X-Attio-Webhook-Secret: dev-secret" \
  -d '{
    "event_type": "record.updated",
    "record_id": "rec_123",
    "object": "people",
    "customer": {
      "name": "Brian",
      "phone": "0712345678",
      "segment": "Risky",
      "opted_in_whatsapp": true,
      "preferred_category": "Accessories",
      "last_product_purchased": "iPhone 13"
    },
    "changes": {
      "segment": {
        "old": "Active",
        "new": "Risky"
      }
    }
  }'
```

Expected:

- Phone normalizes to `+254712345678`.
- Twilio receives `To=whatsapp:+254712345678`.
- Workflow key is `risk_customer_recovery`.
- Message is logged in `whatsapp_messages`.

## Test Twilio inbound locally

```sh
curl -X POST http://localhost:8080/webhooks/twilio/whatsapp-inbound \
  -H "Content-Type: application/x-www-form-urlencoded" \
  --data-urlencode "From=whatsapp:+254712345678" \
  --data-urlencode "To=whatsapp:+14155238886" \
  --data-urlencode "Body=I need a charger" \
  --data-urlencode "MessageSid=SM123"
```

Expected:

- Intent is `ProductCategoryRequest`.
- Category is `charger`.
- Attio note and sales follow-up task are created.
- Backend replies with:

```text
https://gadgetconnect.co.ke/?s=charger
```

## Test opt-out

```sh
curl -X POST http://localhost:8080/webhooks/twilio/whatsapp-inbound \
  -H "Content-Type: application/x-www-form-urlencoded" \
  --data-urlencode "From=whatsapp:+254712345678" \
  --data-urlencode "Body=STOP" \
  --data-urlencode "MessageSid=SM124"
```

Expected:

- Attio WhatsApp opt-in is set to `false`.
- WhatsApp status is set to `Opted Out`.
- Backend sends an opt-out confirmation.

## Test Twilio status callback

```sh
curl -X POST http://localhost:8080/webhooks/twilio/whatsapp-status \
  -H "Content-Type: application/x-www-form-urlencoded" \
  --data-urlencode "MessageSid=SM123" \
  --data-urlencode "MessageStatus=delivered" \
  --data-urlencode "To=whatsapp:+254712345678" \
  --data-urlencode "From=whatsapp:+14155238886"
```

Expected:

- Matching `whatsapp_messages` row status is updated to `delivered`.
- `delivered_at` is set.

## Notes for production Attio setup

The code currently writes expected Attio field slugs:

- `opted_in_whatsapp`
- `whatsapp_status`
- `preferred_category`
- `last_whatsapp_sent_at`
- `last_whatsapp_reply_at`
- `last_whatsapp_delivered_at`
- `last_whatsapp_read_at`
- `last_whatsapp_failed_reason`

For compatibility with the existing setup script, opt-in/status/category updates fall back to `whatsapp_opt_in`, `last_whatsapp_status`, and `product_interest` if the newer field slugs are not available.

Task creation is intentionally implemented as a note-backed TODO until the Attio workspace task object/list and field IDs are confirmed. Replace `CRMService.CreateTask` with the exact Attio task/list API call when those IDs are known.
