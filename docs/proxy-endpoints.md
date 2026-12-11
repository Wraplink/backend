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
