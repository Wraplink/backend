package auth

import (
 "crypto/rand"
 "context"
 "os"
 "log/slog"
 "backend/internal/emailnotifications"
 "backend/internal/token"
 "github.com/google/uuid"
 "encoding/hex"
 "net/http"
 "time"
)

const notificationDeviceCookie = "wraplink_notification_device"

func readNotificationDevice(r *http.Request) string {
 c,err:=r.Cookie(notificationDeviceCookie)
 if err!=nil||len(c.Value)!=64{return ""}
 if _,err=hex.DecodeString(c.Value);err!=nil{return ""}
 return c.Value
}

func newNotificationDevice()(string,error){
 var b [32]byte
 if _,err:=rand.Read(b[:]);err!=nil{return "",err}
 return hex.EncodeToString(b[:]),nil
}

func setNotificationDevice(w http.ResponseWriter,value string,secure bool){
 if value==""{return}
 http.SetCookie(w,&http.Cookie{Name:notificationDeviceCookie,Value:value,Path:"/",HttpOnly:true,Secure:secure,SameSite:http.SameSiteLaxMode,MaxAge:365*24*60*60,Expires:time.Now().Add(365*24*time.Hour)})
}

func notificationDevice(r *http.Request)string{
 if os.Getenv("WRAPLINK_EMAIL_NOTIFICATIONS_ENABLED")!="true"{return ""}
 if value:=readNotificationDevice(r);value!=""{return value}
 value,err:=newNotificationDevice();if err!=nil{return ""};return value
}

func(s *SessionService) recognizeNotificationDevice(ctx context.Context,userID uuid.UUID,value string){
 if value==""||os.Getenv("WRAPLINK_EMAIL_NOTIFICATIONS_ENABLED")!="true"{return}
 err:=func()error{
 tx,err:=s.db.Begin(ctx);if err!=nil{return err};defer tx.Rollback(ctx)
 var locked uuid.UUID
 if err=tx.QueryRow(ctx,"SELECT id FROM users WHERE id=$1 AND account_status='active' FOR UPDATE",userID).Scan(&locked);err!=nil{return err}
 if _,err=tx.Exec(ctx,"DELETE FROM email_notification_known_devices WHERE user_id=$1 AND last_seen_at < now()-interval '365 days'",userID);err!=nil{return err}
 hash:=token.Hash(value)
 var prior,known bool
 if err=tx.QueryRow(ctx,`SELECT EXISTS(SELECT 1 FROM email_notification_known_devices WHERE user_id=$1),
 EXISTS(SELECT 1 FROM email_notification_known_devices WHERE user_id=$1 AND device_token_hash=$2)`,userID,hash).Scan(&prior,&known);err!=nil{return err}
 if _,err=tx.Exec(ctx,`INSERT INTO email_notification_known_devices(user_id,device_token_hash) VALUES($1,$2)
 ON CONFLICT(user_id,device_token_hash) DO UPDATE SET last_seen_at=now()`,userID,hash);err!=nil{return err}
 if prior&&!known{
 if _,err=emailnotifications.EnqueueTx(ctx,tx,userID,"NEW_DEVICE_LOGIN",uuid.NewString(),map[string]any{});err!=nil{return err}
 }
 return tx.Commit(ctx)
 }()
 if err!=nil{slog.Warn("browser recognition failed","error",err)}
}
