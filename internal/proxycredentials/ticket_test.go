package proxycredentials

import (
	"testing"
	"time"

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
	closing, err := s.issueTicket(ctx, node, g)
	if err != nil {
		t.Fatal(err)
	}
	reservation, err := s.reserve(ctx, node, g.CredentialID, 1, uuid.New(), true, closing.TunnelID, g.SubscriptionID, closing.Ticket)
	if err != nil {
		t.Fatal(err)
	}
	report := SessionReport{SessionID: closing.TunnelID, ReservationID: reservation.ID, ClientIP: "192.0.2.9", ConnectedAt: time.Now().UTC().Truncate(time.Microsecond), Closed: true}
	if err = s.ReportSession(ctx, node, report); err != nil {
		t.Fatal(err)
	}
	if _, err = s.checkTicket(ctx, node, closing.TunnelID, closing.Ticket); err == nil {
		t.Fatal("closed tunnel retained a usable ticket")
	}
	if err = s.Settle(ctx, node, reservation.ID, 0, 0); err != nil {
		t.Fatal(err)
	}
}
