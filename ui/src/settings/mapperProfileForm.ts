import type {
  MapperBlockStop,
  MapperExitsRule,
  MapperHeaderRule,
  MapperProfile,
  MapperSpec,
  MapperStripMode,
} from './types';
import { settingsMapperI18n, type SettingsMapperI18n } from './mapperI18n';

// ---------------------------------------------------------------------------
// Room-format ("mapper profile") form model.
//
// The settings editor is STRUCTURED, not a JSON textarea, so it needs a flat
// form shape that maps onto the nested ProfileSpec. Two conversions live here
// and nowhere else, because they are the only non-obvious part of the section
// and the only part worth unit-testing:
//
//   specToForm — nested spec  -> flat form, filling defaults for fields the
//                spec legitimately omits (Go marshals min_run/width/column_run
//                with omitempty), so switching an enum in the UI never lands on
//                a 0 the backend would reject.
//   formToSpec — flat form -> nested spec, emitting ONLY the fields the chosen
//                enum actually uses. That mirrors Go's omitempty output, so a
//                profile saved from this form and read back produces the same
//                form again instead of drifting.
//
// VALIDATION IS NOT HERE. The backend (mapper.Compile, via
// POST /api/mapper-profiles/validate) is the single source of validation truth;
// reimplementing any of its rules in TS is how the two silently diverge. This
// module only shapes data.
// ---------------------------------------------------------------------------

export interface MapperProfileForm {
  name: string;
  // exits
  guard: string;
  pattern: string;
  none_token: string;
  known_tokens: boolean;
  exits_alt: MapperExitsRule[];
  // block
  stop_blank: boolean;
  stop_prompt: boolean;
  stop_max_lines: boolean;
  max_lines: number;
  prompt: string;
  // description end inside the block: 0 = off; SGR lists separated by spaces
  desc_blank_run: number;
  content_sgr: string;
  // body lines left out of the description: regexes one per line; asides
  ignore_lines: string;
  paren_asides: boolean;
  // left-column strip
  strip_mode: MapperStripMode;
  glyphs: string;
  min_run: number;
  width: number;
  // header
  header_rule: MapperHeaderRule;
  column_run: number;
  ansi_start: string;
  ansi_line_start: boolean;
  // lines that are never the room name, regexes one per line
  header_skip: string;
  // how a route opens a door on this mud
  door_open: string;
  scan_command: string;
  scan_prefix_n: string;
  scan_prefix_e: string;
  scan_prefix_s: string;
  scan_prefix_w: string;
  scan_prefix_u: string;
  scan_prefix_d: string;
  scan_prefix_ne: string;
  scan_prefix_nw: string;
  scan_prefix_se: string;
  scan_prefix_sw: string;
  scan_near_n: string;
  scan_near_e: string;
  scan_near_s: string;
  scan_near_w: string;
  scan_near_u: string;
  scan_near_d: string;
  scan_near_ne: string;
  scan_near_nw: string;
  scan_near_se: string;
  scan_near_sw: string;
  // Optional regex with one group (the distance); only distance 1 is a hint.
  scan_distance_pattern: string;
  // Optional regex with one group: the hint text kept from a matched line.
  scan_hint_pattern: string;
  // One pattern per line; empty = absent.
  scan_hint_ignore: string;
  // Exact visibility-loss markers, one server line per textarea line.
  obscured_lines: string;
  // Look commands, one whole command per textarea line.
  look_commands: string;
  // Movement commands per direction, words separated by spaces; the first is
  // what a route sends. All six empty = the field is absent (default words).
  move_n: string;
  move_e: string;
  move_s: string;
  move_w: string;
  move_u: string;
  move_d: string;
  // Optional diagonal steps; an empty one is omitted (this mud has no such step).
  move_ne: string;
  move_nw: string;
  move_se: string;
  move_sw: string;
  // Movement-refusal regexes, one per textarea line.
  refusals: string;
  // True while the profile still has NO refusals field (stored before it
  // existed): the backend then applies its legacy rule, and formToSpec must keep
  // the key absent rather than turning it into an empty list, which would
  // silently switch refusal detection off on the next save.
  refusals_legacy: boolean;
  // kxwt (Alter Aeon's out-of-band protocol); all off = the field is absent.
  kxwt_enabled: boolean;
  kxwt_auto_enable: boolean;
  kxwt_enable_command: string;
  // Teleport command words separated by spaces.
  kxwt_teleport_commands: string;
}

// LEGACY_REFUSAL_PATTERNS are the regex equivalents of the backend's legacy
// refusal rule (mapper.legacyRefusalPhrases: a case-insensitive substring match).
// They exist only to pre-fill the editor when a user converts a legacy profile
// to an explicit list, so the conversion changes nothing about what is matched.
// Keep in sync with TestLegacyRefusalRegexEquivalents in Go.
export const LEGACY_REFUSAL_PATTERNS = ['(?i)не можете идти', '(?i)дверь закрыта', '(?i)ворота закрыты'];

// Fallbacks for fields a spec may omit. They are the builtin's values, so a form
// opened on a partial spec starts from something that compiles rather than from
// zeros the backend rejects.
const DEFAULT_GLYPHS = '[]*^v.|_- ';
const DEFAULT_MAX_LINES = 32;
const DEFAULT_MIN_RUN = 2;
const DEFAULT_WIDTH = 12;
const DEFAULT_COLUMN_RUN = 2;

// Keep the settings UI aligned with mapper.maxExitsAlternatives. The backend is
// still authoritative; this prevents a user from building a form it will reject.
export const maxMapperExitsAlternatives = 8;

// Canonical stop order. Go preserves the order it is given, so emitting a stable
// one keeps a saved spec byte-comparable with the same profile saved twice.
const STOP_ORDER: MapperBlockStop[] = ['blank', 'prompt', 'max_lines'];

export function emptyMapperProfileForm(): MapperProfileForm {
  return {
    name: '',
    guard: '',
    pattern: '',
    none_token: 'none',
    known_tokens: false,
    exits_alt: [],
    stop_blank: true,
    stop_prompt: false,
    stop_max_lines: true,
    max_lines: DEFAULT_MAX_LINES,
    prompt: '',
    desc_blank_run: 0,
    content_sgr: '',
    ignore_lines: '',
    paren_asides: false,
    strip_mode: 'greedy',
    glyphs: DEFAULT_GLYPHS,
    min_run: DEFAULT_MIN_RUN,
    width: DEFAULT_WIDTH,
    header_rule: 'last_before_stripped',
    column_run: DEFAULT_COLUMN_RUN,
    ansi_start: '',
    ansi_line_start: false,
    header_skip: '',
    // Empty by default, on purpose: a new format describes no door verb until its
    // author says otherwise, and that is the answer that is never wrong.
    door_open: '',
    scan_command: '',
    scan_prefix_n: '',
    scan_prefix_e: '',
    scan_prefix_s: '',
    scan_prefix_w: '',
    scan_prefix_u: '',
    scan_prefix_d: '',
    scan_prefix_ne: '',
    scan_prefix_nw: '',
    scan_prefix_se: '',
    scan_prefix_sw: '',
    scan_near_n: '',
    scan_near_e: '',
    scan_near_s: '',
    scan_near_w: '',
    scan_near_u: '',
    scan_near_d: '',
    scan_near_ne: '',
    scan_near_nw: '',
    scan_near_se: '',
    scan_near_sw: '',
    scan_distance_pattern: '',
    scan_hint_pattern: '',
    scan_hint_ignore: '',
    obscured_lines: '',
    look_commands: '',
    move_n: '',
    move_e: '',
    move_s: '',
    move_w: '',
    move_u: '',
    move_d: '',
    move_ne: '',
    move_nw: '',
    move_se: '',
    move_sw: '',
    // A new format states its own list; empty means it recognizes no refusals.
    refusals: '',
    refusals_legacy: false,
    kxwt_enabled: false,
    kxwt_auto_enable: false,
    kxwt_enable_command: '',
    kxwt_teleport_commands: '',
  };
}

function num(value: unknown, fallback: number): number {
  const n = Number(value);
  return Number.isFinite(n) && n > 0 ? n : fallback;
}

export function specToForm(spec: MapperSpec | undefined, name = ''): MapperProfileForm {
  const form = emptyMapperProfileForm();
  if (!spec) return { ...form, name };
  const stops = spec.block?.stops || [];
  const scanPrefixes = new Map((spec.scan?.directions ?? []).map((rule) => [rule.dir, rule.prefix]));
  const scanNear = new Map((spec.scan?.near_directions ?? []).map((rule) => [rule.dir, rule.prefix]));
  return {
    name: name || spec.name || '',
    guard: spec.exits?.guard ?? '',
    pattern: spec.exits?.pattern ?? '',
    none_token: spec.exits?.none_token ?? 'none',
    known_tokens: spec.exits?.known_tokens === true,
    exits_alt: (spec.exits?.alt ?? []).map((rule) => ({ ...rule })),
    stop_blank: stops.includes('blank'),
    stop_prompt: stops.includes('prompt'),
    stop_max_lines: stops.includes('max_lines'),
    max_lines: num(spec.block?.max_lines, DEFAULT_MAX_LINES),
    prompt: spec.prompt ?? '',
    desc_blank_run: Number(spec.block?.desc_blank_run) || 0,
    content_sgr: (spec.block?.content_sgr ?? []).join(' '),
    ignore_lines: (spec.block?.ignore_lines ?? []).join('\n'),
    paren_asides: spec.block?.paren_asides === true,
    strip_mode: spec.strip?.mode ?? 'greedy',
    glyphs: spec.strip?.glyphs ?? DEFAULT_GLYPHS,
    min_run: num(spec.strip?.min_run, DEFAULT_MIN_RUN),
    width: num(spec.strip?.width, DEFAULT_WIDTH),
    header_rule: spec.header?.rule ?? 'last_before_stripped',
    column_run: num(spec.header?.column_run, DEFAULT_COLUMN_RUN),
    ansi_start: spec.header?.ansi_start ?? '',
    ansi_line_start: spec.header?.ansi_line_start === true,
    header_skip: (spec.header?.skip ?? []).join('\n'),
    door_open: spec.door_open ?? '',
    scan_command: spec.scan?.command ?? '',
    scan_prefix_n: scanPrefixes.get('N') ?? '',
    scan_prefix_e: scanPrefixes.get('E') ?? '',
    scan_prefix_s: scanPrefixes.get('S') ?? '',
    scan_prefix_w: scanPrefixes.get('W') ?? '',
    scan_prefix_u: scanPrefixes.get('U') ?? '',
    scan_prefix_d: scanPrefixes.get('D') ?? '',
    scan_prefix_ne: scanPrefixes.get('NE') ?? '',
    scan_prefix_nw: scanPrefixes.get('NW') ?? '',
    scan_prefix_se: scanPrefixes.get('SE') ?? '',
    scan_prefix_sw: scanPrefixes.get('SW') ?? '',
    scan_near_n: scanNear.get('N') ?? '',
    scan_near_e: scanNear.get('E') ?? '',
    scan_near_s: scanNear.get('S') ?? '',
    scan_near_w: scanNear.get('W') ?? '',
    scan_near_u: scanNear.get('U') ?? '',
    scan_near_d: scanNear.get('D') ?? '',
    scan_near_ne: scanNear.get('NE') ?? '',
    scan_near_nw: scanNear.get('NW') ?? '',
    scan_near_se: scanNear.get('SE') ?? '',
    scan_near_sw: scanNear.get('SW') ?? '',
    scan_distance_pattern: spec.scan?.distance_pattern ?? '',
    scan_hint_pattern: spec.scan?.hint_pattern ?? '',
    scan_hint_ignore: (spec.scan?.hint_ignore ?? []).join('\n'),
    obscured_lines: (spec.obscured_lines ?? []).join('\n'),
    look_commands: (spec.look_commands ?? []).join('\n'),
    move_n: (spec.move_commands?.N ?? []).join(' '),
    move_e: (spec.move_commands?.E ?? []).join(' '),
    move_s: (spec.move_commands?.S ?? []).join(' '),
    move_w: (spec.move_commands?.W ?? []).join(' '),
    move_u: (spec.move_commands?.U ?? []).join(' '),
    move_d: (spec.move_commands?.D ?? []).join(' '),
    move_ne: (spec.move_commands?.NE ?? []).join(' '),
    move_nw: (spec.move_commands?.NW ?? []).join(' '),
    move_se: (spec.move_commands?.SE ?? []).join(' '),
    move_sw: (spec.move_commands?.SW ?? []).join(' '),
    refusals: (spec.refusals ?? []).join('\n'),
    // `null` is read as absent by the backend too.
    refusals_legacy: spec.refusals == null,
    kxwt_enabled: spec.kxwt?.enabled === true,
    kxwt_auto_enable: spec.kxwt?.auto_enable === true,
    kxwt_enable_command: spec.kxwt?.enable_command ?? '',
    kxwt_teleport_commands: (spec.kxwt?.teleport_commands ?? []).join(' '),
  };
}

export function formToSpec(form: MapperProfileForm): MapperSpec {
  const stops = STOP_ORDER.filter((s) =>
    s === 'blank' ? form.stop_blank : s === 'prompt' ? form.stop_prompt : form.stop_max_lines,
  );

  // Emit only the length field the chosen mode uses (min_run has no width and
  // vice versa), but ALWAYS emit glyphs. Glyphs are not a strip-only field: the
  // last_before_stripped header rule locates the room name through them in every
  // strip mode, so blanking them under fixed_width compiles fine and then makes
  // every room name the movement preamble above it. It is also lossy — opening a
  // fixed_width profile that carries glyphs and saving it would erase them.
  const strip: MapperSpec['strip'] =
    form.strip_mode === 'fixed_width'
      ? { mode: 'fixed_width', glyphs: form.glyphs, width: Number(form.width) }
      : form.strip_mode === 'min_run'
        ? { mode: 'min_run', glyphs: form.glyphs, min_run: Number(form.min_run) }
        : { mode: 'greedy', glyphs: form.glyphs };

  const header: MapperSpec['header'] = form.header_rule === 'first'
    ? { rule: 'first' }
    : form.header_rule === 'ansi_delimited'
      ? (form.ansi_line_start
        ? { rule: 'ansi_delimited', ansi_start: form.ansi_start, ansi_line_start: true }
        : { rule: 'ansi_delimited', ansi_start: form.ansi_start })
      : { rule: 'last_before_stripped', column_run: Number(form.column_run) };

  const spec: MapperSpec = {
    name: form.name.trim(),
    exits: {
      guard: form.guard,
      pattern: form.pattern,
      none_token: form.none_token,
      ...(form.known_tokens ? { known_tokens: true } : {}),
    },
    block: { stops, max_lines: Number(form.max_lines) },
    strip,
    header,
  };
  // Description end: omitempty, like Go. A non-integer run is sent as typed so
  // the backend names the problem instead of the form hiding it.
  if (Number(form.desc_blank_run) !== 0 && String(form.desc_blank_run).trim() !== '') {
    spec.block.desc_blank_run = Number(form.desc_blank_run);
  }
  const contentSGR = form.content_sgr.split(/[\s,]+/).filter((sgr) => sgr !== '');
  if (contentSGR.length > 0) spec.block.content_sgr = contentSGR;
  const lines = (text: string) => text.split(/\r?\n/).map((line) => line.trim()).filter((line) => line !== '');
  const ignoreLines = lines(form.ignore_lines);
  if (ignoreLines.length > 0) spec.block.ignore_lines = ignoreLines;
  if (form.paren_asides) spec.block.paren_asides = true;
  const headerSkip = lines(form.header_skip);
  if (headerSkip.length > 0) spec.header.skip = headerSkip;
  if (form.exits_alt.length > 0) {
    spec.exits.alt = form.exits_alt.map((rule) => ({ ...rule }));
  }
  // The prompt is only meaningful when set; an empty one is omitted so the
  // stored spec matches Go's `omitempty` shape.
  if (form.prompt) spec.prompt = form.prompt;
  // Same omitempty shape as the prompt, and the same reason: an empty door command
  // is not "open with nothing", it is "this format does not describe doors", which
  // is what every format but RMUD's says.
  if (form.door_open) spec.door_open = form.door_open;
  const scanDirections = [
    ['N', form.scan_prefix_n], ['E', form.scan_prefix_e], ['S', form.scan_prefix_s],
    ['W', form.scan_prefix_w], ['U', form.scan_prefix_u], ['D', form.scan_prefix_d],
    ['NE', form.scan_prefix_ne], ['NW', form.scan_prefix_nw], ['SE', form.scan_prefix_se], ['SW', form.scan_prefix_sw],
  ] as const;
  const scanNear = [
    ['N', form.scan_near_n], ['E', form.scan_near_e], ['S', form.scan_near_s],
    ['W', form.scan_near_w], ['U', form.scan_near_u], ['D', form.scan_near_d],
    ['NE', form.scan_near_ne], ['NW', form.scan_near_nw], ['SE', form.scan_near_se], ['SW', form.scan_near_sw],
  ] as const;
  if (form.scan_command || scanDirections.some(([, prefix]) => prefix) || scanNear.some(([, prefix]) => prefix) || form.scan_distance_pattern || form.scan_hint_pattern) {
    spec.scan = {
      command: form.scan_command,
      directions: scanDirections
        .filter(([, prefix]) => prefix !== '')
        .map(([dir, prefix]) => ({ dir, prefix })),
    };
    if (form.scan_distance_pattern) spec.scan.distance_pattern = form.scan_distance_pattern;
    const near = scanNear.filter(([, prefix]) => prefix !== '').map(([dir, prefix]) => ({ dir, prefix }));
    if (near.length > 0) spec.scan.near_directions = near;
    if (form.scan_hint_pattern) spec.scan.hint_pattern = form.scan_hint_pattern;
    const hintIgnore = lines(form.scan_hint_ignore);
    if (hintIgnore.length > 0) spec.scan.hint_ignore = hintIgnore;
  }
  const obscuredLines = form.obscured_lines
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter((line) => line !== '');
  if (obscuredLines.length > 0) spec.obscured_lines = obscuredLines;
  const lookCommands = form.look_commands
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter((line) => line !== '');
  if (lookCommands.length > 0) spec.look_commands = lookCommands;
  // Movement commands: all six blank leaves the field absent (the default
  // vocabulary). Otherwise every direction is sent, an empty one as [], so the
  // backend names the direction that still needs a word instead of the form
  // silently dropping it.
  const moveDirections = [
    ['N', form.move_n], ['E', form.move_e], ['S', form.move_s],
    ['W', form.move_w], ['U', form.move_u], ['D', form.move_d],
  ] as const;
  const words = (text: string) => text.split(/[\s,]+/).filter((word) => word !== '');
  const moveWords = moveDirections.map(([dir, text]) => [dir, words(text)] as const);
  // Diagonals are optional on the backend: only a filled one is sent.
  const diagonalWords = ([['NE', form.move_ne], ['NW', form.move_nw], ['SE', form.move_se], ['SW', form.move_sw]] as const)
    .map(([dir, text]) => [dir, words(text)] as const)
    .filter(([, list]) => list.length > 0);
  if (moveWords.some(([, list]) => list.length > 0) || diagonalWords.length > 0) {
    spec.move_commands = Object.fromEntries([...moveWords, ...diagonalWords]);
  }
  // NOT omitempty: an explicit [] means "no refusals", while an absent key means
  // "legacy rule" — so the key is emitted for every non-legacy form, even empty.
  // Lines are trimmed; the backend rejects edge whitespace in a pattern, and a
  // significant edge space is written as \s or [ ].
  // kxwt: omitempty like Go, but a disabled block with other fields set is
  // kept so turning it off does not lose what was typed.
  const teleports = words(form.kxwt_teleport_commands);
  if (form.kxwt_enabled || form.kxwt_auto_enable || form.kxwt_enable_command.trim() !== '' || teleports.length > 0) {
    spec.kxwt = { enabled: form.kxwt_enabled };
    if (form.kxwt_auto_enable) spec.kxwt.auto_enable = true;
    if (form.kxwt_enable_command.trim() !== '') spec.kxwt.enable_command = form.kxwt_enable_command.trim();
    if (teleports.length > 0) spec.kxwt.teleport_commands = teleports;
  }
  if (!form.refusals_legacy) {
    spec.refusals = form.refusals
      .split(/\r?\n/)
      .map((line) => line.trim())
      .filter((line) => line !== '');
  }
  return spec;
}

// convertLegacyRefusals turns a legacy profile's implicit refusal rule into an
// explicit, editable list that matches exactly what the legacy rule matched.
export function convertLegacyRefusals(form: MapperProfileForm): MapperProfileForm {
  if (!form.refusals_legacy) return form;
  return { ...form, refusals_legacy: false, refusals: LEGACY_REFUSAL_PATTERNS.join('\n') };
}

// copyOfMapperProfile pre-fills the editor from an existing profile — the
// "Make a copy" action, and the ONLY way to base a profile on a declarative
// builtin (which has no row to edit). The name is suffixed so the create call
// cannot collide with the source's UNIQUE name.
//
// A contributed Go detector has NO spec, so there is nothing to copy. The caller
// is expected to have hidden the action (mapperProfileEditable), but this
// degrades to an empty form rather than throwing if it did not: a TypeError here
// would blank the whole settings pane.
export function copyOfMapperProfile(profile: MapperProfile): MapperProfileForm {
  if (!profile.spec) return emptyMapperProfileForm();
  // The suffix is not cosmetic: `name` is UNIQUE, so a copy that kept the source
  // name would fail on save. Hyphenated (`rmud-copy`) rather than spaced so the
  // prefilled value is a plausible final name and Add succeeds on the first
  // click, instead of greeting the user with a validation error.
  return specToForm(profile.spec, `${profile.name}-copy`);
}

// mapperProfileLabel is what the per-session selector and the list show.
//
// Each entry has both a KEY (`name`, stable, what the reference
// stores) and a human TITLE. The label leads with the title when there is one,
// because "Diku-family (English) — starter" tells a user what they are choosing
// and "diku-en" does not. The key is not lost: the Room Formats table has a
// Reference column and the session selector appends the reference to each option,
// so a warning quoting "builtin:diku-en" is traceable back to a row.
export function mapperProfileLabel(profile: MapperProfile, i18n: SettingsMapperI18n = settingsMapperI18n): string {
  const label = profile.title && profile.title !== profile.name ? profile.title : profile.name;
  return profile.builtin ? `${label} ${i18n.t('builtinSuffix')}` : label;
}

export function mapperProvenanceLabel(profile: MapperProfile, i18n: SettingsMapperI18n = settingsMapperI18n): string {
  switch (profile.provenance) {
    case 'Verified': return i18n.t('verifiedLabel');
    case 'Starter': return i18n.t('starterLabel');
    case 'Contributed': return i18n.t('contributedLabel');
    case 'User': return i18n.t('userLabel');
    default: return profile.provenance ?? '';
  }
}

// mapperProvenanceNote is the one-line honesty label next to a format's name.
// These strings are the UI half of mapper.Provenance and must keep saying what
// the Go constants say — a user picking a format needs to know whether anyone
// has ever run it against a real server.
export function mapperProvenanceNote(profile: MapperProfile, i18n: SettingsMapperI18n = settingsMapperI18n): string {
  switch (profile.provenance) {
    case 'Verified':
      return `${mapperProvenanceLabel(profile, i18n)} — ${i18n.t('verifiedNote')}`;
    case 'Starter':
      return `${mapperProvenanceLabel(profile, i18n)} — ${i18n.t('starterNote')}`;
    case 'Contributed':
      return `${mapperProvenanceLabel(profile, i18n)} — ${i18n.t('contributedNote')}`;
    case 'User':
      return i18n.t('userNote');
    default:
      return '';
  }
}
