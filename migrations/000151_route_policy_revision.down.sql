BEGIN;
SET LOCAL lock_timeout = '5s';
DROP TRIGGER route_revision_insert ON network_route_assignments;
DROP TRIGGER route_revision_update ON network_route_assignments;
DROP TRIGGER route_revision_delete ON network_route_assignments;
DROP FUNCTION bump_effective_route_revision();
CREATE TRIGGER network_route_assignment_revision_change
AFTER INSERT OR UPDATE OR DELETE ON network_route_assignments
FOR EACH STATEMENT EXECUTE FUNCTION bump_network_domain_policy_revision();
COMMIT;
