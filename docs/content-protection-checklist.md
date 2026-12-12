# Content protection delivery checklist

- [x] Preserve Sliding Inactivity at 130 and test migration 131 up/down/up.
- [x] Validate feed refresh, failure retention, rollback and generation checks.
- [x] Implement authenticated distribution, atomic activation, freshness and acknowledgments.
- [x] Integrate DNS restrictions, proxy session enforcement, Agent SNI and Full Route.
- [x] Add localized administration and Chromium tests.
- [x] Document Compose enrollment, canary and recovery.
- [x] Run PostgreSQL service lab, race suites, lifecycle regression and load measurements. See platform/docs/content-protection-results.md.
- [ ] Verify live provider behavior and distribution rights for the chosen feed.
- [ ] Run physical console canary before production rollout.
- [x] Complete hosted Chromium and WebKit regression.
- [ ] Obtain coordinated review and separate deployment approval.
