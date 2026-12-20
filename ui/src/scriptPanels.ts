// Lua script panels (PROTOTYPE, branch proto/lua). The server sends a frame —
// data, never HTML — as `script_panels`; every pane showing the reserved
// `~panels` buffer draws it. Cells: text, bar, badge, button, stat; blocks:
// grid (a table with a header row), flex (wrapped cards), lines (text rows).

export const PANELS_BUFFER = "~panels";

type Cell =
  | string
  | number
  | { t: "text"; v: string; level?: string }
  | { t: "bar"; v: number; max: number; level?: string; label?: string }
  | { t: "badge"; v: string; level?: string }
  | { t: "button"; v: string; cmd: string; level?: string }
  | { t: "stat"; v: string; label?: string; level?: string };

interface Block {
  block: "grid" | "flex" | "lines";
  title?: string;
  columns?: Cell[];
  rows?: Cell[][];
  items?: Cell[];
}

export interface PanelsFrame {
  panels: Array<{ name: string; blocks: Block[] }>;
}

export class ScriptPanelsView {
  readonly root: HTMLElement;
  private readonly send: (command: string) => void;

  constructor(send: (command: string) => void) {
    this.send = send;
    this.root = document.createElement("div");
    this.root.className = "script-panels";
    this.root.dataset["testid"] = "script-panels";
    this.setFrame(null);
  }

  setFrame(frame: PanelsFrame | null): void {
    this.root.replaceChildren();
    if (!frame || !frame.panels?.length) {
      const empty = document.createElement("div");
      empty.className = "script-panels__empty";
      empty.textContent = "Lua: нет панелей";
      this.root.appendChild(empty);
      return;
    }
    for (const panel of frame.panels) {
      const box = document.createElement("section");
      box.className = "script-panel";
      box.dataset["panel"] = panel.name;
      const head = document.createElement("h3");
      head.className = "script-panel__name";
      head.textContent = panel.name;
      box.appendChild(head);
      for (const block of Array.isArray(panel.blocks) ? panel.blocks : []) {
        box.appendChild(this.renderBlock(block));
      }
      this.root.appendChild(box);
    }
  }

  private renderBlock(block: Block): HTMLElement {
    const wrap = document.createElement("div");
    wrap.className = `script-block script-block_${block.block}`;
    if (block.title) {
      const t = document.createElement("div");
      t.className = "script-block__title";
      t.textContent = block.title;
      wrap.appendChild(t);
    }
    if (block.block === "grid") {
      const table = document.createElement("table");
      table.className = "script-grid";
      if (block.columns?.length) {
        const tr = document.createElement("tr");
        for (const c of block.columns) {
          const th = document.createElement("th");
          th.appendChild(this.renderCell(c));
          tr.appendChild(th);
        }
        table.appendChild(tr);
      }
      for (const row of block.rows ?? []) {
        const tr = document.createElement("tr");
        for (const c of Array.isArray(row) ? row : []) {
          const td = document.createElement("td");
          td.appendChild(this.renderCell(c));
          tr.appendChild(td);
        }
        table.appendChild(tr);
      }
      wrap.appendChild(table);
    } else if (block.block === "flex") {
      const flex = document.createElement("div");
      flex.className = "script-flex";
      for (const c of block.items ?? []) flex.appendChild(this.renderCell(c));
      wrap.appendChild(flex);
    } else {
      for (const c of block.items ?? []) {
        const line = document.createElement("div");
        line.className = "script-line";
        line.appendChild(this.renderCell(c));
        wrap.appendChild(line);
      }
    }
    return wrap;
  }

  private renderCell(cell: Cell): HTMLElement {
    const el = document.createElement("span");
    if (typeof cell === "string" || typeof cell === "number") {
      el.textContent = String(cell);
      return el;
    }
    if (!cell || typeof cell !== "object") return el;
    if (cell.level) el.dataset["level"] = cell.level;
    switch (cell.t) {
      case "bar": {
        el.className = "script-bar";
        const max = cell.max > 0 ? cell.max : 100;
        const pct = Math.max(0, Math.min(100, (cell.v / max) * 100));
        const fill = document.createElement("span");
        fill.className = "script-bar__fill";
        fill.style.width = `${pct}%`;
        const label = document.createElement("span");
        label.className = "script-bar__label";
        label.textContent = cell.label ?? `${Math.round(cell.v)}/${Math.round(max)}`;
        el.append(fill, label);
        return el;
      }
      case "badge":
        el.className = "script-badge";
        el.textContent = cell.v;
        return el;
      case "button": {
        const btn = document.createElement("button");
        btn.type = "button";
        btn.className = "script-button";
        if (cell.level) btn.dataset["level"] = cell.level;
        btn.textContent = cell.v;
        const command = cell.cmd;
        btn.addEventListener("click", () => this.send(command));
        return btn;
      }
      case "stat": {
        el.className = "script-stat";
        const v = document.createElement("span");
        v.className = "script-stat__value";
        v.textContent = cell.v;
        el.appendChild(v);
        if (cell.label) {
          const l = document.createElement("span");
          l.className = "script-stat__label";
          l.textContent = cell.label;
          el.appendChild(l);
        }
        return el;
      }
      default:
        el.className = "script-text";
        el.textContent = String((cell as { v?: unknown }).v ?? "");
        return el;
    }
  }
}
