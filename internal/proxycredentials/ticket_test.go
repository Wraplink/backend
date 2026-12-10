package proxycredentials

import (
	"testing"

	"github.com/google/uuid"
)

func TestTunnelTicketBindsNodeAndSigningKey(t *testing.T) {
	handler := Handler{TicketKey: "test-signing-key"}
	id := uuid.New()
	ticket := handler.ticket("proxy-test", id)
	actual, err := handler.ticketCredential("proxy-test", ticket)
	if err != nil || actual != id {
		t.Fatalf("ticket resolved to %s: %v", actual, err)
	}
	if _, err := handler.ticketCredential("proxy-other", ticket); err == nil {
		t.Fatal("ticket accepted on another node")
	}
	handler.TicketKey = "rotated-key"
	if _, err := handler.ticketCredential("proxy-test", ticket); err == nil {
		t.Fatal("ticket accepted after signing key rotation")
	}
}
