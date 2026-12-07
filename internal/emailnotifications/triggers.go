package emailnotifications

import (
 "fmt"
 "math/big"
 "time"
)

// Trigger identifies a notification occurrence within a subscription period.
type Trigger struct {
 Code string
 Key string
}

var bandwidthThresholds = []int64{100,95,90,80,70,50}

// BandwidthTriggers returns crossed thresholds in descending priority.
// The caller should select the highest enabled event and persist its
// occurrence key transactionally. Unlimited plans never trigger warnings.
func BandwidthTriggers(period string, previous, current, quota int64, unlimited bool) []Trigger {
 if unlimited || quota<=0 || previous<0 || current<=previous || period=="" {return nil}
 var result []Trigger
 for _,threshold:=range bandwidthThresholds {
  if thresholdReached(current,quota,threshold)&&!thresholdReached(previous,quota,threshold){
   result=append(result,Trigger{Code:fmt.Sprintf("BANDWIDTH_%d_PERCENT",threshold),Key:period})
  }
 }
 return result
}

// Use integer arithmetic without overflow or floating point rounding.
func thresholdReached(used,quota,percent int64)bool{
 left:=new(big.Int).Mul(big.NewInt(used),big.NewInt(100))
 right:=new(big.Int).Mul(big.NewInt(quota),big.NewInt(percent))
 return left.Cmp(right)>=0
}

type expirationThreshold struct{
 code string
 duration time.Duration
}

var expirationThresholds=[]expirationThreshold{
 {"PLAN_EXPIRES_1_HOUR",time.Hour},
 {"PLAN_EXPIRES_24_HOURS",24*time.Hour},
 {"PLAN_EXPIRES_3_DAYS",72*time.Hour},
 {"PLAN_EXPIRES_7_DAYS",168*time.Hour},
}

// ExpirationTriggers returns eligible reminders in urgency order. A reminder
// must be shorter than the original plan duration, avoiding seven-day
// reminders for one-hour starter plans. The caller must persist a watermark
// or occurrence history so lower-priority reminders cannot follow newer ones.
func ExpirationTriggers(subscriptionID string, start,end,now time.Time) []Trigger{
 if subscriptionID==""||!end.After(start)||now.Before(start){return nil}
 key:=subscriptionID+":"+end.UTC().Format(time.RFC3339Nano)
 remaining:=end.Sub(now)
 if remaining<=0{return []Trigger{{Code:"PLAN_EXPIRED",Key:key}}}
 var result []Trigger
 for _,threshold:=range expirationThresholds{
 if end.Sub(start)>threshold.duration && remaining<=threshold.duration{
 result=append(result,Trigger{Code:threshold.code,Key:key})
 }
 }
 return result
}

 // LowRemainingTrigger is a separate opt-in absolute-quota warning.
 const lowRemainingBytes int64 = 1_000_000_000
 func lowRemainingEligible(used,quota int64,unlimited bool)bool{
 return !unlimited && quota>lowRemainingBytes && used>0 && used<quota && quota-used<=lowRemainingBytes
 }
 func LowRemainingTrigger(period string,used,quota int64,unlimited bool)[]Trigger{
 if period==""||!lowRemainingEligible(used,quota,unlimited){return nil}
 return []Trigger{{Code:"BANDWIDTH_LOW_REMAINING",Key:period}}
 }
