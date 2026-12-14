import { settingsMapperI18n, type SettingsMapperI18n } from './mapperI18n';

export function mapArchiveFileError(file: File | null | undefined, i18n: SettingsMapperI18n = settingsMapperI18n): string {
  if (!file) return i18n.t('chooseZip');
  if (!file.name.toLowerCase().endsWith('.zip')) return i18n.t('onlyZip');
  return '';
}

export function importFailureMessage(payload: unknown, fallback: string): string {
  if (payload && typeof payload === 'object' && 'error' in payload && typeof payload.error === 'string' && payload.error) {
    return payload.error;
  }
  return fallback;
}

export function formatMapImportConflict(conflict: {
  kind: string;
  zone?: string;
  x: number;
  y: number;
  l: number;
  source?: string;
  other_source?: string;
}, i18n: SettingsMapperI18n = settingsMapperI18n): string {
  const kinds: Record<string, string> = {
    duplicate_zone: i18n.t('duplicateZone'),
    duplicate_room: i18n.t('duplicateRoom'),
    empty_zone: i18n.t('emptyZone'),
    invalid_zone: i18n.t('invalidZone'),
  };
  const parts = [kinds[conflict.kind] ?? conflict.kind];
  if (conflict.zone) parts.push(conflict.zone);
  // Coordinates identify a room collision. A duplicate zone has no meaningful
  // room coordinate, and showing its zero-value tuple is misleading.
  if (conflict.kind === 'duplicate_room') parts.push(`(${conflict.x}, ${conflict.y}, ${conflict.l})`);
  // "first"/"again" only make sense for a pair; a conflict about one file
  // (empty_zone, invalid_zone) names it plainly.
  if (conflict.source && !conflict.other_source) parts.push(conflict.source);
  else if (conflict.source) parts.push(i18n.t('conflictFirst', { source: conflict.source }));
  if (conflict.other_source) parts.push(i18n.t('conflictAgain', { source: conflict.other_source }));
  return parts.join(' - ');
}

// A warning names a .mm2 file the import skipped while importing the rest of
// the archive. For a duplicate, source is the kept file and other_source the
// skipped one; rooms and other_rooms are their room counts.
export function formatMapImportWarning(warning: {
  kind: string;
  zone?: string;
  source?: string;
  rooms?: number;
  other_source?: string;
  other_rooms?: number;
}, i18n: SettingsMapperI18n = settingsMapperI18n): string {
  const values = {
    zone: warning.zone ?? '', source: warning.source ?? '', other: warning.other_source ?? '',
    rooms: i18n.plural('room', warning.rooms ?? 0), otherRooms: i18n.plural('room', warning.other_rooms ?? 0),
  };
  if (warning.kind === 'empty_zone') return i18n.t('warningEmptyZone', values);
  if (warning.kind === 'duplicate_zone') return i18n.t('warningDuplicateZone', values);
  if (warning.kind === 'identical_zone') return i18n.t('warningIdenticalZone', values);
  return [warning.kind, warning.zone, warning.source, warning.other_source].filter(Boolean).join(' - ');
}

// A skipped file whose contents differed from the imported one: the user may
// have wanted it, so the summary shows it as a warning, not a note.
export function isMapImportWarningSevere(warning: { kind: string }): boolean {
  return warning.kind === 'duplicate_zone';
}

export class MapSetListRevision {
  private revision = 0;

  begin(): number {
    this.revision += 1;
    return this.revision;
  }

  isCurrent(request: number): boolean {
    return request === this.revision;
  }
}
