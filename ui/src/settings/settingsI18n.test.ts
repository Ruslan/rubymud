import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import ts from 'typescript';
import { parse } from 'svelte/compiler';
import { describe, expect, it } from 'vitest';

import { duplicateHotkeyShortcutError } from './hotkeyValidation';
import {
  createSettingsI18n,
  settingsCatalogKeys,
  settingsPlaceholders,
  settingsPluralKeys,
  settingsPluralPlaceholders,
} from './settingsI18n';

// Svelte files whose authored copy goes through settingsI18n. The mapper tabs
// (MapSetsSection, MapperProfilesSection) have their own audit in
// mapperI18n.test.ts.
const sectionFiles = [
  'PatternInput.svelte',
  'AliasesSection.svelte', 'DeclaredVariablesSection.svelte', 'GroupsSection.svelte', 'HighlightsSection.svelte',
  'HotkeysSection.svelte', 'ProfilesSection.svelte', 'SessionsSection.svelte', 'SubstitutionsSection.svelte',
  'TimersSection.svelte', 'TriggersSection.svelte', 'VariablesSection.svelte', '../SettingsApp.svelte',
] as const;

// What may stay literal in markup: theme proper names, command/flag/header
// names, file extensions and stored values (listener mode, tab id, timezone).
// The language options come from languageChoices.ts (each language under its
// own name).
const markupAllowlist: Readonly<Record<string, readonly string[]>> = {
  'SessionsSection.svelte': ['Dracula', 'Gruvbox Dark', 'Tango Dark', 'UTC', '~map'],
  '../SettingsApp.svelte': ['--listen', '.html', '.txt', 'X-Session-Token', 'local', 'network', 'variables'],
};

type SvelteNode = Record<string, unknown>;

function isTranslationCall(node: SvelteNode): boolean {
  if (node.type !== 'CallExpression') return false;
  const callee = node.callee as SvelteNode | undefined;
  const property = callee?.property as SvelteNode | undefined;
  return callee?.type === 'MemberExpression' && (property?.name === 't' || property?.name === 'plural');
}

/** English-looking literal text left in a component's markup. */
function markupLiterals(file: string): string[] {
  const path = resolve(process.cwd(), 'src/settings', file);
  const source = readFileSync(path, 'utf8');
  const ast = parse(source, { filename: path }) as unknown as { fragment?: { nodes: unknown[] }; html?: { children: unknown[] } };
  const literals = new Set<string>();
  const add = (value: string) => { const v = value.trim(); if (/[A-Za-z]{2}/.test(v)) literals.add(v); };
  const visit = (node: unknown, parent: SvelteNode | null): void => {
    if (!node || typeof node !== 'object') return;
    const item = node as SvelteNode;
    if (isTranslationCall(item)) {
      (item.arguments as unknown[] ?? []).slice(1).forEach((arg) => visit(arg, item));
      return;
    }
    // Protocol values: arguments to handlers, comparison operands and
    // array/collection lookups (tab ids, stored enum values) are not copy.
    if (item.type === 'CallExpression') {
      visit(item.callee, item);
      return;
    }
    if (item.type === 'BinaryExpression' && ['===', '!==', '==', '!='].includes(String(item.operator))) return;
    if (item.type === 'ArrayExpression') return;
    if (item.type === 'Literal' && typeof item.value === 'string') { add(item.value); return; }
    if (item.type === 'TemplateElement') { add(String((item.value as { raw?: string } | undefined)?.raw ?? '')); return; }
    if (item.type === 'Text' && typeof item.data === 'string') { add(item.data); return; }
    if (item.type === 'Attribute') {
      // Static class/style/type/id values are not copy; user-visible
      // attributes and every bound expression are checked.
      const name = String(item.name);
      if (['class', 'style'].includes(name)) return;
      const value = item.value;
      const parts = Array.isArray(value) ? value : value && typeof value === 'object' ? [value] : [];
      for (const part of parts as SvelteNode[]) {
        if (part.type === 'Text' && !['aria-label', 'title', 'placeholder', 'label', 'alt'].includes(name)) continue;
        visit(part, item);
      }
      return;
    }
    if (item.type === 'StyleDirective' || item.type === 'ClassDirective') return;
    for (const [key, value] of Object.entries(item)) {
      if (['parent', 'metadata'].includes(key)) continue;
      if (Array.isArray(value)) value.forEach((child) => visit(child, item));
      else if (value && typeof value === 'object') visit(value, item);
    }
    void parent;
  };
  (ast.fragment?.nodes ?? ast.html?.children ?? []).forEach((node) => visit(node, null));
  return [...literals].sort();
}

/** String literals reaching user-visible script sinks (dialogs, error/status fields, labels). */
function scriptSinkLiterals(file: string): string[] {
  const path = resolve(process.cwd(), 'src/settings', file);
  const source = readFileSync(path, 'utf8');
  const script = source.slice(source.indexOf('<script lang="ts">') + '<script lang="ts">'.length, source.indexOf('</script>'));
  const tree = ts.createSourceFile(path, script, ts.ScriptTarget.Latest, true, ts.ScriptKind.TS);
  const found: string[] = [];
  const collect = (node: ts.Node): void => {
    if (ts.isCallExpression(node) && ts.isPropertyAccessExpression(node.expression) &&
      ['t', 'plural'].includes(node.expression.name.text)) {
      node.arguments.slice(1).forEach(collect);
      return;
    }
    if (ts.isBinaryExpression(node) && [ts.SyntaxKind.EqualsEqualsEqualsToken, ts.SyntaxKind.ExclamationEqualsEqualsToken]
      .includes(node.operatorToken.kind)) return;
    if ((ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node) || ts.isTemplateHead(node) ||
      ts.isTemplateMiddle(node) || ts.isTemplateTail(node)) && /[A-Za-z]{2}/.test(node.text)) found.push(node.text);
    ts.forEachChild(node, collect);
  };
  const visit = (node: ts.Node): void => {
    if (ts.isCallExpression(node) && ts.isIdentifier(node.expression) && ['confirm', 'alert'].includes(node.expression.text)) {
      node.arguments.forEach(collect);
    }
    if (ts.isCallExpression(node) && ts.isIdentifier(node.expression) && node.expression.text === 'persistAppSetting' && node.arguments[3]) {
      collect(node.arguments[3]);
    }
    if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.EqualsToken && ts.isIdentifier(node.left) &&
      /(Error|Status)$/.test(node.left.text)) collect(node.right);
    if (ts.isReturnStatement(node) && node.expression) {
      const fn = ts.findAncestor(node, ts.isFunctionDeclaration);
      if (fn?.name && /^(validate|previewSubstitution|routingHint|sessionStatusLabel)/.test(fn.name.text)) collect(node.expression);
    }
    if (ts.isPropertyAssignment(node) && ts.isIdentifier(node.name) && node.name.text === 'label') collect(node.initializer);
    ts.forEachChild(node, visit);
  };
  visit(tree);
  return [...new Set(found)].sort();
}

describe('settings i18n catalog', () => {
  it('keeps en/ru keys, placeholders and plural forms complete', () => {
    expect(settingsCatalogKeys('ru')).toEqual(settingsCatalogKeys('en'));
    for (const key of settingsCatalogKeys('en')) {
      expect(settingsPlaceholders('ru', key), key).toEqual(settingsPlaceholders('en', key));
    }
    expect(settingsPluralKeys('ru')).toEqual(settingsPluralKeys('en'));
    for (const key of settingsPluralKeys('en')) {
      expect(settingsPluralPlaceholders('ru', key), key).toEqual(settingsPluralPlaceholders('en', key));
    }
  });

  it('keeps the Russian catalog explicit and compile-time complete', () => {
    const source = readFileSync(resolve(process.cwd(), 'src/settings/settingsI18n.ts'), 'utf8');
    expect(source).not.toMatch(/const ru\s*=\s*\{[\s\S]*?\.\.\.en/);
    expect(source).toMatch(/const ru\s*=\s*\{[\s\S]*?\}\s+as const satisfies Catalog;/);
  });

  it('uses Russian count forms and leaves names and server text as given', () => {
    const ru = createSettingsI18n('ru');
    expect([1, 3, 5, 21].map((n) => ru.plural('exportedProfiles', n))).toEqual([
      'Экспортирован 1 профиль в config/', 'Экспортировано 3 профиля в config/',
      'Экспортировано 5 профилей в config/', 'Экспортирован 21 профиль в config/',
    ]);
    expect(ru.t('deleteTickerConfirm', { name: 'herb' })).toBe('Удалить тикер «herb»? Все его подписки тоже будут удалены.');
    expect(ru.t('saveTickerFailed', { error: 'name conflict' })).toBe('Не удалось сохранить тикер: name conflict');
    expect(createSettingsI18n('de').t('tabHotkeys')).toBe('Hotkeys');
  });

  it('localizes the duplicate-shortcut validation', () => {
    const hotkeys = [{ id: 1, shortcut: 'ctrl+k', command: 'look', mobile_row: 0, mobile_order: 0 }];
    const candidate = { shortcut: 'Ctrl+K', command: 'kill', mobile_row: 0, mobile_order: 0 };
    expect(duplicateHotkeyShortcutError(hotkeys, candidate, undefined, createSettingsI18n('ru')))
      .toBe('Это сочетание уже назначено в этом профиле.');
  });

  it('leaves no English authored text in Settings markup outside the catalog', () => {
    const found = Object.fromEntries(sectionFiles.map((file) => [file, markupLiterals(file)]).filter(([, v]) => v.length));
    const allowed = Object.fromEntries(Object.entries(markupAllowlist).map(([file, v]) => [file, [...v].sort()]));
    expect(found).toEqual(allowed);
  });

  it('routes dialogs, validation, status and option labels in Settings scripts through the catalog', () => {
    for (const file of ['../SettingsApp.svelte', 'TriggersSection.svelte', 'SessionsSection.svelte']) {
      expect(scriptSinkLiterals(file), file).toEqual([]);
    }
  });

  it('keeps Russian copy in the catalog, not in the components', () => {
    for (const file of sectionFiles) {
      const source = readFileSync(resolve(process.cwd(), 'src/settings', file), 'utf8');
      const cyrillic = (source.match(/[А-Яа-яЁё][^\n'"<>{}]*/gu) ?? []).map((s) => s.trim()).filter((s) => s !== 'Русский');
      expect(cyrillic, file).toEqual([]);
    }
  });
});
