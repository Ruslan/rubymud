import { describe, expect, it } from 'vitest';
import { formatMapImportConflict, formatMapImportWarning, importFailureMessage, isMapImportWarningSevere, mapArchiveFileError, MapSetListRevision } from './mapSets';

describe('map-set upload helpers', () => {
  it('accepts ZIP filenames case-insensitively and rejects every other extension', () => {
    expect(mapArchiveFileError(new File(['zip'], 'world.ZIP'))).toBe('');
    expect(mapArchiveFileError(new File(['rar'], 'world.rar'))).toBe('Only .zip map archives are supported.');
    expect(mapArchiveFileError(null)).toBe('Choose a ZIP archive.');
  });

  it('shows the structured import error text when the server supplied one', () => {
    expect(importFailureMessage({ error: 'duplicate rooms', conflicts: [] }, 'upload failed')).toBe('duplicate rooms');
    expect(importFailureMessage({}, 'upload failed')).toBe('upload failed');
  });

  it('formats only room conflicts with coordinates and retains both source labels', () => {
    expect(formatMapImportConflict({ kind: 'duplicate_zone', zone: 'A', x: 0, y: 0, l: 0, source: 'one.mm2', other_source: 'two.mm2' }))
      .toBe('duplicate_zone - A - first: one.mm2 - again: two.mm2');
    expect(formatMapImportConflict({ kind: 'duplicate_room', zone: 'A', x: 2, y: -1, l: 4, source: 'one.mm2', other_source: 'two.mm2' }))
      .toBe('duplicate_room - A - (2, -1, 4) - first: one.mm2 - again: two.mm2');
  });

  it('names the conflict kinds of a refused archive', () => {
    expect(formatMapImportConflict({ kind: 'empty_zone', zone: 'A', x: 0, y: 0, l: 0, source: 'a.mm2' }))
      .toBe('empty_zone - A - a.mm2');
    expect(formatMapImportConflict({ kind: 'invalid_zone', zone: 'A?B', x: 0, y: 0, l: 0, source: 'A?B.mm2' }))
      .toBe('invalid_zone - A?B - A?B.mm2');
    expect(formatMapImportConflict({ kind: 'something_new', x: 0, y: 0, l: 0 })).toBe('something_new');
  });

  it('formats skipped-file warnings with the kept and skipped sources', () => {
    expect(formatMapImportWarning({ kind: 'empty_zone', zone: 'A', source: 'A.mm2 [entry 1 ab]' }))
      .toBe('A.mm2 [entry 1 ab]: no rooms, skipped');
    expect(formatMapImportWarning({ kind: 'duplicate_zone', zone: 'A', source: 'A.mm2', rooms: 12, other_source: 'A .mm2', other_rooms: 1 }))
      .toBe('zone A: imported A.mm2 (12 rooms), skipped A .mm2 (1 room); the files differ');
    expect(formatMapImportWarning({ kind: 'identical_zone', zone: 'A', source: 'A.mm2', other_source: 'A .mm2' }))
      .toBe('zone A: A .mm2 is a copy of A.mm2; the file was imported once');
    expect(formatMapImportWarning({ kind: 'something_new', zone: 'A', source: 'A.mm2' })).toBe('something_new - A - A.mm2');
  });

  it('marks only a skipped differing copy as a warning', () => {
    expect(isMapImportWarningSevere({ kind: 'duplicate_zone' })).toBe(true);
    expect(isMapImportWarningSevere({ kind: 'identical_zone' })).toBe(false);
    expect(isMapImportWarningSevere({ kind: 'empty_zone' })).toBe(false);
  });

  it('ignores a stale list response after a newer refresh starts', () => {
    const revision = new MapSetListRevision();
    const first = revision.begin();
    const second = revision.begin();
    expect(revision.isCurrent(first)).toBe(false);
    expect(revision.isCurrent(second)).toBe(true);
  });
});
