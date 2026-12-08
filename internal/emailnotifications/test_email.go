package emailnotifications

import (
 "net/http"
 "context"
 "time"
 "backend/internal/requestcontext"
)

func(h AdminHandler) TestEmail(w http.ResponseWriter,r *http.Request){
 actor,ok:=requestcontext.UserID(r.Context());if !ok{fail(w,401,"authentication required");return}
 if h.Transport==nil{fail(w,503,"email transport unavailable");return}
 ctx:=r.Context()
 var recipient string
 var verified bool
 if err:=h.Store.DB.QueryRow(ctx,"SELECT email,email_verified FROM users WHERE id=$1",actor).Scan(&recipient,&verified);err!=nil{fail(w,500,"could not load recipient");return}
 if !verified{fail(w,409,"verified email required");return}
 tag,err:=h.Store.DB.Exec(ctx,`INSERT INTO email_notification_test_cooldown(user_id,last_requested_at) VALUES($1,now())
 ON CONFLICT(user_id) DO UPDATE SET last_requested_at=now()
 WHERE email_notification_test_cooldown.last_requested_at<=now()-interval '1 minute'`,actor)
 if err!=nil{fail(w,500,"could not reserve test email");return}
 if tag.RowsAffected()==0{w.Header().Set("Retry-After","60");fail(w,429,"test email cooldown");return}
 sendCtx,cancel:=context.WithTimeout(ctx,30*time.Second);defer cancel()
 if err=h.Transport.SendNotification(sendCtx,recipient,"WrapLink email delivery test | تست ایمیل ورپ‌لینک","This is a test of WrapLink email delivery.\nاین پیام برای آزمایش ارسال ایمیل ورپ‌لینک است.");err!=nil{fail(w,502,"test email delivery failed");return}
 respond(w,200,map[string]bool{"acceptedByRelay":true})
}
