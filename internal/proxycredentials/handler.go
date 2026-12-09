package proxycredentials

import (
 "crypto/sha256"
 "crypto/subtle"
 "encoding/json"
 "io"
 "net/http"
 "strings"
 "backend/internal/requestcontext"
)

type Handler struct {
 Store Store
 NodeTokens map[string]string
}
func respond(w http.ResponseWriter,status int,v any){
 w.Header().Set("Content-Type","application/json")
 w.Header().Set("Cache-Control","no-store")
 w.WriteHeader(status)
 _=json.NewEncoder(w).Encode(v)
}
func(h *Handler) Rotate(w http.ResponseWriter,r *http.Request){
 user,ok:=requestcontext.UserID(r.Context());if !ok{respond(w,401,map[string]string{"error":"authentication required"});return}
 c,err:=h.Store.Rotate(r.Context(),user);if err!=nil{respond(w,500,map[string]string{"error":"credential generation failed"});return}
 respond(w,201,c)
}
func(h *Handler) Revoke(w http.ResponseWriter,r *http.Request){
 user,ok:=requestcontext.UserID(r.Context());if !ok{respond(w,401,map[string]string{"error":"authentication required"});return}
 if err:=h.Store.Revoke(r.Context(),user);err!=nil{respond(w,500,map[string]string{"error":"credential revocation failed"});return}
 w.Header().Set("Cache-Control","no-store");w.WriteHeader(204)
}
func(h *Handler) Authenticate(w http.ResponseWriter,r *http.Request){
 deny:=func(){respond(w,401,map[string]string{"error":"access denied"})}
 var input struct{
 NodeID string `json:"node_id"`
 Username string `json:"username"`
 Password string `json:"password"`
 }
 dec:=json.NewDecoder(http.MaxBytesReader(w,r.Body,4096));dec.DisallowUnknownFields()
 if dec.Decode(&input)!=nil{deny();return}
 var extra any;if dec.Decode(&extra)!=io.EOF{deny();return}
 token,ok:=h.NodeTokens[input.NodeID]
 provided,valid:=strings.CutPrefix(r.Header.Get("Authorization"),"Bearer ")
 a,b:=sha256.Sum256([]byte(token)),sha256.Sum256([]byte(provided))
 if !ok||!valid||len(token)<32||subtle.ConstantTimeCompare(a[:],b[:])!=1{deny();return}
 grant,err:=h.Store.Validate(r.Context(),input.Username,input.Password);if err!=nil{deny();return}
 respond(w,200,grant)
}
