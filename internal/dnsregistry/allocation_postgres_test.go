package dnsregistry

import (
 "context"
 "errors"
 "os"
 "testing"
 "time"

 "github.com/google/uuid"
 "github.com/jackc/pgx/v5"
 "github.com/jackc/pgx/v5/pgxpool"
)

// Run against a dedicated, fully migrated test database, never production.
func TestSharedRouteLifecyclePostgres(t *testing.T) {
 url:=os.Getenv("TEST_DATABASE_URL")
 if url=="" {t.Skip("TEST_DATABASE_URL not set")}
 ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second)
 defer cancel()
 db,err:=pgxpool.New(ctx,url)
 if err!=nil{t.Fatal(err)}
 defer db.Close()
 agent:=uuid.NewString()
 domain:=agent+".example"
 id:=uuid.NewString()
 exec:=func(q string,args ...any){t.Helper();if _,err:=db.Exec(ctx,q,args...);err!=nil{t.Fatal(err)}}
 exec("INSERT INTO network_agent_health(id,route_capacity,status,last_seen_at) VALUES ($1,1,'online',now())",agent)
 defer db.Exec(context.Background(),"DELETE FROM network_agent_health WHERE id=$1",agent)
 exec("INSERT INTO network_route_agent_ips(agent_id,public_ip,last_seen_at) VALUES ($1,'198.51.100.247',now())",agent)
 defer db.Exec(context.Background(),"DELETE FROM network_route_agent_ips WHERE agent_id=$1",agent)
 exec(`INSERT INTO network_domain_policies(domain,mode,route) VALUES ($1,'route','{"protocol":"tcp"}')`,domain)
 defer db.Exec(context.Background(),"DELETE FROM network_domain_policies WHERE domain=$1",domain)
 exec(`INSERT INTO network_route_assignments(domain,agent_ip_id,destination_ip,protocol,state) SELECT $1,id,'192.0.2.2','tcp','pending' FROM network_route_agent_ips WHERE agent_id=$2`,domain,agent)
 defer db.Exec(context.Background(),"DELETE FROM network_route_assignments WHERE domain=$1",domain)
 exec(`INSERT INTO network_allocations(id,domain,type,state,agent_id,address,generation,destination_ip,protocol,revision,expires_at) VALUES ($1,$2,'route','assigned',$3,'198.51.100.247',1,'192.0.2.2','tcp',0,now()+interval '1 minute')`,id,domain,agent)
 defer db.Exec(context.Background(),"DELETE FROM network_allocations WHERE domain=$1",domain)
 assertState:=func(want string){t.Helper();var state string;if err:=db.QueryRow(ctx,"SELECT state FROM network_route_assignments WHERE domain=$1",domain).Scan(&state);err!=nil||state!=want{t.Fatalf("route state=%q want=%q err=%v",state,want,err)}}
 a:=AllocationActivation{LeaseID:id,AgentID:agent,Address:"198.51.100.247",Generation:2}
 if err:=ActivateAllocation(ctx,db,a,time.Minute);err==nil{t.Fatal("stale generation accepted")}
 assertState("pending")
 a.Generation=1
 if err:=ActivateAllocation(ctx,db,a,time.Minute);err!=nil{t.Fatal(err)}
 assertState("active")
 release,err:=RenewAllocations(ctx,db,agent,[]string{id},time.Minute)
 if err!=nil||len(release)!=0{t.Fatalf("renew: %v %v",release,err)}
 sentinel:=errors.New("rollback test")
 err=mutateAllocations(ctx,db,func(tx pgx.Tx,revision int64)error{
  if _,err:=tx.Exec(ctx,"DELETE FROM network_allocations WHERE id=$1",id);err!=nil{return err}
  return sentinel
 })
 if !errors.Is(err,sentinel){t.Fatalf("expected rollback error: %v",err)}
 var state string
 if err:=db.QueryRow(ctx,"SELECT state FROM network_allocations WHERE id=$1",id).Scan(&state);err!=nil||state!="active"{t.Fatalf("rollback failed: %s %v",state,err)}
 exec("UPDATE network_allocations SET expires_at=now()-interval '1 second' WHERE id=$1",id)
 if err:=ExpireAllocations(ctx,db);err!=nil{t.Fatal(err)}
 assertState("pending")
 var count int
 if err:=db.QueryRow(ctx,"SELECT count(*) FROM network_allocations WHERE id=$1",id).Scan(&count);err!=nil||count!=0{t.Fatalf("expired allocation retained: %d %v",count,err)}
}
