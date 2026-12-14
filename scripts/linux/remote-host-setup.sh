#!/usr/bin/env bash
# Idempotent provisioning script for an ambi remote Linux test host (ADR-098 §5.3, §5.4, §5.8, Q7-Q9).
#
# Usage:
#   # Run directly on the target Linux host as root:
#   sudo scripts/linux/remote-host-setup.sh [options]
#
#   # Or drive remotely over SSH from the control host (using an SSH alias):
#   scripts/linux/remote-host-setup.sh --host <ssh-alias> [options]
#
# Options:
#   --host <ssh-alias>         SSH alias (root) for remote provisioning; never hardcode IPs or secrets
#   --ci-host <ssh-alias>      Optional CI-user SSH alias to verify with BatchMode=yes after setup
#   --root <dir>               Remote workspace root directory (default: /var/lib/ambi-ci)
#   --user <name>              CI user name (default: ambi-ci)
#   --arch <amd64|arm64>       Target Linux architecture for deps/image prep (default: amd64)
#   --swap-mib <MiB>           Minimum total swap in MiB (default: 8192)
#   --swap-file <path>         Managed swapfile path if swap needs expansion (default: /swapfile)
#   --ssh-pubkey <file>        Authorized OpenSSH public key file for the CI user (repeatable)
#   --authorized-keys-file <f> Internal: pre-collected validated public keys file for remote mode
#   --no-copy-root-keys        Do not merge /root/.ssh/authorized_keys when provisioning CI user SSH keys
#   --skip-deps                Skip downloading/pushing linux-<arch> native dependencies offline cache
#   --skip-prepare             Skip running container-test.sh --arch <arch> prepare
#   -h, --help                 Show this help message
set -euo pipefail

usage() {
  cat >&2 <<'EOF'
Usage:
  # Run directly on the target Linux host as root:
  sudo scripts/linux/remote-host-setup.sh [options]

  # Or drive remotely over SSH from the control host (using an SSH alias):
  scripts/linux/remote-host-setup.sh --host <ssh-alias> [options]

Options:
  --host <ssh-alias>         SSH alias (root) for remote provisioning; never hardcode IPs or secrets
  --ci-host <ssh-alias>      Optional CI-user SSH alias to verify with BatchMode=yes after setup
  --root <dir>               Remote workspace root directory (default: /var/lib/ambi-ci)
  --user <name>              CI user name (default: ambi-ci)
  --arch <amd64|arm64>       Target Linux architecture for deps/image prep (default: amd64)
  --swap-mib <MiB>           Minimum total swap in MiB (default: 8192)
  --swap-file <path>         Managed swapfile path if swap needs expansion (default: /swapfile)
  --ssh-pubkey <file>        Authorized OpenSSH public key file for the CI user (repeatable)
  --authorized-keys-file <f> Internal: pre-collected validated public keys file for remote mode
  --no-copy-root-keys        Do not merge /root/.ssh/authorized_keys when provisioning CI user SSH keys
  --skip-deps                Skip downloading/pushing linux-<arch> native dependencies offline cache
  --skip-prepare             Skip running container-test.sh --arch <arch> prepare
  -h, --help                 Show this help message
EOF
}

parse_uint() {
  local name=$1 raw=$2
  if [[ ! $raw =~ ^(0|[1-9][0-9]*)$ ]]; then
    echo "remote-host-setup: invalid $name '$raw' (expected base-10 non-negative integer)" >&2
    exit 1
  fi
  printf '%d\n' "$((10#$raw))"
}

validate_clean_abs_path() {
  local flag=$1 raw=$2
  if [[ -z $raw || $raw != /* ]]; then
    echo "remote-host-setup: invalid $flag '$raw' (must be a clean absolute path)" >&2
    exit 1
  fi
  case "$raw" in
    *"/.."|*"/../"*|*"/."|*"/./"*|*"//"*)
      echo "remote-host-setup: invalid $flag '$raw' (disallowed path traversal or empty segments)" >&2
      exit 1
      ;;
    *[[:space:]]*|*"'"*|*"\""*|*"\\"*|*"%"*)
      echo "remote-host-setup: invalid $flag '$raw' (disallowed whitespace, quotes, backslash, or %)" >&2
      exit 1
      ;;
  esac
  local trimmed=${raw%/}
  if [[ -z $trimmed ]]; then
    echo "remote-host-setup: refusing filesystem root '/' for $flag" >&2
    exit 1
  fi
  printf '%s\n' "$trimmed"
}

validate_root_dir() {
  local trimmed
  trimmed=$(validate_clean_abs_path "--root" "$1") || return 1
  case "$trimmed" in
    /bin|/boot|/dev|/etc|/home|/lib|/lib64|/opt|/proc|/root|/run|/sbin|/sys|/tmp|/usr|/var|/var/lib)
      echo "remote-host-setup: refusing top-level system directory '$trimmed' as --root" >&2
      exit 1
      ;;
  esac
  printf '%s\n' "$trimmed"
}

validate_swap_file() {
  local trimmed
  trimmed=$(validate_clean_abs_path "--swap-file" "$1") || return 1
  case "$trimmed" in
    /bin|/boot|/dev|/etc|/home|/lib|/lib64|/opt|/proc|/root|/run|/sbin|/sys|/tmp|/usr|/var|/var/lib)
      echo "remote-host-setup: invalid --swap-file '$trimmed'" >&2
      exit 1
      ;;
  esac
  printf '%s\n' "$trimmed"
}

is_valid_openssh_pubkey_line() {
  local line=$1
  case "$line" in
    *"PRIVATE KEY"*|*"-----BEGIN "*|*"-----END "*)
      return 1
      ;;
  esac
  local words=() i=0 keytype="" blob=""
  read -ra words <<<"$line"
  local n=${#words[@]}
  (( n >= 2 )) || return 1
  for (( i = 0; i + 1 < n; i++ )); do
    case "${words[$i]}" in
      ssh-ed25519|ssh-rsa|ssh-dss|ecdsa-sha2-nistp256|ecdsa-sha2-nistp384|ecdsa-sha2-nistp521|sk-ssh-ed25519@openssh.com|sk-ecdsa-sha2-nistp256@openssh.com)
        keytype=${words[$i]}
        blob=${words[$((i + 1))]}
        break
        ;;
      *)
        # Before the key type, only allow OpenSSH authorized_keys option tokens.
        case "${words[$i]}" in
          *=*|restrict|no-*|pty|port-forwarding|agent-forwarding|X11-forwarding|user-rc) ;;
          *) return 1 ;;
        esac
        ;;
    esac
  done
  [[ -n $keytype && $blob =~ ^[A-Za-z0-9+/]{16,}={0,3}$ ]]
}

collect_validated_pubkeys() {
  local src=$1 dst=$2 require_nonempty=${3:-1}
  local line count=0
  if [[ ! -r $src ]]; then
    echo "remote-host-setup: public key file not readable: $src" >&2
    return 1
  fi
  if grep -qE 'PRIVATE KEY|-----BEGIN ' "$src"; then
    echo "remote-host-setup: refusing private key or PEM block in public key file: $src" >&2
    return 1
  fi
  while IFS= read -r line || [[ -n $line ]]; do
    line=${line#"${line%%[![:space:]]*}"}
    line=${line%"${line##*[![:space:]]}"}
    [[ -z $line || $line == \#* ]] && continue
    if ! is_valid_openssh_pubkey_line "$line"; then
      echo "remote-host-setup: invalid OpenSSH public key line in $src" >&2
      return 1
    fi
    printf '%s\n' "$line" >>"$dst"
    count=$((count + 1))
  done <"$src"
  if (( require_nonempty && count == 0 )); then
    echo "remote-host-setup: no OpenSSH public keys found in $src" >&2
    return 1
  fi
  return 0
}

ssh_host=""
ci_host=""
root_dir=${AMBI_REMOTE_ROOT:-/var/lib/ambi-ci}
ci_user=${AMBI_REMOTE_USER:-ambi-ci}
arch=${AMBI_LINUX_ARCH:-amd64}
swap_mib=${AMBI_REMOTE_SWAP_MIB:-8192}
swap_file=${AMBI_REMOTE_SWAP_FILE:-/swapfile}
pubkey_files=()
authorized_keys_file=""
copy_root_keys=1
skip_deps=0
skip_prepare=0

while [[ $# -gt 0 ]]; do
  case "$1" in
    --host)
      [[ $# -ge 2 && -n ${2:-} ]] || { usage; exit 1; }
      ssh_host=$2
      shift 2
      ;;
    --host=*)
      ssh_host=${1#--host=}
      [[ -n $ssh_host ]] || { usage; exit 1; }
      shift
      ;;
    --ci-host)
      [[ $# -ge 2 && -n ${2:-} ]] || { usage; exit 1; }
      ci_host=$2
      shift 2
      ;;
    --ci-host=*)
      ci_host=${1#--ci-host=}
      shift
      ;;
    --root)
      [[ $# -ge 2 && -n ${2:-} ]] || { usage; exit 1; }
      root_dir=$2
      shift 2
      ;;
    --root=*)
      root_dir=${1#--root=}
      [[ -n $root_dir ]] || { usage; exit 1; }
      shift
      ;;
    --user)
      [[ $# -ge 2 && -n ${2:-} ]] || { usage; exit 1; }
      ci_user=$2
      shift 2
      ;;
    --user=*)
      ci_user=${1#--user=}
      [[ -n $ci_user ]] || { usage; exit 1; }
      shift
      ;;
    --arch)
      [[ $# -ge 2 && -n ${2:-} ]] || { usage; exit 1; }
      arch=$2
      shift 2
      ;;
    --arch=*)
      arch=${1#--arch=}
      shift
      ;;
    --swap-mib)
      [[ $# -ge 2 && -n ${2:-} ]] || { usage; exit 1; }
      swap_mib=$2
      shift 2
      ;;
    --swap-mib=*)
      swap_mib=${1#--swap-mib=}
      shift
      ;;
    --swap-file)
      [[ $# -ge 2 && -n ${2:-} ]] || { usage; exit 1; }
      swap_file=$2
      shift 2
      ;;
    --swap-file=*)
      swap_file=${1#--swap-file=}
      [[ -n $swap_file ]] || { usage; exit 1; }
      shift
      ;;
    --ssh-pubkey)
      [[ $# -ge 2 && -n ${2:-} ]] || { usage; exit 1; }
      pubkey_files[${#pubkey_files[@]}]=$2
      shift 2
      ;;
    --ssh-pubkey=*)
      pubkey_files[${#pubkey_files[@]}]=${1#--ssh-pubkey=}
      shift
      ;;
    --authorized-keys-file)
      [[ $# -ge 2 && -n ${2:-} ]] || { usage; exit 1; }
      authorized_keys_file=$2
      shift 2
      ;;
    --no-copy-root-keys)
      copy_root_keys=0
      shift
      ;;
    --skip-deps)
      skip_deps=1
      shift
      ;;
    --skip-prepare)
      skip_prepare=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "remote-host-setup: unknown argument: $1" >&2
      usage
      exit 1
      ;;
  esac
done

case "$arch" in
  amd64|x86_64) arch=amd64 ;;
  arm64|aarch64) arch=arm64 ;;
  *)
    echo "remote-host-setup: unsupported arch '$arch' (expected amd64 or arm64)" >&2
    exit 1
    ;;
esac

if [[ ! $ci_user =~ ^[a-z_][a-z0-9_-]*$ ]]; then
  echo "remote-host-setup: invalid CI user name '$ci_user'" >&2
  exit 1
fi
swap_mib=$(parse_uint "--swap-mib / AMBI_REMOTE_SWAP_MIB" "$swap_mib") || exit 1
root_dir=$(validate_root_dir "$root_dir") || exit 1
swap_file=$(validate_swap_file "$swap_file") || exit 1
etc_dir=${AMBI_REMOTE_ETC_DIR:-/etc}

script_dir=$(cd "$(dirname "$0")" && pwd -P)
repo_root=$(cd "$script_dir/../.." && pwd -P)

# ---------------------------------------------------------------------------
# Control-host driver mode (--host <ssh-alias>)
# ---------------------------------------------------------------------------
if [[ -n $ssh_host ]]; then
  tmp_root=${TMPDIR:-/tmp}
  local_tmp=$(mktemp -d "${tmp_root%/}/ambi-remote-setup.XXXXXX") || exit 1
  local_pubkeys="$local_tmp/pubkeys"
  : >"$local_pubkeys"

  # Validate explicit public key files before opening any SSH connection.
  if [[ ${#pubkey_files[@]} -gt 0 ]]; then
    for pk in "${pubkey_files[@]}"; do
      collect_validated_pubkeys "$pk" "$local_pubkeys" 1 || { rm -rf "$local_tmp"; exit 1; }
    done
  fi

  ssh_ctl="$local_tmp/ssh.ctl"
  remote_tmp=""
  ssh_opts=(
    -o BatchMode=yes
    -o ConnectTimeout=30
    -o ServerAliveInterval=15
    -o ServerAliveCountMax=4
    -o ControlMaster=auto
    -o "ControlPath=$ssh_ctl"
    -o ControlPersist=300
  )

  ssh_exec_remote() {
    local remote_cmd
    printf -v remote_cmd '%q ' "$@"
    ssh "${ssh_opts[@]}" "$ssh_host" "$remote_cmd"
  }

  cleanup_driver() {
    set +e
    if [[ -n $remote_tmp ]]; then
      ssh_exec_remote rm -rf -- "$remote_tmp" </dev/null >/dev/null 2>&1 || true
    fi
    ssh -O exit -o "ControlPath=$ssh_ctl" "$ssh_host" >/dev/null 2>&1 || true
    rm -rf "$local_tmp"
  }
  trap cleanup_driver EXIT

  echo "remote-host-setup: checking SSH connectivity to $ssh_host"
  if ! ssh_exec_remote true </dev/null; then
    echo "remote-host-setup: cannot connect to $ssh_host via BatchMode SSH" >&2
    exit 1
  fi

  if [[ ${#pubkey_files[@]} -eq 0 ]]; then
    probe_alias=${ci_host:-$ssh_host}
    while IFS= read -r id_line; do
      id_path=${id_line#identityfile }
      case "$id_path" in
        "~"/*) id_path="$HOME/${id_path#\~/}" ;;
      esac
      if [[ -r "${id_path}.pub" ]]; then
        collect_validated_pubkeys "${id_path}.pub" "$local_pubkeys" 0
      fi
    done < <(ssh -G "$probe_alias" 2>/dev/null | grep -E '^identityfile ' || true)
    for fallback_pub in "$HOME/.ssh/id_ed25519.pub" "$HOME/.ssh/id_rsa.pub" "$HOME/.ssh/id_ecdsa.pub"; do
      if [[ -r $fallback_pub ]]; then
        collect_validated_pubkeys "$fallback_pub" "$local_pubkeys" 0
      fi
    done
  fi

  remote_tmp=$(ssh_exec_remote mktemp -d /tmp/ambi-setup.XXXXXX </dev/null) || exit 1
  echo "remote-host-setup: staging setup files to $ssh_host:$remote_tmp"
  payload_candidates=(
    scripts/linux/remote-host-setup.sh
    scripts/linux/remote-host-sweep.sh
    scripts/linux/container-test.sh
    scripts/linux/gui.Dockerfile
    scripts/linux/ime.Dockerfile
    scripts/lib/container-prune.sh
    scripts/lib/native-deps.sh
    go.mod
    go.sum
    cmd/ambi-dependencies
    internal/nativedeps
  )
  payload_list=()
  for p in "${payload_candidates[@]}"; do
    if [[ -e "$repo_root/$p" ]]; then
      payload_list[${#payload_list[@]}]=$p
    fi
  done
  COPYFILE_DISABLE=1 tar --no-xattrs -C "$repo_root" -cf - "${payload_list[@]}" |
    ssh_exec_remote tar --no-xattrs --no-same-owner -xf - -C "$remote_tmp" || exit 1

  remote_flags=(
    --root "$root_dir"
    --user "$ci_user"
    --arch "$arch"
    --swap-mib "$swap_mib"
    --swap-file "$swap_file"
    --skip-deps
    --skip-prepare
  )
  if (( ! copy_root_keys )); then
    remote_flags[${#remote_flags[@]}]=--no-copy-root-keys
  fi
  if [[ -s $local_pubkeys ]]; then
    ssh_exec_remote bash -c 'cat >"$1"' _ "$remote_tmp/pubkeys" <"$local_pubkeys" || exit 1
    remote_flags[${#remote_flags[@]}]=--authorized-keys-file
    remote_flags[${#remote_flags[@]}]="$remote_tmp/pubkeys"
  fi

  ssh_exec_remote bash "$remote_tmp/scripts/linux/remote-host-setup.sh" "${remote_flags[@]}" </dev/null || exit 1

  if [[ -n $ci_host ]]; then
    echo "remote-host-setup: verifying passwordless SSH for $ci_host"
    if ! ssh -o BatchMode=yes -o ConnectTimeout=30 "$ci_host" 'id && docker info --format "docker_mem={{.MemTotal}}"' </dev/null; then
      echo "remote-host-setup: CI SSH alias $ci_host failed verification" >&2
      exit 1
    fi
  fi

  if (( ! skip_deps )); then
    echo "remote-host-setup: caching and pushing linux-$arch native dependencies"
    push_deps_cache() {
      local deps_stage=$1
      local chunk_bytes=1048576
      local rel_file local_file local_sha local_size remote_sha
      local n_chunks idx offset want_len attempt up_dir file_up_dir chunk_name deps_list recv_script
      local file_seq=0
      deps_list="$local_tmp/deps.list"
      (cd "$deps_stage" && find . -type f | LC_ALL=C sort) >"$deps_list" || return 1

      up_dir=$(ssh_exec_remote bash -s -- "$root_dir/deps-cache/.incoming" "$remote_tmp/recv_chunk.sh" <<'EOF'
set -euo pipefail
incoming_root=$1
recv_script=$2
mkdir -p "$incoming_root"
up_dir=$(mktemp -d "$incoming_root/upload.XXXXXX")
cat >"$recv_script" <<'RECV'
set -euo pipefail
file_up_dir=$1
chunk_name=$2
want_len=$3
mkdir -p "$file_up_dir"
tmp_file="$file_up_dir/$chunk_name.tmp"
dest_chunk="$file_up_dir/$chunk_name"
cat >"$tmp_file"
got_len=$(stat -c %s "$tmp_file")
if [[ $got_len -ne $want_len ]]; then
  rm -f "$tmp_file"
  echo "chunk size mismatch: got $got_len, want $want_len" >&2
  exit 1
fi
mv -f "$tmp_file" "$dest_chunk"
RECV
printf '%s\n' "$up_dir"
EOF
) || return 1
      recv_script="$remote_tmp/recv_chunk.sh"

      while IFS= read -r rel_file <&3; do
        rel_file=${rel_file#./}
        local_file="$deps_stage/$rel_file"
        if command -v sha256sum >/dev/null 2>&1; then
          local_sha=$(sha256sum "$local_file" | awk '{print $1}')
        else
          local_sha=$(shasum -a 256 "$local_file" | awk '{print $1}')
        fi
        local_size=$(wc -c <"$local_file" | tr -d '[:space:]')
        remote_sha=$(ssh_exec_remote bash -s -- "$root_dir/deps-cache/$rel_file" <<'EOF' || true
if [[ -f $1 && ! -L $1 ]]; then sha256sum "$1" | awk '{print $1}'; fi
EOF
)
        if [[ $remote_sha == "$local_sha" ]]; then
          echo "remote-host-setup: cached remotely: $rel_file"
          continue
        fi

        file_seq=$((file_seq + 1))
        file_up_dir="$up_dir/file_$file_seq"
        n_chunks=$(( (local_size + chunk_bytes - 1) / chunk_bytes ))
        if (( n_chunks == 0 )); then
          n_chunks=1
        fi

        idx=0
        while (( idx < n_chunks )); do
          offset=$((idx * chunk_bytes))
          want_len=$((local_size - offset))
          if (( want_len > chunk_bytes )); then
            want_len=$chunk_bytes
          fi
          printf -v chunk_name 'chunk.%06d' "$idx"
          attempt=0
          while :; do
            attempt=$((attempt + 1))
            if dd if="$local_file" bs="$chunk_bytes" skip="$idx" count=1 2>/dev/null |
               ssh_exec_remote bash "$recv_script" "$file_up_dir" "$chunk_name" "$want_len"; then
              break
            fi
            if (( attempt >= 3 )); then
              echo "remote-host-setup: failed uploading chunk $((idx + 1))/$n_chunks of $rel_file" >&2
              return 1
            fi
            ssh -O exit -o "ControlPath=$ssh_ctl" "$ssh_host" >/dev/null 2>&1 || true
            sleep 2
          done
          idx=$((idx + 1))
        done

        ssh_exec_remote bash -s -- "$file_up_dir" "$root_dir/deps-cache/$rel_file" "$local_sha" "$n_chunks" <<'EOF' || return 1
set -euo pipefail
file_up_dir=$1
dest_file=$2
want_sha=$3
n_chunks=$4
idx=0
assembled="$file_up_dir/assembled.tmp"
: >"$assembled"
while (( idx < n_chunks )); do
  printf -v cname 'chunk.%06d' "$idx"
  cpath="$file_up_dir/$cname"
  if [[ ! -f $cpath ]]; then
    echo "missing uploaded chunk $cname for $dest_file" >&2
    exit 1
  fi
  cat "$cpath" >>"$assembled"
  idx=$((idx + 1))
done
got_sha=$(sha256sum "$assembled" | awk '{print $1}')
if [[ $got_sha != "$want_sha" ]]; then
  echo "remote checksum mismatch for $dest_file: got $got_sha, want $want_sha" >&2
  exit 1
fi
mkdir -p "$(dirname "$dest_file")"
mv -f "$assembled" "$dest_file"
rm -rf "$file_up_dir"
EOF
        echo "remote-host-setup: uploaded $rel_file (${local_size} bytes)"
      done 3<"$deps_list"

      ssh_exec_remote bash -s -- "$up_dir" "$root_dir/deps-cache" "$ci_user" <<'EOF' || return 1
set -euo pipefail
up_dir=$1
deps_root=$2
ci_user=$3
rm -rf "$up_dir"
chown -R "$ci_user:$ci_user" "$deps_root"
EOF
    }
    (
      cd "$repo_root"
      go run ./cmd/ambi-dependencies download -target "linux-$arch" -components wgpu,accesskit >/dev/null
      deps_stage="$local_tmp/deps-cache"
      mkdir -p "$deps_stage"
      go run ./cmd/ambi-dependencies download -target "linux-$arch" -components wgpu,accesskit -o "$deps_stage"
      push_deps_cache "$deps_stage"
    ) || exit 1
  fi

  if (( ! skip_prepare )); then
    echo "remote-host-setup: preparing linux/$arch container images as $ci_user"
    auto_fetch=1
    if (( skip_deps )); then
      auto_fetch=0
    fi
    ssh_exec_remote bash -s -- "$ci_user" "$root_dir" "$remote_tmp" "$arch" "$auto_fetch" <<'EOF' || exit 1
set -euo pipefail
ci_user=$1
root_dir=$2
remote_tmp=$3
arch=$4
auto_fetch=$5
chown -R "$ci_user:$ci_user" "$remote_tmp"
runuser -u "$ci_user" -- env \
  PATH='/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin' \
  AMBI_DEPENDENCIES_CACHE="$root_dir/deps-cache" \
  AMBI_AUTO_FETCH="$auto_fetch" \
  bash -c 'cd "$1" && scripts/linux/container-test.sh --arch "$2" prepare' -- "$remote_tmp" "$arch"
EOF
  fi

  echo "remote-host-setup: remote provisioning of $ssh_host completed"
  exit 0
fi

# ---------------------------------------------------------------------------
# Local root execution mode (runs directly on the Linux host)
# ---------------------------------------------------------------------------
if [[ $(uname -s) != Linux ]]; then
  echo "remote-host-setup: local mode must run on Linux (or pass --host <ssh-alias> from control host)" >&2
  exit 1
fi
if [[ $(id -u) -ne 0 ]]; then
  echo "remote-host-setup: local mode must run as root" >&2
  exit 1
fi

if [[ -L $root_dir ]]; then
  echo "remote-host-setup: refusing symlink --root '$root_dir'" >&2
  exit 1
fi
for sub in work runs sessions deps-cache bin repo.git run.lock sweep.log sweep.lock; do
  if [[ -L "$root_dir/$sub" ]]; then
    echo "remote-host-setup: refusing symlink managed path '$root_dir/$sub'" >&2
    exit 1
  fi
done
if [[ -L $swap_file || -d $swap_file ]]; then
  echo "remote-host-setup: refusing symlink or directory for --swap-file '$swap_file'" >&2
  exit 1
fi

# Writes stdin to $target only if content changed, setting $out_var to 1 (changed) or 0 (unchanged).
# Must NOT be invoked inside an `if` condition so set -e stays active on all write errors.
write_if_changed() {
  local out_var=$1 target=$2 mode=$3 owner=$4 tmp
  tmp=$(mktemp)
  if ! cat >"$tmp"; then
    rm -f "$tmp"
    return 1
  fi
  if [[ -f $target ]] && cmp -s "$tmp" "$target"; then
    rm -f "$tmp"
    chmod "$mode" "$target"
    chown "$owner" "$target"
    printf -v "$out_var" '0'
    return 0
  fi
  mkdir -p "$(dirname "$target")"
  mv -f "$tmp" "$target"
  chmod "$mode" "$target"
  chown "$owner" "$target"
  printf -v "$out_var" '1'
  return 0
}

# 1. Container runtime (Q7 A): install docker.io without altering default AppArmor/userns or podman.
need_apt=0
missing_pkgs=()
if ! command -v docker >/dev/null 2>&1 || ! dpkg -s docker.io >/dev/null 2>&1; then
  missing_pkgs[${#missing_pkgs[@]}]=docker.io
  need_apt=1
fi
if ! command -v git >/dev/null 2>&1; then
  missing_pkgs[${#missing_pkgs[@]}]=git
  need_apt=1
fi
if ! command -v flock >/dev/null 2>&1; then
  missing_pkgs[${#missing_pkgs[@]}]=util-linux
  need_apt=1
fi
if (( need_apt )); then
  echo "remote-host-setup: installing packages: ${missing_pkgs[*]}"
  apt-get update
  DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends "${missing_pkgs[@]}"
fi
systemctl enable --now docker >/dev/null

# 2. Ensure CI user exists, belongs to docker group, has SSH keys, and has complete PATH.
if ! id "$ci_user" >/dev/null 2>&1; then
  echo "remote-host-setup: creating user $ci_user"
  mkdir -p "$root_dir"
  useradd --system --create-home --home-dir "$root_dir" --shell /bin/bash "$ci_user"
fi
if ! id -nG "$ci_user" | tr ' ' '\n' | grep -qx docker; then
  echo "remote-host-setup: adding $ci_user to docker group"
  usermod -aG docker "$ci_user"
fi

ci_home=$(getent passwd "$ci_user" | cut -d: -f6)
if [[ -z $ci_home ]]; then
  echo "remote-host-setup: cannot resolve home directory for $ci_user" >&2
  exit 1
fi

ssh_dir="$ci_home/.ssh"
auth_keys="$ssh_dir/authorized_keys"
mkdir -p "$ssh_dir"
touch "$auth_keys"
chmod 0700 "$ssh_dir"
chmod 0600 "$auth_keys"
chown -R "$ci_user:$ci_user" "$ssh_dir"

append_unique_keys() {
  local src=$1 require_nonempty=${2:-0}
  local staged_keys line added=0
  [[ -r $src ]] || return 0
  staged_keys=$(mktemp)
  if ! collect_validated_pubkeys "$src" "$staged_keys" "$require_nonempty"; then
    rm -f "$staged_keys"
    return 1
  fi
  while IFS= read -r line || [[ -n $line ]]; do
    [[ -n $line ]] || continue
    if ! grep -qxF -- "$line" "$auth_keys"; then
      printf '%s\n' "$line" >>"$auth_keys"
      added=$((added + 1))
    fi
  done <"$staged_keys"
  rm -f "$staged_keys"
  if (( added > 0 )); then
    echo "remote-host-setup: added $added SSH key(s) to $auth_keys"
  fi
}

for pk in ${pubkey_files[@]+"${pubkey_files[@]}"}; do
  append_unique_keys "$pk" 1
done
if [[ -n $authorized_keys_file ]]; then
  append_unique_keys "$authorized_keys_file" 0
fi
if (( copy_root_keys )) && [[ -r /root/.ssh/authorized_keys ]]; then
  append_unique_keys /root/.ssh/authorized_keys 0
fi
chmod 0600 "$auth_keys"
chown "$ci_user:$ci_user" "$auth_keys"

# Ensure PATH includes /usr/local/bin:/usr/sbin:/sbin for interactive, non-interactive, and systemd contexts.
required_path="/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
if [[ -f "$etc_dir/environment" ]]; then
  env_tmp=$(mktemp)
  awk -v req="$required_path" '
    BEGIN { found = 0 }
    /^PATH=/ {
      found = 1
      val = substr($0, 6)
      gsub(/^"|"$|^'\''|'\''$/, "", val)
      split(req, req_parts, ":")
      n = split(val, cur_parts, ":")
      out = ""
      for (i = 1; i <= n; i++) {
        if (cur_parts[i] != "" && !seen[cur_parts[i]]++) {
          out = (out == "" ? cur_parts[i] : out ":" cur_parts[i])
        }
      }
      for (i = 1; req_parts[i] != ""; i++) {
        if (!seen[req_parts[i]]++) {
          out = (out == "" ? req_parts[i] : out ":" req_parts[i])
        }
      }
      print "PATH=\"" out "\""
      next
    }
    { print }
    END {
      if (!found) print "PATH=\"" req "\""
    }
  ' "$etc_dir/environment" >"$env_tmp"
  if ! cmp -s "$env_tmp" "$etc_dir/environment"; then
    mv -f "$env_tmp" "$etc_dir/environment"
    chmod 0644 "$etc_dir/environment"
  else
    rm -f "$env_tmp"
  fi
else
  mkdir -p "$etc_dir"
  printf 'PATH="%s"\n' "$required_path" >"$etc_dir/environment"
  chmod 0644 "$etc_dir/environment"
fi

update_shell_path_block() {
  local rc_file=$1 prepend=${2:-0}
  local begin_mark="# >>> ambi-ci PATH >>>"
  local end_mark="# <<< ambi-ci PATH <<<"
  local block
  block='# >>> ambi-ci PATH >>>
case ":$PATH:" in *":/usr/local/bin:"*) ;; *) PATH="/usr/local/bin:$PATH" ;; esac
case ":$PATH:" in *":/usr/sbin:"*) ;; *) PATH="/usr/sbin:$PATH" ;; esac
case ":$PATH:" in *":/sbin:"*) ;; *) PATH="/sbin:$PATH" ;; esac
export PATH
# <<< ambi-ci PATH <<<'
  touch "$rc_file"
  local new_tmp stripped_tmp
  new_tmp=$(mktemp)
  stripped_tmp=$(mktemp)
  awk -v b="$begin_mark" -v e="$end_mark" '
    $0 == b { skip = 1; next }
    $0 == e { skip = 0; next }
    !skip { print }
  ' "$rc_file" >"$stripped_tmp"
  if (( prepend )); then
    {
      printf '%s\n' "$block"
      cat "$stripped_tmp"
    } >"$new_tmp"
  else
    {
      cat "$stripped_tmp"
      printf '%s\n' "$block"
    } >"$new_tmp"
  fi
  rm -f "$stripped_tmp"
  if ! cmp -s "$new_tmp" "$rc_file"; then
    mv -f "$new_tmp" "$rc_file"
  else
    rm -f "$new_tmp"
  fi
  chown "$ci_user:$ci_user" "$rc_file"
  chmod 0644 "$rc_file"
}

update_shell_path_block "$ci_home/.bashrc" 1
update_shell_path_block "$ci_home/.profile" 0

systemd_reload_needed=0
user_systemd_reload_needed=0
cfg_changed=0

write_if_changed cfg_changed "$etc_dir/systemd/system.conf.d/50-ambi-ci-path.conf" 0644 root:root <<EOF
[Manager]
DefaultEnvironment="PATH=$required_path"
EOF
if (( cfg_changed )); then
  systemd_reload_needed=1
fi

write_if_changed cfg_changed "$etc_dir/systemd/user.conf.d/50-ambi-ci-path.conf" 0644 root:root <<EOF
[Manager]
DefaultEnvironment="PATH=$required_path"
EOF
if (( cfg_changed )); then
  user_systemd_reload_needed=1
fi

# Grant ambi-ci permission solely to manage transient/service units named ambi-test-*.service.
write_if_changed cfg_changed "$etc_dir/polkit-1/rules.d/50-ambi-ci.rules" 0644 root:root <<EOF
polkit.addRule(function(action, subject) {
    if (subject.user == "$ci_user" &&
        action.id == "org.freedesktop.systemd1.manage-units") {
        var unit = action.lookup("unit");
        if (unit && /^ambi-test-.*\.service\$/.test(unit)) {
            return polkit.Result.YES;
        }
    }
});
EOF
if (( cfg_changed )); then
  echo "remote-host-setup: installed polkit rule for $ci_user ambi-test-* units"
fi

if command -v loginctl >/dev/null 2>&1; then
  linger_val=$(loginctl show-user "$ci_user" -p Linger --value 2>/dev/null || true)
  if [[ $linger_val != yes ]]; then
    loginctl enable-linger "$ci_user"
  fi
fi

# 3. Swap expansion (Q9 A): verify free space first, activate staged swapfile, switch fstab, then retire old swap.
update_fstab_swap() {
  local fstab_file="$etc_dir/fstab" target_swap=$1 IFS=' ' fstab_tmp
  shift
  local old_swaps="$*"
  mkdir -p "$(dirname "$fstab_file")"
  touch "$fstab_file"
  fstab_tmp=$(mktemp)
  awk -v target="$target_swap" -v olds="$old_swaps" '
    BEGIN {
      n = split(olds, a, " ")
      for (i = 1; i <= n; i++) if (a[i] != "") drop[a[i]] = 1
      have = 0
    }
    /^[[:space:]]*#/ || NF == 0 { print; next }
    $1 != target && ($1 in drop) { next }
    $1 == target { have = 1 }
    { print }
    END { if (!have) print target " none swap sw 0 0" }
  ' "$fstab_file" >"$fstab_tmp"
  if ! cmp -s "$fstab_tmp" "$fstab_file"; then
    mv -f "$fstab_tmp" "$fstab_file"
    chmod 0644 "$fstab_file"
    echo "remote-host-setup: persisted $target_swap in $fstab_file"
  else
    rm -f "$fstab_tmp"
  fi
}

configure_swap() {
  local page_size target_bytes other_bytes=0 target_swap="" sname ssize i
  local -a managed_names=() managed_sizes=()
  page_size=$(getconf PAGESIZE 2>/dev/null || echo 4096)
  [[ $page_size =~ ^[1-9][0-9]*$ ]] || page_size=4096
  target_bytes=$((swap_mib * 1048576))
  while read -r sname ssize; do
    [[ -n $sname && $ssize =~ ^[0-9]+$ ]] || continue
    if [[ $sname == "$swap_file" || $sname == "${swap_file}".new.* ]]; then
      managed_names[${#managed_names[@]}]=$sname
      managed_sizes[${#managed_sizes[@]}]=$ssize
    else
      other_bytes=$((other_bytes + ssize))
    fi
  done < <(swapon --show=NAME,SIZE --bytes --noheadings 2>/dev/null || true)

  # Choose a target only if keeping that single managed swapfile plus unmanaged swaps meets target_bytes.
  for (( i = 0; i < ${#managed_names[@]}; i++ )); do
    if (( other_bytes + managed_sizes[i] >= target_bytes )); then
      if [[ -z $target_swap || ${managed_names[$i]} == "$swap_file" ]]; then
        target_swap=${managed_names[$i]}
      fi
    fi
  done

  if [[ -z $target_swap ]] && (( other_bytes < target_bytes )); then
    local need_bytes need_mib cur_size=0 swap_dir avail_mib new_swap=""
    # Account for one swap header page so active swapon size satisfies target_bytes on re-runs.
    need_bytes=$((target_bytes - other_bytes + page_size))
    need_mib=$(((need_bytes + 1048575) / 1048576))
    (( need_mib >= 64 )) || need_mib=64
    if [[ -f $swap_file && ! -L $swap_file ]]; then
      cur_size=$(stat -c %s "$swap_file" 2>/dev/null || wc -c <"$swap_file" | tr -d ' ')
    fi
    if [[ ${#managed_names[@]} -eq 0 ]] && (( cur_size >= need_mib * 1048576 )); then
      chmod 0600 "$swap_file"
      if ! swapon "$swap_file" 2>/dev/null; then
        mkswap "$swap_file" >/dev/null
        swapon "$swap_file"
      fi
      target_swap=$swap_file
    else
      swap_dir=$(dirname "$swap_file")
      mkdir -p "$swap_dir"
      avail_mib=$(df -Pm "$swap_dir" 2>/dev/null | awk 'NR == 2 { print $4 }')
      if [[ ! $avail_mib =~ ^[0-9]+$ ]] || (( avail_mib < need_mib + 4096 )); then
        echo "remote-host-setup: insufficient or unknown free disk space in $swap_dir (${avail_mib:-unknown} MiB free, need $((need_mib + 4096)) MiB)" >&2
        exit 1
      fi
      new_swap=$(mktemp "${swap_file}.new.XXXXXX")
      echo "remote-host-setup: creating ${need_mib} MiB swapfile at $new_swap"
      if ! fallocate -l "${need_mib}M" "$new_swap" 2>/dev/null &&
         ! dd if=/dev/zero of="$new_swap" bs=1M count="$need_mib" status=none; then
        rm -f "$new_swap"
        echo "remote-host-setup: failed creating swapfile $new_swap" >&2
        exit 1
      fi
      if ! chmod 0600 "$new_swap" || ! mkswap "$new_swap" >/dev/null || ! swapon "$new_swap"; then
        rm -f "$new_swap"
        echo "remote-host-setup: failed activating new swapfile $new_swap" >&2
        exit 1
      fi
      target_swap=$new_swap
    fi
  fi

  if [[ -n $target_swap ]]; then
    update_fstab_swap "$target_swap" "$swap_file" ${managed_names[@]+"${managed_names[@]}"}
    for sname in ${managed_names[@]+"${managed_names[@]}"}; do
      if [[ $sname != "$target_swap" ]]; then
        swapoff "$sname"
        rm -f "$sname"
      fi
    done
    if [[ $swap_file != "$target_swap" && -f $swap_file && ! -L $swap_file ]]; then
      rm -f "$swap_file"
    fi
  fi
}

if (( swap_mib > 0 )); then
  configure_swap
fi

# 4. Directories, bare git repo, lock, log, and native dependency cache symlink (§5.3).
mkdir -p \
  "$root_dir" \
  "$root_dir/work" \
  "$root_dir/runs" \
  "$root_dir/sessions" \
  "$root_dir/deps-cache" \
  "$root_dir/bin" \
  "$root_dir/bin/lib"
chmod 0750 "$root_dir"
chown "$ci_user:$ci_user" \
  "$root_dir" \
  "$root_dir/work" \
  "$root_dir/runs" \
  "$root_dir/sessions" \
  "$root_dir/deps-cache" \
  "$root_dir/bin" \
  "$root_dir/bin/lib"

if [[ ! -f "$root_dir/repo.git/HEAD" ]]; then
  echo "remote-host-setup: initializing bare repository at $root_dir/repo.git"
  mkdir -p "$root_dir/repo.git"
  chown "$ci_user:$ci_user" "$root_dir/repo.git"
  runuser -u "$ci_user" -- git init --bare "$root_dir/repo.git" >/dev/null
fi
runuser -u "$ci_user" -- git -C "$root_dir/repo.git" config core.logAllRefUpdates always
chown -R "$ci_user:$ci_user" "$root_dir/repo.git"

touch "$root_dir/run.lock" "$root_dir/sweep.log"
chmod 0644 "$root_dir/run.lock" "$root_dir/sweep.log"
chown "$ci_user:$ci_user" "$root_dir/run.lock" "$root_dir/sweep.log"

# Link ~/.cache/ambi/dependencies -> <root>/deps-cache so offline cache works even without env vars.
cache_parent="$ci_home/.cache/ambi"
cache_link="$cache_parent/dependencies"
mkdir -p "$cache_parent"
chown "$ci_user:$ci_user" "$ci_home/.cache" "$cache_parent"
if [[ -L $cache_link ]]; then
  if [[ $(readlink "$cache_link") != "$root_dir/deps-cache" ]]; then
    ln -sfn "$root_dir/deps-cache" "$cache_link"
  fi
elif [[ -d $cache_link ]]; then
  if [[ -n $(ls -A "$cache_link") ]]; then
    cp -a "$cache_link/." "$root_dir/deps-cache/"
    while IFS= read -r -d '' rel_cached; do
      cmp -s "$cache_link/$rel_cached" "$root_dir/deps-cache/$rel_cached"
    done < <(cd "$cache_link" && find . -type f -print0)
  fi
  rm -rf "$cache_link"
  ln -s "$root_dir/deps-cache" "$cache_link"
else
  ln -s "$root_dir/deps-cache" "$cache_link"
fi
chown -h "$ci_user:$ci_user" "$cache_link"
chown -R "$ci_user:$ci_user" "$root_dir/deps-cache"

# 5. Install sweep helper and 15-minute systemd timer (§5.4 & Q8 A).
install -m 0755 -o "$ci_user" -g "$ci_user" "$script_dir/remote-host-sweep.sh" "$root_dir/bin/ambi-ci-sweep.sh"
install -m 0644 -o "$ci_user" -g "$ci_user" "$repo_root/scripts/lib/container-prune.sh" "$root_dir/bin/lib/container-prune.sh"

write_if_changed cfg_changed "$etc_dir/systemd/system/ambi-ci-sweep.service" 0644 root:root <<EOF
[Unit]
Description=Ambi CI remote Linux test host sweep
After=docker.service

[Service]
Type=oneshot
Environment="PATH=$required_path"
ExecStart="$root_dir/bin/ambi-ci-sweep.sh" --root "$root_dir" --ci-user "$ci_user"
EOF
if (( cfg_changed )); then
  systemd_reload_needed=1
fi

write_if_changed cfg_changed "$etc_dir/systemd/system/ambi-ci-sweep.timer" 0644 root:root <<EOF
[Unit]
Description=Run Ambi CI remote host sweep every 5 minutes

[Timer]
OnBootSec=5min
OnUnitActiveSec=5min
AccuracySec=30s
Persistent=true
Unit=ambi-ci-sweep.service

[Install]
WantedBy=timers.target
EOF
if (( cfg_changed )); then
  systemd_reload_needed=1
fi

if (( systemd_reload_needed )); then
  systemctl daemon-reload
  cur_def_env=$(systemctl show --property=DefaultEnvironment --value 2>/dev/null || true)
  if [[ $cur_def_env != *"/sbin"* || $cur_def_env != *"/usr/local/bin"* ]]; then
    systemctl daemon-reexec
  fi
fi
if (( user_systemd_reload_needed )); then
  ci_uid=$(id -u "$ci_user" 2>/dev/null || true)
  if [[ -n $ci_uid && -S "/run/user/$ci_uid/bus" ]]; then
    runuser -u "$ci_user" -- env XDG_RUNTIME_DIR="/run/user/$ci_uid" DBUS_SESSION_BUS_ADDRESS="unix:path=/run/user/$ci_uid/bus" systemctl --user daemon-reload >/dev/null 2>&1 || true
  fi
fi
systemctl enable --now ambi-ci-sweep.timer >/dev/null

# 6. Local mode optional offline cache population & image preparation.
if (( ! skip_deps )) && [[ -f "$repo_root/go.mod" ]]; then
  echo "remote-host-setup: downloading linux-$arch native dependencies into $root_dir/deps-cache"
  runuser -u "$ci_user" -- env \
    PATH="$required_path" \
    AMBI_DEPENDENCIES_CACHE="$root_dir/deps-cache" \
    bash -c 'cd "$1" && go run ./cmd/ambi-dependencies download -target "linux-$2" -components wgpu,accesskit' -- "$repo_root" "$arch"
fi

if (( ! skip_prepare )) && [[ -f "$repo_root/scripts/linux/container-test.sh" ]]; then
  echo "remote-host-setup: preparing linux/$arch container images as $ci_user"
  auto_fetch=1
  if (( skip_deps )); then
    auto_fetch=0
  fi
  runuser -u "$ci_user" -- env \
    PATH="$required_path" \
    AMBI_DEPENDENCIES_CACHE="$root_dir/deps-cache" \
    AMBI_AUTO_FETCH="$auto_fetch" \
    bash -c 'cd "$1" && scripts/linux/container-test.sh --arch "$2" prepare' -- "$repo_root" "$arch"
fi

echo "remote-host-setup: local provisioning completed"
