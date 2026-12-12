package contentprotection

import (
	"backend/protection"
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Service struct {
	DB       *pgxpool.Pool
	Key      string
	Sources  Sources
	download func(context.Context, string, string, string) (download, error)
}

func (s *Service) Run(ctx context.Context) {
	if len(s.Sources) == 0 {
		return
	}
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		if err := s.sync(ctx); err != nil && ctx.Err() == nil {
			slog.Error("content protection synchronization failed", "stage", "transaction")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
func (s *Service) sync(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 80*time.Second)
	defer cancel()
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var locked bool
		if err := tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock(840130)").Scan(&locked); err != nil || !locked {
			return err
		}
		var gen int64
		var source, etag, modified, oldDigest, previous string
		var count int
		var priorID *int64
		err := tx.QueryRow(ctx, `SELECT generation,c.active_id,c.source,etag,modified,coalesce(a.domain_count,0),coalesce(a.sha256,''),coalesce(a.source,'')
 FROM content_protection c LEFT JOIN content_snapshots a ON a.id=c.active_id WHERE c.source<>'' AND next_check<=now()`).Scan(&gen, &priorID, &source, &etag, &modified, &count, &oldDigest, &previous)
		if err == pgx.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		fail := func(stage string) error {
			slog.Error("content protection synchronization failed", "stage", stage, "generation", gen)
			_, err := tx.Exec(ctx, `UPDATE content_protection SET failure=$1,next_check=now()+interval '15 minutes' WHERE generation=$2`, stage, gen)
			return err
		}
		endpoint, ok := s.Sources[source]
		if !ok {
			return fail("unapproved_source")
		}
		get := s.download
		if get == nil {
			get = fetch
		}
		var result download
		for attempt := 0; attempt < 2; attempt++ {
			result, err = get(ctx, endpoint, etag, modified)
			if err == nil {
				break
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
		if err != nil {
			return fail("download")
		}
		var data []byte
		var n int
		if !result.unchanged {
			data, n, err = protection.Compile(result.data)
			if err != nil {
				return fail("validation")
			}
			if count > 0 && (n*2 < count || n > count*2) {
				return fail("size_change")
			}
			etag, modified = result.etag, result.modified
		}
		var current int64
		if err = tx.QueryRow(ctx, "SELECT generation FROM content_protection FOR UPDATE").Scan(&current); err != nil || current != gen {
			return err
		}
		publish := !result.unchanged
		if result.unchanged || previous == source && protection.Digest(data) == oldDigest {
			var valid bool
			if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM content_snapshots WHERE id=(SELECT active_id FROM content_protection) AND sha256=encode(sha256(artifact),'hex'))").Scan(&valid); err != nil {
				return err
			}
			if !valid && result.unchanged {
				if _, err = tx.Exec(ctx, "UPDATE content_protection SET etag='',modified=''"); err != nil {
					return err
				}
				return fail("integrity")
			}
			publish = !valid
		}
		if publish {
			var id int64
			err = tx.QueryRow(ctx, `INSERT INTO content_snapshots(source,sha256,domain_count,artifact) VALUES($1,$2,$3,$4) RETURNING id`, source, protection.Digest(data), n, data).Scan(&id)
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE content_protection SET active_id=$1,generation=generation+1`, id)
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `DELETE FROM content_snapshots WHERE id IN (SELECT id FROM content_snapshots ORDER BY (id IS NOT DISTINCT FROM $1::bigint) DESC,id DESC OFFSET 5)`, priorID)
			if err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE content_protection SET etag=$1,modified=$2,checked_at=now(),failure='',next_check=now()+interval_minutes*interval '1 minute'`, etag, modified)
		return err
	})
}
