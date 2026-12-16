package mailcenter

import (
	"backend/internal/requestcontext"
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	"github.com/google/uuid"
	"html"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"os"
	"strconv"
	"strings"
	"time"
)

func build(l login, q Request, draft bool, parent string) ([]byte, []string, error) {
	var b bytes.Buffer
	var recipients []string
	if strings.ContainsAny(q.Subject+q.To+q.Cc+q.Bcc+parent+l.name, "\r\n\x00") || len(q.Subject) > 400 {
		return nil, nil, invalid
	}
	fmt.Fprintf(&b, "From: %s\r\nDate: %s\r\nMessage-ID: <%s@%s>\r\nSubject: %s\r\n", (&mail.Address{Name: l.name, Address: l.address}).String(), time.Now().Format(time.RFC1123Z), uuid.New(), strings.Split(l.address, "@")[1], mime.QEncoding.Encode("utf-8", q.Subject))
	if parent != "" {
		fmt.Fprintf(&b, "In-Reply-To: %s\r\nReferences: %s\r\n", parent, parent)
	}
	for _, field := range []struct{ name, value string }{{"To", q.To}, {"Cc", q.Cc}, {"Bcc", q.Bcc}} {
		if field.value == "" {
			continue
		}
		list, e := mail.ParseAddressList(field.value)
		if e != nil {
			return nil, nil, e
		}
		var names []string
		for _, a := range list {
			recipients = append(recipients, a.Address)
			names = append(names, a.String())
		}
		if field.name != "Bcc" || draft {
			fmt.Fprintf(&b, "%s: %s\r\n", field.name, strings.Join(names, ", "))
		}
	}
	if len(recipients) > 50 || (!draft && len(recipients) == 0) || len(q.Files) > 15 {
		return nil, nil, invalid
	}
	mw := multipart.NewWriter(&b)
	fmt.Fprintf(&b, "MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=%q\r\n\r\n", mw.Boundary())
	part := func(typ, disposition string, data []byte) error {
		headers := textproto.MIMEHeader{"Content-Type": {typ}, "Content-Transfer-Encoding": {"base64"}}
		if disposition != "" {
			headers.Set("Content-Disposition", disposition)
		}
		w, e := mw.CreatePart(headers)
		if e != nil {
			return e
		}
		for len(data) > 0 {
			n := min(57, len(data))
			fmt.Fprintf(w, "%s\r\n", base64.StdEncoding.EncodeToString(data[:n]))
			data = data[n:]
		}
		return nil
	}
	typ := "text/plain; charset=utf-8"
	body := q.Body
	if q.Rich {
		typ = "text/html; charset=utf-8"
		body = safeHTML.Sanitize(body)
	}
	if !draft && l.signature != "" {
		if q.Rich {
			body += "<p>" + html.EscapeString(l.signature) + "</p>"
		} else {
			body += "\r\n-- \r\n" + l.signature
		}
	}
	if e := part(typ, "", []byte(body)); e != nil {
		return nil, nil, e
	}
	limit, err := strconv.Atoi(os.Getenv("MAIL_ATTACHMENT_BYTES"))
	if err != nil || limit <= 0 || limit > 6<<20 {
		limit = 6 << 20
	}
	for _, f := range q.Files {
		limit -= len(f.Data)
		if limit < 0 {
			return nil, nil, invalid
		}
		if f.Name == "" || len(f.Name) > 220 || strings.ContainsAny(f.Name, "/\\\r\n\x00") || len(f.Data) > 8<<20 {
			return nil, nil, invalid
		}
		if e := part("application/octet-stream", mime.FormatMediaType("attachment", map[string]string{"filename": f.Name}), f.Data); e != nil {
			return nil, nil, e
		}
	}
	if mw.Close() != nil || b.Len() > 9<<20 {
		return nil, nil, invalid
	}
	return b.Bytes(), recipients, nil
}
func (h *Handler) submit(ctx context.Context, l login, data []byte, to []string) error {
	conn, e := (&net.Dialer{Timeout: 6 * time.Second}).DialContext(ctx, "tcp", "mail:587")
	if e != nil {
		return e
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(30 * time.Second))
	c, e := smtp.NewClient(conn, h.host)
	if e != nil {
		return e
	}
	defer c.Close()
	if e = c.StartTLS(h.tlsConfig()); e != nil {
		return e
	}
	if e = c.Auth(smtp.PlainAuth("", l.address, l.pw, h.host)); e != nil {
		return e
	}
	if e = c.Mail(l.address); e != nil {
		return e
	}
	for _, a := range to {
		if e = c.Rcpt(a); e != nil {
			return e
		}
	}
	w, e := c.Data()
	if e != nil {
		return e
	}
	if _, e = w.Write(data); e != nil {
		return e
	}
	return w.Close()
}
func (h *Handler) send(ctx context.Context, c *client.Client, l login, q Request, draft bool) (string, error) {
	parent := ""
	if q.Reply != nil {
		set, e := selectRef(c, *q.Reply)
		if e != nil {
			return "", e
		}
		orig, e := fetchOne(c, l, *q.Reply, set)
		if e != nil {
			return "", e
		}
		parent = orig.MessageID
	}
	data, to, e := build(l, q, draft, parent)
	if e != nil {
		return "", e
	}
	if draft {
		return "draft", c.Append("Drafts", []string{imap.DraftFlag}, time.Now(), bytes.NewReader(data))
	}
	actor, _ := requestcontext.UserID(ctx)
	id, e := uuid.Parse(q.RequestID)
	if e != nil || id == uuid.Nil {
		return "", invalid
	}
	tx, e := h.db.Begin(ctx)
	if e != nil {
		return "", e
	}
	defer tx.Rollback(ctx)
	if _, e = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext($1))", actor.String()); e != nil {
		return "", e
	}
	tag, e := tx.Exec(ctx, `INSERT INTO mail_sends(actor,request_id,account_id) SELECT $1,$2,$3 WHERE
 (SELECT count(*) FROM mail_sends WHERE actor=$1 AND created_at>now()-interval '1 minute')<10 ON CONFLICT DO NOTHING`, actor, id, l.id)
	if e != nil {
		return "", e
	}
	if tag.RowsAffected() == 0 {
		var status string
		e = tx.QueryRow(ctx, "SELECT status FROM mail_sends WHERE actor=$1 AND request_id=$2 AND account_id=$3", actor, id, l.id).Scan(&status)
		return status, e
	}
	if e = tx.Commit(ctx); e != nil {
		return "", e
	}
	status := "uncertain"
	if e = h.submit(ctx, l, data, to); e == nil {
		status = "accepted"
		if c.Append("Sent", []string{imap.SeenFlag}, time.Now(), bytes.NewReader(data)) != nil {
			status = "accepted_without_copy"
		}
	}
	_, err := h.db.Exec(ctx, "UPDATE mail_sends SET status=$3 WHERE actor=$1 AND request_id=$2", actor, id, status)
	return status, err
}
