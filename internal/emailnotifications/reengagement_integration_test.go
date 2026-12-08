package emailnotifications

import (
 "context"
 "errors"
 "sync"
 "testing"

 "github.com/google/uuid"
)

func testReengagement(t *testing.T,ctx context.Context,s Store,actor uuid.UUID){
 t.Helper()
 exec:=func(q string,args ...any){t.Helper();if _,err:=s.DB.Exec(ctx,q,args...);err!=nil{t.Fatal(err)}}
 exec("ALTER TABLE users ADD COLUMN created_at timestamptz NOT NULL DEFAULT now(), ADD COLUMN last_login_at timestamptz")
 exec("CREATE TABLE payments(user_id uuid,subscription_id uuid,amount_minor bigint,status text)")
 user:=uuid.New()
 exec("INSERT INTO users(id,email_verified,account_status,created_at) VALUES($1,true,'active',now()-interval '40 days')",user)
 exec("INSERT INTO email_notification_preferences(user_id,event_code,enabled) VALUES($1,'USER_INACTIVE',true),($1,'USER_NO_PLAN_PURCHASED',true)",user)
 scan:=func(){t.Helper();if err:=s.ScanReengagement(ctx);err!=nil{t.Fatal(err)}}
 count:=func(want int){t.Helper();var n int;if err:=s.DB.QueryRow(ctx,"SELECT count(*) FROM email_notification_outbox WHERE user_id=$1 AND event_code IN ('USER_INACTIVE','USER_NO_PLAN_PURCHASED')",user).Scan(&n);err!=nil||n!=want{t.Fatalf("marketing jobs=%d want=%d err=%v",n,want,err)}}
 scan();count(0)
 for _,code:=range []string{"USER_INACTIVE","USER_NO_PLAN_PURCHASED"}{if err:=s.SetEnabled(ctx,actor,code,true);err!=nil{t.Fatal(err)}}
 scan();count(0)
 exec("INSERT INTO legal_acceptances VALUES($1,true)",user)
 exec("UPDATE email_notification_preferences SET enabled=false WHERE user_id=$1",user)
 scan();count(0)
 exec("UPDATE email_notification_preferences SET enabled=true WHERE user_id=$1",user)
 exec("UPDATE email_notification_marketing_settings SET inactivity_days=60,purchase_days=60 WHERE singleton")
 scan();count(0)
 exec("UPDATE email_notification_marketing_settings SET inactivity_days=30,purchase_days=7 WHERE singleton")
 var wg sync.WaitGroup
 errs:=make(chan error,8)
 for i:=0;i<8;i++{wg.Add(1);go func(){defer wg.Done();errs<-s.ScanReengagement(ctx)}()}
 wg.Wait();close(errs);for err:=range errs{if err!=nil{t.Fatal(err)}}
 count(1)
 var job Job
 job.UserID=user
 if err:=s.DB.QueryRow(ctx,"SELECT id,event_code,payload FROM email_notification_outbox WHERE user_id=$1 AND event_code='USER_INACTIVE'",user).Scan(&job.ID,&job.Code,&job.Payload);err!=nil{t.Fatal(err)}
 calls:=0
 sender:=SubscriptionSender{Store:s,Transport:activationTestTransport(func(context.Context,string,string,string)error{calls++;return nil})}
 if err:=sender.Send(ctx,job);err!=nil||calls!=1{t.Fatalf("eligible send: %v calls=%d",err,calls)}
 exec("UPDATE users SET last_login_at=now() WHERE id=$1",user)
 var suppressed SuppressedError
 if err:=sender.Send(ctx,job);!errors.As(err,&suppressed)||calls!=1{t.Fatalf("stale login reminder: %v",err)}
 exec("UPDATE email_notification_outbox SET status='sent',sent_at=now() WHERE id=$1",job.ID)
 scan();count(1)
 exec("UPDATE email_notification_outbox SET sent_at=now()-interval '8 days' WHERE id=$1",job.ID)
 scan();count(2)
 if err:=s.DB.QueryRow(ctx,"SELECT id,event_code,payload FROM email_notification_outbox WHERE user_id=$1 AND event_code='USER_NO_PLAN_PURCHASED'",user).Scan(&job.ID,&job.Code,&job.Payload);err!=nil{t.Fatal(err)}
 exec("INSERT INTO payments VALUES($1,$2,100,'succeeded')",user,uuid.New())
 if err:=sender.Send(ctx,job);!errors.As(err,&suppressed)||calls!=1{t.Fatalf("stale purchase reminder: %v",err)}
 exec("DELETE FROM payments WHERE user_id=$1",user)
 exec("UPDATE legal_acceptances SET marketing_consent=false WHERE user_id=$1",user)
 if err:=sender.Send(ctx,job);!errors.As(err,&suppressed)||calls!=1{t.Fatalf("withdrawn consent: %v",err)}
}
