package emailnotifications
import("context";"encoding/json";"errors";"fmt";"strings";"github.com/google/uuid";"github.com/jackc/pgx/v5")
func(s SubscriptionSender) sendReceipt(ctx context.Context,job Job)error{
 var p struct{ReceiptID uuid.UUID `json:"receiptId"`;GroupID uuid.UUID `json:"groupId"`}
 if json.Unmarshal(job.Payload,&p)!=nil||(p.ReceiptID==uuid.Nil)==(p.GroupID==uuid.Nil){return permanentFailure{errors.New("invalid receipt payload")}}
 var recipient,locale string;var verified bool;var count int64
 err:=s.Store.DB.QueryRow(ctx,`SELECT u.email,COALESCE(to_jsonb(u)->>'locale','fa'),u.email_verified,
 (SELECT count(*) FROM card_transfer_receipts c WHERE c.user_id=u.id AND (($2<> '00000000-0000-0000-0000-000000000000'::uuid AND c.id=$2) OR ($3<> '00000000-0000-0000-0000-000000000000'::uuid AND c.payment_group_id=$3)))
 FROM users u WHERE u.id=$1`,job.UserID,p.ReceiptID,p.GroupID).Scan(&recipient,&locale,&verified,&count)
 if errors.Is(err,pgx.ErrNoRows){return permanentFailure{err}};if err!=nil{return err};if !verified||count==0{return permanentFailure{errors.New("receipt or verified recipient unavailable")}}
 en:=map[string]string{"PAYMENT_APPROVED":"Your card transfer receipt was approved.","PAYMENT_REJECTED":"Your card transfer receipt was rejected.","PAYMENT_PENDING_REVIEW":"Your card transfer receipt was submitted for review."}
 fa:=map[string]string{"PAYMENT_APPROVED":"رسید کارت به کارت شما تأیید شد.","PAYMENT_REJECTED":"رسید کارت به کارت شما رد شد.","PAYMENT_PENDING_REVIEW":"رسید کارت به کارت شما در انتظار بررسی است."}
 message,ok:=en[job.Code];if !ok{return permanentFailure{errors.New("unsupported receipt event")}}
 subject:="WrapLink payment review";label:="Orders"
 if strings.HasPrefix(strings.ToLower(locale),"fa"){message=fa[job.Code];subject="بررسی پرداخت ورپ‌لینک";label="تعداد سفارش‌ها"}
 return s.Transport.SendNotification(ctx,recipient,subject,fmt.Sprintf("%s\n%s: %d\n%s",message,label,count,strings.TrimRight(s.FrontendURL,"/")))
}
