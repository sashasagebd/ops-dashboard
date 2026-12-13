-- Containers the platform didn't create but the owner labelled ops.control
-- (game servers) can be started, stopped and restarted from the dashboard
-- (internal/control). Each action is recorded alongside the reconciler's
-- events, about no app (app_id NULL), so the dashboard's event list shows
-- who-did-what for those containers too.
ALTER TABLE reconciler_events DROP CONSTRAINT reconciler_events_kind_check;
ALTER TABLE reconciler_events ADD CONSTRAINT reconciler_events_kind_check CHECK (kind IN (
    'restarted', 'recreated', 'crash_looping', 'removed_orphan',
    'routes_reapplied', 'fix_failed', 'database_created',
    'container_started',      -- a labelled container started from the dashboard
    'container_stopped',      -- ... stopped from the dashboard
    'container_restarted',    -- ... restarted from the dashboard
    'container_action_failed' -- one of the above, tried and failed
));
