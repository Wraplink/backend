package emailnotifications

import (
 "context"
 "encoding/json"
 "errors"
 "fmt"
 "strings"
 "time"

 "github.com/jackc/pgx/v5"
)

func(s SubscriptionSender) sendUnusualUsage(ctx context.Context,job Job)error{
 var p struct{Day string `json:"day"`;Bytes float64 `json:"bytes"`;Baseline float64 `json:"baseline"`}
 if json.Unmarshal(job.Payload,&p)!=nil||p.Bytes<5e9||p.Baseline<=0||p.Bytes<5*p.Baseline{return permanentFailure{errors.New("invalid usage alert")}}
 day,err:=time.Parse("2006-01-02",p.Day)
 if err!=nil||time.Since(day)>72*time.Hour||day.After(time.Now()){return permanentFailure{errors.New("stale usage alert")}}
 var recipient,locale string
 err=s.Store.DB.QueryRow(ctx,"SELECT email,COALESCE(to_jsonb(users)->>'locale','fa') FROM users WHERE id=$1 AND email_verified AND account_status='active'",job.UserID).Scan(&recipient,&locale)
 if errors.Is(err,pgx.ErrNoRows){return permanentFailure{err}}
 if err!=nil{return err}
 subject:="Unusually high WrapLink bandwidth usage"
 body:=fmt.Sprintf("On %s (UTC), your recorded usage was %.2f GB, compared with your previous seven-day daily average of %.2f GB. If unexpected, review your connected devices and contact support.",p.Day,p.Bytes/1e9,p.Baseline/1e9)
 if strings.HasPrefix(strings.ToLower(locale),"fa"){
 subject="مصرف غیرمعمول ترافیک ورپ‌لینک"
 body=fmt.Sprintf("در تاریخ %s (UTC)، مصرف ثبت‌شده شما %.2f گیگابایت بود. میانگین مصرف روزانه هفت روز قبل %.2f گیگابایت بوده است. اگر این مصرف غیرمنتظره است، دستگاه‌های متصل را بررسی کنید و با پشتیبانی تماس بگیرید.",p.Day,p.Bytes/1e9,p.Baseline/1e9)
 }
 return s.Transport.SendNotification(ctx,recipient,subject,body+"\n\n"+s.FrontendURL)
}
