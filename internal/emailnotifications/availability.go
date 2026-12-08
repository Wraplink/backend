package emailnotifications

import (
 "context"
 "github.com/google/uuid"
)

func(s Store) ScanSNIAvailability(ctx context.Context)error{
 tx,err:=s.DB.Begin(ctx);if err!=nil{return err};defer tx.Rollback(ctx)
 if _,err=tx.Exec(ctx,"SELECT pg_advisory_xact_lock(hashtext('email_notification_sni_availability'))");err!=nil{return err}
 var registered,healthy,recovered bool
 if err=tx.QueryRow(ctx,`SELECT count(*)>0,COALESCE(bool_or(status='online' AND last_seen_at>=now()-interval '5 minutes'),false),
 COALESCE(bool_or(status='online' AND last_seen_at>=now()-interval '1 minute'),false)
 FROM network_agent_health WHERE sni_capacity>0`).Scan(&registered,&healthy,&recovered);err!=nil{return err}
 if !registered{return nil}
 if _,err=tx.Exec(ctx,"INSERT INTO email_notification_sni_availability(singleton,healthy) VALUES(true,true) ON CONFLICT DO NOTHING");err!=nil{return err}
 var previous bool
 var incident *uuid.UUID
 if err=tx.QueryRow(ctx,"SELECT healthy,incident_id FROM email_notification_sni_availability WHERE singleton FOR UPDATE").Scan(&previous,&incident);err!=nil{return err}
 if previous&&healthy{
 // Reconcile interruption deliveries that completed after recovery was recorded.
 if _,err=tx.Exec(ctx,`INSERT INTO email_notification_outbox(user_id,event_code,dedupe_key,payload)
 SELECT o.user_id,'NETWORK_SERVICE_RESTORED',o.dedupe_key,o.payload
 FROM email_notification_outbox o CROSS JOIN email_notification_sni_availability a
 WHERE a.singleton AND a.healthy AND o.event_code='NETWORK_SERVICE_INTERRUPTED'
 AND o.status='sent' AND o.sent_at>=a.observed_at AND o.created_at<=a.observed_at
 AND o.sent_at>=now()-interval '24 hours'
 ON CONFLICT(user_id,event_code,dedupe_key) DO NOTHING`);err!=nil{return err}
 }
 if previous==healthy||(!previous&&!recovered){return tx.Commit(ctx)}
 if previous{
 id:=uuid.New()
 if _,err=tx.Exec(ctx,"UPDATE email_notification_sni_availability SET healthy=false,incident_id=$1,observed_at=now() WHERE singleton",id);err!=nil{return err}
 if _,err=tx.Exec(ctx,`INSERT INTO email_notification_outbox(user_id,event_code,dedupe_key,payload)
 SELECT DISTINCT e.user_id,'NETWORK_SERVICE_INTERRUPTED',$1::uuid::text,jsonb_build_object('incidentId',$1::uuid)
 FROM network_entitlements e JOIN users u ON u.id=e.user_id JOIN user_subscriptions p ON p.id=e.subscription_id AND p.user_id=e.user_id
 WHERE e.status='active' AND e.last_activity_at>=now()-interval '30 minutes'
 AND u.account_status='active' AND u.email_verified AND p.status='active' AND p.starts_at<=now() AND p.expires_at>now()
 AND (p.unlimited_bandwidth OR p.used_bytes<p.data_limit_bytes)
 ON CONFLICT(user_id,event_code,dedupe_key) DO NOTHING`,id);err!=nil{return err}
 }else{
 if _,err=tx.Exec(ctx,`INSERT INTO email_notification_outbox(user_id,event_code,dedupe_key,payload)
 SELECT user_id,'NETWORK_SERVICE_RESTORED',dedupe_key,payload FROM email_notification_outbox
 WHERE event_code='NETWORK_SERVICE_INTERRUPTED' AND dedupe_key=$1::uuid::text AND status='sent'
 ON CONFLICT(user_id,event_code,dedupe_key) DO NOTHING`,incident);err!=nil{return err}
 if _,err=tx.Exec(ctx,"UPDATE email_notification_sni_availability SET healthy=true,incident_id=NULL,observed_at=now() WHERE singleton");err!=nil{return err}
 }
 return tx.Commit(ctx)
}
