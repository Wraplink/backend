package emailnotifications

import (
 "net/http/httptest"
 "strings"
 "testing"

 "backend/internal/requestcontext"
 "github.com/google/uuid"
)

func TestMarketingSettingsValidation(t *testing.T) {
 for _,tc:=range []struct{m marketingSettings;want bool}{
 {marketingSettings{30,7,7},true},
 {marketingSettings{7,1,7},true},
 {marketingSettings{365,365,365},true},
 {marketingSettings{6,7,7},false},
 {marketingSettings{30,0,7},false},
 {marketingSettings{30,7,6},false},
 {marketingSettings{366,7,7},false},
 {marketingSettings{30,366,7},false},
 {marketingSettings{30,7,366},false},
 }{if tc.m.valid()!=tc.want{t.Errorf("validation %+v: want %v",tc.m,tc.want)}}
 for _,body:=range []string{
 "{}",
 "{",
 `{"inactivityDays":30,"purchaseDays":7,"cooldownDays":6}`,
 `{"inactivityDays":30,"purchaseDays":7,"cooldownDays":7,"unknown":true}`,
 `{"inactivityDays":30,"purchaseDays":7,"cooldownDays":7} {}`,
 }{
 req:=httptest.NewRequest("PUT","/marketing-settings",strings.NewReader(body))
 req=req.WithContext(requestcontext.WithUserID(req.Context(),uuid.New()))
 rec:=httptest.NewRecorder()
 AdminHandler{}.SetMarketingSettings(rec,req)
 if rec.Code!=400{t.Errorf("invalid body %q: status %d",body,rec.Code)}
 }
 rec:=httptest.NewRecorder()
 AdminHandler{}.SetMarketingSettings(rec,httptest.NewRequest("PUT","/marketing-settings",nil))
 if rec.Code!=401{t.Errorf("unauthenticated status %d",rec.Code)}
}
