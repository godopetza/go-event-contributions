// Package contributions provides a provider-agnostic interface for accepting
// event contributions (donations, gift fund pledges, ticket payments).
//
// Implement ContributionProvider for any payment backend; use the bundled
// Stripe adapter or MockProvider for tests.
package contributions

import "context"

// ContributionProvider is the single interface every payment adapter must satisfy.
type ContributionProvider interface {
	// CreatePayment initiates a payment. For redirect-based flows (card payments)
	// the returned ContributionPayment will have a non-empty CheckoutURL.
	// For push-based flows (mobile money) it returns immediately with StatusPending
	// and the caller should poll CheckStatus or wait for a webhook event.
	CreatePayment(ctx context.Context, req ContributionRequest) (*ContributionPayment, error)

	// CheckStatus fetches the current state of a payment by its provider ID.
	// Essential for mobile money flows where webhooks are unreliable — callers
	// should poll this after a timeout rather than waiting indefinitely.
	CheckStatus(ctx context.Context, paymentID string) (*ContributionPayment, error)

	// VerifyWebhook validates the provider's signature on an incoming webhook
	// and returns a typed ContributionEvent. Returns an error if the signature
	// is invalid — always reject unauthenticated webhook calls.
	VerifyWebhook(ctx context.Context, payload []byte, signature string) (*ContributionEvent, error)

	// Refund issues a full or partial refund. amount is in the smallest currency
	// unit (cents, fils, etc.). Pass 0 to refund the full original amount.
	Refund(ctx context.Context, paymentID string, amount int64) error
}

// ContributionRequest carries everything needed to initiate a payment.
type ContributionRequest struct {
	// Amount in the smallest currency unit (e.g. 500000 = 5000 TZS in cents,
	// or 1000 = $10.00 USD in cents). Never use floating point for money.
	Amount int64

	// Currency is an ISO 4217 code: "TZS", "USD", "KES", "NGN", etc.
	Currency string

	// Reference is your idempotency key. Re-sending the same reference must
	// not create a duplicate charge. Use a UUID or a deterministic composite
	// key (e.g. "event_42_guest_99_attempt_1").
	Reference string

	// Description shown on the payer's statement or checkout page.
	Description string

	// ReturnURL is the page the payer is redirected to after a card checkout.
	// Required for redirect-based providers (Stripe, PayPal); ignored by
	// push-based providers (M-Pesa, PawaPay).
	ReturnURL string

	// CancelURL is the page the payer is redirected to if they abandon checkout.
	CancelURL string

	// Metadata is passed through to the provider and echoed back in events.
	// Use it to carry your own context (event ID, guest ID, etc.) so webhook
	// handlers can route the settlement without a database lookup on the key.
	Metadata map[string]string
}

// ContributionPayment is returned by CreatePayment and CheckStatus.
type ContributionPayment struct {
	// ID is the provider's payment identifier. Store this — it's needed for
	// CheckStatus, Refund, and correlating webhook events.
	ID string

	// Reference is the idempotency key you passed in ContributionRequest.
	Reference string

	// Status is the current payment state.
	Status PaymentStatus

	// Amount and Currency mirror what was requested (provider may normalise).
	Amount   int64
	Currency string

	// CheckoutURL is non-empty for redirect flows. Redirect the payer here.
	CheckoutURL string

	// ProviderRef is the provider's own transaction ID (e.g. Stripe charge ID,
	// PawaPay deposit ID). Useful for support and reconciliation.
	ProviderRef string
}

// ContributionEvent is returned by VerifyWebhook.
type ContributionEvent struct {
	// Type describes what happened.
	Type EventType

	// PaymentID matches ContributionPayment.ID.
	PaymentID string

	// Reference matches ContributionRequest.Reference.
	Reference string

	Amount   int64
	Currency string

	// FailureReason is non-empty when Type == EventFailed.
	FailureReason string

	// Raw is the unmodified webhook payload — store it for auditing.
	Raw []byte
}

// PaymentStatus represents the lifecycle of a single payment attempt.
type PaymentStatus string

const (
	StatusPending   PaymentStatus = "pending"
	StatusCompleted PaymentStatus = "completed"
	StatusFailed    PaymentStatus = "failed"
	StatusRefunded  PaymentStatus = "refunded"
)

// EventType classifies inbound webhook notifications.
type EventType string

const (
	EventCompleted EventType = "payment.completed"
	EventFailed    EventType = "payment.failed"
	EventRefunded  EventType = "refunded"
)
