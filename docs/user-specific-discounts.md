# User-specific discounts

Discount administrators can create public or private codes. Private codes are bound to an immutable user ID, default to one redemption, and can be emailed only to the assigned user's verified email address.

## API

All admin endpoints are under /api/v1/admin/payment-reviews/discounts.

- GET / : list discounts and latest email attempt summary.
- GET /customers?search=... : find up to 20 matching customers by email or name (minimum two characters).
- POST / : create a discount; assignedUserId is optional; blank code generates a random code.
- POST /{discountID}/send-email : submit a private discount email to SMTP. Returns 429 during the 60-second cooldown.
- POST /{discountID}/disable : disable a code.

Percentage values are basis points (2500 = 25%). Fixed values are minor currency units. Individual card checkout supports discounts; grouped and wallet checkout do not.

## Deployment

Apply migrations 000105 and 000106 before enabling the updated API. Use the existing SMTP configuration. The development log sender does not send discount emails. Deploy backend before web.

## Verification

Create public and private codes; quote and redeem with the owner and another user; verify expiration, limits and concurrent redemption; send to a verified customer, test cooldown and SMTP failure. A sent status means SMTP submission, not confirmed inbox delivery.
