# Financial rollout plan

Merge Backend first, then Web, then Platform. Platform compose.yml runs migrate against services/backend/migrations before startup. Check the actual service checkout revisions. Never deploy from a stale copy.

Backend migrations 10 and 12 store plan prices, wallet balances and payments as bigint minor units with currency. Subscriptions snapshot prices for purchase and renewal. Keep historical values and codes untouched. wallet_card_handler assumes IRR. payment_method_settings uses card/isp/crypto, distinct from payment method identifiers. deposit_service settles development deposits. Review handlers decide manual receipts. No production gateway callback route was identified in httpserver. Confirm each provider contract before enabling it.

First add an opt-in currency catalog, exact arithmetic and immutable records. Then add validated rate history and fixed plan prices, followed by dated tax and fee rules. Feed the existing checkout_handler discount quote's payable amount into calculations. Grouped checkout locks subscriptions, rejects discounts and mixed currencies. Bind payment verification to immutable attempts before activation. Extend section_grants and existing HTTP routes before exposing admin controls and customer quotes. operation_reports already groups gross payments by currency and Tehran day. Reconcile tax separately before reporting revenue.

Web plan-format, Basket, Checkout, Orders and PaymentReview use IRR versus two decimals. AdminPlans defaults to IRR and Wallet uses an IRR constant. Replace formatting with exact localized minor-unit rendering, then integrate Config and customer selection after API verification. Test all migrations against PostgreSQL, replay callbacks and refunds, check authorization and exercise both locales before enabling anything. No jurisdiction inference from currency or IP. Legal rules require operator review.

## Additive database layer

Migrations 139–142 require PostgreSQL. Run `psql -X "$TEST_DATABASE_URL" -f scripts/financial-test.sql` on a clean migrated test database. Tests roll back fixtures. No historical monetary data is rewritten. Defaults are off with no base and no default selected. The audit trigger uses transaction-local wraplink.actor with database role fallback. Restrict write privileges to trusted service roles.

financial_plan_prices selects an exact fixed price before converting the plan currency. Rate units are target major units per source major unit. Select the most recent unexpired observation from the configured source. Change provider to manual to select independent manual observations. No automatic provider is connected. Keep observed_at in UTC. The view returns an expiry at observation time plus source maximum age.

financial_calculate accepts trusted post-discount minor units, code, method, verified jurisdiction or NULL and an exemption flag. Example after configuration — SELECT * FROM financial_calculate(1000,'USD','card',NULL,false). Percentage rates use basis points. Inclusive tax is amount × bps / (10000 + bps), exclusive tax is amount × bps / 10000. Fees use order, tax-exclusive net or tax-inclusive gross. Clamp fixed plus percentage to min/max. Fixed amounts and caps require a currency. Method plus currency wins over method, then currency, then global. Latest effective version wins ties. A disabled override suppresses its fallback. Tax on customer fees is additive. Half ties round up to one minor unit per component and the configured increment for payment. Merchant fees never increase the payable amount. Toman gateways require exact division by ten from IRR.

financial_report covers linked captures only. Group sales, customer fees, tax and refunds by currency, settlement by settlement_currency, and captured base equivalents by base_code. Unknown costs stay NULL. Refunds do not allocate tax automatically. The tables do not initiate money movement. Existing routes, checkout, callbacks, authorization and dashboards have no integration with these tables yet. Do not enable in production.

Migration 143 extends both permission constraints. No existing grants expand to new finance permissions. Currency managers and rate managers inherit currency read access only. Tax, fee and report grants are independent. Rollback fails closed if grants or audit events use new values. Retain the schema in that case.

Delegation of these six grants requires both access administration and payment review authority. Neither role alone implies any of the new grants.

## HTTP contract

Authenticated GET and PUT /api/v1/admin/finance/{resource} use the existing section grants. GET returns a JSON array, PUT accepts one record of string fields and returns 204. Resources are currencies, rates, methods, prices, tax and fees. Monetary integers and decimal rates travel as strings. Empty optional dates are open ended. Tax and fees append versions. Rates are manual, expressed in target units per base major unit. PUT /rates accepts {"base":"USD","currency":"EUR","rate":"0.92","effective":"2026-01-01T00:00:00Z","hours":"48"}. No external provider is contacted. GET /api/v1/finance/catalog returns eligible card prices and display metadata. POST /api/v1/me/checkout/finance accepts plan codes, preferred currency and discount code only. Bind the returned quote to the authenticated customer and send its id in the receipt form as quoteId. Stale or mismatched quotes return 409.

GET and PUT /api/v1/admin/finance/refunds and /settlements record externally verified transfers. Require explicit financial report access and receipt decision authority to write. Use an existing order number, amount in minor units, currency and a distinct bank reference per refund. A settlement records provider and conversion costs in payment currency and net settlement in the explicitly supplied settlement currency. These records neither transfer money nor alter plan entitlement.

POST /api/v1/finance/subtotal accepts {"codes":["monthly","monthly"],"currency":"USD"}. It returns decimal integer strings in subtotal and lines keyed by plan code. This public catalog preview has no user data or discount input. The authenticated checkout quote remains authoritative for taxes and fees.

POST /api/v1/me/checkout/finance/{quoteID}/start accepts {"cardId":"UUID"}. Start checks quote ownership, expiry and card availability, returning 204. Repeating the same start is safe. Once started, the selected card and the immutable totals remain bound during receipt upload. An expired unstarted quote returns 409. No money moves through this endpoint.
