import { useEffect, useMemo, useRef, useState, type KeyboardEvent, type PointerEvent, type ReactElement } from "react";
import type { Lang } from "@cavevpn/ui";
import { formatClock, formatDateTime, formatNumber, formatRate, formatTime } from "../lib/format";
import { texts } from "../lib/text";
import { useText } from "../app";
import { niceMax, segments, type RatePoint, type Traffic } from "./series";

const T = texts({
  rx: ["Λήψη", "Download"],
  tx: ["Αποστολή", "Upload"],
  gap: ["Χωρίς μέτρηση", "No sample"],
  label: ["Ταχύτητα λήψης και αποστολής. Τα βέλη δείχνουν κάθε μέτρηση, ο πίνακας παρακάτω έχει τις ίδιες τιμές.", "Download and upload speed. Arrow keys show each sample, and the table below has the same values."],
  unit: ["Mbps", "Mbps"],
});

const HEIGHT = 240;
const PAD = { top: 22, right: 8, bottom: 24, left: 48 };
const TO_MBPS = 8 / 1_000_000;

/** Two lines on one axis. Gaps stay empty and the upload line is dashed, so colour is not needed. */
export function TrafficChart({ traffic, window: span, lang }: { traffic: Traffic; window: "session" | "24h" | "7d"; lang: Lang }): ReactElement {
  const t = useText(T);
  const root = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(720);
  const [index, setIndex] = useState<number | null>(null);
  useEffect(() => {
    if (!root.current) return undefined;
    const observer = new ResizeObserver(([entry]) => entry && setWidth(Math.max(260, Math.round(entry.contentRect.width))));
    observer.observe(root.current);
    return () => observer.disconnect();
  }, []);

  const times = useMemo(() => [...new Set([...traffic.rx, ...traffic.tx].map((p) => p.at))].sort((a, b) => a - b), [traffic]);
  const byTime = useMemo(() => ({ rx: new Map(traffic.rx.map((p) => [p.at, p.value])), tx: new Map(traffic.tx.map((p) => [p.at, p.value])) }), [traffic]);
  const [from, to] = [times[0] ?? 0, times.at(-1) ?? 1];
  const max = niceMax(Math.max(0, ...[...traffic.rx, ...traffic.tx].map((p) => p.value ?? 0)) * TO_MBPS);
  const inner = { w: width - PAD.left - PAD.right, h: HEIGHT - PAD.top - PAD.bottom };
  const x = (at: number): number => PAD.left + (to === from ? inner.w / 2 : ((at - from) / (to - from)) * inner.w);
  const y = (value: number): number => PAD.top + inner.h - ((value * TO_MBPS) / max) * inner.h;
  const line = (points: readonly RatePoint[]): { d: string; dots: { at: number; value: number }[] } => {
    const parts = segments(points);
    return {
      d: parts.filter((p) => p.length > 1).map((p) => p.map((q, i) => `${i ? "L" : "M"}${x(q.at).toFixed(1)} ${y(q.value).toFixed(1)}`).join("")).join(""),
      dots: parts.flatMap((p) => (p.length === 1 ? p : [])),
    };
  };
  const stamp = (at: number): string => (span === "session" ? formatClock(at, lang) : span === "24h" ? formatTime(at, lang) : formatDateTime(at, lang));
  const at = index === null ? null : (times[index] ?? null);

  const point = (event: PointerEvent<SVGSVGElement>): void => {
    if (times.length === 0) return;
    const wanted = from + ((event.clientX - event.currentTarget.getBoundingClientRect().left - PAD.left) / inner.w) * (to - from);
    let best = 0;
    times.forEach((time, i) => {
      if (Math.abs(time - wanted) < Math.abs(times[best]! - wanted)) best = i;
    });
    setIndex(best);
  };
  const key = (event: KeyboardEvent): void => {
    const step = { ArrowLeft: -1, ArrowRight: 1 }[event.key];
    if (event.key === "Escape") setIndex(null);
    else if (event.key === "Home" || event.key === "End") {
      event.preventDefault();
      setIndex(event.key === "Home" ? 0 : times.length - 1);
    } else if (step) {
      event.preventDefault();
      setIndex((i) => Math.max(0, Math.min(times.length - 1, (i ?? (step > 0 ? -1 : times.length)) + step)));
    }
  };
  const read = (series: "rx" | "tx"): string => {
    const value = at === null ? undefined : byTime[series].get(at);
    return value === undefined || value === null ? t("gap") : formatRate(value, lang);
  };
  const ticks = [0, 0.5, 1];
  // Labels name real samples, not moments between them.
  const names = [from, times[times.length >> 1] ?? from, to];
  return (
    <div ref={root} className="chart">
      <div className="chart__legend">
        <span data-series="rx">
          <i aria-hidden="true" />
          {t("rx")}
        </span>
        <span data-series="tx">
          <i aria-hidden="true" />
          {t("tx")}
        </span>
      </div>
      <svg role="img" aria-label={t("label")} tabIndex={0} viewBox={`0 0 ${width} ${HEIGHT}`} onPointerMove={point} onPointerLeave={() => setIndex(null)} onBlur={() => setIndex(null)} onKeyDown={key}>
        <text x={PAD.left - 8} y={10} textAnchor="end">
          {t("unit")}
        </text>
        {ticks.map((share) => {
          const line = PAD.top + inner.h * (1 - share);
          return (
            <g key={share}>
              <line className="chart__grid" x1={PAD.left} x2={width - PAD.right} y1={line} y2={line} />
              <text x={PAD.left - 8} y={line + 4} textAnchor="end">
                {formatNumber(max * share, lang, 3)}
              </text>
            </g>
          );
        })}
        {times.length > 1
          ? names.map((time, i) => (
              <text key={i} x={x(time)} y={HEIGHT - 6} textAnchor={i === 0 ? "start" : i === 2 ? "end" : "middle"}>
                {stamp(time)}
              </text>
            ))
          : null}
        {(["rx", "tx"] as const).map((series) => {
          const { d, dots } = line(traffic[series]);
          return (
            <g key={series}>
              <path className="chart__line" data-series={series} d={d} />
              {dots.map((dot) => (
                <circle key={dot.at} className="chart__dot" data-series={series} cx={x(dot.at)} cy={y(dot.value)} r={3} />
              ))}
            </g>
          );
        })}
        {at !== null ? (
          <g>
            <line className="chart__cursor" x1={x(at)} x2={x(at)} y1={PAD.top} y2={PAD.top + inner.h} />
            {(["rx", "tx"] as const).map((series) => {
              const value = byTime[series].get(at);
              return value === null || value === undefined ? null : <circle key={series} className="chart__dot" data-series={series} cx={x(at)} cy={y(value)} r={4} />;
            })}
          </g>
        ) : null}
      </svg>
      {at !== null ? (
        <p className="chart__tip cv-num" role="status" style={{ top: 24, ...(x(at) > width / 2 ? { right: width - x(at) + 10 } : { left: x(at) + 10 }) }}>
          <strong>{stamp(at)}</strong>
          <br />
          {t("rx")}: {read("rx")}
          <br />
          {t("tx")}: {read("tx")}
        </p>
      ) : null}
    </div>
  );
}
