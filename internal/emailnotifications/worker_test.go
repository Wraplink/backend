package emailnotifications

import (
 "testing"
 "time"
)

func TestRetryDelay(t *testing.T) {
 for _, tc := range []struct{ attempt int; want time.Duration }{
 {0,time.Minute},{1,time.Minute},{2,2*time.Minute},{3,4*time.Minute},{4,8*time.Minute},{5,16*time.Minute},{99,16*time.Minute},
 } {
 if got:=retryDelay(tc.attempt);got!=tc.want{t.Errorf("attempt %d: got %v want %v",tc.attempt,got,tc.want)}
 }
}

func TestCatalog(t *testing.T){
 seen:=map[string]bool{}
 for _,event:=range Catalog(){
 if event.Code==""||event.Category==""||seen[event.Code]{t.Fatalf("invalid or duplicate event: %+v",event)}
 seen[event.Code]=true
 if got,ok:=Lookup(event.Code);!ok||got!=event{t.Fatalf("lookup mismatch: %s",event.Code)}
 if event.Required&&!event.DefaultEnabled{t.Fatalf("required event disabled: %s",event.Code)}
 }
 if _,ok:=Lookup("UNKNOWN");ok{t.Fatal("unknown event accepted")}
 copy:=Catalog()
 copy[0].Code="MUTATED"
 if _,ok:=Lookup("MUTATED");ok{t.Fatal("catalog mutated")}
}
