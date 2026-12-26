package payments

import (
	"backend/internal/requestcontext"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Uses a private CI database because approved receipts must survive test transactions.
func TestFinanceHTTP(t *testing.T) {
	dsn := os.Getenv("FINANCE_HTTP_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated finance HTTP database")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var database string
	if db.QueryRow(ctx, "SELECT current_database()").Scan(&database) != nil || database != "wraplink_finance_http" {
		t.Fatal("requires disposable wraplink_finance_http")
	}
	run := func(query string, args ...any) {
		t.Helper()
		if _, e := db.Exec(ctx, query, args...); e != nil {
			t.Fatal(e)
		}
	}
	customer, admin, plan, card := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	for _, id := range []uuid.UUID{customer, admin} {
		run("INSERT INTO users(id,email,full_name,account_status,email_verified) VALUES($1,$2,'test','active',true)", id, id.String()+"@example.test")
	}
	run("INSERT INTO admin_section_permissions(user_id,permission) SELECT $1,unnest(ARRAY['receipts_decide','currencies_manage','rates_manage','tax_manage','fees_manage','financial_reports_view'])", admin)
	run("INSERT INTO plans(id,code,name,price_minor,currency,duration_days,data_limit_bytes) VALUES($1,'finance_http','test',10000,'IRR',30,100)", plan)
	run("INSERT INTO payment_cards(id,card_number,cardholder_name,bank_name) VALUES($1,'0000000000000001','Test','Test')", card)
	h := NewHandler(NewService(NewRepository(db)))
	router := chi.NewRouter()
	router.Put("/config/{resource}", h.FinanceAdmin)
	router.Post("/quote", h.FinanceQuote)
	router.Post("/start/{quoteID}", h.StartTransfer)
	router.Post("/receipt/{subscriptionID}", h.SubmitCardReceipt)
	router.Post("/review/{receiptID}", h.ReviewReceipt)
	router.Get("/report", h.FinanceReport)
	router.Get("/preference", h.FinancePreference)
	router.Put("/preference", h.FinancePreference)
	router.Post("/subtotal", h.FinanceSubtotal)
	call := func(id uuid.UUID, method, path, body, mime string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(requestcontext.WithUserID(ctx, id))
		req.Header.Set("Content-Type", mime)
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		return out
	}
	check := func(id uuid.UUID, method, path, body string, want int) string {
		t.Helper()
		out := call(id, method, path, body, "application/json")
		if out.Code != want {
			t.Fatalf("%s got %d: %s", path, out.Code, out.Body.String())
		}
		return out.Body.String()
	}
	purchase := func(token string, expected string) {
		t.Helper()
		sub := uuid.New()
		run("INSERT INTO user_subscriptions(id,user_id,plan_id,plan_code,plan_name,price_minor,currency,duration_days,data_limit_bytes) VALUES($1,$2,$3,'finance_http','test',10000,'IRR',30,100)", sub, customer, plan)
		var buf bytes.Buffer
		form := multipart.NewWriter(&buf)
		form.WriteField("paymentCardId", card.String())
		form.WriteField("quoteId", token)
		file, e := form.CreateFormFile("receipt", "test.pdf")
		if e != nil {
			t.Fatal(e)
		}
		file.Write([]byte("%PDF-1.4\nverified test"))
		form.Close()
		res := call(customer, "POST", "/receipt/"+sub.String(), buf.String(), form.FormDataContentType())
		var receipt struct{ ID string }
		if res.Code != 201 || json.Unmarshal(res.Body.Bytes(), &receipt) != nil {
			t.Fatalf("receipt %d %s", res.Code, res.Body.String())
		}
		path := "/review/" + receipt.ID
		if token != "" {
			check(admin, "POST", path, `{"decision":"approved","verifiedMinor":"1","verifiedCurrency":"IRR"}`, 409)
		}
		var status string
		if db.QueryRow(ctx, "SELECT status FROM user_subscriptions WHERE id=$1", sub).Scan(&status) != nil || status != "pending_payment" {
			t.Fatal("premature activation")
		}
		body := `{"decision":"approved"}`
		if token != "" {
			body = fmt.Sprintf(`{"decision":"approved","verifiedMinor":"%s","verifiedCurrency":"USD"}`, expected)
		}
		var wg sync.WaitGroup
		results := make(chan int, 2)
		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func() { defer wg.Done(); results <- call(admin, "POST", path, body, "application/json").Code }()
		}
		wg.Wait()
		first, second := <-results, <-results
		if !(first == 200 && second == 409 || first == 409 && second == 200) {
			t.Fatalf("review race: %d %d", first, second)
		}
		var count int
		if db.QueryRow(ctx, "SELECT count(*) FROM payments WHERE subscription_id=$1 AND status='succeeded' AND amount_minor::text=$2", sub, expected).Scan(&count) != nil || count != 1 {
			t.Fatal("missing or duplicate payment")
		}
	}
	if !strings.Contains(check(customer, "POST", "/subtotal", `{"codes":["finance_http","finance_http"],"currency":"IRR"}`, 200), "20000") {
		t.Fatal("incorrect legacy subtotal")
	}
	purchase("", "10000")
	check(customer, "PUT", "/config/tax", `{}`, 403)
	check(customer, "GET", "/report", "", 403)
	run("UPDATE financial_currency SET enabled=true,is_default=code='USD',is_base=code='IRR' WHERE code IN ('IRR','USD')")
	save := func(key, body string) { t.Helper(); check(admin, "PUT", "/config/"+key, body, 204) }
	save("methods", `{"method":"card","currency":"USD","gateway_code":"USD","gateway_decimals":"2","unit_divisor":"1","min_units":"1","max_units":"1000000","enabled":"true"}`)
	save("rates", `{"base":"IRR","currency":"USD","rate":"0.001","effective":"","hours":"24"}`)
	save("tax", `{"name":"test","jurisdiction":"","bps":"1000","inclusive":"false","tax_fee":"false","enabled":"true","starts":"","ends":""}`)
	save("fees", `{"currency":"USD","method":"card","fixed_minor":"25","bps":"0","minimum_minor":"0","maximum_minor":"","basis":"order","payer":"customer","enabled":"true","starts":"","ends":""}`)
	for _, flag := range []string{"multicurrency", "tax_enabled", "fees_enabled"} {
		save(flag, `{"enabled":"true"}`)
	}
	check(customer, "POST", "/quote", `{"codes":["finance_http"],"currency":"USD","amount":"1"}`, 400)
	check(customer, "PUT", "/preference", `{"currency":"USD"}`, 204)
	check(customer, "PUT", "/preference", `{"currency":"EUR"}`, 409)
	if !strings.Contains(check(customer, "GET", "/preference", "", 200), "USD") {
		t.Fatal("currency preference not retained")
	}
	// A discounted quote must use the same snapshot and only one pool connection.
	run("INSERT INTO discount_codes(code,discount_type,discount_value) VALUES('QUOTE25','percent',2500)")
	cfg := db.Config()
	cfg.MaxConns = 1
	cfg.MinConns = 0
	single, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer single.Close()
	limited, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req := httptest.NewRequest("POST", "/quote", strings.NewReader(`{"codes":["finance_http"],"currency":"USD","discount":"QUOTE25"}`)).WithContext(requestcontext.WithUserID(limited, customer))
	rec := httptest.NewRecorder()
	NewHandler(NewService(NewRepository(single))).FinanceQuote(rec, req)
	var discounted struct{ Discount, Tax, Fee, Total string }
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &discounted) != nil || discounted.Discount != "250" || discounted.Tax != "75" || discounted.Fee != "25" || discounted.Total != "850" {
		t.Fatal("single connection financial quote", rec.Code, rec.Body.String())
	}
	raw := check(customer, "POST", "/quote", `{"codes":["finance_http"],"currency":"USD"}`, 200)
	var quote struct{ ID, Total string }
	if json.Unmarshal([]byte(raw), &quote) != nil || quote.Total != "1125" {
		t.Fatal(raw)
	}
	start := fmt.Sprintf(`{"cardId":"%s"}`, card)
	check(customer, "POST", "/start/"+quote.ID, start, 204)
	check(customer, "POST", "/start/"+quote.ID, start, 204)
	purchase(quote.ID, "1125")
	var order string
	if err = db.QueryRow(ctx, "SELECT s.order_number::text FROM user_subscriptions s JOIN financial_attempt a ON a.subscription_id=s.id WHERE a.quote_id=$1", uuid.MustParse(quote.ID)).Scan(&order); err != nil {
		t.Fatal(err)
	}
	refund := fmt.Sprintf(`{"order_number":"%s","reference":"refund-one","currency":"USD","amount_minor":"125"}`, order)
	check(customer, "PUT", "/config/refunds", refund, 403)
	save("refunds", refund)
	check(admin, "PUT", "/config/refunds", refund, 409)
	save("refunds", fmt.Sprintf(`{"order_number":"%s","reference":"refund-two","currency":"USD","amount_minor":"1000"}`, order))
	settlement := fmt.Sprintf(`{"order_number":"%s","reference":"settled-once","settlement_currency":"IRR","settlement_minor":"10000","provider_fee_minor":"12","conversion_fee_minor":"2"}`, order)
	save("settlements", settlement)
	check(admin, "PUT", "/config/settlements", settlement, 409)
	report := check(admin, "GET", "/report?currency=USD&method=card_to_card&status=succeeded", "", 200)
	var rows struct {
		Amounts []struct{ Sales, Tax, Refunds, Settled string }
	}
	if json.Unmarshal([]byte(report), &rows) != nil || len(rows.Amounts) != 1 || rows.Amounts[0].Sales != "1000" || rows.Amounts[0].Tax != "100" || rows.Amounts[0].Refunds != "1125" || rows.Amounts[0].Settled != "10000" {
		t.Fatal(report)
	}
}
