import { describe, expect, it } from 'vitest';
import { canonicalExits, sameRoomText } from './exitsNotation';

describe('canonicalExits', () => {
  it('writes the stored and the live notation the same way', () => {
    expect(canonicalExits('N S E W')).toBe('N S E W');
    expect(canonicalExits('north east south west')).toBe('N S E W');
    expect(canonicalExits('north east south west northeast southeast southwest northwest')).toBe(canonicalExits('N S E W NE NW SE SW'));
  });
  it('keeps doors and words that are not directions', () => {
    expect(canonicalExits('north south west (east)')).toBe('N S (E) W');
    expect(canonicalExits('north west tree')).toBe('N W tree');
    expect(canonicalExits('none')).toBe('none');
    expect(canonicalExits('')).toBe('none');
  });
});

describe('sameRoomText', () => {
  it('ignores whitespace only', () => {
    expect(sameRoomText('A  lane\nbends.', 'A lane bends.')).toBe(true);
    expect(sameRoomText('A lane bends.', 'A lane turns.')).toBe(false);
  });
});
