package emailnotifications
import("context";"encoding/json";"errors";"fmt";"strings";"time";"github.com/google/uuid";"github.com/jackc/pgx/v5")
func(s SubscriptionSender) sendDiscount(ctx context.Context,job Job)error{
 var p struct{DiscountID uuid.UUID `json:"discountId"`}
 if json.Unmarshal(job.Payload,&p)!=nil||p.DiscountID==uuid.Nil{return permanentFailure{errors.New("invalid discount payload")}}
 var recipient,locale,code,typ,currency string
 var value int64
 var expires *time.Time
 var valid bool
 err:=s.Store.DB.QueryRow(ctx,`SELECT u.email,COALESCE(to_jsonb(u)->>'locale','fa'),d.code,d.discount_type,COALESCE(d.currency,''),d.discount_value,d.expires_at,
 d.active AND (d.max_redemptions IS NULL OR d.redemptions<d.max_redemptions)
 FROM discount_codes d JOIN users u ON u.id=d.assigned_user_id
 WHERE d.id=$1 AND u.id=$2 AND u.email_verified AND u.account_status<>'deleted'`,p.DiscountID,job.UserID).Scan(&recipient,&locale,&code,&typ,&currency,&value,&expires,&valid)
 if errors.Is(err,pgx.ErrNoRows){return permanentFailure{err}};if err!=nil{return err}
 if !valid{return permanentFailure{errors.New("discount no longer available")}}
 now:=time.Now()
 en:=map[string]string{"DISCOUNT_ASSIGNED":"A personal discount has been assigned to you.","DISCOUNT_EXPIRES_SOON":"Your personal discount expires soon.","DISCOUNT_EXPIRED":"Your personal discount has expired."}
 fa:=map[string]string{"DISCOUNT_ASSIGNED":"یک کد تخفیف اختصاصی به شما اختصاص یافت.","DISCOUNT_EXPIRES_SOON":"اعتبار کد تخفیف اختصاصی شما به‌زودی پایان می‌یابد.","DISCOUNT_EXPIRED":"اعتبار کد تخفیف اختصاصی شما پایان یافت."}
 if job.Code=="DISCOUNT_EXPIRED"{if expires==nil||expires.After(now){return permanentFailure{errors.New("discount not expired")}}}else if expires!=nil&&!expires.After(now){return permanentFailure{errors.New("discount expired")}}
 if job.Code=="DISCOUNT_EXPIRES_SOON"&&(expires==nil||expires.After(now.Add(24*time.Hour))){return permanentFailure{errors.New("discount not expiring soon")}}
 message,ok:=en[job.Code];if !ok{return permanentFailure{errors.New("unsupported discount event")}}
 subject:="WrapLink personal discount"
 if strings.HasPrefix(strings.ToLower(locale),"fa"){subject="تخفیف اختصاصی ورپ‌لینک";message=fa[job.Code]}
 amount:=fmt.Sprintf("%d minor units (%s)",value,currency);if typ=="percent"{amount=fmt.Sprintf("%d.%02d%%",value/100,value%100)}
 body:=fmt.Sprintf("%s\n%s\n%s",message,code,amount)
 if expires!=nil{body+="\n"+expires.UTC().Format(time.RFC3339)}
 return s.Transport.SendNotification(ctx,recipient,subject,body+"\n"+strings.TrimRight(s.FrontendURL,"/")+"/market")
}
