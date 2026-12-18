package payments

import (
 "context"
 "os"
 "backend/internal/emailnotifications"
 "encoding/json"
 "crypto/rand"
 "encoding/hex"
 "fmt"
 "errors"
 "github.com/jackc/pgx/v5"
 "net/http"
 "strings"
 "time"

 "github.com/google/uuid"
 "github.com/go-chi/chi/v5"
 "backend/internal/requestcontext"
)

func (h *Handler) discountAdmin(w http.ResponseWriter,r *http.Request, action string) bool {
 userID,ok:=requestcontext.UserID(r.Context())
 if !ok {writeJSONError(w,401,"authentication required");return false}
 var allowed bool
 err:=h.service.repository.db.QueryRow(r.Context(),"SELECT EXISTS(SELECT 1 FROM discount_admins WHERE user_id=$1) OR EXISTS(SELECT 1 FROM admin_section_permissions WHERE user_id=$1 AND permission=ANY($2))",userID,grantSources([]string{action})).Scan(&allowed)
 if err!=nil {writeJSONError(w,500,"authorization unavailable");return false}
 if !allowed {writeJSONError(w,403,"discount administrator access required");return false}
 return true
}

type discountAdminRequest struct {
 Code string `json:"code"`
 DiscountType string `json:"discountType"`
 DiscountValue int64 `json:"discountValue"`
 Currency *string `json:"currency"`
 Active bool `json:"active"`
 StartsAt *time.Time `json:"startsAt"`
 ExpiresAt *time.Time `json:"expiresAt"`
 MaxRedemptions *int `json:"maxRedemptions"`
 AssignedUserID *uuid.UUID `json:"assignedUserId"`
}

func (h *Handler) AdminListDiscounts(w http.ResponseWriter,r *http.Request){
 if !h.discountAdmin(w,r,"discounts_view"){return}
 rows,err:=h.service.repository.db.Query(r.Context(),`SELECT d.id,d.code,d.discount_type,d.discount_value,d.currency,d.active,d.starts_at,d.expires_at,d.max_redemptions,d.redemptions,d.created_at,d.assigned_user_id,u.email,
 (SELECT status FROM discount_email_attempts a WHERE a.discount_id=d.id ORDER BY attempted_at DESC,id DESC LIMIT 1),
 (SELECT max(attempted_at) FROM discount_email_attempts a WHERE a.discount_id=d.id),
 (SELECT count(*) FROM discount_email_attempts a WHERE a.discount_id=d.id)
 FROM discount_codes d LEFT JOIN users u ON u.id=d.assigned_user_id ORDER BY d.created_at DESC LIMIT 200`)
 if err!=nil {writeJSONError(w,500,"database error");return};defer rows.Close()
 result:=make([]map[string]any,0)
 for rows.Next(){
 var id uuid.UUID;var code,typ string;var value int64;var currency *string;var active bool;var starts,expires *time.Time;var max *int;var used int;var created time.Time;var assigned *uuid.UUID;var customerEmail,emailStatus *string;var lastEmailAt *time.Time;var emailAttempts int64
 if err=rows.Scan(&id,&code,&typ,&value,&currency,&active,&starts,&expires,&max,&used,&created,&assigned,&customerEmail,&emailStatus,&lastEmailAt,&emailAttempts);err!=nil {writeJSONError(w,500,"database error");return}
 result=append(result,map[string]any{"id":id,"code":code,"discountType":typ,"discountValue":value,"currency":currency,"active":active,"startsAt":starts,"expiresAt":expires,"maxRedemptions":max,"redemptions":used,"createdAt":created,"assignedUserId":assigned,"assignedUserEmail":customerEmail,"emailStatus":emailStatus,"lastEmailAt":lastEmailAt,"emailAttempts":emailAttempts})
 }
 if rows.Err()!=nil {writeJSONError(w,500,"database error");return}
 writeJSON(w,200,map[string]any{"discounts":result})
}

func (h *Handler) AdminCreateDiscount(w http.ResponseWriter,r *http.Request){
 if !h.discountAdmin(w,r,"discounts_create"){return}
 var req discountAdminRequest
 dec:=json.NewDecoder(http.MaxBytesReader(w,r.Body,8192));dec.DisallowUnknownFields()
 if err:=dec.Decode(&req);err!=nil {writeJSONError(w,400,"invalid discount payload");return}
 req.Code=strings.ToUpper(strings.TrimSpace(req.Code))
 if req.Code=="" {var b [12]byte;if _,err:=rand.Read(b[:]);err!=nil {writeJSONError(w,500,"code generation failed");return};req.Code="WL-"+strings.ToUpper(hex.EncodeToString(b[:]))}
 if len(req.Code)<3 || len(req.Code)>64 || req.DiscountValue<=0 {writeJSONError(w,400,"invalid discount code or value");return}
 for _,ch:=range req.Code {if !(ch>='A'&&ch<='Z'||ch>='0'&&ch<='9'||ch=='_'||ch=='-'){writeJSONError(w,400,"code must use A-Z, 0-9, underscore or hyphen");return}}
 if req.DiscountType=="percent" {
  if req.DiscountValue>10000 || req.Currency!=nil {writeJSONError(w,400,"percent discount must be at most 10000 basis points with no currency");return}
 }else if req.DiscountType=="fixed" {
  if req.Currency==nil || len(*req.Currency)!=3 {writeJSONError(w,400,"fixed discount requires currency");return}
  c:=strings.ToUpper(*req.Currency);req.Currency=&c
  for _,ch:=range c {if ch<'A'||ch>'Z' {writeJSONError(w,400,"invalid currency");return}}
 }else {writeJSONError(w,400,"invalid discount type");return}
 if req.MaxRedemptions!=nil && *req.MaxRedemptions<=0 {writeJSONError(w,400,"maxRedemptions must be positive");return}
 if req.StartsAt!=nil && req.ExpiresAt!=nil && !req.ExpiresAt.After(*req.StartsAt){writeJSONError(w,400,"expiresAt must follow startsAt");return}
 if req.AssignedUserID!=nil {
  var eligible bool
  err:=h.service.repository.db.QueryRow(r.Context(),`SELECT EXISTS(SELECT 1 FROM users WHERE id=$1 AND account_status <> 'deleted')`,*req.AssignedUserID).Scan(&eligible)
  if err!=nil {writeJSONError(w,500,"database error");return}
  if !eligible {writeJSONError(w,400,"assigned user not found or inactive");return}
  if req.MaxRedemptions==nil {one:=1;req.MaxRedemptions=&one}
 }
 var id uuid.UUID
 tx,err:=h.service.repository.db.Begin(r.Context())
 if err!=nil{writeJSONError(w,500,"database error");return};defer tx.Rollback(r.Context())
 err=tx.QueryRow(r.Context(),`INSERT INTO discount_codes(code,discount_type,discount_value,currency,active,starts_at,expires_at,max_redemptions,assigned_user_id)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id`,req.Code,req.DiscountType,req.DiscountValue,req.Currency,req.Active,req.StartsAt,req.ExpiresAt,req.MaxRedemptions,req.AssignedUserID).Scan(&id)
 if err!=nil {writeJSONError(w,409,"discount code already exists or could not be created");return}
 if req.AssignedUserID!=nil && req.Active && os.Getenv("WRAPLINK_EMAIL_NOTIFICATIONS_ENABLED")=="true"{
 if _,err=emailnotifications.EnqueueTx(r.Context(),tx,*req.AssignedUserID,"DISCOUNT_ASSIGNED",id.String(),map[string]any{"discountId":id});err!=nil{writeJSONError(w,500,"could not queue discount email");return}
 }
 if err=tx.Commit(r.Context());err!=nil{writeJSONError(w,500,"database error");return}
 writeJSON(w,201,map[string]any{"id":id,"code":req.Code})
}

func (h *Handler) AdminDisableDiscount(w http.ResponseWriter,r *http.Request){
 if !h.discountAdmin(w,r,"discounts_disable"){return}
 id,err:=uuid.Parse(chi.URLParam(r,"discountID"));if err!=nil {writeJSONError(w,400,"invalid discount ID");return}
 tag,err:=h.service.repository.db.Exec(r.Context(),"UPDATE discount_codes SET active=false WHERE id=$1",id)
 if err!=nil {writeJSONError(w,500,"database error");return}
 if tag.RowsAffected()==0 {writeJSONError(w,404,"discount not found");return}
 writeJSON(w,200,map[string]any{"id":id,"active":false})
}

func (h *Handler) AdminSendDiscountEmail(w http.ResponseWriter,r *http.Request){
 if !h.discountAdmin(w,r,"discounts_email"){return}
 id,err:=uuid.Parse(chi.URLParam(r,"discountID"));if err!=nil {writeJSONError(w,400,"invalid discount ID");return}
 if h.discountMailer==nil {writeJSONError(w,503,"discount email delivery unavailable");return}
 var recipient,code,typ,currency string
 var recipientID uuid.UUID
 var value int64
 var expires *time.Time
 err=h.service.repository.db.QueryRow(r.Context(),`SELECT u.id,u.email,d.code,d.discount_type,d.discount_value,COALESCE(d.currency,''),d.expires_at
 FROM discount_codes d JOIN users u ON u.id=d.assigned_user_id
 WHERE d.id=$1 AND d.active AND u.email_verified AND u.account_status = 'active'
 AND (d.starts_at IS NULL OR d.starts_at<=now()) AND (d.expires_at IS NULL OR d.expires_at>now()) AND (d.max_redemptions IS NULL OR d.redemptions<d.max_redemptions)`,id).Scan(&recipientID,&recipient,&code,&typ,&value,&currency,&expires)
 if errors.Is(err,pgx.ErrNoRows){writeJSONError(w,409,"private discount or verified recipient unavailable");return}
 if err!=nil {writeJSONError(w,500,"database error");return}
 // Manual sends must respect consent even when the optional worker is disabled.
 var consent bool
 if err=discountMarketingConsent(r.Context(),h.service.repository.db,recipientID,&consent);err!=nil{writeJSONError(w,500,"could not verify marketing consent");return}
 if !consent{writeJSONError(w,409,"recipient has not granted marketing consent");return}
 if os.Getenv("WRAPLINK_EMAIL_NOTIFICATIONS_ENABLED")=="true"{
 allowed,err:=(emailnotifications.Store{DB:h.service.repository.db}).Allowed(r.Context(),recipientID,"DISCOUNT_ASSIGNED")
 if err!=nil{writeJSONError(w,500,"could not verify notification preferences");return}
 if !allowed{writeJSONError(w,409,"discount email notifications are disabled");return}
 }
 description:=fmt.Sprintf("مبلغ تخفیف / Discount: %d minor units (%s)",value,currency)
 if typ=="percent" {description=fmt.Sprintf("درصد تخفیف / Discount: %d.%02d%%",value/100,value%100)}
 if expires!=nil {description+="\nتاریخ انقضا / Expires: "+expires.UTC().Format(time.RFC3339)}
 adminID,_:=requestcontext.UserID(r.Context())
 attemptID:=uuid.New()
 tx,err:=h.service.repository.db.Begin(r.Context())
 if err!=nil {writeJSONError(w,500,"database error");return}
 defer tx.Rollback(r.Context())
 if _,err=tx.Exec(r.Context(),"SELECT pg_advisory_xact_lock(hashtextextended($1,0))",id.String());err!=nil {writeJSONError(w,500,"database error");return}
 var recent bool
 if err=tx.QueryRow(r.Context(),"SELECT EXISTS(SELECT 1 FROM discount_email_attempts WHERE discount_id=$1 AND attempted_at>now()-interval '60 seconds')",id).Scan(&recent);err!=nil {writeJSONError(w,500,"database error");return}
 if recent {w.Header().Set("Retry-After","60");writeJSONError(w,429,"please wait before resending");return}
 if _,err=tx.Exec(r.Context(),"INSERT INTO discount_email_attempts(id,discount_id,admin_id,status) VALUES($1,$2,$3,'pending')",attemptID,id,adminID);err!=nil {writeJSONError(w,500,"database error");return}
 if err=tx.Commit(r.Context());err!=nil {writeJSONError(w,500,"database error");return}
 sendErr:=h.discountMailer.SendDiscountEmail(r.Context(),recipient,code,description)
 status:="sent";if sendErr!=nil {status="failed"}
 // Persist the outcome even if the HTTP client disconnects during SMTP submission.
 statusCtx,cancel:=context.WithTimeout(context.WithoutCancel(r.Context()),5*time.Second)
 defer cancel()
 if _,err=h.service.repository.db.Exec(statusCtx,"UPDATE discount_email_attempts SET status=$2 WHERE id=$1",attemptID,status);err!=nil {writeJSONError(w,500,"email attempt status unavailable");return}
 if sendErr!=nil {writeJSONError(w,502,"discount email could not be sent");return}
 writeJSON(w,200,map[string]any{"sent":true})
}

func (h *Handler) AdminDiscountCustomers(w http.ResponseWriter,r *http.Request){
 if !h.discountAdmin(w,r,"discounts_create"){return}
 search:=strings.TrimSpace(r.URL.Query().Get("search"))
 if len(search)<2 || len(search)>200 {writeJSON(w,200,map[string]any{"users":[]any{}});return}
 rows,err:=h.service.repository.db.Query(r.Context(),`SELECT id,email,COALESCE(full_name,''),email_verified FROM users
 WHERE account_status <> 'deleted' AND (strpos(lower(email),lower($1))>0 OR strpos(lower(COALESCE(full_name,'')),lower($1))>0)
 ORDER BY email,id LIMIT 20`,search)
 if err!=nil {writeJSONError(w,500,"database error");return};defer rows.Close()
 items:=make([]map[string]any,0)
 for rows.Next(){var id uuid.UUID;var email,name string;var verified bool
 if err=rows.Scan(&id,&email,&name,&verified);err!=nil {writeJSONError(w,500,"database error");return}
 items=append(items,map[string]any{"id":id,"email":email,"name":name,"emailVerified":verified})}
 if rows.Err()!=nil {writeJSONError(w,500,"database error");return}
 writeJSON(w,200,map[string]any{"users":items})
}

// Shared with integration tests to verify the production consent query.
func discountMarketingConsent(ctx context.Context,db interface{QueryRow(context.Context,string,...any) pgx.Row},userID uuid.UUID,consent *bool)error{
 return db.QueryRow(ctx,`SELECT EXISTS(SELECT 1 FROM legal_acceptances WHERE user_id=$1 AND marketing_consent) AND NOT EXISTS(SELECT 1 FROM legal_acceptances WHERE user_id=$1 AND NOT marketing_consent)`,userID).Scan(consent)
}
