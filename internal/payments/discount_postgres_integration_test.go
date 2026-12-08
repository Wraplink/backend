package payments

import (
 "context"
 "os"
 "testing"
 "time"

 "github.com/google/uuid"
 "github.com/jackc/pgx/v5/pgxpool"
)

func TestDiscountPostgresIntegration(t *testing.T) {
 dsn := os.Getenv("WRAPLINK_TEST_DATABASE_URL")
 if dsn == "" { t.Skip("disposable PostgreSQL database required") }
 ctx,cancel := context.WithTimeout(context.Background(),30*time.Second)
 defer cancel()
 db,err := pgxpool.New(ctx,dsn)
 if err != nil { t.Fatal(err) }
 defer db.Close()
 tx,err := db.Begin(ctx)
 if err != nil { t.Fatal(err) }
 defer tx.Rollback(context.Background())
 owner,other := uuid.New(),uuid.New()
 for _,id := range []uuid.UUID{owner,other} {
 if _,err=tx.Exec(ctx,"INSERT INTO users(id,email,full_name,account_status,email_verified) VALUES($1,$2,'Discount test','active',true)",id,id.String()+"@example.invalid");err!=nil {t.Fatal(err)}
 }
 checkConsent:=func(want bool){
 t.Helper()
 var got bool
 if err:=discountMarketingConsent(ctx,tx,owner,&got);err!=nil||got!=want{t.Fatalf("marketing consent=%v want=%v err=%v",got,want,err)}
 }
 checkConsent(false)
 if _,err=tx.Exec(ctx,"INSERT INTO legal_acceptances(user_id,terms_version,privacy_version,marketing_consent,ip_address) VALUES($1,'test','test',true,'127.0.0.1')",owner);err!=nil{t.Fatal(err)}
 checkConsent(true)
 if _,err=tx.Exec(ctx,"UPDATE legal_acceptances SET marketing_consent=false WHERE user_id=$1",owner);err!=nil{t.Fatal(err)}
 checkConsent(false)
 for _,assigned := range []*uuid.UUID{nil,&owner} {
 id:=uuid.New()
 code:="TEST-"+id.String()
 if _,err=tx.Exec(ctx,"INSERT INTO discount_codes(id,code,discount_type,discount_value,assigned_user_id,max_redemptions) VALUES($1,upper($2),'percent',2500,$3,1)",id,code,assigned);err!=nil {t.Fatal(err)}
 var actual *uuid.UUID
 if err=tx.QueryRow(ctx,"SELECT assigned_user_id FROM discount_codes WHERE id=$1 FOR UPDATE",id).Scan(&actual);err!=nil {t.Fatal(err)}
 if !discountAvailableToUser(actual,owner) || discountAvailableToUser(actual,other)!=(assigned==nil) {t.Fatal("incorrect persisted ownership")}
 if assigned!=nil {
 attempt:=uuid.New()
 if _,err=tx.Exec(ctx,"INSERT INTO discount_email_attempts(id,discount_id,admin_id,status) VALUES($1,$2,$3,'pending')",attempt,id,other);err!=nil {t.Fatal(err)}
 if _,err=tx.Exec(ctx,"UPDATE discount_email_attempts SET status='sent' WHERE id=$1",attempt);err!=nil {t.Fatal(err)}
 var status string
 if err=tx.QueryRow(ctx,"SELECT status FROM discount_email_attempts WHERE discount_id=$1 ORDER BY attempted_at DESC LIMIT 1",id).Scan(&status);err!=nil || status!="sent" {t.Fatalf("email status=%s error=%v",status,err)}
 }
 }
}
