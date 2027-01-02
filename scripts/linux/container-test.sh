#!/usr/bin/env bash
# Run Linux GUI suites against the current worktree.
#
#   scripts/linux/container-test.sh [--arch <amd64|arm64>] <group>...
#                                               groups: x11 x11-wm wayland sway ime
#                                               wayland-ime wpe gpu vulkan-native, or all
#   scripts/linux/container-test.sh [--arch <amd64|arm64>] prepare
#                                               build the GUI and IME images and
#                                               cache the native libraries once
#
# Architecture: --arch <amd64|arm64> (or --arch=<arch>), then AMBI_LINUX_ARCH,
# otherwise inferred from host uname -m (x86_64|amd64 -> amd64,
# arm64|aarch64 -> arm64).
#
# The loads group (not in all) runs the e2e load tests on X11 (D1170, D1171)
# and copies their run directories to $AMBI_LOAD_OUT (required); set
# AMBI_LOAD_DURATION to measure longer than the tests' default and
# AMBI_LOAD_RUN to select tests. scripts/load-matrix.sh linux wraps it.
#
# Docker daemon: DOCKER_HOST or DOCKER_CONTEXT when set; otherwise the colima
# instance ambi-atspi, dedicated to these tests, when its profile exists
# (${COLIMA_HOME:-~/.colima}/ambi-atspi); otherwise docker's current context.
# A Colima VM needs at least 5632 MiB (5.5 GiB) of memory: cold builds of
# the ui test package were OOM-killed on 4 GiB and pass on 6 GiB. Create or
# start the instance with: colima start ambi-atspi --cpu 4 --memory 8
# On a native Linux Docker host (non-Colima), at least 3072 MiB of RAM and
# 5632 MiB of RAM + swap are required (override via AMBI_MIN_DOCKER_MEMORY_MIB).
#
#   AMBI_LINUX_ACCESSKIT=0|1 (unset or empty defaults to 1 without forcing
#                            AMBI_ACCESSKIT=1; explicit 1 sets AMBI_ACCESSKIT=1
#                            and clears AMBI_ATSPI_NATIVE; 0 omits
#                            libaccesskit.so, sets AMBI_ATSPI_NATIVE=1, clears
#                            AMBI_ACCESSKIT/AMBI_ACCESSKIT_LIB, and runs
#                            ./internal/platform/atspi/ with
#                            AMBI_REQUIRE_ATSPI_CONSTANTS=1)
#
# Exit status: 0 pass, 1 failure, 2 needs a person (Docker unavailable, the
# ambi-atspi instance stopped, too little memory, or an image or native
# library missing in an unattended run, or no WPE image).
# The test runner sets AMBI_TEST_UNATTENDED=1 and AMBI_TEST_SESSION; every
# container carries the label ambi.test.session=<session> and is removed by
# that label when the script exits. The runner bounds the run time and removes
# the session's containers again after the step.
set -euo pipefail

usage() {
  echo "Usage: scripts/linux/container-test.sh [--arch <amd64|arm64>] <prepare|x11|x11-wm|wayland|sway|ime|wayland-ime|wpe|gpu|vulkan-native|loads|all>..." >&2
}

cli_arch=
cli_arch_set=0
positional=()
while [[ $# -gt 0 ]]; do
  case "$1" in
    --arch)
      if [[ $# -lt 2 || -z ${2:-} ]]; then
        echo "container-test: --arch requires amd64 or arm64" >&2
        usage
        exit 1
      fi
      cli_arch=$2
      cli_arch_set=1
      shift 2
      ;;
    --arch=*)
      cli_arch=${1#--arch=}
      if [[ -z $cli_arch ]]; then
        echo "container-test: --arch= requires amd64 or arm64" >&2
        usage
        exit 1
      fi
      cli_arch_set=1
      shift
      ;;
    --)
      shift
      while [[ $# -gt 0 ]]; do
        positional[${#positional[@]}]=$1
        shift
      done
      ;;
    -*)
      echo "container-test: unknown option: $1" >&2
      usage
      exit 1
      ;;
    *)
      positional[${#positional[@]}]=$1
      shift
      ;;
  esac
done

if [[ ${#positional[@]} -eq 0 ]]; then
  usage
  exit 1
fi

raw_arch=
arch_source=
if (( cli_arch_set )); then
  raw_arch=$cli_arch
  arch_source="--arch"
elif [[ -n ${AMBI_LINUX_ARCH:-} ]]; then
  raw_arch=$AMBI_LINUX_ARCH
  arch_source="AMBI_LINUX_ARCH"
else
  raw_arch=$(uname -m)
  arch_source="host uname -m"
fi
case "$raw_arch" in
  amd64|x86_64) arch=amd64 ;;
  arm64|aarch64) arch=arm64 ;;
  *)
    echo "container-test: unsupported Linux architecture '$raw_arch' from $arch_source (expected amd64 or arm64)" >&2
    exit 1
    ;;
esac

prepare=0
groups=()
add_group() {
  local g=$1 existing
  for existing in ${groups[@]+"${groups[@]}"}; do
    if [[ $existing == "$g" ]]; then
      return 0
    fi
  done
  groups[${#groups[@]}]=$g
}

for arg in "${positional[@]}"; do
  case "$arg" in
    prepare)
      if [[ ${#positional[@]} -ne 1 ]]; then
        usage
        exit 1
      fi
      prepare=1
      ;;
    x11|x11-wm|wayland|sway|ime|wayland-ime|wpe|gpu|vulkan-native|loads)
      add_group "$arg"
      ;;
    all)
      for g in x11 x11-wm wayland sway ime gpu; do
        add_group "$g"
      done
      ;;
    *)
      usage
      exit 1
      ;;
  esac
done

unattended=${AMBI_TEST_UNATTENDED:-0}
linux_accesskit_explicit=0
if [[ -n ${AMBI_LINUX_ACCESSKIT:-} ]]; then
  linux_accesskit_explicit=1
fi
linux_accesskit=${AMBI_LINUX_ACCESSKIT:-1}
case "$linux_accesskit" in
  0|1) ;;
  *)
    echo "container-test: AMBI_LINUX_ACCESSKIT must be 0 or 1 (got '$linux_accesskit')" >&2
    exit 1
    ;;
esac
for group in ${groups[@]+"${groups[@]}"}; do
  if [[ $group == loads && -z ${AMBI_LOAD_OUT:-} ]]; then
    echo "container-test: the loads group needs AMBI_LOAD_OUT, the directory for the run directories" >&2
    exit 1
  fi
done
if (( prepare )) && [[ $unattended == 1 ]]; then
  echo "container-test: image preparation is disabled in unattended runs; run scripts/linux/container-test.sh --arch $arch prepare once by hand" >&2
  exit 2
fi

# Keep the default daemon and the memory threshold in step with
# internal/cmd/ambi-test/host_probe.go (ambiColimaProfile, minDockerMemoryMiB).
colima_profile=ambi-atspi
min_docker_memory_mib=5632
min_linux_phys_memory_mib=3072
min_docker_memory_override=0
if [[ -n ${AMBI_MIN_DOCKER_MEMORY_MIB:-} ]]; then
  if [[ ! ${AMBI_MIN_DOCKER_MEMORY_MIB} =~ ^(0|[1-9][0-9]*)$ ]]; then
    echo "container-test: invalid AMBI_MIN_DOCKER_MEMORY_MIB='${AMBI_MIN_DOCKER_MEMORY_MIB}' (expected base-10 non-negative integer MiB)" >&2
    exit 1
  fi
  min_docker_memory_mib=$((10#${AMBI_MIN_DOCKER_MEMORY_MIB}))
  min_docker_memory_override=1
fi
colima_start_hint="colima start $colima_profile --cpu 4 --memory 8"
docker_target="docker's current context"
colima_default=0
if [[ -n ${DOCKER_HOST:-} ]]; then
  docker_target="DOCKER_HOST=$DOCKER_HOST"
elif [[ -n ${DOCKER_CONTEXT:-} ]]; then
  docker_target="DOCKER_CONTEXT=$DOCKER_CONTEXT"
else
  colima_home=${COLIMA_HOME:-${HOME:+$HOME/.colima}}
  if [[ -n $colima_home && -f $colima_home/$colima_profile/colima.yaml ]]; then
    export DOCKER_HOST="unix://$colima_home/$colima_profile/docker.sock"
    docker_target="colima instance $colima_profile (DOCKER_HOST=$DOCKER_HOST)"
    colima_default=1
  fi
fi
if ! command -v docker >/dev/null; then
  echo "container-test: Docker is unavailable (no docker CLI)" >&2
  exit 2
fi
if ! docker_memory=$(docker info --format '{{.MemTotal}}' 2>/dev/null); then
  if (( colima_default )); then
    echo "container-test: colima instance $colima_profile is not running; start it with: colima start $colima_profile" >&2
  else
    echo "container-test: Docker is unavailable via $docker_target (docker info failed); the dedicated instance is created with: $colima_start_hint" >&2
  fi
  exit 2
fi
docker_memory=${docker_memory//[[:space:]]/}
if [[ ! $docker_memory =~ ^[0-9]+$ ]]; then
  echo "container-test: docker info via $docker_target did not report the memory ('$docker_memory')" >&2
  exit 2
fi
docker_phys_mib=$((10#$docker_memory / 1048576))

resolve_docker_endpoint() {
  local ctx_name ep
  if [[ -n ${DOCKER_HOST:-} ]]; then
    printf '%s\n' "$DOCKER_HOST"
    return 0
  fi
  ctx_name=${DOCKER_CONTEXT:-}
  if [[ -n $ctx_name ]]; then
    ep=$(docker context inspect "$ctx_name" --format '{{.Endpoints.docker.Host}}' 2>/dev/null || true)
    if [[ -n $ep ]]; then
      printf '%s\n' "$ep"
      return 0
    fi
    if [[ $ctx_name == default ]]; then
      printf 'unix:///var/run/docker.sock\n'
      return 0
    fi
    return 1
  fi
  ep=$(docker context inspect --format '{{.Endpoints.docker.Host}}' 2>/dev/null || true)
  if [[ -n $ep ]]; then
    printf '%s\n' "$ep"
    return 0
  fi
  ctx_name=$(docker context show 2>/dev/null || true)
  if [[ -z $ctx_name || $ctx_name == default ]]; then
    printf 'unix:///var/run/docker.sock\n'
    return 0
  fi
  return 1
}

is_local_linux_docker() {
  local host_os endpoint
  host_os=$(uname -s)
  [[ $host_os == Linux ]] || return 1
  (( ! colima_default )) || return 1
  if ! endpoint=$(resolve_docker_endpoint); then
    return 1
  fi
  case "$endpoint" in
    unix:///*)
      case "$endpoint" in
        *colima*) return 1 ;;
        *) return 0 ;;
      esac
      ;;
    *) return 1 ;;
  esac
}

meminfo_file=${AMBI_PROC_MEMINFO:-/proc/meminfo}
checked_linux_meminfo=0
if (( ! min_docker_memory_override )) && is_local_linux_docker && [[ -r $meminfo_file ]]; then
  if mem_pair=$(awk '
    $1 == "MemTotal:" { mem = $2 }
    $1 == "SwapTotal:" { swap = $2 }
    END {
      if (mem == "" || mem !~ /^[0-9]+$/) exit 1
      if (swap == "") swap = 0
      if (swap !~ /^[0-9]+$/) exit 1
      printf "%s %s\n", mem, swap
    }
  ' "$meminfo_file"); then
    checked_linux_meminfo=1
    host_mem_kib=${mem_pair%% *}
    host_swap_kib=${mem_pair##* }
    host_phys_mib=$((10#$host_mem_kib / 1024))
    host_swap_mib=$((10#$host_swap_kib / 1024))
    phys_mib=$docker_phys_mib
    if (( host_phys_mib < phys_mib )); then
      phys_mib=$host_phys_mib
    fi
    if (( phys_mib < min_linux_phys_memory_mib )); then
      echo "container-test: the Linux Docker host behind $docker_target has $phys_mib MiB of RAM, less than the $min_linux_phys_memory_mib MiB minimum" >&2
      exit 2
    fi
    total_mem_mib=$((phys_mib + host_swap_mib))
    if (( total_mem_mib < min_docker_memory_mib )); then
      echo "container-test: the Linux Docker host behind $docker_target has $phys_mib MiB of RAM + $host_swap_mib MiB swap ($total_mem_mib MiB total), less than the $min_docker_memory_mib MiB needed" >&2
      exit 2
    fi
    echo "container-test: Docker via $docker_target (linux/$arch), $phys_mib MiB RAM + $host_swap_mib MiB swap"
  fi
fi

if (( ! checked_linux_meminfo )); then
  if (( docker_phys_mib < min_docker_memory_mib )); then
    echo "container-test: the Docker VM behind $docker_target has $docker_phys_mib MiB of memory, less than the $min_docker_memory_mib MiB the Linux container groups need (cold builds of the ui test package are OOM-killed on 4 GiB); use: $colima_start_hint" >&2
    exit 2
  fi
  echo "container-test: Docker via $docker_target (linux/$arch), $docker_phys_mib MiB"
fi

cd "$(dirname "$0")/../.." || exit 1
# shellcheck source=scripts/lib/native-deps.sh
source scripts/lib/native-deps.sh
# shellcheck source=scripts/lib/container-prune.sh
source scripts/lib/container-prune.sh

hash_file_sha256() {
  if command -v sha256sum >/dev/null; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

hash_stdin_sha256() {
  if command -v sha256sum >/dev/null; then
    sha256sum | awk '{print $1}'
  else
    shasum -a 256 | awk '{print $1}'
  fi
}

tmp_root=${TMPDIR:-/tmp}
scratch=$(mktemp -d "${tmp_root%/}/ambi-gui.XXXXXX") || exit 1
session=${AMBI_TEST_SESSION:-container-test-$$-${scratch##*.}}

remove_session_containers() {
  local ids
  ids=$(docker ps -aq --filter "label=ambi.test.session=$session" 2>/dev/null) || return 0
  if [[ -n $ids ]]; then
    # shellcheck disable=SC2086 # one container ID per word
    docker rm -f $ids >/dev/null 2>&1 || true
  fi
}

cleanup() {
  set +e
  trap - EXIT INT TERM
  remove_session_containers
  rm -rf "$scratch"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

need_gui=0
need_ime=0
need_wpe=0
if (( prepare )); then
  need_gui=1
  need_ime=1
else
  for group in "${groups[@]}"; do
    case "$group" in
      ime|wayland-ime|x11-wm) need_ime=1 ;;
      x11|wayland|sway|gpu|vulkan-native|loads) need_gui=1 ;;
      wpe) need_wpe=1 ;;
    esac
  done
fi

# Image states: 0 ready, 1 build failed, 2 missing in an unattended run.
gui_repo="ambi-gui-linux-$arch"
gui_dockerfile=scripts/linux/gui.Dockerfile
ime_repo="ambi-ime-linux-$arch"
ime_dockerfile=scripts/linux/ime.Dockerfile
image=
ime_image=
gui_state=2
ime_state=2
wpe_state=2
if (( need_gui || need_ime )); then
  gui_digest=$(hash_file_sha256 "$gui_dockerfile") || exit 1
  image="$gui_repo:$gui_digest"
fi

# image_state <ref> prints 0 when the image exists, 2 when it is missing in an
# unattended run, and 3 when it has to be built.
image_state() {
  if docker image inspect "$1" >/dev/null 2>&1; then
    echo 0
  elif [[ $unattended == 1 ]]; then
    echo 2
  else
    echo 3
  fi
}

report_image() { # report_image <state> <ref>
  case "$1" in
    1) echo "container-test: docker build failed for $2" >&2 ;;
    2) echo "container-test: image $2 missing; run scripts/linux/container-test.sh --arch $arch prepare once by hand" >&2 ;;
  esac
}

if (( need_ime )); then
  ime_digest=$( { printf '%s\n' "$gui_digest"; cat "$ime_dockerfile"; } | hash_stdin_sha256 ) || exit 1
  ime_image="$ime_repo:$ime_digest"
  ime_state=$(image_state "$ime_image")
  if (( ime_state == 3 )); then
    # Building the IME image needs its GUI base.
    need_gui=1
  fi
fi
if (( need_gui )); then
  gui_state=$(image_state "$image")
  if (( gui_state == 3 )); then
    if docker build --platform "linux/$arch" -t "$image" - <"$gui_dockerfile"; then
      ambi_prune_stale_repo_images "$gui_repo" "$image"
      gui_state=0
    else
      gui_state=1
    fi
  fi
  report_image "$gui_state" "$image"
fi
if (( need_ime )); then
  if (( ime_state == 3 )); then
    if (( gui_state != 0 )); then
      ime_state=$gui_state
    elif docker build --platform "linux/$arch" --build-arg "BASE=$image" -t "$ime_image" -f "$ime_dockerfile" scripts/linux; then
      ambi_prune_stale_repo_images "$ime_repo" "$ime_image"
      ime_state=0
    else
      ime_state=1
    fi
  fi
  report_image "$ime_state" "$ime_image"
fi
if (( need_wpe )); then
  if [[ -z ${AMBI_LINUX_WPE_IMAGE:-} ]]; then
    echo "container-test: wpe needs WPEPlatform 2.54+, which the Ubuntu 26.10 image lacks; set AMBI_LINUX_WPE_IMAGE or run scripts/linux/wpe-e2e-test.sh in the WPE Arch container" >&2
  elif docker image inspect "$AMBI_LINUX_WPE_IMAGE" >/dev/null 2>&1; then
    wpe_state=0
  else
    echo "container-test: WPE image $AMBI_LINUX_WPE_IMAGE missing locally; build or pull it first" >&2
  fi
fi

if (( prepare )); then
  if (( gui_state != 0 || ime_state != 0 )); then
    exit 1
  fi
  echo "container-test: images ready ($image, $ime_image)"
  if [[ ${AMBI_AUTO_FETCH:-1} == 1 ]]; then
    go run ./cmd/ambi-dependencies download -target "linux-$arch" -components wgpu,accesskit || exit 1
  fi
  exit 0
fi

group_state() {
  case "$1" in
    x11|wayland|sway|gpu|vulkan-native|loads) echo "$gui_state" ;;
    ime|wayland-ime|x11-wm) echo "$ime_state" ;;
    wpe) echo "$wpe_state" ;;
  esac
}

status=0
ready=0
for group in "${groups[@]}"; do
  state=$(group_state "$group")
  if (( state == 0 )); then
    ready=1
  elif (( state == 1 )); then
    status=1
  elif (( status == 0 )); then
    status=2
  fi
done
if (( ! ready )); then
  exit "$status"
fi

# Stage the Linux native libraries in $scratch/deps; never write to the
# worktree's or the main repository's third_party (it may be shared).
stage_linux_native_dep() {
  local component=$1 target=$2 rel_dir=$3 verify_relpath=$4
  local found dst_root="$scratch/deps"
  mkdir -p "$dst_root/$(dirname "$rel_dir")" || return 1
  if found=$(ambi_find_third_party "$component" "$target" "$verify_relpath" "$PWD"); then
    cp -R -L "$(dirname "$found")" "$dst_root/$rel_dir" || return 1
    return 0
  fi
  if go run ./cmd/ambi-dependencies install -offline -components "$component" -target "$target" -dir "$dst_root" >&2 &&
    ambi_verify_third_party "$component" "$target" "$verify_relpath" "$dst_root" "$PWD" >/dev/null; then
    return 0
  fi
  if [[ ${AMBI_AUTO_FETCH:-1} == 1 && $unattended != 1 ]]; then
    go run ./cmd/ambi-dependencies install -components "$component" -target "$target" -dir "$dst_root" >&2 || return 1
    ambi_verify_third_party "$component" "$target" "$verify_relpath" "$dst_root" "$PWD" >/dev/null || return 1
    return 0
  fi
  echo "container-test: $component ($target) is not in the worktree, the main repository or the offline cache; run once: go run ./cmd/ambi-dependencies download -target $target -components $component" >&2
  return 2
}

need_wgpu=0
need_accesskit=0
for group in "${groups[@]}"; do
  if [[ $group != vulkan-native ]]; then
    need_wgpu=1
    if [[ $linux_accesskit == 1 ]]; then
      need_accesskit=1
    fi
  fi
done

stage_status=0
if (( need_wgpu )); then
  stage_linux_native_dep wgpu "linux-$arch" "third_party/wgpu/linux-$arch" "wgpu/linux-$arch/libwgpu_native.so" || stage_status=$?
fi
if (( stage_status == 0 && need_accesskit )); then
  stage_linux_native_dep accesskit "linux-$arch" "third_party/accesskit/linux-$arch" "accesskit/linux-$arch/libaccesskit.so" || stage_status=$?
fi
if (( stage_status != 0 )); then
  exit "$stage_status"
fi

# Use current file contents, including non-ignored untracked files. List
# files explicitly so tar does not recurse into a nested checkout; the staged
# native libraries are appended from $scratch/deps when needed.
ls_excludes=(":(exclude)third_party/wgpu/linux-$arch" ":(exclude)third_party/accesskit/linux-$arch")
if (( ! need_wgpu )); then
  ls_excludes+=(":(exclude)third_party/wgpu")
fi
if (( ! need_accesskit )); then
  ls_excludes+=(":(exclude)third_party/accesskit")
fi
git ls-files -z -co --exclude-standard -- . "${ls_excludes[@]}" |
  while IFS= read -r -d '' file; do
    if [[ -f $file || -L $file ]]; then
      printf '%s\0' "$file"
    fi
  done >"$scratch/files" || exit 1
COPYFILE_DISABLE=1 tar --no-xattrs --no-recursion --null -cf "$scratch/payload.tar" -T "$scratch/files" || exit 1
if [[ -d "$scratch/deps/third_party" ]]; then
  COPYFILE_DISABLE=1 tar --no-xattrs -rf "$scratch/payload.tar" -C "$scratch/deps" third_party || exit 1
fi

has_x11_group=0
for group in ${groups[@]+"${groups[@]}"}; do
  if [[ $group == x11 ]]; then
    has_x11_group=1
  fi
done

run_group() {
  local group=$1 limit rc=0 start=$SECONDS state
  local docker_env=()
  local run_image=$image
  state=$(group_state "$group")
  if (( state != 0 )); then
    echo "container-test: $group skipped (status $state)" >&2
    return "$state"
  fi
  case "$group" in
    x11|wayland|ime|wayland-ime|loads) limit=1500s ;;
    sway) limit=600s ;;
    x11-wm|gpu|vulkan-native|wpe) limit=1200s ;;
  esac
  case "$group" in
    x11-wm|ime|wayland-ime) run_image=$ime_image ;;
    wpe) run_image=$AMBI_LINUX_WPE_IMAGE ;;
  esac
  if [[ $group == wayland || $group == wpe ]]; then
    docker_env+=(-e "MESA_VK_WSI_DEBUG=${MESA_VK_WSI_DEBUG-nowlts}")
  fi
  # Never pass --rm so docker inspect State.OOMKilled runs reliably before docker rm -f.
  if [[ $group == loads ]]; then
    docker_env+=(-e "AMBI_LOAD_DURATION=${AMBI_LOAD_DURATION:-}" -e "AMBI_LOAD_STARTUPS=${AMBI_LOAD_STARTUPS:-}" -e "AMBI_LOAD_RUN=${AMBI_LOAD_RUN:-^TestLoad}")
  fi
  if [[ $group == gpu ]]; then
    docker_env+=(-e "AMBI_GPU_TEST_TIMEOUT=${AMBI_GPU_TEST_TIMEOUT:-18m}")
  fi
  if [[ $group == vulkan-native ]]; then
    docker_env+=(-e "AMBI_WGPU_LIB=")
    if [[ -n ${MESA_VK_WSI_DEBUG+x} ]]; then
      docker_env+=(-e "MESA_VK_WSI_DEBUG=$MESA_VK_WSI_DEBUG")
    fi
  fi
  if [[ $group == x11-wm && $has_x11_group == 1 ]]; then
    docker_env+=(-e "AMBI_X11_ONLY_WM=1")
  fi
  docker_env+=(-e "AMBI_LINUX_ACCESSKIT=$linux_accesskit" -e "AMBI_LINUX_ARCH=$arch")
  if [[ $linux_accesskit == 0 ]]; then
    docker_env+=(-e "AMBI_ATSPI_NATIVE=1" -e "AMBI_ACCESSKIT=" -e "AMBI_ACCESSKIT_LIB=")
  elif (( linux_accesskit_explicit )); then
    docker_env+=(-e "AMBI_ACCESSKIT=1" -e "AMBI_ATSPI_NATIVE=")
  fi
  local go_build_volume
  if [[ $arch == arm64 ]]; then
    go_build_volume=ambi-gui-go-build
  else
    go_build_volume="ambi-gui-go-build-$arch"
  fi
  local container="ambi-gui-$group-${scratch##*.}"
  local oom_marker_in="/tmp/.ambi-cgroup-oom.${session//[^A-Za-z0-9._-]/_}.$group" oom_copy="$scratch/cgroup-oom.$group"
  rm -rf "$oom_copy"
  echo "container-test: $group started (timeout $limit)"
  # Run in the background and wait, so INT and TERM traps run without waiting
  # for docker run to return.
  docker run --init --pull=never -i --platform "linux/$arch" --name "$container" \
      --label "ambi.test.session=$session" \
      -v "$go_build_volume:/cache/build" -e GOCACHE=/cache/build \
      -v ambi-gui-go-mod:/cache/mod -e GOMODCACHE=/cache/mod \
      ${docker_env[@]+"${docker_env[@]}"} \
      "$run_image" timeout --kill-after=10s "$limit" bash -euo pipefail -c '
        __oom_group=$1 __oom_marker=$2
        rm -rf "$__oom_marker" 2>/dev/null || true
        _report_cgroup_oom() {
          local k v oom=0
          if [[ -r /sys/fs/cgroup/memory.events ]]; then
            while read -r k v _ || [[ -n ${k:-} ]]; do
              if [[ $k == oom_kill ]]; then
                oom=${v:-0}
                break
              fi
            done </sys/fs/cgroup/memory.events 2>/dev/null || true
          fi
          if [[ ${oom:-0} =~ ^[0-9]+$ ]] && (( oom > 0 )); then
            printf "container-test: oom-detected group=%s source=cgroup oom_kill=%s\n" "$__oom_group" "$oom" >&2
            printf "group=%s\n" "$__oom_group" >"$__oom_marker" 2>/dev/null || true
          fi
        }
        trap _report_cgroup_oom EXIT
        tar -xf -
        export GOFLAGS="${GOFLAGS:-} -buildvcs=false"
        export AMBI_GPU_ERROR_DIALOG="${AMBI_GPU_ERROR_DIALOG:-0}"
        __linux_accesskit=${AMBI_LINUX_ACCESSKIT:-1}
        echo "AMBI_LINUX_ACCESSKIT=$__linux_accesskit"
        if [[ $__linux_accesskit == 0 ]]; then
          if [[ -e "third_party/accesskit/linux-${AMBI_LINUX_ARCH}/libaccesskit.so" || -L "third_party/accesskit/linux-${AMBI_LINUX_ARCH}/libaccesskit.so" ]]; then
            echo "container-test: unexpected libaccesskit.so present under AMBI_LINUX_ACCESSKIT=0" >&2
            exit 1
          fi
          echo "ACCESSKIT_ABSENT=1"
          export AMBI_ATSPI_NATIVE=1
          unset AMBI_ACCESSKIT AMBI_ACCESSKIT_LIB
        fi
        case "$1" in
          x11)
            if [[ $__linux_accesskit == 1 ]]; then
              scripts/linux/atspi-test.sh
            else
              AMBI_REQUIRE_ATSPI_CONSTANTS=1 dbus-run-session -- \
                go test -p 1 -count=1 -v -timeout 900s \
                ./internal/platform/atspi/ ./internal/platform/linuxdesktop/ 2>&1 | tee /tmp/x11-atspi.log
              if grep -qE "^--- SKIP|^    --- SKIP|warning: no tests to run|\[no tests to run\]" /tmp/x11-atspi.log; then
                echo "native AT-SPI tests were skipped or did not run" >&2
                exit 1
              fi
            fi
            # The container desktop is controlled, so an idle-check attention is a failure.
            export AMBI_WINDOW_BACKEND=x11 AMBI_X11_TESTS=1 AMBI_GUI_TESTS=1 AMBI_E2E_STRICT_IDLE=1
            if [[ ! -d e2e || ! -f e2e/hello_window_test.go || ! -f e2e/idle_window_test.go ]]; then
              echo "container-test: missing required e2e suite (e2e/, e2e/hello_window_test.go, e2e/idle_window_test.go)" >&2
              exit 1
            fi
            x11_pkgs=(./internal/platform/x11/ ./internal/platform/sni/ ./e2e/)
            dbus-run-session -- xvfb-run -a -s "-screen 0 1280x800x24 -noreset" \
              go test -p 1 -count=1 -v -timeout 900s \
              "${x11_pkgs[@]}" 2>&1 | tee /tmp/x11.log
            # TestX11TitleBarWithWM runs in x11-wm (with Openbox); TestGUIWebViewLinux{Composited,PopupsAndInput}
            # require WPEPlatform 2.54+ (routed explicitly to the wpe target); the TestLoad group
            # needs AMBI_LOAD_TESTS=1 (D1170).
            if grep -qE "warning: no tests to run|\[no tests to run\]" /tmp/x11.log; then
              echo "required tests did not run" >&2
              exit 1
            fi
            if grep -E -- "--- SKIP" /tmp/x11.log | grep -vE "^--- SKIP: (TestX11(TitleBar|Geometry)WithWM|TestGUIWebViewLinux(Composited|PopupsAndInput)|TestLoad[A-Za-z0-9]*) \(|^    --- SKIP: TestInjectPointer/scroll \("; then
              echo "real-window tests were skipped" >&2
              exit 1
            fi
            for req_sub in agent default-cold-start; do
              if ! grep -qE "^[[:space:]]*--- PASS: TestHelloInWindow/$req_sub([[:space:]]|\\(|$)" /tmp/x11.log; then
                echo "container-test: TestHelloInWindow/$req_sub did not report PASS" >&2
                exit 1
              fi
            done
            if ! grep -qE "^--- PASS: TestIdleWindowZeroFrameAndZeroAlloc \(" /tmp/x11.log; then
              echo "container-test: TestIdleWindowZeroFrameAndZeroAlloc did not report PASS" >&2
              exit 1
            fi
            for req_sub in inline inline-redraw-control inline-alloc-control threaded threaded-redraw-control threaded-alloc-control; do
              if ! grep -qE "^[[:space:]]*--- PASS: TestIdleWindowZeroFrameAndZeroAlloc/$req_sub([[:space:]]|\\(|$)" /tmp/x11.log; then
                echo "container-test: TestIdleWindowZeroFrameAndZeroAlloc/$req_sub did not report PASS" >&2
                exit 1
              fi
            done
            ;;
          loads)
            export AMBI_WINDOW_BACKEND=x11 AMBI_GUI_TESTS=1 AMBI_LOAD_TESTS=1 AMBI_LOAD_OUT=/tmp/loads
            dbus-run-session -- xvfb-run -a -s "-screen 0 1280x800x24 -noreset" \
              go test -p 1 -count=1 -v -timeout 1400s -run "$AMBI_LOAD_RUN" ./e2e/
            ;;
          x11-wm)
            if [[ ${AMBI_X11_ONLY_WM:-0} == 1 ]]; then
              dbus-run-session -- env AMBI_X11_OPENBOX=1 AMBI_X11_ONLY_WM=1 AMBI_X11_STRICT=1 scripts/linux/x11-test.sh -v -timeout 900s
            else
              dbus-run-session -- env AMBI_X11_OPENBOX=1 AMBI_X11_STRICT=1 scripts/linux/x11-test.sh -v -timeout 900s
            fi
            ;;
          wayland)
            if [[ $__linux_accesskit == 1 ]]; then
              scripts/linux/wayland-atspi-test.sh
            else
              AMBI_REQUIRE_ATSPI_CONSTANTS=1 dbus-run-session -- \
                go test -p 1 -count=1 -v -timeout 900s \
                ./internal/platform/atspi/ 2>&1 | tee /tmp/wayland-atspi.log
              if grep -qE "^--- SKIP|^    --- SKIP|warning: no tests to run|\[no tests to run\]" /tmp/wayland-atspi.log; then
                echo "native AT-SPI tests were skipped or did not run" >&2
                exit 1
              fi
            fi
            dbus-run-session -- scripts/linux/wayland-test.sh
            ;;
          sway)
            scripts/linux/wayland-sway-test.sh
            ;;
          ime)
            scripts/linux/ime-test.sh all
            scripts/linux/wayland-ime-test.sh
            ;;
          wayland-ime)
            scripts/linux/wayland-ime-test.sh
            ;;
          wpe)
            scripts/linux/wpe-e2e-test.sh
            ;;
          gpu)
            export AMBI_REQUIRE_GPU=1
            gpu_timeout=${AMBI_GPU_TEST_TIMEOUT:-18m}
            pkgs=(./internal/gpu/...)
            required=("github.com/linuxsong/ambi/internal/gpu TestRenderQuads" "github.com/linuxsong/ambi/internal/gpu/wgpunative TestLoadFindsThirdParty")
            if [[ -d ui ]]; then
              pkgs+=(./ui/)
              required+=("github.com/linuxsong/ambi/ui TestColorPickerRenderedPixels")
            fi
            if [[ -d chart ]]; then
              pkgs+=(./chart/)
              required+=("github.com/linuxsong/ambi/chart TestChartScreenshots")
            fi
            printf '%s\n' "${required[@]}" >/tmp/gpu.required
            py_rc=0
            go test -p 1 -json -count=1 -timeout "$gpu_timeout" "${pkgs[@]}" 2>&1 | python3 -c "$(cat <<\PY
import json
import sys

required = []
with open("/tmp/gpu.required", "r", encoding="utf-8") as rf:
    for line in rf:
        parts = line.strip().split()
        if len(parts) == 2:
            required.append((parts[0], parts[1]))

outcomes = {}
pkg_failed = False

with open("/tmp/gpu.log", "w", encoding="utf-8") as logf:
    for line in sys.stdin:
        try:
            ev = json.loads(line)
        except json.JSONDecodeError:
            sys.stdout.write(line)
            logf.write(line)
            continue
        pkg = ev.get("Package", "")
        test = ev.get("Test", "")
        action = ev.get("Action", "")
        out = ev.get("Output")
        if out is not None:
            sys.stdout.write(out)
            logf.write(out)
        if pkg and action in ("pass", "fail", "skip"):
            if test:
                outcomes[(pkg, test)] = action
            elif action == "fail":
                pkg_failed = True
        elif action == "build-fail":
            pkg_failed = True

sys.stdout.flush()
failed = pkg_failed
for key in required:
    status = outcomes.get(key)
    if status != "pass":
        print(f"container-test: required GPU test {key[0]} {key[1]} did not pass (status={status!r})", file=sys.stderr)
        failed = True

if failed:
    sys.exit(1)
PY
)" || py_rc=$?
            skip_rc=0
            bash scripts/check-no-gpu-skip.sh /tmp/gpu.log || skip_rc=$?
            (( py_rc == 0 && skip_rc == 0 )) || exit 1
            ;;
          vulkan-native)
            rm -rf third_party/wgpu
            unset AMBI_WGPU_LIB
            wgpu_found=$(find . -name "libwgpu_native.so*" 2>/dev/null)
            if [[ -n $wgpu_found ]]; then
              echo "container-test: unexpected libwgpu_native.so present under vulkan-native" >&2
              printf "%s\n" "$wgpu_found" >&2
              exit 1
            fi
            echo "WGPU_ABSENT=1"
            export AMBI_REQUIRE_GPU=1 AMBI_REQUIRE_VULKAN=1 AMBI_VK_VALIDATION=1
            icds=(/usr/share/vulkan/icd.d/lvp*json)
            [[ -f ${icds[0]} ]]
            export VK_DRIVER_FILES=${icds[0]}
            run_vk_step() {
              local step_log=$1
              shift
              local req_res=()
              while [[ $# -gt 0 && $1 != -- ]]; do
                req_res+=("$1")
                shift
              done
              if [[ $# -eq 0 ]]; then
                echo "container-test: run_vk_step missing -- command separator" >&2
                return 1
              fi
              shift
              local pipe_status=() skip_rc=0 req_re
              set +e
              "$@" 2>&1 | tee "$step_log"
              pipe_status=("${PIPESTATUS[@]}")
              set -e
              if (( ${pipe_status[0]:-1} != 0 || ${pipe_status[1]:-1} != 0 )); then
                echo "container-test: vulkan-native command/tee failed (cmd=${pipe_status[0]:-1} tee=${pipe_status[1]:-1} log=$step_log)" >&2
                skip_rc=1
              fi
              if grep -qE "^[[:space:]]*--- SKIP|warning: no tests to run|\[no tests to run\]" "$step_log"; then
                echo "container-test: vulkan-native tests were skipped or did not run ($step_log)" >&2
                skip_rc=1
              fi
              for req_re in ${req_res[@]+"${req_res[@]}"}; do
                if ! grep -qE "$req_re" "$step_log"; then
                  echo "container-test: vulkan-native required PASS pattern missing ($req_re in $step_log)" >&2
                  skip_rc=1
                fi
              done
              if ! bash scripts/check-no-gpu-skip.sh "$step_log"; then
                skip_rc=1
              fi
              (( skip_rc == 0 ))
            }
            vk_step_offscreen() {
              unset DISPLAY WAYLAND_DISPLAY WAYLAND_SOCKET
              run_vk_step /tmp/vk-native-offscreen.log \
                "^--- PASS: TestProbeRuntimeLavapipe \(" \
                "^--- PASS: TestProbeRuntimeValidationLayer \(" \
                "^--- PASS: TestLavapipeSevenPipelinesValidationClean \(" \
                -- \
                go test -p 1 -count=1 -v -timeout 600s \
                -skip "^(TestSurfaceXlibLavapipeValidationAndPixels|TestSurfaceWaylandLavapipeValidationAndPixels|TestSurfaceWaylandColorManagementCoexistenceAndP3)\$" \
                ./internal/gpu/vulkannative/...
            }
            vk_step_linear() {
              unset DISPLAY WAYLAND_DISPLAY WAYLAND_SOCKET
              run_vk_step /tmp/vk-native-linear.log \
                "^--- PASS: TestRGBA16FloatLinear" \
                -- \
                env AMBI_GPU_TEST_BACKEND=native \
                go test -p 1 -count=1 -v -timeout 600s \
                -run "^TestRGBA16Float(OffscreenHDRReadback|NestedLayerComposition|Linear.*)\$" \
                ./internal/gpu
            }
            vk_step_x11() {
              unset WAYLAND_DISPLAY WAYLAND_SOCKET
              run_vk_step /tmp/vk-native-x11.log \
                "^--- PASS: TestSurfaceXlibLavapipeValidationAndPixels \(" \
                -- \
                xvfb-run -a -s "-screen 0 1280x800x24 -noreset" \
                go test -p 1 -count=1 -v -timeout 300s \
                -run "^TestSurfaceXlibLavapipeValidationAndPixels\$" \
                ./internal/gpu/vulkannative/
            }
            vk_step_wayland() {
              if [[ -z ${MESA_VK_WSI_DEBUG+x} ]]; then
                clock_drift_ms=$(python3 -c "import time; print(f\"{abs(time.clock_gettime(time.CLOCK_MONOTONIC) - time.clock_gettime(time.CLOCK_MONOTONIC_RAW)) * 1000.0:.2f}\")")
                echo "vulkan-native: |CLOCK_MONOTONIC - CLOCK_MONOTONIC_RAW| = ${clock_drift_ms} ms"
                if awk -v d="$clock_drift_ms" "BEGIN { exit !(d > 50.0) }"; then
                  echo "vulkan-native: large VM clock drift (${clock_drift_ms} ms > 50 ms); setting MESA_VK_WSI_DEBUG=nowlts"
                  export MESA_VK_WSI_DEBUG=nowlts
                fi
              fi
              vk_work=$(mktemp -d)
              weston_pid=
              stop_vk_weston() {
                if [[ -n $weston_pid ]]; then
                  kill "$weston_pid" 2>/dev/null || true
                  wait "$weston_pid" 2>/dev/null || true
                  weston_pid=
                fi
                rm -rf "$vk_work"
              }
              trap stop_vk_weston EXIT
              export XDG_RUNTIME_DIR="$vk_work/runtime" WAYLAND_DISPLAY=ambi-vk-native
              mkdir -m 700 "$XDG_RUNTIME_DIR"
              unset DISPLAY WAYLAND_SOCKET
              weston --backend=headless --renderer=pixman --width=1280 --height=800 --scale=1 --refresh-rate=60000 \
                --no-config --idle-time=0 --socket="$WAYLAND_DISPLAY" \
                --log="$vk_work/weston.log" &
              weston_pid=$!
              for _ in {1..200}; do
                [[ -S "$XDG_RUNTIME_DIR/$WAYLAND_DISPLAY" ]] && break
                if ! kill -0 "$weston_pid" 2>/dev/null; then
                  cat "$vk_work/weston.log" >&2 || true
                  exit 1
                fi
                sleep .05
              done
              if [[ ! -S "$XDG_RUNTIME_DIR/$WAYLAND_DISPLAY" ]]; then
                cat "$vk_work/weston.log" >&2 || true
                echo "container-test: weston Wayland socket did not appear" >&2
                exit 1
              fi
              run_vk_step /tmp/vk-native-wayland.log \
                "^--- PASS: TestSurfaceWaylandLavapipeValidationAndPixels \(" \
                "^--- PASS: TestSurfaceWaylandColorManagementCoexistenceAndP3 \(" \
                -- \
                go test -p 1 -count=1 -v -timeout 300s \
                -run "^(TestSurfaceWaylandLavapipeValidationAndPixels|TestSurfaceWaylandColorManagementCoexistenceAndP3)\$" \
                ./internal/gpu/vulkannative/
            }
            export -f run_vk_step vk_step_offscreen vk_step_linear vk_step_x11 vk_step_wayland
            vk_rc=0
            bash -euo pipefail -c vk_step_offscreen || vk_rc=1
            bash -euo pipefail -c vk_step_linear || vk_rc=1
            bash -euo pipefail -c vk_step_x11 || vk_rc=1
            bash -euo pipefail -c vk_step_wayland || vk_rc=1
            (( vk_rc == 0 )) || exit 1
            ;;
        esac
      ' bash "$group" "$oom_marker_in" \
    <"$scratch/payload.tar" &
  wait "$!" || rc=$?
  local oom_flag="" oom_detected=0
  oom_flag=$(docker inspect --format '{{.State.OOMKilled}}' "$container" 2>/dev/null || true)
  if [[ $oom_flag == true ]]; then
    oom_detected=1
    echo "container-test: oom-detected group=$group source=docker-state" >&2
  elif docker cp "$container:$oom_marker_in" "$oom_copy" >/dev/null 2>&1 && [[ -f $oom_copy && ! -L $oom_copy ]]; then
    oom_detected=1
  fi
  if (( oom_detected )); then
    if [[ -n ${AMBI_TEST_OOM_MARKER:-} ]]; then
      local oom_tmp="${AMBI_TEST_OOM_MARKER}.tmp.$$"
      if printf 'group=%s\n' "$group" >"$oom_tmp" 2>/dev/null; then
        mv -f "$oom_tmp" "$AMBI_TEST_OOM_MARKER" 2>/dev/null || rm -f "$oom_tmp" 2>/dev/null || true
      fi
    fi
    if (( rc == 0 )); then
      rc=137
    fi
  fi
  if [[ $group == loads ]]; then
    mkdir -p "$AMBI_LOAD_OUT"
    if docker cp "$container:/tmp/loads/." "$AMBI_LOAD_OUT/" >/dev/null 2>&1; then
      echo "container-test: load runs in $AMBI_LOAD_OUT"
    else
      echo "container-test: no load runs to copy out" >&2
    fi
  fi
  docker rm -f "$container" >/dev/null 2>&1 || true
  if (( rc == 0 )); then
    echo "container-test: $group passed in $((SECONDS - start))s"
    return 0
  fi
  echo "container-test: $group failed in $((SECONDS - start))s (status $rc)" >&2
  return 1
}

for group in "${groups[@]}"; do
  grp_rc=0
  run_group "$group" || grp_rc=$?
  if (( grp_rc == 1 )); then
    status=1
  elif (( grp_rc == 2 && status == 0 )); then
    status=2
  fi
done
exit "$status"
