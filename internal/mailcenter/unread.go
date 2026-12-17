package mailcenter

import (
	"crypto/sha256"
	"fmt"
	"github.com/emersion/go-imap"
	"net/http"
	"time"
)

// STATUS avoids downloading messages and does not mark any message seen.
func (h *Handler) unread(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	accounts, e := h.authorized(r.Context(), "", false)
	if e != nil {
		fail(w)
		return
	}
	digest := sha256.New()
	var count uint64
	var latest *time.Time
	for _, a := range accounts {
		if r.Context().Err() != nil {
			return
		}
		c, e := h.connect(a)
		if e != nil {
			fail(w)
			return
		}
		s, e := c.Status("INBOX", []imap.StatusItem{imap.StatusUnseen, imap.StatusUidNext, imap.StatusUidValidity, imap.StatusMessages})
		if e == nil && s.Messages > 0 {
			// Only fetch the internal date of the last delivery. EXAMINE is read-only.
			box, err := c.Select("INBOX", true)
			if err == nil && box.Messages > 0 {
				set := new(imap.SeqSet)
				set.AddNum(box.Messages)
				ch := make(chan *imap.Message, 1)
				if c.Fetch(set, []imap.FetchItem{imap.FetchInternalDate}, ch) == nil {
					if msg := <-ch; msg != nil && (latest == nil || msg.InternalDate.After(*latest)) {
						latest = &msg.InternalDate
					}
				}
			}
		}
		c.Logout()
		if e != nil {
			fail(w)
			return
		}
		count += uint64(s.Unseen)
		fmt.Fprintf(digest, "%s:%d:%d;", a.id, s.UidValidity, s.UidNext)
	}
	respond(w, map[string]any{"latest": latest, "count": count, "version": fmt.Sprintf("%x", digest.Sum(nil))})
}
