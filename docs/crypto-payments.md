# Crypto checkout contract

Migration 148 depends on financial migrations 140–147. Keep both the runtime switch and saved policy off until the exact store, plugin version, address pool, node and compliance controls are reviewed. See the platform crypto operations guide. Credentials are only read from /run/secrets/btcpay_api and /run/secrets/btcpay_webhook. The operator supplies the HTTPS origin, store identifier, private HTTPS RPC endpoint and public address allowlist. WrapLink has no wallet signing function.

## HTTP API

All paths below start with /api/v1. Use existing session authentication except for payment-method discovery and the signed webhook. JSON amounts, fees, tax and discount are strings of fiat minor units. Token amounts use six decimal places. Rate is fiat major units per USDT. Dates are UTC RFC 3339. Errors use the existing JSON error envelope except the webhook which returns an empty status response.

| Route | Authorization | Contract |
|---|---|---|
| GET /payment-methods | Public | Existing methods object plus cryptoCurrency. Hide crypto unless runtime, policy, finance route, Greenfield method and chain health pass. |
| POST /me/checkout/crypto | Customer | Body below. Return 200 with the new or existing invoice. Return 202 with id and Pending on ambiguous provider creation. Poll the returned id and never repeat an external create on timeout. Return 409 on an ineligible order, discount, missing price or limits and 503 on unhealthy dependencies. |
| GET /me/checkout/crypto/{id} | Owner | 200 invoice or 404. |
| POST /crypto/webhook | BTCPay-Sig | HMAC-SHA256 of raw body, lowercase hex prefixed with sha256=. Maximum 64 KiB. Require storeId, invoiceId and deliveryId. Deduplicate originalDeliveryId on redelivery. Return 204 after durable scheduling, 400 malformed, 401 bad signature, 403 store mismatch or 503 persistence failure. |
| GET /admin/payment-reviews/crypto/config | methods_view | Returns policy and configured. No credentials. |
| PUT /admin/payment-reviews/crypto/config | methods_update | Replace entire policy. Probe before enabling. Returns 200, 400 or 503. |
| POST /admin/payment-reviews/crypto/test | methods_update | Same body. Read-only capability and chain health probe. |
| GET /admin/payment-reviews/crypto | receipts_view | Optional state and q exact match on invoice, gateway, subscription, user, address or transaction hash. Newest 100 results with history. |
| POST /admin/payment-reviews/crypto/{id}/reconcile | receipts_decide | No body. Fetch fresh evidence and apply the same settlement rules as the worker. Return invoice or 503. No override. |

Example request for a previously created pending subscription

```json
{"subscriptionId":"00000000-0000-4000-8000-000000000001","method":"USDT-TRON","currency":"USD","discountCode":""}
```

Example disabled policy

```json
{"Enabled":false,"Method":"USDT-TRON","Currency":"USD","Min":"100","Max":"100000","Minutes":15,"Confirmations":30,"PollSeconds":60,"RateSource":"BTCPay"}
```

Use one enabled invoice currency at a time (USD, EUR or IRR), 5–120 minutes, 20–1000 confirmations and 15–600 seconds between checks. Configure fiat rates, tax profile, crypto method limits and fee versions in Finance. Existing catalog and currency selection require the corresponding card route. Select one plan. The invoice contains id, subscriptionId, state, method, currency, price, discount, tax, inclusive, fee, total, rate, due, paid, required, confirmations, address, expires, created, transactions and history (event and time). Address, rate, due and expiry may be null before the gateway responds. Never pay an invoice without a current Pending state and a valid unexpired address.

## Accounting and failure policy

The order remains a user_subscriptions row. A locked subscription reserves one immutable financial_quote and financial_submission. Repricing uses financial_plan_prices, existing discounts, financial_calculate and the saved method-specific tax and fee rules. On exact verified settlement, a single transaction inserts the existing payment, financial_attempt and financial_capture, redeems the discount, confirms the order and promotes the queue. Rate changes after creation cannot change the quote. A concurrent discount exhaustion or changed entitlement requires manual review. Full recorded finance refunds update invoice state without sending funds.

Pending proceeds through Detected and Confirming to Confirmed and Completed. The audit includes intermediate transitions. A short amount can reach Confirming if completed before expiry. Excess is held. An empty invoice expires. A rejected quote fails. Ambiguous creates are quarantined after two minutes. Late, conflicting, invalid and reorganized payments go to Manual Review. Completed payments are monitored for seven days after expiration. Review existing access separately after a reorg. Never automatically refund or revoke access. Manual Review cannot be forced to Completed. See crypto.go for all edges.

The TRON mainnet adapter verifies chain ID, allowlisted address, token contract, Transfer logs, indexed recipient, receipt status, canonical block hash and timestamp, exact atomic units and the lowest confirmation count. Transaction hashes are claimed once per network across invoices. A signed callback is only a wake-up. Reconciliation fetches Greenfield and RPC data independently. Unknown ID formats fail closed. No support is enabled for TON, ERC20, BTC, ETH or USDC.

Run go test ./... and go vet ./... offline with cached modules. Set CRYPTO_TEST_DATABASE_URL only on an isolated migrated test database. TestCryptoCheckoutPostgres changes finance settings and writes fixtures. The mock gateway and RPC tests send no funds.

Pending orders can be cancelled only after any crypto invoices have expired or failed and no card receipt awaits review. Do not cancel a disputed or still-payable invoice. Reconcile it first. Partial refund records retain the invoice state. Recording the full captured amount marks it Refunded and writes one audit event. No transfer is initiated.
