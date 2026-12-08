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

type Transport interface {
 SendNotification(context.Context,string,string,string)error
}

type SubscriptionSender struct {
 Store Store
 Transport Transport
 FrontendURL string
}

type permanentFailure struct{error}
func(permanentFailure)Permanent()bool{return true}

type subscriptionPayload struct{
 SubscriptionID uuid.UUID `json:"subscriptionId"`
 ExpiresAt time.Time `json:"expiresAt"`
}

func(s SubscriptionSender)Send(ctx context.Context,job Job)error{
 if job.Code=="USER_INACTIVE"||job.Code=="USER_NO_PLAN_PURCHASED"{return s.sendReengagement(ctx,job)}
 if job.Code=="NETWORK_SERVICE_INTERRUPTED"||job.Code=="NETWORK_SERVICE_RESTORED"{return s.sendAvailability(ctx,job)}
 if job.Code=="BANDWIDTH_UNUSUAL_USAGE"{return s.sendUnusualUsage(ctx,job)}
 if publicationCode(job.Code){return s.sendAdminMessage(ctx,job)}
 if job.Code=="ADMIN_MESSAGE_RECEIVED"{return s.sendAdminMessage(ctx,job)}
 if job.Code=="ORDER_PAYMENT_FAILED"||job.Code=="PAYMENT_REFUNDED"{return s.sendPaymentOutcome(ctx,job)}
 if job.Code=="WALLET_LOW_BALANCE"{return s.sendLowWallet(ctx,job)}
 if job.Code=="NETWORK_IP_CHANGED"{return s.sendIPChanged(ctx,job)}
 if job.Code=="NETWORK_SESSION_DISCONNECTED"{return s.sendDisconnect(ctx,job)}
 if job.Code=="SUPPORT_TICKET_CREATED"||job.Code=="SUPPORT_TICKET_REPLIED"||job.Code=="SUPPORT_TICKET_RESOLVED"||job.Code=="SUPPORT_TICKET_CLOSED"{return s.sendSupport(ctx,job)}
 if job.Code=="PAYMENT_REJECTED"||job.Code=="PAYMENT_PENDING_REVIEW"|| (job.Code=="PAYMENT_APPROVED"&&(strings.HasPrefix(jobKeyHint(job.Payload),"receipt"))){return s.sendReceipt(ctx,job)}
 switch job.Code{case "ORDER_PAID","WALLET_DEBITED","WALLET_CREDITED","PAYMENT_APPROVED":return s.sendPayment(ctx,job)}
 if job.Code=="ORDER_CREATED"||job.Code=="ORDER_CANCELLED"||job.Code=="PLAN_ACTIVATED"||job.Code=="STARTER_PLAN_ACTIVATED"||job.Code=="FREE_PLAN_ACTIVATED"{return s.sendOrder(ctx,job)}
 switch job.Code{case "DISCOUNT_ASSIGNED","DISCOUNT_EXPIRES_SOON","DISCOUNT_EXPIRED":return s.sendDiscount(ctx,job)}
 switch job.Code{case "NEW_DEVICE_LOGIN","SUSPICIOUS_LOGIN","ACCOUNT_DISABLED","ACCOUNT_DELETION_REQUESTED","ACCOUNT_UNLOCKED","ACCOUNT_LOCKED","ACCOUNT_REGISTERED","PASSWORD_CHANGED","EMAIL_VERIFIED":return s.sendSecurity(ctx,job)}
 var payload subscriptionPayload
 if err:=json.Unmarshal(job.Payload,&payload);err!=nil||payload.SubscriptionID==uuid.Nil{return permanentFailure{errors.New("invalid subscription payload")}}
 var recipient,locale,plan,status string
 var verified,unlimited bool
 var end time.Time
 var used,quota int64
 err:=s.Store.DB.QueryRow(ctx,`SELECT u.email,COALESCE(to_jsonb(u)->>'locale','fa'),u.email_verified,
 p.plan_name,p.status,p.expires_at,p.used_bytes,p.data_limit_bytes,p.unlimited_bandwidth
 FROM users u JOIN user_subscriptions p ON p.user_id=u.id
 WHERE u.id=$1 AND p.id=$2 AND p.expires_at IS NOT NULL AND u.account_status='active'`,job.UserID,payload.SubscriptionID).
 Scan(&recipient,&locale,&verified,&plan,&status,&end,&used,&quota,&unlimited)
 if errors.Is(err,pgx.ErrNoRows){return SuppressedError{errors.New("subscription or recipient no longer exists")}}
 if err!=nil{return err}
 if !verified||!end.Equal(payload.ExpiresAt)||(status!="active"&&status!="expired"){return SuppressedError{errors.New("notification no longer applicable")}}
 now:=time.Now()
 if job.Code=="PLAN_EXPIRED"||job.Code=="STARTER_PLAN_EXPIRED" {
 if end.After(now){return SuppressedError{errors.New("plan not expired")}}
 }else if job.Code=="BANDWIDTH_100_PERCENT"{
 if unlimited||quota<=0||used<quota{return SuppressedError{errors.New("bandwidth exhaustion no longer applicable")}}
 }else if !end.After(now)||status!="active"{return SuppressedError{errors.New("reminder no longer applicable")}}
 // Suppress a lower threshold only when a higher-priority occurrence was
 // actually queued and has not been suppressed or permanently failed.
 if strings.HasPrefix(job.Code,"BANDWIDTH_")&&strings.HasSuffix(job.Code,"_PERCENT"){
 var percent int64
 if _,err:=fmt.Sscanf(job.Code,"BANDWIDTH_%d_PERCENT",&percent);err!=nil{return permanentFailure{err}}
 var higher []string
 for _,threshold:=range bandwidthThresholds{if threshold>percent{higher=append(higher,fmt.Sprintf("BANDWIDTH_%d_PERCENT",threshold))}}
 if len(higher)>0{
 var superseded bool
 key:=payload.SubscriptionID.String()+":"+end.UTC().Format(time.RFC3339Nano)
 err:=s.Store.DB.QueryRow(ctx,`SELECT EXISTS(SELECT 1 FROM email_notification_outbox WHERE user_id=$1 AND dedupe_key=$2 AND event_code=ANY($3::text[]) AND status IN ('pending','processing','sent'))`,job.UserID,key,higher).Scan(&superseded)
 if err!=nil{return err}
 if superseded{return SuppressedError{errors.New("higher bandwidth notification already queued")}}
 }
 }
 // Expiration reminders use the same period key as bandwidth warnings.
 if strings.HasPrefix(job.Code,"PLAN_EXPIRES_"){
 higher:=[]string{"PLAN_EXPIRED","STARTER_PLAN_EXPIRED"}
 for _,threshold:=range expirationThresholds{
 if threshold.code==job.Code{break}
 higher=append(higher,threshold.code)
 }
 var superseded bool
 key:=payload.SubscriptionID.String()+":"+end.UTC().Format(time.RFC3339Nano)
 err:=s.Store.DB.QueryRow(ctx,`SELECT EXISTS(SELECT 1 FROM email_notification_outbox WHERE user_id=$1 AND dedupe_key=$2 AND event_code=ANY($3::text[]) AND status IN ('pending','processing','sent'))`,job.UserID,key,higher).Scan(&superseded)
 if err!=nil{return err}
 if superseded{return SuppressedError{errors.New("more urgent expiration notification already queued")}}
 }
 code:=job.Code
 if code=="STARTER_PLAN_EXPIRED"{code="PLAN_EXPIRED"}
 subject,body,err:=renderSubscription(code,locale,plan,end,used,quota,unlimited,s.FrontendURL)
 if err!=nil{return permanentFailure{err}}
 return s.Transport.SendNotification(ctx,recipient,subject,body)
}

func jobKeyHint(payload json.RawMessage)string{
 var p struct{ReceiptID uuid.UUID `json:"receiptId"`;GroupID uuid.UUID `json:"groupId"`}
 if json.Unmarshal(payload,&p)==nil&&(p.ReceiptID!=uuid.Nil||p.GroupID!=uuid.Nil){return "receipt"};return ""
}
func renderSubscription(code,locale,plan string,end time.Time,used,quota int64,unlimited bool,frontend string)(string,string,error){
 fa:=strings.HasPrefix(strings.ToLower(locale),"fa")
 link:=strings.TrimRight(frontend,"/")+"/market"
 if code=="BANDWIDTH_LOW_REMAINING"{
 if !lowRemainingEligible(used,quota,unlimited){return "","",errors.New("remaining quota warning no longer applicable")}
 if fa{return "هشدار حجم باقی‌مانده ورپ‌لینک",fmt.Sprintf("حجم باقی‌مانده بسته %s به %.2f گیگابایت رسیده است.\nمشاهده بسته‌ها: %s",plan,float64(quota-used)/1e9,link),nil}
 return "WrapLink low remaining data",fmt.Sprintf("Your %s plan has %.2f GB remaining.\nView plans: %s",plan,float64(quota-used)/1e9,link),nil
 }
 if strings.HasPrefix(code,"BANDWIDTH_")&&strings.HasSuffix(code,"_PERCENT"){
 var percent int64
 if _,err:=fmt.Sscanf(code,"BANDWIDTH_%d_PERCENT",&percent);err!=nil||unlimited||quota<=0||!thresholdReached(used,quota,percent){return "","",errors.New("bandwidth reminder no longer applicable")}
 if fa{return fmt.Sprintf("هشدار مصرف حجم ورپ‌لینک (%d%%)",percent),fmt.Sprintf("مصرف حجم بسته %s به حد هشدار %d درصد رسیده است.\nحجم مصرف‌شده: %.2f گیگابایت\nحجم بسته: %.2f گیگابایت\nمشاهده بسته‌ها: %s",plan,percent,float64(used)/1e9,float64(quota)/1e9,link),nil}
 return fmt.Sprintf("WrapLink bandwidth warning (%d%%)",percent),fmt.Sprintf("Your %s plan has reached the %d%% usage threshold.\nUsed: %.2f GB\nQuota: %.2f GB\nView plans: %s",plan,percent,float64(used)/1e9,float64(quota)/1e9,link),nil
 }
 if code=="PLAN_EXPIRED"{
 if fa{return "بسته ورپ‌لینک شما منقضی شد",fmt.Sprintf("اعتبار بسته %s به پایان رسیده است.\nخرید بسته: %s",plan,link),nil}
 return "Your WrapLink plan has expired",fmt.Sprintf("Your %s plan has expired.\nView plans: %s",plan,link),nil
 }
 switch code{case "PLAN_EXPIRES_7_DAYS","PLAN_EXPIRES_3_DAYS","PLAN_EXPIRES_24_HOURS","PLAN_EXPIRES_1_HOUR":
 if fa{return "یادآوری پایان اعتبار بسته ورپ‌لینک",fmt.Sprintf("اعتبار بسته %s به‌زودی پایان می‌یابد.\nزمان پایان (UTC): %s\nمشاهده بسته‌ها: %s",plan,end.UTC().Format("2006-01-02 15:04"),link),nil}
 return "Your WrapLink plan expires soon",fmt.Sprintf("Your %s plan expires at %s UTC.\nView plans: %s",plan,end.UTC().Format("2006-01-02 15:04"),link),nil
 }
 return "","",errors.New("unsupported notification template")
}
