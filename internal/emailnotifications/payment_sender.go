package emailnotifications
import("context";"encoding/json";"errors";"strings";"fmt";"github.com/google/uuid";"github.com/jackc/pgx/v5")
func(s SubscriptionSender) sendPayment(ctx context.Context,job Job)error{
 var p struct{PaymentID uuid.UUID `json:"paymentId"`}
 if json.Unmarshal(job.Payload,&p)!=nil||p.PaymentID==uuid.Nil{return permanentFailure{errors.New("invalid payment payload")}}
 var recipient,locale,currency string;var verified bool;var amount int64
 err:=s.Store.DB.QueryRow(ctx,`SELECT u.email,COALESCE(to_jsonb(u)->>'locale','fa'),u.email_verified,p.amount_minor,p.currency FROM users u JOIN payments p ON p.user_id=u.id WHERE u.id=$1 AND p.id=$2 AND p.status='succeeded'`,job.UserID,p.PaymentID).Scan(&recipient,&locale,&verified,&amount,&currency)
 if errors.Is(err,pgx.ErrNoRows){return permanentFailure{err}};if err!=nil{return err};if !verified{return permanentFailure{errors.New("unverified recipient")}}
 en:=map[string]string{"ORDER_PAID":"Your order has been paid.","WALLET_DEBITED":"Your wallet was debited.","WALLET_CREDITED":"Your wallet was credited.","PAYMENT_APPROVED":"Your payment was approved."}
 fa:=map[string]string{"ORDER_PAID":"سفارش شما پرداخت شد.","WALLET_DEBITED":"از موجودی کیف پول شما کسر شد.","WALLET_CREDITED":"موجودی کیف پول شما افزایش یافت.","PAYMENT_APPROVED":"پرداخت شما تأیید شد."}
 message,ok:=en[job.Code];if !ok{return permanentFailure{errors.New("unsupported payment event")}}
 subject:="WrapLink payment notification";reference:="Payment reference";amountLabel:="Amount (minor units)"
 if strings.HasPrefix(strings.ToLower(locale),"fa"){message=fa[job.Code];subject="اعلان پرداخت ورپ‌لینک";reference="شناسه پرداخت";amountLabel="مبلغ (کوچک‌ترین واحد پول)"}
 return s.Transport.SendNotification(ctx,recipient,subject,fmt.Sprintf("%s\n%s: %d %s\n%s: %s\n%s",message,amountLabel,amount,currency,reference,p.PaymentID,strings.TrimRight(s.FrontendURL,"/")))
}
