package contentprotection

import (
	"backend/internal/requestcontext"
	"backend/protection"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strconv"

	"github.com/jackc/pgx/v5"
)

func unavailable(w http.ResponseWriter) { http.Error(w, "content protection unavailable", 503) }
func respond(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func (s *Service) Node(w http.ResponseWriter, r *http.Request) {
	if s.Key == "" || subtle.ConstantTimeCompare([]byte(s.Key), []byte(r.Header.Get("X-Network-Control-Key"))) != 1 {
		http.Error(w, "unauthorized", 401)
		return
	}
	if r.URL.Query().Has("artifact") {
		id, err := strconv.ParseInt(r.URL.Query().Get("artifact"), 10, 64)
		if err != nil || id < 1 {
			http.Error(w, "invalid snapshot", 400)
			return
		}
		var b []byte
		var hash string
		err = s.DB.QueryRow(r.Context(), `SELECT artifact,sha256 FROM content_snapshots WHERE id=$1 AND id=(SELECT active_id FROM content_protection)`, id).Scan(&b, &hash)
		if err != nil || protection.Digest(b) != hash {
			unavailable(w)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(b)
		return
	}
	var raw json.RawMessage
	err := s.DB.QueryRow(r.Context(), `SELECT json_build_object('schema',1,'generation',generation,'settings',settings,'artifact',active_id,'sha256',a.sha256,'checked_at',checked_at)
 FROM content_protection c LEFT JOIN content_snapshots a ON a.id=c.active_id`).Scan(&raw)
	if err != nil {
		unavailable(w)
		return
	}
	respond(w, raw)
}

func (s *Service) Status(w http.ResponseWriter, r *http.Request) {
	ids := []string{}
	for id := range s.Sources {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var raw json.RawMessage
	err := s.DB.QueryRow(r.Context(), `SELECT json_build_object('generation',generation,'settings',settings,'source',source,'interval_minutes',interval_minutes,
 'checked_at',checked_at,'next_check',next_check,'failure',failure,'active_id',active_id,'approved_sources',$1::text[], 'social_catalog',$2::jsonb,
 'nodes',coalesce((SELECT json_agg(json_build_object('kind',n.kind,'id',n.node_id,'generation',n.generation,'seen_at',n.seen_at,'blocked',n.blocked,'social',n.social,'mapped',n.mapped,'ready',n.ready AND n.generation=content_protection.generation AND n.seen_at>now()-interval '2 minutes') ORDER BY n.kind,n.node_id) FROM content_node_status n),'[]'),
 'snapshots',coalesce((SELECT json_agg(x ORDER BY id DESC) FROM (SELECT id,source,sha256,domain_count,created_at FROM content_snapshots)x),'[]')) FROM content_protection`, ids, protection.SocialCatalog()).Scan(&raw)
	if err != nil {
		unavailable(w)
		return
	}
	respond(w, raw)
}

type change struct {
	Generation int64                `json:"generation"`
	Settings   *protection.Settings `json:"settings,omitempty"`
	Source     string               `json:"source,omitempty"`
	Interval   int                  `json:"interval_minutes,omitempty"`
	Snapshot   int64                `json:"snapshot,omitempty"`
}

var conflict = errors.New("stale generation")

func (s *Service) Change(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		actor, ok := requestcontext.UserID(ctx)
		if !ok {
			http.Error(w, "unauthorized", 401)
			return
		}
		var c change
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
		dec.DisallowUnknownFields()
		if dec.Decode(&c) != nil || dec.Decode(new(any)) != io.EOF || c.Generation <= 0 {
			http.Error(w, "invalid request", 400)
			return
		}
		err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			var gen int64
			var source string
			var active *int64
			if e := tx.QueryRow(ctx, "SELECT generation,source,active_id FROM content_protection FOR UPDATE").Scan(&gen, &source, &active); e != nil {
				return e
			}
			if gen != c.Generation {
				return conflict
			}
			var err error
			switch action {
			case "settings":
				if c.Settings == nil || c.Snapshot != 0 || c.Interval != 0 || c.Source != "" {
					return protection.ErrInvalid
				}
				var index *protection.Index
				if c.Settings.Enabled {
					for _, m := range c.Settings.Modes {
						if m.Adult {
							if active == nil {
								return protection.ErrInvalid
							}
							var b []byte
							var hash string
							if err = tx.QueryRow(ctx, "SELECT artifact,sha256 FROM content_snapshots WHERE id=$1", *active).Scan(&b, &hash); err != nil {
								return err
							}
							index, err = protection.Load(b, hash)
							if err != nil {
								return err
							}
							break
						}
					}
				}
				if _, err = protection.Build(gen, *c.Settings, index); err != nil {
					return err
				}
				_, err = tx.Exec(ctx, "UPDATE content_protection SET settings=$1", c.Settings)
			case "source":
				if _, ok := s.Sources[c.Source]; c.Source != "" && !ok {
					return protection.ErrInvalid
				}
				if c.Interval < 60 || c.Interval > 10080 || c.Settings != nil || c.Snapshot != 0 {
					return protection.ErrInvalid
				}
				_, err = tx.Exec(ctx, `UPDATE content_protection SET source=$1, interval_minutes=$2,etag='',modified='',next_check=now(),failure=''`, c.Source, c.Interval)
			case "sync":
				if source == "" || s.Sources[source] == "" || c.Settings != nil || c.Snapshot != 0 || c.Source != "" || c.Interval != 0 {
					return protection.ErrInvalid
				}
				_, err = tx.Exec(ctx, "UPDATE content_protection SET next_check=now()")
			case "rollback":
				if c.Snapshot < 1 || c.Settings != nil || c.Source != "" || c.Interval != 0 {
					return protection.ErrInvalid
				}
				// Pause automatic refresh so it cannot immediately undo a rollback.
				tag, e := tx.Exec(ctx, `UPDATE content_protection SET active_id=$1,source='',etag='',modified='',checked_at=a.created_at,failure='' FROM content_snapshots a WHERE a.id=$1 AND a.sha256=encode(sha256(a.artifact),'hex')`, c.Snapshot)
				if e != nil {
					return e
				}
				if tag.RowsAffected() != 1 {
					return protection.ErrInvalid
				}
			default:
				return protection.ErrInvalid
			}
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, "UPDATE content_protection SET generation=generation+1")
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, "INSERT INTO content_audit(actor,action,generation,details) VALUES($1,$2,$3,$4)", actor, action, gen+1, c)
			return err
		})
		switch err {
		case nil:
			respond(w, map[string]int64{"generation": c.Generation + 1})
		case conflict:
			http.Error(w, "reload settings", 409)
		case protection.ErrInvalid:
			http.Error(w, "invalid content configuration", 400)
		default:
			unavailable(w)
		}
	}
}

func (s *Service) Ack(w http.ResponseWriter, r *http.Request) {
	if s.Key == "" || subtle.ConstantTimeCompare([]byte(s.Key), []byte(r.Header.Get("X-Network-Control-Key"))) != 1 {
		http.Error(w, "unauthorized", 401)
		return
	}
	var a protection.Ack
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	d.DisallowUnknownFields()
	if d.Decode(&a) != nil || d.Decode(new(any)) != io.EOF || !a.Valid() {
		http.Error(w, "invalid acknowledgment", 400)
		return
	}
	if a.Social == nil {
		a.Social = map[string]int64{}
	}
	tag, err := s.DB.Exec(r.Context(), `INSERT INTO content_node_status(kind,node_id,generation,digest,blocked,mapped,ready,social)
 SELECT $1,$2,c.generation,coalesce(a.sha256,''),$5,$6,$7,$8 FROM content_protection c LEFT JOIN content_snapshots a ON a.id=c.active_id
 WHERE c.generation=$3 AND coalesce(a.sha256,'')=$4
 ON CONFLICT(kind,node_id) DO UPDATE SET generation=excluded.generation,digest=excluded.digest,blocked=excluded.blocked,mapped=excluded.mapped,social=excluded.social,ready=excluded.ready,seen_at=now()
 WHERE content_node_status.generation<=excluded.generation`, a.Kind, a.ID, a.Generation, a.Digest, a.Blocked, a.Mapped, a.Ready, a.Social)
	if err != nil {
		unavailable(w)
		return
	}
	if tag.RowsAffected() != 1 {
		http.Error(w, "stale generation", 409)
		return
	}
	w.WriteHeader(204)
}
