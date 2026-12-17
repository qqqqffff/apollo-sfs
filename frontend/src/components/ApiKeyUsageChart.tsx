import { useMemo, useRef, useState } from 'react'
import type { APIKeyUsagePoint } from '../types/api'

// Series colors are categorical slots 1–3 of the dataviz reference palette,
// validated as a set (light mode; worst adjacent CVD ΔE 12.6). Two sit below
// 3:1 against white, so identity never rests on color alone: the legend names
// every series with its total, the tooltip lists values, and a table view is
// one click away.
const SERIES = [
  { key: 'reads', label: 'Reads', color: '#257de0' },
  { key: 'writes', label: 'Writes', color: '#f47230' },
  { key: 'deletes', label: 'Deletes', color: '#00b894' },
] as const

type SeriesKey = (typeof SERIES)[number]['key']

const W = 640
const H = 200
const PAD = { top: 12, right: 12, bottom: 26, left: 40 }
const PLOT_W = W - PAD.left - PAD.right
const PLOT_H = H - PAD.top - PAD.bottom

// niceMax rounds the y-axis ceiling up to 1/2/5 × 10^n so ticks are readable.
function niceMax(v: number): number {
  if (v <= 4) return 4
  const p = 10 ** Math.floor(Math.log10(v))
  for (const m of [1, 2, 5, 10]) if (m * p >= v) return m * p
  return 10 * p
}

function fmtTime(ms: number, stepSeconds: number, withDate: boolean): string {
  const d = new Date(ms)
  const time = d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
  if (!withDate || stepSeconds < 600) return time
  return `${d.toLocaleDateString([], { month: '2-digit', day: '2-digit' })} ${time}`
}

export function ApiKeyUsageChart({ points, stepSeconds }: { points: APIKeyUsagePoint[]; stepSeconds: number }) {
  const [hover, setHover] = useState<number | null>(null)
  const [showTable, setShowTable] = useState(false)
  const svgRef = useRef<SVGSVGElement>(null)

  const xs = useMemo(() => points.map((p) => new Date(p.t).getTime()), [points])
  const totals = useMemo(() => {
    const t: Record<SeriesKey, number> = { reads: 0, writes: 0, deletes: 0 }
    for (const p of points) for (const s of SERIES) t[s.key] += p[s.key]
    return t
  }, [points])
  const yMax = useMemo(
    () => niceMax(Math.max(0, ...points.flatMap((p) => SERIES.map((s) => p[s.key])))),
    [points],
  )
  const spansDays = xs.length > 1 && new Date(xs[0]).getDate() !== new Date(xs[xs.length - 1]).getDate()

  if (points.length === 0) {
    return <p className="text-xs text-gray-400 m-0 py-6 text-center">No data for this range.</p>
  }

  const n = points.length
  const px = (i: number) => PAD.left + (n === 1 ? PLOT_W / 2 : (i / (n - 1)) * PLOT_W)
  const py = (v: number) => PAD.top + PLOT_H - (v / yMax) * PLOT_H
  const yTicks = [0, yMax / 4, yMax / 2, (3 * yMax) / 4, yMax]
  const xLabelIdx = n <= 1 ? [0] : [0, Math.round((n - 1) / 3), Math.round((2 * (n - 1)) / 3), n - 1]
  const total = totals.reads + totals.writes + totals.deletes

  function onMove(e: React.PointerEvent<SVGSVGElement>) {
    const svg = svgRef.current
    if (!svg) return
    const rect = svg.getBoundingClientRect()
    const x = ((e.clientX - rect.left) / rect.width) * W
    const i = Math.round(((x - PAD.left) / PLOT_W) * (n - 1))
    setHover(Math.max(0, Math.min(n - 1, i)))
  }

  const hp = hover !== null ? points[hover] : null
  // Keep the tooltip inside the plot: flip it to the left of the crosshair
  // past the midpoint.
  const tipLeftPct = hover !== null ? (px(hover) / W) * 100 : 0
  const tipFlip = tipLeftPct > 55

  return (
    <div>
      <div className="flex items-center justify-between gap-2 mb-1.5">
        <ul className="list-none p-0 m-0 flex flex-wrap items-center gap-x-3 gap-y-1" aria-label="Legend">
          {SERIES.map((s) => (
            <li key={s.key} className="inline-flex items-center gap-1.5 text-[11px] text-gray-600">
              <span className="inline-block w-3 h-0.5 rounded" style={{ backgroundColor: s.color }} />
              {s.label} <span className="font-mono text-gray-900">{totals[s.key].toLocaleString()}</span>
            </li>
          ))}
        </ul>
        <button
          type="button"
          onClick={() => setShowTable((v) => !v)}
          className="text-[11px] text-blue-600 hover:underline bg-transparent border-0 p-0 cursor-pointer shrink-0"
        >
          {showTable ? 'Show graph' : 'Show table'}
        </button>
      </div>

      {showTable ? (
        <div className="max-h-56 overflow-y-auto border border-gray-100 rounded-lg">
          <table className="w-full text-[11px]">
            <thead className="sticky top-0 bg-gray-50 text-gray-500">
              <tr>
                <th className="text-left font-medium px-2 py-1">Time</th>
                {SERIES.map((s) => <th key={s.key} className="text-right font-medium px-2 py-1">{s.label}</th>)}
                <th className="text-right font-medium px-2 py-1">Throttled</th>
              </tr>
            </thead>
            <tbody>
              {points.map((p, i) => (
                <tr key={p.t} className="border-t border-gray-100">
                  <td className="px-2 py-0.5 text-gray-600">{fmtTime(xs[i], stepSeconds, true)}</td>
                  {SERIES.map((s) => <td key={s.key} className="px-2 py-0.5 text-right font-mono text-gray-900">{p[s.key]}</td>)}
                  <td className="px-2 py-0.5 text-right font-mono text-gray-500">{p.throttled}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : (
        <div className="relative">
          <svg
            ref={svgRef}
            viewBox={`0 0 ${W} ${H}`}
            className="w-full h-auto block touch-none"
            role="img"
            aria-label={`API key invocations: ${totals.reads} reads, ${totals.writes} writes, ${totals.deletes} deletes`}
            onPointerMove={onMove}
            onPointerLeave={() => setHover(null)}
          >
            {yTicks.map((v) => (
              <g key={v}>
                <line x1={PAD.left} x2={W - PAD.right} y1={py(v)} y2={py(v)} stroke={v === 0 ? '#d1d5db' : '#f3f4f6'} strokeWidth={1} />
                <text x={PAD.left - 6} y={py(v)} textAnchor="end" dominantBaseline="middle" fontSize={10} fill="#6b7280">
                  {Number.isInteger(v) ? v : v.toFixed(1)}
                </text>
              </g>
            ))}
            {xLabelIdx.map((i, k) => (
              <text
                key={i}
                x={px(i)}
                y={H - 8}
                textAnchor={k === 0 ? 'start' : k === xLabelIdx.length - 1 ? 'end' : 'middle'}
                fontSize={10}
                fill="#6b7280"
              >
                {fmtTime(xs[i], stepSeconds, spansDays)}
              </text>
            ))}
            {SERIES.map((s) => (
              <polyline
                key={s.key}
                fill="none"
                stroke={s.color}
                strokeWidth={2}
                strokeLinejoin="round"
                strokeLinecap="round"
                points={points.map((p, i) => `${px(i).toFixed(1)},${py(p[s.key]).toFixed(1)}`).join(' ')}
              />
            ))}
            {hover !== null && (
              <g pointerEvents="none">
                <line x1={px(hover)} x2={px(hover)} y1={PAD.top} y2={PAD.top + PLOT_H} stroke="#9ca3af" strokeWidth={1} strokeDasharray="3 3" />
                {SERIES.map((s) => (
                  <circle key={s.key} cx={px(hover)} cy={py(points[hover][s.key])} r={4} fill={s.color} stroke="#ffffff" strokeWidth={2} />
                ))}
              </g>
            )}
            {/* Whole-plot hit area so the crosshair tracks anywhere, not just on a line. */}
            <rect x={PAD.left} y={PAD.top} width={PLOT_W} height={PLOT_H} fill="transparent" />
          </svg>
          {hp && (
            <div
              className="absolute top-1 pointer-events-none bg-white border border-gray-200 shadow-md rounded-lg px-2.5 py-1.5 text-[11px] whitespace-nowrap"
              style={tipFlip
                ? { right: `calc(${100 - tipLeftPct}% + 8px)` }
                : { left: `calc(${tipLeftPct}% + 8px)` }}
            >
              <div className="text-gray-500 mb-0.5">{fmtTime(xs[hover!], stepSeconds, true)}</div>
              {SERIES.map((s) => (
                <div key={s.key} className="flex items-center gap-1.5 text-gray-700">
                  <span className="inline-block w-2 h-2 rounded-full" style={{ backgroundColor: s.color }} />
                  {s.label}
                  <span className="ml-auto pl-3 font-mono text-gray-900">{hp[s.key]}</span>
                </div>
              ))}
              {hp.throttled > 0 && (
                <div className="text-gray-500 mt-0.5">Throttled <span className="font-mono">{hp.throttled}</span></div>
              )}
            </div>
          )}
          {total === 0 && (
            <p className="absolute inset-0 flex items-center justify-center m-0 text-xs text-gray-400 pointer-events-none">
              No requests in this range
            </p>
          )}
        </div>
      )}
    </div>
  )
}
