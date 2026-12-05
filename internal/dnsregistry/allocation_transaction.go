package dnsregistry

import (
 "context"
 "fmt"

 "github.com/jackc/pgx/v5"
)

type allocationTransactionDB interface {
 Begin(context.Context) (pgx.Tx, error)
}

// mutateAllocations serializes lifecycle writers on the singleton revision
// row. The callback must use the supplied revision for all changed leases.
// Returning an error rolls back both the lease changes and revision.
func mutateAllocations(ctx context.Context, db allocationTransactionDB, mutate func(pgx.Tx, int64) error) error {
 tx, err := db.Begin(ctx)
 if err != nil {
  return fmt.Errorf("begin allocation mutation: %w", err)
 }
 defer tx.Rollback(context.Background())

 var revision int64
 err = tx.QueryRow(ctx, `
 UPDATE network_allocation_revision
 SET revision = revision + 1
 WHERE singleton
 RETURNING revision
 `).Scan(&revision)
 if err != nil {
  return fmt.Errorf("advance allocation revision: %w", err)
 }
 if err := mutate(tx, revision); err != nil {
  return err
 }
 if err := tx.Commit(ctx); err != nil {
  return fmt.Errorf("commit allocation mutation: %w", err)
 }
 return nil
}

// ExpireAllocations removes expired replicas and assignments. Policy
// reconciliation must recreate any still-required pending allocations.
func ExpireAllocations(ctx context.Context, db allocationTransactionDB) error {
 return mutateAllocations(ctx, db, func(tx pgx.Tx, revision int64) error {
  _, err := tx.Exec(ctx, `
 DELETE FROM network_allocations
 WHERE state IN ('assigned', 'active') AND expires_at <= clock_timestamp()
 `)
  return err
 })
}
