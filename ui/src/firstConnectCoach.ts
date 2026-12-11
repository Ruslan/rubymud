// A gentle first-connect prompt. A new player does not know that the status
// pill ("disconnected", bottom right) is what connects the game. While the
// page's session has never connected (the session list's last_connected_at is
// null: a database fact, so it survives a new port or origin) and is
// disconnected, the pill reads "▶ connect", pulses a few times and a small
// bubble next to it names the game. Everything goes away on the first
// "connected" status and never comes back. Closing the bubble hides only the
// bubble.

import { interpolate, type Locale } from './i18n';

export interface FirstConnectSession {
  id: number;
  name: string;
  mud_host: string;
  mud_port?: number;
  last_connected_at?: string | null;
}

export interface FirstConnectCoachOptions {
  pill: HTMLElement;
  locale: () => Locale;
  connect: () => void;
  reducedMotion?: () => boolean;
}

export interface FirstConnectCoach {
  setSession(session: FirstConnectSession | undefined): void;
  setStatus(status: string): void;
  refresh(): void;
}

const labels: Record<Locale, { action: string; bubble: string; bubbleAddress: string; dismiss: string }> = {
  en: {
    action: '▶ connect',
    bubble: 'Click to connect to {name} ({host})',
    bubbleAddress: 'Click to connect to {address}',
    dismiss: 'Hide hint',
  },
  ru: {
    action: '▶ подключиться',
    bubble: 'Нажмите, чтобы подключиться к {name} ({host})',
    bubbleAddress: 'Нажмите, чтобы подключиться к {address}',
    dismiss: 'Скрыть подсказку',
  },
};

const activeClass = 'status-first-connect';
const pulseClass = 'status-first-connect_pulse';

export function firstConnectHintDismissedKey(sessionID: number): string {
  return `first-connect-hint-dismissed:${sessionID}`;
}

function prefersReducedMotion(): boolean {
  return typeof window.matchMedia === 'function'
    && window.matchMedia('(prefers-reduced-motion: reduce)').matches;
}

export function createFirstConnectCoach(opts: FirstConnectCoachOptions): FirstConnectCoach {
  const reducedMotion = opts.reducedMotion ?? prefersReducedMotion;
  let session: FirstConnectSession | undefined;
  let status = '';
  let seenConnected = false;
  let wasActive = false;
  let pulsed = false;
  let bubble: HTMLElement | null = null;

  const active = () => Boolean(
    session && session.last_connected_at == null && !seenConnected && status === 'disconnected',
  );
  const dismissed = () => Boolean(
    session && localStorage.getItem(firstConnectHintDismissedKey(session.id)) === '1',
  );

  function bubbleText(label: (typeof labels)[Locale]): string {
    const { name, mud_host: host, mud_port: port } = session!;
    if (name.trim()) return interpolate(label.bubble, { name: name.trim(), host });
    return interpolate(label.bubbleAddress, { address: port ? `${host}:${port}` : host });
  }

  function removeBubble() {
    bubble?.remove();
    bubble = null;
  }

  function renderBubble(label: (typeof labels)[Locale], text: string) {
    if (!bubble) {
      bubble = document.createElement('span');
      bubble.className = 'first-connect-hint';
      bubble.setAttribute('role', 'note');
      const body = document.createElement('button');
      body.type = 'button';
      body.className = 'first-connect-hint__text';
      body.addEventListener('click', () => opts.connect());
      const close = document.createElement('button');
      close.type = 'button';
      close.className = 'first-connect-hint__close';
      close.textContent = '×';
      close.addEventListener('click', () => {
        if (session) localStorage.setItem(firstConnectHintDismissedKey(session.id), '1');
        removeBubble();
      });
      bubble.append(body, close);
      opts.pill.parentElement?.insertBefore(bubble, opts.pill);
    }
    bubble.querySelector('.first-connect-hint__text')!.textContent = text;
    const close = bubble.querySelector<HTMLElement>('.first-connect-hint__close')!;
    close.title = label.dismiss;
    close.setAttribute('aria-label', label.dismiss);
  }

  function render() {
    const pill = opts.pill;
    if (!active()) {
      if (wasActive) {
        // The renderer only rewrites the pill on a status change; when the
        // prompt ends without one, put back what the renderer shows.
        pill.textContent = status;
        pill.title = status === 'disconnected' ? 'Reconnect' : '';
      }
      wasActive = false;
      pill.classList.remove(activeClass, pulseClass);
      removeBubble();
      return;
    }

    const label = labels[opts.locale()] ?? labels.en;
    const text = bubbleText(label);
    wasActive = true;
    pill.textContent = label.action;
    pill.title = text;
    pill.classList.add(activeClass);
    // Pulse once per page: a failed connect or the socket's reconnect loop
    // must not keep the pill blinking.
    if (!pulsed && !reducedMotion()) pill.classList.add(pulseClass);
    pulsed = true;

    if (dismissed()) removeBubble();
    else renderBubble(label, text);
  }

  return {
    setSession(next) {
      session = next;
      render();
    },
    setStatus(next) {
      status = next;
      if (next === 'connected') seenConnected = true;
      if (next !== 'disconnected') opts.pill.classList.remove(pulseClass);
      render();
    },
    refresh: render,
  };
}
