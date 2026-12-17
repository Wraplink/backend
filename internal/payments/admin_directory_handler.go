package payments

import (
 "net/http"
 "time"
 "strconv"
 "strings"
 "github.com/google/uuid"
)

func adminPageLimit(r *http.Request) int {
 n,e:=strconv.Atoi(r.URL.Query().Get("limit"))
 if e!=nil||n<1{return 50}
 if n>100{return 100}
 return n
}

// AdminUsers provides a read-only, bounded user directory for authorized staff.
func (h *Handler) AdminUsers(w http.ResponseWriter,r *http.Request){
 if !h.requireSection(w,r,PermissionUsers){return}
 search:=strings.TrimSpace(r.URL.Query().Get("search"))
 if len(search)>200 {writeJSONError(w,400,"search too long");return}
 rows,err:=h.service.repository.db.Query(r.Context(),`SELECT id,email,full_name,account_status,email_verified,created_at,
 (account_status='deleted' AND email=$3||id::text)
 FROM users WHERE ($1='' OR email ILIKE '%'||$1||'%' OR full_name ILIKE '%'||$1||'%')
 ORDER BY created_at DESC,id DESC LIMIT $2`,search,adminPageLimit(r),releasedEmailPrefix)
 if err!=nil{writeJSONError(w,500,"database error");return};defer rows.Close()
 items:=make([]map[string]any,0)
 for rows.Next(){
  var id uuid.UUID;var email,name,status string;var verified,released bool;var created time.Time
  if err=rows.Scan(&id,&email,&name,&status,&verified,&created,&released);err!=nil{writeJSONError(w,500,"database error");return}
  items=append(items,map[string]any{"id":id,"email":email,"name":name,"status":status,"emailVerified":verified,"emailReleased":released,"createdAt":created})
 }
 if rows.Err()!=nil{writeJSONError(w,500,"database error");return}
 writeJSON(w,200,map[string]any{"users":items})
}

// AdminOrders returns subscription and payment state without exposing credentials or receipts.
func (h *Handler) AdminOrders(w http.ResponseWriter,r *http.Request){
 if !h.requireSection(w,r,PermissionOrders){return}
 rows,err:=h.service.repository.db.Query(r.Context(),`SELECT s.id,s.user_id,u.email,s.status,s.price_minor,s.currency,s.created_at,
 COALESCE((SELECT c.status FROM card_transfer_receipts c WHERE c.subscription_id=s.id),'')
 FROM user_subscriptions s JOIN users u ON u.id=s.user_id
 WHERE ($2::text<>'pending' OR s.status='pending_payment') AND ($2<>'failed' OR EXISTS(SELECT 1 FROM payments p WHERE p.subscription_id=s.id AND p.status='failed' AND p.updated_at>=now()-interval '24 hours'))
 ORDER BY s.created_at DESC,s.id DESC LIMIT $1`,adminPageLimit(r),r.URL.Query().Get("queue"))
 if err!=nil{writeJSONError(w,500,"database error");return};defer rows.Close()
 items:=make([]map[string]any,0)
 for rows.Next(){
  var id,user uuid.UUID;var email,status,currency,receipt string;var amount int64;var created any
  if err=rows.Scan(&id,&user,&email,&status,&amount,&currency,&created,&receipt);err!=nil{writeJSONError(w,500,"database error");return}
  items=append(items,map[string]any{"id":id,"userId":user,"email":email,"status":status,"amountMinor":amount,"currency":currency,"receiptStatus":receipt,"createdAt":created})
 }
 if rows.Err()!=nil{writeJSONError(w,500,"database error");return}
 writeJSON(w,200,map[string]any{"orders":items})
}
