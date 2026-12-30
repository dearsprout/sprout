import { useReducedMotion } from "@/lib/reduced-motion";

/** iOS `ProfileHistoryMark` on its 44 px gradient disc: four rings, the first joined to the last. */
export function ActivityMark() {
  return <span aria-hidden="true" className="grid size-11 shrink-0 place-items-center rounded-full bg-linear-to-br from-[#7a8fa1] to-[#807091] text-white/85">
    <svg viewBox="0 0 21 21" className="size-[21px]" fill="none" stroke="currentColor" strokeWidth={1.45} strokeLinecap="round">
      <circle cx={4.83} cy={4.83} r={2.84} /><circle cx={16.17} cy={4.83} r={2.84} />
      <circle cx={4.83} cy={16.17} r={2.84} /><circle cx={16.17} cy={16.17} r={2.84} />
      <path d="M6.84 6.84 14.16 14.16" />
    </svg>
  </span>;
}

const dots = [[17, 16], [23, 16], [29.5, 16], [35.5, 16], [10.5, 22], [17, 22], [23, 22], [10.5, 28], [17, 28], [23, 28]];

/** iOS `ScheduledTaskMark`: a hairline calendar with a grid of dots and a gold clock over its corner. */
export function ScheduledMark() {
  return <svg aria-hidden="true" viewBox="0 0 44 44" className="size-11 shrink-0 text-[#101010] dark:text-[#f4f4f4]" fill="none">
    <rect x={4} y={4} width={39} height={32} rx={5} stroke="currentColor" strokeOpacity={0.13} />
    {dots.map(([x, y]) => <circle key={`${x}-${y}`} cx={x} cy={y} r={1.1} fill="currentColor" fillOpacity={0.47} />)}
    <circle cx={33.6} cy={30.1} r={10} className="fill-[#f8f8f8] dark:fill-[#171717]" />
    <circle cx={33.6} cy={30.1} r={8.75} fill="#643b05" />
    <path d="M33.6 24.9v5.2h3.7" stroke="#d9b047" strokeWidth={1.6} strokeLinecap="round" strokeLinejoin="round" />
  </svg>;
}

/** iOS `WatcherMark`: rings around a gold dot. */
export function WatcherMark() {
  return <svg aria-hidden="true" viewBox="0 0 44 44" className="size-11 shrink-0 text-[#101010] dark:text-[#f4f4f4]" fill="none">
    <circle cx={22} cy={22} r={18.5} stroke="currentColor" strokeOpacity={0.13} />
    <circle cx={22} cy={22} r={11.5} stroke="currentColor" strokeOpacity={0.3} />
    <circle cx={22} cy={22} r={5} fill="#d9b047" />
  </svg>;
}

// One round of the working mark: iOS `ActivityWorkingMark`. Four rings slide clockwise along a square, twice, and light up in turn.
const round = "2.33s";
const corners = [[5.75, 5.75], [13.25, 5.75], [13.25, 13.25], [5.75, 13.25]];
const slideTimes = "0;0.143;0.5;0.643;1";
const slideCurve = "0.4 0 0.2 1;0 0 1 1;0.4 0 0.2 1;0 0 1 1";
/** Pairs of opacity and time. */
const lit = [
  { values: "0;1;0;1;1", times: "0;0.086;0.257;0.943;1" },
  { values: "0;1;0;0", times: "0;0.686;0.857;1" },
  { values: "1;0;0", times: "0;0.071;1" },
  { values: "0;1;0;1;0;0", times: "0;0.286;0.4;0.543;0.743;1" },
];
/** Where a ring is at each of `slideTimes`. */
const stops = (ring: number, axis: number) => [0, 1, 1, 2, 2].map((step) => corners[(ring + step) % 4][axis]);
/** The joining line ends at the edge of its rings. */
const lineStops = (ring: number, axis: number) => stops(ring, axis).map((value) => value + (value < 9.5 ? 1.59 : -1.59));

function Slide({ name, values }: { name: string; values: number[] }) {
  return <animate attributeName={name} values={values.join(";")} keyTimes={slideTimes} calcMode="spline" keySplines={slideCurve} dur={round} repeatCount="indefinite" />;
}

export function WorkingMark({ label }: { label?: string }) {
  const still = useReducedMotion();
  return <svg viewBox="0 0 19 19" role={label ? "img" : undefined} aria-label={label} aria-hidden={!label || undefined}
    className="size-[19px] shrink-0 text-[#8a8a8c] dark:text-[#98989d]" stroke="currentColor" strokeWidth={1.15} fill="currentColor">
    <line x1={lineStops(1, 0)[0]} y1={lineStops(1, 1)[0]} x2={lineStops(3, 0)[0]} y2={lineStops(3, 1)[0]}>
      {!still && <><Slide name="x1" values={lineStops(1, 0)} /><Slide name="y1" values={lineStops(1, 1)} />
        <Slide name="x2" values={lineStops(3, 0)} /><Slide name="y2" values={lineStops(3, 1)} /></>}
    </line>
    {corners.map(([cx, cy], ring) => <circle key={ring} cx={cx} cy={cy} r={2.25} fillOpacity={still && ring === 0 ? 1 : 0}>
      {!still && <><Slide name="cx" values={stops(ring, 0)} /><Slide name="cy" values={stops(ring, 1)} />
        <animate attributeName="fill-opacity" values={lit[ring].values} keyTimes={lit[ring].times} calcMode="discrete" dur={round} repeatCount="indefinite" /></>}
    </circle>)}
  </svg>;
}
