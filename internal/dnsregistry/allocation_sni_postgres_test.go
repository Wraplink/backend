package dnsregistry

import (
 "context"
 "encoding/json"
 "os"
 "testing"
 "time"

 "github.com/google/uuid"
 "github.com/jackc/pgx/v5/pgxpool"
)

// Requires an isolated migrated test database.
func TestSharedSNILifecyclePostgres(t *testing.T) {
 url:=os.Getenv("TEST_DATABASE_URL")
 if url=="" {t.Skip("TEST_DATABASE_URL not set")}
 ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second)
 defer cancel()
 db,err:=pgxpool.New(ctx,url)
 if err!=nil{t.Fatal(err)}
 defer db.Close()
 domain:=uuid.NewString()+".example"
 agents:=[]string{uuid.NewString(),uuid.NewString()}
 exec:=func(q string,args ...any){t.Helper();if _,err:=db.Exec(ctx,q,args...);err!=nil{t.Fatal(err)}}
 for _,agent:=range agents {
  exec("INSERT INTO network_agent_health(id,sni_capacity,status,last_seen_at) VALUES ($1,1,'online',now())",agent)
  defer db.Exec(context.Background(),"DELETE FROM network_agent_health WHERE id=$1",agent)
 }
 exec("INSERT INTO network_domain_policies(domain,mode) VALUES ($1,'hijack')",domain)
 defer db.Exec(context.Background(),"DELETE FROM network_domain_policies WHERE domain=$1",domain)
 defer db.Exec(context.Background(),"DELETE FROM network_allocations WHERE domain=$1",domain)
 if err:=ReconcileAllocations(ctx,db);err!=nil{t.Fatal(err)}
 for i,agent:=range agents {
  leases,err:=PollAllocations(ctx,db,agent,1,0,time.Minute)
  if err!=nil||len(leases)!=1{t.Fatalf("poll: %v %v",leases,err)}
  var lease struct{ID string `json:"id"`;Domain string `json:"domain"`}
  if err:=json.Unmarshal(leases[0],&lease);err!=nil||lease.Domain!=domain{t.Fatalf("unexpected lease: %+v %v",lease,err)}
  address:=[]string{"192.0.2.10","192.0.2.11"}[i]
  if err:=ActivateAllocation(ctx,db,AllocationActivation{LeaseID:lease.ID,AgentID:agent,Address:address,SNI:domain},time.Minute);err!=nil{t.Fatal(err)}
  extra,err:=PollAllocations(ctx,db,agent,1,0,time.Minute)
  if err!=nil||len(extra)!=0{t.Fatalf("capacity exceeded: %v %v",extra,err)}
 }
 countActive:=func(want int){t.Helper();var n int;if err:=db.QueryRow(ctx,"SELECT count(*) FROM network_allocations WHERE domain=$1 AND state='active'",domain).Scan(&n);err!=nil||n!=want{t.Fatalf("active=%d want=%d err=%v",n,want,err)}}
 countActive(2)
 exec("UPDATE network_allocations SET expires_at=now()-interval '1 second' WHERE domain=$1 AND agent_id=$2",domain,agents[0])
 if err:=ExpireAllocations(ctx,db);err!=nil{t.Fatal(err)}
 countActive(1)
 exec("DELETE FROM network_domain_policies WHERE domain=$1",domain)
 if err:=ReconcileAllocations(ctx,db);err!=nil{t.Fatal(err)}
 countActive(0)
}
