import type { PatternSyntax } from './types';

// JMC's default #action priority; lower numbers are checked first.
export const DEFAULT_TRIGGER_PRIORITY = 5;

// The syntax a stored rule was written in. A rule from a server older than
// pattern syntaxes has none and is a regexp; it is never guessed from the text.
export function syntaxOf(rule: { pattern_syntax?: PatternSyntax | string }): PatternSyntax {
  return rule.pattern_syntax === 'pattern' ? 'pattern' : 'regex';
}

export function priorityOf(rule: { priority?: number | null }): number {
  const value = Number(rule.priority);
  return rule.priority === undefined || rule.priority === null || !Number.isFinite(value) ? DEFAULT_TRIGGER_PRIORITY : value;
}

// A copy of a stored rule for the inline editor, with its syntax made explicit
// so the editor shows the mode the rule was written in.
export function withExplicitSyntax<T extends { pattern_syntax?: PatternSyntax }>(rule: T): T {
  return { ...rule, pattern_syntax: syntaxOf(rule) };
}
