package emailnotifications

import (
 "math"
 "testing"
 "time"
)

func TestBandwidthTriggers(t *testing.T){
 for _,tc:=range []struct{
 name string
 previous,current,quota int64
 unlimited bool
 want string
 count int
 }{
 {"80 percent",79,80,100,false,"BANDWIDTH_80_PERCENT",1},
 {"jump",70,95,100,false,"BANDWIDTH_95_PERCENT",3},
 {"exhausted",99,110,100,false,"BANDWIDTH_100_PERCENT",1},
 {"unlimited",0,100,100,true,"",0},
 {"unchanged",80,80,100,false,"",0},
 {"reset",80,0,100,false,"",0},
 {"invalid quota",0,100,0,false,"",0},
 {"large counters",math.MaxInt64-1,math.MaxInt64,math.MaxInt64,false,"BANDWIDTH_100_PERCENT",1},
 }{
 t.Run(tc.name,func(t *testing.T){
 got:=BandwidthTriggers("period",tc.previous,tc.current,tc.quota,tc.unlimited)
 if len(got)!=tc.count{t.Fatalf("got %+v",got)}
 if len(got)>0&&(got[0].Code!=tc.want||got[0].Key!="period"){t.Fatalf("got %+v",got)}
 })
 }
}

func TestExpirationTriggers(t *testing.T){
 start:=time.Date(2026,1,1,0,0,0,0,time.UTC)
 end:=start.Add(30*24*time.Hour)
 for _,tc:=range []struct{remaining time.Duration;want string}{
 {8*24*time.Hour,""},
 {7*24*time.Hour,"PLAN_EXPIRES_7_DAYS"},
 {3*24*time.Hour,"PLAN_EXPIRES_3_DAYS"},
 {24*time.Hour,"PLAN_EXPIRES_24_HOURS"},
 {time.Hour,"PLAN_EXPIRES_1_HOUR"},
 {0,"PLAN_EXPIRED"},
 {-time.Second,"PLAN_EXPIRED"},
 }{
 got:=ExpirationTriggers("subscription",start,end,end.Add(-tc.remaining))
 if tc.want==""{if len(got)!=0{t.Fatalf("unexpected %+v",got)};continue}
 if len(got)==0||got[0].Code!=tc.want{t.Fatalf("remaining %v: got %+v",tc.remaining,got)}
 }
 if got:=ExpirationTriggers("starter",start,start.Add(time.Hour),start.Add(time.Minute));len(got)!=0{t.Fatalf("short plan reminders: %+v",got)}
 old:=ExpirationTriggers("subscription",start,end,end)
 renewed:=ExpirationTriggers("subscription",start,end.Add(time.Hour),end.Add(time.Hour))
 if old[0].Key==renewed[0].Key{t.Fatal("renewal must change occurrence key")}
}

func TestLowRemainingTrigger(t *testing.T){
 for _,tc:=range []struct{name string;used,quota int64;unlimited,want bool}{
 {"boundary",4_000_000_000,5_000_000_000,false,true},
 {"above boundary",3_999_999_999,5_000_000_000,false,false},
 {"exhausted",5_000_000_000,5_000_000_000,false,false},
 {"over quota",6_000_000_000,5_000_000_000,false,false},
 {"small plan",500_000_000,1_000_000_000,false,false},
 {"unlimited",4_000_000_000,5_000_000_000,true,false},
 {"invalid",-1,5_000_000_000,false,false},
 }{t.Run(tc.name,func(t *testing.T){
 got:=LowRemainingTrigger("period",tc.used,tc.quota,tc.unlimited)
 if (len(got)==1)!=tc.want{t.Fatalf("got %+v",got)}
 if len(got)>0&&(got[0].Code!="BANDWIDTH_LOW_REMAINING"||got[0].Key!="period"){t.Fatalf("got %+v",got)}
 })}
}
