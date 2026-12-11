import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import ts from 'typescript';
import { AnsiUp } from 'ansi_up';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { getAppElements } from './dom';
import { applyAppLanguageMessage } from './liveLocale';
import { createRenderer } from './render';
import {
  applyUiLocale,
  bindUiText,
  connectionStatusLabel,
  createUiI18n,
  setUiLocale,
  uiCatalogKeys,
  uiI18n,
  uiPlaceholders,
} from './uiI18n';

function mountIndexBody() {
  const html = readFileSync(resolve(process.cwd(), 'src/index.html'), 'utf8');
  const body = html.slice(html.indexOf('<body>') + '<body>'.length, html.indexOf('</body>'));
  document.body.innerHTML = body.replace(/<script[\s\S]*?<\/script>/g, '');
}

describe('main window chrome catalog', () => {
  afterEach(() => {
    setUiLocale('en');
    localStorage.clear();
    document.body.innerHTML = '';
  });

  it('keeps en/ru keys and placeholders complete', () => {
    expect(uiCatalogKeys('ru')).toEqual(uiCatalogKeys('en'));
    for (const key of uiCatalogKeys('en')) {
      expect(uiPlaceholders('ru', key), key).toEqual(uiPlaceholders('en', key));
    }
  });

  it('keeps the Russian catalog explicit and compile-time complete', () => {
    const source = readFileSync(resolve(process.cwd(), 'src/uiI18n.ts'), 'utf8');
    expect(source).not.toMatch(/const ru\s*=\s*\{[\s\S]*?\.\.\.en/);
    expect(source).toMatch(/const ru\s*=\s*\{[\s\S]*?\}\s+as const satisfies Catalog;/);
  });

  it('labels only known connection statuses and passes unknown protocol values through', () => {
    const ru = createUiI18n('ru');
    expect(connectionStatusLabel('connected', ru)).toBe('подключено');
    expect(connectionStatusLabel('no session', ru)).toBe('нет сессии');
    expect(connectionStatusLabel('reconnecting-42', ru)).toBe('reconnecting-42');
  });

  it('binds every English text node and label in index.html to a catalog key', () => {
    mountIndexBody();
    const unbound: string[] = [];
    const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
    for (let node = walker.nextNode(); node; node = walker.nextNode()) {
      const text = node.textContent?.trim() ?? '';
      if (/[A-Za-z]{2}/.test(text) && !node.parentElement?.hasAttribute('data-i18n')) unbound.push(text);
    }
    for (const el of document.body.querySelectorAll<HTMLElement>('[title],[placeholder],[aria-label]')) {
      for (const [attr, data] of [['title', 'i18nTitle'], ['placeholder', 'i18nPlaceholder'], ['aria-label', 'i18nAriaLabel']] as const) {
        const value = el.getAttribute(attr);
        if (value && /[A-Za-z]{2}/.test(value) && !el.dataset[data]) unbound.push(`${attr}=${value}`);
      }
    }
    expect(unbound).toEqual([]);
  });

  it('relabels the static chrome, pane menus and status pills live without rebuilding panes', () => {
    window.APP_LANGUAGE = 'en';
    mountIndexBody();
    applyUiLocale(document);
    const renderer = createRenderer({
      elements: getAppElements(),
      ansiUp: new AnsiUp(),
      sendCommand: vi.fn(() => true),
      requestVariables: vi.fn(),
      requestGroups: vi.fn(),
      toggleGroup: vi.fn(),
      state: { activePanel: null, restoreInProgress: false },
    });
    renderer.loadLayout();
    renderer.updateConnectionStatus('disconnected');
    renderer.renderGroups([]);
    renderer.renderTimers([]);
    const pane = document.querySelector('.pane');
    const input = document.querySelector<HTMLInputElement>('#input')!;
    input.value = 'kill rat';

    expect(input.placeholder).toBe('Type a command and press Enter');
    expect(document.querySelector('#btn-open-settings')?.textContent).toContain('Settings');
    expect(document.querySelector('#connection-status')?.textContent).toBe('disconnected');

    expect(applyAppLanguageMessage({ type: 'app_language_changed', app_language: 'ru' }, renderer)).toBe(true);

    expect(uiI18n().locale).toBe('ru');
    expect(document.documentElement.lang).toBe('ru');
    expect(document.querySelector('.pane')).toBe(pane);
    expect(input.value).toBe('kill rat');
    expect(input.placeholder).toBe('Введите команду и нажмите Enter');
    expect(document.querySelector('#btn-open-settings .panel-tab__label')?.textContent).toBe('Настройки');
    expect(document.querySelector('#panel-toggle-groups')?.getAttribute('title')).toBe('Панель групп');
    expect([...document.querySelectorAll('.dropdown-item')].map((el) => el.textContent))
      .toEqual(['Разделить вниз', 'Разделить вправо', 'Закрыть']);
    expect(document.querySelector('.pane-search-input')?.getAttribute('placeholder')).toBe('Поиск в буфере');
    expect(document.querySelector('#connection-status')?.textContent).toBe('отключено');
    expect(document.querySelector('#connection-status')?.getAttribute('title')).toBe('Переподключиться');
    expect(document.querySelector('#ticker')?.textContent).toBe('тик выкл');
    expect(document.querySelector('#groups-list')?.textContent).toBe('В активных профилях нет групп.');
  });

  it('shows the boot placeholders of the status pills in the boot language', () => {
    mountIndexBody();
    applyUiLocale(document, createUiI18n('ru'));
    expect(document.querySelector('#ticker')?.textContent).toBe('тик выкл');
    expect(document.querySelector('#connection-status')?.textContent).toBe('подключение');
  });

  it('applies bound labels with the given catalog and keeps their keys for later switches', () => {
    const button = bindUiText(document.createElement('button'), { text: 'splitDown', title: 'paneMenu' }, createUiI18n('ru'));
    document.body.appendChild(button);
    expect(button.textContent).toBe('Разделить вниз');
    applyUiLocale(document, createUiI18n('en'));
    expect(button.textContent).toBe('Split Down');
    expect(button.title).toBe('Pane menu');
  });

  it('routes English authored strings at main window UI sinks through the catalog', () => {
    // Sinks: DOM text/attributes and the client-side echo lines in the output.
    const files = ['main.ts', 'render.ts', 'historyHint.ts', 'reverseSearchController.ts', 'firstRunHint.ts', 'firstConnectCoach.ts', 'firstRunWizard.ts', 'updateNotice.ts'];
    const found: Record<string, string[]> = {};
    for (const file of files) {
      const path = resolve(process.cwd(), 'src', file);
      const tree = ts.createSourceFile(path, readFileSync(path, 'utf8'), ts.ScriptTarget.Latest, true, ts.ScriptKind.TS);
      const literals = new Set<string>();
      const collect = (node: ts.Node): void => {
        // Catalog lookups and nested helper calls (bindUiText, createElement) are not copy.
        if (ts.isCallExpression(node)) return;
        if (ts.isBinaryExpression(node) && [ts.SyntaxKind.EqualsEqualsEqualsToken, ts.SyntaxKind.ExclamationEqualsEqualsToken]
          .includes(node.operatorToken.kind)) return;
        if ((ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node) || ts.isTemplateHead(node) ||
          ts.isTemplateMiddle(node) || ts.isTemplateTail(node)) && /[A-Za-z]{2}/.test(node.text)) literals.add(node.text.trim());
        ts.forEachChild(node, collect);
      };
      const visit = (node: ts.Node): void => {
        if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
          ts.isPropertyAccessExpression(node.left) &&
          ['textContent', 'innerHTML', 'title', 'placeholder', 'alt'].includes(node.left.name.text)) collect(node.right);
        if (ts.isCallExpression(node) && ts.isPropertyAccessExpression(node.expression)) {
          const method = node.expression.name.text;
          if (method === 'setAttribute' && ts.isStringLiteral(node.arguments[0]!) &&
            ['aria-label', 'title', 'placeholder', 'alt'].includes(node.arguments[0].text) && node.arguments[1]) collect(node.arguments[1]);
          if (method === 'appendEntry' && node.arguments[0]) collect(node.arguments[0]);
          if (method === 'append' && file === 'firstRunHint.ts') node.arguments.forEach(collect);
        }
        ts.forEachChild(node, visit);
      };
      visit(tree);
      if (literals.size) found[file] = [...literals].sort();
    }
    // Not copy: a key name, a CSS unit, an HTML entity, and the tag that
    // prefixes a raw server error in the output.
    expect(found).toEqual({
      'main.ts': ['\u001b[31m[mapper]', 'Alt+', 'px'],
      'render.ts': ['&nbsp;'],
    });
  });
});
