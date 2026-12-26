# Allocating migrations across release branches

Before assigning a number, list the migration files on main, every open schema PR and the installed release artifact. Record the reserved range, owner, parent PRs and exact commit IDs in the PR description. Allocate above the highest reservation and agree the deployment order. Use six digits, one descriptive stem and matching up/down files. Never reuse a gap below an applied version. Recheck after every base or dependency update.

Treat main and installed artifacts as immutable. A SQL file can be renumbered or its digest reviewed only while unpublished. If a draft reached any environment whose data must survive, retain its original bytes and use a new higher forward migration. Do not force the ledger. Compare installed hashes and schema with the reviewed artifact before deployment. A version number cannot prove which bytes ran.

## Affinity release ledger

Factory Reset occupies 139. Finance #159 a6f48bd supplies 140–147. Crypto #161 df8a712 depends on Finance and supplies 148. Session affinity #162 uses 149. Finance #159 is now on main at b8df5e0. Compare #161 with current main before #162. Target main for the crypto release and preserve the Factory Reset README section alongside the crypto link. Re-run CI after integration. Never deploy a partial checkout.

The previous pending snapshots 8dd6df7 and e57817f were superseded before publication on main. Main b8df5e0 now freezes all files through 147. The revised 145 up protects provider reference and idempotency key. The 146 and 147 down scripts lock the affected tables before checking for records. The 148 up makes provider binding and quote terms immutable, validates complete binding and indexes transfers. Its transactional down locks tables and refuses to remove delivery history. No SQL through 139 changed.

CI compares the PR checkout to its base and composes outstanding SQL from the two dependency PRs in a temporary directory. It rejects mismatched overlapping files, duplicate numbers, orphan scripts, missing release versions and unreviewed digests. PostgreSQL then exercises the combined schema separately from the actual checkout. A dependency edit requires rerunning the dependent PR checks against the live heads before approval. Do not merge based on stale results.

Review each changed pending file using `git diff OLD NEW -- migrations`. Test empty, populated, rollback and replay databases. Compare `sha256sum migrations/FILE.sql` from the assembled release with the manifest and change only individually approved pending entries. Run `bash scripts/check-edge-release.sh` on that exact combined checkout. It is intentionally pinned to the 149 release. Later releases need their own reviewed inventories. Preserve these historical hashes. Require the CI test job in branch protection.
