// Substitution previews for the Settings list, asked of the server, which runs
// the live matcher (the browser's RegExp is not Go's and knows nothing of
// simple patterns, capture numbering or $vars).
//
// Each place that shows a preview is a slot (a list row, the new-rule form,
// the inline editor). A slot asks for its current request on every render;
// requests are debounced, so typing in the sample or the pattern sends one
// request per slot once the typing pauses, not one per keystroke. Answers are
// cached, the cache is bounded, and a failure is remembered only briefly so a
// server that comes back is asked again.

import type { PatternPreview, PatternSyntax } from './types';

export interface SubPreviewRequest {
  syntax: PatternSyntax;
  pattern: string;
  replacement: string;
  is_gag: boolean;
  sample: string;
  session_id?: number | undefined;
}

export interface SubPreviewLabels {
  pending: string;
  gagged: string;
  invalid: string;
  unavailable: string;
}

export interface SubPreviewOptions {
  delay?: number;
  maxEntries?: number;
  retryAfterMs?: number;
  now?: () => number;
}

interface Entry {
  text: string;
  failedAt?: number;
}

export class SubPreviews {
  private cache = new Map<string, Entry>();
  private pending = new Set<string>();
  private wanted = new Map<string, { key: string; request: SubPreviewRequest }>();
  private lastText = new Map<string, string>();
  private timer: ReturnType<typeof setTimeout> | undefined;
  private readonly delay: number;
  private readonly maxEntries: number;
  private readonly retryAfterMs: number;
  private readonly now: () => number;

  constructor(
    private readonly fetchPreview: (request: SubPreviewRequest) => Promise<PatternPreview>,
    private readonly onUpdate: () => void,
    private readonly labels: () => SubPreviewLabels,
    options: SubPreviewOptions = {},
  ) {
    this.delay = options.delay ?? 150;
    this.maxEntries = options.maxEntries ?? 200;
    this.retryAfterMs = options.retryAfterMs ?? 5000;
    this.now = options.now ?? (() => Date.now());
  }

  // text is the preview to show in slot for request: the answer when known,
  // otherwise the slot's previous answer (or a pending mark) while the
  // request waits for the debounce.
  text(slot: string, request: SubPreviewRequest, extraKey = ''): string {
    if (!request.pattern.trim()) return request.sample;
    const key = JSON.stringify([request, extraKey]);
    const hit = this.cache.get(key);
    if (hit && !(hit.failedAt !== undefined && this.now() - hit.failedAt >= this.retryAfterMs)) {
      // Most recently used goes last, so the oldest is evicted first.
      this.cache.delete(key);
      this.cache.set(key, hit);
      this.lastText.set(slot, hit.text);
      return hit.text;
    }
    if (!this.pending.has(key)) {
      this.wanted.set(slot, { key, request });
      this.schedule();
    }
    return this.lastText.get(slot) ?? this.labels().pending;
  }

  // clear forgets every answer (the session's variables may have changed);
  // slots keep showing their last answer until the new one arrives.
  clear(): void {
    this.cache.clear();
  }

  get size(): number {
    return this.cache.size;
  }

  private schedule(): void {
    if (this.timer) clearTimeout(this.timer);
    this.timer = setTimeout(() => this.flush(), this.delay);
  }

  private flush(): void {
    this.timer = undefined;
    const batch = [...this.wanted.values()];
    this.wanted.clear();
    for (const { key, request } of batch) {
      if (this.pending.has(key)) continue;
      this.pending.add(key);
      this.fetchPreview(request)
        .then((preview) => {
          const labels = this.labels();
          const text = !preview.valid ? labels.invalid : (preview.gagged ? labels.gagged : (preview.result ?? ''));
          this.store(key, { text });
        })
        .catch(() => this.store(key, { text: this.labels().unavailable, failedAt: this.now() }))
        .finally(() => {
          this.pending.delete(key);
          this.onUpdate();
        });
    }
  }

  private store(key: string, entry: Entry): void {
    this.cache.delete(key);
    this.cache.set(key, entry);
    while (this.cache.size > this.maxEntries) {
      const oldest = this.cache.keys().next().value;
      if (oldest === undefined) break;
      this.cache.delete(oldest);
    }
  }
}
