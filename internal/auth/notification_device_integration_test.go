package auth

import (
 "context"
 "os"
 "sync"
 "testing"
 "time"

 "backend/internal/emailnotifications"
 "github.com/google/uuid"
 "github.com/jackc/pgx/v5"
 "github.com/jackc/pgx/v5/pgxpool"
)

func TestNotificationDeviceRecognition(t *testing.T){
 dsn:=os.Getenv("TEST_DATABASE_URL");if dsn==""{t.Skip("requires PostgreSQL")}
 t.Setenv("WRAPLINK_EMAIL_NOTIFICATIONS_ENABLED","true")
 ctx,cancel:=context.WithTimeout(context.Background(),time.Minute);defer cancel()
 root,err:=pgxpool.New(ctx,dsn);if err!=nil{t.Fatal(err)};defer root.Close()
 name:="device_test_"+uuid.NewString()
 schema:=pgx.Identifier{name}.Sanitize()
 if _,err=root.Exec(ctx,"CREATE SCHEMA "+schema);err!=nil{t.Fatal(err)}
 defer root.Exec(context.Background(),"DROP SCHEMA "+schema+" CASCADE")
 cfg,err:=pgxpool.ParseConfig(dsn);if err!=nil{t.Fatal(err)}
 cfg.ConnConfig.RuntimeParams["search_path"]=name
 db,err:=pgxpool.NewWithConfig(ctx,cfg);if err!=nil{t.Fatal(err)};defer db.Close()
 if _,err=db.Exec(ctx,"CREATE TABLE users(id uuid PRIMARY KEY,account_status text NOT NULL DEFAULT 'active')");err!=nil{t.Fatal(err)}
 if err=(emailnotifications.Store{DB:db}).Migrate(ctx);err!=nil{t.Fatal(err)}
 user:=uuid.New()
 if _,err=db.Exec(ctx,"INSERT INTO users(id) VALUES($1)",user);err!=nil{t.Fatal(err)}
 service:=NewSessionService(db)
 a,err:=newNotificationDevice();if err!=nil{t.Fatal(err)}
 b,err:=newNotificationDevice();if err!=nil{t.Fatal(err)}
 assertCounts:=func(devices,jobs int){
 t.Helper()
 var d,j int
 if err:=db.QueryRow(ctx,"SELECT count(*) FROM email_notification_known_devices WHERE user_id=$1",user).Scan(&d);err!=nil{t.Fatal(err)}
 if err:=db.QueryRow(ctx,"SELECT count(*) FROM email_notification_outbox WHERE user_id=$1 AND event_code='NEW_DEVICE_LOGIN'",user).Scan(&j);err!=nil{t.Fatal(err)}
 if d!=devices||j!=jobs{t.Fatalf("devices/jobs=%d/%d, want %d/%d",d,j,devices,jobs)}
 }
 service.recognizeNotificationDevice(ctx,user,a)
 assertCounts(1,0)
 service.recognizeNotificationDevice(ctx,user,a)
 assertCounts(1,0)
 var wg sync.WaitGroup
 for i:=0;i<8;i++{wg.Add(1);go func(){defer wg.Done();service.recognizeNotificationDevice(ctx,user,b)}()}
 wg.Wait()
 assertCounts(2,1)
 service.recognizeNotificationDevice(ctx,user,b)
 assertCounts(2,1)
 service.recognizeNotificationDevice(ctx,user,"")
 assertCounts(2,1)
 var raw int
 if err:=db.QueryRow(ctx,"SELECT count(*) FROM email_notification_known_devices WHERE device_token_hash IN ($1,$2)",a,b).Scan(&raw);err!=nil||raw!=0{t.Fatalf("raw identifier persisted: %d %v",raw,err)}
 if _,err=db.Exec(ctx,"UPDATE email_notification_known_devices SET last_seen_at=now()-interval '366 days' WHERE user_id=$1",user);err!=nil{t.Fatal(err)}
 if err=(emailnotifications.Store{DB:db}).CleanupKnownDevices(ctx);err!=nil{t.Fatal(err)}
 assertCounts(0,1)
 service.recognizeNotificationDevice(ctx,user,a)
 service.recognizeNotificationDevice(ctx,user,b)
 assertCounts(2,2)
 if _,err=db.Exec(ctx,"UPDATE users SET account_status='deleted' WHERE id=$1",user);err!=nil{t.Fatal(err)}
 if err=(emailnotifications.Store{DB:db}).CleanupKnownDevices(ctx);err!=nil{t.Fatal(err)}
 assertCounts(0,2)
 service.recognizeNotificationDevice(ctx,user,a)
 assertCounts(0,2)
}
