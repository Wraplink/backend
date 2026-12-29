package proxycredentials

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func verifyTunnelTickets(t *testing.T, s Store, node string, g Grant, ip string) {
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
	if _, err := s.DB.Exec(ctx, "UPDATE proxy_tunnel_tickets SET expires_at=clock_timestamp()-interval '100 milliseconds' WHERE tunnel_id=$1", next.TunnelID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.checkTicket(ctx, node, next.TunnelID, next.Ticket); err == nil {
		t.Fatal("expired ticket accepted")
	}
	if _, err := s.renewTicket(ctx, node, next.TunnelID, next.Ticket); err == nil {
		t.Fatal("session skew allowance extended an expired ticket")
	}
	if _, err := s.reserve(ctx, node, g.CredentialID, 1, uuid.New(), true, next.TunnelID, g.SubscriptionID, next.Ticket); err == nil {
		t.Fatal("expired ticket reserved bandwidth")
	}
	closing, err := s.issueTicket(ctx, node, g)
	if err != nil {
		t.Fatal(err)
	}
	reservation, err := s.reserve(ctx, node, g.CredentialID, 1, uuid.New(), true, closing.TunnelID, g.SubscriptionID, closing.Ticket)
	if err != nil {
		t.Fatal(err)
	}
	report := SessionReport{SessionID: closing.TunnelID, ReservationID: reservation.ID, ClientIP: ip, ConnectedAt: time.Now().UTC().Truncate(time.Microsecond), Closed: true}
	if err = s.ReportSession(ctx, node, report); err != nil {
		t.Fatal(err)
	}
	if _, err = s.checkTicket(ctx, node, closing.TunnelID, closing.Ticket); err == nil {
		t.Fatal("closed tunnel retained a usable ticket")
	}
	if err = s.Settle(ctx, node, reservation.ID, 0, 0); err != nil {
		t.Fatal(err)
	}

	for _, offset := range []time.Duration{
		-100 * time.Millisecond, -84655 * time.Microsecond, -80 * time.Millisecond,
		0, 80 * time.Millisecond, 84655 * time.Microsecond, 100 * time.Millisecond,
	} {
		t.Run("session-clock/"+offset.String(), func(t *testing.T) {
			verifySessionClock(t, s, node, g, offset, ip)
		})
	}
}

func verifySessionClock(t *testing.T, s Store, node string, g Grant, offset time.Duration, ip string) {
	ctx := t.Context()
	closing, err := s.issueTicket(ctx, node, g)
	if err != nil {
		t.Fatal(err)
	}
	reservation, err := s.reserve(ctx, node, g.CredentialID, 1, uuid.New(), true, closing.TunnelID, g.SubscriptionID, closing.Ticket)
	if err != nil {
		t.Fatal(err)
	}
	// A lagging edge can timestamp a new tunnel before the database
	// created its reservation. Ownership still comes from the bound ticket.
	var created time.Time
	if err := s.DB.QueryRow(ctx, "SELECT created_at FROM proxy_usage_reservations WHERE id=$1", reservation.ID).Scan(&created); err != nil {
		t.Fatal(err)
	}
	connected := time.Now().UTC().Truncate(time.Microsecond).Add(offset)
	if offset < 0 {
		connected = created.Add(offset)
	}
	report := SessionReport{SessionID: closing.TunnelID, ReservationID: reservation.ID, ClientIP: ip, ConnectedAt: connected}
	for _, closed := range []bool{false, false, true, true} {
		report.Closed = closed
		if err := s.ReportSession(ctx, node, report); err != nil {
			t.Fatalf("closed=%t: %v", closed, err)
		}
		if !closed {
			changed := report
			changed.ConnectedAt = connected.Add(time.Microsecond)
			if err := s.ReportSession(ctx, node, changed); err != errReportRejected {
				t.Fatalf("changed session identity: %v", err)
			}
		}
	}
	var ordered bool
	if err := s.DB.QueryRow(ctx, `SELECT connected_at=$3 AND last_activity_at>=connected_at
        AND disconnected_at>=connected_at AND state='disconnected'
        FROM network_sessions WHERE agent_id=$1 AND agent_session_id=$2`, node, closing.TunnelID.String(), connected).Scan(&ordered); err != nil || !ordered {
		t.Fatalf("stored timestamps inconsistent: %v", err)
	}
	if _, err = s.checkTicket(ctx, node, closing.TunnelID, closing.Ticket); err == nil {
		t.Fatal("closed tunnel retained a usable ticket")
	}
	if err = s.Settle(ctx, node, reservation.ID, 0, 0); err != nil {
		t.Fatal(err)
	}
}
