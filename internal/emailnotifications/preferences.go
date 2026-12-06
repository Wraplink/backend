package emailnotifications

import (
 "net/http"
 "strconv"
 "backend/internal/requestcontext"
 "github.com/go-chi/chi/v5"
)

func(h AdminHandler) Preferences(w http.ResponseWriter,r *http.Request){
 user,ok:=requestcontext.UserID(r.Context());if !ok{fail(w,401,"authentication required");return}
 rows,err:=h.Store.DB.Query(r.Context(),`SELECT event_code,enabled FROM email_notification_preferences WHERE user_id=$1`,user)
 if err!=nil{fail(w,500,"could not load preferences");return}
 overrides:=map[string]bool{}
 for rows.Next(){var code string;var enabled bool;if rows.Scan(&code,&enabled)!=nil{rows.Close();fail(w,500,"could not read preferences");return};overrides[code]=enabled}
 err=rows.Err();rows.Close()
 if err!=nil{fail(w,500,"could not read preferences");return}
 items:=make([]map[string]any,0)
 for _,event:=range Catalog(){
 enabled,exists:=overrides[event.Code];if !exists{enabled=event.Category!="promotion"}
 allowed,err:=h.Store.Allowed(r.Context(),user,event.Code)
 if err!=nil{fail(w,500,"could not evaluate preferences");return}
 items=append(items,map[string]any{"code":event.Code,"category":event.Category,"enabled":enabled||event.Required,"effectiveEnabled":allowed,"required":event.Required})
 }
 respond(w,200,map[string]any{"events":items})
}

func(h AdminHandler) SetPreference(w http.ResponseWriter,r *http.Request){
 user,ok:=requestcontext.UserID(r.Context());if !ok{fail(w,401,"authentication required");return}
 code:=chi.URLParam(r,"code")
 event,ok:=Lookup(code);if !ok{fail(w,404,"unknown event");return}
 enabled,ok:=decodeEnabled(w,r);if !ok{return}
 if event.Required{fail(w,409,"required email preference cannot be changed");return}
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
