package providers

import (
	"context"
	"encoding/json"
	"fmt"

	contributions "github.com/godopetza/go-event-contributions"
	"github.com/stripe/stripe-go/v74"
	"github.com/stripe/stripe-go/v74/checkout/session"
	"github.com/stripe/stripe-go/v74/refund"
	"github.com/stripe/stripe-go/v74/webhook"
)

// StripeProvider implements ContributionProvider using Stripe Checkout Sessions.
// It is redirect-based: CreatePayment returns a CheckoutURL the payer must visit.
// Settlements arrive via webhook — call VerifyWebhook in your POST /webhook handler.
type StripeProvider struct {
	secretKey     string
	webhookSecret string // from Stripe Dashboard → Webhooks → signing secret
}

// NewStripeProvider creates a StripeProvider.
// secretKey    — sk_live_* or sk_test_* from stripe.com/dashboard
// webhookSecret — whsec_* from the webhook endpoint's signing secret field
func NewStripeProvider(secretKey, webhookSecret string) *StripeProvider {
	stripe.Key = secretKey
	return &StripeProvider{
		secretKey:     secretKey,
		webhookSecret: webhookSecret,
	}
}

// CreatePayment opens a Stripe Checkout Session and returns the hosted URL.
// The payer is redirected to CheckoutURL; after payment Stripe calls your webhook.
func (p *StripeProvider) CreatePayment(_ context.Context, req contributions.ContributionRequest) (*contributions.ContributionPayment, error) {
	params := &stripe.CheckoutSessionParams{
		PaymentMethodTypes: stripe.StringSlice([]string{"card"}),
		LineItems: []*stripe.CheckoutSessionLineItemParams{
			{
				PriceData: &stripe.CheckoutSessionLineItemPriceDataParams{
					Currency: stripe.String(req.Currency),
					ProductData: &stripe.CheckoutSessionLineItemPriceDataProductDataParams{
						Name: stripe.String(req.Description),
					},
					UnitAmount: stripe.Int64(req.Amount),
				},
				Quantity: stripe.Int64(1),
			},
		},
		Mode:       stripe.String(string(stripe.CheckoutSessionModePayment)),
		SuccessURL: stripe.String(req.ReturnURL),
		CancelURL:  stripe.String(req.CancelURL),
	}
	// Carry caller metadata + idempotency reference through to webhook events.
	params.AddMetadata("reference", req.Reference)
	for k, v := range req.Metadata {
		params.AddMetadata(k, v)
	}
	// Copy the same metadata onto the PaymentIntent, so the charge carries it
	// too. Other listeners on the same Stripe account only see charge
	// metadata and use it to tell this payment apart from their own.
	piMeta := map[string]string{"reference": req.Reference}
	for k, v := range req.Metadata {
		piMeta[k] = v
	}
	params.PaymentIntentData = &stripe.CheckoutSessionPaymentIntentDataParams{Metadata: piMeta}

	sess, err := session.New(params)
	if err != nil {
		return nil, fmt.Errorf("stripe create session: %w", err)
	}

	return &contributions.ContributionPayment{
		ID:          sess.ID,
		Reference:   req.Reference,
		Status:      contributions.StatusPending,
		Amount:      req.Amount,
		Currency:    req.Currency,
		CheckoutURL: sess.URL,
	}, nil
}

// CheckStatus retrieves the current state of a Checkout Session.
func (p *StripeProvider) CheckStatus(_ context.Context, paymentID string) (*contributions.ContributionPayment, error) {
	sess, err := session.Get(paymentID, nil)
	if err != nil {
		return nil, fmt.Errorf("stripe get session: %w", err)
	}
	status := contributions.StatusPending
	if sess.PaymentStatus == stripe.CheckoutSessionPaymentStatusPaid {
		status = contributions.StatusCompleted
	} else if sess.Status == stripe.CheckoutSessionStatusExpired {
		status = contributions.StatusFailed
	}
	return &contributions.ContributionPayment{
		ID:          sess.ID,
		Reference:   sess.Metadata["reference"],
		Status:      status,
		Amount:      sess.AmountTotal,
		Currency:    string(sess.Currency),
		ProviderRef: sess.PaymentIntent.ID,
	}, nil
}

// VerifyWebhook validates Stripe's signature and parses the event.
// Call this in your POST /webhook handler:
//
//	body, _ := io.ReadAll(r.Body)
//	sig := r.Header.Get("Stripe-Signature")
//	event, err := provider.VerifyWebhook(r.Context(), body, sig)
func (p *StripeProvider) VerifyWebhook(_ context.Context, payload []byte, signature string) (*contributions.ContributionEvent, error) {
	event, err := webhook.ConstructEvent(payload, signature, p.webhookSecret)
	if err != nil {
		return nil, fmt.Errorf("stripe webhook signature invalid: %w", err)
	}

	switch event.Type {
	case "checkout.session.completed":
		var sess stripe.CheckoutSession
		if err := parseData(event.Data.Raw, &sess); err != nil {
			return nil, err
		}
		return &contributions.ContributionEvent{
			Type:      contributions.EventCompleted,
			PaymentID: sess.ID,
			Reference: sess.Metadata["reference"],
			Amount:    sess.AmountTotal,
			Currency:  string(sess.Currency),
			Raw:       payload,
		}, nil

	case "checkout.session.expired":
		var sess stripe.CheckoutSession
		if err := parseData(event.Data.Raw, &sess); err != nil {
			return nil, err
		}
		return &contributions.ContributionEvent{
			Type:          contributions.EventFailed,
			PaymentID:     sess.ID,
			Reference:     sess.Metadata["reference"],
			FailureReason: "checkout session expired",
			Raw:           payload,
		}, nil

	case "charge.refunded":
		var charge stripe.Charge
		if err := parseData(event.Data.Raw, &charge); err != nil {
			return nil, err
		}
		return &contributions.ContributionEvent{
			Type:      contributions.EventRefunded,
			PaymentID: charge.ID,
			Amount:    charge.AmountRefunded,
			Currency:  string(charge.Currency),
			Raw:       payload,
		}, nil
	}

	// Unknown event type — return nil so callers can choose to ignore it.
	return nil, nil
}

// Refund issues a partial or full refund on a PaymentIntent.
// paymentID should be the PaymentIntent ID (pi_*), not the Session ID.
// Pass amount=0 to refund in full.
func (p *StripeProvider) Refund(_ context.Context, paymentID string, amount int64) error {
	params := &stripe.RefundParams{
		PaymentIntent: stripe.String(paymentID),
	}
	if amount > 0 {
		params.Amount = stripe.Int64(amount)
	}
	_, err := refund.New(params)
	if err != nil {
		return fmt.Errorf("stripe refund: %w", err)
	}
	return nil
}

func parseData(raw []byte, v interface{}) error {
	return json.Unmarshal(raw, v)
}
