<div align="center">
  <img src="assets/banner.png" alt="go-event-contributions" width="100%" />
</div>

<div align="center">

[![Go Reference](https://pkg.go.dev/badge/github.com/godopetza/go-event-contributions.svg)](https://pkg.go.dev/github.com/godopetza/go-event-contributions)
[![Go Report Card](https://goreportcard.com/badge/github.com/godopetza/go-event-contributions)](https://goreportcard.com/report/github.com/godopetza/go-event-contributions)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

</div>

---

Provider-agnostic payment interface for collecting event contributions in Go.

Wire up Stripe, PawaPay (M-Pesa, Airtel, Tigo, MTN), or any future provider behind a single interface. Swap providers without changing your application logic. Test with the built-in mock — no network, no credentials required.

## Install

```
go get github.com/godopetza/go-event-contributions
```

## Quick start

```go
import (
    contributions "github.com/godopetza/go-event-contributions"
    "github.com/godopetza/go-event-contributions/providers"
)

// Stripe (card payments — redirect-based)
provider := providers.NewStripeProvider(
    os.Getenv("STRIPE_SECRET_KEY"),
    os.Getenv("STRIPE_WEBHOOK_SECRET"),
)

// PawaPay (mobile money — USSD push)
provider := providers.NewPawapayProvider(os.Getenv("PAWAPAY_API_TOKEN"), false)

// Create a payment
payment, err := provider.CreatePayment(ctx, contributions.ContributionRequest{
    Amount:      120000,              // 120,000 TZS (zero-decimal currency)
    Currency:    "TZS",
    Reference:   "event_1_guest_42", // your idempotency key
    Description: "Wedding contribution",
    // For PawaPay — passed via Metadata:
    Metadata: map[string]string{
        "phone":         "255712345678",
        "correspondent": "VODACOM_TZS_MPESA",
        "event_id":      "1",
        "guest_id":      "42",
    },
})
// For Stripe: redirect payer to payment.CheckoutURL
// For PawaPay: payer receives a USSD push on their phone immediately

// In your POST /webhook handler
body, _ := io.ReadAll(r.Body)
// Stripe: pass r.Header.Get("Stripe-Signature")
// PawaPay: signature parameter is accepted but not required (restrict by IP instead)
event, err := provider.VerifyWebhook(ctx, body, r.Header.Get("Stripe-Signature"))
if event != nil && event.Type == contributions.EventCompleted {
    // credit the contribution ledger
}

// Polling fallback — essential for mobile money (webhooks can arrive minutes late)
status, err := provider.CheckStatus(ctx, payment.ID)

// Refund — full or partial
// Stripe: pass payment.ProviderRef (the pi_* PaymentIntent ID), not payment.ID (the session ID)
// PawaPay: pass payment.ID (the depositId UUID)
err = provider.Refund(ctx, payment.ProviderRef, 0)       // full refund
err = provider.Refund(ctx, payment.ProviderRef, 50000)   // partial: 50,000 TZS
```

## The interface

```go
type ContributionProvider interface {
    CreatePayment(ctx context.Context, req ContributionRequest) (*ContributionPayment, error)
    CheckStatus(ctx context.Context, paymentID string) (*ContributionPayment, error)
    VerifyWebhook(ctx context.Context, payload []byte, signature string) (*ContributionEvent, error)
    Refund(ctx context.Context, paymentID string, amount int64) error
}
```

`CheckStatus` exists because mobile money networks (M-Pesa, Airtel, Tigo, MTN) routinely deliver webhooks minutes to hours after the transaction. Poll it on a timer so a guest's contribution is never permanently stuck in `pending`.

## Providers

| Provider | Constructor | Payment type |
|---|---|---|
| Stripe | `providers.NewStripeProvider(secretKey, webhookSecret)` | Card — Checkout Session (redirect) |
| PawaPay | `providers.NewPawapayProvider(apiToken, sandbox)` | Mobile money — USSD push |
| Mock | `providers.NewMockProvider()` | In-memory, deterministic, no network |

To add a new provider (Flutterwave, Selcom, PayPal) implement `ContributionProvider` — nothing else changes.

## PawaPay correspondent codes

Pass the operator code in `req.Metadata["correspondent"]`:

| Country | Operator | Code |
|---|---|---|
| Tanzania | M-Pesa (Vodacom) | `VODACOM_TZS_MPESA` |
| Tanzania | Airtel Money | `AIRTEL_TZS` |
| Tanzania | Tigo Pesa | `TIGO_TZS` |
| Zambia | Airtel | `AIRTEL_ZMW` |
| Zambia | MTN | `MTN_ZMW` |
| Uganda | Airtel | `AIRTEL_UGX` |
| Uganda | MTN | `MTN_UGX` |
| Ghana | MTN | `MTN_GHS` |
| Ghana | Vodafone | `VODAFONE_GHS` |

Full list in the [PawaPay dashboard](https://dashboard.pawapay.io) under Configuration → Correspondents.

## Amount conventions

| Currency | Decimal places | Example |
|---|---|---|
| TZS, UGX, RWF, XOF | 0 — pass full units | `120000` = 120,000 TZS |
| USD, ZMW, GHS, KES | 2 — pass cents | `5000` = $50.00 / 50.00 ZMW |

Never use floating point for money. Always `int64`.

## Testing with the mock

```go
mock := providers.NewMockProvider()

// Happy path — payment settles immediately
mock.WillSucceed()
payment, _ := mock.CreatePayment(ctx, req)
// payment.Status == StatusCompleted

// Async settlement — stays pending until you fire a webhook
mock.WillPend()
payment, _ := mock.CreatePayment(ctx, req)
rawPayload, _ := mock.SimulateWebhook(payment.ID, contributions.EventCompleted)
event, _ := mock.VerifyWebhook(ctx, rawPayload, "")
// event.Type == EventCompleted

// Failure
mock.WillFail("INSUFFICIENT_BALANCE")
payment, _ := mock.CreatePayment(ctx, req)
// payment.Status == StatusFailed
```

## Webhook setup

### Stripe
1. Install the [Stripe CLI](https://stripe.com/docs/stripe-cli)
2. Forward to your local server: `stripe listen --forward-to localhost:8080/webhook`
3. In production, register these events in the Stripe Dashboard:
   - `checkout.session.completed`
   - `checkout.session.expired`
   - `charge.refunded`

### PawaPay
1. Register your webhook URL in PawaPay Dashboard → Configuration → Webhooks
2. For local testing, use [ngrok](https://ngrok.com): `ngrok http 8080`
3. PawaPay sends `COMPLETED` and `FAILED` status updates for both deposits and refunds
4. Restrict your webhook endpoint to PawaPay's IP ranges for security

See [`examples/webhook_server/`](examples/webhook_server/) for a runnable example.

## Running the example

```sh
cd examples/webhook_server
cp .env.example .env   # fill in your keys
go run main.go
```

For Stripe local testing:
```sh
stripe listen --forward-to localhost:8080/webhook
curl -X POST localhost:8080/pay
```

## Status and event types

```go
// PaymentStatus
contributions.StatusPending
contributions.StatusCompleted
contributions.StatusFailed
contributions.StatusRefunded

// EventType (from VerifyWebhook)
contributions.EventCompleted  // "payment.completed"
contributions.EventFailed     // "payment.failed"
contributions.EventRefunded   // "refunded"
```

## Deploy the example server to Railway

The included webhook server example can be deployed to Railway in minutes:

1. Fork this repo
2. Go to [railway.com](https://railway.com?referralCode=Szi12H) → New Project → Deploy from GitHub
3. Set **Root Directory** to `examples/webhook_server`
4. Add environment variables (from your Stripe and/or PawaPay dashboards):
   ```
   STRIPE_SECRET_KEY=sk_live_...
   STRIPE_WEBHOOK_SECRET=whsec_...
   PAWAPAY_API_TOKEN=...
   SUCCESS_URL=https://your-site.com/success
   CANCEL_URL=https://your-site.com/cancel
   ```
5. Railway deploys and gives you a public URL — set that as your Stripe/PawaPay webhook endpoint

## Used in production

Built and battle-tested at [shereko.com](https://shereko.com) — an event invitation and coordination platform for weddings and celebrations across East Africa. Shereko uses go-event-contributions to collect guest contributions via M-Pesa, Airtel Money, and Stripe across Tanzania, Uganda, Zambia, and Ghana.

---

## License

MIT
