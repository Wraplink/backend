-- An expiry pass runs even with no routes. Invalidate the DNS snapshot only
-- for actual route changes, once per statement, including bulk reconciles.
BEGIN;
SET LOCAL lock_timeout = '5s';
DROP TRIGGER network_route_assignment_revision_change ON network_route_assignments;

CREATE FUNCTION bump_effective_route_revision() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'UPDATE' THEN
    -- Keep acknowledgement timestamps for liveness without invalidating
    -- all controllers. Compare every other field, including future columns.
    IF NOT EXISTS (
      SELECT FROM old_routes o FULL JOIN new_routes n USING (id)
      WHERE (to_jsonb(o) - 'updated_at') IS DISTINCT FROM (to_jsonb(n) - 'updated_at')
    ) THEN RETURN NULL; END IF;
  ELSIF TG_OP = 'INSERT' THEN
    IF NOT EXISTS (SELECT FROM new_routes) THEN RETURN NULL; END IF;
  ELSE
    IF NOT EXISTS (SELECT FROM old_routes) THEN RETURN NULL; END IF;
  END IF;
  UPDATE network_domain_policy_revision
    SET revision=revision+1, updated_at=now() WHERE singleton;
  RETURN NULL;
END;
$$;

CREATE TRIGGER route_revision_insert AFTER INSERT ON network_route_assignments
REFERENCING NEW TABLE AS new_routes
FOR EACH STATEMENT EXECUTE FUNCTION bump_effective_route_revision();
CREATE TRIGGER route_revision_update AFTER UPDATE ON network_route_assignments
REFERENCING OLD TABLE AS old_routes NEW TABLE AS new_routes
FOR EACH STATEMENT EXECUTE FUNCTION bump_effective_route_revision();
CREATE TRIGGER route_revision_delete AFTER DELETE ON network_route_assignments
REFERENCING OLD TABLE AS old_routes
FOR EACH STATEMENT EXECUTE FUNCTION bump_effective_route_revision();
COMMIT;
