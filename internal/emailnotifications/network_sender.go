package emailnotifications

import (
 "context"
 "encoding/json"
 "errors"
 "strings"
 "github.com/google/uuid"
 "github.com/jackc/pgx/v5"
)

func(s SubscriptionSender) sendDisconnect(ctx context.Context,job Job)error{
 var p struct{CommandID uuid.UUID `json:"commandId"`}
 if json.Unmarshal(job.Payload,&p)!=nil||p.CommandID==uuid.Nil{return permanentFailure{errors.New("invalid disconnect payload")}}
 var recipient,locale string
 err:=s.Store.DB.QueryRow(ctx,`SELECT u.email,COALESCE(to_jsonb(u)->>'locale','fa')
 FROM users u JOIN network_sessions ns ON ns.user_id=u.id
 JOIN network_disconnect_commands c ON c.network_session_id=ns.id
 WHERE u.id=$1 AND c.id=$2 AND c.state='succeeded' AND c.actor_user_id<>u.id
 AND u.email_verified AND u.account_status='active'`,job.UserID,p.CommandID).Scan(&recipient,&locale)
 if errors.Is(err,pgx.ErrNoRows){return permanentFailure{err}};if err!=nil{return err}
 subject,body:="WrapLink session disconnected","An administrator disconnected one of your network sessions. You may reconnect if your plan permits. Contact support if you need assistance."
 if strings.HasPrefix(strings.ToLower(locale),"fa"){subject,body="قطع نشست ورپ‌لینک","یکی از نشست‌های شبکه شما توسط مدیر قطع شد. در صورت مجاز بودن بسته می‌توانید دوباره متصل شوید. در صورت نیاز با پشتیبانی تماس بگیرید."}
 return s.Transport.SendNotification(ctx,recipient,subject,body+"\n"+strings.TrimRight(s.FrontendURL,"/"))
}

func(s SubscriptionSender) sendIPChanged(ctx context.Context,job Job)error{
 var recipient,locale string
 err:=s.Store.DB.QueryRow(ctx,`SELECT email,COALESCE(to_jsonb(users)->>'locale','fa') FROM users WHERE id=$1 AND email_verified AND account_status='active'`,job.UserID).Scan(&recipient,&locale)
 if errors.Is(err,pgx.ErrNoRows){return permanentFailure{err}};if err!=nil{return err}
 subject,body:="WrapLink registered IP changed","Your registered connection IP address was changed. If you did not make this change, review your account and contact support."
 if strings.HasPrefix(strings.ToLower(locale),"fa"){subject,body="تغییر نشانی IP ورپ‌لینک","نشانی IP ثبت‌شده اتصال شما تغییر کرد. اگر این تغییر توسط شما انجام نشده است، حساب خود را بررسی کنید و با پشتیبانی تماس بگیرید."}
 return s.Transport.SendNotification(ctx,recipient,subject,body+"\n"+strings.TrimRight(s.FrontendURL,"/"))
}
