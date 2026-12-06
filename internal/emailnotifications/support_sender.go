package emailnotifications
import("context";"encoding/json";"errors";"fmt";"strings";"github.com/google/uuid";"github.com/jackc/pgx/v5")
func(s SubscriptionSender) sendSupport(ctx context.Context,job Job)error{
 var p struct{TicketID uuid.UUID `json:"ticketId"`}
 if json.Unmarshal(job.Payload,&p)!=nil||p.TicketID==uuid.Nil{return permanentFailure{errors.New("invalid ticket payload")}}
 var recipient,locale string;var verified bool;var number int64
 err:=s.Store.DB.QueryRow(ctx,`SELECT u.email,COALESCE(to_jsonb(u)->>'locale','fa'),u.email_verified,t.ticket_number FROM users u JOIN support_tickets t ON t.user_id=u.id WHERE u.id=$1 AND t.id=$2`,job.UserID,p.TicketID).Scan(&recipient,&locale,&verified,&number)
 if errors.Is(err,pgx.ErrNoRows){return permanentFailure{err}};if err!=nil{return err};if !verified{return permanentFailure{errors.New("unverified recipient")}}
 subject:="WrapLink support ticket created";message:="Your support ticket has been created."
 if job.Code=="SUPPORT_TICKET_REPLIED"{subject="WrapLink support reply";message="A support agent replied to your ticket."}
 if strings.HasPrefix(strings.ToLower(locale),"fa"){subject="ثبت تیکت پشتیبانی ورپ‌لینک";message="تیکت پشتیبانی شما ثبت شد.";if job.Code=="SUPPORT_TICKET_REPLIED"{subject="پاسخ پشتیبانی ورپ‌لینک";message="کارشناس پشتیبانی به تیکت شما پاسخ داد."}}
 switch job.Code{
 case "SUPPORT_TICKET_RESOLVED":
 subject="WrapLink support ticket resolved";message="Your support ticket was marked resolved."
 if strings.HasPrefix(strings.ToLower(locale),"fa"){subject="حل تیکت پشتیبانی ورپ‌لینک";message="تیکت پشتیبانی شما به وضعیت حل‌شده تغییر یافت."}
 case "SUPPORT_TICKET_CLOSED":
 subject="WrapLink support ticket closed";message="Your support ticket was closed."
 if strings.HasPrefix(strings.ToLower(locale),"fa"){subject="بسته شدن تیکت پشتیبانی ورپ‌لینک";message="تیکت پشتیبانی شما بسته شد."}
 }
 return s.Transport.SendNotification(ctx,recipient,subject,fmt.Sprintf("%s\nTKT-%d\n%s/support?ticket=%s",message,number,strings.TrimRight(s.FrontendURL,"/"),p.TicketID))
}
