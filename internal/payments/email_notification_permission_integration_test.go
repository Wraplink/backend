package payments

import (
 "context"
 "net/http"
 "net/http/httptest"
 "os"
 "testing"
 "time"

 "backend/internal/requestcontext"
 "github.com/google/uuid"
 "github.com/jackc/pgx/v5/pgxpool"
)

func TestEmailNotificationPermissionHTTPIntegration(t *testing.T) {
 dsn:=os.Getenv("TEST_DATABASE_URL")
 if dsn==""{dsn=os.Getenv("WRAPLINK_TEST_DATABASE_URL")}
 if dsn==""{t.Skip("disposable migrated PostgreSQL database required")}
 ctx,cancel:=context.WithTimeout(context.Background(),20*time.Second)
 defer cancel()
 db,err:=pgxpool.New(ctx,dsn);if err!=nil{t.Fatal(err)}
 defer db.Close()
 user:=uuid.New()
 exec:=func(query string,args ...any){t.Helper();if _,err:=db.Exec(ctx,query,args...);err!=nil{t.Fatal(err)}}
 exec("INSERT INTO users(id,email,full_name,account_status,email_verified) VALUES($1,$2,'Permission test','active',true)",user,user.String()+"@example.invalid")
 defer func(){if _,err:=db.Exec(context.Background(),"DELETE FROM users WHERE id=$1",user);err!=nil{t.Error(err)}}()
 h:=NewHandler(NewService(NewRepository(db)))
 endpoint:=h.SectionMiddleware(PermissionEmailNotifications)(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){w.WriteHeader(http.StatusNoContent)}))
 check:=func(authenticated bool,want int){
 t.Helper()
 req:=httptest.NewRequest(http.MethodGet,"/api/v1/admin/email-notifications/events",nil).WithContext(ctx)
 if authenticated{req=req.WithContext(requestcontext.WithUserID(ctx,user))}
 w:=httptest.NewRecorder()
 endpoint.ServeHTTP(w,req)
 if w.Code!=want{t.Fatalf("status=%d want=%d body=%s",w.Code,want,w.Body.String())}
 }
 check(false,http.StatusUnauthorized)
 check(true,http.StatusForbidden)
 exec("INSERT INTO admin_section_permissions(user_id,permission) VALUES($1,'users')",user)
 check(true,http.StatusForbidden)
 exec("INSERT INTO admin_section_permissions(user_id,permission) VALUES($1,'email_notifications')",user)
 check(true,http.StatusNoContent)
 exec("DELETE FROM admin_section_permissions WHERE user_id=$1 AND permission='email_notifications'",user)
 check(true,http.StatusForbidden)
 exec("INSERT INTO access_admins(user_id) VALUES($1)",user)
 check(true,http.StatusNoContent)
}
