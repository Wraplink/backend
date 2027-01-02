package routeinventory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const eligibleInventory = `i.enabled AND i.last_seen_at > now() - $1::interval
 AND NOT h.proxy_disabled AND network_node_synced('edge',h.id) AND h.status = 'online' AND h.route_capacity > 0
 AND h.last_seen_at > now() - $1::interval`

// routeActivationTTL controls how long an acknowledged route can remain active
// without another successful DNS Control report. Defaults to 90 seconds.
func routeActivationTTL() time.Duration {
	raw := strings.TrimSpace(os.Getenv("WRAPLINK_ROUTE_ACTIVATION_TTL"))
	if raw == "" {
		return 90 * time.Second
	}
	ttl, err := time.ParseDuration(raw)
	if err != nil || ttl < 30*time.Second {
		slog.Warn("invalid WRAPLINK_ROUTE_ACTIVATION_TTL; using 90s", "value", raw)
		return 90 * time.Second
	}
	return ttl
}

// Reconcile atomically plans route bindings from the current enabled policies
// and enabled, recently-seen agent IP inventory. Newly created bindings remain
// pending until an edge agent acknowledges the current generation.
func Reconcile(ctx context.Context, db *pgxpool.Pool, offlineAfter time.Duration, dnsControlURL, dnsControlToken string) error {
	// Resolve through independent upstream DNS before acquiring the allocation lock.
	// Never use the host resolver: it may point at WrapLink's hijacking DNS.
	resolved := map[string][]string{}
	policyRows, err := db.Query(ctx, `SELECT domain,route FROM network_domain_policies WHERE mode='route'`)
	if err != nil {
		return err
	}
	type routeTarget struct {
		domain   string
		override string
	}
	targets := []routeTarget{}
	for policyRows.Next() {
		var domain string
		var raw []byte
		if err = policyRows.Scan(&domain, &raw); err != nil {
			policyRows.Close()
			return err
		}
		var route struct {
			DestinationIP string `json:"destination_ip"`
		}
		if err = json.Unmarshal(raw, &route); err != nil {
			policyRows.Close()
			return err
		}
		targets = append(targets, routeTarget{domain, route.DestinationIP})
	}
	err = policyRows.Err()
	policyRows.Close()
	if err != nil {
		return err
	}
	for _, target := range targets {
		if target.override != "" {
			ip := net.ParseIP(target.override)
			if ip != nil {
				resolved[target.domain] = []string{ip.String()}
			}
			continue
		}
		var v6 []string
		var lookupV6Err error
		var lookup sync.WaitGroup
		lookup.Go(func() {
			v6, lookupV6Err = resolveOriginalAddresses(ctx, target.domain, dnsControlURL, dnsControlToken, true)
		})
		addresses, lookupErr := resolveOriginalAddresses(ctx, target.domain, dnsControlURL, dnsControlToken, false)
		lookup.Wait()
		if lookupErr != nil && lookupV6Err != nil {
			// Do not publish an incorrect destination. Retry on the next cycle.
			slog.Warn("route destination DNS lookup failed", "domain", target.domain, "error", errors.Join(lookupErr, lookupV6Err))
			continue
		}
		resolved[target.domain] = append(addresses, v6...)
	}

	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(722311)"); err != nil {
		return err
	}
	// Route activations are soft-state. If DNS Control restarts or stops
	// reporting, expire its old acknowledgment even when inventory is fresh.
	// Healthy DNS Control refreshes updated_at every 10 seconds.
	if _, err = tx.Exec(ctx, `UPDATE network_route_assignments a SET state='pending', generation=generation+1, updated_at=now()
   FROM network_route_agent_ips i
   LEFT JOIN network_agent_health h ON h.id=i.agent_id
   WHERE a.agent_ip_id=i.id AND a.state='active'
     AND (a.updated_at < now() - $2::interval
       OR i.enabled=false OR i.last_seen_at IS NULL
       OR i.last_seen_at <= now() - $1::interval
       OR h.proxy_disabled OR h.id IS NULL OR h.status <> 'online'
       OR h.last_seen_at <= now() - $1::interval)`, fmt.Sprintf("%f seconds", offlineAfter.Seconds()), fmt.Sprintf("%f seconds", routeActivationTTL().Seconds())); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, "SELECT domain FROM network_domain_policies WHERE mode='route' ORDER BY domain")
	if err != nil {
		return err
	}
	routes := make([]string, 0)
	for rows.Next() {
		var d string
		if err = rows.Scan(&d); err != nil {
			rows.Close()
			return err
		}
		if len(resolved[d]) > 0 {
			routes = append(routes, d)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	rows, err = tx.Query(ctx, `SELECT i.agent_id,host(i.public_ip) FROM network_route_agent_ips i JOIN network_agent_health h ON h.id=i.agent_id WHERE `+eligibleInventory+` ORDER BY i.agent_id,i.public_ip`, fmt.Sprintf("%f seconds", offlineAfter.Seconds()))
	if err != nil {
		return err
	}
	inventory := map[string][]string{}
	for rows.Next() {
		var agent, ip string
		if err = rows.Scan(&agent, &ip); err != nil {
			rows.Close()
			return err
		}
		inventory[agent] = append(inventory[agent], ip)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	rows, err = tx.Query(ctx, `SELECT a.domain,i.agent_id,host(i.public_ip),host(a.destination_ip) FROM network_route_assignments a JOIN network_route_agent_ips i ON i.id=a.agent_ip_id ORDER BY a.domain`)
	if err != nil {
		return err
	}
	previous := make([]Assignment, 0)
	previousDestinations := map[string]string{}
	for rows.Next() {
		var a Assignment
		var destination string
		if err = rows.Scan(&a.Domain, &a.AgentID, &a.PublicIP, &destination); err != nil {
			rows.Close()
			return err
		}
		previous = append(previous, a)
		previousDestinations[a.Domain] = destination
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	next, _ := allocateMatching(routes, inventory, previous, func(domain, publicIP string) bool {
		return len(matchingDestinations(resolved[domain], publicIP)) > 0
	})
	keep := map[string]Assignment{}
	for _, a := range next {
		keep[a.Domain] = a
	}
	for _, a := range previous {
		_, ok := keep[a.Domain]
		if ok {
			continue
		}
		if _, err = tx.Exec(ctx, "DELETE FROM network_route_assignments WHERE domain=$1", a.Domain); err != nil {
			return err
		}
	}
	reassigned := map[string]int{}
	for _, a := range next {
		var raw []byte
		err = tx.QueryRow(ctx, "SELECT route FROM network_domain_policies WHERE domain=$1", a.Domain).Scan(&raw)
		if err != nil {
			return err
		}
		var route struct {
			DestinationIP        string `json:"destination_ip"`
			Protocol             string `json:"protocol"`
			DestinationPortStart uint16 `json:"destination_port_start"`
			DestinationPortEnd   uint16 `json:"destination_port_end"`
		}
		if err = json.Unmarshal(raw, &route); err != nil {
			return err
		}
		addresses := matchingDestinations(resolved[a.Domain], a.PublicIP)
		route.DestinationIP = addresses[0]
		// DNS answer order may rotate even when the current destination is valid.
		if current := previousDestinations[a.Domain]; slices.Contains(addresses, current) {
			route.DestinationIP = current
		}
		found := false
		for _, old := range previous {
			if old == a {
				found = true
				break
			}
		}
		if found {
			// A binding can keep the same agent and public IP while its destination
			// or transport policy changes. Bump generation so stale edge ACKs fail.
			_, err = tx.Exec(ctx, `UPDATE network_route_assignments SET
     destination_ip=$2::inet, protocol=$3,
     destination_port_start=NULLIF($4,0), destination_port_end=NULLIF($5,0),
     state='pending', generation=generation+1, updated_at=now()
     WHERE domain=$1 AND (destination_ip IS DISTINCT FROM $2::inet
       OR protocol IS DISTINCT FROM $3
       OR destination_port_start IS DISTINCT FROM NULLIF($4,0)
       OR destination_port_end IS DISTINCT FROM NULLIF($5,0))`,
				a.Domain, route.DestinationIP, route.Protocol, route.DestinationPortStart, route.DestinationPortEnd)
			if err != nil {
				return err
			}
			continue
		}
		// Reassign an existing domain in-place. Deleting and reinserting would
		// reset generation to 1, allowing a delayed ACK from an old owner to
		// accidentally match a later assignment (ABA).
		var oldBinding bool
		for _, old := range previous {
			if old.Domain == a.Domain {
				oldBinding = true
				break
			}
		}
		if oldBinding {
			reassigned[a.AgentID]++
			_, err = tx.Exec(ctx, `UPDATE network_route_assignments SET
     agent_ip_id=(SELECT id FROM network_route_agent_ips WHERE agent_id=$6 AND public_ip=$7::inet),
     destination_ip=$2::inet,protocol=$3,
     destination_port_start=NULLIF($4,0),destination_port_end=NULLIF($5,0),
     state='pending',generation=generation+1,updated_at=now()
     WHERE domain=$1`,
				a.Domain, route.DestinationIP, route.Protocol, route.DestinationPortStart, route.DestinationPortEnd, a.AgentID, a.PublicIP)
			if err != nil {
				return err
			}
			continue
		}
		_, err = tx.Exec(ctx, `INSERT INTO network_route_assignments(domain,agent_ip_id,destination_ip,protocol,destination_port_start,destination_port_end,state,generation)
  SELECT $1,id,$2::inet,$3,NULLIF($4,0),NULLIF($5,0),'pending',1 FROM network_route_agent_ips WHERE agent_id=$6 AND public_ip=$7::inet`,
			a.Domain, route.DestinationIP, route.Protocol, route.DestinationPortStart, route.DestinationPortEnd, a.AgentID, a.PublicIP)
		if err != nil {
			return err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	for id, count := range reassigned {
		slog.InfoContext(ctx, "route reassigned", "node_id", id, "routes", count)
	}
	return nil
}

func matchingDestinations(addresses []string, publicIP string) []string {
	ipv4 := net.ParseIP(publicIP).To4() != nil
	var matched []string
	for _, address := range addresses {
		if ip := net.ParseIP(address); ip != nil && (ip.To4() != nil) == ipv4 {
			matched = append(matched, address)
		}
	}
	return matched
}
