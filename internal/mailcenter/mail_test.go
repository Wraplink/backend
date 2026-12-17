package mailcenter

import (
	"backend/internal/email"
	"backend/internal/requestcontext"
	"bytes"
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestCompose(t *testing.T) {
	l := login{address: "one@example.test"}
	q := Request{To: "user@example.test", Bcc: "hidden@example.test", Body: "sample"}
	b, to, e := build(l, q, false, "")
	if e != nil || len(to) != 2 || bytes.Contains(b, []byte(q.Bcc)) {
		t.Fatal("Bcc exposure or delivery error")
	}
	q.Subject = "hello\r\nFrom: someone"
	if _, _, e = build(l, q, false, ""); e == nil {
		t.Fatal("injection")
	}
	if strings.Contains(safeHTML.Sanitize(`<img src="https://example.test"><script>alert(1)</script><p onclick="bad()">ok</p>`), "=") {
		t.Fatal("tracking markup")
	}
}
func TestLocalDelivery(t *testing.T) {
	url := os.Getenv("MAIL_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("isolated stack only")
	}
	actor := uuid.New()
	ctx := requestcontext.WithUserID(context.Background(), actor)
	db, e := pgxpool.New(ctx, url)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	h := New(db)
	if h == nil {
		t.Fatal("missing mail settings")
	}
	prefix := actor.String()[:8]
	if _, e = db.Exec(ctx, "INSERT INTO users(id,email,full_name,last_login_ip,account_status) VALUES($1,$2,'test','127.0.0.1','active')", actor, prefix+"@example.test"); e != nil {
		t.Fatal(e)
	}
	defer db.Exec(ctx, "DELETE FROM users WHERE id=$1", actor)
	call := func(fn func(http.ResponseWriter, *http.Request), in, out any, code int) {
		t.Helper()
		data, _ := json.Marshal(in)
		r := httptest.NewRequest("POST", "/", bytes.NewReader(data)).WithContext(ctx)
		w := httptest.NewRecorder()
		fn(w, r)
		if w.Code != code {
			t.Fatalf("got %d want %d", w.Code, code)
		}
		if out != nil {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, e = db.Exec(ctx, "INSERT INTO admin_section_permissions(user_id,permission) VALUES($1,'mail_center')", actor); e != nil {
		t.Fatal(e)
	}
	var matches []struct {
		ID          uuid.UUID
		Name, Email string
	}
	call(h.administrators, map[string]string{"search": prefix}, &matches, 200)
	if len(matches) != 1 || matches[0].ID != actor || matches[0].Name != "test" {
		t.Fatal("administrator lookup")
	}
	var ids []string
	for _, suffix := range []string{"@example.test", "@second.test"} {
		var result map[string]string
		call(h.save, map[string]any{"address": prefix + suffix, "enabled": true, "quota": 5000000, "grants": []any{map[string]any{"user": actor, "send": true}}}, &result, 200)
		ids = append(ids, result["id"])
	}
	reader := uuid.New()
	if _, e = db.Exec(ctx, "INSERT INTO users(id,email,full_name,last_login_ip,account_status) VALUES($1,$2,'reader','127.0.0.1','active')", reader, reader.String()+"@example.test"); e != nil {
		t.Fatal(e)
	}
	defer db.Exec(ctx, "DELETE FROM users WHERE id=$1", reader)
	edit := map[string]any{"id": ids[0], "address": prefix + "@example.test", "enabled": true, "quota": 5000000, "signature": "سلام", "aliases": []string{prefix + "-help@example.test"}, "grants": []any{map[string]any{"user": actor, "send": true}, map[string]any{"user": reader, "send": false}}}
	call(h.save, edit, nil, 400)
	if _, e = db.Exec(ctx, "INSERT INTO admin_section_permissions(user_id,permission) VALUES($1,'mail_center')", reader); e != nil {
		t.Fatal(e)
	}
	var before, after []byte
	if e = db.QueryRow(ctx, "SELECT secret FROM mail_accounts WHERE id=$1", ids[0]).Scan(&before); e != nil {
		t.Fatal(e)
	}
	call(h.save, edit, nil, 200)
	if e = db.QueryRow(ctx, "SELECT secret FROM mail_accounts WHERE id=$1", ids[0]).Scan(&after); e != nil || !bytes.Equal(before, after) {
		t.Fatal("credential changed")
	}
	call(h.save, map[string]any{"address": prefix + "@example.test", "quota": 100}, nil, 400)
	call(h.save, map[string]any{"address": prefix + "-help@example.test", "quota": 100}, nil, 400)
	var managed []account
	call(h.list(true), nil, &managed, 200)
	var retained bool
	for _, m := range managed {
		if m.ID == ids[0] {
			retained = len(m.Grants) == 2 && len(m.Aliases) == 1 && m.Signature == "سلام" && m.Quota == 5000000
		}
	}
	if !retained {
		t.Fatal("incomplete edit")
	}
	original := ctx
	ctx = requestcontext.WithUserID(ctx, reader)
	var readable []struct {
		ID      string
		CanSend bool
	}
	call(h.list(false), nil, &readable, 200)
	if len(readable) != 1 || readable[0].ID != ids[0] || readable[0].CanSend {
		t.Fatal("reader access")
	}
	call(h.operation("send"), Request{Ref: Ref{Account: ids[0]}, RequestID: uuid.NewString(), To: prefix + "@second.test", Body: "denied"}, nil, 403)
	ctx = original
	q := Request{Ref: Ref{Account: ids[0]}, Subject: "Receipt", To: prefix + "@second.test", Body: "Hello", RequestID: uuid.NewString(), Files: []File{{"sample.txt", []byte("file")}}}
	var status map[string]string
	call(h.operation("draft"), q, &status, 200)
	for range 2 {
		call(h.operation("send"), q, &status, 200)
		if status["status"] != "accepted" {
			t.Fatal(status)
		}
	}
	var list struct{ Messages []Message }
	for range 10 {
		call(h.operation("messages"), Request{Ref: Ref{Folder: "INBOX"}}, &list, 200)
		if len(list.Messages) > 0 {
			break
		}
		time.Sleep(time.Second)
	}
	if len(list.Messages) != 1 || list.Messages[0].Account != ids[1] {
		t.Fatal("delivery or deduplication")
	}
	var summary struct {
		Count   int
		Version string
		Latest  *time.Time
	}
	call(h.unread, nil, &summary, 200)
	if summary.Count != 1 || summary.Latest == nil || summary.Version == "" {
		t.Fatalf("unexpected inbox status %+v", summary)
	}
	var unread struct{ Messages []Message }
	call(h.operation("messages"), Request{Ref: Ref{Folder: "INBOX"}, Unread: true}, &unread, 200)
	if len(unread.Messages) != 1 || unread.Messages[0].Account != ids[1] {
		t.Fatal("dashboard lookup changed unread state")
	}
	ctx = requestcontext.WithUserID(ctx, reader)
	call(h.unread, nil, &summary, 200)
	if summary.Count != 0 || summary.Latest != nil {
		t.Fatal("summary exposed unrelated mailbox")
	}
	ctx = original
	var msg Message
	call(h.operation("read"), list.Messages[0].Ref, &msg, 200)
	if len(msg.Files) != 1 || string(msg.Files[0].Data) != "file" {
		t.Fatal("attachment")
	}
	q.Reply = &msg.Ref
	q.To = prefix + "@example.test"
	q.RequestID = uuid.NewString()
	call(h.operation("send"), q, &status, 200)
	if status["status"] != "accepted" {
		t.Fatal(status)
	}
	for _, f := range []string{"Sent", "Drafts"} {
		call(h.operation("messages"), Request{Ref: Ref{Account: ids[0], Folder: f}, Query: "Receipt"}, &list, 200)
		if len(list.Messages) != 1 {
			t.Fatal(f)
		}
	}

	var usage map[string]map[string]uint64
	call(h.usage, nil, &usage, 200)
	if len(usage) != 2 {
		t.Fatal("quota information unavailable")
	}
	call(h.operation("messages"), Request{Ref: Ref{Account: ids[1], Folder: "Sent"}}, &list, 200)
	if len(list.Messages) != 1 || list.Messages[0].From != prefix+"@second.test" {
		t.Fatal("wrong reply sender")
	}
	call(h.operation("action"), Request{Ref: msg.Ref, Action: "Archive"}, nil, 200)
	call(h.operation("messages"), Request{Ref: Ref{Account: ids[1], Folder: "Archive"}}, &list, 200)
	if len(list.Messages) != 1 {
		t.Fatal("archive")
	}
	call(h.operation("action"), Request{Ref: list.Messages[0].Ref, Action: "INBOX"}, nil, 200)
	call(h.operation("messages"), Request{Ref: Ref{Account: ids[1], Folder: "INBOX"}, Page: 1}, &list, 200)
	if len(list.Messages) != 0 {
		t.Fatal("pagination")
	}
	call(h.operation("messages"), Request{Ref: Ref{Account: ids[1], Folder: "INBOX"}}, &list, 200)
	call(h.operation("action"), Request{Ref: list.Messages[0].Ref, Action: "Trash"}, nil, 200)
	call(h.operation("messages"), Request{Ref: Ref{Account: ids[1], Folder: "Trash"}}, &list, 200)
	call(h.operation("purge"), Request{Ref: list.Messages[0].Ref}, nil, 400)
	call(h.operation("purge"), Request{Ref: list.Messages[0].Ref, Confirm: true}, nil, 200)
	if _, e = db.Exec(ctx, "UPDATE mail_grants SET can_send=false WHERE user_id=$1", actor); e != nil {
		t.Fatal(e)
	}
	call(h.operation("send"), q, nil, 403)

	// Revocation and retirement must have no bearing on the legacy SMTP client.
	if _, e = db.Exec(ctx, "UPDATE mail_accounts SET enabled=false,deleted_at=now() WHERE id=$1", ids[1]); e != nil {
		t.Fatal(e)
	}
	relay, err := email.NewSMTPSender(email.SMTPConfig{Host: "mail", Port: 25, From: "no-reply@example.test", FrontendURL: "https://example.test", AllowPlaintextInternal: true})
	if err != nil {
		t.Fatal(err)
	}
	dest := prefix + "@example.test"
	if err = relay.SendVerificationEmail(ctx, email.VerificationEmail{To: dest, Token: "fixture"}); err != nil {
		t.Fatal(err)
	}
	if err = relay.SendPasswordResetEmail(ctx, email.PasswordResetEmail{To: dest, Token: "fixture"}); err != nil {
		t.Fatal(err)
	}
	for _, subject := range []string{"Subscription expiration", "Bandwidth usage", "Administrative notification"} {
		if err = relay.SendNotification(ctx, dest, subject, "fixture"); err != nil {
			t.Fatal(err)
		}
	}
	for range 10 {
		call(h.operation("messages"), Request{Ref: Ref{Account: ids[0], Folder: "INBOX"}}, &list, 200)
		if len(list.Messages) >= 6 {
			break
		}
		time.Sleep(time.Second)
	}
	if len(list.Messages) != 6 {
		t.Fatalf("expected reply and five transactional messages, got %d", len(list.Messages))
	}
	ctx = requestcontext.WithUserID(ctx, uuid.New())
	call(h.operation("read"), msg.Ref, nil, 403)
	call(h.operation("send"), q, nil, 403)
}
