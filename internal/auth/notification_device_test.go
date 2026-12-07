package auth

import (
 "net/http"
 "net/http/httptest"
 "testing"
)

func TestNotificationDeviceCookie(t *testing.T){
 a,err:=newNotificationDevice();if err!=nil{t.Fatal(err)}
 b,err:=newNotificationDevice();if err!=nil{t.Fatal(err)}
 if len(a)!=64||a==b{t.Fatal("invalid random identifier")}
 rec:=httptest.NewRecorder()
 setNotificationDevice(rec,a,true)
 cookies:=rec.Result().Cookies()
 if len(cookies)!=1{t.Fatal("expected one cookie")}
 c:=cookies[0]
 if !c.HttpOnly||!c.Secure||c.SameSite!=http.SameSiteLaxMode||c.Path!="/"||c.MaxAge<=0||c.Domain!=""{t.Fatal("insecure cookie attributes")}
 req:=httptest.NewRequest("GET","https://example.com",nil);req.AddCookie(c)
 if readNotificationDevice(req)!=a{t.Fatal("cookie round trip failed")}
 for _,v:=range []string{"", "invalid", "zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz"}{
 req:=httptest.NewRequest("GET","https://example.com",nil);req.AddCookie(&http.Cookie{Name:notificationDeviceCookie,Value:v})
 if readNotificationDevice(req)!=""{t.Fatal("invalid identifier accepted")}
 }
}
