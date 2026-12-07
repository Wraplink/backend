package auth

import (
 "crypto/rand"
 "encoding/hex"
 "net/http"
 "time"
)

const notificationDeviceCookie = "wraplink_notification_device"

func readNotificationDevice(r *http.Request) string {
 c,err:=r.Cookie(notificationDeviceCookie)
 if err!=nil||len(c.Value)!=64{return ""}
 if _,err=hex.DecodeString(c.Value);err!=nil{return ""}
 return c.Value
}

func newNotificationDevice()(string,error){
 var b [32]byte
 if _,err:=rand.Read(b[:]);err!=nil{return "",err}
 return hex.EncodeToString(b[:]),nil
}

func setNotificationDevice(w http.ResponseWriter,value string,secure bool){
 if value==""{return}
 http.SetCookie(w,&http.Cookie{Name:notificationDeviceCookie,Value:value,Path:"/",HttpOnly:true,Secure:secure,SameSite:http.SameSiteLaxMode,MaxAge:365*24*60*60,Expires:time.Now().Add(365*24*time.Hour)})
}
