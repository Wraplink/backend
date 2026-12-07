package emailnotifications

import (
 "encoding/json"
 "errors"
 "io"
 "net/http"

 "backend/internal/requestcontext"
 "github.com/go-chi/chi/v5"
 "github.com/google/uuid"
 "github.com/jackc/pgx/v5"
)

func publicationCode(code string)bool{
 switch code{
 case "SERVICE_ANNOUNCEMENT","NETWORK_MAINTENANCE_SCHEDULED","NETWORK_MAINTENANCE_COMPLETED","TERMS_UPDATED","PRIVACY_POLICY_UPDATED","SERVICE_FEATURE_AVAILABLE":return true
 };return false
}

func(h AdminHandler) CreatePublication(w http.ResponseWriter,r *http.Request){
 actor,ok:=requestcontext.UserID(r.Context());if !ok{fail(w,401,"authentication required");return}
 var b struct{
 Code string `json:"code"`
 Audience string `json:"audience"`
 UserIDs []uuid.UUID `json:"userIds"`
 SubjectFA string `json:"subjectFa"`
 BodyFA string `json:"bodyFa"`
 SubjectEN string `json:"subjectEn"`
 BodyEN string `json:"bodyEn"`
 }
 d:=json.NewDecoder(http.MaxBytesReader(w,r.Body,131072));d.DisallowUnknownFields()
 if d.Decode(&b)!=nil||!errors.Is(d.Decode(new(any)),io.EOF)||!publicationCode(b.Code){fail(w,400,"invalid publication");return}
 if (b.Audience!="all"&&b.Audience!="selected")||(b.Audience=="all"&&len(b.UserIDs)!=0)||(b.Audience=="selected"&&(len(b.UserIDs)==0||len(b.UserIDs)>1000)){fail(w,400,"invalid audience");return}
 seen:=map[uuid.UUID]bool{}
 for _,id:=range b.UserIDs{if id==uuid.Nil||seen[id]{fail(w,400,"invalid or duplicate recipient");return};seen[id]=true}
 p:=messagePayload{actor,b.SubjectFA,b.BodyFA,b.SubjectEN,b.BodyEN}
 if !validMessage(p){fail(w,400,"invalid message content");return}
 data,err:=json.Marshal(p);if err!=nil{fail(w,500,"could not encode publication");return}
 ctx:=r.Context()
 tx,err:=h.Store.DB.Begin(ctx);if err!=nil{fail(w,500,"could not create publication");return};defer tx.Rollback(ctx)
 id:=uuid.New()
 _,err=tx.Exec(ctx,"INSERT INTO email_notification_publications(id,actor_id,event_code,payload,audience) VALUES($1,$2,$3,$4::jsonb,$5)",id,actor,b.Code,string(data),b.Audience)
 if err!=nil{fail(w,500,"could not create publication");return}
 tag,err:=tx.Exec(ctx,`INSERT INTO email_notification_publication_recipients(publication_id,user_id)
 SELECT $1,id FROM users WHERE account_status='active' AND email_verified
 AND ($2='all' OR id=ANY($3::uuid[])) ORDER BY id LIMIT 10001`,id,b.Audience,b.UserIDs)
 if err!=nil{fail(w,500,"could not snapshot recipients");return}
 count:=tag.RowsAffected()
 if count>10000{fail(w,409,"audience exceeds 10000 recipients");return}
 if count==0||(b.Audience=="selected"&&count!=int64(len(b.UserIDs))){fail(w,409,"one or more recipients are not eligible");return}
 if tx.Commit(ctx)!=nil{fail(w,500,"could not save draft");return}
 respond(w,201,map[string]any{"id":id,"status":"draft","recipientCount":count})
}

func(h AdminHandler) PublicationPreview(w http.ResponseWriter,r *http.Request){
 id,err:=uuid.Parse(chi.URLParam(r,"id"));if err!=nil{fail(w,400,"invalid publication ID");return}
 var code,audience,status string
 var count int64
 var payload json.RawMessage
 err=h.Store.DB.QueryRow(r.Context(),`SELECT p.event_code,p.audience,p.status,p.payload,
 (SELECT count(*) FROM email_notification_publication_recipients r WHERE r.publication_id=p.id)
 FROM email_notification_publications p WHERE p.id=$1`,id).Scan(&code,&audience,&status,&payload,&count)
 if errors.Is(err,pgx.ErrNoRows){fail(w,404,"publication not found");return}
 if err!=nil{fail(w,500,"could not load publication");return}
 respond(w,200,map[string]any{"id":id,"code":code,"audience":audience,"status":status,"recipientCount":count,"content":payload})
}

func(h AdminHandler) ConfirmPublication(w http.ResponseWriter,r *http.Request){
 actor,ok:=requestcontext.UserID(r.Context());if !ok{fail(w,401,"authentication required");return}
 id,err:=uuid.Parse(chi.URLParam(r,"id"));if err!=nil{fail(w,400,"invalid publication ID");return}
 var b struct{RecipientCount int64 `json:"recipientCount"`; Confirm bool `json:"confirm"`}
 d:=json.NewDecoder(http.MaxBytesReader(w,r.Body,2048));d.DisallowUnknownFields()
 if d.Decode(&b)!=nil||!errors.Is(d.Decode(new(any)),io.EOF)||!b.Confirm||b.RecipientCount<1{fail(w,400,"explicit confirmation and recipient count required");return}
 ctx:=r.Context()
 tx,err:=h.Store.DB.Begin(ctx);if err!=nil{fail(w,500,"could not publish");return};defer tx.Rollback(ctx)
 var status,code string
 var owner uuid.UUID
 err=tx.QueryRow(ctx,"SELECT status,event_code,actor_id FROM email_notification_publications WHERE id=$1 FOR UPDATE",id).Scan(&status,&code,&owner)
 if errors.Is(err,pgx.ErrNoRows){fail(w,404,"publication not found");return}
 if err!=nil{fail(w,500,"could not load publication");return}
 if owner!=actor{fail(w,403,"only the draft creator can publish");return}
 if status=="queued"||status=="completed"{respond(w,202,map[string]any{"id":id,"status":status});return}
 if status!="draft"||!publicationCode(code)||!Supported(code){fail(w,409,"publication unavailable");return}
 var count int64
 if tx.QueryRow(ctx,"SELECT count(*) FROM email_notification_publication_recipients WHERE publication_id=$1",id).Scan(&count)!=nil{fail(w,500,"could not count recipients");return}
 if count!=b.RecipientCount{fail(w,409,"recipient count changed");return}
 _,err=tx.Exec(ctx,`INSERT INTO email_notification_outbox(user_id,event_code,dedupe_key,payload)
 SELECT r.user_id,p.event_code,p.id::text,p.payload FROM email_notification_publications p
 JOIN email_notification_publication_recipients r ON r.publication_id=p.id WHERE p.id=$1
 ON CONFLICT(user_id,event_code,dedupe_key) DO NOTHING`,id)
 if err==nil{_,err=tx.Exec(ctx,"UPDATE email_notification_publications SET status='queued',published_at=now() WHERE id=$1",id)}
 if err==nil{err=tx.Commit(ctx)}
 if err!=nil{fail(w,500,"could not queue publication");return}
 respond(w,202,map[string]any{"id":id,"status":"queued","recipientCount":count})
}
