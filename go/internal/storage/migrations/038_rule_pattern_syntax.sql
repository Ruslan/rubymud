-- Pattern rules gain an authoring syntax: 'regex' (a Go regexp template, the
-- only syntax until now) or 'pattern' (the simple %1 syntax, translated to a
-- regexp when the VM compiles its matchers). Every existing rule was written
-- as a regexp, so it is marked 'regex' and matches exactly as before; the
-- pattern text itself is untouched.
ALTER TABLE trigger_rules ADD COLUMN pattern_syntax TEXT NOT NULL DEFAULT 'regex' CHECK (pattern_syntax IN ('regex', 'pattern'));
ALTER TABLE highlight_rules ADD COLUMN pattern_syntax TEXT NOT NULL DEFAULT 'regex' CHECK (pattern_syntax IN ('regex', 'pattern'));
ALTER TABLE substitute_rules ADD COLUMN pattern_syntax TEXT NOT NULL DEFAULT 'regex' CHECK (pattern_syntax IN ('regex', 'pattern'));
