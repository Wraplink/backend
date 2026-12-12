package networkentitlement

import (
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestSlidingInactivityPostgres(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires migrated PostgreSQL")
	}
	ctx := t.Context()
	db, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx)
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	check := func(activity, now time.Time, want bool) {
		t.Helper()
		var live bool
		if err := tx.QueryRow(ctx, "SELECT network_live($1,$2)", activity, now).Scan(&live); err != nil || live != want {
			t.Fatalf("idle %s live=%t want=%t err=%v", now.Sub(activity), live, want, err)
		}
	}
	last := start
	for minute := 1; minute <= 24*60; minute++ {
		now := start.Add(time.Duration(minute) * time.Minute)
		check(last, now, true)
		if minute%119 == 0 {
			last = now
		}
	}
	check(start, start.Add(119*time.Minute), true)
	check(start, start.Add(120*time.Minute), false)
	check(last, last.Add(120*time.Minute), false)
	if _, err = tx.Exec(ctx, "UPDATE connection_lifecycle SET minutes=30"); err != nil {
		t.Fatal(err)
	}
	check(start, start.Add(30*time.Minute+100*time.Millisecond), false)
	if _, err = tx.Exec(ctx, "UPDATE connection_lifecycle SET enabled=false"); err != nil {
		t.Fatal(err)
	}
	check(start, start.Add(48*time.Hour), true)
}
