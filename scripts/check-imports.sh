#!/usr/bin/env bash
# Enforces the dependency direction from docs/ARCHITECTURE.md §2.
set -euo pipefail
cd "$(dirname "$0")/.."
fail=0
list_flag=""
check() { # package-pattern forbidden-import-regex message
  local pkgs=$1 bad=$2 msg=$3
  local out
  out=$(go list $list_flag -f '{{.ImportPath}}: {{join .Imports " "}}' $pkgs 2>/dev/null | grep -E ": .*($bad)" || true)
  if [[ -n $out ]]; then echo "import rule violated ($msg):"; echo "$out"; fail=1; fi
}
only() { # package-pattern allowed-non-std-import-regex message
  local pkgs=$1 re="^($2)$" msg=$3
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
  local pkgs=$1 bad=$2 ok=$3 msg=$4
  local out
  out=$(go list $list_flag -f '{{.ImportPath}}:{{range .TestImports}} {{.}}{{end}}{{range .XTestImports}} {{.}}{{end}}' $pkgs 2>/dev/null | while read -r pkg imports; do
    for imp in $imports; do
      if [[ $imp =~ $bad && ! $imp =~ $ok ]]; then echo "$pkg $imp"; fi
    done
  done)
  if [[ -n $out ]]; then echo "import rule violated ($msg):"; echo "$out"; fail=1; fi
}
check_no_dep() { # package-pattern exact-dep-regex message
  local pkgs=$1 bad=$2 msg=$3
  local out
  out=$(go list $list_flag -f '{{.ImportPath}}:{{range .Imports}} {{.}}{{end}}{{range .Deps}} {{.}}{{end}}' $pkgs 2>/dev/null | while read -r pkg deps; do
    for dep in $deps; do
      if [[ $dep =~ $bad ]]; then echo "$pkg $dep"; fi
    done
  done)
  if [[ -n $out ]]; then echo "import rule violated ($msg):"; echo "$out"; fail=1; fi
}
check_no_dep_tagged() { # go-list-tags package-pattern exact-dep-regex message
  local tags=$1 pkgs=$2 bad=$3 msg=$4
  local out
  out=$(go list $list_flag -tags "$tags" -f '{{.ImportPath}}:{{range .Imports}} {{.}}{{end}}{{range .Deps}} {{.}}{{end}}' $pkgs 2>/dev/null | while read -r pkg deps; do
    for dep in $deps; do
      if [[ $dep =~ $bad ]]; then echo "$pkg $dep"; fi
    done
  done)
  if [[ -n $out ]]; then echo "import rule violated ($msg):"; echo "$out"; fail=1; fi
}
check_tagged() { # go-list-tags package-pattern forbidden-import-regex message
  local tags=$1 pkgs=$2 bad=$3 msg=$4
  local out
  out=$(go list $list_flag -tags "$tags" -f '{{.ImportPath}}: {{join .Imports " "}}' $pkgs 2>/dev/null | grep -E ": .*($bad)" || true)
  if [[ -n $out ]]; then echo "import rule violated ($msg):"; echo "$out"; fail=1; fi
}
check_test_imports_tagged() { # go-list-tags package-pattern forbidden-import-regex allowed-import-regex message
  local tags=$1 pkgs=$2 bad=$3 ok=$4 msg=$5
  local out
  out=$(go list $list_flag -tags "$tags" -f '{{.ImportPath}}:{{range .TestImports}} {{.}}{{end}}{{range .XTestImports}} {{.}}{{end}}' $pkgs 2>/dev/null | while read -r pkg imports; do
    for imp in $imports; do
      if [[ $imp =~ $bad && ! $imp =~ $ok ]]; then echo "$pkg $imp"; fi
    done
  done)
  if [[ -n $out ]]; then echo "import rule violated ($msg):"; echo "$out"; fail=1; fi
}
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
  check_test_imports ./examples/... '^github.com/linuxsong/ambi/internal(/|$)' '^github.com/linuxsong/ambi/internal/testexcl$' 'examples tests use public packages and internal/testexcl only (D3410)'
  only ./internal/testexcl 'stdlib-only' 'testexcl uses the standard library only (D3410)'
  outside_testexcl=$(go list $list_flag ./... | grep -vx 'github.com/linuxsong/ambi/internal/testexcl')
  check_no_dep "$outside_testexcl" '^testing$' 'non-test packages must not depend on testing'
  check ./internal/loads/... 'github.com/linuxsong/ambi/internal' 'loads use public packages only'
  only ./internal/cmd/load 'github.com/linuxsong/ambi/(ui|agent|chart|internal/loads)(/.*)?' 'the load runner uses public packages and loads only'
  only ./internal/cmd/inputprobe 'github.com/linuxsong/ambi/(ui|agent)(/.*)?' 'the input probe uses public packages only'
  only ./internal/cmd/appkit-wait 'github.com/ebitengine/purego(/.*)?|github.com/linuxsong/ambi/internal/runlooptrace' 'the AppKit dispatch probe uses no ambi package but the run-loop trace (D3522, D3523)'
  only ./internal/runlooptrace 'github.com/ebitengine/purego(/.*)?' 'the run-loop trace depends on purego only (D3523)'
  check ./cmd/ambi-agent 'github.com/linuxsong/ambi/(internal|ui)' 'ambi-agent uses the agent protocol only'
  only ./cmd/ambi-bundle 'github.com/linuxsong/ambi/internal/nativedeps|golang.org/x/image(/.*)?' 'ambi-bundle uses nativedeps and image helpers only'
  if [[ $goos == darwin || $goos == linux || $goos == windows ]]; then
    only ./cmd/ambi-dependencies 'github.com/linuxsong/ambi/internal/nativedeps|golang.org/x/sys/(unix|windows)' 'ambi-dependencies desktop builds use nativedeps and OS sys primitives only'
  else
    only ./cmd/ambi-dependencies 'github.com/linuxsong/ambi/internal/nativedeps' 'ambi-dependencies mobile/js builds use nativedeps and stdlib only'
  fi
  only ./internal/nativedeps 'stdlib-only' 'nativedeps manifest uses the standard library only'
  check './internal/layout/... ./internal/text/... ./internal/scene/... ./internal/paint/...' 'github.com/linuxsong/ambi/(ui|agent|internal/(gpu|platform))' 'pure packages stay pure'
  check './internal/platform/...' 'github.com/linuxsong/ambi/(ui|internal/(gpu|layout|text))' 'platform depends only on platform types'
  only ./internal/platform/accesskit 'github.com/linuxsong/ambi/internal/platform|github.com/ebitengine/purego' 'AccessKit depends on platform types and purego only'
  check './ui/... ./agent/... ./chart/...' 'github.com/linuxsong/ambi/internal/platform/accesskit' 'only platform backends use AccessKit'
  check ./internal/gpu 'github.com/linuxsong/ambi/(ui|agent|internal/(layout|platform/(darwin|x11|win32)))' 'gpu renders scenes only'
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
      outside_metal_no_wgpu=$(go list $list_flag -tags "$metal_tags" ./... | grep -vxE 'github.com/linuxsong/ambi/internal/(gpu/wgpunative|cmd/gpu-device-cost)')
      check_no_dep_tagged "$metal_tags" "$outside_metal_no_wgpu" "^$gpu/wgpunative(/|$)" "$metal_tags packages outside gpu-device-cost must not depend on wgpunative"
      check_test_imports_tagged "$metal_tags" ./ui "^$gpu/wgpunative(/|$)" '^$' "$metal_tags ui tests must not import wgpunative"
      outside_metal_users=$(go list $list_flag -tags "$metal_tags" ./... | grep -vx 'github.com/linuxsong/ambi/ui')
      check_tagged "$metal_tags" "$outside_metal_users" "$gpu/metalnative" "only ui assembles metalnative under $metal_tags"
    done
  else
    only ./internal/gpu/metalnative "$gpu/webgpu" 'non-darwin/arm64 Metal stub depends on webgpu only'
  fi
  outside_default_metal=$(go list $list_flag ./... | grep -vx 'github.com/linuxsong/ambi/internal/gpu/metalnative')
  check_no_dep "$outside_default_metal" "^$gpu/metalnative(/|$)" 'default build must not depend on metalnative'
  outside_native_users=$(go list $list_flag ./... | grep -vxE 'github.com/linuxsong/ambi/(ui|internal/cmd/gpu-device-cost)')
  check "$outside_native_users" "$gpu/wgpunative" 'only desktop ui, the device cost tool and tests assemble the native backend'
  if [[ $goos == js || $goos == android || $goos == ios ]]; then
    check ./ui "$gpu/wgpunative|github.com/linuxsong/ambi/internal/platform/(darwin|x11|wayland|win32)|github.com/ebitengine/purego" "$goos ui has no desktop backend or purego binding"
    check ./internal/text 'github.com/ebitengine/purego' "$goos text has no desktop purego binding"
    check './internal/platform/...' 'github.com/ebitengine/purego' "$goos platform packages have no desktop purego binding"
    check ./internal/inputinject 'github.com/ebitengine/purego' "$goos input injection has no desktop purego binding"
  fi
  only ./internal/inputinject 'github.com/ebitengine/purego|golang.org/x/sys/windows' 'input injection uses only system bindings'
  outside_inject=$(go list $list_flag ./... | grep -vx 'github.com/linuxsong/ambi/internal/inputinject')
  check "$outside_inject" 'github.com/linuxsong/ambi/internal/inputinject' 'only tests inject system input (D1170)'
  only ./internal/uibridge 'stdlib-only' 'uibridge uses the standard library only'
  check ./agent/... 'github.com/linuxsong/ambi/(ui|internal)' 'agent protocol is standalone'
  only ./chart 'github.com/linuxsong/ambi/ui|github.com/linuxsong/ambi/chart(/.*)?|github.com/linuxsong/ambi/internal/uibridge' 'chart uses the standard library, ui, chart and uibridge only'
  only ./chart/internal/... 'github.com/linuxsong/ambi/chart(/.*)?' 'chart internals use the standard library and chart internals only'
  check ./chart/internal/... 'github.com/linuxsong/ambi/internal' 'chart internals do not use ambi internals'
  check './chart/internal/scale/... ./chart/internal/shape/...' 'github.com/linuxsong/ambi/(ui|agent|internal)' 'chart scales and shapes are pure'
done
exit $fail
