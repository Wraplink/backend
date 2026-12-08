package emailnotifications

import (
 "context"
 "encoding/json"
 "errors"
 "fmt"
 "strings"
 "time"
 "github.com/google/uuid"
 "github.com/jackc/pgx/v5"
)

func(s SubscriptionSender) sendOrder(ctx context.Context,job Job)error{
 var p struct{SubscriptionID uuid.UUID `json:"subscriptionId"`;ActivatedAt *time.Time `json:"activatedAt"`}
 if json.Unmarshal(job.Payload,&p)!=nil||p.SubscriptionID==uuid.Nil{return permanentFailure{errors.New("invalid order payload")}}
 var recipient,locale,plan,status string
 var verified,usable bool
 var number int64
 var activated *time.Time
 err:=s.Store.DB.QueryRow(ctx,`SELECT u.email,COALESCE(to_jsonb(u)->>'locale','fa'),u.email_verified,p.plan_name,p.status,p.order_number,p.activated_at,COALESCE(p.status='active' AND p.starts_at<=now() AND p.expires_at>now() AND (p.unlimited_bandwidth OR p.used_bytes<p.data_limit_bytes),false) FROM users u JOIN user_subscriptions p ON p.user_id=u.id WHERE u.id=$1 AND p.id=$2 AND u.account_status='active'`,job.UserID,p.SubscriptionID).Scan(&recipient,&locale,&verified,&plan,&status,&number,&activated,&usable)
 if errors.Is(err,pgx.ErrNoRows){return SuppressedError{err}}
 if err!=nil{return err}
 if !verified{return SuppressedError{errors.New("unverified recipient")}}
 subject,message,label:="WrapLink order created","Your order has been created.","Plan"
 switch job.Code{
 case "ORDER_CREATED":
 case "STARTER_PLAN_ACTIVATED","FREE_PLAN_ACTIVATED":
 if !usable{return SuppressedError{errors.New("activation no longer applicable")}}
 subject,message="WrapLink free plan activated","Your free subscription has been activated."
 if job.Code=="STARTER_PLAN_ACTIVATED"{subject,message="WrapLink starter plan activated","Your starter trial has been activated."}
 case "PLAN_ACTIVATED":
 if !usable||activated==nil||p.ActivatedAt==nil||!activated.Equal(*p.ActivatedAt){return SuppressedError{errors.New("activation no longer applicable")}}
 subject,message="WrapLink plan activated","Your subscription is now active."
 case "ORDER_CANCELLED":
 if status!="cancelled"{return permanentFailure{errors.New("order no longer cancelled")}}
 subject,message="WrapLink order cancelled","Your order was cancelled."
 default:return permanentFailure{errors.New("unsupported order event")}
 }
 if strings.HasPrefix(strings.ToLower(locale),"fa"){
 label="طرح";subject,message="ثبت سفارش ورپ‌لینک","سفارش شما ثبت شد."
 if job.Code=="ORDER_CANCELLED"{subject,message="لغو سفارش ورپ‌لینک","سفارش شما لغو شد."}
 if job.Code=="PLAN_ACTIVATED"{subject,message="فعال‌سازی اشتراک ورپ‌لینک","اشتراک شما فعال شد."}
 if job.Code=="STARTER_PLAN_ACTIVATED"{subject,message="فعال‌سازی طرح آغازین ورپ‌لینک","طرح آغازین شما فعال شد."}
 if job.Code=="FREE_PLAN_ACTIVATED"{subject,message="فعال‌سازی طرح رایگان ورپ‌لینک","طرح رایگان شما فعال شد."}
 }
 return s.Transport.SendNotification(ctx,recipient,subject,fmt.Sprintf("%s\nWL-%d\n%s: %s\n%s",message,number,label,plan,strings.TrimRight(s.FrontendURL,"/")))
}
