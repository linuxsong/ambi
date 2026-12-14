// Generates the d3 fixtures in chart/internal/testdata (scale.json and
// shape.json) that the Go tests in chart/internal/scale and
// chart/internal/shape compare against.
//
// Usage (from the repository root, Node 22 or newer):
//
//   node chart/internal/testdata/gen/gen.mjs [node_modules]
//
// node_modules must contain d3-scale 4.0.2, d3-shape 3.2.0 and d3-array
// 3.2.4 (d3-time 3.1.0 is resolved from d3-scale's own dependencies, as in
// a pnpm layout). By default it resolves from ./node_modules (override via
// argv or D3_NODE_MODULES). Time fixtures are computed in child processes with a
// fixed TZ per zone, so the output does not depend on the machine's zone.
// The output is deterministic; rerunning it must not change the files.

import {createRequire} from "node:module";
import {execFileSync} from "node:child_process";
import {writeFileSync, readFileSync} from "node:fs";
import {fileURLToPath, pathToFileURL} from "node:url";
import path from "node:path";

const self = fileURLToPath(import.meta.url);
const outDir = path.resolve(path.dirname(self), "..");
const timeMode = process.argv[2] === "--time";
const nm = (timeMode ? process.argv[3] : process.argv[2]) ?? process.env.D3_NODE_MODULES ?? "./node_modules";

const req = createRequire(path.join(path.resolve(nm), "_.js"));
const scalePath = req.resolve("d3-scale");
const shapePath = req.resolve("d3-shape");
const arrayPath = req.resolve("d3-array");
const timePath = createRequire(scalePath).resolve("d3-time");
const d3scale = await import(pathToFileURL(scalePath));
const d3shape = await import(pathToFileURL(shapePath));
const d3array = await import(pathToFileURL(arrayPath));
const d3time = await import(pathToFileURL(timePath));

function version(entry) {
  return JSON.parse(readFileSync(path.join(path.dirname(entry), "..", "package.json"), "utf8")).version;
}

// Deterministic pseudo-random numbers (LCG).
let seed = 20261110;
function rand() {
  seed = (seed * 1664525 + 1013904223) % 4294967296;
  return seed / 4294967296;
}

// JSON has no NaN or infinities: NaN is written as null, infinities as
// the strings "Inf" and "-Inf" (see replacer).
const replacer = (k, v) => (typeof v !== "number" || Number.isFinite(v) ? v : Number.isNaN(v) ? null : v > 0 ? "Inf" : "-Inf");
const stringify = (v) => JSON.stringify(v, replacer);

// ---------------------------------------------------------------- time

// New York has daylight saving at 02:00, Santiago at midnight (the local
// midnight of 2024-09-08 does not exist, the hour before midnight of
// 2024-04-06 repeats), Kolkata has a half-hour offset.
const zones = ["America/New_York", "America/Santiago", "Asia/Shanghai", "Asia/Kolkata"];

function timeFixtures() {
  const cases = [];
  const starts = [
    new Date(2024, 2, 9, 10, 17, 23, 456),
    new Date(2024, 10, 2, 22, 41, 7, 89),
    new Date(2023, 11, 31, 23, 59, 58, 900),
    new Date(1999, 5, 15, 3, 4, 5, 6),
    new Date(2024, 0, 1),
  ];
  const s = 1000, m = 60 * s, h = 60 * m, d = 24 * h, y = 365 * d;
  const spans = [7, 50, 400, 3 * s, 20 * s, 90 * s, 7 * m, 40 * m, 2 * h, 9 * h, 30 * h, 3 * d, 9 * d, 40 * d, 100 * d, 300 * d, 2 * y, 7 * y, 30 * y, 120 * y];
  for (const start of starts) {
    for (const span of spans) {
      for (const count of [3, 5, 10]) {
        cases.push([+start, +start + span, count]);
      }
    }
  }
  // Daylight-saving windows (America/New_York switches on 2024-03-10 and
  // 2024-11-03, America/Santiago on 2024-04-07 and 2024-09-08; in other
  // zones these are ordinary dates).
  const dst = [
    [new Date(2024, 2, 9, 18), new Date(2024, 2, 11, 6)],
    [new Date(2024, 2, 10, 0, 30), new Date(2024, 2, 10, 5, 30)],
    [new Date(2024, 2, 8), new Date(2024, 2, 14)],
    [new Date(2024, 10, 2, 20), new Date(2024, 10, 3, 8)],
    [new Date(2024, 10, 3, 0, 10), new Date(2024, 10, 3, 3, 50)],
    [new Date(2024, 9, 20), new Date(2024, 10, 20)],
    [new Date(2024, 1, 1), new Date(2024, 4, 1)],
    [new Date(2024, 3, 6, 20), new Date(2024, 3, 7, 3)],
    [new Date(2024, 3, 3), new Date(2024, 3, 10)],
    [new Date(2024, 8, 7, 21), new Date(2024, 8, 8, 4)],
    [new Date(2024, 8, 5), new Date(2024, 8, 12)],
    [new Date(2024, 7, 20), new Date(2024, 8, 25)],
  ];
  for (const [a, b] of dst) {
    for (const count of [4, 6, 10, 20, 40]) cases.push([+a, +b, count]);
  }
  cases.push([+new Date(2024, 2, 11, 6), +new Date(2024, 2, 9, 18), 10]); // reversed
  return cases.map(([a, b, count]) => {
    const x = d3scale.scaleTime().domain([a, b]).range([0, 1000]);
    const nice = x.copy().nice(count).domain().map(Number);
    return {
      domain: [a, b],
      count,
      ticks: x.ticks(count).map(Number),
      nice,
      map: [a + (b - a) / 3].map((t) => x(t)),
      invert: [137.5].map((px) => +x.invert(px)),
    };
  });
}

if (timeMode) process.stdout.write(JSON.stringify(timeFixtures()));
else main();

function main() {

// layout is JSON.stringify with the outer levels on separate lines and each
// fixture case on one line, which keeps the files small and diffable.
function layout(v, depth) {
  const nested = v !== null && typeof v === "object";
  if (!nested || depth >= 3 || (Array.isArray(v) && !v.some((e) => e !== null && typeof e === "object"))) return stringify(v);
  const pad = " ".repeat(depth + 1);
  if (Array.isArray(v)) return `[\n${v.map((e) => pad + layout(e, depth + 1)).join(",\n")}\n${" ".repeat(depth)}]`;
  return `{\n${Object.entries(v).map(([k, e]) => `${pad}${JSON.stringify(k)}: ${layout(e, depth + 1)}`).join(",\n")}\n${" ".repeat(depth)}}`;
}

// ---------------------------------------------------------------- linear

const linearDomains = [
  [0, 1], [0, 10], [0, 100], [-1, 1], [1, 0], [0.1, 0.9], [-0.37, 12.3], [1e-7, 3e-7],
  [123456, 987654], [1e9, 1.5e9], [0, 0.3], [0.2, 0.3], [-1e6, 2.5e6], [17.3, 17.31],
  [3, 3], [1, 1000], [0.001, 0.0011], [-50, -0.5], [2.4, 96.1], [0, 4.2e-5], [-3e12, 7e12],
  [0.30000000000000004, 0.7], [99.5, 100.5], [0, 1023],
];
for (let i = 0; i < 40; i++) {
  const mag = Math.pow(10, Math.floor(rand() * 16) - 8);
  const a = (rand() - 0.5) * 10 * mag;
  const b = a + rand() * 10 * mag;
  linearDomains.push(rand() < 0.2 ? [b, a] : [a, b]);
}
const counts = [0.5, 1, 1.5, 2, 3, 5, 7, 10, 15, 20, 40];
const linear = linearDomains.map(([a, b]) => {
  const byCount = counts.map((count) => {
    const x = d3scale.scaleLinear().domain([a, b]);
    return {
      count,
      ticks: d3array.ticks(a, b, count),
      tickIncrement: a <= b ? (d3array.tickIncrement(a, b, count)) : null,
      tickStep: (d3array.tickStep(a, b, count)),
      nice: x.copy().nice(count).domain(),
    };
  });
  const x = d3scale.scaleLinear().domain([a, b]).range([20, 480]);
  const values = [a, b, (a + b) / 2, a - (b - a) * 0.37, b + 1.5];
  const pixels = [20, 480, 0, 333.3, 1000];
  return {domain: [a, b], byCount, map: values.map((v) => [v, (x(v))]), invert: pixels.map((p) => [p, (x.invert(p))])};
});

// ---------------------------------------------------------------- band

const band = [];
for (const n of [0, 1, 3, 7]) {
  for (const range of [[0, 100], [100, 0], [10, 410]]) {
    for (const inner of [0, 0.1, 0.5, 1, 1.5]) {
      for (const outer of [0, 0.2, 1]) {
        for (const align of [0, 0.5, 1, -1]) {
          const domain = Array.from({length: n}, (_, i) => `c${i}`);
          const x = d3scale.scaleBand().domain(domain).range(range).paddingInner(inner).paddingOuter(outer).align(align);
          band.push({n, range, inner, outer, align, step: x.step(), bandwidth: x.bandwidth(), positions: domain.map((c) => x(c))});
        }
      }
    }
  }
}

// ---------------------------------------------------------------- bisect

const bisect = [];
const arrays = [[1], [1, 2], [0, 1, 2, 3, 4, 5], [1, 2, 2, 2, 3], [-5, -1, 0, 0, 7.5, 10, 100], [1, 1, 2]];
for (const a of arrays) {
  const lo = a[0] - 2, hi = a[a.length - 1] + 2;
  const xs = [];
  for (let x = lo; x <= hi; x += 0.25) xs.push(x);
  bisect.push({values: a, queries: xs.map((x) => [x, d3array.bisector((d) => d).center(a, x)])});
}

// ---------------------------------------------------------------- shapes

// parsePath turns a d3-path string into commands {op, pts}.
function parsePath(s) {
  if (s == null) return [];
  const out = [];
  for (const [, op, args] of s.matchAll(/([MLCAZ])([^MLCAZ]*)/g)) {
    const v = (args.match(/-?(?:\d+\.?\d*|\.\d+)(?:e[-+]?\d+)?/gi) ?? []).map(Number);
    out.push({op, v});
  }
  return out;
}

function lineCases() {
  const N = NaN;
  const sets = [
    {x: [0, 10, 20, 30, 40], y: [5, 20, 8, 30, 30]},
    {x: [0, 10, 20, 30, 40, 50, 60], y: [5, N, 8, 9, N, N, 1]},
    {x: [0, 1], y: [3, 4]},
    {x: [7], y: [7]},
    {x: [], y: []},
    {x: [0, 10, 10, 20, 30], y: [0, 5, 5, 8, 2]},
    {x: [0, 10, 10, 20], y: [0, 5, 9, 1]},
    {x: [0, 10, 20, 15, 30], y: [1, 3, 2, 5, 4]},
    {x: [0, 1, 2, 3, 4, 5], y: [0, 0, 0, 10, 10, 10]},
    {x: [0, 2, 3, 7, 8, 13, 21], y: [1, 1, 2, 3, 5, 8, 13]},
    {x: [40, 30, 20, 10], y: [1, 4, 2, 8]},
    {x: [0, 10, N, 30, 40], y: [1, 2, 3, 4, 5]},
    {x: [0, 1e-9, 2e-9], y: [1e6, -1e6, 1e6]},
  ];
  const xs = [], ys = [];
  for (let i = 0; i < 25; i++) {
    xs.push(i * 13.7 + rand() * 5);
    ys.push(rand() < 0.1 ? N : 200 - rand() * 180);
  }
  sets.push({x: xs, y: ys});
  return sets;
}

const curves = {linear: d3shape.curveLinear, monotoneX: d3shape.curveMonotoneX, stepAfter: d3shape.curveStepAfter};
const lines = [];
const areas = [];
for (const set of lineCases()) {
  const idx = set.x.map((_, i) => i);
  const def = (i) => !Number.isNaN(set.x[i]) && !Number.isNaN(set.y[i]);
  for (const [name, curve] of Object.entries(curves)) {
    const line = d3shape.line().x((i) => set.x[i]).y((i) => set.y[i]).defined(def).curve(curve).digits(null);
    lines.push({x: set.x, y: set.y, curve: name, path: parsePath(line(idx))});
    const base = 250;
    const y0 = set.y.map((v, i) => (i % 3 === 2 ? NaN : base - i));
    const areaBase = d3shape.area().x((i) => set.x[i]).y0(base).y1((i) => set.y[i]).defined(def).curve(curve).digits(null);
    areas.push({x: set.x, y0: set.x.map(() => base), y1: set.y, curve: name, path: parsePath(areaBase(idx))});
    const def2 = (i) => def(i) && !Number.isNaN(y0[i]);
    const areaBand = d3shape.area().x((i) => set.x[i]).y0((i) => y0[i]).y1((i) => set.y[i]).defined(def2).curve(curve).digits(null);
    areas.push({x: set.x, y0: y0, y1: set.y, curve: name, path: parsePath(areaBand(idx))});
  }
}

const tau = 2 * Math.PI;
const pies = [];
const pieValues = [[1, 2, 3], [930, 12, 40, 5], [0, 5, 0, 5], [5, -3, NaN, 2], [0, 0], [1], [], [3, 1, 4, 1, 5, 9, 2, 6]];
const pieOpts = [[0, tau, 0], [0, tau, 0.02], [-Math.PI / 2, Math.PI / 2, 0.05], [0, -tau, 0.01], [1, 1 + 3 * tau, 0], [0, tau, 2]];
for (const values of pieValues) {
  for (const [start, end, pad] of pieOpts) {
    for (const order of ["unsorted", "descending", "ascending"]) {
      if (order !== "unsorted" && values.some(Number.isNaN)) continue;
      let pie = d3shape.pie().startAngle(start).endAngle(end).padAngle(pad);
      pie = order === "unsorted" ? pie.sort(null) : order === "descending" ? pie : pie.sortValues((a, b) => a - b);
      const slices = pie(values).map((s) => ({index: s.index, value: (s.value), start: s.startAngle, end: s.endAngle, pad: s.padAngle}));
      pies.push({values: values, start, end, pad, order, slices});
    }
  }
}

const arcs = [];
const arcCases = [
  [0, 100, 0, Math.PI / 2, 0], [0, 100, 0, tau, 0], [60, 100, 0, tau, 0], [60, 100, 0.3, 2.1, 0],
  [60, 100, 0.3, 2.1, 0.05], [0, 100, 0.3, 2.1, 0.05], [100, 60, 2.1, 0.3, 0.05], [60, 100, 1, 1.02, 0.05],
  [60, 100, 1, 1.12, 0.05], [0, 0, 0, 1, 0], [20, 50, -1, 4, 0], [30, 80, 0, 6.2, 0.01], [0, 80, 5, 1, 0],
];
for (const [inner, outer, start, end, pad] of arcCases) {
  const arc = d3shape.arc().innerRadius(inner).outerRadius(outer).startAngle(start).endAngle(end).padAngle(pad).digits(null);
  arcs.push({inner, outer, start, end, pad, path: parsePath(arc())});
}

// ---------------------------------------------------------------- output

const time = {};
for (const zone of zones) {
  const out = execFileSync(process.execPath, [self, "--time", nm], {env: {...process.env, TZ: zone}, maxBuffer: 1 << 26});
  time[zone] = JSON.parse(out);
}

const versions = {"d3-array": version(arrayPath), "d3-scale": version(scalePath), "d3-shape": version(shapePath), "d3-time": version(timePath)};
const write = (name, data) => writeFileSync(path.join(outDir, name), layout({generator: "gen/gen.mjs", versions, ...data}, 0) + "\n");
write("scale.json", {linear, band, bisect, time});
write("shape.json", {lines, areas, pies, arcs});
}
