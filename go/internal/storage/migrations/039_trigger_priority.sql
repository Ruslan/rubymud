-- JMC trigger priority (#action {pattern} {command} {priority} {group}): lower
-- numbers are checked first, 5 is the default. Triggers are ordered by
-- priority, then by profile layer and position, so with every existing rule at
-- 5 the order does not change.
ALTER TABLE trigger_rules ADD COLUMN priority INTEGER NOT NULL DEFAULT 5;
