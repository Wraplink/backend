package payments

import (
	"backend/internal/requestcontext"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// Only server-defined identifiers are used. All supplied fields are bound as text.
type financeResource struct{ read, write, fields, query, save string }

var financeResources = map[string]financeResource{
	"refunds": {"financial_reports_view", "financial_reports_view", "order_number reference currency amount_minor",
		`SELECT u.order_number::text,f.reference,f.currency,f.amount_minor::text,f.recorded_at FROM financial_refund f JOIN financial_attempt a ON a.id=f.attempt_id JOIN user_subscriptions u ON u.id=a.subscription_id ORDER BY f.recorded_at DESC LIMIT 200`,
		`INSERT INTO financial_refund(attempt_id,reference,currency,amount_minor)
 SELECT a.id,$2,$3,$4::text::bigint FROM financial_attempt a JOIN user_subscriptions u ON u.id=a.subscription_id
 JOIN financial_capture c ON c.attempt_id=a.id WHERE u.order_number=$1::text::bigint AND a.currency=$3`},
	"settlements": {"financial_reports_view", "financial_reports_view", "order_number reference settlement_currency settlement_minor provider_fee_minor conversion_fee_minor",
		`SELECT u.order_number::text,f.reference,f.settlement_currency,f.settlement_minor::text,f.provider_fee_minor::text,f.conversion_fee_minor::text,a.currency fee_currency FROM financial_settlement f JOIN financial_attempt a ON a.id=f.attempt_id JOIN user_subscriptions u ON u.id=a.subscription_id ORDER BY f.recorded_at DESC LIMIT 200`,
		`INSERT INTO financial_settlement(attempt_id,reference,settlement_currency,settlement_minor,provider_fee_minor,conversion_fee_minor)
 SELECT a.id,$2,$3,$4::text::bigint,nullif($5,'')::bigint,nullif($6,'')::bigint FROM financial_attempt a JOIN user_subscriptions u ON u.id=a.subscription_id
 JOIN financial_capture c ON c.attempt_id=a.id WHERE u.order_number=$1::text::bigint AND c.settlement_currency IS NULL AND c.provider_fee_minor IS NULL AND c.conversion_fee_minor IS NULL`},
	"currencies": {"currencies_view", "currencies_manage", "code name_en name_fa symbol iso_code decimals increment_minor display_format enabled is_default is_base sort_order",
		"SELECT code,name_en,name_fa,symbol,iso_code,decimals,increment_minor::text,display_format,enabled,is_default,is_base,sort_order FROM financial_currency ORDER BY sort_order,code",
		`INSERT INTO financial_currency(code,name_en,name_fa,symbol,iso_code,decimals,increment_minor,display_format,enabled,is_default,is_base,sort_order)
 VALUES($1,$2,$3,$4,$5,$6::text::smallint,$7::text::bigint,$8,$9::text::boolean,$10::text::boolean,$11::text::boolean,$12::text::integer)
 ON CONFLICT(code) DO UPDATE SET name_en=excluded.name_en,name_fa=excluded.name_fa,symbol=excluded.symbol,increment_minor=excluded.increment_minor,display_format=excluded.display_format,enabled=excluded.enabled,is_default=excluded.is_default,is_base=excluded.is_base,sort_order=excluded.sort_order
 WHERE financial_currency.decimals=excluded.decimals AND financial_currency.iso_code=excluded.iso_code`},
	"methods": {"currencies_view", "currencies_manage", "method currency gateway_code gateway_decimals unit_divisor min_units max_units enabled",
		"SELECT method,currency,gateway_code,gateway_decimals,unit_divisor,min_units::text,max_units::text,enabled FROM financial_method ORDER BY currency,method",
		`INSERT INTO financial_method VALUES($1,$2,$3,$4::text::smallint,$5::text::integer,$6::text::bigint,$7::text::bigint,$8::text::boolean)
 ON CONFLICT(method,currency) DO UPDATE SET gateway_code=excluded.gateway_code,gateway_decimals=excluded.gateway_decimals,unit_divisor=excluded.unit_divisor,min_units=excluded.min_units,max_units=excluded.max_units,enabled=excluded.enabled`},
	"prices": {"currencies_view", "currencies_manage", "plan currency price_minor enabled",
		"SELECT p.code plan,f.currency,f.price_minor::text,f.enabled FROM financial_price f JOIN plans p ON p.id=f.plan_id ORDER BY p.code,f.currency",
		`INSERT INTO financial_price SELECT id,$2,$3::text::bigint,$4::text::boolean FROM plans WHERE code=$1 AND archived_at IS NULL AND price_minor>0 AND $3::text::bigint>0
 ON CONFLICT(plan_id,currency) DO UPDATE SET price_minor=excluded.price_minor,enabled=excluded.enabled`},
	"rates": {"currencies_view", "rates_manage", "base currency rate effective hours",
		`SELECT h.base,h.currency,h.rate::text,coalesce(h.effective_at,h.observed_at) effective,s.max_age_seconds/3600 hours,h.source,h.observed_at FROM financial_rate h JOIN financial_source s USING(base,currency) ORDER BY h.id DESC LIMIT 500`,
		`WITH src AS (INSERT INTO financial_source VALUES($1,$2,'manual',60,$5::text::integer*3600)
 ON CONFLICT(base,currency) DO UPDATE SET provider='manual',max_age_seconds=excluded.max_age_seconds RETURNING base,currency)
 INSERT INTO financial_rate(base,currency,source,rate,observed_at,effective_at)
 SELECT base,currency,'manual',$3::text::numeric,clock_timestamp(),coalesce(nullif($4,'')::timestamptz,now()) FROM src
 WHERE $3::text ~ '^[0-9]{1,20}([.][0-9]{1,18})?$' AND isfinite(coalesce(nullif($4,'')::timestamptz,now())) AND $5::text::integer BETWEEN 1 AND 8760`},
	"profiles": {"tax_manage", "tax_manage", "user_id jurisdiction exempt", "SELECT user_id,jurisdiction,exempt FROM financial_tax_profile ORDER BY user_id",
		`INSERT INTO financial_tax_profile VALUES($1::text::uuid,nullif($2,''),$3::text::boolean) ON CONFLICT(user_id) DO UPDATE SET jurisdiction=excluded.jurisdiction,exempt=excluded.exempt`},
	"tax": {"tax_manage", "tax_manage", "name jurisdiction bps inclusive tax_fee enabled starts ends",
		"SELECT name,jurisdiction,bps,inclusive,tax_fee,enabled,lower(validity) starts,upper(validity) ends,version::text FROM financial_tax ORDER BY version DESC",
		`INSERT INTO financial_tax(name,jurisdiction,bps,inclusive,tax_fee,enabled,validity) VALUES($1,nullif($2,''),$3::text::integer,$4::text::boolean,$5::text::boolean,$6::text::boolean,tstzrange(nullif($7,'')::timestamptz,nullif($8,'')::timestamptz,'[)'))`},
	"fees": {"fees_manage", "fees_manage", "currency method fixed_minor bps minimum_minor maximum_minor basis payer enabled starts ends",
		"SELECT currency,method,fixed_minor::text,bps,minimum_minor::text,maximum_minor::text,basis,payer,enabled,lower(validity) starts,upper(validity) ends,version::text FROM financial_fee ORDER BY version DESC",
		`INSERT INTO financial_fee(currency,method,fixed_minor,bps,minimum_minor,maximum_minor,basis,payer,enabled,validity) VALUES(nullif($1,''),nullif($2,''),$3::text::bigint,$4::text::integer,$5::text::bigint,nullif($6,'')::bigint,$7,$8,$9::text::boolean,tstzrange(nullif($10,'')::timestamptz,nullif($11,'')::timestamptz,'[)'))`},
	"multicurrency": {"currencies_view", "currencies_manage", "enabled", "SELECT multicurrency enabled FROM financial_settings", "UPDATE financial_settings SET multicurrency=$1::text::boolean"},
	"tax_enabled":   {"tax_manage", "tax_manage", "enabled", "SELECT tax_enabled enabled FROM financial_settings", "UPDATE financial_settings SET tax_enabled=$1::text::boolean"},
	"fees_enabled":  {"fees_manage", "fees_manage", "enabled", "SELECT fees_enabled enabled FROM financial_settings", "UPDATE financial_settings SET fees_enabled=$1::text::boolean"},
}

func (h *Handler) FinanceAdmin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	key := chi.URLParam(r, "resource")
	resource, ok := financeResources[key]
	if !ok {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	db := h.service.repository.db
	if r.Method == http.MethodGet {
		if !h.requireSection(w, r, resource.read) {
			return
		}
		var data json.RawMessage
		if db.QueryRow(ctx, "SELECT coalesce(jsonb_agg(x),'[]') FROM ("+resource.query+") x").Scan(&data) != nil {
			writeJSONError(w, 500, "configuration unavailable")
			return
		}
		writeJSON(w, 200, data)
		return
	}
	if !h.requireSection(w, r, resource.write) {
		return
	}
	if key == "refunds" || key == "settlements" {
		if _, ok := h.reviewAdmin(w, r, "receipts_decide"); !ok {
			return
		}
	}
	actor, _ := requestcontext.UserID(ctx)
	var body map[string]string
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	fields := strings.Fields(resource.fields)
	if decoder.Decode(&body) != nil || decoder.Decode(new(any)) != io.EOF || len(body) != len(fields) {
		writeJSONError(w, 400, "invalid configuration fields")
		return
	}
	args := make([]any, len(fields))
	for i, k := range fields {
		v, found := body[k]
		if !found || len(v) > 160 {
			writeJSONError(w, 400, "invalid configuration field")
			return
		}
		args[i] = strings.TrimSpace(v)
	}
	tx, err := db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		writeJSONError(w, 503, "database unavailable")
		return
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, "SELECT set_config('wraplink.actor',$1,true)", actor.String())
	if err == nil && key == "currencies" {
		_, err = tx.Exec(ctx, `UPDATE financial_currency SET is_base=is_base AND NOT $1::text::boolean,is_default=is_default AND NOT $2::text::boolean
  WHERE code<>$3 AND ((is_base AND $1::text::boolean) OR (is_default AND $2::text::boolean))`, body["is_base"], body["is_default"], body["code"])
	}
	if err == nil {
		result, e := tx.Exec(ctx, resource.save, args...)
		if e == nil && result.RowsAffected() == 1 {
			var valid bool
			e = tx.QueryRow(ctx, `SELECT NOT (multicurrency OR tax_enabled OR fees_enabled) OR
    (EXISTS(SELECT FROM financial_currency WHERE is_base) AND EXISTS(
     SELECT FROM financial_currency c JOIN financial_method m ON m.currency=c.code JOIN payment_method_settings p USING(method)
     WHERE c.is_default AND m.enabled AND p.enabled AND m.method='card')) FROM financial_settings`).Scan(&valid)
			if e == nil && valid && tx.Commit(ctx) == nil {
				w.WriteHeader(204)
				return
			}
		}
	}
	writeJSONError(w, 409, "invalid or conflicting financial configuration")
}

const financeReportSQL = `WITH entries AS (
 SELECT p.currency,p.method,p.status,p.amount_minor,r.sales_before_refunds,r.tax_minor,r.customer_fee,r.merchant_fee,r.provider_fee_minor,r.conversion_fee_minor,r.refund_minor,r.settlement_currency,r.settlement_minor,r.base_code,r.base_minor
 FROM payments p LEFT JOIN financial_capture c ON c.payment_id=p.id LEFT JOIN financial_report r ON r.id=c.attempt_id
 WHERE p.subscription_id IS NOT NULL AND ($1::timestamptz IS NULL OR coalesce(p.completed_at,p.created_at)>=$1 AND coalesce(p.completed_at,p.created_at)<$2)
 AND ($3::text='' OR p.currency=$3) AND ($4::text='' OR p.method=$4) AND ($5::text='' OR p.status=$5)
), amounts AS (
 SELECT currency,method,status,settlement_currency,count(*) records,
 sum(coalesce(sales_before_refunds,amount_minor)) FILTER(WHERE status='succeeded')::text sales,
 sum(tax_minor)::text tax,sum(customer_fee)::text customer_fees,sum(merchant_fee)::text merchant_fees,
 sum(provider_fee_minor)::text provider_fees,sum(conversion_fee_minor)::text conversion_fees,
 sum(refund_minor)::text refunds,sum(settlement_minor)::text settled
 FROM entries GROUP BY 1,2,3,4 ORDER BY 1,2,3,4
), consolidated AS (
 SELECT base_code,sum(base_minor)::text gross_base,count(*) converted FROM entries
 WHERE base_minor IS NOT NULL AND status='succeeded' GROUP BY base_code
) SELECT jsonb_build_object('amounts',coalesce((SELECT jsonb_agg(a) FROM amounts a),'[]'),'consolidated',coalesce((SELECT jsonb_agg(b) FROM consolidated b),'[]'))`

func (h *Handler) FinanceReport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if !h.requireSection(w, r, "financial_reports_view") {
		return
	}
	q := r.URL.Query()
	dates, ok := reportDates(q.Get("from"), q.Get("to"))
	if !ok {
		writeJSONError(w, 400, "invalid report dates")
		return
	}
	if len(dates) == 0 {
		dates = []any{nil, nil}
	}
	var data json.RawMessage
	if h.service.repository.db.QueryRow(r.Context(), financeReportSQL, dates[0], dates[1], q.Get("currency"), q.Get("method"), q.Get("status")).Scan(&data) != nil {
		writeJSONError(w, 500, "report unavailable")
		return
	}
	writeJSON(w, 200, data)
}
