package emailnotifications

import (
 "context"
 "encoding/json"
 "errors"
 "io"
 "net/http"
 "strings"
 "unicode/utf8"

 "backend/internal/requestcontext"
 "github.com/google/uuid"
 "github.com/jackc/pgx/v5"
)

type messagePayload struct {
 ActorID uuid.UUID `json:"actorId"`
 SubjectFA string `json:"subjectFa"`
 BodyFA string `json:"bodyFa"`
 SubjectEN string `json:"subjectEn"`
 BodyEN string `json:"bodyEn"`
}

func validMessage(p messagePayload)bool{
 for _,s:=range []string{p.SubjectFA,p.SubjectEN}{
 if strings.TrimSpace(s)==""||utf8.RuneCountInString(s)>150||strings.ContainsAny(s,"\r\n\x00"){return false}
 }
 for _,s:=range []string{p.BodyFA,p.BodyEN}{
 if strings.TrimSpace(s)==""||utf8.RuneCountInString(s)>4000||strings.ContainsRune(s,0){return false}
 }
 return true
}

func(h AdminHandler) PublishMessage(w http.ResponseWriter,r *http.Request){
 actor,ok:=requestcontext.UserID(r.Context());if !ok{fail(w,401,"authentication required");return}
 var b struct{
 UserID uuid.UUID `json:"userId"`
 PublicationID uuid.UUID `json:"publicationId"`
 SubjectFA string `json:"subjectFa"`
 BodyFA string `json:"bodyFa"`
 SubjectEN string `json:"subjectEn"`
 BodyEN string `json:"bodyEn"`
 }
 d:=json.NewDecoder(http.MaxBytesReader(w,r.Body,65536));d.DisallowUnknownFields()
 if d.Decode(&b)!=nil||!errors.Is(d.Decode(new(any)),io.EOF)||b.UserID==uuid.Nil||b.PublicationID==uuid.Nil{fail(w,400,"invalid message");return}
 p:=messagePayload{actor,b.SubjectFA,b.BodyFA,b.SubjectEN,b.BodyEN}
 if !validMessage(p){fail(w,400,"invalid message content");return}
 ctx:=r.Context()
 tx,err:=h.Store.DB.Begin(ctx);if err!=nil{fail(w,500,"could not publish message");return};defer tx.Rollback(ctx)
 var eligible bool
 err=tx.QueryRow(ctx,"SELECT EXISTS(SELECT 1 FROM users WHERE id=$1 AND email_verified AND account_status='active')",b.UserID).Scan(&eligible)
 if err!=nil{fail(w,500,"could not check recipient");return}
 if !eligible{fail(w,404,"eligible recipient not found");return}
 inserted,err:=EnqueueTx(ctx,tx,b.UserID,"ADMIN_MESSAGE_RECEIVED",b.PublicationID.String(),p)
 if err!=nil{fail(w,500,"could not queue message");return}
 if !inserted{
 data,err:=json.Marshal(p);if err!=nil{fail(w,500,"could not encode message");return}
 var same bool
 err=tx.QueryRow(ctx,"SELECT payload=$3::jsonb FROM email_notification_outbox WHERE user_id=$1 AND event_code='ADMIN_MESSAGE_RECEIVED' AND dedupe_key=$2",b.UserID,b.PublicationID.String(),string(data)).Scan(&same)
 if err!=nil{fail(w,500,"could not check publication");return}
 if !same{fail(w,409,"publication ID already used with different content");return}
 }
 if tx.Commit(ctx)!=nil{fail(w,500,"could not publish message");return}
 respond(w,202,map[string]any{"publicationId":b.PublicationID,"queued":inserted})
}

func(s SubscriptionSender) sendAdminMessage(ctx context.Context,job Job)error{
 var p messagePayload
 if json.Unmarshal(job.Payload,&p)!=nil||p.ActorID==uuid.Nil||!validMessage(p){return permanentFailure{errors.New("invalid administrator message")}}
 var recipient,locale string
 err:=s.Store.DB.QueryRow(ctx,"SELECT email,COALESCE(to_jsonb(users)->>'locale','fa') FROM users WHERE id=$1 AND email_verified AND account_status='active'",job.UserID).Scan(&recipient,&locale)
 if errors.Is(err,pgx.ErrNoRows){return permanentFailure{err}};if err!=nil{return err}
 subject,body:=p.SubjectEN,p.BodyEN
 if strings.HasPrefix(strings.ToLower(locale),"fa"){subject,body=p.SubjectFA,p.BodyFA}
 return s.Transport.SendNotification(ctx,recipient,subject,body)
}
