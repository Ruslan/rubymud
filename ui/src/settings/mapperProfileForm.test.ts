import { describe, expect, it } from 'vitest';

import {
  LEGACY_REFUSAL_PATTERNS,
  convertLegacyRefusals,
  copyOfMapperProfile,
  emptyMapperProfileForm,
  formToSpec,
  mapperProfileLabel,
  mapperProvenanceNote,
  specToForm,
} from './mapperProfileForm';
import { mapperProfileEditable, mapperProfileRef } from './types';
import type { MapperProfile, MapperSpec } from './types';

// The builtin RMUD spec exactly as GET /api/mapper-profiles returns it.
const rmudSpec: MapperSpec = {
  name: 'rmud',
  exits: { guard: '[ Exits:', pattern: '^\\[ Exits:\\s*(.*?)\\s*\\]$', none_token: 'none' },
  block: { stops: ['blank', 'max_lines'], max_lines: 32 },
  strip: { mode: 'greedy', glyphs: '[]*^v.|_- ' },
  header: { rule: 'last_before_stripped', column_run: 2 },
  obscured_lines: ['Здесь кромешная тьма.'],
  refusals: ['^(?:Увы, )?Вы не можете идти', '^\\S+ закрыт[аоы]?\\.$'],
};

// Every shape the editor has to survive a load-then-save on. Testing only the
// builtin is what let the fixed_width glyph-blanking bug through: the builtin is
// greedy, so it never exercised the branch that dropped the field.
const roundTripCases: Array<{ name: string; spec: MapperSpec }> = [
  { name: 'builtin (greedy, last_before_stripped)', spec: rmudSpec },
  {
    name: 'fixed_width with glyphs + last_before_stripped',
    spec: {
      name: 'fw-header',
      exits: { guard: 'Obvious exits:', pattern: '^Obvious exits:\\s*(.*?)\\s*\\.?$', none_token: 'None' },
      block: { stops: ['blank', 'max_lines'], max_lines: 16 },
      strip: { mode: 'fixed_width', glyphs: '[]*^v.|_- ', width: 12 },
      header: { rule: 'last_before_stripped', column_run: 2 },
    },
  },
  {
    name: 'min_run + header:first + prompt stop',
    spec: {
      name: 'english',
      exits: {
        guard: 'Obvious exits:',
        pattern: '^Obvious exits:\\s*(.*?)\\s*\\.?$',
        none_token: 'None',
        alt: [
          { guard: 'Ways:', pattern: '^Ways:\\s*(.*?)\\s*$' },
          { guard: 'No exits', pattern: '^No exits()$' },
        ],
      },
      block: { stops: ['blank', 'prompt', 'max_lines'], max_lines: 16 },
      prompt: '^<\\d+hp \\d+m>$',
      strip: { mode: 'min_run', glyphs: '[]*^v.|_- ', min_run: 2 },
      header: { rule: 'first' },
    },
  },
  {
    name: 'alter-aeon shape: description end inside a prompt-bounded block, line-start ANSI header',
    spec: {
      name: 'aa',
      exits: { guard: '[Exits:', pattern: '^\\[Exits:\\s*(.*?)\\s*\\]$', none_token: 'none' },
      block: { stops: ['prompt', 'max_lines'], max_lines: 64, desc_blank_run: 2, content_sgr: ['35', '36'] },
      prompt: '^<-?[0-9]+hp -?[0-9]+m -?[0-9]+mv>',
      strip: { mode: 'greedy', glyphs: ' ' },
      header: { rule: 'ansi_delimited', ansi_start: '1', ansi_line_start: true },
      refusals: [],
    },
  },
  {
    name: 'fixed_width + header:first (glyphs still carried, never silently dropped)',
    spec: {
      name: 'fw-first',
      exits: { guard: 'Exits:', pattern: '^Exits:(.*)$', none_token: 'none' },
      block: { stops: ['prompt'], max_lines: 8 },
      prompt: '^>$',
      strip: { mode: 'fixed_width', glyphs: 'abc', width: 20 },
      header: { rule: 'first' },
    },
  },
];

describe('mapper profile form <-> spec', () => {
  // Opening a profile in the editor and saving it back must not mutate a single
  // rule. Every parsed description — and therefore every map fingerprint —
  // depends on these values.
  it.each(roundTripCases)('round-trips $name unchanged', ({ spec }) => {
    expect(formToSpec(specToForm(spec))).toEqual(spec);
  });

  it('keeps the glyph set under fixed_width, because the header rule reads it', () => {
    // THE regression. Glyphs are not strip-only: last_before_stripped locates the
    // room name through them in every strip mode. Blanking them here compiles
    // clean (so the form says «Формат корректен») and then makes every room name
    // the movement preamble above it — a mapper that silently stops working.
    const form = specToForm(rmudSpec);
    form.strip_mode = 'fixed_width';
    form.width = 12;
    const spec = formToSpec(form);
    expect(spec.strip.mode).toBe('fixed_width');
    expect(spec.strip.glyphs).toBe(rmudSpec.strip.glyphs);
    expect(spec.header.rule).toBe('last_before_stripped');
  });

  it('maps the stops array to checkboxes and back in a stable order', () => {
    const form = specToForm(rmudSpec);
    expect(form.stop_blank).toBe(true);
    expect(form.stop_max_lines).toBe(true);
    expect(form.stop_prompt).toBe(false);

    form.stop_prompt = true;
    form.prompt = '^<\\d+hp>$';
    // Canonical order regardless of which boxes were ticked when.
    expect(formToSpec(form).block.stops).toEqual(['blank', 'prompt', 'max_lines']);

    form.stop_blank = false;
    form.stop_max_lines = false;
    expect(formToSpec(form).block.stops).toEqual(['prompt']);
  });

  it('round-trips an optional six-direction server scan and omits it when disabled', () => {
    const spec: MapperSpec = {
      ...rmudSpec,
      scan: {
        command: 'scan',
        directions: [
          { dir: 'N', prefix: 'На севере:' }, { dir: 'E', prefix: 'На востоке:' },
          { dir: 'S', prefix: 'На юге:' }, { dir: 'W', prefix: 'На западе:' },
          { dir: 'U', prefix: 'Наверху:' }, { dir: 'D', prefix: 'Внизу:' },
        ],
      },
    };
    const form = specToForm(spec);
    expect(form.scan_command).toBe('scan');
    expect(form.scan_prefix_u).toBe('Наверху:');
    expect(form.scan_prefix_d).toBe('Внизу:');
    expect(formToSpec(form)).toEqual(spec);

    const disabled = emptyMapperProfileForm();
    expect(formToSpec(disabled).scan).toBeUndefined();
  });

  it('round-trips exact obscured-room lines and omits an empty list', () => {
    const form = specToForm(rmudSpec);
    expect(form.obscured_lines).toBe('Здесь кромешная тьма.');
    form.obscured_lines = ' Здесь кромешная тьма. \n You cannot see anything. ';
    expect(formToSpec(form).obscured_lines).toEqual(['Здесь кромешная тьма.', 'You cannot see anything.']);
    form.obscured_lines = ' \n ';
    expect(formToSpec(form).obscured_lines).toBeUndefined();
  });

  it('round-trips look commands one per line and omits an empty list', () => {
    const form = specToForm({ ...rmudSpec, look_commands: ['см', 'look'] });
    expect(form.look_commands).toBe('см\nlook');
    expect(formToSpec(form).look_commands).toEqual(['см', 'look']);
    form.look_commands = ' смо \n\n l ';
    expect(formToSpec(form).look_commands).toEqual(['смо', 'l']);
    form.look_commands = ' \n ';
    expect(formToSpec(form).look_commands).toBeUndefined();
    expect(formToSpec(emptyMapperProfileForm()).look_commands).toBeUndefined();
  });

  it('round-trips movement commands per direction and omits all-empty', () => {
    const moves = { N: ['n', 'north'], E: ['e'], S: ['s'], W: ['w'], U: ['u', 'up'], D: ['d'] };
    const form = specToForm({ ...rmudSpec, move_commands: moves });
    expect(form.move_n).toBe('n north');
    expect(form.move_u).toBe('u up');
    expect(formToSpec(form).move_commands).toEqual(moves);
    form.move_n = '  сев,  north ';
    expect(formToSpec(form).move_commands?.N).toEqual(['сев', 'north']);
    // One blank direction is still sent (as []) so the backend can name it.
    form.move_d = ' ';
    expect(formToSpec(form).move_commands?.D).toEqual([]);
    for (const field of ['move_n', 'move_e', 'move_s', 'move_w', 'move_u', 'move_d'] as const) form[field] = '';
    expect(formToSpec(form).move_commands).toBeUndefined();
    expect(formToSpec(emptyMapperProfileForm()).move_commands).toBeUndefined();
  });

  it('round-trips and independently copies alternative exits rules', () => {
    const source = roundTripCases[2].spec;
    const form = specToForm(source);
    expect(form.exits_alt).toEqual(source.exits.alt);
    form.exits_alt[0].guard = 'Changed:';
    expect(source.exits.alt?.[0].guard).toBe('Ways:');
    expect(formToSpec(form).exits.alt?.[0].guard).toBe('Changed:');
  });

  it('emits only the LENGTH field the selected mode uses, and always the glyphs', () => {
    const form = emptyMapperProfileForm();

    form.strip_mode = 'greedy';
    expect(formToSpec(form).strip).toEqual({ mode: 'greedy', glyphs: '[]*^v.|_- ' });

    form.strip_mode = 'min_run';
    form.min_run = 3;
    expect(formToSpec(form).strip).toEqual({ mode: 'min_run', glyphs: '[]*^v.|_- ', min_run: 3 });

    // fixed_width cuts at a column and ignores glyphs when cutting — but still
    // carries them, for the header rule.
    form.strip_mode = 'fixed_width';
    form.width = 14;
    expect(formToSpec(form).strip).toEqual({ mode: 'fixed_width', glyphs: '[]*^v.|_- ', width: 14 });
    expect(formToSpec(form).strip.min_run).toBeUndefined();
  });

  it('emits column_run only for the last_before_stripped header rule', () => {
    const form = emptyMapperProfileForm();

    form.header_rule = 'last_before_stripped';
    form.column_run = 4;
    expect(formToSpec(form).header).toEqual({ rule: 'last_before_stripped', column_run: 4 });

    form.header_rule = 'first';
    expect(formToSpec(form).header).toEqual({ rule: 'first' });

    form.header_rule = 'ansi_delimited';
    form.ansi_start = '1;36';
    expect(formToSpec(form).header).toEqual({ rule: 'ansi_delimited', ansi_start: '1;36' });
  });

  it('round-trips an ANSI-delimited room header', () => {
    const spec: MapperSpec = {
      ...rmudSpec,
      name: 'ansi-room-name',
      header: { rule: 'ansi_delimited', ansi_start: '38;5;45' },
    };
    const form = specToForm(spec);
    expect(form.header_rule).toBe('ansi_delimited');
    expect(form.ansi_start).toBe('38;5;45');
    expect(formToSpec(form)).toEqual(spec);
  });

  it('round-trips a ten-direction scan with a distance pattern and omits the pattern when empty', () => {
    const spec: MapperSpec = {
      ...rmudSpec,
      scan: {
        command: 'scan',
        directions: [
          { dir: 'N', prefix: 'North' }, { dir: 'E', prefix: 'East' }, { dir: 'S', prefix: 'South' },
          { dir: 'W', prefix: 'West' }, { dir: 'U', prefix: 'Up' }, { dir: 'D', prefix: 'Down' },
          { dir: 'NE', prefix: 'Northeast' }, { dir: 'NW', prefix: 'Northwest' },
          { dir: 'SE', prefix: 'Southeast' }, { dir: 'SW', prefix: 'Southwest' },
        ],
        distance_pattern: '^([0-9]+)\\s*-\\s*',
      },
    };
    const form = specToForm(spec);
    expect(form.scan_prefix_ne).toBe('Northeast');
    expect(formToSpec(form)).toEqual(spec);
    expect(formToSpec({ ...form, scan_distance_pattern: '' }).scan).not.toHaveProperty('distance_pattern');
  });

  it('round-trips a scan hint pattern (Alter Aeon exits) and omits it when empty', () => {
    const spec: MapperSpec = {
      ...rmudSpec,
      scan: {
        command: 'exits',
        directions: [{ dir: 'N', prefix: 'north' }, { dir: 'U', prefix: 'up' }, { dir: 'NE', prefix: 'northeast' }],
        hint_pattern: '^-\\s*(.*)$',
      },
    };
    const form = specToForm(spec);
    expect(form.scan_hint_pattern).toBe('^-\\s*(.*)$');
    expect(formToSpec(form)).toEqual(spec);
    expect(formToSpec({ ...form, scan_hint_pattern: '' }).scan).not.toHaveProperty('hint_pattern');
    expect(formToSpec(specToForm(rmudSpec)).scan ?? {}).not.toHaveProperty('hint_pattern');
  });

  it('round-trips the short-range scan form and omits it when empty', () => {
    const spec: MapperSpec = {
      ...rmudSpec,
      scan: {
        command: 'scan',
        directions: [{ dir: 'NE', prefix: 'Northeast' }],
        distance_pattern: '^([0-9]+)\\s*-\\s*',
        near_directions: [{ dir: 'E', prefix: '(east)' }, { dir: 'SW', prefix: '(southwest)' }],
      },
    };
    const form = specToForm(spec);
    expect(form.scan_near_e).toBe('(east)');
    expect(form.scan_near_sw).toBe('(southwest)');
    expect(formToSpec(form)).toEqual(spec);
    expect(formToSpec({ ...form, scan_near_e: '', scan_near_sw: '' }).scan).not.toHaveProperty('near_directions');
  });

  it('round-trips header skip, ignore lines and asides, omitting them when empty', () => {
    const spec: MapperSpec = {
      ...rmudSpec,
      block: { ...rmudSpec.block, ignore_lines: ['^The wind rises\\.$'], paren_asides: true },
      header: { rule: 'ansi_delimited', ansi_start: '1', ansi_line_start: true, skip: ['^You have left .+$'] },
    };
    const form = specToForm(spec);
    expect(form.ignore_lines).toBe('^The wind rises\\.$');
    expect(form.paren_asides).toBe(true);
    expect(form.header_skip).toBe('^You have left .+$');
    expect(formToSpec(form).block.ignore_lines).toEqual(['^The wind rises\\.$']);
    expect(formToSpec(form).block.paren_asides).toBe(true);
    expect(formToSpec(form).header.skip).toEqual(['^You have left .+$']);
    const off = formToSpec({ ...form, ignore_lines: ' \n', paren_asides: false, header_skip: '' });
    expect(off.block).not.toHaveProperty('ignore_lines');
    expect(off.block).not.toHaveProperty('paren_asides');
    expect(off.header).not.toHaveProperty('skip');
  });

  it('round-trips scan hint_ignore and omits it when empty', () => {
    const spec: MapperSpec = { ...rmudSpec, scan: { command: 'exits', directions: [{ dir: 'N', prefix: 'north' }], hint_ignore: ['(?i)^too dark to tell\\.?$'] } };
    const form = specToForm(spec);
    expect(form.scan_hint_ignore).toBe('(?i)^too dark to tell\\.?$');
    expect(formToSpec(form).scan?.hint_ignore).toEqual(['(?i)^too dark to tell\\.?$']);
    expect(formToSpec({ ...form, scan_hint_ignore: ' \n ' }).scan).not.toHaveProperty('hint_ignore');
  });

  it('round-trips kxwt and omits it when everything is off', () => {
    const spec: MapperSpec = { ...rmudSpec, kxwt: { enabled: true, auto_enable: true, teleport_commands: ['recall', 'homeward'] } };
    const form = specToForm(spec);
    expect(form.kxwt_enabled).toBe(true);
    expect(form.kxwt_teleport_commands).toBe('recall homeward');
    expect(formToSpec(form).kxwt).toEqual({ enabled: true, auto_enable: true, teleport_commands: ['recall', 'homeward'] });
    expect(formToSpec({ ...form, kxwt_enabled: false, kxwt_auto_enable: false, kxwt_teleport_commands: '' })).not.toHaveProperty('kxwt');
    expect(formToSpec(specToForm(rmudSpec))).not.toHaveProperty('kxwt');
    expect(formToSpec({ ...form, kxwt_enable_command: ' set kxwt on ' }).kxwt?.enable_command).toBe('set kxwt on');
  });

  it('round-trips known_tokens and omits it when off', () => {
    const spec: MapperSpec = { ...rmudSpec, exits: { ...rmudSpec.exits, known_tokens: true } };
    const form = specToForm(spec);
    expect(form.known_tokens).toBe(true);
    expect(formToSpec(form)).toEqual(spec);
    expect(formToSpec({ ...form, known_tokens: false }).exits).not.toHaveProperty('known_tokens');
  });

  it('keeps a compound non-description colour such as 1;33', () => {
    const spec: MapperSpec = { ...rmudSpec, block: { ...rmudSpec.block, content_sgr: ['1;33', '35', '36'] } };
    const form = specToForm(spec);
    expect(form.content_sgr).toBe('1;33 35 36');
    expect(formToSpec(form)).toEqual(spec);
  });

  it('round-trips optional diagonal movement commands and omits the empty ones', () => {
    const spec: MapperSpec = {
      ...rmudSpec,
      move_commands: { N: ['n'], S: ['s'], E: ['e'], W: ['w'], U: ['u'], D: ['d'], NE: ['northeast', 'ne'], SW: ['southwest'] },
    };
    const form = specToForm(spec);
    expect(form.move_ne).toBe('northeast ne');
    expect(form.move_nw).toBe('');
    expect(formToSpec(form)).toEqual(spec);
    // A form without diagonals still sends only the six.
    expect(Object.keys(formToSpec({ ...form, move_ne: '', move_sw: '' }).move_commands!)).toEqual(['N', 'E', 'S', 'W', 'U', 'D']);
  });

  it('omits the description-end fields and ansi_line_start when off', () => {
    const form = specToForm(rmudSpec);
    expect(form.desc_blank_run).toBe(0);
    expect(form.content_sgr).toBe('');
    const spec = formToSpec({ ...form, header_rule: 'ansi_delimited', ansi_start: '1', ansi_line_start: false });
    expect(spec.block).toEqual({ stops: ['blank', 'max_lines'], max_lines: 32 });
    expect(spec.header).toEqual({ rule: 'ansi_delimited', ansi_start: '1' });
    // A line-start flag left over from an ANSI header is dropped with that rule.
    expect(formToSpec({ ...form, ansi_line_start: true }).header).toEqual({ rule: 'last_before_stripped', column_run: 2 });
    // Colours may be typed with commas.
    expect(formToSpec({ ...form, content_sgr: '35, 1;36' }).block.content_sgr).toEqual(['35', '1;36']);
  });

  it('omits an empty prompt but keeps a set one', () => {
    const form = emptyMapperProfileForm();
    expect(formToSpec(form).prompt).toBeUndefined();
    form.prompt = '^<\\d+hp \\d+m>$';
    expect(formToSpec(form).prompt).toBe('^<\\d+hp \\d+m>$');
  });

  it('fills defaults for fields the spec omits, so switching an enum never yields 0', () => {
    // Go marshals min_run/width/column_run with omitempty, so a greedy profile's
    // spec carries none of them. Selecting fixed_width in the form must not then
    // submit width: 0, which the backend rejects.
    const form = specToForm(rmudSpec);
    expect(form.width).toBeGreaterThan(0);
    expect(form.min_run).toBeGreaterThan(0);

    const headerless = specToForm({ ...rmudSpec, header: { rule: 'first' } });
    expect(headerless.column_run).toBeGreaterThan(0);
    headerless.header_rule = 'last_before_stripped';
    expect(formToSpec(headerless).header.column_run).toBeGreaterThan(0);
  });

  it('trims the name and mirrors it into the spec', () => {
    // The backend forces spec.name to the row name; sending them already in sync
    // means the form does not show one name and store another.
    const form = { ...emptyMapperProfileForm(), name: '  Tortilla  ' };
    expect(formToSpec(form).name).toBe('Tortilla');
  });

  it('copies a profile under a new, immediately-savable name', () => {
    // The suffix matters twice: `name` is UNIQUE so the copy cannot reuse it, and
    // a prefilled name means Add succeeds on the first click instead of greeting
    // the user with a validation error on a nameless format.
    const builtin: MapperProfile = { id: 0, name: 'rmud', builtin: true, version: 1, spec: rmudSpec };
    const copy = copyOfMapperProfile(builtin);
    expect(copy.name).toBe('rmud-copy');
    expect(copy.name.trim()).not.toBe('');
    // Everything else is the builtin verbatim — a copy must parse identically.
    expect(formToSpec({ ...copy, name: 'rmud' })).toEqual(rmudSpec);
  });

  it('labels the builtin as read-only in selectors', () => {
    const builtin: MapperProfile = { id: 0, name: 'rmud', builtin: true, version: 1, spec: rmudSpec };
    const stored: MapperProfile = { id: 3, name: 'tortilla', builtin: false, version: 1, spec: rmudSpec };
    expect(mapperProfileLabel(builtin)).toBe('rmud (builtin)');
    expect(mapperProfileLabel(stored)).toBe('tortilla');
  });

  // --- references, Go detectors, provenance --------------------------------

  it('prefers the human title over the key in selector labels', () => {
    const diku: MapperProfile = {
      ref: 'builtin:diku-en', id: 0, name: 'diku-en', builtin: true, version: 1,
      spec: rmudSpec, title: 'Diku-family (English) — starter', provenance: 'Starter', editable: true,
    };
    expect(mapperProfileLabel(diku)).toBe('Diku-family (English) — starter (builtin)');
  });

  it('identifies an entry by its reference, with a fallback for an older backend', () => {
    const withRef: MapperProfile = { ref: 'builtin:rmud', id: 0, name: 'rmud', builtin: true, version: 1, spec: rmudSpec };
    expect(mapperProfileRef(withRef)).toBe('builtin:rmud');
    // A response from an older backend carries no `ref`; the id/builtin pair still
    // determines it, so an older backend does not break the selector.
    const legacyBuiltin: MapperProfile = { id: 0, name: 'rmud', builtin: true, version: 1, spec: rmudSpec };
    const legacyRow: MapperProfile = { id: 7, name: 'mine', builtin: false, version: 1, spec: rmudSpec };
    expect(mapperProfileRef(legacyBuiltin)).toBe('builtin:rmud');
    expect(mapperProfileRef(legacyRow)).toBe('db:7');
  });

  it('treats a contributed Go detector as non-editable and refuses to fake a copy', () => {
    // A Go detector has NO spec. The UI must not offer "make a copy" — and if it
    // somehow does, copyOfMapperProfile must yield an empty form rather than
    // throwing on `profile.spec`, which would blank the settings pane.
    const go: MapperProfile = {
      ref: 'builtin:_example', id: 0, name: '_example', builtin: true, version: 1,
      title: 'Example contributed detector', provenance: 'Contributed',
      editable: false, go_detector: true,
    };
    expect(mapperProfileEditable(go)).toBe(false);
    expect(copyOfMapperProfile(go)).toEqual(emptyMapperProfileForm());

    const declarative: MapperProfile = {
      ref: 'builtin:rmud', id: 0, name: 'rmud', builtin: true, version: 1, spec: rmudSpec, editable: true,
    };
    expect(mapperProfileEditable(declarative)).toBe(true);
  });

  it('states provenance honestly, including that a Starter has never been run', () => {
    const mk = (provenance: string): MapperProfile =>
      ({ id: 0, name: 'x', builtin: true, version: 1, spec: rmudSpec, provenance });
    expect(mapperProvenanceNote(mk('Verified'))).toContain('field-tested');
    expect(mapperProvenanceNote(mk('Starter'))).toContain('nobody has run');
    expect(mapperProvenanceNote(mk('Contributed'))).toContain('fixtures');
    expect(mapperProvenanceNote(mk('User'))).toContain('Your own');
    // An unknown provenance renders as nothing rather than as something
    // reassuring the backend never said.
    expect(mapperProvenanceNote(mk('Official'))).toBe('');
  });
});

// The door-opening command is a spec field like any other, and the settings editor
// is where a user says how THEIR mud opens doors (AGENTS #2: a new entity has to be
// manageable from the UI). It round-trips with the same omitempty shape as `prompt`,
// because an empty value is meaningful — "this format does not describe doors" —
// and must not be stored as an empty string the backend would then render.
describe('door-opening command round-trip', () => {
  it('carries a template through form -> spec -> form', () => {
    const form = { ...emptyMapperProfileForm(), name: 'rmud-copy', guard: '[ Exits:', pattern: '^\\[ Exits:\\s*(.*?)\\s*\\]$', door_open: 'откр две {dir}' };
    const spec = formToSpec(form);
    expect(spec.door_open).toBe('откр две {dir}');
    expect(specToForm(spec).door_open).toBe('откр две {dir}');
  });

  it('omits an empty one, matching the backend omitempty shape', () => {
    const spec = formToSpec({ ...emptyMapperProfileForm(), name: 'x', guard: 'g', pattern: '(.*)' });
    expect('door_open' in spec).toBe(false);
    expect(specToForm(spec).door_open).toBe('');
  });

  it('defaults to empty for a brand-new format', () => {
    expect(emptyMapperProfileForm().door_open).toBe('');
  });
});

describe('movement refusals in the room-format form', () => {
  // A spec stored before the field existed: no `refusals` key at all.
  const legacySpec: MapperSpec = { ...rmudSpec, name: 'stored-before-refusals' };
  delete legacySpec.refusals;

  it('keeps an absent field absent through load and save', () => {
    const form = specToForm(legacySpec);
    expect(form.refusals_legacy).toBe(true);
    const spec = formToSpec(form);
    expect('refusals' in spec).toBe(false);
  });

  it('reads a JSON null as absent, like the backend', () => {
    const form = specToForm({ ...legacySpec, refusals: null as unknown as string[] });
    expect(form.refusals_legacy).toBe(true);
  });

  it('keeps an explicit empty list as [] instead of dropping the key', () => {
    const form = specToForm({ ...rmudSpec, refusals: [] });
    expect(form.refusals_legacy).toBe(false);
    expect(form.refusals).toBe('');
    expect(formToSpec(form).refusals).toEqual([]);
  });

  it('round-trips an explicit list, trimming lines and dropping blank ones', () => {
    const form = specToForm(rmudSpec);
    expect(form.refusals).toBe('^(?:Увы, )?Вы не можете идти\n^\\S+ закрыт[аоы]?\\.$');
    expect(formToSpec(form).refusals).toEqual(rmudSpec.refusals);
    form.refusals = '  ^Проход завален\\.$  \n\n ^Вы слишком устали\\.$\r\n';
    expect(formToSpec(form).refusals).toEqual(['^Проход завален\\.$', '^Вы слишком устали\\.$']);
  });

  it('gives a new format an explicit, empty list', () => {
    const form = emptyMapperProfileForm();
    expect(form.refusals_legacy).toBe(false);
    expect(formToSpec(form).refusals).toEqual([]);
  });

  it('carries the builtin list into a copy', () => {
    const form = copyOfMapperProfile({ name: 'rmud', builtin: true, spec: rmudSpec } as MapperProfile);
    expect(formToSpec(form).refusals).toEqual(rmudSpec.refusals);
  });

  it('converts a legacy profile into the equivalent explicit patterns', () => {
    const converted = convertLegacyRefusals(specToForm(legacySpec));
    expect(converted.refusals_legacy).toBe(false);
    expect(formToSpec(converted).refusals).toEqual(LEGACY_REFUSAL_PATTERNS);
    // The Go side pins that these match exactly what the legacy rule matched.
    expect(LEGACY_REFUSAL_PATTERNS).toEqual(['(?i)не можете идти', '(?i)дверь закрыта', '(?i)ворота закрыты']);
    const explicit = specToForm(rmudSpec);
    expect(convertLegacyRefusals(explicit)).toBe(explicit);
  });
});
