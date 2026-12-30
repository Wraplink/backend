# Proxy endpoints

Each node can advertise a public IPv4 independently of its TLS hostname. Configure `network.proxy-nodes` in the Backend YAML or edit a registered node in Admin Network.

```yaml
network:
  proxy-nodes:
    - id: proxy-eu-01
      host: proxy-eu-01.wraplink.ir
      public-ipv4: 185.194.191.11
      http-port: 8080
      https-port: 8443
      socks-port: 1080
```

A node advertising an HTTP port must supply a public IPv4. TLS-only nodes can omit it. Private, carrier NAT, loopback and other special-purpose addresses are rejected. The public IPv4 can differ from the Docker bind address.

## API

- `GET /api/v1/me/proxy/nodes` returns the endpoint array with `id`, `host`, `publicIpv4`, `httpPort`, `httpsPort`, `socksPort`, `region`, `capacity`, `online`, and `httpReady`. An empty `publicIpv4` means the address is unspecified.
- `GET /api/v1/admin/network/proxy/nodes` includes registered nodes and session totals.
- `PUT /api/v1/admin/network/proxy/nodes/{nodeID}` updates the advertised `host`, `publicIpv4`, `httpPort`, `httpsPort`, `socksPort` and `disabled` flag. The API returns 400 for invalid endpoint data. Changes to ports must match the node's deployment.

When `httpReady` is true, use `publicIpv4:httpPort` in the PS5 proxy settings. Use `host` with `httpsPort` or `socksPort` for TLS certificate verification.

## Destination CIDR restrictions

Apply Backend migrations through at least 129 before starting Backend or upgrading Edge Proxy. Open **Admin → Domain resolution policies → Proxy destination restrictions** to manage the list. An administrator with Domain Policies permission can GET
or PUT `/api/v1/admin/network/proxy-blocked-networks`. The request and response
are JSON arrays of canonical IPv4 and IPv6 CIDRs. A PUT replaces the full list
atomically. Send an empty array to clear the list. At most 1024 entries are
allowed. Use a /32 or /128 to restrict a single address. Readers of the
authenticated internal policy snapshot receive these entries in
`proxy_blocked_networks`.

Edge Proxy applies the restrictions to DNS answers, domain IP overrides and
numeric destinations before dialing. Restrictions override numeric allowlists.
A domain rule cannot establish the identity of a service at a shared numeric
address. Use an IP restriction when the entire address must be prohibited.

## Session-only API and migration 150

Previously the dashboard could create an independent login with no entitlement. Disconnect revoked network entitlements but left that login valid. IP admission also tested readiness of any node. The old HTTP Basic and SOCKS password branches could therefore authorize traffic outside Connect.

Choose Proxy mode, then POST `/api/v1/me/network/entitlement?proxyNode=proxy-eu-01&proxyProtocol=https` with the signed-in session. A node and protocol are required. Use http or https for HTTP without or with TLS, and plain or tls for SOCKS5 without or with TLS. The authenticated Edge sends listener in every internal authenticate request. Missing and mismatched listeners are denied. Changing either selection retires the previous grant and requires fresh acknowledgment. IP approvals retain the same selection. The optional clientIp must match the public address observed by the server. Configure only trusted reverse proxy CIDRs and overwrite untrusted forwarding headers at ingress. GET returns proxyNode and proxyProtocol with the entitlement. DELETE revokes access. The old credential routes are gone.

The serializable activation transaction locks the user and network, verifies plan and quota, and binds the existing internal accounting identity to one node. A switch retires the old identity. The active view requires acknowledged bindings. The node polls pending IDs and acknowledges them using its own bearer token. Unconfirmed IDs expire for acknowledgment after six seconds. Connect fails with PROXY_UNAVAILABLE if confirmation is missing. Retry Connect after recovery. Ticket creation and renewal, reservation and live reports enforce the binding. Final settlement can still close historical reservations.

Migration 150 revokes pre-cutover identities and marks proxy nodes offline until registration. It preserves old hashes, orders, subscriptions, usage and journal keys. Schedule reconnects. Take a backup and drain all proxies before migration. Run the down migration only with traffic blocked. It restores the prior views and keeps historical columns. Never reopen ingress with a credential-capable stack.
