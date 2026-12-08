package emailnotifications

import (
 "context"
 "errors"
 "strings"

 "github.com/jackc/pgx/v5"
)

// Eligibility is shared by the scanner and sender so stale reminders are suppressed.
const reengagementCandidates = `
 SELECT u.id AS user_id,u.email,COALESCE(to_jsonb(u)->>'locale','fa') AS locale,
 e.code,CASE WHEN e.code='USER_INACTIVE' THEN extract(epoch FROM COALESCE(u.last_login_at,u.created_at))::text ELSE 'first-purchase' END AS dedupe_key
 FROM users u CROSS JOIN (VALUES ('USER_INACTIVE'),('USER_NO_PLAN_PURCHASED')) e(code) CROSS JOIN email_notification_marketing_settings m
 WHERE m.singleton AND u.account_status='active' AND u.email_verified
 AND EXISTS (SELECT 1 FROM legal_acceptances l WHERE l.user_id=u.id AND l.marketing_consent)
 AND NOT EXISTS (SELECT 1 FROM legal_acceptances l WHERE l.user_id=u.id AND NOT l.marketing_consent)
 AND COALESCE((SELECT enabled FROM email_notification_global WHERE singleton),false)
 AND COALESCE((SELECT enabled FROM email_notification_settings WHERE event_code=e.code),false)
 AND COALESCE((SELECT enabled FROM email_notification_preferences WHERE user_id=u.id AND event_code=e.code),false)
 AND ((e.code='USER_INACTIVE' AND COALESCE(u.last_login_at,u.created_at)<=now()-make_interval(days=>m.inactivity_days))
 OR (e.code='USER_NO_PLAN_PURCHASED' AND u.created_at<=now()-make_interval(days=>m.purchase_days)
 AND NOT EXISTS (SELECT 1 FROM payments p WHERE p.user_id=u.id AND p.subscription_id IS NOT NULL AND p.amount_minor>0 AND p.status IN ('succeeded','refunded'))))
 `

func(s Store) ScanReengagement(ctx context.Context) error {
 tx,err:=s.DB.Begin(ctx)
 if err!=nil{return err}
 defer tx.Rollback(ctx)
 // Serialize scans across backend replicas before taking the candidate snapshot.
 if _,err=tx.Exec(ctx,"SELECT pg_advisory_xact_lock(781204631)");err!=nil{return err}
 _,err=tx.Exec(ctx,`WITH candidates AS (`+reengagementCandidates+`),
 eligible AS (
 SELECT DISTINCT ON (c.user_id) c.* FROM candidates c
 WHERE NOT EXISTS (SELECT 1 FROM email_notification_outbox o WHERE o.user_id=c.user_id AND o.event_code=c.code AND o.dedupe_key=c.dedupe_key)
 AND NOT EXISTS (SELECT 1 FROM email_notification_outbox o WHERE o.user_id=c.user_id
 AND o.event_code IN ('USER_INACTIVE','USER_NO_PLAN_PURCHASED')
 AND (o.status IN ('pending','processing') OR (o.status='sent' AND o.sent_at>now()-make_interval(days=>(SELECT cooldown_days FROM email_notification_marketing_settings WHERE singleton)))))
 ORDER BY c.user_id,c.code
 )
 INSERT INTO email_notification_outbox(user_id,event_code,dedupe_key,payload)
 SELECT user_id,code,dedupe_key,jsonb_build_object('period',dedupe_key) FROM eligible
 ON CONFLICT(user_id,event_code,dedupe_key) DO NOTHING`)
 if err!=nil{return err}
 return tx.Commit(ctx)
}

func(s SubscriptionSender) sendReengagement(ctx context.Context,job Job) error {
 var recipient,locale string
 err:=s.Store.DB.QueryRow(ctx,`WITH candidates AS (`+reengagementCandidates+`)
 SELECT c.email,c.locale FROM candidates c JOIN email_notification_outbox o
 ON o.user_id=c.user_id AND o.event_code=c.code AND o.dedupe_key=c.dedupe_key
 WHERE o.id=$1 AND c.user_id=$2 AND c.code=$3
 AND NOT EXISTS (SELECT 1 FROM email_notification_outbox recent WHERE recent.user_id=c.user_id
 AND recent.id<>o.id AND recent.event_code IN ('USER_INACTIVE','USER_NO_PLAN_PURCHASED')
 AND recent.status='sent' AND recent.sent_at>now()-make_interval(days=>(SELECT cooldown_days FROM email_notification_marketing_settings WHERE singleton)))`,job.ID,job.UserID,job.Code).Scan(&recipient,&locale)
 if errors.Is(err,pgx.ErrNoRows){return SuppressedError{errors.New("marketing reminder no longer applicable")}}
 if err!=nil{return err}
 subject,body:="We miss you at WrapLink!","Discover our Gaming and Developer plans and reconnect with WrapLink."
 if job.Code=="USER_NO_PLAN_PURCHASED"{subject,body="Explore WrapLink plans","Choose a Gaming or Developer plan that fits your needs."}
 if strings.HasPrefix(strings.ToLower(locale),"fa"){
 subject,body="دلمان برای شما تنگ شده است","با طرح‌های گیمینگ و توسعه‌دهندگان ورپ‌لینک دوباره همراه ما شوید."
 if job.Code=="USER_NO_PLAN_PURCHASED"{subject,body="طرح‌های ورپ‌لینک را بررسی کنید","طرح گیمینگ یا توسعه‌دهندگان متناسب با نیاز خود را انتخاب کنید."}
 }
 return s.Transport.SendNotification(ctx,recipient,subject,body+"\n"+strings.TrimRight(s.FrontendURL,"/")+"/market")
}
