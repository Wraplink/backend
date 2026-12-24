package payments

import (
 "context"
 "encoding/json"
 "errors"
 "net/http"
 "strings"
 "time"

 "backend/internal/requestcontext"
 "github.com/google/uuid"
 "github.com/jackc/pgx/v5"
)

const financeLive = "SELECT multicurrency OR tax_enabled OR fees_enabled FROM financial_settings"
const catalogSQL = `SELECT jsonb_build_object('active',multicurrency OR tax_enabled OR fees_enabled,'prices',
 coalesce((SELECT jsonb_agg(jsonb_build_object('code',p.code,'currency',v.currency,'minor',v.amount_minor::text,
 'decimals',c.decimals,'format',c.display_format,'symbol',c.symbol,'default',c.is_default,'method',v.method) ORDER BY c.is_default DESC,c.sort_order,c.code)
 FROM financial_plan_prices v JOIN plans p ON p.id=v.plan_id JOIN financial_currency c ON c.code=v.currency WHERE v.method='card' AND p.price_minor>0),'[]'))
 FROM financial_settings`

func(h *Handler) FinanceCatalog(w http.ResponseWriter,r *http.Request){
 w.Header().Set("Cache-Control","no-store")
 var response json.RawMessage
 if h.service.repository.db.QueryRow(r.Context(),catalogSQL).Scan(&response)!=nil {writeJSONError(w,503,"pricing unavailable");return}
 writeJSON(w,200,response)
}

// The rate provider returns a database history identifier so an attempt never depends on a live rate.
type RateProvider interface {
 Price(context.Context,pgx.Tx,string,string)(int64,*int64,*time.Time,error)
}
type ManualPricing struct{}
func(ManualPricing) Price(ctx context.Context,tx pgx.Tx,code,currency string)(int64,*int64,*time.Time,error){
 var amount int64
 var rate *int64
 var expiry *time.Time
 err:=tx.QueryRow(ctx,`SELECT v.amount_minor,v.rate_id,v.expires_at FROM financial_plan_prices v JOIN plans p ON p.id=v.plan_id
 WHERE p.code=$1 AND v.currency=$2 AND v.method='card' AND p.price_minor>0`,code,currency).Scan(&amount,&rate,&expiry)
 return amount,rate,expiry,err
}

const saveQuoteSQL = `WITH calc AS (
 SELECT f.*,m.gateway_code,m.gateway_decimals,m.unit_divisor,c.decimals,b.code base_code,b.decimals base_decimals
 FROM (SELECT 1) seed LEFT JOIN financial_tax_profile t ON t.user_id=$1
 CROSS JOIN LATERAL financial_calculate($2,$3,'card',t.jurisdiction,coalesce(t.exempt,false)) f
 JOIN financial_method m ON m.currency=f.currency AND m.method='card' AND m.enabled
 JOIN financial_currency c ON c.code=f.currency JOIN financial_currency b ON b.is_base
), saved AS (
 INSERT INTO financial_quote(user_id,codes,prices,currency,discount_code,discount_minor,breakdown,rate_id,base_code,base_minor,gateway_code,gateway_units,expires_at)
 SELECT $1,$4,$5,x.currency,$6,$7,to_jsonb(x),$8,
 CASE WHEN x.currency=x.base_code OR r.base=x.base_code THEN x.base_code END,
 CASE WHEN x.currency=x.base_code THEN x.total_minor WHEN r.base=x.base_code THEN financial_round(x.total_minor*power(10::numeric,x.base_decimals),r.rate*power(10::numeric,x.decimals),1) END,
 x.gateway_code,div(x.total_minor*power(10::numeric,x.gateway_decimals),x.unit_divisor*power(10::numeric,x.decimals))::bigint,
 least(statement_timestamp()+interval '15 minutes',$9::timestamptz)
 FROM calc x LEFT JOIN financial_rate r ON r.id=$8
 RETURNING *)
 SELECT jsonb_build_object('id',id,'currency',currency,'expires',expires_at,'amount',breakdown->>'amount_minor',
 'tax',breakdown->>'tax_minor','fee',breakdown->>'customer_fee','total',breakdown->>'total_minor',
 'inclusive',coalesce((SELECT inclusive FROM financial_tax WHERE version=(breakdown->>'tax_version')::bigint),false),
 'discount',discount_minor::text) FROM saved`

func(h *Handler) FinanceQuote(w http.ResponseWriter,r *http.Request){
 w.Header().Set("Cache-Control","private, no-store")
 user,ok:=requestcontext.UserID(r.Context());if !ok{writeJSONError(w,401,"authentication required");return}
 var input struct{Codes []string; Currency,Discount string}
 decoder:=json.NewDecoder(http.MaxBytesReader(w,r.Body,16384));decoder.DisallowUnknownFields()
 if decoder.Decode(&input)!=nil || len(input.Codes)<1 || len(input.Codes)>100 || (len(input.Codes)>1 && input.Discount!=""){writeJSONError(w,400,"invalid basket");return}
 ctx:=r.Context()
 tx,err:=h.service.repository.db.BeginTx(ctx,pgx.TxOptions{IsoLevel:pgx.RepeatableRead})
 if err!=nil{writeJSONError(w,503,"pricing unavailable");return}
 defer tx.Rollback(ctx)
 prices:=make([]int64,len(input.Codes))
 var total int64
 var rate *int64
 var expiry *time.Time
 var provider RateProvider=ManualPricing{}
 for i,code:=range input.Codes{
  amount,id,end,e:=provider.Price(ctx,tx,code,input.Currency)
  if e!=nil || amount<=0 || amount>9007199254740991-total || (rate!=nil && id!=nil && *rate!=*id){writeJSONError(w,409,"basket price unavailable");return}
  if id!=nil{rate=id;expiry=end}
  prices[i]=amount;total+=amount
 }
 q,err:=h.quoteDiscountAmount(r,user,total,input.Currency,input.Discount)
 if err!=nil{writeJSONError(w,409,"discount unavailable");return}
 var data json.RawMessage
 err=tx.QueryRow(ctx,saveQuoteSQL,user,q.PayableMinor,input.Currency,input.Codes,prices,q.Code,q.DiscountMinor,rate,expiry).Scan(&data)
 if err!=nil || tx.Commit(ctx)!=nil {writeJSONError(w,409,"no eligible payment quote");return}
 writeJSON(w,200,data)
}

type PaymentProvider interface{
 Bind(context.Context,pgx.Tx,uuid.UUID,[]uuid.UUID,string,string)error
}
type ManualCard struct{}
func(ManualCard) Bind(ctx context.Context,tx pgx.Tx,user uuid.UUID,ids []uuid.UUID,token,discount string)error{
 var active bool
 if err:=tx.QueryRow(ctx,financeLive).Scan(&active);err!=nil{return err}
 if token=="" && !active{return nil}
 quote,err:=uuid.Parse(token)
 if err!=nil||!active{return errors.New("invalid quote")}
 _,err=tx.Exec(ctx,"SELECT financial_bind($1,$2,$3,$4)",quote,user,ids,strings.TrimSpace(discount))
 return err
}
func bindCard(r *http.Request,tx pgx.Tx,user uuid.UUID,ids []uuid.UUID)error{
 var provider PaymentProvider=ManualCard{}
 return provider.Bind(r.Context(),tx,user,ids,r.FormValue("quoteId"),r.FormValue("discountCode"))
}
