package payments

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"backend/internal/requestcontext"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const financeLive = "SELECT multicurrency OR tax_enabled OR fees_enabled FROM financial_settings"
const catalogSQL = `SELECT jsonb_build_object('active',multicurrency OR tax_enabled OR fees_enabled,'prices',
 coalesce((SELECT jsonb_agg(jsonb_build_object('code',p.code,'currency',v.currency,'minor',v.amount_minor::text,
 'decimals',c.decimals,'format',c.display_format,'symbol',c.symbol,'nameEn',c.name_en,'nameFa',c.name_fa,'default',c.is_default,'method',v.method) ORDER BY c.is_default DESC,c.sort_order,c.code)
 FROM financial_plan_prices v JOIN plans p ON p.id=v.plan_id JOIN financial_currency c ON c.code=v.currency WHERE v.method='card' AND p.price_minor>0 AND EXISTS(SELECT FROM payment_cards WHERE active)),'[]'))
 FROM financial_settings`

func (h *Handler) FinanceCatalog(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var response json.RawMessage
	if h.service.repository.db.QueryRow(r.Context(), catalogSQL).Scan(&response) != nil {
		writeJSONError(w, 503, "pricing unavailable")
		return
	}
	writeJSON(w, 200, response)
}

// The rate provider returns a database history identifier so an attempt never depends on a live rate.
type RateProvider interface {
	Price(context.Context, pgx.Tx, string, string) (int64, *int64, *time.Time, error)
}
type ManualPricing struct{}

func (ManualPricing) Price(ctx context.Context, tx pgx.Tx, code, currency string) (int64, *int64, *time.Time, error) {
	var amount int64
	var rate *int64
	var expiry *time.Time
	err := tx.QueryRow(ctx, `SELECT v.amount_minor,v.rate_id,v.expires_at FROM financial_plan_prices v JOIN plans p ON p.id=v.plan_id
 WHERE p.code=$1 AND v.currency=$2 AND v.method='card' AND p.price_minor>0`, code, currency).Scan(&amount, &rate, &expiry)
	return amount, rate, expiry, err
}

const saveQuoteSQL = `WITH calc AS (
 SELECT f.*,m.gateway_code,m.gateway_decimals,m.unit_divisor,c.decimals,b.code base_code,b.decimals base_decimals,
 c.increment_minor,c.iso_code,c.display_format,c.symbol,t.jurisdiction,coalesce(t.exempt,false) exempt,
 (SELECT coalesce(max(version),0) FROM financial_audit) config_version,
 (SELECT to_jsonb(settings) FROM financial_settings settings) switches,
 (SELECT to_jsonb(rule) FROM financial_fee rule WHERE version=f.fee_version) fee_rule,
 (SELECT to_jsonb(rule) FROM financial_tax rule WHERE version=f.tax_version) tax_rule
 FROM (SELECT 1) seed LEFT JOIN financial_tax_profile t ON t.user_id=$1
 CROSS JOIN LATERAL financial_calculate($2,$3,'card',t.jurisdiction,coalesce(t.exempt,false)) f
 JOIN financial_method m ON m.currency=f.currency AND m.method='card' AND m.enabled
 JOIN financial_currency c ON c.code=f.currency JOIN financial_currency b ON b.is_base
), saved AS (
 INSERT INTO financial_quote(user_id,codes,prices,currency,discount_code,discount_minor,breakdown,rate_id,base_code,base_minor,gateway_code,gateway_units,expires_at)
 SELECT $1,$4,$5,x.currency,$6,$7,to_jsonb(x)||jsonb_build_object('rate',to_jsonb(r),
 'pricing',(SELECT jsonb_agg(jsonb_build_object('code',p.code,'plan_id',p.id,'duration_days',p.duration_days,
 'data_limit_bytes',p.data_limit_bytes,'unlimited_bandwidth',p.unlimited_bandwidth,'original_currency',p.currency,'original_minor',p.price_minor,
 'strategy',CASE WHEN fp.enabled AND (x.switches->>'multicurrency')::boolean THEN 'fixed' WHEN p.currency=x.currency THEN 'catalog' ELSE 'rate' END)
 ORDER BY lines.pos) FROM unnest($4::text[]) WITH ORDINALITY AS lines(code,pos)
 JOIN plans p ON p.code=lines.code LEFT JOIN financial_price fp ON fp.plan_id=p.id AND fp.currency=x.currency)),$8,
 CASE WHEN x.currency=x.base_code OR r.base=x.base_code THEN x.base_code END,
 CASE WHEN x.currency=x.base_code THEN x.total_minor WHEN r.base=x.base_code THEN financial_round(x.total_minor*power(10::numeric,x.base_decimals),r.rate*power(10::numeric,x.decimals),1) END,
 x.gateway_code,div(x.total_minor*power(10::numeric,x.gateway_decimals),x.unit_divisor*power(10::numeric,x.decimals))::bigint,
 least(statement_timestamp()+interval '15 minutes',$9::timestamptz)
 FROM calc x LEFT JOIN financial_rate r ON r.id=$8 WHERE x.total_minor<=9007199254740991
 RETURNING *)
 SELECT jsonb_build_object('id',id,'currency',currency,'expires',expires_at,'amount',breakdown->>'amount_minor',
 'tax',breakdown->>'tax_minor','fee',breakdown->>'customer_fee','total',breakdown->>'total_minor',
 'inclusive',coalesce((SELECT inclusive FROM financial_tax WHERE version=(breakdown->>'tax_version')::bigint),false),
 'discount',discount_minor::text) FROM saved`

func (h *Handler) FinanceQuote(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	user, ok := requestcontext.UserID(r.Context())
	if !ok {
		writeJSONError(w, 401, "authentication required")
		return
	}
	var input struct {
		Codes              []string
		Currency, Discount string
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF || len(input.Codes) < 1 || len(input.Codes) > 100 || (len(input.Codes) > 1 && input.Discount != "") {
		writeJSONError(w, 400, "invalid basket")
		return
	}
	ctx := r.Context()
	tx, err := h.service.repository.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		writeJSONError(w, 503, "pricing unavailable")
		return
	}
	defer tx.Rollback(ctx)
	prices := make([]int64, len(input.Codes))
	var total int64
	var rate *int64
	var expiry *time.Time
	var provider RateProvider = ManualPricing{}
	for i, code := range input.Codes {
		amount, id, end, e := provider.Price(ctx, tx, code, input.Currency)
		if e != nil || amount <= 0 || amount > 9007199254740991-total || (rate != nil && id != nil && *rate != *id) {
			writeJSONError(w, 409, "basket price unavailable")
			return
		}
		if id != nil {
			rate = id
			expiry = end
		}
		prices[i] = amount
		total += amount
	}
	q, err := quoteDiscountTx(ctx, tx, user, total, input.Currency, input.Discount)
	if err != nil {
		writeJSONError(w, 409, "discount unavailable")
		return
	}
	var data json.RawMessage
	err = tx.QueryRow(ctx, saveQuoteSQL, user, q.PayableMinor, input.Currency, input.Codes, prices, q.Code, q.DiscountMinor, rate, expiry).Scan(&data)
	if err != nil || tx.Commit(ctx) != nil {
		writeJSONError(w, 409, "no eligible payment quote")
		return
	}
	writeJSON(w, 200, data)
}

type PaymentProvider interface {
	Bind(context.Context, pgx.Tx, uuid.UUID, []uuid.UUID, string, string) error
}
type ManualCard struct{}

func (ManualCard) Bind(ctx context.Context, tx pgx.Tx, user uuid.UUID, ids []uuid.UUID, token, discount string) error {
	var active bool
	if err := tx.QueryRow(ctx, financeLive).Scan(&active); err != nil {
		return err
	}
	if token == "" && !active {
		return nil
	}
	quote, err := uuid.Parse(token)
	if err != nil || !active {
		return errors.New("invalid quote")
	}
	_, err = tx.Exec(ctx, "SELECT financial_bind($1,$2,$3,$4)", quote, user, ids, strings.TrimSpace(discount))
	return err
}
func bindCard(r *http.Request, tx pgx.Tx, user uuid.UUID, ids []uuid.UUID) error {
	var provider PaymentProvider = ManualCard{}
	return provider.Bind(r.Context(), tx, user, ids, r.FormValue("quoteId"), r.FormValue("discountCode"))
}

const subtotalSQL = `WITH requested AS (
 SELECT code,count(*) quantity FROM unnest($1::text[]) code GROUP BY code
), line AS (
 SELECT r.code,r.quantity*CASE WHEN f.multicurrency OR f.tax_enabled OR f.fees_enabled THEN v.amount_minor
 ELSE p.price_minor END::numeric AS amount
 FROM requested r JOIN plans p USING(code) CROSS JOIN financial_settings f
 LEFT JOIN financial_plan_prices v ON v.plan_id=p.id AND v.method='card' AND v.currency=$2
 WHERE p.active AND p.archived_at IS NULL AND (p.publish_at IS NULL OR p.publish_at<=now())
 AND (CASE WHEN f.multicurrency OR f.tax_enabled OR f.fees_enabled THEN v.currency ELSE p.currency END)=$2
) SELECT jsonb_build_object('currency',$2::text,'subtotal',sum(amount)::bigint::text,'lines',jsonb_object_agg(code,amount::bigint::text))
 FROM line HAVING count(*)=(SELECT count(*) FROM requested)`

func (h *Handler) FinanceSubtotal(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var input struct {
		Codes    []string
		Currency string
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	dec.DisallowUnknownFields()
	if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF || len(input.Codes) < 1 || len(input.Codes) > 100 {
		writeJSONError(w, 400, "invalid basket")
		return
	}
	var out json.RawMessage
	if h.service.repository.db.QueryRow(r.Context(), subtotalSQL, input.Codes, input.Currency).Scan(&out) != nil {
		writeJSONError(w, 409, "unavailable basket")
		return
	}
	writeJSON(w, 200, out)
}

func (h *Handler) StartTransfer(w http.ResponseWriter, r *http.Request) {
	user, ok := requestcontext.UserID(r.Context())
	if !ok {
		writeJSONError(w, 401, "authentication required")
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "quoteID"))
	var input struct{ CardID uuid.UUID }
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if err != nil || dec.Decode(&input) != nil || input.CardID == uuid.Nil {
		writeJSONError(w, 400, "invalid transfer")
		return
	}
	ctx := r.Context()
	var accepted bool
	err = h.service.repository.db.QueryRow(ctx, `WITH started AS (
 INSERT INTO financial_reservation(quote_id,card_id)
 SELECT q.id,c.id FROM financial_quote q JOIN payment_cards c ON c.id=$3 AND c.active
 JOIN financial_method m ON m.currency=q.currency AND m.method='card' AND m.enabled
 JOIN payment_method_settings p ON p.method=m.method AND p.enabled
 JOIN financial_currency f ON f.code=q.currency AND f.enabled
 WHERE q.id=$1 AND q.user_id=$2 AND q.expires_at>clock_timestamp()
 AND NOT EXISTS(SELECT FROM financial_submission WHERE quote_id=q.id)
 ON CONFLICT DO NOTHING RETURNING quote_id)
 SELECT EXISTS(SELECT FROM started) OR EXISTS(SELECT FROM financial_reservation r JOIN financial_quote q ON q.id=r.quote_id
 WHERE q.id=$1 AND q.user_id=$2 AND r.card_id=$3 AND NOT EXISTS(SELECT FROM financial_submission WHERE quote_id=q.id))`, id, user, input.CardID).Scan(&accepted)
	if err != nil || !accepted {
		writeJSONError(w, 409, "quote expired or unavailable")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) FinancePreference(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	user, ok := requestcontext.UserID(r.Context())
	if !ok {
		writeJSONError(w, 401, "authentication required")
		return
	}
	db := h.service.repository.db
	ctx := r.Context()
	if r.Method == http.MethodGet {
		var currency string
		err := db.QueryRow(ctx, `SELECT coalesce((SELECT f.currency FROM financial_preference f WHERE user_id=$1
   AND EXISTS(SELECT FROM financial_plan_prices p WHERE p.currency=f.currency AND p.method='card')),'')`, user).Scan(&currency)
		if err != nil {
			writeJSONError(w, 503, "currency preference unavailable")
			return
		}
		writeJSON(w, 200, map[string]string{"currency": currency})
		return
	}
	var body struct{ Currency string }
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if dec.Decode(&body) != nil {
		writeJSONError(w, 400, "invalid currency")
		return
	}
	tag, err := db.Exec(ctx, `INSERT INTO financial_preference(user_id,currency) SELECT $1,$2
  WHERE EXISTS(SELECT FROM financial_plan_prices WHERE currency=$2 AND method='card') AND EXISTS(SELECT FROM payment_cards WHERE active)
  ON CONFLICT(user_id) DO UPDATE SET currency=excluded.currency,updated_at=now()`, user, body.Currency)
	if err != nil || tag.RowsAffected() != 1 {
		writeJSONError(w, 409, "currency unavailable")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
