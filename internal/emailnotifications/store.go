package emailnotifications

import (
 "context"
 _ "embed"
 "encoding/json"
 "errors"
 "strings"

 "github.com/google/uuid"
 "github.com/jackc/pgx/v5"
 "github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schema string

type Store struct { DB *pgxpool.Pool }

// Migrate installs the schema transactionally. Call from the backend migration lifecycle.
func (s Store) Migrate(ctx context.Context) error {
 tx, err := s.DB.Begin(ctx)
 if err != nil { return err }
 defer tx.Rollback(ctx)
 if _, err = tx.Exec(ctx, schema); err != nil { return err }
 return tx.Commit(ctx)
}

func (s Store) SetEnabled(ctx context.Context, actor uuid.UUID, code string, enabled bool) error {
 event, ok := Lookup(code)
 if !ok || actor == uuid.Nil { return errors.New("invalid event or actor") }
 if event.Required && !enabled { return errors.New("required authentication email") }
 tx, err := s.DB.Begin(ctx)
 if err != nil { return err }
 defer tx.Rollback(ctx)
 _, err = tx.Exec(ctx, `INSERT INTO email_notification_settings(event_code,enabled,updated_by) VALUES($1,$2,$3)
 ON CONFLICT(event_code) DO UPDATE SET enabled=excluded.enabled,updated_by=excluded.updated_by,updated_at=now()`,code,enabled,actor)
 if err != nil { return err }
 _, err = tx.Exec(ctx,"INSERT INTO email_notification_settings_audit(event_code,enabled,actor_id) VALUES($1,$2,$3)",code,enabled,actor)
 if err != nil { return err }
 return tx.Commit(ctx)
}

// EnqueueTx lets producers persist events atomically with business changes.
// The caller supplies a stable occurrence key, not a random key per retry.
func EnqueueTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, code, key string, payload any) (bool,error) {
 event, ok := Lookup(code)
 if !ok || userID == uuid.Nil || strings.TrimSpace(key)=="" { return false,errors.New("invalid notification event") }
 if event.Required { return false,errors.New("required authentication emails use the existing authentication flow") }
 data, err := json.Marshal(payload)
 if err != nil { return false,err }
 tag, err := tx.Exec(ctx,`INSERT INTO email_notification_outbox(user_id,event_code,dedupe_key,payload)
 VALUES($1,$2,$3,$4::jsonb) ON CONFLICT(user_id,event_code,dedupe_key) DO NOTHING`,userID,code,key,string(data))
 return tag.RowsAffected()==1,err
}

// Allowed must be checked before dispatch, including for previously queued jobs.
// Promotions require explicit user consent.
func (s Store) Allowed(ctx context.Context,userID uuid.UUID,code string)(bool,error){
 event,ok:=Lookup(code)
 if !ok || userID==uuid.Nil { return false,errors.New("invalid notification event") }
 if event.Required { return true,nil }
 var allowed bool
 err:=s.DB.QueryRow(ctx,`SELECT
 COALESCE((SELECT enabled FROM email_notification_global WHERE singleton),false)
 AND COALESCE((SELECT enabled FROM email_notification_settings WHERE event_code=$2),$3)
 AND COALESCE((SELECT enabled FROM email_notification_preferences WHERE user_id=$1 AND event_code=$2),$4)`,userID,code,event.DefaultEnabled,event.Category!="promotion").Scan(&allowed)
 if err!=nil||!allowed||event.Category!="promotion"{return allowed,err}
 err=s.DB.QueryRow(ctx,`SELECT EXISTS(SELECT 1 FROM legal_acceptances WHERE user_id=$1 AND marketing_consent) AND NOT EXISTS(SELECT 1 FROM legal_acceptances WHERE user_id=$1 AND NOT marketing_consent)`,userID).Scan(&allowed)
 return allowed,err
}
