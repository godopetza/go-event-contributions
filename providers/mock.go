package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	contributions "github.com/godopetza/go-event-contributions"
)

// MockProvider is a deterministic in-memory provider for tests.
// Configure it to succeed, fail, or stay pending before calling CreatePayment.
//
//	mock := providers.NewMockProvider()
//	mock.WillSucceed()          // next CreatePayment completes immediately
//	mock.WillFail("insufficient funds")
//	mock.WillPend()             // stays pending until SimulateWebhook is called
type MockProvider struct {
	mu       sync.Mutex
	payments map[string]*contributions.ContributionPayment
	outcome  mockOutcome
	reason   string
}

type mockOutcome int

const (
	outcomeSuccess mockOutcome = iota
	outcomeFail
	outcomePend
)

func NewMockProvider() *MockProvider {
	return &MockProvider{
		payments: make(map[string]*contributions.ContributionPayment),
	}
}

func (m *MockProvider) WillSucceed()                { m.mu.Lock(); m.outcome = outcomeSuccess; m.mu.Unlock() }
func (m *MockProvider) WillFail(reason string)      { m.mu.Lock(); m.outcome = outcomeFail; m.reason = reason; m.mu.Unlock() }
func (m *MockProvider) WillPend()                   { m.mu.Lock(); m.outcome = outcomePend; m.mu.Unlock() }

func (m *MockProvider) CreatePayment(_ context.Context, req contributions.ContributionRequest) (*contributions.ContributionPayment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	id := fmt.Sprintf("mock_%s_%d", req.Reference, time.Now().UnixNano())
	status := contributions.StatusPending
	switch m.outcome {
	case outcomeSuccess:
		status = contributions.StatusCompleted
	case outcomeFail:
		status = contributions.StatusFailed
	}

	p := &contributions.ContributionPayment{
		ID:          id,
		Reference:   req.Reference,
		Status:      status,
		Amount:      req.Amount,
		Currency:    req.Currency,
		CheckoutURL: "https://mock.pay/" + id,
		ProviderRef: "mock_tx_" + req.Reference,
	}
	m.payments[id] = p
	return p, nil
}

func (m *MockProvider) CheckStatus(_ context.Context, paymentID string) (*contributions.ContributionPayment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.payments[paymentID]
	if !ok {
		return nil, fmt.Errorf("mock: payment %s not found", paymentID)
	}
	return p, nil
}

// SimulateWebhook transitions a pending payment to completed or failed and
// returns the raw webhook bytes you would pass to VerifyWebhook.
func (m *MockProvider) SimulateWebhook(paymentID string, eventType contributions.EventType) ([]byte, error) {
	m.mu.Lock()
	p, ok := m.payments[paymentID]
	if !ok {
		m.mu.Unlock()
		return nil, fmt.Errorf("mock: payment %s not found", paymentID)
	}
	switch eventType {
	case contributions.EventCompleted:
		p.Status = contributions.StatusCompleted
	case contributions.EventFailed:
		p.Status = contributions.StatusFailed
	case contributions.EventRefunded:
		p.Status = contributions.StatusRefunded
	}
	m.mu.Unlock()

	payload, _ := json.Marshal(map[string]interface{}{
		"type":       eventType,
		"payment_id": paymentID,
		"reference":  p.Reference,
		"amount":     p.Amount,
		"currency":   p.Currency,
	})
	return payload, nil
}

// VerifyWebhook accepts payloads produced by SimulateWebhook.
// signature is ignored in the mock.
func (m *MockProvider) VerifyWebhook(_ context.Context, payload []byte, _ string) (*contributions.ContributionEvent, error) {
	var raw struct {
		Type      contributions.EventType `json:"type"`
		PaymentID string                  `json:"payment_id"`
		Reference string                  `json:"reference"`
		Amount    int64                   `json:"amount"`
		Currency  string                  `json:"currency"`
	}
	if err := json.Unmarshal(payload, &raw); err != nil {
		return nil, fmt.Errorf("mock: invalid payload: %w", err)
	}
	return &contributions.ContributionEvent{
		Type:      raw.Type,
		PaymentID: raw.PaymentID,
		Reference: raw.Reference,
		Amount:    raw.Amount,
		Currency:  raw.Currency,
		Raw:       payload,
	}, nil
}

func (m *MockProvider) Refund(_ context.Context, paymentID string, amount int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.payments[paymentID]
	if !ok {
		return fmt.Errorf("mock: payment %s not found", paymentID)
	}
	p.Status = contributions.StatusRefunded
	_ = amount
	return nil
}
