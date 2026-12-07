package emailnotifications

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
 enqueue("retry");sendErr=errors.New("temporary");run();assertStatus("retry","pending",1)
 if _,err=db.Exec(ctx,"UPDATE email_notification_outbox SET available_at=now() WHERE dedupe_key='retry'");err!=nil{t.Fatal(err)}
 sendErr=nil;run();assertStatus("retry","sent",2)
 enqueue("permanent");sendErr=permanentFailure{errors.New("invalid recipient")};run();assertStatus("permanent","failed",1)
 worked,err:=w.RunOnce(ctx);if err!=nil||worked{t.Fatalf("expected empty queue: %v %v",worked,err)}
}
