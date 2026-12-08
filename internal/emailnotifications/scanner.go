package emailnotifications

import (
 "context"
 "log/slog"
 "time"

 "github.com/google/uuid"
 "github.com/jackc/pgx/v5"
)

// ScanSubscriptions evaluates current accounting state without blocking traffic
// ingestion. Only recently expired plans are considered to avoid historical spam.
func (s Store) ScanSubscriptions(ctx context.Context) error {
 rows,err:=s.DB.Query(ctx,`SELECT id,user_id FROM user_subscriptions
 WHERE starts_at<=now() AND expires_at>now()-interval '24 hours'
 AND status IN ('active','expired') ORDER BY id`)
 if err!=nil{return err}
 type candidate struct{id,user uuid.UUID}
 var candidates []candidate
 for rows.Next(){var c candidate;if err=rows.Scan(&c.id,&c.user);err!=nil{rows.Close();return err};candidates=append(candidates,c)}
 err=rows.Err();rows.Close()
 if err!=nil{return err}
 for _,c:=range candidates{if err=s.scanSubscription(ctx,c.id,c.user);err!=nil{return err}}
 return nil
}

func(s Store) scanSubscription(ctx context.Context,id,user uuid.UUID)error{
 tx,err:=s.DB.Begin(ctx)
 if err!=nil{return err}
 defer tx.Rollback(ctx)
 var start,end,now time.Time
 var activated *time.Time
 var status string
 var activationEligible bool
 var source string
 var used,quota int64
 var unlimited bool
 err=tx.QueryRow(ctx,`SELECT starts_at,expires_at,now(),used_bytes,data_limit_bytes,unlimited_bandwidth,activated_at,status,COALESCE(activated_at >= (SELECT starts_at FROM email_notification_activation_epoch WHERE singleton),false),COALESCE((SELECT source FROM free_plan_claims WHERE subscription_id=$1 AND user_id=$2 LIMIT 1),'')
 FROM user_subscriptions WHERE id=$1 AND user_id=$2 AND starts_at<=now()
 AND expires_at>now()-interval '24 hours' AND status IN ('active','expired') FOR UPDATE`,id,user).
 Scan(&start,&end,&now,&used,&quota,&unlimited,&activated,&status,&activationEligible,&source)
 if err==pgx.ErrNoRows{return nil}
 if err!=nil{return err}
 key:=id.String()+":"+end.UTC().Format(time.RFC3339Nano)
 payload:=map[string]any{"subscriptionId":id,"expiresAt":end,"usedBytes":used,"quotaBytes":quota}
 if source!="starter" && source!="market" && activationEligible && activated!=nil && status=="active" && end.After(now) && (unlimited || used<quota){
 if _,err=EnqueueTx(ctx,tx,user,"PLAN_ACTIVATED",id.String()+":"+activated.UTC().Format(time.RFC3339Nano),map[string]any{"subscriptionId":id,"activatedAt":activated});err!=nil{return err}
 }
 if status=="expired" && !unlimited && quota>0 && used>=quota{
 if err=selectAndEnqueue(ctx,tx,user,[]Trigger{{Code:"BANDWIDTH_100_PERCENT",Key:key}},payload);err!=nil{return err}
 }else if status=="active" && end.After(now){
 if err=selectAndEnqueue(ctx,tx,user,BandwidthTriggers(key,0,used,quota,unlimited),payload);err!=nil{return err}
 if err=selectAndEnqueue(ctx,tx,user,LowRemainingTrigger(key,used,quota,unlimited),payload);err!=nil{return err}
 }
 expiry:=ExpirationTriggers(id.String(),start,end,now)
 if source=="starter" && !end.After(now){expiry=[]Trigger{{Code:"STARTER_PLAN_EXPIRED",Key:key}}}
 if err=selectAndEnqueue(ctx,tx,user,expiry,payload);err!=nil{return err}
 return tx.Commit(ctx)
}

// Once a higher-priority eligible event has been recorded, do not fall back
// to older reminders on later scans. The subscription row lock serializes scans.
func selectAndEnqueue(ctx context.Context,tx pgx.Tx,user uuid.UUID,triggers []Trigger,payload any)error{
 for _,trigger:=range triggers{
 event,_:=Lookup(trigger.Code)
 var exists,allowed bool
 err:=tx.QueryRow(ctx,`SELECT EXISTS(SELECT 1 FROM email_notification_outbox WHERE user_id=$1 AND event_code=$2 AND dedupe_key=$3),
 COALESCE((SELECT enabled FROM email_notification_global WHERE singleton),false)
 AND COALESCE((SELECT enabled FROM email_notification_settings WHERE event_code=$2),$4)
 AND COALESCE((SELECT enabled FROM email_notification_preferences WHERE user_id=$1 AND event_code=$2),true)`,user,trigger.Code,trigger.Key,event.DefaultEnabled).Scan(&exists,&allowed)
 if err!=nil{return err}
 if exists{return nil}
 if !allowed{continue}
 _,err=EnqueueTx(ctx,tx,user,trigger.Code,trigger.Key,payload)
 return err
 }
 return nil
}

// RunScanner performs an immediate scan and then polls at the supplied interval.
func(s Store) RunScanner(ctx context.Context,interval time.Duration)error{
 if interval<=0{interval=time.Minute}
 ticker:=time.NewTicker(interval)
 defer ticker.Stop()
 var nextUsageScan, nextMarketingScan time.Time
 for{
 for _,scan:=range []struct{name string;run func(context.Context)error}{
 {"subscriptions",s.ScanSubscriptions},{"discounts",s.ScanDiscounts},{"disconnects",s.ScanDisconnects},{"wallet",s.ScanWalletBalance},{"payment-outcomes",s.ScanPaymentOutcomes},{"known-devices",s.CleanupKnownDevices},{"sni-availability",s.ScanSNIAvailability},
 }{
 if ctx.Err()!=nil{return ctx.Err()}
 if err:=scan.run(ctx);err!=nil{slog.Warn("email notification scan failed","scanner",scan.name,"error",err)}
 }
 if !time.Now().Before(nextMarketingScan){
 if err:=s.ScanReengagement(ctx);err!=nil{slog.Warn("email notification scan failed","scanner","reengagement","error",err);nextMarketingScan=time.Now().Add(5*time.Minute)}else{nextMarketingScan=time.Now().Add(time.Hour)}
 }
 if !time.Now().Before(nextUsageScan){
 if err:=s.ScanUnusualUsage(ctx);err!=nil{slog.Warn("email notification scan failed","scanner","unusual-usage","error",err);nextUsageScan=time.Now().Add(5*time.Minute)}else{nextUsageScan=time.Now().Add(time.Hour)}
 }
 select{case <-ctx.Done():return ctx.Err();case <-ticker.C:}
 }
}

func(s Store) ScanDiscounts(ctx context.Context)error{
 _,err:=s.DB.Exec(ctx,`INSERT INTO email_notification_outbox(user_id,event_code,dedupe_key,payload)
 SELECT d.assigned_user_id,CASE WHEN d.expires_at<=now() THEN 'DISCOUNT_EXPIRED' ELSE 'DISCOUNT_EXPIRES_SOON' END,
 d.id::text||':'||extract(epoch from d.expires_at)::text,jsonb_build_object('discountId',d.id)
 FROM discount_codes d
 WHERE d.assigned_user_id IS NOT NULL AND d.active AND d.expires_at>now()-interval '24 hours' AND d.expires_at<=now()+interval '24 hours'
 AND (d.starts_at IS NULL OR d.starts_at<=now()) AND (d.max_redemptions IS NULL OR d.redemptions<d.max_redemptions)
 ON CONFLICT(user_id,event_code,dedupe_key) DO NOTHING`)
 return err
}

 // ScanDisconnects uses durable agent acknowledgements, not command submissions.
 func(s Store) ScanDisconnects(ctx context.Context)error{
 _,err:=s.DB.Exec(ctx,`INSERT INTO email_notification_outbox(user_id,event_code,dedupe_key,payload)
 SELECT ns.user_id,'NETWORK_SESSION_DISCONNECTED',c.id::text,jsonb_build_object('commandId',c.id)
 FROM network_disconnect_commands c JOIN network_sessions ns ON ns.id=c.network_session_id
 WHERE c.state='succeeded' AND ns.user_id IS NOT NULL AND c.actor_user_id<>ns.user_id
 AND c.acknowledged_at>=now()-interval '24 hours'
 AND c.acknowledged_at >= (SELECT starts_at FROM email_notification_activation_epoch WHERE singleton)
 ON CONFLICT(user_id,event_code,dedupe_key) DO NOTHING`)
 return err
 }

 // ScanWalletBalance detects zero-balance transitions from durable debit records.
 func(s Store) ScanWalletBalance(ctx context.Context)error{
 _,err:=s.DB.Exec(ctx,`INSERT INTO email_notification_outbox(user_id,event_code,dedupe_key,payload)
 SELECT t.user_id,'WALLET_LOW_BALANCE',t.id::text,jsonb_build_object('transactionId',t.id)
 FROM wallet_transactions t JOIN wallet_accounts w ON w.user_id=t.user_id AND w.currency=t.currency
 WHERE t.direction='debit' AND t.balance_after_minor=0 AND w.balance_minor=0
 AND t.created_at>=now()-interval '24 hours'
 AND t.created_at >= (SELECT starts_at FROM email_notification_activation_epoch WHERE singleton)
 AND NOT EXISTS (SELECT 1 FROM wallet_transactions newer WHERE newer.user_id=t.user_id AND newer.currency=t.currency AND newer.created_at>t.created_at)
 ON CONFLICT(user_id,event_code,dedupe_key) DO NOTHING`)
 return err
 }

 // ScanPaymentOutcomes observes persisted terminal payment outcomes, not HTTP errors.
 func(s Store) ScanPaymentOutcomes(ctx context.Context)error{
 _,err:=s.DB.Exec(ctx,`INSERT INTO email_notification_outbox(user_id,event_code,dedupe_key,payload)
 SELECT user_id,CASE WHEN status='failed' THEN 'ORDER_PAYMENT_FAILED' ELSE 'PAYMENT_REFUNDED' END,id::text,jsonb_build_object('paymentId',id)
 FROM payments WHERE status IN ('failed','refunded') AND updated_at>=now()-interval '24 hours'
 AND updated_at >= (SELECT starts_at FROM email_notification_activation_epoch WHERE singleton)
 AND (status='refunded' OR subscription_id IS NOT NULL)
 ON CONFLICT(user_id,event_code,dedupe_key) DO NOTHING`)
 return err
 }

func(s Store) CleanupKnownDevices(ctx context.Context)error{
 _,err:=s.DB.Exec(ctx,`DELETE FROM email_notification_known_devices d
 WHERE d.last_seen_at < now()-interval '365 days'
 OR NOT EXISTS (SELECT 1 FROM users u WHERE u.id=d.user_id AND u.account_status<>'deleted')`)
 return err
}

 // ScanUnusualUsage compares complete UTC days using persisted accounting reports.
 func(s Store) ScanUnusualUsage(ctx context.Context)error{
 var enabled bool
 if err:=s.DB.QueryRow(ctx,`SELECT COALESCE((SELECT enabled FROM email_notification_settings WHERE event_code='BANDWIDTH_UNUSUAL_USAGE'),false) AND COALESCE((SELECT enabled FROM email_notification_global WHERE singleton),false)`).Scan(&enabled);err!=nil{return err}
 if !enabled{return nil}
 _,err:=s.DB.Exec(ctx,`WITH boundary AS (SELECT date_trunc('day',now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' AS today),
 daily AS (SELECT r.user_id,(r.reported_at AT TIME ZONE 'UTC')::date AS day,
 sum(r.upload_bytes::numeric+r.download_bytes::numeric) AS bytes
 FROM traffic_usage_reports r CROSS JOIN boundary b
 WHERE r.reported_at>=b.today-interval '192 hours' AND r.reported_at<b.today
 GROUP BY r.user_id,day),
 candidates AS (SELECT d.user_id,d.day,d.bytes,avg(h.bytes) AS baseline
 FROM daily d JOIN daily h ON h.user_id=d.user_id AND h.day BETWEEN d.day-7 AND d.day-1
 CROSS JOIN boundary b WHERE d.day=(b.today AT TIME ZONE 'UTC')::date-1
 GROUP BY d.user_id,d.day,d.bytes HAVING count(*)=7 AND avg(h.bytes)>0)
 INSERT INTO email_notification_outbox(user_id,event_code,dedupe_key,payload)
 SELECT c.user_id,'BANDWIDTH_UNUSUAL_USAGE',c.day::text,jsonb_build_object('day',c.day,'bytes',c.bytes,'baseline',c.baseline)
 FROM candidates c JOIN users u ON u.id=c.user_id
 WHERE u.account_status='active' AND u.email_verified AND c.bytes>=5000000000 AND c.bytes>=5*c.baseline
 AND COALESCE((SELECT enabled FROM email_notification_settings WHERE event_code='BANDWIDTH_UNUSUAL_USAGE'),false)
 AND COALESCE((SELECT enabled FROM email_notification_global WHERE singleton),false)
 AND COALESCE((SELECT enabled FROM email_notification_preferences WHERE user_id=c.user_id AND event_code='BANDWIDTH_UNUSUAL_USAGE'),true)
 ON CONFLICT(user_id,event_code,dedupe_key) DO NOTHING`)
 return err
 }
