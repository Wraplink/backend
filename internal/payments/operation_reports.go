package payments

// Group timestamps in the same zone used to construct the half-open reporting window.
var reports = map[string]operation{
	"users": {PermissionUsers, `SELECT jsonb_build_object('total',count(*),'latest',max(created_at),'daily',
 (SELECT coalesce(jsonb_object_agg(day,n),'{}') FROM (SELECT (created_at AT TIME ZONE 'Asia/Tehran')::date AS day,count(*) n FROM users WHERE created_at >=$1 AND created_at<$2 GROUP BY 1) days)) FROM users`},
	"orders": {PermissionOrders, `WITH period AS (SELECT plan_name,status,created_at,id FROM user_subscriptions WHERE created_at >=$1 AND created_at<$2)
SELECT jsonb_build_object(
 'active',count(*) FILTER(WHERE status='active' AND expires_at>now()),
 'expired',count(*) FILTER(WHERE status='expired' OR (status='active' AND expires_at<=now())),
 'expiring',count(*) FILTER(WHERE status='active' AND expires_at>now() AND expires_at<=now()+interval '7 days'),
 'latest',max(created_at),'activation',max(activated_at),
 'statuses',(SELECT coalesce(jsonb_object_agg(status,n),'{}') FROM (SELECT status,count(*) n FROM period GROUP BY 1) s),
 'plans',(SELECT coalesce(jsonb_object_agg(plan_name,n),'{}') FROM (SELECT plan_name,count(*) n FROM period GROUP BY 1 ORDER BY n DESC,plan_name LIMIT 5) s),
 'failed',(SELECT count(*) FROM period p WHERE p.status IN ('cancelled','pending_payment') AND EXISTS(SELECT 1 FROM payments t WHERE t.subscription_id=p.id AND t.status='failed')),
 'daily',(SELECT coalesce(jsonb_object_agg(day,n),'{}') FROM (SELECT (created_at AT TIME ZONE 'Asia/Tehran')::date AS day,count(*) n FROM period GROUP BY 1) d),
 'activations',(SELECT coalesce(jsonb_object_agg(day,n),'{}') FROM (SELECT (activated_at AT TIME ZONE 'Asia/Tehran')::date AS day,count(*) n FROM user_subscriptions WHERE activated_at >=$1 AND activated_at<$2 GROUP BY 1) d)
 ) FROM user_subscriptions`},
	"revenue": {PermissionOrders, `WITH daily AS (
 SELECT currency,(completed_at AT TIME ZONE 'Asia/Tehran')::date AS day,completed_at >=$1::timestamptz current_period,sum(coalesce((SELECT a.total_minor-a.tax_minor-a.customer_fee FROM financial_capture c JOIN financial_attempt a ON a.id=c.attempt_id WHERE c.payment_id=payments.id),amount_minor)) amount,max(completed_at) latest
 FROM payments WHERE subscription_id IS NOT NULL AND status='succeeded' AND completed_at >= $1::timestamptz-($2::timestamptz-$1::timestamptz) AND completed_at<$2 GROUP BY 1,2,3)
 SELECT coalesce(jsonb_agg(r),'[]') FROM (SELECT currency,max(latest) latest,
 coalesce(sum(amount) FILTER(WHERE current_period),0)::text total,
 coalesce(sum(amount) FILTER(WHERE NOT current_period),0)::text previous,
 round((coalesce(sum(amount) FILTER(WHERE current_period),0)/nullif(sum(amount) FILTER(WHERE NOT current_period),0)-1)*100,1)::text change_percent,
 coalesce(jsonb_object_agg(day,amount::text) FILTER(WHERE current_period),'{}') daily FROM daily GROUP BY currency ORDER BY currency) r`},
	"network": {PermissionNetworkMonitor, `WITH live AS (SELECT * FROM network_sessions WHERE state='online' AND last_report_at >= now()-interval '45 seconds'),
 agents AS (SELECT * FROM network_agent_health WHERE status='online' AND last_seen_at>$1)
 SELECT jsonb_build_object('online',count(DISTINCT user_id),'sessions',count(*),'edgeSessions',count(*) FILTER(WHERE mode<>'proxy'),'bytes',coalesce(sum(upload_bytes+download_bytes),0),
 'healthy',(SELECT count(*) FROM agents),'capacity',(SELECT sum(sni_capacity+route_capacity) FROM agents),
 'modes',(SELECT coalesce(jsonb_object_agg(mode,n),'{}') FROM (SELECT coalesce(m.mode,'unknown') mode,count(*) n FROM user_subscriptions s LEFT JOIN user_connection_modes m USING(user_id) WHERE s.status='active' AND expires_at>now() GROUP BY 1) d),
 'usage',(SELECT coalesce(jsonb_object_agg(mode,n),'{}') FROM (SELECT CASE WHEN l.mode='proxy' THEN 'proxy' ELSE coalesce(m.mode,'unknown') END mode,sum(upload_bytes+download_bytes) n FROM live l LEFT JOIN user_connection_modes m USING(user_id) GROUP BY 1) d)) FROM live`},
}
