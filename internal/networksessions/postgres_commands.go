package networksessions

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type PersistentCommand struct {
	ID               uuid.UUID
	NetworkSessionID uuid.UUID
	AgentSessionID   string `json:"agentSessionId"`
	AgentID          string
	ActorUserID      uuid.UUID
	Reason           string
	IdempotencyKey   string
	State            CommandStatus
	CreatedAt        time.Time
	UpdatedAt        time.Time
	AcknowledgedAt   *time.Time
	ErrorCode        *string
}

// SubmitDisconnect creates an idempotent pending command for an existing
// network session. The caller must authenticate and authorize ActorUserID.
func (r *Repository) SubmitDisconnect(ctx context.Context, sessionID, actorID uuid.UUID, reason, key string) (PersistentCommand, error) {
	return r.submitDisconnect(ctx, sessionID, actorID, reason, key, false)
}

var errDisconnectConflict = errors.New("session unavailable for targeted disconnect or idempotency key already used")

func (r *Repository) submitDisconnect(ctx context.Context, sessionID, actorID uuid.UUID, reason, key string, ownerRequest bool) (PersistentCommand, error) {
	if sessionID == uuid.Nil || actorID == uuid.Nil || len(reason) == 0 || len(reason) > 1000 || len(key) == 0 || len(key) > 128 {
		return PersistentCommand{}, errors.New("invalid disconnect request")
	}
	var c PersistentCommand
	// Resolve a retry even if its command already ended the session.
	lookup := func() error {
		err := r.DB.QueryRow(ctx, `
 SELECT id,network_session_id,agent_id,actor_user_id,reason,idempotency_key,
        CASE WHEN state='pending' AND created_at < now() - interval '2 minutes' THEN 'expired' ELSE state END,
        created_at,updated_at,acknowledged_at,error_code
 FROM network_disconnect_commands WHERE actor_user_id=$1 AND idempotency_key=$2 AND requested_by_owner=$3
 `, actorID, key, ownerRequest).Scan(&c.ID, &c.NetworkSessionID, &c.AgentID, &c.ActorUserID, &c.Reason, &c.IdempotencyKey, &c.State, &c.CreatedAt, &c.UpdatedAt, &c.AcknowledgedAt, &c.ErrorCode)
		if err == nil && (c.NetworkSessionID != sessionID || c.Reason != reason) {
			return errDisconnectConflict
		}
		return err
	}
	err := lookup()
	if !errors.Is(err, pgx.ErrNoRows) {
		return c, err
	}
	// Expire stale pending commands for this session before attempting a new
	// request. Without this cleanup the partial unique index could block a
	// reconnecting session indefinitely after its original agent went offline.
	if _, err := r.DB.Exec(ctx, `UPDATE network_disconnect_commands c SET state='expired',updated_at=now()
 WHERE network_session_id=$1 AND state='pending' AND created_at < now() - interval '2 minutes'
 AND (NOT $3::boolean OR EXISTS (SELECT 1 FROM network_sessions s WHERE s.id=c.network_session_id AND s.user_id=$2))`, sessionID, actorID, ownerRequest); err != nil {
		return PersistentCommand{}, err
	}
	// Concurrent submissions use the unique actor/key constraint as the
	// serialization point. RETURNING works for both insert and conflict.
	err = r.DB.QueryRow(ctx, `
 INSERT INTO network_disconnect_commands(network_session_id,agent_id,actor_user_id,reason,idempotency_key,requested_by_owner)
 SELECT id,agent_id,$2,$3,$4,$5 FROM network_sessions s
 WHERE id=$1 AND (NOT $5::boolean OR (s.user_id=$2 AND `+activeSessionPredicate+`)) AND state='online' AND (mode='proxy' OR (mode='sni' AND protocol='tcp'))
 AND last_report_at >= now() - interval '2 minutes'
 ON CONFLICT(actor_user_id,idempotency_key)
 DO UPDATE SET idempotency_key=EXCLUDED.idempotency_key
 WHERE network_disconnect_commands.requested_by_owner=EXCLUDED.requested_by_owner
 RETURNING id,network_session_id,agent_id,actor_user_id,reason,idempotency_key,state,created_at,updated_at,acknowledged_at,error_code
 `, sessionID, actorID, reason, key, ownerRequest).Scan(&c.ID, &c.NetworkSessionID, &c.AgentID, &c.ActorUserID, &c.Reason, &c.IdempotencyKey, &c.State, &c.CreatedAt, &c.UpdatedAt, &c.AcknowledgedAt, &c.ErrorCode)
	if errors.Is(err, pgx.ErrNoRows) {
		// A concurrent retry may have inserted a command and received an
		// acknowledgement before this request evaluated active presence.
		err = lookup()
		if errors.Is(err, pgx.ErrNoRows) {
			return PersistentCommand{}, errDisconnectConflict
		}
	}
	if err != nil {
		return PersistentCommand{}, err
	}
	if c.NetworkSessionID != sessionID || c.ActorUserID != actorID || c.Reason != reason {
		return PersistentCommand{}, errDisconnectConflict
	}
	return c, nil
}

// PendingForAgent is called only after authenticating the edge agent.
func (r *Repository) PendingForAgent(ctx context.Context, agentID string, limit int) ([]PersistentCommand, error) {
	if agentID == "" || limit <= 0 || limit > 100 {
		return nil, errors.New("invalid agent or limit")
	}
	// Materialize expired commands before polling, even without a scheduler.
	// Scope cleanup to this authenticated agent to bound each request's work.
	if _, err := r.DB.Exec(ctx, `UPDATE network_disconnect_commands SET state='expired',updated_at=now() WHERE agent_id=$1 AND state='pending' AND created_at < now() - interval '2 minutes'`, agentID); err != nil {
		return nil, err
	}
	rows, err := r.DB.Query(ctx, `
 SELECT c.id,c.network_session_id,s.agent_session_id,c.agent_id,c.actor_user_id,c.reason,c.idempotency_key,c.state,c.created_at,c.updated_at,c.acknowledged_at,c.error_code
 FROM network_disconnect_commands c
 JOIN network_sessions s ON s.id=c.network_session_id AND s.agent_id=c.agent_id
 WHERE c.agent_id=$1 AND c.state='pending' AND (s.state='online' OR (s.mode='proxy' AND s.state='disconnected'))
 AND (s.mode='proxy' OR (s.mode='sni' AND s.protocol='tcp'))
 AND s.last_report_at >= now() - interval '2 minutes'
 AND c.created_at >= now() - interval '2 minutes'
 ORDER BY c.created_at,c.id LIMIT $2`, agentID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PersistentCommand
	for rows.Next() {
		var c PersistentCommand
		if err := rows.Scan(&c.ID, &c.NetworkSessionID, &c.AgentSessionID, &c.AgentID, &c.ActorUserID, &c.Reason, &c.IdempotencyKey, &c.State, &c.CreatedAt, &c.UpdatedAt, &c.AcknowledgedAt, &c.ErrorCode); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Acknowledge is agent-scoped and atomic. Success updates session presence
// only after the agent reports that the exact session was terminated.
func (r *Repository) Acknowledge(ctx context.Context, agentID string, commandID uuid.UUID, outcome CommandStatus, errorCode string) error {
	if agentID == "" || commandID == uuid.Nil || (outcome != CommandSucceeded && outcome != CommandFailed) {
		return errors.New("invalid acknowledgement")
	}
	if len(errorCode) > 128 {
		return errors.New("error code too long")
	}
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var sessionID uuid.UUID
	var state CommandStatus
	err = tx.QueryRow(ctx, `SELECT network_session_id,state FROM network_disconnect_commands WHERE id=$1 AND agent_id=$2 FOR UPDATE`, commandID, agentID).Scan(&sessionID, &state)
	if err != nil {
		return err
	}
	if state == CommandPending {
		// Expire under the same row lock used by acknowledgement. A delayed
		// acknowledgement cannot turn an expired command into a success.
		tag, expireErr := tx.Exec(ctx, `UPDATE network_disconnect_commands SET state='expired',updated_at=now() WHERE id=$1 AND state='pending' AND created_at < now() - interval '2 minutes'`, commandID)
		if expireErr != nil {
			return expireErr
		}
		if tag.RowsAffected() > 0 {
			if err := tx.Commit(ctx); err != nil {
				return err
			}
			return errors.New("disconnect command expired before acknowledgement")
		}
	}
	if state == outcome {
		return tx.Commit(ctx)
	}
	if state != CommandPending {
		return errors.New("command already finalized")
	}
	_, err = tx.Exec(ctx, `UPDATE network_disconnect_commands SET state=$3,updated_at=now(),acknowledged_at=now(),error_code=NULLIF($4,'') WHERE id=$1 AND agent_id=$2`, commandID, agentID, outcome, errorCode)
	if err != nil {
		return err
	}
	if outcome == CommandSucceeded {
		// A Proxy relay can record its final counters before acknowledging the command.
		tag, updateErr := tx.Exec(ctx, `UPDATE network_sessions SET state='disconnected',disconnected_at=COALESCE(disconnected_at,now()) WHERE id=$1 AND agent_id=$2 AND (state='online' OR (mode='proxy' AND state='disconnected')) AND (mode='proxy' OR (mode='sni' AND protocol='tcp'))`, sessionID, agentID)
		if updateErr != nil {
			return updateErr
		}
		if tag.RowsAffected() != 1 {
			return errors.New("session no longer active; acknowledgement rejected")
		}
	}
	return tx.Commit(ctx)
}

// ExpirePending prevents indefinite pending commands after an agent outage.
func (r *Repository) ExpirePending(ctx context.Context, olderThan time.Time) (int64, error) {
	if olderThan.IsZero() || olderThan.After(time.Now()) {
		return 0, errors.New("invalid expiry cutoff")
	}
	tag, err := r.DB.Exec(ctx, `UPDATE network_disconnect_commands SET state='expired',updated_at=now() WHERE state='pending' AND created_at<$1`, olderThan)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// GetCommand returns a command for an authenticated administrator to inspect.
// Authorization of the caller is mandatory before invoking this method.
func (r *Repository) GetCommand(ctx context.Context, id uuid.UUID) (PersistentCommand, error) {
	if id == uuid.Nil {
		return PersistentCommand{}, errors.New("invalid command ID")
	}
	// Materialize expiry on read even when no background cleanup is running.
	if _, err := r.DB.Exec(ctx, `UPDATE network_disconnect_commands SET state='expired',updated_at=now() WHERE id=$1 AND state='pending' AND created_at < now() - interval '2 minutes'`, id); err != nil {
		return PersistentCommand{}, err
	}
	var c PersistentCommand
	err := r.DB.QueryRow(ctx, `
 SELECT id,network_session_id,agent_id,actor_user_id,reason,idempotency_key,state,created_at,updated_at,acknowledged_at,error_code
 FROM network_disconnect_commands WHERE id=$1`, id).
		Scan(&c.ID, &c.NetworkSessionID, &c.AgentID, &c.ActorUserID, &c.Reason, &c.IdempotencyKey, &c.State, &c.CreatedAt, &c.UpdatedAt, &c.AcknowledgedAt, &c.ErrorCode)
	return c, err
}
