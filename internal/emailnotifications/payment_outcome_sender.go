package emailnotifications

import (
 "context"
 "encoding/json"
 "errors"
 "fmt"
 "strings"
 "github.com/google/uuid"
 "github.com/jackc/pgx/v5"
)

func(s SubscriptionSender) sendPaymentOutcome(ctx context.Context,job Job)error{
 var p struct{PaymentID uuid.UUID `json:"paymentId"`}
 if json.Unmarshal(job.Payload,&p)!=nil||p.PaymentID==uuid.Nil{return permanentFailure{errors.New("invalid payment payload")}}
 status:="failed"
 subject,body:="WrapLink payment failed","Your order payment was unsuccessful. Please review your order before trying again."
 if job.Code=="PAYMENT_REFUNDED"{status="refunded";subject,body="WrapLink payment refund","Your payment has been marked as refunded. Please review your payment history."}
 var recipient,locale string
 err:=s.Store.DB.QueryRow(ctx,`SELECT u.email,COALESCE(to_jsonb(u)->>'locale','fa') FROM users u JOIN payments p ON p.user_id=u.id
 WHERE u.id=$1 AND p.id=$2 AND p.status=$3 AND u.email_verified AND u.account_status='active'
 AND ($3='refunded' OR p.subscription_id IS NOT NULL)`,job.UserID,p.PaymentID,status).Scan(&recipient,&locale)
 if errors.Is(err,pgx.ErrNoRows){return permanentFailure{err}};if err!=nil{return err}
 reference:="Payment reference"
 if strings.HasPrefix(strings.ToLower(locale),"fa"){
 reference="شناسه پرداخت"
 subject,body="پرداخت ناموفق ورپ‌لینک","پرداخت سفارش شما ناموفق بود. لطفاً پیش از تلاش مجدد سفارش خود را بررسی کنید."
 if status=="refunded"{subject,body="بازپرداخت ورپ‌لینک","وضعیت پرداخت شما به بازپرداخت‌شده تغییر کرده است. لطفاً تاریخچه پرداخت‌های خود را بررسی کنید."}
 }
 return s.Transport.SendNotification(ctx,recipient,subject,fmt.Sprintf("%s\n%s: %s\n%s",body,reference,p.PaymentID,strings.TrimRight(s.FrontendURL,"/")))
}
