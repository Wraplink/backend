package emailnotifications

import (
 "context"
 "encoding/json"
 "errors"
 "time"

 "github.com/google/uuid"
 "github.com/jackc/pgx/v5"
)

type Job struct {
 ID int64
 UserID uuid.UUID
 Code string
 Payload json.RawMessage
 Attempt int
}

// Sender resolves the current recipient and localized template, then submits
// the email. Implementations must respect context cancellation.
type Sender interface {
 Send(context.Context, Job) error
}

type PermanentError interface {
 error
 Permanent() bool
}

// SuppressedError indicates a job that is no longer applicable, not a delivery failure.
type SuppressedError struct{ error }

type Worker struct {
 Store Store
 Sender Sender
}

const maxAttempts = 5

// RunOnce processes at most one job. Multiple workers can safely claim
// different jobs. SMTP itself cannot guarantee exactly-once delivery.
func (w Worker) RunOnce(ctx context.Context) (bool,error) {
 if w.Sender == nil || w.Store.DB == nil { return false,errors.New("email worker not configured") }
 db := w.Store.DB
 // Recover exhausted jobs left behind by a crashed worker.
 _,err:=db.Exec(ctx,`UPDATE email_notification_outbox SET status='failed',lease_until=NULL
 WHERE status='processing' AND lease_until<=now() AND attempts >= $1`,maxAttempts)
 if err!=nil{return false,err}
 var job Job
 err=db.QueryRow(ctx,`WITH candidate AS (
 SELECT id FROM email_notification_outbox
 WHERE attempts < $1 AND ((status='pending' AND available_at<=now())
 OR (status='processing' AND lease_until<=now()))
 ORDER BY available_at,id FOR UPDATE SKIP LOCKED LIMIT 1
 )
 UPDATE email_notification_outbox o SET status='processing',attempts=o.attempts+1,
 lease_until=now()+interval '2 minutes' FROM candidate c WHERE o.id=c.id
 RETURNING o.id,o.user_id,o.event_code,o.payload,o.attempts`,maxAttempts).
 Scan(&job.ID,&job.UserID,&job.Code,&job.Payload,&job.Attempt)
 if errors.Is(err,pgx.ErrNoRows){return false,nil}
 if err!=nil{return false,err}
 sendCtx,cancel:=context.WithTimeout(ctx,30*time.Second)
 defer cancel()
 allowed,sendErr:=w.Store.Allowed(sendCtx,job.UserID,job.Code)
 status,code:="sent",""
 if sendErr==nil && !allowed {status="suppressed"} else {
 if sendErr==nil {sendErr=w.Sender.Send(sendCtx,job)}
 if sendErr!=nil {
 status,code="pending","temporary_failure"
 var permanent PermanentError
 if errors.As(sendErr,&permanent)&&permanent.Permanent(){status,code="failed","permanent_failure"}
 if job.Attempt>=maxAttempts{status="failed"}
 var suppressed SuppressedError
 if errors.As(sendErr,&suppressed){status,code="suppressed","obsolete"}
 }
 }
 // Persist the outcome even if the worker's parent context was cancelled.
 finishCtx,finishCancel:=context.WithTimeout(context.WithoutCancel(ctx),10*time.Second)
 defer finishCancel()
 tx,err:=db.Begin(finishCtx)
 if err!=nil{return true,err}
 defer tx.Rollback(finishCtx)
 delay:=retryDelay(job.Attempt)
 tag,err:=tx.Exec(finishCtx,`UPDATE email_notification_outbox SET status=$3,
 lease_until=NULL,available_at=now()+($4::bigint*interval '1 second'),
 sent_at=CASE WHEN $3='sent' THEN now() ELSE sent_at END
 WHERE id=$1 AND attempts=$2 AND status='processing' AND lease_until>now()`,job.ID,job.Attempt,status,int64(delay/time.Second))
 if err!=nil{return true,err}
 if tag.RowsAffected()!=1{return true,errors.New("email job lease lost")}
 _,err=tx.Exec(finishCtx,`INSERT INTO email_notification_delivery_attempts(outbox_id,attempt,outcome,error_code)
 VALUES($1,$2,$3,NULLIF($4,''))`,job.ID,job.Attempt,status,code)
 if err!=nil{return true,err}
 return true,tx.Commit(finishCtx)
}

func retryDelay(attempt int) time.Duration {
 if attempt<1{attempt=1}
 if attempt>5{attempt=5}
 return time.Minute*time.Duration(1<<uint(attempt-1))
}

// Run polls until cancellation. Errors are surfaced to the supervising service.
func (w Worker) Run(ctx context.Context) error {
 for {
 if ctx.Err()!=nil{return ctx.Err()}
 worked,err:=w.RunOnce(ctx)
 if err!=nil{return err}
 if worked{continue}
 timer:=time.NewTimer(2*time.Second)
 select {
 case <-ctx.Done(): timer.Stop();return ctx.Err()
 case <-timer.C:
 }
 }
}
