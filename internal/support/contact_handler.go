package support

import (
 "encoding/json"
 "net/http"
 "net/mail"
 "strings"
)

func(h *Handler) PublicContact(w http.ResponseWriter,r *http.Request){
 var b struct{Name string `json:"name"`;Email string `json:"email"`;Subject string `json:"subject"`;Message string `json:"message"`;Website string `json:"website"`}
 decoder:=json.NewDecoder(http.MaxBytesReader(w,r.Body,16000));decoder.DisallowUnknownFields()
 if decoder.Decode(&b)!=nil{fail(w,400,"invalid contact request");return}
 b.Name=strings.TrimSpace(b.Name);b.Email=strings.TrimSpace(b.Email);b.Subject=strings.TrimSpace(b.Subject);b.Message=strings.TrimSpace(b.Message)
 if len(b.Name)<2||len(b.Name)>120||len(b.Email)>254||len(b.Subject)<3||len(b.Subject)>200||len(b.Message)<10||len(b.Message)>10000{fail(w,400,"invalid contact details");return}
 address,err:=mail.ParseAddress(b.Email)
 if err!=nil||address.Address!=b.Email{fail(w,400,"invalid email");return}
 // Honeypot field: accept without storage to avoid confirming bot detection.
 if b.Website!=""{respond(w,202,map[string]string{"status":"received"});return}
 tx,err:=h.DB.Begin(r.Context());if err!=nil{fail(w,500,"database unavailable");return};defer tx.Rollback(r.Context())
 var messageID string
 err=tx.QueryRow(r.Context(),"INSERT INTO contact_messages(name,email,subject,message) VALUES($1,$2,$3,$4) RETURNING id",b.Name,b.Email,b.Subject,b.Message).Scan(&messageID)
 if err==nil {
  payload,_:=json.Marshal(map[string]string{"text":"New WrapLink contact message · reference: "+messageID})
  _,err=tx.Exec(r.Context(),"INSERT INTO slack_outbox(event_key,event_type,payload) VALUES($1,'contact.created',$2)","contact:"+messageID,string(payload))
 }
 if err==nil {err=tx.Commit(r.Context())}
 if err!=nil{fail(w,500,"could not save message");return}
 respond(w,201,map[string]string{"status":"received"})
}
