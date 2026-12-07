package emailnotifications
import("context";"errors";"strings";"github.com/jackc/pgx/v5")
func(s SubscriptionSender) sendSecurity(ctx context.Context,job Job)error{
 var recipient,locale string
 err:=s.Store.DB.QueryRow(ctx,`SELECT email,COALESCE(to_jsonb(users)->>'locale','fa') FROM users WHERE id=$1 AND email_verified AND ((account_status<>'deleted' AND $2<>'ACCOUNT_DELETION_REQUESTED') OR (account_status='deleted' AND $2='ACCOUNT_DELETION_REQUESTED' AND email NOT LIKE 'released:%')) AND ($2<>'ACCOUNT_DISABLED' OR account_status='suspended')`,job.UserID,job.Code).Scan(&recipient,&locale)
 if errors.Is(err,pgx.ErrNoRows){return permanentFailure{err}};if err!=nil{return err}
 subject,body:="WrapLink account security","Your account password has been changed. If you did not make this change, reset your password and contact support."
 switch job.Code{case "SUSPICIOUS_LOGIN":subject,body="WrapLink session security alert","A previously revoked sign-in token was reused. This can happen during concurrent requests or unauthorized access. Related sessions were revoked. Review your active sessions and change your password if you suspect unauthorized access.";case "ACCOUNT_DISABLED":subject,body="WrapLink account suspended","Your account has been suspended. Contact support for assistance.";case "ACCOUNT_DELETION_REQUESTED":subject,body="WrapLink account deleted","Your account deletion request has been completed. If you did not request this, contact support.";case "ACCOUNT_UNLOCKED":subject,body="WrapLink account unlocked","You successfully signed in after your temporary account lock expired. If this was not you, review your account security and contact support.";case "ACCOUNT_LOCKED":subject,body="WrapLink account temporarily locked","Your account was temporarily locked after repeated failed sign-in attempts. If these attempts were not yours, review your account security and contact support.";case "ACCOUNT_REGISTERED":subject,body="Welcome to WrapLink","Your account is ready. You can now sign in and explore available plans.";case "PASSWORD_CHANGED":case "EMAIL_VERIFIED":subject,body="WrapLink email verified","Your email address has been verified successfully.";default:return permanentFailure{errors.New("unsupported security event")}}
 if strings.HasPrefix(strings.ToLower(locale),"fa"){
 subject,body="امنیت حساب ورپ‌لینک","رمز عبور حساب شما تغییر کرد. اگر این تغییر توسط شما انجام نشده است، رمز عبور خود را بازنشانی کنید و با پشتیبانی تماس بگیرید."
 if job.Code=="SUSPICIOUS_LOGIN"{subject,body="هشدار امنیت نشست ورپ‌لینک","یک توکن ورود لغوشده دوباره استفاده شد. این اتفاق ممکن است ناشی از درخواست‌های همزمان یا دسترسی غیرمجاز باشد. نشست‌های مرتبط لغو شدند. نشست‌های فعال خود را بررسی کنید."}
 if job.Code=="ACCOUNT_DISABLED"{subject,body="تعلیق حساب ورپ‌لینک","حساب شما تعلیق شده است. برای راهنمایی با پشتیبانی تماس بگیرید."}
 if job.Code=="ACCOUNT_DELETION_REQUESTED"{subject,body="حذف حساب ورپ‌لینک","درخواست حذف حساب شما انجام شد. اگر این درخواست توسط شما ثبت نشده است، با پشتیبانی تماس بگیرید."}
 if job.Code=="ACCOUNT_UNLOCKED"{subject,body="رفع قفل حساب ورپ‌لینک","پس از پایان قفل موقت حساب، ورود موفق انجام شد. اگر این ورود توسط شما انجام نشده است، با پشتیبانی تماس بگیرید."}
 if job.Code=="ACCOUNT_LOCKED"{subject,body="قفل موقت حساب ورپ‌لینک","حساب شما به دلیل تلاش‌های ناموفق ورود به‌صورت موقت قفل شد. اگر این تلاش‌ها توسط شما انجام نشده است، امنیت حساب خود را بررسی کنید و با پشتیبانی تماس بگیرید."}
 if job.Code=="ACCOUNT_REGISTERED"{subject,body="به ورپ‌لینک خوش آمدید","حساب شما آماده است. اکنون می‌توانید وارد شوید و بسته‌های موجود را مشاهده کنید."}
 if job.Code=="EMAIL_VERIFIED"{subject,body="تأیید ایمیل ورپ‌لینک","نشانی ایمیل شما با موفقیت تأیید شد."}
 }
 return s.Transport.SendNotification(ctx,recipient,subject,body+"\n"+strings.TrimRight(s.FrontendURL,"/"))
}
