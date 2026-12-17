package mailcenter

import (
	"backend/internal/requestcontext"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"github.com/emersion/go-imap"
	quota "github.com/emersion/go-imap-quota"
	"github.com/emersion/go-imap/client"
	_ "github.com/emersion/go-message/charset"
	"github.com/emersion/go-message/mail"
	"github.com/microcosm-cc/bluemonday"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"
)

const pageSize = 25

var invalid = errors.New("invalid operation")

type Ref struct {
	Account, Folder string
	Validity, UID   uint32
}
type File struct {
	Name string
	Data []byte
}
type Request struct {
	Confirm bool
	Unread  bool
	Ref
	Query, Action, To, Cc, Bcc, Body, Subject, RequestID, Since, Before string
	Reply                                                               *Ref
	Files                                                               []File
	Page                                                                int
	Rich                                                                bool
}
type Message struct {
	Ref
	Address, From, To, Cc, Bcc, Subject, Body, HTML, MessageID, Thread string
	Date                                                               time.Time
	Seen, Starred, Important                                           bool
	Files                                                              []File
}
type login struct{ id, address, name, signature, pw string }

func (h *Handler) authorized(ctx context.Context, id string, send bool) ([]login, error) {
	actor, _ := requestcontext.UserID(ctx)
	rows, e := h.db.Query(ctx, `SELECT a.id::text,a.address,a.display_name,a.signature,a.secret FROM mail_accounts a JOIN mail_directory d USING(id) JOIN mail_grants g ON g.account_id=a.id WHERE g.user_id=$1 AND ($2='' OR a.id::text=$2) AND (NOT $3 OR can_send) ORDER BY a.id`, actor, id, send)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []login
	for rows.Next() {
		var l login
		var sealed []byte
		if e = rows.Scan(&l.id, &l.address, &l.name, &l.signature, &sealed); e != nil {
			return nil, e
		}
		n := h.key.NonceSize()
		if len(sealed) <= n {
			return nil, invalid
		}
		plain, err := h.key.Open(nil, sealed[:n], sealed[n:], []byte(l.address))
		if err != nil {
			return nil, err
		}
		l.pw = string(plain)
		out = append(out, l)
	}
	return out, rows.Err()
}
func (h *Handler) tlsConfig() *tls.Config {
	return &tls.Config{ServerName: h.host, MinVersion: tls.VersionTLS12}
}
func (h *Handler) connect(l login) (*client.Client, error) {
	c, e := client.DialWithDialerTLS(&net.Dialer{Timeout: 6 * time.Second}, "dovecot:993", h.tlsConfig())
	if e != nil {
		return nil, e
	}
	c.Timeout = 45 * time.Second
	if e = c.Login(l.address, l.pw); e != nil {
		c.Terminate()
		return nil, e
	}
	return c, nil
}
func folder(s string) bool {
	switch s {
	case "INBOX", "Sent", "Archive", "Drafts", "Spam", "Trash":
		return true
	}
	return false
}
func (h *Handler) operation(op string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var q Request
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 14<<20)).Decode(&q) != nil || q.Page < 0 || q.Page > 500 || len(q.Query) > 256 {
			fail(w)
			return
		}
		ctx := r.Context()
		actor, _ := requestcontext.UserID(ctx)
		sending := op == "send" || op == "draft"
		if q.Reply != nil && sending {
			q.Account = q.Reply.Account
		}
		if (op != "messages" && q.Account == "") || (!sending && !folder(q.Folder)) {
			fail(w)
			return
		}
		logins, e := h.authorized(ctx, q.Account, sending)
		if e != nil {
			fail(w)
			return
		}
		if len(logins) == 0 && q.Account != "" {
			http.Error(w, "forbidden", 403)
			return
		}
		if op == "messages" {
			out := []Message{}
			unread := map[string]uint32{}
			for _, l := range logins {
				items, count, err := h.messages(l, q)
				if err != nil {
					fail(w)
					return
				}
				out = append(out, items...)
				unread[l.id] = count
			}
			sort.SliceStable(out, func(i, j int) bool {
				if out[i].Date.Equal(out[j].Date) {
					if out[i].Account == out[j].Account {
						return out[i].UID > out[j].UID
					}
					return out[i].Account < out[j].Account
				}
				return out[i].Date.After(out[j].Date)
			})
			start := min(len(out), q.Page*pageSize)
			end := min(len(out), start+pageSize)
			respond(w, map[string]any{"messages": out[start:end], "more": len(out) > end, "unread": unread})
			return
		}
		l := logins[0]
		if _, e = h.db.Exec(ctx, "INSERT INTO mail_audit(actor,account_id,action) VALUES($1,$2,$3)", actor, l.id, op); e != nil {
			fail(w)
			return
		}
		c, e := h.connect(l)
		if e != nil {
			fail(w)
			return
		}
		defer c.Logout()
		if sending {
			status, err := h.send(ctx, c, l, q, op == "draft")
			if err != nil {
				fail(w)
				return
			}
			respond(w, map[string]string{"status": status})
			return
		}
		set, e := selectRef(c, q.Ref)
		if e != nil {
			fail(w)
			return
		}
		if op == "read" {
			m, err := fetchOne(c, l, q.Ref, set)
			if err != nil {
				fail(w)
				return
			}
			respond(w, m)
			return
		}
		if op == "purge" {
			if !q.Confirm || q.Folder != "Trash" || purge(c, set) != nil {
				fail(w)
				return
			}
			respond(w, true)
			return
		}
		if e = act(c, set, q.Action); e != nil {
			fail(w)
			return
		}
		respond(w, true)
	}
}
func selectRef(c *client.Client, r Ref) (*imap.SeqSet, error) {
	if !folder(r.Folder) || r.UID == 0 {
		return nil, invalid
	}
	s, e := c.Select(r.Folder, false)
	if e != nil || s.UidValidity != r.Validity {
		return nil, invalid
	}
	set := new(imap.SeqSet)
	set.AddNum(r.UID)
	return set, nil
}
func act(c *client.Client, set *imap.SeqSet, a string) error {
	if folder(a) {
		ok, e := c.Support("MOVE")
		if !ok || e != nil {
			return invalid
		}
		return c.UidMove(set, a)
	}
	flag := map[string]string{"read": imap.SeenFlag, "unread": imap.SeenFlag, "star": imap.FlaggedFlag, "unstar": imap.FlaggedFlag, "important": "$Important", "normal": "$Important"}[a]
	if flag == "" {
		return invalid
	}
	var op imap.FlagsOp = imap.AddFlags
	if a == "unread" || a == "unstar" || a == "normal" {
		op = imap.RemoveFlags
	}
	return c.UidStore(set, imap.FormatFlagsOp(op, true), []interface{}{flag}, nil)
}
func addresses(list []*imap.Address) string {
	var out []string
	for _, a := range list {
		out = append(out, a.Address())
	}
	return strings.Join(out, ", ")
}
func summary(l login, r Ref, m *imap.Message) Message {
	r.UID = m.Uid
	v := m.Envelope
	x := Message{Ref: r, Address: l.address, From: addresses(v.From), To: addresses(v.To), Cc: addresses(v.Cc), Subject: v.Subject, Date: m.InternalDate, Thread: v.InReplyTo, MessageID: v.MessageId}
	if r.Folder == "Drafts" {
		x.Bcc = addresses(v.Bcc)
	}
	if x.Thread == "" {
		x.Thread = x.MessageID
	}
	for _, f := range m.Flags {
		switch f {
		case imap.SeenFlag:
			x.Seen = true
		case imap.FlaggedFlag:
			x.Starred = true
		case "$Important":
			x.Important = true
		}
	}
	return x
}
func (h *Handler) messages(l login, q Request) ([]Message, uint32, error) {
	c, e := h.connect(l)
	if e != nil {
		return nil, 0, e
	}
	defer c.Logout()
	status, e := c.Status(q.Folder, []imap.StatusItem{imap.StatusUnseen})
	if e != nil {
		return nil, 0, e
	}
	box, e := c.Select(q.Folder, true)
	if e != nil {
		return nil, 0, e
	}
	criteria := imap.NewSearchCriteria()
	if q.Unread {
		criteria.WithoutFlags = []string{imap.SeenFlag}
	}
	if q.Query != "" {
		criteria.Text = []string{q.Query}
	}
	if q.Since != "" {
		criteria.Since, e = time.Parse("2006-01-02", q.Since)
		if e != nil {
			return nil, 0, e
		}
	}
	if q.Before != "" {
		criteria.Before, e = time.Parse("2006-01-02", q.Before)
		if e != nil {
			return nil, 0, e
		}
	}
	limit := (q.Page+1)*pageSize + 1
	set := new(imap.SeqSet)
	fetch := c.UidFetch
	if !q.Unread && q.Query == "" && q.Since == "" && q.Before == "" {
		if box.Messages == 0 {
			return nil, status.Unseen, nil
		}
		set.AddRange(uint32(max(1, int(box.Messages)-limit+1)), box.Messages)
		fetch = c.Fetch
	} else {
		ids, err := c.UidSearch(criteria)
		if err != nil || len(ids) == 0 {
			return nil, status.Unseen, err
		}
		set.AddNum(ids[max(0, len(ids)-limit):]...)
	}
	ch := make(chan *imap.Message, 32)
	done := make(chan error, 1)
	go func() {
		done <- fetch(set, []imap.FetchItem{imap.FetchUid, imap.FetchEnvelope, imap.FetchInternalDate, imap.FetchFlags}, ch)
	}()
	var out []Message
	for m := range ch {
		out = append(out, summary(l, Ref{Account: l.id, Folder: q.Folder, Validity: box.UidValidity}, m))
	}
	return out, status.Unseen, <-done
}

var safeHTML = bluemonday.NewPolicy().AllowElements("p", "div", "span", "br", "b", "strong", "em", "i", "u", "blockquote", "ul", "ol", "li", "pre", "code", "table", "tbody", "tr", "th", "td", "h1", "h2", "h3")

func fetchOne(c *client.Client, l login, r Ref, set *imap.SeqSet) (Message, error) {
	section := &imap.BodySectionName{Peek: true, Partial: []int{0, 12 << 20}}
	ch := make(chan *imap.Message, 1)
	var x Message
	if e := c.UidFetch(set, []imap.FetchItem{imap.FetchUid, imap.FetchEnvelope, imap.FetchInternalDate, imap.FetchFlags, imap.FetchRFC822Size, section.FetchItem()}, ch); e != nil {
		return x, e
	}
	m := <-ch
	if m == nil || m.Size > 12<<20 {
		return x, invalid
	}
	x = summary(l, r, m)
	raw := m.GetBody(section)
	if raw == nil {
		return x, invalid
	}
	reader, e := mail.CreateReader(raw)
	if e != nil {
		return x, e
	}
	defer reader.Close()
	for i := 0; i < 100; i++ {
		p, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return x, err
		}
		b, err := io.ReadAll(io.LimitReader(p.Body, 9<<20))
		if err != nil || len(b) > 8<<20 {
			return x, invalid
		}
		switch head := p.Header.(type) {
		case *mail.InlineHeader:
			typ, _, _ := head.ContentType()
			if typ == "text/plain" {
				x.Body = string(bytes.ToValidUTF8(b, nil))
			} else if typ == "text/html" {
				x.HTML = safeHTML.Sanitize(string(b))
			}
		case *mail.AttachmentHeader:
			name, _ := head.Filename()
			x.Files = append(x.Files, File{name, b})
		}
	}
	return x, nil
}

func (h *Handler) usage(w http.ResponseWriter, r *http.Request) {
	logins, e := h.authorized(r.Context(), "", false)
	if e != nil {
		fail(w)
		return
	}
	out := map[string]map[string]uint64{}
	for _, l := range logins {
		c, err := h.connect(l)
		if err != nil {
			continue
		}
		roots, err := quota.NewClient(c).GetQuotaRoot("INBOX")
		st, err2 := c.Status("INBOX", []imap.StatusItem{imap.StatusUnseen})
		c.Logout()
		if err == nil && err2 == nil && len(roots) > 0 {
			out[l.id] = map[string]uint64{"bytes": uint64(roots[0].Resources[quota.ResourceStorage][0]) * 1024, "unread": uint64(st.Unseen)}
		}
	}
	respond(w, out)
}

// UID EXPUNGE never purges unrelated messages marked by another session.
func purge(c *client.Client, set *imap.SeqSet) error {
	ok, e := c.Support("UIDPLUS")
	if e != nil || !ok {
		return invalid
	}
	if e = c.UidStore(set, imap.FormatFlagsOp(imap.AddFlags, true), []interface{}{imap.DeletedFlag}, nil); e != nil {
		return e
	}
	st, e := c.Execute(&imap.Command{Name: "UID", Arguments: []interface{}{imap.RawString("EXPUNGE"), set}}, nil)
	if e != nil {
		return e
	}
	return st.Err()
}
