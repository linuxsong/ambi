#!/usr/bin/env bash
# Enforces the dependency direction from docs/ARCHITECTURE.md §2 and ADR-128 §3.
set -euo pipefail
cd "$(dirname "$0")/.."
fail=0
list_flag=""
existing_pkgs() { # filters ./-prefixed patterns by directory existence; preserves full import paths verbatim
  local out="" pat dir
  for pat in $1; do
    if [[ $pat == ./* ]]; then
      dir=${pat%/...}
      [[ -d $dir ]] || continue
    fi
    out+="${out:+ }$pat"
  done
  printf '%s' "$out"
}
check() { # package-pattern forbidden-import-regex message
  local pkgs
  pkgs=$(existing_pkgs "$1")
  [[ -n $pkgs ]] || return 0
  local bad=$2 msg=$3
  local out
  out=$(go list $list_flag -f '{{.ImportPath}}: {{join .Imports " "}}' $pkgs 2>/dev/null | grep -E ": .*($bad)" || true)
  if [[ -n $out ]]; then echo "import rule violated ($msg):"; echo "$out"; fail=1; fi
}
check_exact() { # package-pattern forbidden-exact-import-regex message
  local pkgs
  pkgs=$(existing_pkgs "$1")
  [[ -n $pkgs ]] || return 0
  local bad=$2 msg=$3
  local out
  out=$(go list $list_flag -f '{{.ImportPath}}:{{range .Imports}} {{.}}{{end}}' $pkgs 2>/dev/null | while read -r pkg imports; do
    for imp in $imports; do
      if [[ $imp =~ $bad ]]; then echo "$pkg $imp"; fi
    done
  done)
  if [[ -n $out ]]; then echo "import rule violated ($msg):"; echo "$out"; fail=1; fi
}
check_exact_tagged() { # go-list-tags package-pattern forbidden-exact-import-regex message
  local tags=$1 pkgs
  pkgs=$(existing_pkgs "$2")
  [[ -n $pkgs ]] || return 0
  local bad=$3 msg=$4
  local out
  out=$(go list $list_flag -tags "$tags" -f '{{.ImportPath}}:{{range .Imports}} {{.}}{{end}}' $pkgs 2>/dev/null | while read -r pkg imports; do
    for imp in $imports; do
      if [[ $imp =~ $bad ]]; then echo "$pkg $imp"; fi
    done
  done)
  if [[ -n $out ]]; then echo "import rule violated ($msg):"; echo "$out"; fail=1; fi
}
list_pkgs_excluding() { # [-tags tags] [-x|-xE] pattern (propagates go list errors)
  local tags="" match_flag="-vx" pat=""
  while [[ $# -gt 0 ]]; do
    case $1 in
      -tags) tags=$2; shift 2 ;;
      -x) match_flag="-vx"; shift ;;
      -xE) match_flag="-vxE"; shift ;;
      *) pat=$1; shift ;;
    esac
  done
  local all_pkgs
  if [[ -n $tags ]]; then
    all_pkgs=$(go list $list_flag -tags "$tags" ./...) || return $?
  else
    all_pkgs=$(go list $list_flag ./...) || return $?
  fi
  if [[ -z $all_pkgs ]]; then
    echo "check-imports: go list returned no packages (tags=$tags)" >&2
    exit 1
  fi
  local rc=0
  printf '%s\n' "$all_pkgs" | grep "$match_flag" -- "$pat" || rc=$?
  if [[ $rc -gt 1 ]]; then
    return "$rc"
  fi
}
check_exact_except() { # package-pattern forbidden-exact-import-regex allowed-import-regex message
  local pkgs
  pkgs=$(existing_pkgs "$1")
  [[ -n $pkgs ]] || return 0
  local bad=$2 ok=$3 msg=$4
  local out
  out=$(go list $list_flag -f '{{.ImportPath}}:{{range .Imports}} {{.}}{{end}}' $pkgs 2>/dev/null | while read -r pkg imports; do
    for imp in $imports; do
      if [[ $imp =~ $bad && ! $imp =~ $ok ]]; then echo "$pkg $imp"; fi
    done
  done)
  if [[ -n $out ]]; then echo "import rule violated ($msg):"; echo "$out"; fail=1; fi
}
only_tagged() { # go-list-tags package-pattern allowed-non-std-import-regex message
  local tags=$1 pkgs
  pkgs=$(existing_pkgs "$2")
  [[ -n $pkgs ]] || return 0
  local re="^($3)$" msg=$4
  local out
  out=$(go list $list_flag -tags "$tags" -f '{{.ImportPath}}:{{range .Imports}} {{.}}{{end}}' $pkgs 2>/dev/null | while read -r pkg imports; do
    for imp in $imports; do
      # Standard library paths have no dot in their first element.
      if [[ ${imp%%/*} == *.* && ! $imp =~ $re ]]; then echo "$pkg $imp"; fi
    done
  done)
  if [[ -n $out ]]; then echo "import rule violated ($msg):"; echo "$out"; fail=1; fi
}
only() { # package-pattern allowed-non-std-import-regex message
  local pkgs
  pkgs=$(existing_pkgs "$1")
  [[ -n $pkgs ]] || return 0
  local re="^($2)$" msg=$3
  local out
  out=$(go list $list_flag -f '{{.ImportPath}}:{{range .Imports}} {{.}}{{end}}' $pkgs 2>/dev/null | while read -r pkg imports; do
    for imp in $imports; do
      # Standard library paths have no dot in their first element.
      if [[ ${imp%%/*} == *.* && ! $imp =~ $re ]]; then echo "$pkg $imp"; fi
    done
  done)
  if [[ -n $out ]]; then echo "import rule violated ($msg):"; echo "$out"; fail=1; fi
}
check_test_imports() { # package-pattern forbidden-import-regex allowed-import-regex message
  local pkgs
  pkgs=$(existing_pkgs "$1")
  [[ -n $pkgs ]] || return 0
  local bad=$2 ok=$3 msg=$4
  local out
  out=$(go list $list_flag -f '{{.ImportPath}}:{{range .TestImports}} {{.}}{{end}}{{range .XTestImports}} {{.}}{{end}}' $pkgs 2>/dev/null | while read -r pkg imports; do
    for imp in $imports; do
      if [[ $imp =~ $bad && ! $imp =~ $ok ]]; then echo "$pkg $imp"; fi
    done
  done)
  if [[ -n $out ]]; then echo "import rule violated ($msg):"; echo "$out"; fail=1; fi
}
check_internal_test_imports() { # package-pattern forbidden-import-regex allowed-import-regex message (TestImports only, excludes XTestImports)
  local pkgs
  pkgs=$(existing_pkgs "$1")
  [[ -n $pkgs ]] || return 0
  local bad=$2 ok=$3 msg=$4
  local out
  out=$(go list $list_flag -f '{{.ImportPath}}:{{range .TestImports}} {{.}}{{end}}' $pkgs 2>/dev/null | while read -r pkg imports; do
    for imp in $imports; do
      if [[ $imp =~ $bad && ! $imp =~ $ok ]]; then echo "$pkg $imp"; fi
    done
  done)
  if [[ -n $out ]]; then echo "import rule violated ($msg):"; echo "$out"; fail=1; fi
}
check_no_dep() { # package-pattern exact-dep-regex message
  local pkgs
  pkgs=$(existing_pkgs "$1")
  [[ -n $pkgs ]] || return 0
  local bad=$2 msg=$3
  local out
  out=$(go list $list_flag -f '{{.ImportPath}}:{{range .Imports}} {{.}}{{end}}{{range .Deps}} {{.}}{{end}}' $pkgs 2>/dev/null | while read -r pkg deps; do
    for dep in $deps; do
      if [[ $dep =~ $bad ]]; then echo "$pkg $dep"; fi
    done
  done)
  if [[ -n $out ]]; then echo "import rule violated ($msg):"; echo "$out"; fail=1; fi
}
check_no_dep_tagged() { # go-list-tags package-pattern exact-dep-regex message
  local tags=$1 pkgs
  pkgs=$(existing_pkgs "$2")
  [[ -n $pkgs ]] || return 0
  local bad=$3 msg=$4
  local out
  out=$(go list $list_flag -tags "$tags" -f '{{.ImportPath}}:{{range .Imports}} {{.}}{{end}}{{range .Deps}} {{.}}{{end}}' $pkgs 2>/dev/null | while read -r pkg deps; do
    for dep in $deps; do
      if [[ $dep =~ $bad ]]; then echo "$pkg $dep"; fi
    done
  done)
  if [[ -n $out ]]; then echo "import rule violated ($msg):"; echo "$out"; fail=1; fi
}
check_tagged() { # go-list-tags package-pattern forbidden-import-regex message
  local tags=$1 pkgs
  pkgs=$(existing_pkgs "$2")
  [[ -n $pkgs ]] || return 0
  local bad=$3 msg=$4
  local out
  out=$(go list $list_flag -tags "$tags" -f '{{.ImportPath}}: {{join .Imports " "}}' $pkgs 2>/dev/null | grep -E ": .*($bad)" || true)
  if [[ -n $out ]]; then echo "import rule violated ($msg):"; echo "$out"; fail=1; fi
}
check_test_imports_tagged() { # go-list-tags package-pattern forbidden-import-regex allowed-import-regex message
  local tags=$1 pkgs
  pkgs=$(existing_pkgs "$2")
  [[ -n $pkgs ]] || return 0
  local bad=$3 ok=$4 msg=$5
  local out
  out=$(go list $list_flag -tags "$tags" -f '{{.ImportPath}}:{{range .TestImports}} {{.}}{{end}}{{range .XTestImports}} {{.}}{{end}}' $pkgs 2>/dev/null | while read -r pkg imports; do
    for imp in $imports; do
      if [[ $imp =~ $bad && ! $imp =~ $ok ]]; then echo "$pkg $imp"; fi
    done
  done)
  if [[ -n $out ]]; then echo "import rule violated ($msg):"; echo "$out"; fail=1; fi
}

pub_pkgs_re='core|theme|widgets|desktop|dev|netimage|collections|calendar|editor|chart|kit|agent'
layer234_re='theme|widgets|desktop|dev|netimage|collections|calendar|editor|chart|kit'
non_core_pub_dirs='./theme/... ./widgets/... ./desktop/... ./dev/... ./netimage/... ./collections/... ./calendar/... ./editor/... ./chart/... ./kit/... ./agent/...'
all_pub_dirs="./core/... $non_core_pub_dirs"

for goos in darwin linux windows js android ios; do
  export GOOS=$goos
  case $goos in darwin|android|ios) arch=arm64 ;; js) arch=wasm ;; *) arch=amd64 ;; esac
  export GOARCH=$arch
  list_flag=""
  if [[ $goos == ios ]]; then
    # ios/arm64 rejects linking main packages without cgo; -e still reports their imports.
    list_flag="-e"
  fi
  if [[ $goos == js || $goos == android || $goos == ios ]]; then
    export CGO_ENABLED=0
  else
    # No cgo outside the future mobile platform layers (D1200).
    out=$(CGO_ENABLED=1 go list -f '{{if .CgoFiles}}{{.ImportPath}}{{end}}' ./... 2>/dev/null || true)
    if [[ -n $out ]]; then echo "cgo is not allowed (D1200):"; echo "$out"; fail=1; fi
  fi
  check ./examples/... 'github.com/linuxsong/ambi/internal' 'examples use public packages only'
  check_test_imports ./examples/... '^github\.com/linuxsong/ambi/internal(/|$)' '^github\.com/linuxsong/ambi/internal/testexcl$' 'examples tests use public packages and internal/testexcl only (D3410)'
  only ./internal/testexcl 'stdlib-only' 'testexcl uses the standard library only (D3410)'
  outside_testexcl=$(list_pkgs_excluding -x 'github.com/linuxsong/ambi/internal/testexcl')
  check_no_dep "$outside_testexcl" '^testing$' 'non-test packages must not depend on testing'
  only ./internal/cmd/appkit-wait 'github.com/ebitengine/purego(/.*)?|github.com/linuxsong/ambi/internal/runlooptrace' 'the AppKit dispatch probe uses no ambi package but the run-loop trace (D3522, D3523)'
  only ./internal/runlooptrace 'github.com/ebitengine/purego(/.*)?' 'the run-loop trace depends on purego only (D3523)'
  only ./cmd/ambi-agent/... 'github\.com/linuxsong/ambi/agent(/.*)?' 'ambi-agent uses the agent protocol only'
  only ./cmd/ambi-bundle 'github.com/linuxsong/ambi/internal/nativedeps|golang.org/x/image(/.*)?' 'ambi-bundle uses nativedeps and image helpers only'
  if [[ $goos == darwin || $goos == linux || $goos == windows ]]; then
    only ./cmd/ambi-dependencies 'github.com/linuxsong/ambi/internal/nativedeps|golang.org/x/sys/(unix|windows)' 'ambi-dependencies desktop builds use nativedeps and OS sys primitives only'
  else
    only ./cmd/ambi-dependencies 'github.com/linuxsong/ambi/internal/nativedeps' 'ambi-dependencies mobile/js builds use nativedeps and stdlib only'
  fi
  only ./internal/nativedeps 'stdlib-only' 'nativedeps manifest uses the standard library only'

  # Four-layer 12 public package DAG (ADR-128 §3.1/§3.2/§4.2/§5.3).
  check_exact './internal/layout/... ./internal/scene/... ./internal/paint/... ./internal/text/... ./internal/gpu/... ./internal/swrender/... ./internal/svg/... ./internal/cldr/... ./internal/platform/... ./internal/corebridge/...' "^github\.com/linuxsong/ambi/($pub_pkgs_re|ui)(/|$)" 'low-level internal packages must not import public packages'
  check './internal/layout/... ./internal/text/... ./internal/scene/... ./internal/paint/...' 'github.com/linuxsong/ambi/(ui|agent|internal/(gpu|platform))' 'pure packages stay pure'
  check './internal/platform/...' 'github.com/linuxsong/ambi/(ui|internal/(gpu|layout|text))' 'platform depends only on platform types'
  only ./internal/platform/accesskit 'github.com/linuxsong/ambi/internal/platform|github.com/ebitengine/purego' 'AccessKit depends on platform types and purego only'
  check "$all_pub_dirs ./ui/..." 'github.com/linuxsong/ambi/internal/platform/accesskit' 'only platform backends use AccessKit'
  check ./internal/gpu 'github.com/linuxsong/ambi/(ui|agent|internal/(layout|platform/(darwin|x11|win32)))' 'gpu renders scenes only'

  # internal/corebridge: stateless stdlib-only bridge restricted to 4 callers (ADR-128 §4.2).
  only ./internal/corebridge/... 'stdlib-only' 'corebridge uses the standard library only'
  outside_corebridge=$(list_pkgs_excluding -xE 'github\.com/linuxsong/ambi/(core|dev|desktop|internal/(agentserver|corebridge))')
  check_exact "$outside_corebridge" '^github\.com/linuxsong/ambi/internal/corebridge(/|$)' 'only core, dev, desktop and internal/agentserver may import internal/corebridge'
  check_test_imports "$outside_corebridge" '^github\.com/linuxsong/ambi/internal/corebridge(/|$)' '^$' 'only core, dev, desktop and internal/agentserver tests may import internal/corebridge'
  outside_corebridge_dev=$(list_pkgs_excluding -tags ambi_dev -xE 'github\.com/linuxsong/ambi/(core|dev|desktop|internal/(agentserver|corebridge))')
  check_exact_tagged ambi_dev "$outside_corebridge_dev" '^github\.com/linuxsong/ambi/internal/corebridge(/|$)' 'only core, dev, desktop and internal/agentserver may import internal/corebridge under ambi_dev'
  check_test_imports_tagged ambi_dev "$outside_corebridge_dev" '^github\.com/linuxsong/ambi/internal/corebridge(/|$)' '^$' 'only core, dev, desktop and internal/agentserver tests may import internal/corebridge under ambi_dev'

  # internal/agentserver: no core/dev imports; only dev (default) and core (-tags ambi_dev) may import it (ADR-128 §3.2).
  only ./internal/agentserver/... 'github\.com/linuxsong/ambi/(agent|internal/corebridge)(/.*)?|golang\.org/x/sys/(unix|windows)' 'agentserver uses stdlib, agent, corebridge and golang.org/x/sys/(unix|windows) only'
  only_tagged ambi_dev ./internal/agentserver/... 'github\.com/linuxsong/ambi/(agent|internal/corebridge)(/.*)?|golang\.org/x/sys/(unix|windows)' 'agentserver (-tags ambi_dev) uses stdlib, agent, corebridge and golang.org/x/sys/(unix|windows) only'
  outside_agentserver_default=$(list_pkgs_excluding -xE 'github\.com/linuxsong/ambi/(dev|internal/agentserver)')
  check_exact "$outside_agentserver_default" '^github\.com/linuxsong/ambi/internal/agentserver(/|$)' 'default builds outside dev must not import internal/agentserver'
  check_test_imports "$outside_agentserver_default" '^github\.com/linuxsong/ambi/internal/agentserver(/|$)' '^$' 'default builds outside dev must not import internal/agentserver from tests'
  outside_agentserver_dev=$(list_pkgs_excluding -tags ambi_dev -xE 'github\.com/linuxsong/ambi/(core|dev|internal/agentserver)')
  check_exact_tagged ambi_dev "$outside_agentserver_dev" '^github\.com/linuxsong/ambi/internal/agentserver(/|$)' 'only core (-tags ambi_dev) and dev may import internal/agentserver'
  check_test_imports_tagged ambi_dev "$outside_agentserver_dev" '^github\.com/linuxsong/ambi/internal/agentserver(/|$)' '^$' 'only core (-tags ambi_dev) and dev tests may import internal/agentserver'

  # Layer 1: core (distinguish direct imports vs transitive deps).
  # Note: do not check_no_dep encoding/json on core because log/slog in internal/gpu
  # pulls its source package; zero linked symbols are enforced via go tool nm in M1.8/M2.7.
  # internal/text must not depend on regexp on any platform.
  # On darwin, github.com/ebitengine/purego/objc transitively pulls in regexp, so core enforces transitive zero regexp only off darwin.
  check_exact ./core/... "^((net/http|regexp|flag|encoding/json)(/.*)?|github\.com/linuxsong/ambi/internal/(cldr|agentserver)(/.*)?|github\.com/linuxsong/ambi/($layer234_re|agent|ui)(/.*)?)$" 'core default build must not directly import net/http, regexp, flag, encoding/json, internal/cldr, internal/agentserver, agent or upper public layers'
  check_exact ./core/... '^github\.com/ebitengine/purego(/|$)' 'core must not directly import purego (platform/gpu internal packages own FFI bindings)'
  check_no_dep ./core/... '^(net/http(/.*)?|flag|github\.com/linuxsong/ambi/(internal/cldr|agent)(/.*)?)$' 'core must not transitively depend on net/http, flag, internal/cldr or agent'
  check_no_dep ./internal/text/... '^regexp(/.*)?$' 'internal/text must not depend on regexp on any platform'
  if [[ $goos != darwin ]]; then
    check_no_dep ./core/... '^regexp(/.*)?$' "$goos core must not transitively depend on regexp"
  fi

  # Layer 2 -> Layer 3/4 strict one-way DAG.
  check_exact './theme/... ./widgets/... ./desktop/... ./dev/... ./netimage/... ./collections/... ./chart/...' '^github\.com/linuxsong/ambi/(calendar|editor|kit|ui)(/|$)' 'layer 2 packages must not import layer 3, layer 4 or legacy ui'
  check_exact './theme/... ./widgets/... ./desktop/... ./netimage/... ./collections/... ./chart/...' '^github\.com/linuxsong/ambi/dev(/|$)' 'non-dev layer 2 packages must not import dev'
  check_exact './theme/... ./widgets/... ./dev/... ./netimage/... ./collections/... ./chart/...' '^github\.com/linuxsong/ambi/desktop(/|$)' 'cross-platform layer 2 packages must not import desktop'

  # Layer 3 -> Layer 4 strict one-way DAG.
  check_exact './calendar/... ./editor/...' '^github\.com/linuxsong/ambi/(kit|dev|desktop|ui)(/|$)' 'layer 3 packages must not import layer 4 kit, dev, desktop or legacy ui'

  # Layer 4 isolation.
  check_exact './kit/...' '^github\.com/linuxsong/ambi/(dev|desktop|ui|internal)(/|$)' 'layer 4 kit packages must not import dev, desktop, legacy ui or internal packages'

  # Upper public packages must not import ambi internals (calendar: cldr only; dev: corebridge/agentserver only; desktop: corebridge only).
  check_exact './theme/... ./widgets/... ./netimage/... ./collections/... ./editor/... ./kit/...' '^github\.com/linuxsong/ambi/internal(/|$)' 'cross-platform upper public packages must not import ambi internals'
  check_exact_except ./calendar/... '^github\.com/linuxsong/ambi/internal(/|$)' '^github\.com/linuxsong/ambi/internal/cldr(/|$)' 'calendar may only import internal/cldr among ambi internals'
  check_exact_except ./dev/... '^github\.com/linuxsong/ambi/internal(/|$)' '^github\.com/linuxsong/ambi/internal/(corebridge|agentserver)(/|$)' 'dev may only import internal/corebridge and internal/agentserver among ambi internals'
  check_exact_except ./desktop/... '^github\.com/linuxsong/ambi/internal(/|$)' '^github\.com/linuxsong/ambi/internal/corebridge(/|$)' 'desktop may only import internal/corebridge among ambi internals'

  # Only calendar may import internal/cldr among public packages (ADR-128 §3.1).
  check_exact './core/... ./theme/... ./widgets/... ./desktop/... ./dev/... ./netimage/... ./collections/... ./editor/... ./chart/... ./kit/... ./agent/...' '^github\.com/linuxsong/ambi/internal/cldr(/|$)' 'only calendar may import internal/cldr among public packages'

  # Non-core public packages must not import ambi/dev from internal tests (D2-Q5).
  check_internal_test_imports "$non_core_pub_dirs" '^github\.com/linuxsong/ambi/dev(/|$)' '^$' 'non-core public package internal tests must not import ambi/dev (D2-Q5)'

  gpu=github.com/linuxsong/ambi/internal/gpu
  check './internal/gpu ./internal/gpu/webgpu' "github.com/ebitengine/purego|syscall/js|$gpu/(wgpunative|browser|webgputest|metalnative)" 'renderer and interface are backend-independent'
  only ./internal/gpu/webgpu 'github.com/linuxsong/ambi/internal/platform' 'webgpu shares only the surface target'
  only ./internal/gpu/webgputest "$gpu/webgpu|github.com/linuxsong/ambi/internal/platform" 'recording device uses only the device contract and surface target'
  check ./internal/gpu/webgputest 'syscall/js' 'recording device is portable'
  if [[ $goos != js && $goos != android && $goos != ios ]]; then
    only ./internal/gpu/wgpunative "$gpu/webgpu|github.com/linuxsong/ambi/internal/platform|github.com/ebitengine/purego|golang.org/x/sys/windows" 'native binding depends on the device contract'
    only ./internal/cmd/gpu-device-cost "$gpu|$gpu/wgpunative|github.com/linuxsong/ambi/internal/scene|github.com/ebitengine/purego|golang.org/x/sys/windows" 'device cost tool uses GPU, scene and system memory APIs'
  fi
  if [[ $goos == darwin && $arch == arm64 ]]; then
    only ./internal/gpu/metalnative "$gpu/webgpu|github.com/linuxsong/ambi/internal/platform|github.com/ebitengine/purego(/.*)?" 'native Metal backend depends on the device contract, surface target and purego only'
    for metal_tags in ambi_metal_native ambi_metrics,ambi_metal_native; do
      outside_metal_no_wgpu=$(list_pkgs_excluding -tags "$metal_tags" -xE 'github.com/linuxsong/ambi/internal/(gpu/wgpunative|cmd/gpu-device-cost)')
      check_no_dep_tagged "$metal_tags" "$outside_metal_no_wgpu" "^$gpu/wgpunative(/|$)" "$metal_tags packages outside gpu-device-cost must not depend on wgpunative"
      check_test_imports_tagged "$metal_tags" ./core/... "^$gpu/wgpunative(/|$)" '^$' "$metal_tags core tests must not import wgpunative"
      outside_metal_users=$(list_pkgs_excluding -tags "$metal_tags" -x 'github.com/linuxsong/ambi/core')
      check_tagged "$metal_tags" "$outside_metal_users" "$gpu/metalnative" "only core assembles metalnative under $metal_tags"
    done
  else
    only ./internal/gpu/metalnative "$gpu/webgpu" 'non-darwin/arm64 Metal stub depends on webgpu only'
  fi
  outside_default_metal=$(list_pkgs_excluding -x 'github.com/linuxsong/ambi/internal/gpu/metalnative')
  check_no_dep "$outside_default_metal" "^$gpu/metalnative(/|$)" 'default build must not depend on metalnative'
  outside_native_users=$(list_pkgs_excluding -xE 'github.com/linuxsong/ambi/(core|internal/cmd/gpu-device-cost)')
  check "$outside_native_users" "$gpu/wgpunative" 'only desktop core, the device cost tool and tests assemble the native backend'
  if [[ $goos == js || $goos == android || $goos == ios ]]; then
    check ./core/... "$gpu/wgpunative|github.com/linuxsong/ambi/internal/platform/(darwin|x11|wayland|win32)|github.com/ebitengine/purego" "$goos core has no desktop backend or purego binding"
    check ./internal/text 'github.com/ebitengine/purego' "$goos text has no desktop purego binding"
    check './internal/platform/...' 'github.com/ebitengine/purego' "$goos platform packages have no desktop purego binding"
    check ./internal/inputinject 'github.com/ebitengine/purego' "$goos input injection has no desktop purego binding"
  fi
  only ./internal/inputinject 'github.com/ebitengine/purego|golang.org/x/sys/windows' 'input injection uses only system bindings'
  outside_inject=$(list_pkgs_excluding -x 'github.com/linuxsong/ambi/internal/inputinject')
  check "$outside_inject" 'github.com/linuxsong/ambi/internal/inputinject' 'only tests inject system input (D1170)'
  only ./agent/... 'stdlib-only' 'agent protocol uses the standard library only (ADR-128 §3.1)'
  only ./chart 'github.com/linuxsong/ambi/(core|chart)(/.*)?' 'chart uses the standard library, core and chart only'
  only ./chart/internal/... 'github.com/linuxsong/ambi/chart(/.*)?' 'chart internals use the standard library and chart internals only'
  check ./chart/internal/... 'github.com/linuxsong/ambi/internal' 'chart internals do not use ambi internals'
  check './chart/internal/scale/... ./chart/internal/shape/...' 'github.com/linuxsong/ambi/(ui|core|agent|internal)' 'chart scales and shapes are pure'
done
exit $fail
