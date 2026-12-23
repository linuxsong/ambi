#!/usr/bin/env bash
# Runs the tests of cross-platform packages as js/wasm under Node (D1201).
# --list prints the selection without requiring Node. Other arguments go to
# go test. Dynamically discovers packages via `go list ./...`, excluding
# desktop cmd/, e2e/, scripts/, and internal/cmd/ambi-test (whose tests spawn
# Git and other real processes).
set -euo pipefail
cd "$(dirname "$0")/.."
export GOOS=js GOARCH=wasm

list_selected_packages() {
  local all_pkgs
  all_pkgs=$(go list ./...) || return $?
  printf '%s\n' "$all_pkgs" |
    { grep -vE '^github\.com/linuxsong/ambi/(cmd|e2e|scripts)(/|$)|^github\.com/linuxsong/ambi/internal/cmd/ambi-test(/|$)' || [[ $? -eq 1 ]]; }
}

if [[ ${1:-} == --list ]]; then
  list_selected_packages
  exit 0
fi

command -v node >/dev/null || { echo "wasm-test: node is required" >&2; exit 1; }

has_pkg=0
term_idx=-1
args=("$@")
i=0
while (( i < ${#args[@]} )); do
  tok=${args[$i]}
  case "$tok" in
    --|-args|--args)
      term_idx=$i
      break
      ;;
    --*=*|-*=*)
      i=$((i + 1))
      continue
      ;;
    -*)
      name=${tok#-}
      name=${name#-}
      name=${name#test.}
      case "$name" in
        p|run|skip|bench|benchtime|count|cpu|parallel|timeout|tags|fuzz|fuzztime|fuzzminimizetime|list|shuffle|vet|outputdir|covermode|coverpkg|coverprofile|cpuprofile|memprofile|memprofilerate|blockprofile|blockprofilerate|mutexprofile|mutexprofilefraction|trace|o|exec|ldflags|gcflags|asmflags|mod|modfile|overlay|pkgdir|C|toolexec|buildmode|compiler|gccgoflags|installsuffix|pgo)
          if (( i + 1 >= ${#args[@]} )); then
            echo "wasm-test: missing value for $tok" >&2
            exit 2
          fi
          i=$((i + 2))
          continue
          ;;
        *)
          i=$((i + 1))
          continue
          ;;
      esac
      ;;
    *)
      has_pkg=1
      i=$((i + 1))
      ;;
  esac
done

if (( has_pkg == 1 )); then
  exec go test -exec "$PWD/scripts/wasm-exec.sh" "$@"
fi

packages=$(list_selected_packages)
if [[ -z $packages ]]; then
  echo "wasm-test: no packages selected" >&2
  exit 1
fi
pkg_list=()
while IFS= read -r pkg; do
  [[ -n $pkg ]] && pkg_list[${#pkg_list[@]}]=$pkg
done <<<"$packages"

if (( term_idx >= 0 )); then
  before=("${args[@]:0:$term_idx}")
  after=("${args[@]:$term_idx}")
  exec go test -exec "$PWD/scripts/wasm-exec.sh" ${before[@]+"${before[@]}"} "${pkg_list[@]}" "${after[@]}"
fi
exec go test -exec "$PWD/scripts/wasm-exec.sh" ${args[@]+"${args[@]}"} "${pkg_list[@]}"
