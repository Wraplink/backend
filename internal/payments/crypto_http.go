package payments

import (
	"backend/internal/requestcontext"
	"context"
	"encoding/json"
	"errors"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"io"
	"net/http"
	"strings"
	"time"
)

func (h *Handler) policy(ctx context.Context) (CryptoPolicy, error) {
	var p CryptoPolicy
	err := h.service.repository.db.QueryRow(ctx, `SELECT jsonb_set(policy,'{Enabled}',to_jsonb(enabled AND (policy->>'Enabled')::boolean))
 FROM crypto_settings CROSS JOIN payment_method_settings WHERE method='crypto'`).Scan(&p)
	return p, err
}
func (h *Handler) cryptoReady(ctx context.Context, p CryptoPolicy) bool {
	if h.gateway == nil || !p.valid() {
		return false
	}
	var ready bool
	err := h.service.repository.db.QueryRow(ctx, `SELECT EXISTS(SELECT FROM financial_method m JOIN financial_currency c ON c.code=m.currency CROSS JOIN financial_settings f
 WHERE m.method='crypto' AND m.enabled AND c.enabled AND m.currency=$1 AND m.gateway_code=c.code AND m.gateway_decimals=c.decimals AND m.unit_divisor=1 AND c.decimals=CASE WHEN c.code='IRR' THEN 0 ELSE 2 END AND (f.multicurrency OR ((f.tax_enabled OR f.fees_enabled) AND c.is_default)))`, p.Currency).Scan(&ready)
	return err == nil && ready && h.gateway.Probe(ctx, p) == nil
}
func (h *Handler) CryptoConfig(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	db := h.service.repository.db
	if r.Method == "GET" {
		if !h.requireSection(w, r, "methods_view") {
			return
		}
		p, err := h.policy(ctx)
		if err != nil {
			writeJSONError(w, 503, "configuration unavailable")
			return
		}
		writeJSON(w, 200, map[string]any{"policy": p, "configured": h.gateway != nil})
		return
	}
	if !h.requireSection(w, r, "methods_update") {
		return
	}
	var p CryptoPolicy
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if dec.Decode(&p) != nil || !p.valid() {
		writeJSONError(w, 400, "invalid crypto policy")
		return
	}
	if p.Enabled || r.Method == "POST" {
		if !h.cryptoReady(ctx, p) {
			writeJSONError(w, 503, "gateway or network unavailable")
			return
		}
	}
	if r.Method == "POST" {
		writeJSON(w, 200, map[string]bool{"available": true})
		return
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		writeJSONError(w, 503, "database unavailable")
		return
	}
	defer tx.Rollback(ctx)
	actor, _ := requestcontext.UserID(ctx)
	_, err = tx.Exec(ctx, "UPDATE crypto_settings SET policy=$1", p)
	if err == nil {
		_, err = tx.Exec(ctx, "UPDATE payment_method_settings SET enabled=$1,updated_at=now() WHERE method='crypto'", p.Enabled)
	}
	if err != nil || auditCrypto(ctx, tx, nil, &actor, "Configuration", p) != nil || tx.Commit(ctx) != nil {
		writeJSONError(w, 503, "could not save policy")
		return
	}
	writeJSON(w, 200, p)
}
func (h *Handler) CryptoCreate(w http.ResponseWriter, r *http.Request) {
	user, ok := requestcontext.UserID(r.Context())
	if !ok {
		writeJSONError(w, 401, "authentication required")
		return
	}
	ctx := r.Context()
	var in struct {
		SubscriptionID                 uuid.UUID
		Method, DiscountCode, Currency string
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&in) != nil || in.SubscriptionID == uuid.Nil {
		writeJSONError(w, 400, "invalid order")
		return
	}
	p, err := h.policy(ctx)
	if err != nil || !p.Enabled || in.Currency != p.Currency || in.Method != p.Method || !h.cryptoReady(ctx, p) {
		writeJSONError(w, 503, "crypto unavailable")
		return
	}
	o, fresh, err := h.reserve(ctx, user, in.SubscriptionID, strings.ToUpper(strings.TrimSpace(in.DiscountCode)), p)
	if err != nil {
		writeJSONError(w, 409, "order, currency, limits or discount unavailable")
		return
	}
	if fresh {
		run, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		q, err := h.gateway.Create(run, o)
		if err == nil {
			_, err = h.service.repository.db.Exec(run, `UPDATE crypto_invoices SET gateway_id=$2,address=$3,due=$4,rate=$5,expires_at=$6 WHERE id=$1 AND state='Pending'`, o.ID, q.Gateway, q.Address, q.Due, q.Rate, q.Expires)
		}
		if errors.Is(err, invalidCrypto) {
			_, _ = h.service.repository.db.Exec(run, `WITH changed AS (UPDATE crypto_invoices SET state='Failed',next_poll=NULL WHERE id=$1 AND gateway_id IS NULL RETURNING id) INSERT INTO crypto_audit(invoice_id,event) SELECT id,'Failed' FROM changed`, o.ID)
			h.cryptoRead(w, r, o.ID, &user)
			return
		}
		if err != nil {
			writeJSON(w, 202, map[string]string{"id": o.ID, "state": "Pending"})
			return
		}
	}
	h.cryptoRead(w, r, o.ID, &user)
}

const cryptoView = `SELECT jsonb_build_object('id',i.id,'subscriptionId',subscription_id,'state',state,'method',policy->>'Method','currency',policy->>'Currency','price',price::text,'fee',fee::text,'discount',discount::text,'total',total::text,'tax',tax::text,'inclusive',inclusive,'rate',trim_scale(rate)::text,'due',due::text,'paid',paid::text,'confirmations',confirmations,'required',policy->'Confirmations','address',address,'expires',expires_at,'created',created_at,'transactions',coalesce((SELECT jsonb_agg(txid) FROM crypto_transfers WHERE invoice_id=i.id),'[]'),'history',coalesce((SELECT jsonb_agg(jsonb_build_object('event',event,'time',occurred_at) ORDER BY id) FROM crypto_audit WHERE invoice_id=i.id),'[]')) FROM crypto_invoices i `

func (h *Handler) cryptoRead(w http.ResponseWriter, r *http.Request, id string, user *uuid.UUID) {
	var data json.RawMessage
	if h.service.repository.db.QueryRow(r.Context(), cryptoView+"WHERE id=$1 AND ($2::uuid IS NULL OR user_id=$2)", id, user).Scan(&data) != nil {
		writeJSONError(w, 404, "invoice unavailable")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, data)
}
func (h *Handler) CryptoStatus(w http.ResponseWriter, r *http.Request) {
	user, ok := requestcontext.UserID(r.Context())
	if !ok {
		writeJSONError(w, 401, "authentication required")
		return
	}
	h.cryptoRead(w, r, chi.URLParam(r, "id"), &user)
}
func (h *Handler) CryptoAdmin(w http.ResponseWriter, r *http.Request) {
	if r.Method == "POST" {
		if !h.requireSection(w, r, "receipts_decide") {
			return
		}
		actor, _ := requestcontext.UserID(r.Context())
		id, err := uuid.Parse(chi.URLParam(r, "id"))
		if err != nil || h.gateway == nil || h.reconcile(r.Context(), id, &actor) != nil {
			writeJSONError(w, 503, "reconciliation unavailable")
			return
		}
		h.cryptoRead(w, r, id.String(), nil)
		return
	}
	if !h.requireSection(w, r, "receipts_view") {
		return
	}
	query := r.URL.Query()
	rows, err := h.service.repository.db.Query(r.Context(), cryptoView+`WHERE ($1='' OR state::text=$1) AND ($2='' OR $2 IN (i.id::text,subscription_id::text,user_id::text,gateway_id,address) OR EXISTS(SELECT FROM crypto_transfers WHERE invoice_id=i.id AND txid=$2)) ORDER BY created_at DESC LIMIT 100`, query.Get("state"), strings.TrimSpace(query.Get("q")))
	if err != nil {
		writeJSONError(w, 503, "search unavailable")
		return
	}
	defer rows.Close()
	data := []json.RawMessage{}
	for rows.Next() {
		var row json.RawMessage
		if rows.Scan(&row) != nil {
			writeJSONError(w, 503, "search unavailable")
			return
		}
		data = append(data, row)
	}
	if rows.Err() != nil {
		writeJSONError(w, 503, "search unavailable")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, data)
}
func (h *Handler) CryptoWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 65536))
	if err != nil || h.gateway == nil || !h.gateway.Authenticate(body, r.Header.Get("BTCPay-Sig")) {
		w.WriteHeader(401)
		return
	}
	var event struct{ StoreID, InvoiceID, DeliveryID, OriginalDeliveryID string }
	if json.Unmarshal(body, &event) != nil || !safeID.MatchString(event.InvoiceID) || !safeID.MatchString(event.DeliveryID) || (event.OriginalDeliveryID != "" && !safeID.MatchString(event.OriginalDeliveryID)) {
		w.WriteHeader(400)
		return
	}
	if b, ok := h.gateway.(*BTCPay); ok && b.store != event.StoreID {
		w.WriteHeader(403)
		return
	}
	if event.OriginalDeliveryID != "" {
		event.DeliveryID = event.OriginalDeliveryID
	}
	// Signed events are wake-ups only. Durable scheduling and deduplication are atomic.
	_, err = h.service.repository.db.Exec(r.Context(), `WITH accepted AS (INSERT INTO crypto_deliveries(delivery) VALUES($1) ON CONFLICT DO NOTHING RETURNING delivery) UPDATE crypto_invoices SET next_poll=now() WHERE gateway_id=$2 AND EXISTS(SELECT FROM accepted)`, event.DeliveryID, event.InvoiceID)
	if err != nil {
		w.WriteHeader(503)
		return
	}
	w.WriteHeader(204)
}
