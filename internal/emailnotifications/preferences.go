package emailnotifications

import (
 "net/http"
 "strconv"
 "backend/internal/requestcontext"
 "github.com/go-chi/chi/v5"
)

func(h AdminHandler) Preferences(w http.ResponseWriter,r *http.Request){
 user,ok:=requestcontext.UserID(r.Context());if !ok{fail(w,401,"authentication required");return}
 var codes,categories []string
 var required,defaults []bool
 for _,event:=range Catalog(){codes=append(codes,event.Code);categories=append(categories,event.Category);required=append(required,event.Required);defaults=append(defaults,event.DefaultEnabled)}
 rows,err:=h.Store.DB.Query(r.Context(),`SELECT c.code,c.category,c.required,
 COALESCE(p.enabled,c.category<>'promotion') OR c.required,
 c.required OR (COALESCE(g.enabled,false) AND COALESCE(s.enabled,c.default_enabled) AND COALESCE(p.enabled,c.category<>'promotion') AND (c.category<>'promotion' OR (EXISTS(SELECT 1 FROM legal_acceptances l WHERE l.user_id=$1 AND l.marketing_consent) AND NOT EXISTS(SELECT 1 FROM legal_acceptances l WHERE l.user_id=$1 AND NOT l.marketing_consent))))
 FROM unnest($2::text[],$3::text[],$4::boolean[],$5::boolean[]) WITH ORDINALITY AS c(code,category,required,default_enabled,ord)
 LEFT JOIN email_notification_preferences p ON p.user_id=$1 AND p.event_code=c.code
 LEFT JOIN email_notification_settings s ON s.event_code=c.code
 LEFT JOIN email_notification_global g ON g.singleton ORDER BY c.ord`,user,codes,categories,required,defaults)
 if err!=nil{fail(w,500,"could not load preferences");return};defer rows.Close()
 items:=make([]map[string]any,0)
 for rows.Next(){var code,category string;var required,enabled,allowed bool
 if rows.Scan(&code,&category,&required,&enabled,&allowed)!=nil{fail(w,500,"could not read preferences");return}
 items=append(items,map[string]any{"code":code,"category":category,"enabled":enabled,"effectiveEnabled":allowed&&Supported(code),"required":required,"supported":Supported(code)})
 }
 if rows.Err()!=nil{fail(w,500,"could not read preferences");return}
 respond(w,200,map[string]any{"events":items})
}

func(h AdminHandler) SetPreference(w http.ResponseWriter,r *http.Request){
 user,ok:=requestcontext.UserID(r.Context());if !ok{fail(w,401,"authentication required");return}
 code:=chi.URLParam(r,"code")
 event,ok:=Lookup(code);if !ok{fail(w,404,"unknown event");return}
 enabled,ok:=decodeEnabled(w,r);if !ok{return}
 if event.Required{fail(w,409,"required email preference cannot be changed");return}
 if !Supported(code){fail(w,409,"notification event is not implemented");return}
 _,err:=h.Store.DB.Exec(r.Context(),`INSERT INTO email_notification_preferences(user_id,event_code,enabled) VALUES($1,$2,$3)
 ON CONFLICT(user_id,event_code) DO UPDATE SET enabled=excluded.enabled`,user,code,enabled)
 if err!=nil{fail(w,500,"could not save preference");return}
 respond(w,200,map[string]bool{"enabled":enabled})
}

func(h AdminHandler) Audit(w http.ResponseWriter,r *http.Request){
 limit:=50
 if raw:=r.URL.Query().Get("limit");raw!=""{n,e:=strconv.Atoi(raw);if e!=nil||n<1||n>100{fail(w,400,"invalid limit");return};limit=n}
 before:=int64(0)
 if raw:=r.URL.Query().Get("before");raw!=""{n,e:=strconv.ParseInt(raw,10,64);if e!=nil||n<1{fail(w,400,"invalid cursor");return};before=n}
 rows,err:=h.Store.DB.Query(r.Context(),`SELECT id,event_code,enabled,actor_id::text,created_at FROM email_notification_settings_audit WHERE ($1::bigint=0 OR id<$1) ORDER BY id DESC LIMIT $2`,before,limit)
 if err!=nil{fail(w,500,"could not load audit");return};defer rows.Close()
 items:=make([]map[string]any,0)
 for rows.Next(){var id int64;var code,actor string;var enabled bool;var created any
 if rows.Scan(&id,&code,&enabled,&actor,&created)!=nil{fail(w,500,"could not read audit");return}
 items=append(items,map[string]any{"id":id,"code":code,"enabled":enabled,"actorId":actor,"createdAt":created})
 }
 if rows.Err()!=nil{fail(w,500,"could not read audit");return}
 respond(w,200,map[string]any{"audit":items})
}
