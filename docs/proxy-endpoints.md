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
