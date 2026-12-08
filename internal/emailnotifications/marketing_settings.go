package emailnotifications

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"backend/internal/requestcontext"
)

type marketingSettings struct {
	InactivityDays int `json:"inactivityDays"`
	PurchaseDays   int `json:"purchaseDays"`
	CooldownDays   int `json:"cooldownDays"`
}

func (m marketingSettings) valid() bool {
	return m.InactivityDays >= 7 && m.InactivityDays <= 365 &&
		m.PurchaseDays >= 1 && m.PurchaseDays <= 365 &&
		m.CooldownDays >= 7 && m.CooldownDays <= 365
}

func (h AdminHandler) MarketingSettings(w http.ResponseWriter, r *http.Request) {
	var m marketingSettings
	err := h.Store.DB.QueryRow(r.Context(), `SELECT inactivity_days,purchase_days,cooldown_days FROM email_notification_marketing_settings WHERE singleton`).Scan(&m.InactivityDays, &m.PurchaseDays, &m.CooldownDays)
	if err != nil {
		fail(w, 500, "could not load marketing settings")
		return
	}
	respond(w, 200, m)
}

func (h AdminHandler) SetMarketingSettings(w http.ResponseWriter, r *http.Request) {
	actor, ok := requestcontext.UserID(r.Context())
	if !ok {
		fail(w, 401, "authentication required")
		return
	}
	var m marketingSettings
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	d.DisallowUnknownFields()
	if d.Decode(&m) != nil || !errors.Is(d.Decode(new(any)), io.EOF) || !m.valid() {
		fail(w, 400, "invalid marketing settings")
		return
	}
	_, err := h.Store.DB.Exec(r.Context(), `UPDATE email_notification_marketing_settings SET inactivity_days=$1,purchase_days=$2,cooldown_days=$3,updated_at=now(),updated_by=$4 WHERE singleton`, m.InactivityDays, m.PurchaseDays, m.CooldownDays, actor)
	if err != nil {
		fail(w, 500, "could not save marketing settings")
		return
	}
	respond(w, 200, m)
}
