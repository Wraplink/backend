package emailnotifications

import (
 "encoding/json"
 "net/http"
 "io"
 "errors"
 "strconv"

 "backend/internal/requestcontext"
 "github.com/go-chi/chi/v5"
)

type AdminHandler struct{ Store Store; Transport Transport }

func respond(w http.ResponseWriter,status int,v any){
 w.Header().Set("Content-Type","application/json")
 w.WriteHeader(status)
 _=json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter,status int,msg string){respond(w,status,map[string]string{"error":msg})}
func decodeEnabled(w http.ResponseWriter,r *http.Request)(bool,bool){
 var body struct{Enabled *bool `json:"enabled"`}
 d:=json.NewDecoder(http.MaxBytesReader(w,r.Body,2048));d.DisallowUnknownFields()
 if d.Decode(&body)!=nil||body.Enabled==nil||!errors.Is(d.Decode(new(any)),io.EOF){fail(w,400,"enabled boolean required");return false,false}
 return *body.Enabled,true
}
func(h AdminHandler) Events(w http.ResponseWriter,r *http.Request){
 rows,err:=h.Store.DB.Query(r.Context(),"SELECT event_code,enabled FROM email_notification_settings")
 if err!=nil{fail(w,500,"could not load settings");return};defer rows.Close()
 overrides:=map[string]bool{}
 for rows.Next(){var code string;var enabled bool;if rows.Scan(&code,&enabled)!=nil{fail(w,500,"could not read settings");return};overrides[code]=enabled}
 if rows.Err()!=nil{fail(w,500,"could not read settings");return}
 items:=make([]map[string]any,0)
 for _,event:=range Catalog(){
 enabled,ok:=overrides[event.Code];if !ok{enabled=event.DefaultEnabled}
 items=append(items,map[string]any{"code":event.Code,"category":event.Category,"enabled":enabled||event.Required,"required":event.Required,"defaultEnabled":event.DefaultEnabled,"supported":Supported(event.Code)})
 }
 respond(w,200,map[string]any{"events":items})
}
func(h AdminHandler) SetEvent(w http.ResponseWriter,r *http.Request){
 actor,ok:=requestcontext.UserID(r.Context());if !ok{fail(w,401,"authentication required");return}
 code:=chi.URLParam(r,"code")
 event,ok:=Lookup(code);if !ok{fail(w,404,"unknown event");return}
 enabled,ok:=decodeEnabled(w,r);if !ok{return}
 if event.Required&&!enabled{fail(w,409,"required email cannot be disabled");return}
 if h.Store.SetEnabled(r.Context(),actor,code,enabled)!=nil{fail(w,500,"could not save event");return}
 respond(w,200,map[string]bool{"enabled":enabled})
}
func(h AdminHandler) Settings(w http.ResponseWriter,r *http.Request){
 var enabled bool
 if h.Store.DB.QueryRow(r.Context(),"SELECT enabled FROM email_notification_global WHERE singleton").Scan(&enabled)!=nil{fail(w,500,"could not load settings");return}
 respond(w,200,map[string]bool{"enabled":enabled})
}
func(h AdminHandler) SetSettings(w http.ResponseWriter,r *http.Request){
 actor,ok:=requestcontext.UserID(r.Context());if !ok{fail(w,401,"authentication required");return}
 enabled,ok:=decodeEnabled(w,r);if !ok{return}
 ctx:=r.Context()
 tx,err:=h.Store.DB.Begin(ctx);if err!=nil{fail(w,500,"could not save settings");return};defer tx.Rollback(ctx)
 _,err=tx.Exec(ctx,"UPDATE email_notification_global SET enabled=$1 WHERE singleton",enabled)
 if err==nil{_,err=tx.Exec(ctx,"INSERT INTO email_notification_settings_audit(event_code,enabled,actor_id) VALUES('GLOBAL',$1,$2)",enabled,actor)}
 if err==nil{err=tx.Commit(ctx)}
 if err!=nil{fail(w,500,"could not save settings");return}
 respond(w,200,map[string]bool{"enabled":enabled})
}
func(h AdminHandler) Statistics(w http.ResponseWriter,r *http.Request){
 rows,err:=h.Store.DB.Query(r.Context(),"SELECT status,count(*) FROM email_notification_outbox GROUP BY status")
 if err!=nil{fail(w,500,"could not load statistics");return};defer rows.Close()
 counts:=map[string]int64{"pending":0,"processing":0,"sent":0,"failed":0,"suppressed":0}
 for rows.Next(){var status string;var count int64;if rows.Scan(&status,&count)!=nil{fail(w,500,"could not read statistics");return};counts[status]=count}
 if rows.Err()!=nil{fail(w,500,"could not read statistics");return}
 respond(w,200,counts)
}
func(h AdminHandler) Deliveries(w http.ResponseWriter,r *http.Request){
 limit:=50
 if raw:=r.URL.Query().Get("limit");raw!=""{n,e:=strconv.Atoi(raw);if e!=nil||n<1||n>100{fail(w,400,"invalid limit");return};limit=n}
 before:=int64(0)
 if raw:=r.URL.Query().Get("before");raw!=""{n,e:=strconv.ParseInt(raw,10,64);if e!=nil||n<1{fail(w,400,"invalid cursor");return};before=n}
 rows,err:=h.Store.DB.Query(r.Context(),`SELECT id,user_id::text,event_code,status,attempts,created_at,sent_at FROM email_notification_outbox WHERE ($1::bigint=0 OR id<$1) AND (NOT $3::boolean OR status='failed') ORDER BY id DESC LIMIT $2`,before,limit,r.URL.Query().Get("status")=="failed")
 if err!=nil{fail(w,500,"could not load deliveries");return};defer rows.Close()
 items:=make([]map[string]any,0)
 for rows.Next(){var id int64;var user,code,status string;var attempts int;var created,sent any
 if rows.Scan(&id,&user,&code,&status,&attempts,&created,&sent)!=nil{fail(w,500,"could not read deliveries");return}
 items=append(items,map[string]any{"id":id,"userId":user,"code":code,"status":status,"attempts":attempts,"createdAt":created,"sentAt":sent})
 }
 if rows.Err()!=nil{fail(w,500,"could not read deliveries");return}
 respond(w,200,map[string]any{"deliveries":items})
}
func(h AdminHandler) Routes(r chi.Router, guard func(...string) func(http.Handler) http.Handler){
 r.Get("/events",h.Events)
 r.With(guard("email_settings")).Patch("/events/{code}",h.SetEvent)
 r.Get("/marketing-settings",h.MarketingSettings)
 r.With(guard("email_settings")).Put("/marketing-settings",h.SetMarketingSettings)
 r.Get("/settings",h.Settings)
 r.With(guard("email_settings")).Put("/settings",h.SetSettings)
 r.Get("/statistics",h.Statistics)
 r.Get("/deliveries",h.Deliveries)
 r.Get("/audit",h.Audit)
 r.With(guard("email_test")).Post("/test",h.TestEmail)
 r.With(guard("email_message")).Post("/messages",h.PublishMessage)
 r.Get("/publications",h.ListPublications)
 r.With(guard("email_publish")).Post("/publications",h.CreatePublication)
 r.With(guard("email_publish")).Post("/publications/{id}/cancel",h.CancelPublication)
 r.Get("/publications/{id}",h.PublicationPreview)
 r.With(guard("email_publish")).Post("/publications/{id}/confirm",h.ConfirmPublication)
}
