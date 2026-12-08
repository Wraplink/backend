package emailnotifications

import "testing"

func TestSupportedRegistry(t *testing.T) {
 seen:=map[string]bool{}
 for _,event:=range Catalog(){
 if seen[event.Code]{t.Fatalf("duplicate event: %s",event.Code)}
 seen[event.Code]=true
 if event.Required&&!Supported(event.Code){t.Errorf("required event unsupported: %s",event.Code)}
 }
 for _,code:=range []string{"USER_INACTIVE","USER_NO_PLAN_PURCHASED","SERVICE_ANNOUNCEMENT","SERVICE_FEATURE_AVAILABLE","TERMS_UPDATED","PRIVACY_POLICY_UPDATED","NETWORK_MAINTENANCE_SCHEDULED","NETWORK_MAINTENANCE_COMPLETED","ORDER_PAYMENT_FAILED","PAYMENT_REFUNDED"}{
 if !seen[code]||!Supported(code){t.Errorf("missing supported event: %s",code)}
 }
 if Supported("")||Supported("UNKNOWN_EVENT"){t.Fatal("unknown event marked supported")}
}
