import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { SubPreviews, type SubPreviewRequest } from './subPreviews';

const labels = () => ({ pending: '…', gagged: '(gagged)', invalid: '(invalid)', unavailable: '(unavailable)' });

function request(over: Partial<SubPreviewRequest> = {}): SubPreviewRequest {
  return { syntax: 'pattern', pattern: '%1 arrives', replacement: '%1 comes', is_gag: false, sample: 'Mira arrives', ...over };
}

async function settle() {
  await vi.advanceTimersByTimeAsync(200);
}

describe('SubPreviews', () => {
  let now = 0;
  beforeEach(() => {
    vi.useFakeTimers();
    now = 0;
  });
  afterEach(() => vi.useRealTimers());

  function make(fetchPreview: (r: SubPreviewRequest) => Promise<any>, maxEntries = 200) {
    const updates = { count: 0 };
    const previews = new SubPreviews(fetchPreview, () => { updates.count += 1; }, labels, { delay: 150, maxEntries, retryAfterMs: 5000, now: () => now });
    return { previews, updates };
  }

  it('debounces typing: one request per slot once the typing pauses', async () => {
    const fetchPreview = vi.fn(async (r: SubPreviewRequest) => ({ syntax: r.syntax, regex: '', valid: true, matched: true, result: `${r.sample}!` }));
    const { previews, updates } = make(fetchPreview);

    for (const sample of ['M', 'Mi', 'Mir', 'Mira']) {
      expect(previews.text('editor', request({ sample }))).toBe('…');
      expect(previews.text('row:1', request({ sample, pattern: '%1 leaves' }))).toBe('…');
      await vi.advanceTimersByTimeAsync(50);
    }
    expect(fetchPreview).not.toHaveBeenCalled();
    await settle();

    expect(fetchPreview).toHaveBeenCalledTimes(2);
    expect(fetchPreview.mock.calls.map(([r]) => r.sample)).toEqual(['Mira', 'Mira']);
    expect(updates.count).toBe(2);
    expect(previews.text('editor', request({ sample: 'Mira' }))).toBe('Mira!');

    // While the next answer is debounced, the slot keeps its last answer.
    expect(previews.text('editor', request({ sample: 'Miras' }))).toBe('Mira!');
    // A cached answer is not asked for again.
    await settle();
    expect(previews.text('editor', request({ sample: 'Mira' }))).toBe('Mira!');
    await settle();
    expect(fetchPreview).toHaveBeenCalledTimes(3);
  });

  it('labels gags and invalid patterns, and shows the sample for an empty pattern', async () => {
    const fetchPreview = vi.fn(async (r: SubPreviewRequest) => (
      r.is_gag ? { syntax: r.syntax, regex: '', valid: true, matched: true, gagged: true } : { syntax: r.syntax, regex: '', valid: false, error: 'bad' }
    ));
    const { previews } = make(fetchPreview);
    previews.text('a', request({ is_gag: true }));
    previews.text('b', request({ pattern: '%1 %1' }));
    await settle();
    expect(previews.text('a', request({ is_gag: true }))).toBe('(gagged)');
    expect(previews.text('b', request({ pattern: '%1 %1' }))).toBe('(invalid)');
    expect(previews.text('c', request({ pattern: '  ' }))).toBe('Mira arrives');
  });

  it('bounds the cache, dropping the least recently used answer', async () => {
    const fetchPreview = vi.fn(async (r: SubPreviewRequest) => ({ syntax: r.syntax, regex: '', valid: true, result: r.sample }));
    const { previews } = make(fetchPreview, 3);
    for (let i = 0; i < 5; i += 1) {
      previews.text(`row:${i}`, request({ sample: `s${i}` }));
    }
    await settle();
    expect(previews.size).toBe(3);
    expect(fetchPreview).toHaveBeenCalledTimes(5);
    // s0 and s1 were evicted and are asked for again; s4 is still known.
    previews.text('row:4', request({ sample: 's4' }));
    previews.text('row:0', request({ sample: 's0' }));
    await settle();
    expect(fetchPreview).toHaveBeenCalledTimes(6);
    expect(fetchPreview.mock.calls[5]![0].sample).toBe('s0');
  });

  it('remembers a failure only briefly, then asks again', async () => {
    let up = false;
    const fetchPreview = vi.fn(async (r: SubPreviewRequest) => {
      if (!up) throw new Error('offline');
      return { syntax: r.syntax, regex: '', valid: true, result: 'Mira comes' };
    });
    const { previews } = make(fetchPreview);
    previews.text('editor', request());
    await settle();
    expect(previews.text('editor', request())).toBe('(unavailable)');
    await settle();
    expect(fetchPreview).toHaveBeenCalledTimes(1);

    up = true;
    now = 6000;
    expect(previews.text('editor', request())).toBe('(unavailable)');
    await settle();
    expect(fetchPreview).toHaveBeenCalledTimes(2);
    expect(previews.text('editor', request())).toBe('Mira comes');
  });

  it('asks again after clear, or when the variables it depends on change', async () => {
    const fetchPreview = vi.fn(async (r: SubPreviewRequest) => ({ syntax: r.syntax, regex: '', valid: true, result: 'x' }));
    const { previews } = make(fetchPreview);
    previews.text('row:1', request(), 'vars-1');
    await settle();
    previews.text('row:1', request(), 'vars-1');
    await settle();
    expect(fetchPreview).toHaveBeenCalledTimes(1);
    previews.text('row:1', request(), 'vars-2');
    await settle();
    expect(fetchPreview).toHaveBeenCalledTimes(2);
    previews.clear();
    expect(previews.text('row:1', request(), 'vars-2')).toBe('x');
    await settle();
    expect(fetchPreview).toHaveBeenCalledTimes(3);
  });
});
