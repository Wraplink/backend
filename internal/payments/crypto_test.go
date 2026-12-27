package payments

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"backend/internal/requestcontext"
	"backend/internal/subscriptions"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

var testPolicy = CryptoPolicy{true, "USDT-TRON", "USD", "100", "100000", "BTCPay", 15, 30, 60}

func verified() Evidence {
	return Evidence{Method: "USDT-TRON", Contract: tronToken, Address: "merchant", Paid: "10.000000", Transactions: []string{strings.Repeat("a", 64)}, Confirmations: 30, Settled: true}
}
func TestCryptoTransitions(t *testing.T) {
	now := time.Now()
	q := CryptoQuote{"gw", "merchant", "10", "1", now.Add(time.Minute)}
	for _, c := range []struct {
		name, from, want string
		edit             func(*Evidence)
	}{
		{"success", "Pending", "Detected,Confirming,Confirmed,Completed", nil},
		{"duplicate", "Completed", "", nil},
		{"reorg", "Completed", "Manual Review", func(e *Evidence) { e.Reorg = true }},
		{"lost confirmations", "Completed", "Manual Review", func(e *Evidence) { e.Confirmations = 2 }},
		{"network", "Pending", "Manual Review", func(e *Evidence) { e.Method = "USDT-ETHEREUM" }},
		{"contract", "Pending", "Manual Review", func(e *Evidence) { e.Contract = "counterfeit" }},
		{"recipient", "Pending", "Manual Review", func(e *Evidence) { e.Address = "other" }},
		{"short", "Pending", "Detected,Underpaid", func(e *Evidence) { e.Paid = "9.999999" }},
		{"excess", "Pending", "Detected,Overpaid", func(e *Evidence) { e.Paid = "10.000001" }},
		{"late", "Pending", "Manual Review", func(e *Evidence) { e.Late = true }},
		{"expired", "Expired", "Manual Review", nil},
		{"refund terminal", "Refunded", "", nil},
		{"insufficient", "Pending", "Detected,Confirming", func(e *Evidence) { e.Confirmations = 29 }},
		{"manual", "Manual Review", "", nil},
		{"unsettled", "Confirming", "", func(e *Evidence) { e.Settled = false }},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := verified()
			if c.edit != nil {
				c.edit(&e)
			}
			if got := strings.Join(transitions(c.from, testPolicy, q, e, now), ","); got != c.want {
				t.Fatal(got)
			}
		})
	}
	e := verified()
	e.Paid = "0"
	e.Transactions = nil
	e.Settled = false
	if !slices.Equal(transitions("Pending", testPolicy, q, e, q.Expires), []string{"Expired"}) {
		t.Fatal("expiry")
	}
	e = verified()
	e.Paid = "9.999999"
	if !slices.Equal(transitions("Underpaid", testPolicy, q, e, q.Expires), []string{"Manual Review"}) {
		t.Fatal("partial payment at expiry")
	}
	if len(edges) != 11 {
		t.Fatal("state count")
	}
	for state, next := range edges {
		for _, v := range next {
			if _, ok := edges[v]; !ok || v == state || v == "Completed" && state != "Confirmed" {
				t.Fatal(state, v)
			}
		}
	}
}
func TestCryptoFees(t *testing.T) {
	p := testPolicy
	if !withinLimits(100, p) || withinLimits(99, p) || withinLimits(1<<63-1, p) {
		t.Fatal("minor unit limits")
	}
	for _, s := range []string{"1e3", "-1", "1/2", "NaN", ""} {
		if decimal(s) != nil {
			t.Fatal(s)
		}
	}
}
func signTest(body, secret string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(body))
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}
func TestCryptoWebhookAuthentication(t *testing.T) {
	b := &BTCPay{secret: "test-only-credential"}
	body := `{"invoiceId":"abc","deliveryId":"xyz","originalDeliveryId":"bad id"}`
	req := httptest.NewRequest("POST", "/", strings.NewReader(body))
	req.Header.Set("BTCPay-Sig", signTest(body, b.secret))
	recorder := httptest.NewRecorder()
	(&Handler{gateway: b}).CryptoWebhook(recorder, req)
	if recorder.Code != 400 {
		t.Fatal("invalid replay identifier", recorder.Code)
	}
	sig := signTest("{}", b.secret)
	if !b.Authenticate([]byte("{}"), sig) || b.Authenticate([]byte("{ }"), sig) {
		t.Fatal("raw body signature")
	}
	h := Handler{gateway: b}
	w := httptest.NewRecorder()
	h.CryptoWebhook(w, httptest.NewRequest("POST", "/", strings.NewReader("{}")))
	if w.Code != 401 {
		t.Fatal(w.Code)
	}
}
func TestGreenfieldSnapshot(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	rate := "1"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "token mock" {
			t.Error("wrong credentials")
		}
		if strings.HasSuffix(r.URL.Path, "payment-methods") {
			fmt.Fprintf(w, `[{"paymentMethodId":"USDT-TRON","destination":"TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t","amount":"10","due":"10","rate":"%s","paymentMethodFee":"0","paymentMethodPaid":"0"}]`, rate)
			return
		}
		fmt.Fprintf(w, `{"id":"gw","storeId":"store","currency":"USD","amount":"10.00","status":"New","metadata":{"orderId":"order"},"expirationTime":%d}`, now.Add(15*time.Minute).Unix())
	}))
	defer server.Close()
	b := BTCPay{recipients: map[string]bool{"TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t": true}, base: server.URL, store: "store", key: "mock", client: server.Client()}
	o := CryptoOrder{"order", 1000, testPolicy}
	q, err := b.Create(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	rate = "2"
	if _, err = b.Inspect(t.Context(), o, q); err != invalidCrypto {
		t.Fatal("changed snapshot accepted", err)
	}
	server.Close()
	if _, err = b.Inspect(t.Context(), o, q); err != unavailable {
		t.Fatal("downtime", err)
	}
}

type fakeCrypto struct {
	*BTCPay
	evidence Evidence
}

func (f fakeCrypto) Probe(context.Context, CryptoPolicy) error { return nil }
func (f fakeCrypto) Create(_ context.Context, o CryptoOrder) (CryptoQuote, error) {
	return CryptoQuote{o.ID, "merchant", fiat(o), "1", time.Now().Add(time.Minute)}, nil
}
func (f fakeCrypto) Inspect(context.Context, CryptoOrder, CryptoQuote) (Evidence, error) {
	return f.evidence, nil
}

// Run only against a disposable migrated database. This test changes checkout settings.
func TestCryptoCheckoutPostgres(t *testing.T) {
	dsn := os.Getenv("CRYPTO_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires disposable crypto test database")
	}
	ctx := t.Context()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	user, plan, sub := uuid.New(), uuid.New(), uuid.New()
	exec("INSERT INTO users(id,email,full_name,account_status,email_verified) VALUES($1,$2,'test','active',true)", user, user.String()+"@example.invalid")
	exec("INSERT INTO plans(id,code,name,price_minor,currency,duration_days,data_limit_bytes,active) VALUES($1,$2,'test',1000,'USD',30,100,true)", plan, plan.String())
	exec("INSERT INTO user_subscriptions(id,user_id,plan_id,plan_code,plan_name,price_minor,currency,duration_days,data_limit_bytes) VALUES($1,$2,$3,$4,'test',1000,'USD',30,100)", sub, user, plan, plan.String())
	exec("UPDATE financial_currency SET enabled=true,is_default=true,is_base=true WHERE code='USD'")
	exec("INSERT INTO financial_method(method,currency,gateway_code,gateway_decimals) VALUES('crypto','USD','USD',2) ON CONFLICT DO NOTHING")
	exec("UPDATE financial_settings SET multicurrency=true,tax_enabled=true,fees_enabled=true")
	exec("INSERT INTO financial_tax(name,enabled,bps,inclusive,tax_fee) VALUES('test',true,1000,false,false)")
	exec("INSERT INTO financial_fee(currency,method,enabled,fixed_minor,basis,payer) VALUES('USD','crypto',true,13,'order','customer')")
	exec("UPDATE crypto_settings SET policy=$1", testPolicy)
	exec("UPDATE payment_method_settings SET enabled=true WHERE method='crypto'")
	h := NewHandler(NewService(NewRepository(db)))
	f := fakeCrypto{&BTCPay{secret: "test-only-credential"}, verified()}
	exec("INSERT INTO discount_codes(code,discount_type,discount_value,assigned_user_id,max_redemptions) VALUES('CRYPTO25','percent',2500,$1,1)", user)
	// 1000 less 25%, plus 10% tax and a fixed 13 minor unit fee.
	f.evidence.Paid = "8.380000"
	f.evidence.Transactions = []string{sub.String()}
	h.gateway = f
	var id uuid.UUID
	for range 2 {
		r := httptest.NewRequest("POST", "/", strings.NewReader(fmt.Sprintf(`{"subscriptionId":"%s","method":"USDT-TRON","currency":"USD","discountCode":" crypto25 "}`, sub))).WithContext(requestcontext.WithUserID(ctx, user))
		w := httptest.NewRecorder()
		h.CryptoCreate(w, r)
		var data struct{ ID uuid.UUID }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &data) != nil || data.ID == uuid.Nil || id != uuid.Nil && id != data.ID {
			t.Fatal(w.Code, w.Body.String())
		}
		id = data.ID
	}
	orders := subscriptions.NewRepository(db)
	if changed, err := orders.CancelPending(ctx, user, sub); err != nil || changed {
		t.Fatal("cancelled a payable invoice", err)
	}
	body := fmt.Sprintf(`{"invoiceId":"%s","deliveryId":"%s"}`, id, id)
	for range 2 {
		r := httptest.NewRequest("POST", "/", strings.NewReader(body))
		r.Header.Set("BTCPay-Sig", signTest(body, f.secret))
		w := httptest.NewRecorder()
		h.CryptoWebhook(w, r)
		if w.Code != 204 {
			t.Fatal(w.Code)
		}
	}
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			if err := h.reconcile(ctx, id, nil); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	var ok bool
	if err = db.QueryRow(ctx, `SELECT (SELECT count(*) FROM financial_report r JOIN financial_attempt a ON a.id=r.id WHERE a.subscription_id=$1 AND r.tax_minor=75 AND r.customer_fee=13 AND r.total_minor=838)=1
 AND (SELECT count(*) FROM discount_redemptions r JOIN discount_codes d ON d.id=r.discount_id WHERE r.subscription_id=$1 AND r.amount_minor=250 AND d.redemptions=1)=1
 AND (SELECT count(*) FROM financial_capture c JOIN financial_attempt a ON a.id=c.attempt_id WHERE a.subscription_id=$1)=1 AND (SELECT count(*) FROM payments WHERE subscription_id=$1)=1 AND (SELECT status FROM user_subscriptions WHERE id=$1)='active' AND (SELECT count(*) FROM crypto_audit WHERE invoice_id=$2 AND event='Completed')=1 AND (SELECT count(*) FROM crypto_deliveries WHERE delivery=$3)=1`, sub, id, id.String()).Scan(&ok); err != nil || !ok {
		t.Fatal("settlement invariant", err)
	}
	for _, change := range []string{"rate=rate+1", "due=due+1", "address='changed'", "total=total+1", "settled_at=NULL"} {
		if _, err := db.Exec(ctx, "UPDATE crypto_invoices SET "+change+" WHERE id=$1", id); err == nil {
			t.Fatal("changed immutable settlement", change)
		}
	}
	// Factory reset disables the shared method even if a saved policy was enabled.
	exec("UPDATE payment_method_settings SET enabled=false WHERE method='crypto'")
	if p, err := h.policy(ctx); err != nil || p.Enabled {
		t.Fatal("reset bypassed", err)
	}
	exec("UPDATE payment_method_settings SET enabled=true WHERE method='crypto'")
	// A different order cannot claim a transfer already captured on this network.
	f.evidence.Paid = "11.130000"
	h.gateway = f
	second := uuid.New()
	exec("INSERT INTO user_subscriptions(id,user_id,plan_id,plan_code,plan_name,price_minor,currency,duration_days,data_limit_bytes) SELECT $1,user_id,plan_id,plan_code,plan_name,price_minor,currency,duration_days,data_limit_bytes FROM user_subscriptions WHERE id=$2", second, sub)
	r := httptest.NewRequest("POST", "/", strings.NewReader(fmt.Sprintf(`{"subscriptionId":"%s","method":"USDT-TRON","currency":"USD"}`, second))).WithContext(requestcontext.WithUserID(ctx, user))
	w := httptest.NewRecorder()
	h.CryptoCreate(w, r)
	var other struct{ ID uuid.UUID }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &other) != nil || other.ID == uuid.Nil {
		t.Fatal(w.Code, w.Body.String())
	}
	if err = h.reconcile(ctx, other.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow(ctx, `SELECT state='Manual Review' AND settled_at IS NULL
 AND NOT EXISTS(SELECT FROM payments WHERE subscription_id=$2)
 AND (SELECT status FROM user_subscriptions WHERE id=$2)='pending_payment'
 AND (SELECT count(*) FROM crypto_transfers WHERE invoice_id=$3)=1 FROM crypto_invoices WHERE id=$1`, other.ID, second, id).Scan(&ok); err != nil || !ok {
		t.Fatal("duplicate transfer was not isolated", err)
	}
	f.evidence.Reorg = true
	h.gateway = f
	if err = h.reconcile(ctx, id, nil); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow(ctx, "SELECT state='Manual Review' FROM crypto_invoices WHERE id=$1", id).Scan(&ok); err != nil || !ok {
		t.Fatal("reorg", err)
	}
	if changed, err := orders.CancelPending(ctx, user, second); err != nil || changed {
		t.Fatal("cancelled a disputed invoice", err)
	}
	for _, step := range []struct {
		amount int
		want   string
	}{{300, "Manual Review"}, {538, "Refunded"}} {
		exec("INSERT INTO financial_refund(attempt_id,reference,currency,amount_minor) SELECT id,$2,'USD',$3 FROM financial_attempt WHERE subscription_id=$1", sub, uuid.NewString(), step.amount)
		var state string
		if err = db.QueryRow(ctx, "SELECT state FROM crypto_invoices WHERE id=$1", id).Scan(&state); err != nil || state != step.want {
			t.Fatalf("refund state %s: %v", state, err)
		}
	}
	if err = db.QueryRow(ctx, "SELECT count(*)=1 FROM crypto_audit WHERE invoice_id=$1 AND event='Refunded'", id).Scan(&ok); err != nil || !ok {
		t.Fatal("refund audit", err)
	}
	third := uuid.New()
	exec("INSERT INTO user_subscriptions(id,user_id,plan_id,plan_code,plan_name,price_minor,currency,duration_days,data_limit_bytes) SELECT $1,user_id,plan_id,plan_code,plan_name,price_minor,currency,duration_days,data_limit_bytes FROM user_subscriptions WHERE id=$2", third, second)
	order, _, err := h.reserve(ctx, user, third, "", testPolicy)
	if err != nil {
		t.Fatal(err)
	}
	exec("UPDATE crypto_invoices SET state='Expired' WHERE id=$1", uuid.MustParse(order.ID))
	if changed, err := orders.CancelPending(ctx, user, third); err != nil || !changed {
		t.Fatal("expired order cancellation", err)
	}
	if changed, err := orders.CancelPending(ctx, user, third); err != nil || changed {
		t.Fatal("duplicate cancellation", err)
	}
}

func TestTRONReceiptVerification(t *testing.T) {
	for _, scenario := range []string{"valid", "stale head", "reorg", "wrong asset", "wrong address", "wrong network", "wrong amount", "removed", "index", "duplicate", "late", "tx index", "tx position", "log transaction", "log position", "log block", "duplicate index", "missing index", "block height", "wrong receipt", "future block", "malformed block hash"} {
		t.Run(scenario, func(t *testing.T) {
			hash := strings.Repeat("a", 64)
			blockHash := "0x" + strings.Repeat("b", 64)
			if scenario == "malformed block hash" {
				blockHash = "0x123"
			}
			address := "TLa2f6VPqDgRE67v1736s7bJ8Ray5wYjU7"
			recipient := tronAddress(address)
			if recipient == "" || tronAddress("TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t") != tronToken {
				t.Fatal("base58check")
			}
			now := time.Now().Truncate(time.Second)
			expires := now.Add(10 * time.Minute)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/invoices/gw" {
					fmt.Fprintf(w, `{"id":"gw","storeId":"store","currency":"USD","amount":"10","status":"Settled","expirationTime":%d,"metadata":{"orderId":"order"}}`, expires.Unix())
					return
				}
				if strings.HasSuffix(r.URL.Path, "payment-methods") {
					payment := fmt.Sprintf(`{"id":"%s-0x1-log-3","destination":"%s","receivedDate":%d,"status":"Settled","value":"10"}`, hash, address, now.Unix())
					if scenario == "duplicate" {
						payment += "," + payment
					}
					fmt.Fprintf(w, `[{"paymentMethodId":"USDT-TRON","destination":"%s","amount":"10","rate":"1","paymentMethodFee":"0","paymentMethodPaid":"10","payments":[%s]}]`, address, payment)
					return
				}
				if r.Header.Get("Authorization") != "" {
					t.Error("gateway token leaked to RPC")
				}
				var input struct {
					Method string
					Params []any
				}
				if json.NewDecoder(r.Body).Decode(&input) != nil {
					t.Error("bad request")
					return
				}
				var out any
				switch input.Method {
				case "eth_chainId":
					out = "0x2b6653dc"
					if scenario == "wrong network" {
						out = "0x1"
					}

				case "eth_getBlockByNumber":
					if len(input.Params) > 0 && input.Params[0] == "latest" {
						stamp := now.Unix()
						if scenario == "stale head" {
							stamp -= 120
						}
						out = map[string]any{"number": "0x81", "timestamp": fmt.Sprintf("0x%x", stamp)}
						break
					}
					h := blockHash
					if scenario == "reorg" {
						h = "0x" + strings.Repeat("c", 64)
					}
					stamp := now.Unix()
					if scenario == "future block" {
						stamp += 120
					}
					if scenario == "late" {
						stamp = expires.Unix()
					}
					txID, height := "0x"+hash, "0x64"
					if scenario == "tx position" {
						txID = "other"
					}
					if scenario == "block height" {
						height = "0x63"
					}
					out = map[string]any{"hash": h, "timestamp": fmt.Sprintf("0x%x", stamp), "number": height, "transactions": []string{"other", txID}}
				case "eth_getTransactionReceipt":
					asset, to, value, idx := tronToken, recipient, 10000000, "0x3"
					if scenario == "wrong asset" {
						asset = recipient
					}
					if scenario == "wrong address" {
						to = tronToken
					}
					if scenario == "wrong amount" {
						value--
					}
					if scenario == "index" {
						idx = "0x4"
					}
					entry := map[string]any{"transactionHash": "0x" + hash, "transactionIndex": "0x1", "blockHash": blockHash, "blockNumber": "0x64",
						"logIndex": idx, "address": "0x" + asset, "removed": scenario == "removed", "data": fmt.Sprintf("0x%064x", value), "topics": []string{"0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef", "0x" + strings.Repeat("0", 64), "0x" + strings.Repeat("0", 24) + to}}
					tx, position := "0x"+hash, "0x1"
					logs := []any{entry}
					switch scenario {
					case "tx index":
						position = "0x0"
					case "wrong receipt":
						tx = "other"
					case "log transaction":
						entry["transactionHash"] = "other"
					case "log position":
						entry["transactionIndex"] = "0x2"
					case "log block":
						entry["blockHash"] = "other"
					case "missing index":
						delete(entry, "logIndex")
					case "duplicate index":
						logs = append(logs, entry)
					}
					out = map[string]any{"transactionHash": tx, "transactionIndex": position, "blockHash": blockHash, "blockNumber": "0x64", "status": "0x1", "logs": logs}
				}
				json.NewEncoder(w).Encode(map[string]any{"result": out})
			}))
			defer srv.Close()
			b := BTCPay{base: srv.URL, node: srv.URL, store: "store", key: "mock", client: srv.Client(), recipients: map[string]bool{address: true}}
			e, err := b.Inspect(t.Context(), CryptoOrder{"order", 1000, testPolicy}, CryptoQuote{"gw", address, "10", "1", expires})
			if scenario == "valid" {
				if err != nil || !e.Settled || e.Paid != "10.000000" || e.Confirmations != 30 {
					t.Fatal(e, err)
				}
			} else if err == nil {
				t.Fatal("accepted invalid evidence", e)
			}
		})
	}
}
