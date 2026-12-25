// The room format a session for a given MUD server starts with. The table
// itself lives on the server (go/internal/mapref, hostFormats) and reaches the
// UI as `hosts` on the builtin entries of GET /api/mapper-profiles, so adding a
// server never touches this file.

/** A format entry as /api/mapper-profiles lists it (only what this needs). */
export interface HostedFormat {
  ref: string;
  /** Normalized hosts whose new sessions default to this format. */
  hosts?: string[] | null;
}

/** Must match mapref.NormalizeHost: trimmed, lower case, no trailing dot, no leading "www.". */
export function normalizeHost(host: string): string {
  const h = host.trim().toLowerCase().replace(/\.$/, '');
  return h.startsWith('www.') ? h.slice(4) : h;
}

/** The format the host defaults to, or undefined for a host with no entry. */
export function formatForHost(host: string, formats: readonly HostedFormat[]): string | undefined {
  const key = normalizeHost(host);
  if (!key) return undefined;
  return formats.find((format) => format.hosts?.includes(key))?.ref;
}
