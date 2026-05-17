// Minimal webhook server showing how to wire up go-contribution-payments.
//
// Run:
//   cp .env.example .env   # fill in your keys
//   go run main.go
//
// Stripe will POST to /webhook after every payment event.
package main

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"os"

	contributions "github.com/godopetza/go-event-contributions"
	"github.com/godopetza/go-event-contributions/providers"
)

var provider contributions.ContributionProvider

func main() {
	provider = providers.NewStripeProvider(
		mustEnv("STRIPE_SECRET_KEY"),
		mustEnv("STRIPE_WEBHOOK_SECRET"),
	)

	http.HandleFunc("/pay", handlePay)
	http.HandleFunc("/webhook", handleWebhook)
	http.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"ok":true}`))
	})

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	log.Printf("listening on :%s", port)
	log.Fatal(http.ListenAndServe(":"+port, nil))
}

// handlePay creates a Stripe Checkout session and redirects to it.
// In production, req.Amount, Currency, Description come from your event model.
func handlePay(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}

	payment, err := provider.CreatePayment(r.Context(), contributions.ContributionRequest{
		Amount:      1000,                  // $10.00 USD in cents
		Currency:    "usd",
		Reference:   "event_1_guest_42",    // your idempotency key
		Description: "Wedding contribution",
		ReturnURL:   os.Getenv("SUCCESS_URL"),
		CancelURL:   os.Getenv("CANCEL_URL"),
		Metadata: map[string]string{
			"event_id": "1",
			"guest_id": "42",
		},
	})
	if err != nil {
		http.Error(w, fmt.Sprintf("create payment: %v", err), http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, payment.CheckoutURL, http.StatusSeeOther)
}

// handleWebhook receives Stripe events and processes settlements.
func handleWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "read body", http.StatusBadRequest)
		return
	}

	sig := r.Header.Get("Stripe-Signature")
	event, err := provider.VerifyWebhook(r.Context(), body, sig)
	if err != nil {
		log.Printf("webhook verification failed: %v", err)
		http.Error(w, "invalid signature", http.StatusUnauthorized)
		return
	}
	if event == nil {
		// Unknown event type — acknowledge and ignore.
		w.WriteHeader(http.StatusOK)
		return
	}

	switch event.Type {
	case contributions.EventCompleted:
		log.Printf("payment completed — ref=%s amount=%d %s", event.Reference, event.Amount, event.Currency)
		// TODO: credit your event's contribution ledger here
		// e.g. settleContribution(event.Reference, event.Amount)

	case contributions.EventFailed:
		log.Printf("payment failed — ref=%s reason=%s", event.Reference, event.FailureReason)

	case contributions.EventRefunded:
		log.Printf("refund — ref=%s amount=%d", event.Reference, event.Amount)
	}

	w.WriteHeader(http.StatusOK)
}

func mustEnv(key string) string {
	v := os.Getenv(key)
	if v == "" {
		log.Fatalf("required env var %s is not set", key)
	}
	return v
}
