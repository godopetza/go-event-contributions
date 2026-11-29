package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	contributions "github.com/godopetza/go-event-contributions"
	"github.com/google/uuid"
)

const (
	pawapayProdURL    = "https://api.pawapay.io"
	pawapaySandboxURL = "https://api.sandbox.pawapay.io"
)

// PawapayProvider implements ContributionProvider using PawaPay's mobile money API.
// Supports M-Pesa, Airtel Money, Tigo Pesa, MTN, Vodacom and others across
// Tanzania, Kenya, Zambia, Ghana, Uganda, Rwanda and more.
//
// Mobile money is push-based: CreatePayment sends a USSD prompt to the payer's
// phone. The payment is never synchronous — always wait for a webhook or poll
// CheckStatus.
type PawapayProvider struct {
	apiToken string
	baseURL  string
	client   *http.Client
}

// NewPawapayProvider creates a PawapayProvider.
// apiToken — Bearer token from PawaPay dashboard (Settings → API Keys)
// sandbox  — true for sandbox testing, false for production
func NewPawapayProvider(apiToken string, sandbox bool) *PawapayProvider {
	base := pawapayProdURL
	if sandbox {
		base = pawapaySandboxURL
	}
	return &PawapayProvider{
		apiToken: apiToken,
		baseURL:  base,
		client:   &http.Client{Timeout: 30 * time.Second},
	}
}

// CreatePayment initiates a mobile money deposit (USSD push to payer's phone).
//
// Required in req.Metadata:
//
//	"phone"         — MSISDN without + (e.g. "255712345678" for Tanzania)
//	"correspondent" — operator code from PawaPay dashboard, e.g.:
//	                  "VODACOM_TZS_MPESA", "AIRTEL_TZS", "TIGO_TZS" (Tanzania)
//	                  "AIRTEL_ZMW", "MTN_ZMW", "ZAMTEL_ZMW"          (Zambia)
//	                  "AIRTEL_UGX", "MTN_UGX"                         (Uganda)
//	                  "MTN_GHS", "VODAFONE_GHS", "AIRTELTIGO_GHS"     (Ghana)
//
// Amount convention:
//
//	Zero-decimal currencies (TZS, UGX, RWF, XOF): pass full units — 10000 = 10,000 TZS
//	Two-decimal currencies (ZMW, GHS, KES):        pass cents     — 5000  = 50.00 ZMW
//
// Returns immediately with StatusPending. Settlement arrives via webhook.
// Use CheckStatus as a polling fallback.
func (p *PawapayProvider) CreatePayment(ctx context.Context, req contributions.ContributionRequest) (*contributions.ContributionPayment, error) {
	phone := req.Metadata["phone"]
	correspondent := req.Metadata["correspondent"]
	if phone == "" {
		return nil, fmt.Errorf("pawapay: metadata 'phone' is required (MSISDN without +)")
	}
	if correspondent == "" {
		return nil, fmt.Errorf("pawapay: metadata 'correspondent' is required (e.g. VODACOM_TZS_MPESA)")
	}

	depositID := uuid.New().String()

	// PawaPay v2 body: the operator lives in payer.accountDetails.provider, and
	// v1's top-level "correspondent"/"statementDescription"/"customerTimestamp"
	// are rejected as unsupported parameters.
	body := map[string]interface{}{
		"depositId": depositID,
		"amount":    ppAmount(req.Amount, req.Currency),
		"currency":  strings.ToUpper(req.Currency),
		"payer": map[string]interface{}{
			"type": "MMO",
			"accountDetails": map[string]interface{}{
				"phoneNumber": phone,
				"provider":    correspondent,
			},
		},
	}
	if message := ppCustomerMessage(req.Description); message != "" {
		body["customerMessage"] = message
	}

	var result struct {
		DepositID     string `json:"depositId"`
		Status        string `json:"status"`
		FailureReason *struct {
			FailureCode    string `json:"failureCode"`
			FailureMessage string `json:"failureMessage"`
		} `json:"failureReason"`
	}
	if err := p.post(ctx, "/v2/deposits", body, &result); err != nil {
		return nil, fmt.Errorf("pawapay create deposit: %w", err)
	}
	// PawaPay answers HTTP 200 even when it refuses a deposit; the outcome
	// is in "status". A REJECTED deposit is never stored or prompted, so
	// treating it as pending would leave the payment waiting for nothing.
	if result.Status != "ACCEPTED" && result.Status != "DUPLICATE_IGNORED" {
		reason := result.Status
		if result.FailureReason != nil {
			reason = result.FailureReason.FailureCode
			if result.FailureReason.FailureMessage != "" {
				reason += ": " + result.FailureReason.FailureMessage
			}
		}
		return nil, fmt.Errorf("pawapay rejected deposit: %s", reason)
	}

	return &contributions.ContributionPayment{
		ID:          depositID,
		Reference:   req.Reference,
		Status:      contributions.StatusPending,
		Amount:      req.Amount,
		Currency:    strings.ToLower(req.Currency),
		CheckoutURL: "", // mobile money has no redirect — it's USSD push
		ProviderRef: depositID,
	}, nil
}

// CheckStatus polls PawaPay for the current deposit state.
// Call this after a timeout (e.g. 5 minutes) as a fallback when the webhook
// hasn't arrived — common with mobile money networks.
func (p *PawapayProvider) CheckStatus(ctx context.Context, paymentID string) (*contributions.ContributionPayment, error) {
	var deposit struct {
		DepositID     string `json:"depositId"`
		Status        string `json:"status"`
		Amount        string `json:"amount"`
		Currency      string `json:"currency"`
		FailureReason *struct {
			FailureCode string `json:"failureCode"`
		} `json:"failureReason"`
	}
	if err := p.get(ctx, "/deposits/"+paymentID, &deposit); err != nil {
		return nil, fmt.Errorf("pawapay get deposit: %w", err)
	}
	return &contributions.ContributionPayment{
		ID:          deposit.DepositID,
		Status:      ppStatus(deposit.Status),
		Currency:    strings.ToLower(deposit.Currency),
		ProviderRef: deposit.DepositID,
	}, nil
}

// VerifyWebhook parses a PawaPay deposit or refund webhook event.
//
// PawaPay sends COMPLETED and FAILED status changes as POST bodies to your
// registered webhook URL. Register your endpoint in the PawaPay dashboard under
// Configuration → Webhooks.
//
// Signature verification: PawaPay uses RSA asymmetric signatures delivered in
// the X-Pawapay-Signature header. The signature parameter is accepted but
// cryptographic verification is not performed here — restrict your webhook
// endpoint to PawaPay's published IP ranges as a first line of defense, and
// implement RSA verification using the public key from your PawaPay dashboard
// if your threat model requires it.
func (p *PawapayProvider) VerifyWebhook(_ context.Context, payload []byte, _ string) (*contributions.ContributionEvent, error) {
	// Detect refund vs deposit by checking for refundId field first.
	var probe struct {
		RefundID      string `json:"refundId"`
		DepositID     string `json:"depositId"`
		Status        string `json:"status"`
		Currency      string `json:"currency"`
		FailureReason *struct {
			FailureCode string `json:"failureCode"`
		} `json:"failureReason"`
	}
	if err := json.Unmarshal(payload, &probe); err != nil {
		return nil, fmt.Errorf("pawapay: invalid webhook payload: %w", err)
	}

	// Refund webhook
	if probe.RefundID != "" {
		if probe.Status == "COMPLETED" {
			return &contributions.ContributionEvent{
				Type:      contributions.EventRefunded,
				PaymentID: probe.DepositID,
				Currency:  strings.ToLower(probe.Currency),
				Raw:       payload,
			}, nil
		}
		return nil, nil // refund failed — no standard event type for this
	}

	// Deposit webhook
	if probe.DepositID == "" {
		return nil, nil // unknown shape — ignore
	}
	switch probe.Status {
	case "COMPLETED":
		return &contributions.ContributionEvent{
			Type:      contributions.EventCompleted,
			PaymentID: probe.DepositID,
			Currency:  strings.ToLower(probe.Currency),
			Raw:       payload,
		}, nil
	case "FAILED":
		reason := "payment failed"
		if probe.FailureReason != nil {
			reason = probe.FailureReason.FailureCode
		}
		return &contributions.ContributionEvent{
			Type:          contributions.EventFailed,
			PaymentID:     probe.DepositID,
			FailureReason: reason,
			Raw:           payload,
		}, nil
	}
	return nil, nil
}

// Refund issues a full or partial refund on a completed PawaPay deposit.
// paymentID is the depositId (UUID) from CreatePayment.
// Pass amount=0 to refund the full original amount.
func (p *PawapayProvider) Refund(ctx context.Context, paymentID string, amount int64) error {
	// Fetch the deposit to resolve currency (needed for amount formatting).
	var deposit struct {
		Amount   string `json:"amount"`
		Currency string `json:"currency"`
	}
	if err := p.get(ctx, "/deposits/"+paymentID, &deposit); err != nil {
		return fmt.Errorf("pawapay refund: fetch deposit: %w", err)
	}

	refundAmount := deposit.Amount // full refund by default
	if amount > 0 {
		refundAmount = ppAmount(amount, deposit.Currency)
	}

	body := map[string]interface{}{
		"refundId":  uuid.New().String(),
		"depositId": paymentID,
		"amount":    refundAmount,
	}
	var result any
	if err := p.post(ctx, "/refunds", body, &result); err != nil {
		return fmt.Errorf("pawapay refund: %w", err)
	}
	return nil
}

// ── HTTP helpers ──────────────────────────────────────────────────────────────

func (p *PawapayProvider) post(ctx context.Context, path string, body, out any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+p.apiToken)
	return p.do(req, out)
}

func (p *PawapayProvider) get(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+p.apiToken)
	return p.do(req, out)
}

func (p *PawapayProvider) do(req *http.Request, out any) error {
	resp, err := p.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(body))
	}
	return json.Unmarshal(body, out)
}

// ── Amount formatting ─────────────────────────────────────────────────────────

// PawaPay takes amounts as decimal strings. Zero-decimal currencies (TZS, UGX,
// etc.) must have no decimal part at all: "10000", not "10000.00", or PawaPay
// rejects the deposit with INVALID_AMOUNT. Two-decimal currencies (ZMW, GHS,
// etc.) divide by 100.
var ppZeroDecimal = map[string]bool{
	"TZS": true, "UGX": true, "RWF": true,
	"XOF": true, "XAF": true, "GNF": true, "MGA": true,
}

func ppAmount(amount int64, currency string) string {
	if ppZeroDecimal[strings.ToUpper(currency)] {
		return strconv.FormatInt(amount, 10)
	}
	return fmt.Sprintf("%.2f", float64(amount)/100)
}

func ppStatus(s string) contributions.PaymentStatus {
	switch s {
	case "COMPLETED":
		return contributions.StatusCompleted
	case "FAILED", "EXPIRED", "TIMED_OUT":
		return contributions.StatusFailed
	default:
		return contributions.StatusPending
	}
}

func ppTruncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}

// ppCustomerMessage shapes free-form descriptions into what PawaPay v2
// accepts for the SMS receipt: alphanumeric and spaces only, 4-22 chars.
// Anything else ("PitchTZ booking PTZ-914579") gets its punctuation replaced
// with spaces rather than rejected at the provider.
func ppCustomerMessage(s string) string {
	cleaned := make([]rune, 0, len(s))
	lastSpace := false
	for _, r := range s {
		isAlnum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if isAlnum {
			cleaned = append(cleaned, r)
			lastSpace = false
			continue
		}
		if !lastSpace && len(cleaned) > 0 {
			cleaned = append(cleaned, ' ')
			lastSpace = true
		}
	}
	result := strings.TrimSpace(ppTruncate(strings.TrimSpace(string(cleaned)), 22))
	if len(result) < 4 {
		return ""
	}
	return result
}
