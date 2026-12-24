package payments

import (
 "backend/internal/requestcontext"
 "bytes"
 "context"
 "encoding/json"
 "fmt"
 "mime/multipart"
 "net/http"
 "net/http/httptest"
 "os"
 "strings"
 "sync"
 "testing"

 "github.com/go-chi/chi/v5"
 "github.com/google/uuid"
 "github.com/jackc/pgx/v5/pgxpool"
)

// Uses a private CI database because approved receipts must survive test transactions.
func TestFinanceHTTP(t *testing.T) {
 dsn:=os.Getenv("FINANCE_HTTP_TEST_DATABASE_URL")
 if dsn==""{t.Skip("requires isolated finance HTTP database")}
 ctx:=context.Background()
 db,err:=pgxpool.New(ctx,dsn);if err!=nil{t.Fatal(err)};defer db.Close()
 var database string
 if db.QueryRow(ctx,"SELECT current_database()").Scan(&database)!=nil||database!="wraplink_finance_http"{t.Fatal("requires disposable wraplink_finance_http")}
 run:=func(query string,args ...any){t.Helper();if _,e:=db.Exec(ctx,query,args...);e!=nil{t.Fatal(e)}}
 customer,admin,plan,card:=uuid.New(),uuid.New(),uuid.New(),uuid.New()
 for _,id:=range []uuid.UUID{customer,admin}{
  run("INSERT INTO users(id,email,full_name,account_status,email_verified) VALUES($1,$2,'test','active',true)",id,id.String()+"@example.test")
 }
 run("INSERT INTO admin_section_permissions(user_id,permission) SELECT $1,unnest(ARRAY['receipts_decide','currencies_manage','rates_manage','tax_manage','fees_manage','financial_reports_view'])",admin)
 run("INSERT INTO plans(id,code,name,price_minor,currency,duration_days,data_limit_bytes) VALUES($1,'finance_http','test',10000,'IRR',30,100)",plan)
 run("INSERT INTO payment_cards(id,card_number,cardholder_name,bank_name) VALUES($1,'0000000000000001','Test','Test')",card)
 h:=NewHandler(NewService(NewRepository(db)))
 router:=chi.NewRouter()
 router.Put("/config/{resource}",h.FinanceAdmin)
 router.Post("/quote",h.FinanceQuote)
 router.Post("/start/{quoteID}",h.StartTransfer)
 router.Post("/receipt/{subscriptionID}",h.SubmitCardReceipt)
 router.Post("/review/{receiptID}",h.ReviewReceipt)
 router.Get("/report",h.FinanceReport)
 call:=func(id uuid.UUID,method,path,body,mime string)*httptest.ResponseRecorder{
  req:=httptest.NewRequest(method,path,strings.NewReader(body)).WithContext(requestcontext.WithUserID(ctx,id))
  req.Header.Set("Content-Type",mime)
  out:=httptest.NewRecorder();router.ServeHTTP(out,req);return out
 }
 check:=func(id uuid.UUID,method,path,body string,want int)string{
  t.Helper();out:=call(id,method,path,body,"application/json")
  if out.Code!=want{t.Fatalf("%s got %d: %s",path,out.Code,out.Body.String())}
  return out.Body.String()
 }
 purchase:=func(token string,expected string){
  t.Helper()
  sub:=uuid.New()
  run("INSERT INTO user_subscriptions(id,user_id,plan_id,plan_code,plan_name,price_minor,currency,duration_days,data_limit_bytes) VALUES($1,$2,$3,'finance_http','test',10000,'IRR',30,100)",sub,customer,plan)
  var buf bytes.Buffer
  form:=multipart.NewWriter(&buf)
  form.WriteField("paymentCardId",card.String())
  form.WriteField("quoteId",token)
  file,e:=form.CreateFormFile("receipt","test.pdf");if e!=nil{t.Fatal(e)}
  file.Write([]byte("%PDF-1.4\nverified test"));form.Close()
  res:=call(customer,"POST","/receipt/"+sub.String(),buf.String(),form.FormDataContentType())
  var receipt struct{ID string}
  if res.Code!=201||json.Unmarshal(res.Body.Bytes(),&receipt)!=nil{t.Fatalf("receipt %d %s",res.Code,res.Body.String())}
  path:="/review/"+receipt.ID
  if token!=""{check(admin,"POST",path,`{"decision":"approved","verifiedMinor":"1","verifiedCurrency":"IRR"}`,409)}
  var status string
  if db.QueryRow(ctx,"SELECT status FROM user_subscriptions WHERE id=$1",sub).Scan(&status)!=nil||status!="pending_payment"{t.Fatal("premature activation")}
  body:=`{"decision":"approved"}`
  if token!=""{body=fmt.Sprintf(`{"decision":"approved","verifiedMinor":"%s","verifiedCurrency":"USD"}`,expected)}
  var wg sync.WaitGroup
  results:=make(chan int,2)
  for i:=0;i<2;i++{wg.Add(1);go func(){defer wg.Done();results<-call(admin,"POST",path,body,"application/json").Code}()}
  wg.Wait()
  first,second:=<-results,<-results
  if !(first==200&&second==409||first==409&&second==200){t.Fatalf("review race: %d %d",first,second)}
  var count int
  if db.QueryRow(ctx,"SELECT count(*) FROM payments WHERE subscription_id=$1 AND status='succeeded' AND amount_minor::text=$2",sub,expected).Scan(&count)!=nil||count!=1{t.Fatal("missing or duplicate payment")}
 }
 purchase("","10000")
 check(customer,"PUT","/config/tax",`{}`,403)
 check(customer,"GET","/report","",403)
 run("UPDATE financial_currency SET enabled=true,is_default=code='USD',is_base=code='IRR' WHERE code IN ('IRR','USD')")
 save:=func(key,body string){t.Helper();check(admin,"PUT","/config/"+key,body,204)}
 save("methods",`{"method":"card","currency":"USD","gateway_code":"USD","gateway_decimals":"2","unit_divisor":"1","min_units":"1","max_units":"1000000","enabled":"true"}`)
 save("rates",`{"base":"IRR","currency":"USD","rate":"0.001","effective":"","hours":"24"}`)
 save("tax",`{"name":"test","jurisdiction":"","bps":"1000","inclusive":"false","tax_fee":"false","enabled":"true","starts":"","ends":""}`)
 save("fees",`{"currency":"USD","method":"card","fixed_minor":"25","bps":"0","minimum_minor":"0","maximum_minor":"","basis":"order","payer":"customer","enabled":"true","starts":"","ends":""}`)
 for _,flag:=range []string{"multicurrency","tax_enabled","fees_enabled"}{save(flag,`{"enabled":"true"}`)}
 check(customer,"POST","/quote",`{"codes":["finance_http"],"currency":"USD","amount":"1"}`,400)
 raw:=check(customer,"POST","/quote",`{"codes":["finance_http"],"currency":"USD"}`,200)
 var quote struct{ID,Total string}
 if json.Unmarshal([]byte(raw),&quote)!=nil||quote.Total!="1125"{t.Fatal(raw)}
 start:=fmt.Sprintf(`{"cardId":"%s"}`,card)
 check(customer,"POST","/start/"+quote.ID,start,204)
 check(customer,"POST","/start/"+quote.ID,start,204)
 purchase(quote.ID,"1125")
 check(admin,"GET","/report?currency=USD&method=card_to_card&status=succeeded","",200)
}
