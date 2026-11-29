package providers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	contributions "github.com/godopetza/go-event-contributions"
)

func TestPawapayRejectedDepositIsAnError(t *testing.T) {
	reply := `{"depositId":"x","status":"REJECTED","failureReason":{"failureCode":"INVALID_PHONE_NUMBER","failureMessage":"bad number"}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(reply)) }))
	defer srv.Close()
	p := NewPawapayProvider("t", false)
	p.baseURL = srv.URL
	req := contributions.ContributionRequest{Amount: 1000, Currency: "TZS", Reference: "r", Metadata: map[string]string{"phone": "255677376942", "correspondent": "TIGO_TZA"}}
	_, err := p.CreatePayment(context.Background(), req)
	if err == nil || !strings.Contains(err.Error(), "INVALID_PHONE_NUMBER: bad number") {
		t.Fatalf("err = %v, want the rejection reason", err)
	}
	reply = `{"depositId":"x","status":"ACCEPTED"}`
	if _, err := p.CreatePayment(context.Background(), req); err != nil {
		t.Fatalf("accepted deposit failed: %v", err)
	}
}
