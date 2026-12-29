import { memo, useCallback, useEffect, useLayoutEffect, useMemo, useReducer, useRef, useState, type KeyboardEvent, type ReactElement, type ReactNode, type Ref } from "react";
import { useImperativeHandle } from "react";

export interface ListRow {
  key: string;
}
export interface ListSection<R extends ListRow> {
  id: string;
  count: number;
  rows: readonly R[];
}

export interface ListHandle {
  /** Moves the focus to the first row. False when the list is empty. */
  enter(): boolean;
  /** Scrolls to the first of these rows, unless one of them can be seen already. */
  reveal(keys: readonly string[]): void;
}

interface Props<R extends ListRow> {
  sections: readonly ListSection<R>[];
  title: (section: ListSection<R>) => string;
  countText: (section: ListSection<R>) => string;
  /** Text for a screen reader when the list is long. */
  label: string;
  renderRow: (row: R, active: boolean) => ReactNode;
  /** Left and right arrow. True when the row used it. */
  onExpand: (row: R, open: boolean) => boolean;
  /** Up from the first row. */
  onLeave: () => void;
  ref?: Ref<ListHandle>;
}

const OVERSCAN = 6;

/**
 * A long grouped list. Only the rows near the visible part exist, their real
 * heights are measured, and the group titles stick to the top. One row at a
 * time can take the Tab key and the arrow keys move between all of them, also
 * the ones that do not exist yet.
 */
export function AccessibleLocationList<R extends ListRow>({ sections, title, countText, label, renderRow, onExpand, onLeave, ref }: Props<R>): ReactElement {
  const scroller = useRef<HTMLDivElement>(null);
  const heights = useRef(new Map<string, number>());
  const [version, remeasured] = useReducer((n: number) => n + 1, 0);
  const [view, setView] = useState({ top: 0, height: 800 });
  const [active, setActive] = useState<string | null>(null);
  const wantsFocus = useRef<string | null>(null);

  // Sizes follow the text size of the page, until the real height is known.
  const unit = useMemo(() => Number.parseFloat(getComputedStyle(document.documentElement).fontSize) / 16 || 1, []);
  const rowHeight = 56 * unit;
  const headHeight = 36 * unit;

  const layout = useMemo(() => {
    void version;
    const flat: { key: string; row: R; section: number; index: number; top: number }[] = [];
    let y = 0;
    const parts = sections.map((section, s) => {
      const top = y;
      const offsets = new Float64Array(section.rows.length + 1);
      let inner = 0;
      section.rows.forEach((row, i) => {
        offsets[i] = inner;
        flat.push({ key: row.key, row, section: s, index: i, top: top + headHeight + inner });
        inner += heights.current.get(row.key) ?? rowHeight;
      });
      offsets[section.rows.length] = inner;
      y += headHeight + inner;
      return { section, top, offsets, height: headHeight + inner };
    });
    return { parts, flat, at: new Map(flat.map((f, i) => [f.key, i])), total: y };
  }, [sections, version, rowHeight, headHeight]);
  const layoutRef = useRef(layout);

  /** True while a row has the focus. React tells of no blur when it removes the row. */
  const held = useRef(false);
  const leave = useRef(onLeave);
  leave.current = onLeave;
  // With the last row the list goes too, for example with the last favorite.
  useEffect(() => () => void (held.current && leave.current()), []);

  // Rows above may appear, go or change their height. What the person reads stays in place.
  const anchor = useRef<{ key: string; delta: number } | null>(null);
  useLayoutEffect(() => {
    const box = scroller.current;
    const before = layoutRef.current;
    layoutRef.current = layout;
    if (!box || before === layout || !anchor.current || box.scrollTop < 1) return;
    const i = layout.at.get(anchor.current.key);
    if (i === undefined) return;
    const wanted = layout.flat[i]!.top + anchor.current.delta;
    if (Math.abs(wanted - box.scrollTop) > 0.5) box.scrollTop = wanted;
  }, [layout]);

  const onScroll = useCallback(() => {
    const box = scroller.current;
    if (!box) return;
    const top = box.scrollTop;
    const { flat } = layoutRef.current;
    let low = 0;
    let high = flat.length - 1;
    while (low < high) {
      const middle = (low + high) >> 1;
      if (flat[middle]!.top + 1 < top + headHeight) low = middle + 1;
      else high = middle;
    }
    const first = flat[low];
    anchor.current = first ? { key: first.key, delta: top - first.top } : null;
    // React renders only when another half page comes into view.
    const step = rowHeight * 3;
    const next = Math.floor(top / step) * step;
    setView((old) => (old.top === next && old.height === box.clientHeight ? old : { top: next, height: box.clientHeight }));
  }, [headHeight, rowHeight]);

  useEffect(() => {
    const box = scroller.current;
    if (!box) return undefined;
    const observer = new ResizeObserver(onScroll);
    observer.observe(box);
    return () => observer.disconnect();
  }, [onScroll]);

  const sizes = useMemo(
    () =>
      new ResizeObserver((entries) => {
        let changed = false;
        for (const entry of entries) {
          const element = entry.target as HTMLElement;
          const key = element.dataset["key"];
          if (!key || !element.isConnected) continue;
          const height = element.offsetHeight;
          if (height > 0 && Math.abs((heights.current.get(key) ?? rowHeight) - height) > 0.5) {
            heights.current.set(key, height);
            changed = true;
          }
        }
        if (changed) remeasured();
      }),
    [rowHeight],
  );
  useEffect(() => () => sizes.disconnect(), [sizes]);

  const reveal = useCallback(
    (key: string) => {
      const box = scroller.current;
      const { flat, at } = layoutRef.current;
      const i = at.get(key);
      if (!box || i === undefined) return;
      const top = flat[i]!.top;
      const height = heights.current.get(key) ?? rowHeight;
      if (top < box.scrollTop + headHeight) box.scrollTop = top - headHeight;
      else if (top + height > box.scrollTop + box.clientHeight) box.scrollTop = top + height - box.clientHeight;
    },
    [headHeight, rowHeight],
  );

  const focusKey = useCallback(
    (key: string) => {
      wantsFocus.current = key;
      reveal(key);
      setActive(key);
      onScroll();
    },
    [reveal, onScroll],
  );
  // Another window can remove the row that has the focus. Its neighbour takes it, or the keyboard would start again at the top of the page.
  const known = useRef(layout);
  useLayoutEffect(() => {
    const before = known.current;
    known.current = layout;
    if (!held.current || active === null || layout.at.has(active)) return;
    const next = layout.flat[Math.min(before.at.get(active) ?? 0, layout.flat.length - 1)];
    if (next) focusKey(next.key);
  }, [layout, active, focusKey]);
  useLayoutEffect(() => {
    const key = wantsFocus.current;
    if (key === null) return;
    const row = scroller.current?.querySelector<HTMLElement>(`[data-key="${CSS.escape(key)}"] [data-row]`);
    if (!row) return;
    wantsFocus.current = null;
    row.focus({ preventScroll: true });
  });

  useImperativeHandle(
    ref,
    () => ({
      enter() {
        const { flat, at } = layoutRef.current;
        const target = active !== null && at.has(active) ? active : flat[0]?.key;
        if (!target) return false;
        focusKey(target);
        return true;
      },
      reveal(keys) {
        const box = scroller.current;
        const { flat, at } = layoutRef.current;
        const known = keys.filter((key) => at.has(key));
        if (!box || !known[0]) return;
        const seen = known.some((key) => {
          const top = flat[at.get(key)!]!.top;
          return top >= box.scrollTop + headHeight - 1 && top + rowHeight <= box.scrollTop + box.clientHeight + 1;
        });
        if (!seen) reveal(known[0]);
      },
    }),
    [active, focusKey, reveal, headHeight, rowHeight],
  );

  const onKeyDown = (event: KeyboardEvent<HTMLDivElement>): void => {
    const key = (event.target as HTMLElement).closest<HTMLElement>("[data-key]")?.dataset["key"];
    if (!key || event.altKey || event.ctrlKey || event.metaKey) return;
    const { flat, at } = layout;
    const i = at.get(key);
    if (i === undefined) return;
    const page = Math.max(1, Math.floor(view.height / rowHeight) - 1);
    const move = (to: number): void => {
      event.preventDefault();
      focusKey(flat[Math.max(0, Math.min(flat.length - 1, to))]!.key);
    };
    if (event.key === "ArrowDown") move(i + 1);
    else if (event.key === "ArrowUp") {
      if (i === 0) {
        event.preventDefault();
        onLeave();
      } else move(i - 1);
    } else if (event.key === "Home") move(0);
    else if (event.key === "End") move(flat.length - 1);
    else if (event.key === "PageDown") move(i + page);
    else if (event.key === "PageUp") move(i - page);
    else if (event.key === "ArrowRight" || event.key === "ArrowLeft") {
      if (onExpand(flat[i]!.row, event.key === "ArrowRight")) event.preventDefault();
    }
  };

  const tabStop = active !== null && layout.at.has(active) ? active : (layout.flat[0]?.key ?? null);
  const from = view.top - OVERSCAN * rowHeight;
  const to = view.top + view.height + (OVERSCAN + 3) * rowHeight;

  return (
    <div ref={scroller} className="places__scroll" role="group" aria-label={label} onScroll={onScroll} onKeyDown={onKeyDown} onFocus={() => void (held.current = true)} onBlur={() => void (held.current = false)}>
      {layout.parts.map(({ section, top, offsets, height }) => {
        const first = top + headHeight;
        const visible: number[] = [];
        if (first < to && top + height > from) {
          let low = 0;
          let high = section.rows.length - 1;
          while (low < high) {
            const middle = (low + high) >> 1;
            if (first + offsets[middle + 1]! < from) low = middle + 1;
            else high = middle;
          }
          for (let i = low; i < section.rows.length && first + offsets[i]! < to; i++) visible.push(i);
        }
        // The row with the focus stays, or the focus would be lost while scrolling.
        const own = tabStop === null ? -1 : section.rows.findIndex((row) => row.key === tabStop);
        if (own >= 0 && !visible.includes(own)) visible.push(own);
        return (
          <section key={section.id} className="places__group" style={{ height }} aria-labelledby={`group-${section.id}`}>
            <h2 className="places__head" id={`group-${section.id}`}>
              <span>{title(section)}</span>
              <span className="cv-num">{countText(section)}</span>
            </h2>
            <ul className="places__rows">
              {visible
                .sort((a, b) => a - b)
                .map((i) => {
                  const row = section.rows[i]!;
                  return (
                    <Item key={row.key} id={row.key} top={offsets[i]!} position={i + 1} size={section.rows.length} sizes={sizes} onActive={setActive}>
                      {renderRow(row, row.key === tabStop)}
                    </Item>
                  );
                })}
            </ul>
          </section>
        );
      })}
    </div>
  );
}

const Item = memo(function Item({ id, top, position, size, sizes, onActive, children }: { id: string; top: number; position: number; size: number; sizes: ResizeObserver; onActive: (key: string) => void; children: ReactNode }): ReactElement {
  const element = useRef<HTMLLIElement>(null);
  useEffect(() => {
    const own = element.current;
    if (!own) return undefined;
    sizes.observe(own);
    return () => sizes.unobserve(own);
  }, [sizes]);
  return (
    <li ref={element} className="places__item" data-key={id} style={{ transform: `translateY(${top}px)` }} aria-posinset={position} aria-setsize={size} onFocus={() => onActive(id)}>
      {children}
    </li>
  );
});
