"""Run paired X11 frame benchmarks in one isolated AT-SPI scene."""

import argparse
from contextlib import nullcontext
import importlib.util
import os
from pathlib import Path
import re
import subprocess
import time

spec = importlib.util.spec_from_file_location("atspi_tree_test", Path(__file__).with_name("atspi-tree-test.py"))
tree_test = importlib.util.module_from_spec(spec)
spec.loader.exec_module(tree_test)
Atspi = tree_test.Atspi


STRIPPED_ENV_KEYS = ("AMBI_A11Y", "AMBI_ACCESSKIT", "AMBI_ATSPI_NATIVE", "AMBI_AGENT", "AT_SPI_BUS_ADDRESS")


def variant_env(args, variant):
    env = dict(os.environ)
    for key in STRIPPED_ENV_KEYS:
        env.pop(key, None)
    if getattr(args, "disable_a11y", False):
        env["AMBI_A11Y"] = "0"
    elif getattr(args, "native_atspi", False):
        env["AMBI_ATSPI_NATIVE"] = "1"
    env.update(
        AMBI_ACCESSKIT_LIB=str(args.library if args.scenario != "A" else args.output / "missing/libaccesskit.so"),
        AMBI_ATSPI_BENCH_CASE=args.scenario,
        AMBI_ATSPI_BENCH_VARIANT=variant,
        AMBI_WINDOW_BACKEND="x11",
    )
    return env


def startup(args, registry, variant, binary, env):
    tree_test.until("empty AT-SPI desktop before launch", lambda: not registry.children(tree_test.REGISTRY, tree_test.ROOT))
    launched = time.time_ns()
    with subprocess.Popen([binary, "-test.run=^TestATSPILinuxStartup$", "-test.v"],
                          env=env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True) as process:
        try:
            if variant == "candidate" and args.scenario in ("C", "D"):
                app = tree_test.until("benchmark application root", lambda: registry.app(process.pid))
                if args.scenario == "C":
                    tree_test.assert_pending(registry, app, "C must stay Pending")
                else:
                    tree_test.until("benchmark Active window", lambda: tree_test.atspi_window(process.pid, "ambi AT-SPI benchmark"))
            output, _ = process.communicate(timeout=10)
            assert process.returncode == 0, output
        finally:
            if process.poll() is None:
                process.kill()
    assert "SKIP" not in output, output
    with (args.output / f"{args.scenario}-{variant}.startup.log").open("a") as log:
        log.write(output)

    first, = re.findall(r"^atspi first-frame-unix-ns (\d+)$", output, re.M)
    idle, = re.findall(r"^atspi idle-iterations-500ms (\d+)$", output, re.M)
    first = int(first) - launched
    assert first > 0, output
    return f"BenchmarkATSPILinux/Startup-2 1 {first} ns/op\nBenchmarkATSPILinux/Idle-2 1 {idle} wakes/500ms\n"


def run(args, registry):
    for trial in range(args.rounds):
        for variant in ("base", "candidate"):
            print(f"{args.scenario} round {trial + 1}/{args.rounds} {variant}", flush=True)
            binary = args.output / (variant + ".test")
            env = variant_env(args, variant)
            output = subprocess.run(
                [binary, "-test.run=^$", "-test.bench=^BenchmarkATSPILinux$/(" + args.pattern + ")$",
                 f"-test.benchtime={args.iterations}x", "-test.count=1", "-test.benchmem", "-test.timeout=25m"],
                env=env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, timeout=1500,
            )
            with (args.output / f"{args.scenario}-{variant}.txt").open("a") as log:
                log.write(output.stdout)
                assert output.returncode == 0, output.stdout
                assert "SKIP" not in output.stdout, output.stdout
                results = re.findall(r"^BenchmarkATSPILinux/\S+\s+(\d+)\s+[^\n]+", output.stdout, re.M)
                expected = 5 if args.scenario in ("B", "D") else 4
                assert results and all(int(n) == args.iterations for n in results), output.stdout
                if args.pattern == ".*":
                    assert len(results) == expected, output.stdout
                if args.iterations == 30:
                    log.write(startup(args, registry, variant, binary, env))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--disable-a11y", action="store_true", help="set AMBI_A11Y=0 explicitly")
    mode.add_argument("--native-atspi", action="store_true", help="set AMBI_ATSPI_NATIVE=1 explicitly")
    parser.add_argument("scenario", choices=list("ABCD"))
    parser.add_argument("output", type=Path)
    parser.add_argument("library", type=Path)
    parser.add_argument("rounds", type=int)
    parser.add_argument("iterations", type=int)
    parser.add_argument("pattern")
    args = parser.parse_args()
    enabled = args.scenario in ("C", "D")
    registry = tree_test.Registry(enabled)
    assert not registry.events(), "private registry already has listeners"
    assert Atspi.init() == 0, "libatspi initialization failed"
    Atspi.set_timeout(2000, 2000)
    listener = tree_test.listen(registry, ("object:property-change:accessible-name",)) if args.scenario == "D" else nullcontext()
    with listener:
        run(args, registry)
    assert registry.is_enabled() == enabled, "IsEnabled changed during measurement"


if __name__ == "__main__":
    main()
