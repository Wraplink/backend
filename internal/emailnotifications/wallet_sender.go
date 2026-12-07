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

func(s SubscriptionSender) sendLowWallet(ctx context.Context,job Job)error{
 var p struct{TransactionID uuid.UUID `json:"transactionId"`}
 if json.Unmarshal(job.Payload,&p)!=nil||p.TransactionID==uuid.Nil{return permanentFailure{errors.New("invalid wallet transaction payload")}}
 var recipient,locale,currency string
 err:=s.Store.DB.QueryRow(ctx,`SELECT u.email,COALESCE(to_jsonb(u)->>'locale','fa'),t.currency
 FROM users u JOIN wallet_transactions t ON t.user_id=u.id
 JOIN wallet_accounts w ON w.user_id=t.user_id AND w.currency=t.currency
 WHERE u.id=$1 AND t.id=$2 AND u.email_verified AND u.account_status='active'
 AND t.direction='debit' AND t.balance_after_minor=0 AND w.balance_minor=0
 AND NOT EXISTS (SELECT 1 FROM wallet_transactions newer WHERE newer.user_id=t.user_id AND newer.currency=t.currency AND newer.created_at>t.created_at)`,job.UserID,p.TransactionID).Scan(&recipient,&locale,&currency)
 if errors.Is(err,pgx.ErrNoRows){return permanentFailure{err}};if err!=nil{return err}
 subject,body:="WrapLink wallet balance alert",fmt.Sprintf("Your %s wallet balance is now zero. You can top up your wallet when needed.",currency)
 if strings.HasPrefix(strings.ToLower(locale),"fa"){subject,body="هشدار موجودی کیف پول ورپ‌لینک",fmt.Sprintf("موجودی کیف پول شما با واحد پول %s به صفر رسیده است. در صورت نیاز می‌توانید کیف پول خود را شارژ کنید.",currency)}
 return s.Transport.SendNotification(ctx,recipient,subject,body+"\n"+strings.TrimRight(s.FrontendURL,"/"))
}
