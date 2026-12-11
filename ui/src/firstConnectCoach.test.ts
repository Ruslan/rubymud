import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  createFirstConnectCoach,
  firstConnectHintDismissedKey,
  type FirstConnectCoachOptions,
  type FirstConnectSession,
} from './firstConnectCoach';
import type { Locale } from './i18n';

// Mirrors what render.ts does to the pill on a status change, so the tests see
// the pill exactly as the page does.
function rendererStatus(pill: HTMLElement, status: string) {
  pill.dataset.state = status;
  pill.textContent = status;
  pill.classList.toggle('status-connected', status === 'connected');
  pill.classList.toggle('status-disconnected', status === 'disconnected');
  pill.classList.toggle('status-actionable', status === 'disconnected');
  pill.title = status === 'disconnected' ? 'Reconnect' : '';
}

const neverConnected: FirstConnectSession = {
  id: 7,
  name: 'Test Location',
  mud_host: 'mud.test.invalid',
  mud_port: 4000,
  last_connected_at: null,
};
const connectedBefore: FirstConnectSession = { ...neverConnected, last_connected_at: '2026-12-01 10:00:00' };

describe('first-connect coach', () => {
  let meta: HTMLElement;
  let pill: HTMLElement;
  let locale: Locale;
  let reducedMotion: boolean;
  let connect: ReturnType<typeof vi.fn>;

  function mount(extra: Partial<FirstConnectCoachOptions> = {}) {
    const coach = createFirstConnectCoach({
      pill,
      locale: () => locale,
      connect,
      reducedMotion: () => reducedMotion,
      ...extra,
    });
    return {
      coach,
      status(status: string) {
        rendererStatus(pill, status);
        coach.setStatus(status);
      },
    };
  }
  const bubble = () => meta.querySelector<HTMLElement>('.first-connect-hint');

  beforeEach(() => {
    localStorage.clear();
    locale = 'en';
    reducedMotion = false;
    connect = vi.fn();
    meta = document.createElement('div');
    const ticker = document.createElement('span');
    pill = document.createElement('span');
    pill.id = 'connection-status';
    meta.append(ticker, pill);
    document.body.appendChild(meta);
  });

  afterEach(() => {
    meta.remove();
    localStorage.clear();
  });

  it('turns the pill into a pulsing connect action with a bubble for a never-connected session', () => {
    const { coach, status } = mount();
    status('disconnected');
    coach.setSession(neverConnected);

    expect(pill.textContent).toBe('▶ connect');
    expect(pill.classList.contains('status-first-connect')).toBe(true);
    expect(pill.classList.contains('status-first-connect_pulse')).toBe(true);
    expect(pill.classList.contains('status-actionable')).toBe(true);
    // Scripts and the live E2E read the raw state, never the label.
    expect(pill.dataset.state).toBe('disconnected');
    const b = bubble();
    expect(b).not.toBeNull();
    expect(b!.textContent).toContain('Click to connect to Test Location (mud.test.invalid)');
    // The bubble sits right before the pill, pointing at it.
    expect(b!.nextElementSibling).toBe(pill);
  });

  it('speaks Russian when the app language is Russian', () => {
    locale = 'ru';
    const { coach, status } = mount();
    coach.setSession(neverConnected);
    status('disconnected');

    expect(pill.textContent).toBe('▶ подключиться');
    expect(bubble()!.textContent).toContain('Нажмите, чтобы подключиться к Test Location (mud.test.invalid)');
    expect(bubble()!.querySelector('button.first-connect-hint__close')!.getAttribute('aria-label')).toBe('Скрыть подсказку');
  });

  it('follows a live language change', () => {
    const { coach, status } = mount();
    coach.setSession(neverConnected);
    status('disconnected');
    locale = 'ru';
    coach.refresh();

    expect(pill.textContent).toBe('▶ подключиться');
    expect(bubble()!.textContent).toContain('Нажмите, чтобы подключиться к Test Location');
    expect(document.querySelectorAll('.first-connect-hint')).toHaveLength(1);
  });

  it('puts back the localized status label when the prompt ends without a status change', () => {
    const { coach, status } = mount();
    coach.setSession(neverConnected);
    status('disconnected');
    locale = 'ru';
    coach.setSession(connectedBefore);

    expect(pill.textContent).toBe('отключено');
    expect(pill.title).toBe('Переподключиться');
    expect(bubble()).toBeNull();
  });

  it('leaves a session that connected before exactly as today', () => {
    const { coach, status } = mount();
    coach.setSession(connectedBefore);
    status('disconnected');

    expect(pill.textContent).toBe('disconnected');
    expect(pill.title).toBe('Reconnect');
    expect(pill.classList.contains('status-first-connect')).toBe(false);
    expect(pill.classList.contains('status-first-connect_pulse')).toBe(false);
    expect(bubble()).toBeNull();
  });

  it('does nothing until the session list says the session never connected', () => {
    const { status } = mount();
    status('disconnected');

    expect(pill.textContent).toBe('disconnected');
    expect(bubble()).toBeNull();
  });

  it('only coaches while disconnected', () => {
    const { coach, status } = mount();
    coach.setSession(neverConnected);
    status('connecting');

    expect(pill.textContent).toBe('connecting');
    expect(pill.classList.contains('status-first-connect')).toBe(false);
    expect(bubble()).toBeNull();
  });

  it('removes label, pulse and bubble live on connect and never brings them back', () => {
    const { coach, status } = mount();
    coach.setSession(neverConnected);
    status('disconnected');
    expect(bubble()).not.toBeNull();

    status('connecting');
    status('connected');
    expect(pill.textContent).toBe('connected');
    expect(pill.classList.contains('status-first-connect')).toBe(false);
    expect(pill.classList.contains('status-first-connect_pulse')).toBe(false);
    expect(bubble()).toBeNull();

    // A later disconnect, or a stale session list fetched before the connect,
    // must not revive the first-connect prompt.
    status('disconnected');
    coach.setSession(neverConnected);
    expect(pill.textContent).toBe('disconnected');
    expect(pill.classList.contains('status-first-connect')).toBe(false);
    expect(bubble()).toBeNull();
  });

  it('does not coach when the socket already reported connected before the session list arrived', () => {
    const { coach, status } = mount();
    status('connected');
    status('disconnected');
    coach.setSession(neverConnected);

    expect(pill.textContent).toBe('disconnected');
    expect(bubble()).toBeNull();
  });

  it('restores the plain label when the session list says it connected before', () => {
    const { coach, status } = mount();
    coach.setSession(neverConnected);
    status('disconnected');
    coach.setSession(connectedBefore);

    expect(pill.textContent).toBe('disconnected');
    expect(pill.title).toBe('Reconnect');
    expect(pill.classList.contains('status-first-connect')).toBe(false);
    expect(bubble()).toBeNull();
  });

  it('dismissing the bubble hides only the bubble, and it stays hidden', () => {
    const { coach, status } = mount();
    coach.setSession(neverConnected);
    status('disconnected');

    bubble()!.querySelector<HTMLButtonElement>('.first-connect-hint__close')!.click();
    expect(bubble()).toBeNull();
    expect(pill.textContent).toBe('▶ connect');
    expect(pill.classList.contains('status-first-connect')).toBe(true);
    expect(localStorage.getItem(firstConnectHintDismissedKey(neverConnected.id))).toBe('1');
    expect(connect).not.toHaveBeenCalled();

    status('connecting');
    status('disconnected');
    expect(bubble()).toBeNull();
    expect(pill.textContent).toBe('▶ connect');
  });

  it('a dismissal from an earlier visit keeps the bubble away but not the label', () => {
    localStorage.setItem(firstConnectHintDismissedKey(neverConnected.id), '1');
    const { coach, status } = mount();
    coach.setSession(neverConnected);
    status('disconnected');

    expect(bubble()).toBeNull();
    expect(pill.textContent).toBe('▶ connect');
  });

  it('a dismissal is per session', () => {
    localStorage.setItem(firstConnectHintDismissedKey(99), '1');
    const { coach, status } = mount();
    coach.setSession(neverConnected);
    status('disconnected');

    expect(bubble()).not.toBeNull();
  });

  it('clicking the bubble text connects', () => {
    const { coach, status } = mount();
    coach.setSession(neverConnected);
    status('disconnected');

    bubble()!.querySelector<HTMLButtonElement>('.first-connect-hint__text')!.click();
    expect(connect).toHaveBeenCalledTimes(1);
  });

  it('does not pulse under prefers-reduced-motion', () => {
    reducedMotion = true;
    const { coach, status } = mount();
    coach.setSession(neverConnected);
    status('disconnected');

    expect(pill.textContent).toBe('▶ connect');
    expect(pill.classList.contains('status-first-connect')).toBe(true);
    expect(pill.classList.contains('status-first-connect_pulse')).toBe(false);
    expect(bubble()).not.toBeNull();
  });

  it('reads prefers-reduced-motion from matchMedia by default', () => {
    const matchMedia = vi.fn((query: string) => ({ matches: query.includes('prefers-reduced-motion') }));
    vi.stubGlobal('matchMedia', matchMedia);
    try {
      const coach = createFirstConnectCoach({ pill, locale: () => locale, connect });
      rendererStatus(pill, 'disconnected');
      coach.setStatus('disconnected');
      coach.setSession(neverConnected);
      expect(matchMedia).toHaveBeenCalledWith('(prefers-reduced-motion: reduce)');
      expect(pill.classList.contains('status-first-connect_pulse')).toBe(false);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it('pulses only the first time the prompt appears on a page', () => {
    const { coach, status } = mount();
    coach.setSession(neverConnected);
    status('disconnected');
    expect(pill.classList.contains('status-first-connect_pulse')).toBe(true);

    // A failed connect, or the socket reconnect loop, flips the status back and
    // forth; the pill must not keep pulsing every time.
    status('connecting');
    expect(pill.classList.contains('status-first-connect_pulse')).toBe(false);
    status('disconnected');
    expect(pill.textContent).toBe('▶ connect');
    expect(pill.classList.contains('status-first-connect_pulse')).toBe(false);
  });

  it('names the session by its address when it has no name', () => {
    const { coach, status } = mount();
    coach.setSession({ ...neverConnected, name: '  ' });
    status('disconnected');

    expect(bubble()!.textContent).toContain('Click to connect to mud.test.invalid:4000');
  });
});
