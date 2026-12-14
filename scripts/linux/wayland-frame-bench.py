"""Summarize identical native frame workloads and a separate Wayland wire trace."""
import csv
import math
import os
import re
import statistics
import subprocess
import sys
from pathlib import Path

# Match Wayland lines on the application's queues: legacy {Default Queue} or
# ADR-040's unnamed p.feedbackQueue (no {...} tag after [timestamp] ), while
# excluding Mesa's {mesa ...} queues and libwayland's {Display Queue}.
APP_QUEUE_RE = re.compile(r"^\[[^\]]+\] (?:\{Default Queue\} |(?!\{))")


def is_app_queue_line(line):
    """Report whether a WAYLAND_DEBUG=client line belongs to an application queue."""
    return bool(APP_QUEUE_RE.match(line))


def report(label, samples, minimum=60):
    # Drop startup, shader warm-up and the final partial refresh.
    samples = sorted(samples[10:-1])
    if len(samples) < minimum:
        raise SystemExit(f"{label}: too few samples ({len(samples)})")
    print(f"{label}: n={len(samples)} median={statistics.median(samples):.3f}ms "
          f"p95={samples[math.ceil(.95 * len(samples)) - 1]:.3f}ms")


def time_ms(line):
    h, m, s = line[1:line.index("]")].split(":")
    return (int(h) * 3600 + int(m) * 60 + float(s)) * 1000


def record_trace(work):
    # Stop after actual presentations, not logical renders: a slow or covered
    # compositor can keep the UI working while withholding frame callbacks.
    opcode = re.compile(r"wp_presentation_feedback#\d+\.presented\(")
    env = {**os.environ, "WAYLAND_DEBUG": "client"}
    with subprocess.Popen([work / "frame-bench", "-frames", "10000"], env=env,
                          stderr=subprocess.PIPE, text=True) as app:
        count = 0
        with (work / "timing.protocol").open("w") as trace:
            for line in app.stderr:
                trace.write(line)
                if is_app_queue_line(line) and opcode.search(line):
                    count += 1
                    if count == 100:
                        app.terminate()
                        break
        app.stderr.close()
        if count < 100:
            raise SystemExit(f"Only {count} buffers reached presentation")


def wire_times(path):
    queued = {}
    waits, presented = [], []
    request = re.compile(r"\.frame\(new id wl_callback#(\d+)\)")
    done = re.compile(r"wl_callback#(\d+)\.done\(")
    feedback = re.compile(r"\.presented\((\d+), (\d+), (\d+),")
    for line in path.read_text().splitlines():
        if is_app_queue_line(line):
            # Use the application's feedback and callbacks. Mesa may also
            # request feedback on the very same buffer on its own queue.
            if match := feedback.search(line):
                hi, lo, ns = map(int, match.groups())
                presented.append(((hi << 32) | lo) * 1000 + ns / 1e6)
            elif match := request.search(line):
                queued[match[1]] = time_ms(line)
            elif match := done.search(line):
                start = queued.pop(match[1], None)
                if start is not None:
                    waits.append((time_ms(line) - start) % 86_400_000)
    report("wayland wl_surface.frame register to done", waits)
    report("wayland interval between compositor presentation timestamps",
           [b - a for a, b in zip(presented, presented[1:])])


if __name__ == "__main__":
    if sys.argv[1] == "--trace":
        record_trace(Path(sys.argv[2]))
        sys.exit(0)
    work = Path(sys.argv[1])
    for backend in ("wayland", "x11"):
        [profile] = (work / backend).glob("*/frames.csv")
        with profile.open() as src:
            rows = list(csv.DictReader(src))
        report(f"{backend} UI thread produceFrame", [float(r["frame_ms"]) for r in rows])
        rendered = [float(r["frame_ms"]) for r in rows if float(r["render_ms"]) > 0]
        print(f"{backend} UI frames entering the renderer: {len(rendered)}/{len(rows)}")
        report(f"{backend} UI thread produceFrame with render", rendered, minimum=5)
        times = [float(r["t_ms"]) for r in rows]
        report(f"{backend} interval between UI frames", [b-a for a, b in zip(times, times[1:])])
    wire_times(work / "timing.protocol")
