package proxycredentials

import (
	"testing"

	"github.com/google/uuid"
)

func verifyTunnelTickets(t *testing.T, s Store, node string, g Grant) {
	t.Helper()
	ctx := t.Context()
	ticket, err := s.issueTicket(ctx, node, g)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.checkTicket(ctx, node, ticket.TunnelID, ticket.Ticket); err != nil {
		t.Fatal(err)
	}
	if _, err := s.checkTicket(ctx, "other-node", ticket.TunnelID, ticket.Ticket); err == nil {
		t.Fatal("ticket accepted by another node")
	}
	if _, err := s.checkTicket(ctx, node, uuid.New(), ticket.Ticket); err == nil {
		t.Fatal("ticket accepted by another tunnel")
	}
	next, err := s.renewTicket(ctx, node, ticket.TunnelID, ticket.Ticket)
	if err != nil || next.TunnelID != ticket.TunnelID || next.Ticket == ticket.Ticket {
		t.Fatalf("rotation failed: %v", err)
	}
	if _, err := s.renewTicket(ctx, node, ticket.TunnelID, ticket.Ticket); err == nil {
		t.Fatal("renewal replay accepted")
	}
	if _, err := s.checkTicket(ctx, node, ticket.TunnelID, ticket.Ticket); err == nil {
		t.Fatal("rotated secret accepted")
	}
	if _, err := s.DB.Exec(ctx, "UPDATE proxy_tunnel_tickets SET expires_at=now() WHERE tunnel_id=$1", next.TunnelID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.checkTicket(ctx, node, next.TunnelID, next.Ticket); err == nil {
		t.Fatal("expired ticket accepted")
	}
}
