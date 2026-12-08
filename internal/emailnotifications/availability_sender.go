package emailnotifications

import (
 "context"
 "encoding/json"
 "errors"
 "strings"
 "github.com/google/uuid"
 "github.com/jackc/pgx/v5"
)

func(s SubscriptionSender) sendAvailability(ctx context.Context,job Job)error{
 var p struct{IncidentID uuid.UUID `json:"incidentId"`}
 if json.Unmarshal(job.Payload,&p)!=nil||p.IncidentID==uuid.Nil{return permanentFailure{errors.New("invalid incident")}}
 var recipient,locale string
 var healthy,matching bool
 err:=s.Store.DB.QueryRow(ctx,`SELECT u.email,COALESCE(to_jsonb(u)->>'locale','fa'),a.healthy,COALESCE(a.incident_id=$2,false)
 FROM users u CROSS JOIN email_notification_sni_availability a
 WHERE u.id=$1 AND u.email_verified AND u.account_status='active' AND a.singleton`,job.UserID,p.IncidentID).Scan(&recipient,&locale,&healthy,&matching)
 if errors.Is(err,pgx.ErrNoRows){return permanentFailure{err}}
 if err!=nil{return err}
 interrupted:=job.Code=="NETWORK_SERVICE_INTERRUPTED"
 if (interrupted&&(healthy||!matching))||(!interrupted&&!healthy){return permanentFailure{errors.New("incident notification no longer current")}}
 subject:="WrapLink network connectivity restored"
 body:="Connectivity to at least one SNI edge agent has returned. This does not guarantee end-to-end connectivity. Please retry your connection."
 if interrupted{subject="WrapLink network connectivity interruption";body="All registered SNI edge agents have stopped reporting healthy heartbeats. Your smart routing service may be affected."}
 if strings.HasPrefix(strings.ToLower(locale),"fa"){
 subject="بازگشت ارتباط شبکه ورپ‌لینک";body="ارتباط با حداقل یک عامل شبکه SNI برقرار شده است. لطفاً اتصال خود را دوباره بررسی کنید."
 if interrupted{subject="اختلال ارتباط شبکه ورپ‌لینک";body="هیچ‌یک از عامل‌های ثبت‌شده SNI گزارش سلامت اخیر ندارند. ممکن است سرویس مسیریابی هوشمند شما تحت تأثیر قرار گرفته باشد."}
 }
 return s.Transport.SendNotification(ctx,recipient,subject,body+"\n\n"+s.FrontendURL)
}
