#!/usr/bin/env bash
# Periodic and pre-run cleanup for an ambi remote Linux test host (ADR-098 §5.4).
#
# Usage:
#   scripts/linux/remote-host-sweep.sh [--root <dir>] [--ci-user <name>] [--no-log-file]
#
# Performs six idempotent cleanup checks and appends all output to <root>/sweep.log.
# Step 1 executes under sweep.lock before run.lock so dead orchestrators'
# orphaned systemd units holding run.lock can be stopped; Steps 2-5 execute
# under sweep.lock -> run.lock (flock -w 5 when Step 1 stopped stale units,
# otherwise flock -n):
#   1. Stop ADR-098 suffixed ambi-test-<session>-linux-gui*.service units whose
#      .alive heartbeat is older than AMBI_SWEEP_ALIVE_TTL_SEC (default 600s)
#      after re-checking freshness, and remove stale .alive files.
#   2. Remove Docker containers labeled ambi.test.session with no active session.
#   3. Remove non-active runs/<session> directories and refs/ambi-test/* snapshots
#      older than AMBI_SWEEP_RETENTION_DAYS (default 14 days) using
#      compare-and-delete (old OID), then run git gc --auto.
#   4. Prune unused 64-hex digest tags in ambi-* Docker image repositories via
#      scripts/lib/container-prune.sh, counting only successful deletions.
#   5. Safely trim production ambi-gui-go-build* Docker volumes when they exceed
#      AMBI_SWEEP_GO_CACHE_MAX_MIB (default 4096 MiB) and have no attached
#      containers.
#   6. Check free disk space on <root> and warn when below
#      AMBI_SWEEP_DISK_WARN_MIB (default 10240 MiB).
set -euo pipefail

usage() {
  echo "Usage: scripts/linux/remote-host-sweep.sh [--root <dir>] [--ci-user <name>] [--no-log-file]" >&2
}

parse_uint() {
  local name=$1 raw=$2
  if [[ ! $raw =~ ^(0|[1-9][0-9]*)$ ]]; then
    echo "sweep: invalid $name='$raw' (expected base-10 non-negative integer)" >&2
    exit 1
  fi
  printf '%d\n' "$((10#$raw))"
}

validate_root_dir() {
  local raw=$1
  if [[ -z $raw || $raw != /* ]]; then
    echo "sweep: invalid --root '$raw' (must be a clean absolute path)" >&2
    exit 1
  fi
  case "$raw" in
    *"/.."|*"/../"*|*"/."|*"/./"*|*"//"*)
      echo "sweep: invalid --root '$raw' (disallowed path traversal or empty segments)" >&2
      exit 1
      ;;
    *[[:space:]]*|*"'"*|*"\""*|*"\\"*|*"%"*)
      echo "sweep: invalid --root '$raw' (disallowed whitespace, quotes, backslash, or %)" >&2
      exit 1
      ;;
  esac
  local trimmed=${raw%/}
  if [[ -z $trimmed ]]; then
    echo "sweep: refusing filesystem root '/' as --root" >&2
    exit 1
  fi
  case "$trimmed" in
    /bin|/boot|/dev|/etc|/home|/lib|/lib64|/opt|/proc|/root|/run|/sbin|/sys|/tmp|/usr|/var|/var/lib)
      echo "sweep: refusing top-level system directory '$trimmed' as --root" >&2
      exit 1
      ;;
  esac
  if [[ -L $trimmed ]]; then
    echo "sweep: refusing symlink '$trimmed' as --root" >&2
    exit 1
  fi
  local sub
  for sub in work runs sessions deps-cache bin repo.git run.lock sweep.log sweep.lock; do
    if [[ -L "$trimmed/$sub" ]]; then
      echo "sweep: refusing symlink managed path '$trimmed/$sub'" >&2
      exit 1
    fi
  done
  printf '%s\n' "$trimmed"
}

root_dir=${AMBI_REMOTE_ROOT:-/var/lib/ambi-ci}
ci_user=${AMBI_REMOTE_USER:-ambi-ci}
write_log_file=1

while [[ $# -gt 0 ]]; do
  case "$1" in
    --root)
      if [[ $# -lt 2 || -z ${2:-} ]]; then
        usage
        exit 1
      fi
      root_dir=$2
      shift 2
      ;;
    --root=*)
      root_dir=${1#--root=}
      shift
      ;;
    --ci-user)
      if [[ $# -lt 2 || -z ${2:-} ]]; then
        usage
        exit 1
      fi
      ci_user=$2
      shift 2
      ;;
    --ci-user=*)
      ci_user=${1#--ci-user=}
      shift
      ;;
    --no-log-file)
      write_log_file=0
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "sweep: unknown argument: $1" >&2
      usage
      exit 1
      ;;
  esac
done

root_dir=$(validate_root_dir "$root_dir") || exit 1
if [[ ! $ci_user =~ ^[a-z_][a-z0-9_-]*$ ]]; then
  echo "sweep: invalid CI user name '$ci_user'" >&2
  exit 1
fi

alive_ttl_sec=$(parse_uint "AMBI_SWEEP_ALIVE_TTL_SEC" "${AMBI_SWEEP_ALIVE_TTL_SEC:-600}") || exit 1
retention_days=$(parse_uint "AMBI_SWEEP_RETENTION_DAYS" "${AMBI_SWEEP_RETENTION_DAYS:-14}") || exit 1
go_cache_max_mib=$(parse_uint "AMBI_SWEEP_GO_CACHE_MAX_MIB" "${AMBI_SWEEP_GO_CACHE_MAX_MIB:-4096}") || exit 1
disk_warn_mib=$(parse_uint "AMBI_SWEEP_DISK_WARN_MIB" "${AMBI_SWEEP_DISK_WARN_MIB:-10240}") || exit 1

script_dir=$(cd "$(dirname "$0")" && pwd -P)
prune_lib=""
if [[ -f "$script_dir/lib/container-prune.sh" ]]; then
  prune_lib="$script_dir/lib/container-prune.sh"
elif [[ -f "$script_dir/../lib/container-prune.sh" ]]; then
  prune_lib="$script_dir/../lib/container-prune.sh"
else
  echo "sweep: cannot locate container-prune.sh" >&2
  exit 1
fi
# shellcheck source=scripts/lib/container-prune.sh
source "$prune_lib"

tmp_root=${TMPDIR:-/tmp}
scratch=$(mktemp -d "${tmp_root%/}/ambi-sweep.XXXXXX") || exit 1
cleanup() {
  rm -rf "$scratch"
}
trap cleanup EXIT

mkdir -p "$root_dir" || exit 1
log_file="$root_dir/sweep.log"
if (( write_log_file )); then
  if [[ -L $log_file ]]; then
    echo "sweep: refusing symlink log file '$log_file'" >&2
    exit 1
  fi
  if [[ ! -e $log_file ]]; then
    : >"$log_file" || exit 1
    if [[ $(id -u) -eq 0 ]] && id "$ci_user" >/dev/null 2>&1; then
      chown "$ci_user:$ci_user" "$log_file" 2>/dev/null || true
    fi
  fi
fi

log_line() {
  local ts msg line
  ts=$(date -u '+%Y-%m-%dT%H:%M:%SZ')
  msg=$1
  line="[$ts] $msg"
  printf '%s\n' "$line"
  if (( write_log_file )); then
    printf '%s\n' "$line" >>"$log_file"
  fi
}

file_mtime() {
  local p=$1
  stat -c %Y "$p" 2>/dev/null || stat -f %m "$p" 2>/dev/null
}

list_contains() {
  local file=$1 item=$2
  [[ -s $file ]] && grep -qxF -- "$item" "$file"
}

add_unique_line() {
  local file=$1 item=$2
  [[ -n $item ]] || return 0
  if ! list_contains "$file" "$item"; then
    printf '%s\n' "$item" >>"$file"
  fi
}

run_git_repo() {
  local repo_dir="$root_dir/repo.git"
  if [[ $(id -u) -eq 0 ]] && id "$ci_user" >/dev/null 2>&1 && command -v runuser >/dev/null 2>&1; then
    runuser -u "$ci_user" -- git -C "$repo_dir" "$@"
  else
    git -C "$repo_dir" "$@"
  fi
}

sweep_lock="$root_dir/sweep.lock"

now=$(date +%s)
retention_sec=$((retention_days * 86400))
sessions_dir="$root_dir/sessions"
runs_dir="$root_dir/runs"
repo_dir="$root_dir/repo.git"
run_lock="$root_dir/run.lock"

active_sessions="$scratch/active_sessions"
protected_sessions="$scratch/protected_sessions"
active_unit_sessions="$scratch/active_unit_sessions"
: >"$active_sessions"
: >"$protected_sessions"
: >"$active_unit_sessions"

n_stale_units=0
n_orphan_containers=0
n_expired_runs=0
n_expired_refs=0
n_pruned_images=0
n_trimmed_volumes=0

# Extract exact session ID solely from ADR-098 §5.4 suffixed transient service unit names:
#   ambi-test-<session>-linux-gui.service
#   ambi-test-<session>-linux-gui-amd64.service
#   ambi-test-<session>-linux-gui-arm64.service
extract_unit_session() {
  local unit=$1 stem
  case "$unit" in
    ambi-test-*-linux-gui.service) stem=${unit#ambi-test-}; stem=${stem%-linux-gui.service} ;;
    ambi-test-*-linux-gui-amd64.service) stem=${unit#ambi-test-}; stem=${stem%-linux-gui-amd64.service} ;;
    ambi-test-*-linux-gui-arm64.service) stem=${unit#ambi-test-}; stem=${stem%-linux-gui-arm64.service} ;;
    *) return 1 ;;
  esac
  [[ -n $stem ]] || return 1
  printf '%s\n' "$stem"
}

is_heartbeat_fresh() {
  local sess=$1 alive_file mtime cur_now age
  alive_file="$sessions_dir/$sess.alive"
  [[ -f $alive_file && ! -L $alive_file ]] || return 1
  mtime=$(file_mtime "$alive_file") || return 1
  cur_now=$(date +%s)
  age=$((cur_now - mtime))
  (( age <= alive_ttl_sec ))
}

systemd_system_units="$scratch/systemd_system_units"
systemd_user_units="$scratch/systemd_user_units"
has_systemctl=0
has_user_systemd=0
user_bus_unavailable=0
user_xdg_dir=""
units_query_ok=1

if command -v systemctl >/dev/null 2>&1; then
  has_systemctl=1
  if [[ -n ${AMBI_SWEEP_MOCK_USER_BUS:-} ]]; then
    has_user_systemd=1
    user_xdg_dir=${AMBI_SWEEP_MOCK_USER_BUS}
  elif ci_uid=$(id -u "$ci_user" 2>/dev/null); then
    if [[ -S "/run/user/$ci_uid/bus" ]]; then
      has_user_systemd=1
      user_xdg_dir="/run/user/$ci_uid"
    else
      user_bus_unavailable=1
    fi
  fi
fi

run_systemctl_scope() {
  local scope=$1
  shift
  if [[ $scope == system ]]; then
    systemctl "$@"
  elif [[ $scope == user && $has_user_systemd -eq 1 ]]; then
    if [[ $(id -u) -eq 0 ]] && id "$ci_user" >/dev/null 2>&1 && command -v runuser >/dev/null 2>&1; then
      runuser -u "$ci_user" -- env \
        XDG_RUNTIME_DIR="$user_xdg_dir" \
        DBUS_SESSION_BUS_ADDRESS="unix:path=$user_xdg_dir/bus" \
        systemctl --user "$@"
    else
      XDG_RUNTIME_DIR="$user_xdg_dir" \
      DBUS_SESSION_BUS_ADDRESS="unix:path=$user_xdg_dir/bus" \
      systemctl --user "$@"
    fi
  else
    return 1
  fi
}

snapshot_units_scope() {
  local scope=$1 out_file=$2
  local err_file="$scratch/systemctl_${scope}.err"
  : >"$out_file"
  if run_systemctl_scope "$scope" list-units --all --no-legend --plain 'ambi-test-*' >"$out_file" 2>"$err_file"; then
    return 0
  fi
  # Retry without --plain only when --plain itself is rejected; preserve bus/auth failures.
  if grep -qi "plain" "$err_file" && run_systemctl_scope "$scope" list-units --all --no-legend 'ambi-test-*' >"$out_file" 2>/dev/null; then
    return 0
  fi
  : >"$out_file"
  return 1
}

parse_unit_rows() {
  awk '
    NF == 0 { next }
    {
      idx = 1
      if ($1 == "●" || $1 == "*") idx = 2
      if (NF >= idx + 3) {
        printf "%s\t%s\t%s\n", $idx, $(idx + 2), $(idx + 3)
      }
    }
  ' "$1"
}

refresh_systemd_snapshots() {
  local sys_ok=1 user_ok=1
  : >"$systemd_system_units"
  : >"$systemd_user_units"
  : >"$active_unit_sessions"
  units_query_ok=1
  if (( ! has_systemctl )); then
    return 0
  fi
  if (( user_bus_unavailable )); then
    log_line "sweep: WARN user systemd bus unavailable for $ci_user; container and active-run cleanup will stay conservative"
    user_ok=0
  fi
  if ! snapshot_units_scope system "$systemd_system_units"; then
    log_line "sweep: WARN systemctl list-units (system) failed"
    sys_ok=0
  fi
  if (( has_user_systemd )); then
    if ! snapshot_units_scope user "$systemd_user_units"; then
      log_line "sweep: WARN systemctl --user list-units failed"
      user_ok=0
    fi
  fi
  if (( ! sys_ok || ! user_ok )); then
    units_query_ok=0
  fi
  local scope ufile unit uactive usub usess
  for scope in system user; do
    if [[ $scope == system ]]; then
      (( sys_ok )) || continue
      ufile=$systemd_system_units
    else
      (( has_user_systemd && user_ok )) || continue
      ufile=$systemd_user_units
    fi
    [[ -s $ufile ]] || continue
    while IFS=$'\t' read -r unit uactive usub; do
      [[ -n $unit ]] || continue
      usess=$(extract_unit_session "$unit" || true)
      [[ -n $usess ]] || continue
      case "$uactive" in
        active|activating|reloading|deactivating)
          add_unique_line "$active_unit_sessions" "$usess"
          ;;
        failed)
          if ! list_contains "$active_sessions" "$usess" && ! list_contains "$protected_sessions" "$usess"; then
            run_systemctl_scope "$scope" reset-failed "$unit" >/dev/null 2>&1 || true
          fi
          ;;
      esac
    done < <(parse_unit_rows "$ufile")
  done
}

refresh_active_heartbeats() {
  : >"$active_sessions"
  [[ -d $sessions_dir && ! -L $sessions_dir ]] || return 0
  local alive_file sess mtime cur_now age
  cur_now=$(date +%s)
  shopt -s nullglob
  alive_files=("$sessions_dir"/*.alive)
  shopt -u nullglob
  for alive_file in ${alive_files[@]+"${alive_files[@]}"}; do
    [[ -f $alive_file && ! -L $alive_file ]] || continue
    sess=$(basename "$alive_file" .alive)
    mtime=$(file_mtime "$alive_file") || {
      add_unique_line "$protected_sessions" "$sess"
      continue
    }
    age=$((cur_now - mtime))
    if (( age <= alive_ttl_sec )); then
      add_unique_line "$active_sessions" "$sess"
    fi
  done
}

stop_stale_units_in_scope() {
  local scope=$1 units_file=$2 sess=$3 age=$4
  local unit uactive usub usess scope_failed=0
  [[ -s $units_file ]] || return 0
  while IFS=$'\t' read -r unit uactive usub; do
    [[ -n $unit ]] || continue
    usess=$(extract_unit_session "$unit" || true)
    [[ $usess == "$sess" ]] || continue
    if [[ $uactive != inactive && $uactive != failed ]]; then
      if is_heartbeat_fresh "$sess"; then
        add_unique_line "$active_sessions" "$sess"
        add_unique_line "$protected_sessions" "$sess"
        log_line "sweep: heartbeat refreshed for $sess before stopping $unit; preserving session"
        return 2
      fi
      if run_systemctl_scope "$scope" stop "$unit" >/dev/null 2>&1; then
        n_stale_units=$((n_stale_units + 1))
        log_line "sweep: stopped stale unit $unit ($scope, session=$sess, age=${age}s)"
      else
        scope_failed=1
        log_line "sweep: WARN failed to stop stale unit $unit ($scope, session=$sess, age=${age}s)"
      fi
    fi
    if (( ! scope_failed )) && [[ $uactive == failed || $usub == failed ]]; then
      run_systemctl_scope "$scope" reset-failed "$unit" >/dev/null 2>&1 || true
    fi
  done < <(parse_unit_rows "$units_file")
  return "$scope_failed"
}

stop_stale_units_and_heartbeats() {
  [[ -d $sessions_dir && ! -L $sessions_dir ]] || return 0
  local alive_file sess mtime age stop_rc
  shopt -s nullglob
  alive_files=("$sessions_dir"/*.alive)
  shopt -u nullglob
  for alive_file in ${alive_files[@]+"${alive_files[@]}"}; do
    [[ -f $alive_file && ! -L $alive_file ]] || continue
    sess=$(basename "$alive_file" .alive)
    if ! mtime=$(file_mtime "$alive_file"); then
      add_unique_line "$protected_sessions" "$sess"
      continue
    fi
    age=$((now - mtime))
    if (( age <= alive_ttl_sec )); then
      continue
    fi
    if (( ! units_query_ok )); then
      add_unique_line "$protected_sessions" "$sess"
      log_line "sweep: preserving stale heartbeat $sess.alive because systemd unit state is unavailable"
      continue
    fi
    stop_rc=0
    stop_stale_units_in_scope system "$systemd_system_units" "$sess" "$age" || stop_rc=$?
    if (( stop_rc == 0 && has_user_systemd )); then
      stop_stale_units_in_scope user "$systemd_user_units" "$sess" "$age" || stop_rc=$?
    fi
    if (( stop_rc == 2 )); then
      continue
    elif (( stop_rc != 0 )); then
      add_unique_line "$protected_sessions" "$sess"
      log_line "sweep: preserving $sess.alive and containers after unit stop failure"
    else
      rm -f "$alive_file"
      log_line "sweep: removed stale heartbeat $sess.alive (age=${age}s)"
    fi
  done
}

session_has_live_local_pid() {
  local sess=$1 check_running=${2:-0} cstate=${3:-running} rest pid
  if (( check_running )) && [[ $cstate != running && $cstate != created ]]; then
    return 1
  fi
  case "$sess" in
    container-test-[0-9]*-*)
      rest=${sess#container-test-}
      pid=${rest%%-*}
      [[ $pid =~ ^[0-9]+$ && -d "/proc/$pid" ]]
      return $?
      ;;
  esac
  return 1
}

is_session_active() {
  local sess=$1 check_running=${2:-0} cstate=${3:-running}
  [[ -n $sess ]] || return 1
  list_contains "$active_sessions" "$sess" && return 0
  list_contains "$protected_sessions" "$sess" && return 0
  list_contains "$active_unit_sessions" "$sess" && return 0
  session_has_live_local_pid "$sess" "$check_running" "$cstate" && return 0
  return 1
}

# Step 1 executes under sweep.lock before run.lock; Steps 2-5 run inside run_locked_cleanups.
has_docker=0
if command -v docker >/dev/null 2>&1 && docker info >/dev/null 2>&1; then
  has_docker=1
fi

parse_size_mib() {
  awk -v s="$1" '
    BEGIN {
      if (s ~ /^[0-9]+$/) {
        printf "%d\n", int((s + 1048575) / 1048576)
        exit
      }
      if (match(s, /^[0-9]+(\.[0-9]+)?/)) {
        val = substr(s, 1, RLENGTH) + 0
        unit = tolower(substr(s, RLENGTH + 1))
      } else {
        exit 1
      }
      if (unit == "b") bytes = val
      else if (unit == "kb") bytes = val * 1000
      else if (unit == "kib") bytes = val * 1024
      else if (unit == "mb") bytes = val * 1000 * 1000
      else if (unit == "mib") bytes = val * 1024 * 1024
      else if (unit == "gb") bytes = val * 1000 * 1000 * 1000
      else if (unit == "gib") bytes = val * 1024 * 1024 * 1024
      else if (unit == "tb") bytes = val * 1000 * 1000 * 1000 * 1000
      else if (unit == "tib") bytes = val * 1024 * 1024 * 1024 * 1024
      else exit 1
      printf "%d\n", int((bytes + 1048575) / 1048576)
    }
  '
}

pick_trim_helper_image() {
  local candidate img_list=$1
  while IFS='|' read -r repo tag _id; do
    [[ -n $repo && -n $tag && $tag != "<none>" ]] || continue
    case "$repo" in
      ambi-gui-linux-*)
        candidate="$repo:$tag"
        printf '%s\n' "$candidate"
        return 0
        ;;
    esac
  done <"$img_list"
  return 1
}

ref_last_updated_epoch() {
  local repo=$1 ref=$2 loose_path log_path ts
  loose_path="$repo/$ref"
  if [[ -f $loose_path && ! -L $loose_path ]]; then
    if ts=$(file_mtime "$loose_path") && [[ $ts =~ ^[0-9]+$ ]]; then
      printf '%s\n' "$ts"
      return 0
    fi
  fi
  log_path="$repo/logs/$ref"
  if [[ -s $log_path && ! -L $log_path ]]; then
    ts=$(awk '
      NF > 0 { last = $0 }
      END {
        if (last != "" && match(last, /> [0-9]+ [+-][0-9][0-9][0-9][0-9][[:space:]]/)) {
          seg = substr(last, RSTART + 2, RLENGTH - 3)
          sub(/ .*$/, "", seg)
          if (seg ~ /^[0-9]+$/) print seg
        }
      }
    ' "$log_path")
    if [[ $ts =~ ^[0-9]+$ ]]; then
      printf '%s\n' "$ts"
      return 0
    fi
  fi
  return 1
}

clean_expired_runs_and_refs() {
  # 3. Remove runs/ and deps-cache/.incoming/ dirs older than retention, and refs/ambi-test/*.
  local incoming_retention=$((retention_sec > 3600 ? retention_sec : 3600))
  for base_dir in "$runs_dir" "$root_dir/deps-cache/.incoming"; do
    [[ -d $base_dir && ! -L $base_dir ]] || continue
    local eff_retention=$retention_sec
    [[ $base_dir == "$runs_dir" ]] || eff_retention=$incoming_retention
    local entry rname mtime age
    shopt -s nullglob
    run_entries=("$base_dir"/*)
    shopt -u nullglob
    for entry in ${run_entries[@]+"${run_entries[@]}"}; do
      rname=$(basename "$entry")
      if [[ -L $entry ]]; then
        log_line "sweep: WARN skipping symlink $rname"
        continue
      fi
      if (( ! units_query_ok )) || is_session_active "$rname" 0; then
        continue
      fi
      mtime=$(file_mtime "$entry") || continue
      age=$((now - mtime))
      if (( age > eff_retention )); then
        if rm -rf "$entry"; then
          local kind="incoming dir"
          if [[ $base_dir == "$runs_dir" ]]; then
            n_expired_runs=$((n_expired_runs + 1))
            kind="run dir"
          fi
          log_line "sweep: removed expired $kind $rname (age=${age}s)"
        else
          log_line "sweep: WARN failed to remove expired $entry"
        fi
      fi
    done
  done

  if [[ -f "$repo_dir/HEAD" && ! -L $repo_dir ]]; then
    local refs_file="$scratch/refs" old_oid ref_name ref_ts age
    if run_git_repo for-each-ref --format='%(objectname) %(refname)' refs/ambi-test/ >"$refs_file" 2>/dev/null; then
      while read -r old_oid ref_name; do
        [[ -n $old_oid && -n $ref_name ]] || continue
        if ! ref_ts=$(ref_last_updated_epoch "$repo_dir" "$ref_name"); then
          continue
        fi
        age=$((now - ref_ts))
        if (( age > retention_sec )); then
          if run_git_repo update-ref -d "$ref_name" "$old_oid" >/dev/null 2>&1; then
            n_expired_refs=$((n_expired_refs + 1))
            log_line "sweep: deleted expired ref $ref_name (age=${age}s)"
          else
            log_line "sweep: WARN skipped or failed compare-and-delete for ref $ref_name"
          fi
        fi
      done <"$refs_file"
    fi
    if ! run_git_repo gc --auto >/dev/null 2>&1; then
      log_line "sweep: WARN git gc --auto failed in $repo_dir"
    fi
  fi
}

run_locked_cleanups() {
  # Refresh views after Step 1 stops (and any run.lock wait) before cleaning containers and runs/.
  refresh_active_heartbeats
  refresh_systemd_snapshots

  if (( has_docker )); then
    # 2. Remove orphan containers (including created state) when systemd state is trustworthy.
    if (( ! units_query_ok )); then
      log_line "sweep: WARN skipping orphan container removal because systemd unit state is unavailable"
    else
      local containers_file="$scratch/containers" cid csess cstate cname
      if docker ps -a --filter "label=ambi.test.session" --format '{{.ID}}|{{.Label "ambi.test.session"}}|{{.State}}|{{.Names}}' >"$containers_file" 2>/dev/null; then
        while IFS='|' read -r cid csess cstate cname; do
          [[ -n $cid ]] || continue
          if [[ -n $csess ]] && is_session_active "$csess" 1 "$cstate"; then
            continue
          fi
          if docker rm -f "$cid" >/dev/null 2>&1; then
            n_orphan_containers=$((n_orphan_containers + 1))
            log_line "sweep: removed orphan container $cname ($cid, session=${csess:-none}, state=$cstate)"
          else
            log_line "sweep: WARN failed to remove orphan container $cname ($cid)"
          fi
        done <"$containers_file"
      else
        log_line "sweep: WARN docker ps failed while scanning ambi.test.session containers"
      fi
    fi

    # 4. Prune unused old digest tags in ambi-* repositories (reusing container-prune.sh whitelist).
    local images_file="$scratch/images"
    : >"$images_file"
    if docker image ls --format '{{.Repository}}|{{.Tag}}|{{.ID}}' >"$images_file" 2>/dev/null; then
      local repos_seen="$scratch/repos_seen" used_refs ps_ids inspected repo tag _img_id
      : >"$repos_seen"
      if used_refs=$(docker ps -a --format '{{.Image}}' 2>/dev/null); then
        if ps_ids=$(docker ps -a -q 2>/dev/null); then
          if [[ -n $ps_ids ]]; then
            if ! inspected=$(docker inspect --format '{{.Image}}' $ps_ids 2>/dev/null) || [[ -z $inspected ]]; then
              log_line "sweep: WARN skipping stale image pruning (docker inspect failed)"
              used_refs=""
            else
              used_refs="$used_refs"$'\n'"$inspected"
            fi
          fi
          if [[ -z $ps_ids || -n $used_refs ]]; then
            while IFS='|' read -r repo tag _img_id; do
              [[ -n $repo && -n $tag ]] || continue
              local keep_ref="$repo:$tag" repo_table stale_refs sref
              ambi_is_managed_image_ref "$repo" "$keep_ref" || continue
              [[ ${#tag} -eq 64 && $tag =~ ^[0-9a-f]+$ ]] || continue
              list_contains "$repos_seen" "$repo" && continue
              printf '%s\n' "$repo" >>"$repos_seen"
              repo_table=$(docker image ls --format '{{.Repository}}:{{.Tag}}	{{.ID}}' "$repo" 2>/dev/null || true)
              if [[ -n $repo_table ]]; then
                stale_refs=$(ambi_select_stale_repo_images "$repo" "$keep_ref" "$repo_table" "$used_refs")
                while IFS= read -r sref; do
                  [[ -n $sref ]] || continue
                  if docker rmi "$sref" >/dev/null 2>&1; then
                    n_pruned_images=$((n_pruned_images + 1))
                    log_line "sweep: pruned stale image $sref (keeping $keep_ref)"
                  else
                    log_line "sweep: WARN failed to prune stale image $sref"
                  fi
                done <<<"$stale_refs"
              fi
            done <"$images_file"
          fi
        else
          log_line "sweep: WARN skipping stale image pruning (docker ps -a -q failed)"
        fi
      else
        log_line "sweep: WARN skipping stale image pruning (docker ps failed)"
      fi
    fi

    # 5. Trim exact production Go build cache volumes when over limit and idle.
    local vols_file="$scratch/volumes" df_file="$scratch/docker_df" vol_sizes="$scratch/vol_sizes" vol
    if docker volume ls --format '{{.Name}}' >"$vols_file" 2>/dev/null &&
       docker system df -v >"$df_file" 2>/dev/null; then
      awk '
        /^Local Volumes space usage:/ { in_vols = 1; next }
        in_vols && /^VOLUME NAME/ { next }
        in_vols && /^[[:space:]]*$/ { if (seen_row) in_vols = 0; next }
        in_vols && NF >= 3 {
          seen_row = 1
          printf "%s\t%s\n", $1, $NF
        }
      ' "$df_file" >"$vol_sizes"

      while IFS= read -r vol; do
        case "$vol" in
          ambi-gui-go-build|ambi-gui-go-build-amd64) ;;
          *) continue ;;
        esac
        local raw_size size_mib in_use helper_img target_mib
        raw_size=$(awk -F'\t' -v v="$vol" '$1 == v { print $2; exit }' "$vol_sizes")
        [[ -n $raw_size ]] || continue
        if ! size_mib=$(parse_size_mib "$raw_size"); then
          continue
        fi
        if (( size_mib <= go_cache_max_mib )); then
          continue
        fi
        if ! in_use=$(docker ps -a -q --filter "volume=$vol" 2>/dev/null); then
          log_line "sweep: WARN skipped Go build cache trim for $vol (docker ps failed)"
          continue
        fi
        if [[ -n $in_use ]]; then
          log_line "sweep: skipped Go build cache trim for $vol (${size_mib} MiB, volume in use)"
          continue
        fi
        helper_img=$(pick_trim_helper_image "$images_file" || true)
        if [[ -z $helper_img ]]; then
          log_line "sweep: WARN Go build cache volume $vol (${size_mib} MiB) exceeds ${go_cache_max_mib} MiB but no ambi-gui-linux-* helper image is available"
          continue
        fi
        target_mib=$((go_cache_max_mib * 3 / 4))
        if docker run --rm --label "ambi.test.sweep=1" -v "$vol:/cache/build" "$helper_img" bash -euo pipefail -c '
          target_bytes=$(($1 * 1048576))
          total=$(du -sb /cache/build 2>/dev/null | cut -f1)
          if [[ -z $total || $total -le $target_bytes ]]; then
            exit 0
          fi
          excess=$((total - target_bytes))
          freed=0
          while IFS=" " read -r -d "" _ts fsize fpath; do
            if [[ -f $fpath ]] && rm -f -- "$fpath"; then
              freed=$((freed + fsize))
              if (( freed >= excess )); then
                break
              fi
            fi
          done < <(find /cache/build -type f -printf "%T@ %s %p\0" 2>/dev/null | sort -z -n)
          find /cache/build -mindepth 1 -type d -empty -delete 2>/dev/null || true
        ' bash "$target_mib" >/dev/null; then
          n_trimmed_volumes=$((n_trimmed_volumes + 1))
          log_line "sweep: trimmed Go build cache volume $vol (${size_mib} MiB -> target ${target_mib} MiB, limit ${go_cache_max_mib} MiB)"
        else
          log_line "sweep: WARN failed to trim Go build cache volume $vol (${size_mib} MiB)"
        fi
      done <"$vols_file"
    fi
  fi

  clean_expired_runs_and_refs
}

if ! command -v flock >/dev/null 2>&1; then
  log_line "sweep: WARN flock unavailable; skipping locked cleanups"
elif [[ -L $sweep_lock ]]; then
  log_line "sweep: WARN refusing symlink sweep.lock '$sweep_lock'; skipping locked cleanups"
elif ! exec 8>"$sweep_lock" 2>/dev/null; then
  log_line "sweep: WARN cannot open $sweep_lock; skipping locked cleanups"
else
  if [[ $(id -u) -eq 0 ]] && id "$ci_user" >/dev/null 2>&1; then
    chown "$ci_user:$ci_user" "$sweep_lock" 2>/dev/null || true
  fi
  if ! flock -w 5 8; then
    log_line "sweep: skipped because another sweep holds $sweep_lock"
    exec 8>&-
    exit 0
  fi
  # 1. Stop stale units under sweep.lock before attempting run.lock so
  #    orphaned systemd units holding run.lock can be stopped and release it.
  refresh_active_heartbeats
  refresh_systemd_snapshots
  stop_stale_units_and_heartbeats

  if [[ -L $run_lock ]]; then
    log_line "sweep: WARN refusing symlink run.lock '$run_lock'; skipping locked cleanups"
  elif { [[ -e $run_lock ]] || : >"$run_lock"; } && exec 9<"$run_lock" 2>/dev/null; then
    if [[ $(id -u) -eq 0 ]] && id "$ci_user" >/dev/null 2>&1; then
      chown "$ci_user:$ci_user" "$run_lock" 2>/dev/null || true
    fi
    lock_rc=0
    if (( n_stale_units > 0 )); then
      flock -w 5 9 || lock_rc=$?
    else
      flock -n 9 || lock_rc=$?
    fi
    if (( lock_rc == 0 )); then
      run_locked_cleanups
    else
      log_line "sweep: skipped container, runs, refs, image, and Go build cache cleanup (run.lock busy)"
    fi
    exec 9<&-
  else
    log_line "sweep: WARN cannot open $run_lock; skipping locked cleanups"
  fi
  exec 8>&-
fi

# 6. Check available disk space on <root>.
avail_mib=unknown
if [[ -d $root_dir ]]; then
  if avail_mib=$(df -Pm "$root_dir" 2>/dev/null | awk 'NR == 2 { print $4 }'); then
    if [[ $avail_mib =~ ^[0-9]+$ ]]; then
      if (( avail_mib < disk_warn_mib )); then
        log_line "sweep: WARN low disk space on $root_dir: ${avail_mib} MiB available (< ${disk_warn_mib} MiB)"
      else
        log_line "sweep: disk ok on $root_dir: ${avail_mib} MiB available (threshold ${disk_warn_mib} MiB)"
      fi
    else
      avail_mib=unknown
    fi
  else
    avail_mib=unknown
  fi
fi

log_line "sweep: summary stale_units=$n_stale_units orphan_containers=$n_orphan_containers expired_runs=$n_expired_runs expired_refs=$n_expired_refs pruned_images=$n_pruned_images trimmed_volumes=$n_trimmed_volumes disk_avail_mib=$avail_mib"
