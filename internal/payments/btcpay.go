package payments

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type BTCPay struct {
	recipients                     map[string]bool
	base, store, node, key, secret string
	client                         *http.Client
}

var missingReceipt = errors.New("receipt absent from node")
var unavailable = errors.New("gateway unavailable")
var safeID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,120}$`)

func configuredGateway() *BTCPay {
	if os.Getenv("WRAPLINK_CRYPTO_ENABLED") != "true" {
		return nil
	}
	b := &BTCPay{base: os.Getenv("BTCPAY_URL"), store: os.Getenv("BTCPAY_STORE"), node: os.Getenv("TRON_RPC_URL"), client: &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return unavailable }}}
	for _, endpoint := range []string{b.base, b.node} {
		u, err := url.Parse(endpoint)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return nil
		}
	}
	key, err := os.ReadFile("/run/secrets/btcpay_api")
	if err != nil {
		return nil
	}
	secret, err := os.ReadFile("/run/secrets/btcpay_webhook")
	if err != nil {
		return nil
	}
	b.recipients = make(map[string]bool)
	for _, recipient := range strings.Split(os.Getenv("TRON_RECEIVING_ADDRESSES"), ",") {
		recipient = strings.TrimSpace(recipient)
		if tronAddress(recipient) == "" || tronAddress(recipient) == tronToken {
			return nil
		}
		b.recipients[recipient] = true
	}
	b.key = strings.TrimSpace(string(key))
	b.secret = strings.TrimSpace(string(secret))
	if !safeID.MatchString(b.store) || b.key == "" || len(b.secret) < 16 {
		return nil
	}
	b.base = strings.TrimSuffix(b.base, "/") + "/api/v1"
	return b
}
func (b *BTCPay) Authenticate(body []byte, sig string) bool {
	if len(b.secret) < 16 {
		return false
	}
	mac := hmac.New(sha256.New, []byte(b.secret))
	mac.Write(body)
	return hmac.Equal([]byte(sig), []byte("sha256="+hex.EncodeToString(mac.Sum(nil))))
}
func (b *BTCPay) call(ctx context.Context, path string, input, out any) error {
	method := "GET"
	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return unavailable
		}
		body = bytes.NewReader(data)
		method = "POST"
	}
	endpoint := b.base + path
	if path == "" {
		endpoint = b.node
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return unavailable
	}
	if path != "" {
		req.Header.Set("Authorization", "token "+b.key)
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := b.client.Do(req)
	if err != nil {
		return unavailable
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return unavailable
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil || json.Unmarshal(data, out) != nil {
		return unavailable
	}
	return nil
}
func (b *BTCPay) rpc(ctx context.Context, method string, out any, params ...any) error {
	var reply struct {
		Result json.RawMessage
		Error  json.RawMessage
	}
	if params == nil {
		params = []any{}
	}
	if b.call(ctx, "", map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params}, &reply) != nil || len(reply.Error) > 0 {
		return unavailable
	}
	if string(reply.Result) == "null" && method == "eth_getTransactionReceipt" {
		return missingReceipt
	}
	if string(reply.Result) == "null" || json.Unmarshal(reply.Result, out) != nil {
		return unavailable
	}
	return nil
}
func (b *BTCPay) network(ctx context.Context) error {
	var id string
	if b.rpc(ctx, "eth_chainId", &id) != nil || id != "0x2b6653dc" {
		return unavailable
	}
	return nil
}
func (b *BTCPay) healthyTip(ctx context.Context) (uint64, error) {
	var block struct{ Timestamp, Number string }
	if b.network(ctx) != nil || b.rpc(ctx, "eth_getBlockByNumber", &block, "latest", false) != nil {
		return 0, unavailable
	}
	tip, err := receiptIndex(block.Number)
	stamp, stampErr := strconv.ParseInt(block.Timestamp, 0, 64)
	if err != nil || tip == 0 || stampErr != nil || stamp < time.Now().Unix()-60 || stamp > time.Now().Unix()+60 {
		return 0, unavailable
	}
	return tip, nil
}
func (b *BTCPay) Probe(ctx context.Context, p CryptoPolicy) error {
	var methods []struct {
		PaymentMethodID string
		Enabled         bool
	}
	if !p.valid() || b.call(ctx, "/stores/"+b.store+"/payment-methods", nil, &methods) != nil {
		return unavailable
	}
	for _, m := range methods {
		if m.Enabled && m.PaymentMethodID == p.Method {
			_, err := b.healthyTip(ctx)
			return err
		}
	}
	return unavailable
}

type gatewayInvoice struct {
	ID, StoreID, Currency, Amount, Status, AdditionalStatus string
	ExpirationTime                                          int64
	Metadata                                                struct{ OrderID string }
}
type gatewayMethod struct {
	PaymentMethodID, Destination, Amount, Rate, Due, PaymentMethodFee, PaymentMethodPaid string
	Payments                                                                             []struct {
		ID, Destination, Value, Status string
		ReceivedDate                   int64
	}
}

func fiat(o CryptoOrder) string {
	if o.Policy.Currency == "IRR" {
		return strconv.FormatInt(o.Minor, 10)
	}
	return big.NewRat(o.Minor, 100).FloatString(2)
}
func sameDecimal(a, b string) bool {
	x, y := decimal(a), decimal(b)
	return x != nil && y != nil && x.Cmp(y) == 0
}
func (b *BTCPay) method(ctx context.Context, o CryptoOrder, i gatewayInvoice) (gatewayMethod, error) {
	var ms []gatewayMethod
	if !safeID.MatchString(i.ID) || i.StoreID != b.store || i.Currency != o.Policy.Currency || i.Metadata.OrderID != o.ID || !sameDecimal(i.Amount, fiat(o)) {
		return gatewayMethod{}, invalidCrypto
	}
	if b.call(ctx, "/invoices/"+i.ID+"/payment-methods", nil, &ms) != nil {
		return gatewayMethod{}, unavailable
	}
	if len(ms) != 1 || ms[0].PaymentMethodID != o.Policy.Method || !sameDecimal(ms[0].PaymentMethodFee, "0") {
		return gatewayMethod{}, invalidCrypto
	}
	return ms[0], nil
}
func (b *BTCPay) Create(ctx context.Context, o CryptoOrder) (CryptoQuote, error) {
	var i gatewayInvoice
	body := map[string]any{"amount": fiat(o), "currency": o.Policy.Currency, "metadata": map[string]string{"orderId": o.ID}, "checkout": map[string]any{"paymentMethods": []string{o.Policy.Method}, "expirationMinutes": o.Policy.Minutes, "paymentTolerance": 0, "lazyPaymentMethods": false}}
	if err := b.call(ctx, "/stores/"+b.store+"/invoices", body, &i); err != nil {
		return CryptoQuote{}, err
	}
	m, err := b.method(ctx, o, i)
	if err != nil {
		return CryptoQuote{}, err
	}
	q := CryptoQuote{i.ID, m.Destination, m.Amount, m.Rate, time.Unix(i.ExpirationTime, 0)}
	due, rate := decimal(q.Due), decimal(q.Rate)
	if i.Status != "New" || !b.recipients[q.Address] || tronAddress(q.Address) == "" || due == nil || rate == nil || rate.Sign() <= 0 || due.Sign() <= 0 || !sameDecimal(q.Due, m.Due) || !sameDecimal(q.Due, due.FloatString(6)) || !q.Expires.After(time.Now()) || q.Expires.After(time.Now().Add(time.Duration(o.Policy.Minutes+1)*time.Minute)) {
		return CryptoQuote{}, invalidCrypto
	}
	expected := new(big.Rat).Quo(decimal(fiat(o)), rate)
	if new(big.Rat).Abs(expected.Sub(expected, due)).Cmp(big.NewRat(1, 1000000)) > 0 {
		return CryptoQuote{}, invalidCrypto
	}
	return q, nil
}

// Convert a Base58Check TRON destination into its 20-byte event address.
func tronAddress(s string) string {
	if len(s) != 34 {
		return ""
	}
	n := new(big.Int)
	for _, c := range s {
		v := strings.IndexRune("123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz", c)
		if v < 0 {
			return ""
		}
		n.Mul(n, big.NewInt(58))
		n.Add(n, big.NewInt(int64(v)))
	}
	raw := n.Bytes()
	if len(raw) != 25 || raw[0] != 65 {
		return ""
	}
	a := sha256.Sum256(raw[:21])
	d := sha256.Sum256(a[:])
	if !bytes.Equal(raw[21:], d[:4]) {
		return ""
	}
	return hex.EncodeToString(raw[1:21])
}

var hashPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

// The USDt plugin identifies a transfer by hash-transactionIndex-log-logIndex.
// Plain hashes and older IDs can only identify a single matching Transfer.
var transferID = regexp.MustCompile(`^(?:0x)?([a-f0-9]{64})(?:-(0x[a-f0-9]+|[0-9]+)(?:-log-([0-9]+))?)?$`)

// JSON-RPC quantities are hexadecimal. Greenfield also emits decimal indexes.
// Never interpret a decimal identifier with a leading zero as octal.
func receiptIndex(value string) (uint64, error) {
	if !strings.HasPrefix(value, "0x") || len(value) < 3 || (len(value) > 3 && value[2] == '0') {
		return 0, invalidCrypto
	}
	return strconv.ParseUint(value[2:], 16, 64)
}

func (b *BTCPay) transfer(ctx context.Context, id, addr string, tip uint64, index, logIndex string, start, end time.Time) (*big.Rat, int, error) {
	var receipt struct {
		Status, BlockNumber, BlockHash, TransactionHash, TransactionIndex string
		Logs                                                              []struct {
			Address, Data, LogIndex, TransactionHash, TransactionIndex, BlockHash, BlockNumber string
			Topics                                                                             []string
			Removed                                                                            bool
		}
	}
	if err := b.rpc(ctx, "eth_getTransactionReceipt", &receipt, "0x"+id); err != nil {
		return nil, 0, err
	}
	height, err := receiptIndex(receipt.BlockNumber)
	if err != nil || height == 0 || height > tip || receipt.Status != "0x1" || receipt.TransactionHash != "0x"+id || !strings.HasPrefix(receipt.BlockHash, "0x") || !hashPattern.MatchString(receipt.BlockHash[2:]) {
		return nil, 0, invalidCrypto
	}
	actual, err := receiptIndex(receipt.TransactionIndex)
	if err != nil {
		return nil, 0, invalidCrypto
	}
	if index != "" {
		base := 10
		if strings.HasPrefix(index, "0x") {
			base = 16
			index = index[2:]
		}
		expected, err := strconv.ParseUint(index, base, 64)
		if err != nil || expected != actual {
			return nil, 0, invalidCrypto
		}
	}
	var block struct {
		Hash, Timestamp, Number string
		Transactions            []string
	}
	if b.rpc(ctx, "eth_getBlockByNumber", &block, receipt.BlockNumber, false) != nil {
		return nil, 0, unavailable
	}
	stamp, err := strconv.ParseInt(block.Timestamp, 0, 64)
	if err != nil || stamp > time.Now().Unix()+60 || stamp < start.Unix() || stamp >= end.Unix() || block.Hash != receipt.BlockHash || block.Number != receipt.BlockNumber || actual >= uint64(len(block.Transactions)) || block.Transactions[actual] != receipt.TransactionHash {
		return nil, 0, invalidCrypto
	}
	sum := new(big.Int)
	indexes := make(map[uint64]bool)
	matched := false
	for _, l := range receipt.Logs {
		n, err := receiptIndex(l.LogIndex)
		if err != nil || indexes[n] || l.TransactionHash != receipt.TransactionHash || l.TransactionIndex != receipt.TransactionIndex || l.BlockHash != receipt.BlockHash || l.BlockNumber != receipt.BlockNumber || l.Removed {
			return nil, 0, invalidCrypto
		}
		indexes[n] = true
		if logIndex != "" && strconv.FormatUint(n, 10) != logIndex {
			continue
		}
		if l.Address != "0x"+tronToken || len(l.Topics) != 3 || l.Topics[0] != "0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef" || l.Topics[2] != "0x"+strings.Repeat("0", 24)+addr {
			continue
		}
		if matched || !strings.HasPrefix(l.Data, "0x") || !hashPattern.MatchString(l.Data[2:]) {
			return nil, 0, invalidCrypto
		}
		matched = true
		amount, _ := new(big.Int).SetString(l.Data[2:], 16)
		sum.Add(sum, amount)
	}
	if sum.Sign() <= 0 {
		return nil, 0, invalidCrypto
	}
	return new(big.Rat).SetFrac(sum, big.NewInt(1000000)), int(min(tip-height+1, 1000000)), nil
}
func (b *BTCPay) Inspect(ctx context.Context, o CryptoOrder, q CryptoQuote) (Evidence, error) {
	var i gatewayInvoice
	var e Evidence
	if !safeID.MatchString(q.Gateway) || b.call(ctx, "/invoices/"+q.Gateway, nil, &i) != nil {
		return e, unavailable
	}
	m, err := b.method(ctx, o, i)
	if err != nil {
		return e, err
	}
	if !b.recipients[q.Address] || i.ID != q.Gateway || i.ExpirationTime != q.Expires.Unix() || m.Destination != q.Address || !sameDecimal(m.Amount, q.Due) || !sameDecimal(m.Rate, q.Rate) || len(m.Payments) > 32 || i.Status == "Invalid" || i.AdditionalStatus == "Marked" {
		return e, invalidCrypto
	}
	e = Evidence{Method: m.PaymentMethodID, Address: m.Destination, Contract: tronToken, Paid: "0", Settled: i.Status == "Settled", Late: i.AdditionalStatus == "PaidLate"}
	if len(m.Payments) == 0 {
		if e.Settled || !sameDecimal(m.PaymentMethodPaid, "0") {
			return e, invalidCrypto
		}
		return e, nil
	}
	tip, err := b.healthyTip(ctx)
	if err != nil {
		return e, unavailable
	}
	seen := map[string]bool{}
	hashes := map[string]bool{}
	sum := new(big.Rat)
	e.Confirmations = 1000000
	for _, p := range m.Payments {
		parts := transferID.FindStringSubmatch(strings.ToLower(p.ID))
		if parts == nil {
			return e, invalidCrypto
		}
		id, index, logIndex := parts[1], parts[2], parts[3]
		key := id + ":" + logIndex
		if !hashPattern.MatchString(id) || seen[key] || (hashes[id] && (logIndex == "" || seen[id+":"])) || p.Destination != q.Address || p.ReceivedDate < q.Expires.Add(-time.Duration(o.Policy.Minutes)*time.Minute).Unix() || p.ReceivedDate > time.Now().Unix()+60 || p.Status == "Invalid" {
			return e, invalidCrypto
		}
		seen[key] = true
		amount, count, err := b.transfer(ctx, id, tronAddress(q.Address), tip, index, logIndex, q.Expires.Add(-time.Duration(o.Policy.Minutes)*time.Minute), q.Expires)
		if err != nil {
			return e, err
		}
		if !sameDecimal(amount.FloatString(6), p.Value) {
			return e, invalidCrypto
		}
		if p.ReceivedDate >= q.Expires.Unix() {
			e.Late = true
		}
		if p.Status != "Settled" {
			e.Settled = false
		}
		if !hashes[id] {
			e.Transactions = append(e.Transactions, id)
			hashes[id] = true
		}
		sum.Add(sum, amount)
		e.Confirmations = min(count, e.Confirmations)
	}
	e.Paid = sum.FloatString(6)
	if !sameDecimal(e.Paid, m.PaymentMethodPaid) {
		return e, invalidCrypto
	}
	return e, nil
}
