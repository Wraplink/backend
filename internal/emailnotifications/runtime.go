package emailnotifications

import (
 "context"
 "log/slog"
 "sync"
 "time"
)

// Start runs both background services and returns a shutdown wait function.
// The caller owns cancellation of ctx.
func Start(ctx context.Context,store Store,sender Sender,interval time.Duration,logger *slog.Logger)func(){
 var wg sync.WaitGroup
 supervise:=func(name string,run func(context.Context)error){
 wg.Add(1)
 go func(){
 defer wg.Done()
 for ctx.Err()==nil{
 err:=run(ctx)
 if ctx.Err()!=nil{return}
 logger.Warn("email notification service stopped","service",name,"error",err)
 timer:=time.NewTimer(5*time.Second)
 select{case <-ctx.Done():timer.Stop();return;case <-timer.C:}
 }
 }()
 }
 supervise("scanner",func(ctx context.Context)error{return store.RunScanner(ctx,interval)})
 worker:=Worker{Store:store,Sender:sender}
 supervise("delivery",worker.Run)
 return wg.Wait
}
