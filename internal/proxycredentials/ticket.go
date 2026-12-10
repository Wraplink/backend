package proxycredentials

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"

	"github.com/google/uuid"
)

func (h *Handler) ticketMAC(node string, id uuid.UUID) []byte {
	mac := hmac.New(sha256.New, []byte(h.TicketKey))
	mac.Write([]byte("wraplink/proxy-tunnel/v1\x00"))
	mac.Write([]byte(node))
	mac.Write([]byte{0})
	mac.Write(id[:])
	return mac.Sum(nil)
}

func (h *Handler) ticket(node string, id uuid.UUID) string {
	return base64.RawURLEncoding.EncodeToString(append(id[:], h.ticketMAC(node, id)...))
}

func (h *Handler) ticketCredential(node, ticket string) (uuid.UUID, error) {
	raw, err := base64.RawURLEncoding.DecodeString(ticket)
	if h.TicketKey == "" || err != nil || len(raw) != 16+sha256.Size {
		return uuid.Nil, errors.New("invalid tunnel ticket")
	}
	id := uuid.UUID(raw[:16])
	if !hmac.Equal(raw[16:], h.ticketMAC(node, id)) {
		return uuid.Nil, errors.New("invalid tunnel ticket")
	}
	return id, nil
}
