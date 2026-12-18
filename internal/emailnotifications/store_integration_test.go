package emailnotifications

import (
 "context"
 "encoding/json"
 "net/http/httptest"
 "net/http"
 "strings"
 "backend/internal/requestcontext"
 "github.com/go-chi/chi/v5"
 "errors"
 "os"
 "testing"
 "sync/atomic"
 "sync"
 "time"

 "github.com/google/uuid"
 "github.com/jackc/pgx/v5"
 "github.com/jackc/pgx/v5/pgxpool"
)

type testSender func(context.Context,Job)error
func(f testSender) Send(ctx context.Context,j Job)error{return f(ctx,j)}

func TestNotificationOutboxIntegration(t *testing.T){
 dsn:=os.Getenv("TEST_DATABASE_URL")
 if dsn==""{t.Skip("TEST_DATABASE_URL not set")}
 ctx,cancel:=context.WithTimeout(context.Background(),60*time.Second)
 defer cancel()
 root,err:=pgxpool.New(ctx,dsn);if err!=nil{t.Fatal(err)}
 defer root.Close()
 name:=pgx.Identifier{"email_test_"+uuid.NewString()}.Sanitize()
 if _,err=root.Exec(ctx,"CREATE SCHEMA "+name);err!=nil{t.Fatal(err)}
 defer func(){cleanup,cancel:=context.WithTimeout(context.Background(),10*time.Second);defer cancel();if _,err:=root.Exec(cleanup,"DROP SCHEMA "+name+" CASCADE");err!=nil{t.Error(err)}}()
 cfg,err:=pgxpool.ParseConfig(dsn);if err!=nil{t.Fatal(err)}
 cfg.ConnConfig.RuntimeParams["search_path"]=name
 db,err:=pgxpool.NewWithConfig(ctx,cfg);if err!=nil{t.Fatal(err)}
 defer db.Close()
 s:=Store{DB:db}
 if err=s.Migrate(ctx);err!=nil{t.Fatal(err)}
 if err=s.Migrate(ctx);err!=nil{t.Fatal(err)}
 user,actor:=uuid.New(),uuid.New()
 enqueue:=func(key string){
 t.Helper()
 tx,err:=db.Begin(ctx);if err!=nil{t.Fatal(err)}
 defer tx.Rollback(ctx)
 for i:=0;i<2;i++{inserted,err:=EnqueueTx(ctx,tx,user,"BANDWIDTH_80_PERCENT",key,map[string]any{});if err!=nil||inserted!=(i==0){t.Fatalf("enqueue %v %v",inserted,err)}}
 if err=tx.Commit(ctx);err!=nil{t.Fatal(err)}
 }
 assertStatus:=func(key,status string,attempts int){
 t.Helper()
 var got string;var n,logs int
 err:=db.QueryRow(ctx,`SELECT o.status,o.attempts,(SELECT count(*) FROM email_notification_delivery_attempts a WHERE a.outbox_id=o.id) FROM email_notification_outbox o WHERE dedupe_key=$1`,key).Scan(&got,&n,&logs)
 if err!=nil||got!=status||n!=attempts||logs!=attempts{t.Fatalf("%s: status=%s attempts=%d logs=%d err=%v",key,got,n,logs,err)}
 }
 calls:=0
 var sendErr error
 w:=Worker{Store:s,Sender:testSender(func(context.Context,Job)error{calls++;return sendErr})}
 run:=func(){t.Helper();worked,err:=w.RunOnce(ctx);if err!=nil||!worked{t.Fatalf("worker: %v %v",worked,err)}}
 enqueue("sent");run();assertStatus("sent","sent",1)
 enqueue("disabled")
 if err=s.SetEnabled(ctx,actor,"BANDWIDTH_80_PERCENT",false);err!=nil{t.Fatal(err)}
 run();assertStatus("disabled","suppressed",1)
 if calls!=1{t.Fatalf("disabled event sent: %d",calls)}
 if err=s.SetEnabled(ctx,actor,"BANDWIDTH_80_PERCENT",true);err!=nil{t.Fatal(err)}
 if err=s.SetEnabled(ctx,actor,"PASSWORD_RESET_REQUESTED",false);err==nil{t.Fatal("required event disabled")}
 allowed,err:=s.Allowed(ctx,user,"DISCOUNT_ASSIGNED");if err!=nil||allowed{t.Fatalf("promotion without consent: %v %v",allowed,err)}
 if _,err=db.Exec(ctx,"CREATE TABLE legal_acceptances(user_id uuid NOT NULL,marketing_consent boolean NOT NULL)");err!=nil{t.Fatal(err)}
 if err=s.SetEnabled(ctx,actor,"DISCOUNT_ASSIGNED",true);err!=nil{t.Fatal(err)}
 if _,err=db.Exec(ctx,"INSERT INTO email_notification_preferences(user_id,event_code,enabled) VALUES($1,'DISCOUNT_ASSIGNED',true)",user);err!=nil{t.Fatal(err)}
 checkPreference:=func(want bool){
 t.Helper()
 req:=httptest.NewRequest("GET","/preferences",nil).WithContext(requestcontext.WithUserID(ctx,user))
 rec:=httptest.NewRecorder()
 AdminHandler{Store:s}.Preferences(rec,req)
 var response struct{Events []struct{Code string;Enabled,EffectiveEnabled bool}}
 if rec.Code!=200||json.Unmarshal(rec.Body.Bytes(),&response)!=nil{t.Fatalf("preferences response: %d %s",rec.Code,rec.Body.String())}
 for _,event:=range response.Events{if event.Code=="DISCOUNT_ASSIGNED"{if !event.Enabled||event.EffectiveEnabled!=want{t.Fatalf("unexpected promotional preference: %+v",event)};return}}
 t.Fatal("missing discount preference")
 }
 allowed,err=s.Allowed(ctx,user,"DISCOUNT_ASSIGNED");if err!=nil||allowed{t.Fatalf("missing legal consent: %v %v",allowed,err)}
 checkPreference(false)
 if _,err=db.Exec(ctx,"INSERT INTO legal_acceptances VALUES($1,true)",user);err!=nil{t.Fatal(err)}
 allowed,err=s.Allowed(ctx,user,"DISCOUNT_ASSIGNED");if err!=nil||!allowed{t.Fatalf("consented promotion blocked: %v %v",allowed,err)}
 checkPreference(true)
 if _,err=db.Exec(ctx,"UPDATE legal_acceptances SET marketing_consent=false WHERE user_id=$1",user);err!=nil{t.Fatal(err)}
 allowed,err=s.Allowed(ctx,user,"DISCOUNT_ASSIGNED");if err!=nil||allowed{t.Fatalf("withdrawn consent allowed: %v %v",allowed,err)}
 checkPreference(false)
 enqueue("retry");sendErr=errors.New("temporary");run();assertStatus("retry","pending",1)
 if _,err=db.Exec(ctx,"UPDATE email_notification_outbox SET available_at=now() WHERE dedupe_key='retry'");err!=nil{t.Fatal(err)}
 sendErr=nil;run();assertStatus("retry","sent",2)
 enqueue("permanent");sendErr=permanentFailure{errors.New("invalid recipient")};run();assertStatus("permanent","failed",1)
 sendErr=nil
 enqueue("obsolete");sendErr=SuppressedError{errors.New("obsolete incident")};run();assertStatus("obsolete","suppressed",1)
 sendErr=nil
 enqueue("user-disabled")
 if _,err=db.Exec(ctx,"INSERT INTO email_notification_preferences(user_id,event_code,enabled) VALUES($1,'BANDWIDTH_80_PERCENT',false)",user);err!=nil{t.Fatal(err)}
 run();assertStatus("user-disabled","suppressed",1)
 if _,err=db.Exec(ctx,"DELETE FROM email_notification_preferences WHERE user_id=$1",user);err!=nil{t.Fatal(err)}
 enqueue("global-disabled")
 if _,err=db.Exec(ctx,"UPDATE email_notification_global SET enabled=false");err!=nil{t.Fatal(err)}
 run();assertStatus("global-disabled","suppressed",1)
 allowed,err=s.Allowed(ctx,user,"PASSWORD_RESET_REQUESTED");if err!=nil||!allowed{t.Fatalf("required event blocked: %v %v",allowed,err)}
 if _,err=db.Exec(ctx,"UPDATE email_notification_global SET enabled=true");err!=nil{t.Fatal(err)}
 enqueue("exhausted");sendErr=errors.New("temporary")
 for i:=1;i<=maxAttempts;i++{
 if _,err=db.Exec(ctx,"UPDATE email_notification_outbox SET available_at=now() WHERE dedupe_key='exhausted'");err!=nil{t.Fatal(err)}
 run()
 status:="pending";if i==maxAttempts{status="failed"}
 assertStatus("exhausted",status,i)
 }
 sendErr=nil
 enqueue("expired-lease")
 if _,err=db.Exec(ctx,"UPDATE email_notification_outbox SET status='processing',lease_until=now()-interval '1 second' WHERE dedupe_key='expired-lease'");err!=nil{t.Fatal(err)}
 run();assertStatus("expired-lease","sent",1)
 enqueue("concurrent")
 var concurrentCalls atomic.Int32
 cw:=Worker{Store:s,Sender:testSender(func(context.Context,Job)error{concurrentCalls.Add(1);return nil})}
 var wg sync.WaitGroup
 errs:=make(chan error,8)
 for i:=0;i<8;i++{wg.Add(1);go func(){defer wg.Done();_,err:=cw.RunOnce(ctx);errs<-err}()}
 wg.Wait();close(errs)
 for err:=range errs{if err!=nil{t.Fatal(err)}}
 if concurrentCalls.Load()!=1{t.Fatalf("concurrent sends: %d",concurrentCalls.Load())}
 assertStatus("concurrent","sent",1)
 worked,err:=w.RunOnce(ctx);if err!=nil||worked{t.Fatalf("expected empty queue: %v %v",worked,err)}
 testPublications(t,ctx,s,actor)
 testUnusualUsage(t,ctx,s,actor)
 testSNIAvailability(t,ctx,s)
 testActivationDelivery(t,ctx,s)
 testReengagement(t,ctx,s,actor)
}

func testPublications(t *testing.T,ctx context.Context,s Store,actor uuid.UUID){
 t.Helper()
 _,err:=s.DB.Exec(ctx,"CREATE TABLE users(id uuid PRIMARY KEY,email_verified boolean NOT NULL,account_status text NOT NULL)")
 if err!=nil{t.Fatal(err)}
 a,b,c:=uuid.New(),uuid.New(),uuid.New()
 _,err=s.DB.Exec(ctx,"INSERT INTO users VALUES($1,true,'active'),($2,true,'active'),($3,false,'active')",a,b,c)
 if err!=nil{t.Fatal(err)}
 router:=chi.NewRouter();AdminHandler{Store:s}.Routes(router,func(...string)func(http.Handler)http.Handler{return func(next http.Handler)http.Handler{return next}})
 request:=func(method,path,body string,who uuid.UUID)*httptest.ResponseRecorder{
 req:=httptest.NewRequest(method,path,strings.NewReader(body)).WithContext(requestcontext.WithUserID(ctx,who))
 rec:=httptest.NewRecorder();router.ServeHTTP(rec,req);return rec
 }
 draft:=func()string{
 rec:=request("POST","/publications",`{"code":"SERVICE_ANNOUNCEMENT","audience":"all","userIds":[],"subjectFa":"موضوع","bodyFa":"متن","subjectEn":"Subject","bodyEn":"Body"}`,actor)
 if rec.Code!=201{t.Fatalf("create: %d %s",rec.Code,rec.Body.String())}
 var p struct{ID string;RecipientCount int}
 if json.Unmarshal(rec.Body.Bytes(),&p)!=nil||p.RecipientCount!=2||p.ID==""{t.Fatalf("draft: %s",rec.Body.String())}
 return p.ID
 }
 count:=func(id string,want int){
 t.Helper();var n int
 if err:=s.DB.QueryRow(ctx,"SELECT count(*) FROM email_notification_outbox WHERE dedupe_key=$1",id).Scan(&n);err!=nil||n!=want{t.Fatalf("jobs: %d want %d err %v",n,want,err)}
 }
 id:=draft();count(id,0)
 confirm:=`{"confirm":true,"recipientCount":2}`
 path:="/publications/"+id
 if rec:=request("POST",path+"/confirm",confirm,uuid.New());rec.Code!=403{t.Fatalf("foreign confirm: %d",rec.Code)}
 if rec:=request("POST",path+"/confirm",`{"confirm":true,"recipientCount":3}`,actor);rec.Code!=409{t.Fatalf("wrong count: %d",rec.Code)}
 count(id,0)
 var wg sync.WaitGroup
 results:=make(chan int,8)
 for i:=0;i<8;i++{wg.Add(1);go func(){defer wg.Done();results<-request("POST",path+"/confirm",confirm,actor).Code}()}
 wg.Wait();close(results)
 for status:=range results{if status!=202{t.Fatalf("concurrent confirmation: %d",status)}}
 count(id,2)
 if rec:=request("POST",path+"/cancel","",actor);rec.Code!=409{t.Fatalf("published cancellation: %d",rec.Code)}
 id2:=draft();path2:="/publications/"+id2
 if rec:=request("POST",path2+"/cancel","",actor);rec.Code!=200{t.Fatalf("draft cancellation: %d",rec.Code)}
 if rec:=request("POST",path2+"/confirm",confirm,actor);rec.Code!=409{t.Fatalf("cancelled confirmation: %d",rec.Code)}
 count(id2,0)
 if rec:=request("GET","/publications","",actor);rec.Code!=200{t.Fatalf("history: %d %s",rec.Code,rec.Body.String())}

 // Promotional drafts include only opted-in, verified customers.
 if _,err=s.DB.Exec(ctx,"INSERT INTO legal_acceptances VALUES($1,true),($2,false),($3,true)",a,b,c);err!=nil{t.Fatal(err)}
 if _,err=s.DB.Exec(ctx,"INSERT INTO email_notification_preferences(user_id,event_code,enabled) VALUES($1,'PROMOTION_AVAILABLE',true),($2,'PROMOTION_AVAILABLE',true),($3,'PROMOTION_AVAILABLE',true)",a,b,c);err!=nil{t.Fatal(err)}
 if err=s.SetEnabled(ctx,actor,"PROMOTION_AVAILABLE",true);err!=nil{t.Fatal(err)}
 rec:=request("POST","/publications",`{"code":"PROMOTION_AVAILABLE","audience":"all","userIds":[],"subjectFa":"موضوع","bodyFa":"متن","subjectEn":"Offer","bodyEn":"Body"}`,actor)
 var promo struct{ID string;RecipientCount int}
 if rec.Code!=201||json.Unmarshal(rec.Body.Bytes(),&promo)!=nil||promo.RecipientCount!=1{t.Fatalf("promotional draft: %d %s",rec.Code,rec.Body.String())}
 if rec=request("POST","/publications/"+promo.ID+"/confirm",`{"confirm":true,"recipientCount":1}`,actor);rec.Code!=202{t.Fatalf("promotion confirm: %d %s",rec.Code,rec.Body.String())}
 count(promo.ID,1)
 if _,err=s.DB.Exec(ctx,"UPDATE legal_acceptances SET marketing_consent=false WHERE user_id=$1",a);err!=nil{t.Fatal(err)}
 if _,err=s.DB.Exec(ctx,"UPDATE email_notification_outbox SET available_at=now()+interval '1 hour' WHERE dedupe_key<>$1 AND status='pending'",promo.ID);err!=nil{t.Fatal(err)}
 worker:=Worker{Store:s,Sender:testSender(func(context.Context,Job)error{t.Error("withdrawn consent reached sender");return nil})}
 if worked,err:=worker.RunOnce(ctx);err!=nil||!worked{t.Fatalf("promotion worker: %v %v",worked,err)}
 var status string
 if err=s.DB.QueryRow(ctx,"SELECT status FROM email_notification_outbox WHERE dedupe_key=$1",promo.ID).Scan(&status);err!=nil||status!="suppressed"{t.Fatalf("promotion status: %s %v",status,err)}
}

func testUnusualUsage(t *testing.T,ctx context.Context,s Store,actor uuid.UUID){
 t.Helper()
 a,b,c,d:=uuid.New(),uuid.New(),uuid.New(),uuid.New()
 _,err:=s.DB.Exec(ctx,"CREATE TABLE traffic_usage_reports(user_id uuid NOT NULL,reported_at timestamptz NOT NULL,upload_bytes bigint NOT NULL,download_bytes bigint NOT NULL)")
 if err!=nil{t.Fatal(err)}
 _,err=s.DB.Exec(ctx,"INSERT INTO users VALUES($1,true,'active'),($2,true,'active'),($3,true,'active'),($4,true,'active')",a,b,c,d)
 if err!=nil{t.Fatal(err)}
 for i:=1;i<=8;i++{
 for j,u:=range []uuid.UUID{a,b,c,d}{
 if j==2&&i==8{continue}
 bytes:=int64(1000000000)
 if i==1&&j!=1{bytes=6000000000}
 if _,err=s.DB.Exec(ctx,`INSERT INTO traffic_usage_reports VALUES($1,(date_trunc('day',now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC')-$2::int*interval '24 hours'+interval '1 hour',$3,0)`,u,i,bytes);err!=nil{t.Fatal(err)}
 }
 }
 if _,err=s.DB.Exec(ctx,"INSERT INTO email_notification_preferences(user_id,event_code,enabled) VALUES($1,'BANDWIDTH_UNUSUAL_USAGE',false)",d);err!=nil{t.Fatal(err)}
 assertCount:=func(want int){
 t.Helper()
 var n int
 if err:=s.DB.QueryRow(ctx,"SELECT count(*) FROM email_notification_outbox WHERE event_code='BANDWIDTH_UNUSUAL_USAGE'").Scan(&n);err!=nil||n!=want{t.Fatalf("anomaly count %d want %d: %v",n,want,err)}
 }
 if err=s.ScanUnusualUsage(ctx);err!=nil{t.Fatal(err)}
 assertCount(0)
 if err=s.SetEnabled(ctx,actor,"BANDWIDTH_UNUSUAL_USAGE",true);err!=nil{t.Fatal(err)}
 for i:=0;i<2;i++{if err=s.ScanUnusualUsage(ctx);err!=nil{t.Fatal(err)}}
 assertCount(1)
 var got uuid.UUID
 if err=s.DB.QueryRow(ctx,"SELECT user_id FROM email_notification_outbox WHERE event_code='BANDWIDTH_UNUSUAL_USAGE'").Scan(&got);err!=nil||got!=a{t.Fatalf("wrong anomaly recipient: %v %v",got,err)}
}

func testSNIAvailability(t *testing.T,ctx context.Context,s Store){
 t.Helper()
 exec:=func(q string,args ...any){t.Helper();if _,err:=s.DB.Exec(ctx,q,args...);err!=nil{t.Fatal(err)}}
 exec("CREATE TABLE network_agent_health(id text PRIMARY KEY,sni_capacity int,status text,last_seen_at timestamptz)")
 exec("CREATE TABLE user_subscriptions(id uuid PRIMARY KEY,user_id uuid,status text,starts_at timestamptz,expires_at timestamptz,unlimited_bandwidth boolean,used_bytes bigint,data_limit_bytes bigint)")
 exec("CREATE TABLE network_entitlements(user_id uuid,subscription_id uuid,status text,last_activity_at timestamptz)")
 a,b,p,q:=uuid.New(),uuid.New(),uuid.New(),uuid.New()
 exec("INSERT INTO users VALUES($1,true,'active'),($2,true,'active')",a,b)
 exec("INSERT INTO user_subscriptions VALUES($1,$2,'active',now()-interval '1 day',now()+interval '1 day',false,0,1000),($3,$4,'active',now()-interval '1 day',now()+interval '1 day',false,1000,1000)",p,a,q,b)
 exec("INSERT INTO network_entitlements VALUES($1,$2,'active',now()),($3,$4,'active',now())",a,p,b,q)
 scan:=func(){t.Helper();if err:=s.ScanSNIAvailability(ctx);err!=nil{t.Fatal(err)}}
 count:=func(code string,want int){t.Helper();var n int;if err:=s.DB.QueryRow(ctx,"SELECT count(*) FROM email_notification_outbox WHERE event_code=$1",code).Scan(&n);err!=nil||n!=want{t.Fatalf("%s count=%d want=%d err=%v",code,n,want,err)}}
 down,up:="NETWORK_SERVICE_INTERRUPTED","NETWORK_SERVICE_RESTORED"
 scan();count(down,0)
 exec("INSERT INTO network_agent_health VALUES('a',100,'online',now()-interval '6 minutes'),('b',100,'online',now())")
 scan();count(down,0)
 exec("UPDATE network_agent_health SET last_seen_at=now()-interval '6 minutes'")
 var wg sync.WaitGroup
 errs:=make(chan error,8)
 for i:=0;i<8;i++{wg.Add(1);go func(){defer wg.Done();errs<-s.ScanSNIAvailability(ctx)}()}
 wg.Wait();close(errs);for err:=range errs{if err!=nil{t.Fatal(err)}}
 count(down,1)
 var recipient uuid.UUID
 if err:=s.DB.QueryRow(ctx,"SELECT user_id FROM email_notification_outbox WHERE event_code=$1",down).Scan(&recipient);err!=nil||recipient!=a{t.Fatalf("incorrect recipient %v %v",recipient,err)}
 exec("UPDATE email_notification_outbox SET status='sent',sent_at=now() WHERE event_code=$1",down)
 exec("UPDATE network_agent_health SET last_seen_at=now() WHERE id='b'")
 scan();scan();count(up,1)
 exec("UPDATE network_agent_health SET last_seen_at=now()-interval '6 minutes'")
 scan();count(down,2)
 exec("UPDATE network_agent_health SET last_seen_at=now() WHERE id='a'")
 scan();count(up,1)
 // Simulate SMTP acceptance recorded after the recovery transaction.
 exec("UPDATE email_notification_outbox SET status='sent',sent_at=now() WHERE event_code=$1 AND status='pending'",down)
 scan();count(up,2)
 scan();count(up,2)
 // Each recovery must refer to an interruption actually marked sent.
 var unmatched int
 if err:=s.DB.QueryRow(ctx,`SELECT count(*) FROM email_notification_outbox r WHERE r.event_code=$1 AND NOT EXISTS
 (SELECT 1 FROM email_notification_outbox d WHERE d.event_code=$2 AND d.user_id=r.user_id AND d.dedupe_key=r.dedupe_key AND d.status='sent')`,up,down).Scan(&unmatched);err!=nil||unmatched!=0{t.Fatalf("unmatched recovery count=%d err=%v",unmatched,err)}
}

type activationTestTransport func(context.Context,string,string,string)error
func(f activationTestTransport) SendNotification(ctx context.Context,to,subject,body string)error{return f(ctx,to,subject,body)}

func testActivationDelivery(t *testing.T,ctx context.Context,s Store){
 t.Helper()
 exec:=func(q string,args ...any){t.Helper();if _,err:=s.DB.Exec(ctx,q,args...);err!=nil{t.Fatal(err)}}
 exec("ALTER TABLE users ADD COLUMN email text NOT NULL DEFAULT 'test@example.invalid'")
 exec("ALTER TABLE user_subscriptions ADD COLUMN plan_name text NOT NULL DEFAULT 'Test plan', ADD COLUMN order_number bigint NOT NULL DEFAULT 1, ADD COLUMN activated_at timestamptz")
 u,p:=uuid.New(),uuid.New()
 activated:=time.Now().UTC().Truncate(time.Microsecond)
 exec("INSERT INTO users(id,email_verified,account_status) VALUES($1,true,'active')",u)
 exec("INSERT INTO user_subscriptions(id,user_id,status,starts_at,expires_at,unlimited_bandwidth,used_bytes,data_limit_bytes,activated_at) VALUES($1,$2,'active',now()-interval '1 hour',now()+interval '1 hour',false,0,1000,$3)",p,u,activated)
 payload,err:=json.Marshal(map[string]any{"subscriptionId":p,"activatedAt":activated});if err!=nil{t.Fatal(err)}
 calls:=0
 sender:=SubscriptionSender{Store:s,Transport:activationTestTransport(func(context.Context,string,string,string)error{calls++;return nil})}
 check:=func(code string,want bool){
 t.Helper()
 before:=calls
 err:=sender.Send(ctx,Job{UserID:u,Code:code,Payload:payload})
 if want{if err!=nil||calls!=before+1{t.Fatalf("%s expected delivery: %v",code,err)}}else{var suppressed SuppressedError;if !errors.As(err,&suppressed)||calls!=before{t.Fatalf("%s expected suppression: %v",code,err)}}
 }
 for _,code:=range []string{"PLAN_ACTIVATED","STARTER_PLAN_ACTIVATED","FREE_PLAN_ACTIVATED"}{
 exec("UPDATE user_subscriptions SET used_bytes=0,unlimited_bandwidth=false,expires_at=now()+interval '1 hour' WHERE id=$1",p)
 check(code,true)
 exec("UPDATE user_subscriptions SET used_bytes=1000 WHERE id=$1",p)
 check(code,false)
 exec("UPDATE user_subscriptions SET unlimited_bandwidth=true WHERE id=$1",p)
 check(code,true)
 exec("UPDATE user_subscriptions SET expires_at=now()-interval '1 minute' WHERE id=$1",p)
 check(code,false)
 }
 exec("UPDATE user_subscriptions SET expires_at=now()+interval '1 hour',activated_at=activated_at+interval '1 second' WHERE id=$1",p)
 check("PLAN_ACTIVATED",false)
 exec("UPDATE users SET account_status='deleted' WHERE id=$1",u)
 check("FREE_PLAN_ACTIVATED",false)
 exec("UPDATE users SET account_status='active' WHERE id=$1",u)
 exec("CREATE TABLE free_plan_claims(subscription_id uuid,user_id uuid,source text)")
 exec("UPDATE user_subscriptions SET status='expired',unlimited_bandwidth=false,used_bytes=1000 WHERE id=$1",p)
 for i:=0;i<2;i++{if err:=s.scanSubscription(ctx,p,u);err!=nil{t.Fatal(err)}}
 var n int
 if err:=s.DB.QueryRow(ctx,"SELECT count(*) FROM email_notification_outbox WHERE user_id=$1 AND event_code='BANDWIDTH_100_PERCENT'",u).Scan(&n);err!=nil||n!=1{t.Fatalf("exhaustion count=%d err=%v",n,err)}
 if err:=s.DB.QueryRow(ctx,"SELECT payload FROM email_notification_outbox WHERE user_id=$1 AND event_code='BANDWIDTH_100_PERCENT'",u).Scan(&payload);err!=nil{t.Fatal(err)}
 check("BANDWIDTH_100_PERCENT",true)
 check("BANDWIDTH_80_PERCENT",false)
 exec("UPDATE user_subscriptions SET unlimited_bandwidth=true WHERE id=$1",p)
 check("BANDWIDTH_100_PERCENT",false)
 exec("UPDATE user_subscriptions SET status='active',unlimited_bandwidth=false,used_bytes=950 WHERE id=$1",p)
 var end time.Time
 if err:=s.DB.QueryRow(ctx,"SELECT expires_at FROM user_subscriptions WHERE id=$1",p).Scan(&end);err!=nil{t.Fatal(err)}
 key:=p.String()+":"+end.UTC().Format(time.RFC3339Nano)
 exec("UPDATE email_notification_outbox SET status='failed' WHERE user_id=$1",u)
 for _,pair:=range [][2]string{{"BANDWIDTH_80_PERCENT","BANDWIDTH_95_PERCENT"},{"PLAN_EXPIRES_3_DAYS","PLAN_EXPIRES_1_HOUR"}}{
 check(pair[0],true)
 exec("INSERT INTO email_notification_outbox(user_id,event_code,dedupe_key,payload,status) VALUES($1,$2,$3,$4,'pending')",u,pair[1],key+":other",payload)
 check(pair[0],true)
 exec("INSERT INTO email_notification_outbox(user_id,event_code,dedupe_key,payload,status) VALUES($1,$2,$3,$4,'pending')",u,pair[1],key,payload)
 check(pair[0],false)
 exec("UPDATE email_notification_outbox SET status='failed' WHERE user_id=$1 AND event_code=$2 AND dedupe_key=$3",u,pair[1],key)
 check(pair[0],true)
 exec("UPDATE email_notification_outbox SET status='sent' WHERE user_id=$1 AND event_code=$2 AND dedupe_key=$3",u,pair[1],key)
 check(pair[0],false)
 }
}
