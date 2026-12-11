// The pane layout used when none is stored (localStorage "pane-layout").
// In the browser it is one game pane. In the desktop app, a new player's
// first window, the game is on the left and the map is a narrow column on the
// right (with no map yet it shows how to import one).

import { MAP_BUFFER } from './map/pane';

export interface PaneNode {
  id: string;
  buffer: string;
}

export interface ColumnNode {
  id: string;
  panes: PaneNode[];
  rowSizes: number[];
}

export interface Layout {
  columns: ColumnNode[];
  colSizes: number[];
}

export const DESKTOP_MAP_COLUMN_PERCENT = 30;

export function defaultLayout(desktop: boolean, newId: (prefix: string) => string): Layout {
  const column = (buffer: string): ColumnNode => ({
    id: newId('col'),
    panes: [{ id: newId('pane'), buffer }],
    rowSizes: [100],
  });
  if (!desktop) return { columns: [column('main')], colSizes: [100] };
  return {
    columns: [column('main'), column(MAP_BUFFER)],
    colSizes: [100 - DESKTOP_MAP_COLUMN_PERCENT, DESKTOP_MAP_COLUMN_PERCENT],
  };
}
