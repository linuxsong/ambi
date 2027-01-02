#!/usr/bin/env bash
# Runs Go tests on Windows in a local virtual machine, with no manual steps.
#   scripts/windows/vm-test.sh [package...]          (default ./...)
#
# Host: an Apple Silicon Mac (QEMU with HVF; qemu and mtools are installed
# with Homebrew when missing) or arm64 Linux with KVM. Guest: Windows 11
# Arm64 without network. The test binaries are built on the host for
# windows/amd64 and run under the guest's x64 emulation; the renderer uses
# D3D12 on the WARP software adapter (D921).
#
# The first run prepares the base image in $AMBI_VM_DIR (about 5.5 GB of
# download, 30 GB of disk and 20-60 minutes):
#   1. downloads the Windows 11 Arm64 ISO from Microsoft, or takes
#      $AMBI_WINDOWS_ISO when Microsoft refuses the automated download;
#   2. installs it unattended (autounattend.xml) in a window that shows the
#      progress, with no time limit; a page that waits for input can be
#      finished in the window, and closing it aborts the install (D928).
#      vm-setup.cmd makes the auto-logon account start vm-agent.cmd at
#      every logon;
#   3. the first logon powers the VM off: the image is ready.
# Every run then:
#   1. builds a test binary per package (and, for e2e, the applications
#      it starts and the Windows app zip, found through AMBI_E2E_BIN).
#      It puts these, the module's files (as in a checkout, without docs/), wgpu_native.dll,
#      WebView2Loader.dll, accesskit.dll (with accesskit.dll.VERSION) in
#      third_party/ and a run.cmd on a job disk image (an MBR and a FAT32
#      partition, written with mtools; nothing is mounted);
#   2. boots a throwaway overlay of the base image with the job disk as a
#      second NVMe drive; the agent runs run.cmd, which copies the job to
#      the guest's system disk and runs each binary there in its package
#      directory like go test, with AMBI_GUI_TESTS=1 (the agent runs on the
#      interactive desktop, so tests open real windows and inject input),
#      writes result.log and exit-code.txt to the job disk and powers off.
#      vm-foreground.ps1 runs beside the tests: it minimizes the agent's
#      console window, which otherwise comes to the front whenever a test
#      window closes or loses the foreground, and logs each change of the
#      foreground window;
#   3. prints result.log, saved per run as result-<UTC>.XXXXXX and refreshed
#      at last-result.log (the foreground changes as foreground-<UTC>.XXXXXX
#      and last-foreground.log), copies any failed
#      screenshot test images and extracts any test artifacts; fails
#      when a test fails,
#      when a test skips for lack of the library, adapter or renderer, or on
#      timeout. The guest has no Go toolchain: tests that need it skip.
# The guest screen is saved to screen.png in $AMBI_VM_DIR every 30 seconds,
# so a stuck install or run can be inspected. On timeout the VM's power
# button is pressed first, so that Windows writes out the log so far.
#
# Environment:
#   AMBI_VM_DIR              images, ISO and logs (default ~/Library/Caches/
#                            ambi/windows-vm on macOS, ~/.cache/... elsewhere)
#   AMBI_VM_ARCH             guest test binary architecture: amd64 (default) or arm64
#   AMBI_VM_ACCESSKIT        0 or 1 (unset defaults to 1 without forcing
#                            AMBI_ACCESSKIT=1; explicit 1 stages accesskit.dll
#                            and sets AMBI_ACCESSKIT=1; 0 omits accesskit.dll
#                            and sets AMBI_WIN32_UIA=1 to test native UIA)
#   AMBI_VM_WGPU             0 or 1 (unset defaults to 1 without forcing
#                            AMBI_GPU_TEST_BACKEND=wgpu; explicit 1 stages
#                            wgpu_native.dll and sets AMBI_GPU_TEST_BACKEND=wgpu;
#                            0 omits wgpu_native.dll, asserts WGPU_ABSENT=1,
#                            sets AMBI_GPU_TEST_BACKEND=native, and skips
#                            wgpu-only tests)
#   AMBI_VM_GO_TAGS          optional comma-separated Go build tags passed via -tags
#   AMBI_VM_GO_BUILD_FLAGS   optional space-separated Go build flags for go test -c
#   AMBI_VM_FORBID_SKIP=1    fail if any test reports --- SKIP:
#   AMBI_WINDOWS_ISO         a Windows 11 Arm64 ISO to install from
#   AMBI_WINDOWS_LOCALE      language of that ISO (default en-US, the one
#                            downloaded)
#   AMBI_VM_REINSTALL=1      discard the base image and install again
#   AMBI_VM_TEST_ARGS        extra test binary flags, e.g. "-test.run TestX";
#                            cmd.exe reads them: quote | & < > ^, as in
#                            '-test.run "A|B"'
#   AMBI_LOAD_TESTS=1        also run the e2e load tests (D1170), with
#                            AMBI_LOAD_DURATION and AMBI_LOAD_STARTUPS
#                            passed on; their output comes back with the
#                            test artifacts
#   AMBI_E2E_IDLE_ALLOC_STACKS=1  the e2e idle-window test logs the call
#                            stacks that allocated in each window
#   AMBI_VM_CPUS, AMBI_VM_MEMORY      guest size (default 4 and 8G)
#   AMBI_VM_TIMEOUT          seconds for a run (default 1800)
#   AMBI_VM_INSTALL_TIMEOUT  seconds for the install (default none with the
#                            window, 7200 without)
#   AMBI_VM_DISPLAY          1 shows the window during runs too; 0 hides it
#                            during the install (as without a display)
#   AMBI_VM_MACHINE          QEMU machine (default virt,gic-version=3)
#   AMBI_VM_ACCEL            QEMU accelerator (tcg only checks this script:
#                            Windows is far too slow under it)
# Under the test runner (AMBI_TEST_UNATTENDED=1), or with AMBI_AUTO_FETCH=0,
# nothing is installed or downloaded: missing qemu or mtools, a missing base
# image or missing native libraries exit 2 with the command to run once by
# hand. The native libraries come from the worktree, the main repository or
# the ambi-dependencies cache, and are staged in the run's temporary
# directory; third_party is never written.
# Windows is not activated and the VM has no network. The auto-logon
# account is ambi/ambi. The AF_UNIX probe uses the standard local account
# ambi-probe/SocketVM-2026 (D1330). Older images without that account skip
# the probe; use AMBI_VM_REINSTALL=1 to provision it. Delete $AMBI_VM_DIR
# to free the space.
set -euo pipefail
caller_pwd=$PWD
cd "$(dirname "$0")/../.."
root=$PWD
here=$root/scripts/windows
# shellcheck source=scripts/lib/native-deps.sh
source "$root/scripts/lib/native-deps.sh"

# resolve_caller_path resolves a relative path against the caller's working
# directory captured before changing to the repo root, without requiring it to
# exist yet.
resolve_caller_path() {
	local path=$1
	if [[ -z $path || $path == /* ]]; then
		printf '%s\n' "$path"
		return 0
	fi
	printf '%s/%s\n' "${caller_pwd%/}" "$path"
}

case "$(uname -s)" in
Darwin) dir=${AMBI_VM_DIR:-$HOME/Library/Caches/ambi/windows-vm} ;;
*) dir=${AMBI_VM_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/ambi/windows-vm} ;;
esac
dir=$(resolve_caller_path "$dir")
iso_env=
if [[ -n ${AMBI_WINDOWS_ISO:-} ]]; then
	iso_env=$(resolve_caller_path "$AMBI_WINDOWS_ISO")
fi
locale=${AMBI_WINDOWS_LOCALE:-en-US}
cpus=${AMBI_VM_CPUS:-4}
memory=${AMBI_VM_MEMORY:-8G}
# Windows on Arm expects GICv3; QEMU defaults to GICv2 for up to 8 CPUs.
machine=${AMBI_VM_MACHINE:-virt,gic-version=3}
run_timeout=${AMBI_VM_TIMEOUT:-1800}
vm_arch=${AMBI_VM_ARCH:-amd64}
vm_accesskit_explicit=0
if [[ -n ${AMBI_VM_ACCESSKIT:-} ]]; then
	vm_accesskit_explicit=1
fi
vm_accesskit=${AMBI_VM_ACCESSKIT:-1}
vm_wgpu_explicit=0
if [[ -n ${AMBI_VM_WGPU:-} ]]; then
	vm_wgpu_explicit=1
fi
vm_wgpu=${AMBI_VM_WGPU:-1}
go_tags=()
if [[ -n ${AMBI_VM_GO_TAGS:-} ]]; then
	go_tags=(-tags "$AMBI_VM_GO_TAGS")
fi
go_build_flags=()
if [[ -n ${AMBI_VM_GO_BUILD_FLAGS:-} ]]; then
	read -r -a go_build_flags <<<"$AMBI_VM_GO_BUILD_FLAGS"
fi
base=$dir/windows.qcow2
base_vars=$dir/windows-vars.fd
# mtools checks disk geometry, which a plain image file does not have.
export MTOOLS_SKIP_CHECK=1

log() { echo "vm-test: $*" >&2; }
duration() { if (($1 < 120)); then echo "$1 s"; else echo "$(($1 / 60)) min"; fi; }
die() {
	log "$*"
	exit 1
}
# unattended tells whether nothing may be installed or downloaded.
unattended() { [[ ${AMBI_TEST_UNATTENDED:-0} == 1 || ${AMBI_AUTO_FETCH:-1} == 0 ]]; }

qemu_pid=
work=
_vm_bg_pids=()
cleanup() {
	if ((${#_vm_bg_pids[@]} > 0)); then
		local bp
		for bp in "${_vm_bg_pids[@]}"; do
			if kill -0 "$bp" 2>/dev/null; then
				kill "$bp" 2>/dev/null || true
				wait "$bp" 2>/dev/null || true
			fi
		done
		_vm_bg_pids=()
	fi
	if [[ $qemu_pid ]] && kill -0 "$qemu_pid" 2>/dev/null; then
		kill "$qemu_pid" 2>/dev/null || true
	fi
	if [[ $work ]]; then rm -rf "$work"; fi
}
trap cleanup EXIT
trap 'exit 130' INT TERM

setup_host() {
	local host accel_default=
	host="$(uname -s)/$(uname -m)"
	case "$host" in
	Darwin/arm64) accel_default=hvf ;;
	Linux/aarch64) if [[ -w /dev/kvm ]]; then accel_default=kvm; fi ;;
	esac
	accel=${AMBI_VM_ACCEL:-$accel_default}
	[[ $accel ]] || die "$host cannot run Windows 11 Arm64 at a usable speed; use an Apple Silicon Mac or arm64 Linux with KVM"
	cpu=host
	if [[ $accel == tcg ]]; then cpu=max; fi

	local need=
	command -v qemu-system-aarch64 >/dev/null || need="$need qemu"
	command -v mformat >/dev/null || need="$need mtools"
	if [[ $need ]]; then
		if unattended; then
			log "missing$need; install it once by hand (brew install$need) before unattended runs"
			exit 2
		fi
		command -v brew >/dev/null || die "install:$need"
		log "installing$need with Homebrew"
		# shellcheck disable=SC2086 # one word per formula
		brew install $need
	fi
	command -v go >/dev/null || die "Go is needed to build the tests"

	local prefix candidates=
	prefix=$(dirname "$(dirname "$(command -v qemu-system-aarch64)")")
	candidates="$prefix/share/qemu/edk2-aarch64-code.fd:$prefix/share/qemu/edk2-arm-vars.fd"
	if command -v brew >/dev/null; then
		prefix=$(brew --prefix qemu 2>/dev/null || true)
		candidates="$candidates $prefix/share/qemu/edk2-aarch64-code.fd:$prefix/share/qemu/edk2-arm-vars.fd"
	fi
	candidates="$candidates /usr/share/AAVMF/AAVMF_CODE.fd:/usr/share/AAVMF/AAVMF_VARS.fd"
	local pair
	for pair in $candidates; do
		if [[ -f ${pair%%:*} && -f ${pair#*:} ]]; then
			firmware_code=${pair%%:*}
			firmware_vars=${pair#*:}
			return
		fi
	done
	die "no aarch64 UEFI firmware found (looked for$(echo " $candidates" | tr ':' ' '))"
}

# crlf copies a text file with CRLF line endings, which cmd.exe needs.
crlf() { awk '{ sub(/\r$/, ""); printf "%s\r\n", $0 }' "$1" >"$2"; }

# le32 prints a number as four little-endian \xHH escapes.
le32() { printf '\\x%02x\\x%02x\\x%02x\\x%02x' $(($1 & 255)) $(($1 >> 8 & 255)) $(($1 >> 16 & 255)) $(($1 >> 24 & 255)); }

# write_mbr <image> <MiB> writes an MBR with a fixed disk signature and one
# FAT32 (LBA) partition of the given size from 1 MiB; the rest of the first
# sector stays zero.
write_mbr() {
	printf '%b' "$(le32 0x414d4249)\x00\x00\x00\xfe\xff\xff\x0c\xfe\xff\xff$(le32 2048)$(le32 $(($2 * 2048)))" |
		dd of="$1" bs=1 seek=440 conv=notrunc 2>/dev/null
	printf '%b' '\x55\xaa' | dd of="$1" bs=1 seek=510 conv=notrunc 2>/dev/null
}

make_iso() { # make_iso <directory> <output .iso> <volume name>
	local tool output
	if command -v hdiutil >/dev/null; then
		hdiutil makehybrid -quiet -iso -joliet -default-volume-name "$3" -o "$2" "$1"
		return
	fi
	for tool in "xorriso -as mkisofs" mkisofs genisoimage; do
		command -v "${tool%% *}" >/dev/null || continue
		# Only show the tool's chatter when it fails.
		# shellcheck disable=SC2086 # "xorriso -as mkisofs" is two words
		output=$($tool -J -R -V "$3" -o "$2" "$1" 2>&1) || die "$output"
		return
	done
	die "need hdiutil, xorriso, mkisofs or genisoimage to make an ISO"
}

# download_iso fetches the newest Windows 11 Arm64 ISO (English) through the
# API behind Microsoft's download page, as Mido and quickget do. Microsoft
# may refuse automated requests; the caller then asks for AMBI_WINDOWS_ISO.
download_iso() {
	local out=$1
	local page=https://www.microsoft.com/en-us/software-download/windows11arm64
	local api=https://www.microsoft.com/software-download-connector/api
	local profile=606624d44113
	local agent="Mozilla/5.0 (X11; Linux x86_64; rv:100.0) Gecko/20100101 Firefox/100.0"
	local session edition sku links url
	session=$(uuidgen 2>/dev/null || cat /proc/sys/kernel/random/uuid)
	session=$(echo "$session" | tr '[:upper:]' '[:lower:]')
	edition=$(curl -fsS --proto =https --user-agent "$agent" --header "Accept:" "$page" |
		grep -Eo '<option value="[0-9]+">Windows' | head -n 1 | tr -cd '0-9') || true
	[[ $edition ]] || {
		log "no product edition on $page"
		return 1
	}
	curl -fsS --proto =https -o /dev/null --user-agent "$agent" --header "Accept:" \
		"https://vlscppe.microsoft.com/tags?org_id=y6jn8c31&session_id=$session" || return 1
	sku=$(curl -fsS --proto =https --user-agent "$agent" \
		"$api/getskuinformationbyproductedition?profile=$profile&ProductEditionId=$edition&SKU=undefined&friendlyFileName=undefined&Locale=en-US&sessionID=$session" |
		tr '{' '\n' | grep -E '"Language": ?"English"' | grep -Eo '"Id": ?"?[0-9]+' | head -n 1 | tr -cd '0-9') || true
	[[ $sku ]] || {
		log "no English SKU for product edition $edition"
		return 1
	}
	links=$(curl -fsS --proto =https --user-agent "$agent" --referer "$page" \
		"$api/GetProductDownloadLinksBySku?profile=$profile&productEditionId=undefined&SKU=$sku&friendlyFileName=undefined&Locale=en-US&sessionID=$session") || return 1
	url=$(echo "$links" | sed -e 's/\\u0026/\&/g' -e 's#\\/#/#g' | grep -Eo '"Uri": ?"https://[^"]+' | sed 's/^"Uri": *"//' |
		{ grep -i arm64 || true; } | head -n 1)
	[[ $url ]] || {
		log "Microsoft gave no download link: ${links:0:300}"
		return 1
	}
	log "downloading ${url%%\?*}"
	curl -fL --proto =https --retry 3 -C - -o "$out.part" "$url" || return 1
	mv "$out.part" "$out"
}

# can_show tells whether QEMU can open a window on this host.
can_show() { [[ $(uname -s) == Darwin || -n ${DISPLAY:-}${WAYLAND_DISPLAY:-} ]]; }

# stop_qemu asks QEMU to quit and kills it when it does not.
stop_qemu() {
	local i
	echo quit >&3 2>/dev/null || true
	for ((i = 0; i < 10; i++)); do
		kill -0 "$qemu_pid" 2>/dev/null || return 0
		sleep 1
	done
	kill "$qemu_pid" 2>/dev/null || true
}

# power_down presses the guest's power button and waits up to a minute for
# Windows to shut down, which writes out what it has cached for the disks.
power_down() {
	local i
	log "pressing the power button so that Windows writes out its files"
	echo system_powerdown >&3 2>/dev/null || true
	for ((i = 0; i < 30; i++)); do
		kill -0 "$qemu_pid" 2>/dev/null || return 0
		if grep -q 'paused (shutdown)' "$work/qemu.log"; then return 0; fi
		echo "info status" >&3 2>/dev/null || true
		sleep 2
	done
}

# run_vm boots the VM and waits until the guest powers off. Arguments:
# timeout in seconds (0 for none), system disk, UEFI variables, the drive ID
# of an install disc whose "Press any key to boot from CD" prompt needs
# Enter ('' for none), 1 to show the guest screen in a window, extra QEMU
# arguments. Returns 0 when the guest powered off, 124 on timeout, 125 when
# QEMU quit before that (its window was closed), or QEMU's status when it
# failed.
run_vm() {
	local timeout=$1 disk=$2 vars=$3 cd=$4 display=none
	if (($5)); then display=default; fi
	shift 5
	local monitor=$work/monitor
	rm -f "$monitor"
	mkfifo "$monitor"
	# Emptied here, not by QEMU's redirection in the background: the loop
	# below must not see the previous run's power-off.
	: >"$work/qemu.log"
	# The guest's power-off only pauses QEMU, which the loop below sees in
	# "info status"; closing the window, quit and signals end QEMU instead.
	qemu-system-aarch64 -name ambi-windows -nodefaults -nic none \
		-machine "$machine" -accel "$accel" -cpu "$cpu" -smp "$cpus" -m "$memory" \
		-display "$display" -monitor stdio -action shutdown=pause \
		-drive "if=pflash,format=raw,unit=0,readonly=on,file=$firmware_code" \
		-drive "if=pflash,format=raw,unit=1,file=$vars" \
		-device ramfb -device qemu-xhci,id=xhci \
		-device usb-kbd,bus=xhci.0 -device usb-tablet,bus=xhci.0 \
		-drive "if=none,id=system,format=qcow2,discard=unmap,file=$disk" \
		-device nvme,drive=system,serial=ambi,bootindex=0 \
		"$@" <"$monitor" >"$work/qemu.log" 2>&1 &
	qemu_pid=$!
	# The monitor reads commands from the FIFO; a write after QEMU exits
	# must fail quietly instead of killing the script.
	trap '' PIPE
	exec 3>"$monitor"
	local start=$SECONDS elapsed status='' exited=0 next_shot=0 next_poll=0 cd_read
	while kill -0 "$qemu_pid" 2>/dev/null; do
		elapsed=$((SECONDS - start))
		# Enter is pressed until the boot manager has read 64 MiB of the disc:
		# it is past the prompt and loading Windows PE. A later Enter would
		# press Setup's Cancel button and leave Setup waiting in the "quit?"
		# dialog.
		if [[ $cd ]]; then
			cd_read=$({ grep -Eo "$cd: rd_bytes=[0-9]+" "$work/qemu.log" || true; } | tail -n 1)
			cd_read=${cd_read##*=}
			if ((elapsed >= 60 || ${cd_read:-0} >= 64 << 20)); then
				cd=
			else
				echo "sendkey ret" >&3 2>/dev/null || true
				echo "info blockstats" >&3 2>/dev/null || true
			fi
		fi
		if grep -q 'paused (shutdown)' "$work/qemu.log"; then
			stop_qemu
			status=0
			break
		fi
		if ((elapsed >= next_poll)); then
			echo "info status" >&3 2>/dev/null || true
			next_poll=$((elapsed + 5))
		fi
		if ((elapsed >= next_shot)); then
			echo "screendump $dir/screen.png -f png" >&3 2>/dev/null || true
			next_shot=$((next_shot + 30))
			if ((elapsed > 0 && elapsed % 300 < 30)); then log "  $((elapsed / 60)) min"; fi
		fi
		if ((timeout && elapsed >= timeout)); then
			log "timed out after $(duration "$elapsed"); the guest screen is in $dir/screen.png"
			echo "screendump $dir/screen.png -f png" >&3 2>/dev/null || true
			sleep 2
			power_down
			stop_qemu
			status=124
			break
		fi
		sleep 1
	done
	wait "$qemu_pid" 2>/dev/null || exited=$?
	if [[ -z $status ]]; then
		status=125
		if ((exited != 0)); then status=$exited; fi
	fi
	qemu_pid=
	exec 3>&-
	trap - PIPE
	if ((status != 0 && status != 124 && status != 125)); then
		log "QEMU failed ($status):"
		grep -Ev '^\(qemu\)|^QEMU .* monitor|^VM status| rd_bytes=' "$work/qemu.log" >&2 || true
	fi
	return "$status"
}

install_base() {
	if unattended; then
		log "the Windows base image $base is missing; run scripts/windows/vm-test.sh once by hand to install it"
		exit 2
	fi
	local iso=${iso_env:-$dir/windows11-arm64.iso} free
	free=$(df -Pk "$dir" | awk 'NR == 2 { print int($4 / 1048576) }')
	if ((free < 30)); then log "warning: $free GB free in $dir; the install needs about 30 GB"; fi
	if [[ ! -f $iso ]]; then
		[[ -z $iso_env ]] || die "AMBI_WINDOWS_ISO=$iso does not exist"
		[[ $locale == en-US ]] || die "only the en-US ISO is downloaded; set AMBI_WINDOWS_ISO for $locale"
		log "fetching the Windows 11 Arm64 ISO from Microsoft"
		download_iso "$iso" || die "the automated download failed; download the Arm64 ISO from
  https://www.microsoft.com/software-download/windows11arm64
and run again with AMBI_WINDOWS_ISO=/path/to/the.iso (and AMBI_WINDOWS_LOCALE if not en-US)"
	fi

	local answers=$work/answers
	mkdir -p "$answers/ambi"
	sed "s/@LOCALE@/$locale/g" "$here/autounattend.xml" >"$answers/autounattend.xml"
	crlf "$here/vm-setup.cmd" "$answers/ambi/vm-setup.cmd"
	crlf "$here/vm-agent.cmd" "$answers/ambi/vm-agent.cmd"
	make_iso "$answers" "$work/answers.iso" AMBISETUP

	cp "$firmware_vars" "$base_vars.partial"
	qemu-img create -q -f qcow2 "$base.partial" 64G
	local show=0 timeout status=0
	if [[ ${AMBI_VM_DISPLAY:-} != 0 ]] && can_show; then show=1; fi
	timeout=${AMBI_VM_INSTALL_TIMEOUT:-$((show ? 0 : 7200))}
	if ((show)); then
		log "installing Windows from $iso in the VM window; Setup runs by itself"
		log "  if a page waits for input, finish it in the window; closing the window aborts the install"
		log "  the VM powers off after the first logon, when the image is ready"
	else
		log "installing Windows from $iso (up to $(duration "$timeout"))"
	fi
	run_vm "$timeout" "$base.partial" "$base_vars.partial" install "$show" \
		-drive "if=none,id=install,media=cdrom,readonly=on,file=$iso" \
		-device usb-storage,bus=xhci.0,drive=install,removable=on,bootindex=1 \
		-drive "if=none,id=answers,media=cdrom,readonly=on,file=$work/answers.iso" \
		-device usb-storage,bus=xhci.0,drive=answers,removable=on || status=$?
	if ((status != 0)); then
		rm -f "$base.partial" "$base_vars.partial"
		if ((status == 125)); then
			die "the window was closed before Windows powered off; run again to start the install over"
		fi
		if ((show)); then die "the install did not finish"; fi
		die "the install did not finish; run it in a window to watch it (on a Mac, or with DISPLAY set)"
	fi
	mv "$base_vars.partial" "$base_vars"
	mv "$base.partial" "$base"
	log "base image ready: $base"
}

# stage_dep <component> <relpath> <variable> sets <variable> to a verified
# windows-amd64 library: from the worktree or the main repository, else
# installed into $work/deps from the ambi-dependencies cache or, when allowed,
# the network. It exits 2 when the library is missing in an unattended run.
stage_dep() {
	local component=$1 relpath=$2 found deps=$work/deps
	if found=$(ambi_find_third_party "$component" windows-amd64 "$relpath" "$root"); then
		printf -v "$3" '%s' "$found"
		return
	fi
	mkdir -p "$deps"
	if ! go run ./cmd/ambi-dependencies install -offline -components "$component" -target windows-amd64 -dir "$deps" >&2; then
		if unattended; then
			log "$component (windows-amd64) is not in the worktree, the main repository or the offline cache; run once: go run ./cmd/ambi-dependencies download -target windows-amd64 -components $component"
			exit 2
		fi
		go run ./cmd/ambi-dependencies install -components "$component" -target windows-amd64 -dir "$deps" >&2 ||
			die "could not install $component for windows-amd64"
	fi
	found=$(ambi_verify_third_party "$component" windows-amd64 "$relpath" "$deps" "$root") ||
		die "$component for windows-amd64 failed verification"
	printf -v "$3" '%s' "$found"
}

# build_job puts the test binaries, the module's files and run.cmd into
# $work/job/ambi-job.
wait_build_batch() {
	local pids_name=$1 logs_name=$2 fail_msg=$3
	local -a _pids _logs
	eval "_pids=(\"\${${pids_name}[@]+\"\${${pids_name}[@]}\"}\")"
	eval "_logs=(\"\${${logs_name}[@]+\"\${${logs_name}[@]}\"}\")"
	local k rc fail=0
	for k in "${!_pids[@]}"; do
		rc=0
		wait "${_pids[$k]}" || rc=$?
		if ((rc != 0)); then
			fail=1
			if [[ -f ${_logs[$k]} ]]; then
				cat "${_logs[$k]}" >&2
			fi
		fi
	done
	eval "${pids_name}=()"
	eval "${logs_name}=()"
	_vm_bg_pids=()
	((fail == 0)) || die "$fail_msg"
}

build_parallel_limit() {
	local ncpu
	ncpu=$(sysctl -n hw.ncpu 2>/dev/null || nproc 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null || echo 4)
	[[ $ncpu =~ ^[1-9][0-9]*$ ]] || ncpu=4
	if ((ncpu > 4)); then ncpu=4; fi
	echo "$ncpu"
}

# merge_go_tags <inherited> <variant_tag> inherits only ambi_metal_native and
# ambi_d3d11_native from <inherited>, appends <variant_tag> if non-empty,
# deduplicates in order, and prints a comma-separated tag list (or empty).
merge_go_tags() {
	local inherited=${1:-} variant_tag=${2:-}
	local normalized tok kept="" out="" vnorm vtok
	normalized=$(printf '%s' "$inherited" | tr ',\t\r\n' '    ')
	for tok in $normalized; do
		case "$tok" in
		ambi_metal_native | ambi_d3d11_native)
			case ",$kept," in
			*,"$tok",*) ;;
			*)
				kept="${kept:+$kept,}$tok"
				out="${out:+$out,}$tok"
				;;
			esac
			;;
		esac
	done
	if [[ -n $variant_tag ]]; then
		vnorm=$(printf '%s' "$variant_tag" | tr ',\t\r\n' '    ')
		for vtok in $vnorm; do
			case ",$kept," in
			*,"$vtok",*) ;;
			*)
				kept="${kept:+$kept,}$vtok"
				out="${out:+$out,}$vtok"
				;;
			esac
		done
	fi
	printf '%s\n' "$out"
}

# pkg_pattern_matches_e2e reports whether a Go package pattern matches the e2e
# package under Go's search.CleanPatterns + search.MatchPattern semantics.
pkg_pattern_matches_e2e() {
	AMBI_PKG_PAT=$1 AMBI_PKG_MOD=$2 AMBI_PKG_PWD=$(pwd) AMBI_PKG_RPWD=$(pwd -P) awk '
	function clean_path(p, is_abs,    n, raw, i, seg, depth, parts, out) {
		n = split(p, raw, "/")
		depth = 0
		for (i = 1; i <= n; i++) {
			seg = raw[i]
			if (seg == "" || seg == ".") continue
			if (seg == "..") {
				if (depth > 0 && parts[depth] != "..") {
					depth--
				} else if (!is_abs) {
					parts[++depth] = ".."
				}
				continue
			}
			parts[++depth] = seg
		}
		if (depth == 0) return is_abs ? "/" : "."
		out = parts[1]
		for (i = 2; i <= depth; i++) out = out "/" parts[i]
		return is_abs ? "/" out : out
	}
	function pattern_to_re(norm,    trailing, re, len, i, c) {
		trailing = 0
		if (length(norm) >= 4 && substr(norm, length(norm) - 3) == "/...") {
			trailing = 1
			norm = substr(norm, 1, length(norm) - 4)
		}
		re = ""
		len = length(norm)
		for (i = 1; i <= len; ) {
			if (substr(norm, i, 3) == "...") {
				re = re ".*"
				i += 3
				continue
			}
			c = substr(norm, i, 1)
			if (index("\\^$.*+?()[]{}|", c) > 0) re = re "\\" c
			else re = re c
			i++
		}
		if (trailing) re = re "(/.*)?"
		return "^" re "$"
	}
	BEGIN {
		pat = ENVIRON["AMBI_PKG_PAT"]
		mod = ENVIRON["AMBI_PKG_MOD"]
		if (pat == "") exit 1
		is_abs = (substr(pat, 1, 1) == "/")
		if (!is_abs) {
			gsub(/\\/, "/", pat)
			if (substr(pat, 1, 1) == "/") is_abs = 1
		}
		is_local = (!is_abs && (pat == "." || pat == ".." || substr(pat, 1, 2) == "./" || substr(pat, 1, 3) == "../"))
		clean = clean_path(pat, is_abs)
		if (!is_abs && !is_local && (clean == "all" || clean == "work")) exit 0
		if (is_abs || is_local) {
			roots[1] = clean_path(ENVIRON["AMBI_PKG_PWD"], 1)
			roots[2] = clean_path(ENVIRON["AMBI_PKG_RPWD"], 1)
			for (r = 1; r <= 2; r++) {
				root = roots[r]
				if (root == "" || root == "/") continue
				if (is_local) {
					abs_pat = (clean == ".") ? root : clean_path(root "/" clean, 1)
				} else {
					abs_pat = clean
				}
				re = pattern_to_re(abs_pat)
				if ((root "/e2e") ~ re) exit 0
			}
			exit 1
		}
		re = pattern_to_re(clean)
		if ("e2e" ~ re) exit 0
		if (mod != "" && (mod "/e2e") ~ re) exit 0
		if ("github.com/linuxsong/ambi/e2e" ~ re) exit 0
		exit 1
	}'
}

build_job() {
	local job=$work/job/ambi-job list path pkgdir rel exe f module files app base idx
	local webview_dir=third_party/webview2/windows-amd64 accesskit_dir=third_party/accesskit/windows-amd64
	local dll= webview_dll= accesskit_dll= wgpu_src= accesskit_src= webview_src=
	local require_e2e=0 pkg_arg
	module=$(go list -m 2>/dev/null || awk '/^module[[:space:]]+/ {print $2; exit}' go.mod 2>/dev/null || echo "github.com/linuxsong/ambi")
	for pkg_arg in "$@"; do
		if pkg_pattern_matches_e2e "$pkg_arg" "$module"; then
			require_e2e=1
		fi
	done
	if ((require_e2e)); then
		[[ -d e2e && -f e2e/hello_window_test.go && -f e2e/idle_window_test.go ]] ||
			die "missing required e2e suite (e2e/, e2e/hello_window_test.go, e2e/idle_window_test.go)"
	fi
	list=$(GOOS=windows GOARCH="$vm_arch" go list ${go_tags[@]+"${go_tags[@]}"} -f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}	{{.Dir}}{{end}}' "$@" | sed '/^$/d')
	[[ $list ]] || die "no test files in $*"
	local has_e2e=0 list_pkgs
	list_pkgs=$(cut -f1 <<<"$list")
	if grep -Fqx -- "$module/e2e" <<<"$list_pkgs"; then
		has_e2e=1
	fi
	if ((has_e2e)); then
		[[ -d e2e && -f e2e/hello_window_test.go && -f e2e/idle_window_test.go ]] ||
			die "missing required e2e suite (e2e/, e2e/hello_window_test.go, e2e/idle_window_test.go)"
	fi
	if ((require_e2e)); then
		((has_e2e == 1)) || die "e2e package missing from target list $*"
	fi
	if ((has_e2e)); then
		[[ $vm_arch == amd64 ]] || die "AMBI_VM_ARCH=$vm_arch does not support e2e (requires x64 native DLLs)"
		if [[ -d e2e/testdata/packaged ]]; then
			[[ $vm_accesskit == 1 ]] || die "AMBI_VM_ACCESSKIT=0 does not support e2e (packaged fixture currently requires accesskit.dll)"
		fi
		[[ $vm_wgpu == 1 ]] || die "AMBI_VM_WGPU=0 does not support e2e (packaged fixture currently requires wgpu_native.dll)"
	fi
	if [[ $vm_wgpu == 0 ]] && grep -q "^$module/internal/gpu/wgpunative	" <<<"$list"; then
		die "AMBI_VM_WGPU=0 does not support internal/gpu/wgpunative (requires wgpu_native.dll); run ./internal/gpu ./internal/gpu/d3d11native instead"
	fi
	if [[ $vm_wgpu == 0 ]] && grep -q "^$module/internal/swrender	" <<<"$list"; then
		die "AMBI_VM_WGPU=0 does not support internal/swrender (requires wgpu_native.dll)"
	fi
	if [[ $vm_arch == amd64 ]]; then
		if [[ $vm_wgpu == 1 ]]; then
			stage_dep wgpu wgpu/windows-amd64/wgpu_native.dll dll
			wgpu_src=${dll%/*}
			mkdir -p "$job/src/third_party/wgpu/windows-amd64"
		fi
		stage_dep webview2 webview2/windows-amd64/WebView2Loader.dll webview_dll
		webview_src=${webview_dll%/*}
		mkdir -p "$job/bin" "$job/src/$webview_dir"
		if [[ $vm_accesskit == 1 ]]; then
			stage_dep accesskit accesskit/windows-amd64/accesskit.dll accesskit_dll
			accesskit_src=${accesskit_dll%/*}
			mkdir -p "$job/src/$accesskit_dir"
		fi
	else
		mkdir -p "$job/bin" "$job/src"
	fi
	# Tests read their sources and testdata (also a parent's) relative to the
	# package directory. docs/ is left out: FAT may not keep its file names.
	git ls-files -z -co --exclude-standard -- . ':(exclude)docs' |
		while IFS= read -r -d '' f; do
			if [[ -f $f ]]; then
				printf '%s\0' "$f"
			fi
		done >"$work/src-files"
	if [[ -s $work/src-files ]]; then
		COPYFILE_DISABLE=1 tar --no-xattrs --no-recursion --null -h -cf - -T "$work/src-files" | tar -xf - -C "$job/src"
	fi
	if [[ $vm_arch == amd64 ]]; then
		if [[ $vm_wgpu == 1 ]]; then
			cp "$dll" "$job/src/third_party/wgpu/windows-amd64/"
		fi
		cp "$webview_dll" "$job/src/$webview_dir/"
		if [[ $vm_accesskit == 1 ]]; then
			cp "$accesskit_dll" "$job/src/$accesskit_dir/"
			cp "$accesskit_src/VERSION" "$job/src/$accesskit_dir/"
			cp "$accesskit_src/VERSION" "$job/src/$accesskit_dir/accesskit.dll.VERSION"
			cp "$accesskit_dll" "$job/bin/accesskit.dll"
			cp "$accesskit_src/VERSION" "$job/bin/accesskit.dll.VERSION"
		else
			rm -rf "$job/src/$accesskit_dir" "$job/bin/accesskit.dll" "$job/bin/accesskit.dll.VERSION"
		fi
	fi
	if [[ $vm_wgpu == 0 ]]; then
		rm -rf "$job/src/third_party/wgpu" "$job/bin/wgpu_native.dll"
	fi
	# chcp 65001: cmd writes its own output (ver, its errors) in UTF-8 like
	# the tests, not in the OEM code page of the guest's locale (GBK on a
	# Chinese Windows).
	printf '@echo off\r\nsetlocal\r\nchcp 65001 >nul\r\nset rc=0\r\nver\r\necho PROCESSOR_ARCHITECTURE=%%PROCESSOR_ARCHITECTURE%%\r\necho AMBI_VM_ARCH=%s\r\necho AMBI_VM_ACCESSKIT=%s\r\necho AMBI_VM_WGPU=%s\r\n' "$vm_arch" "$vm_accesskit" "$vm_wgpu" >"$job/run.cmd"
	# The job runs from a copy on the guest's system disk (D930); the job
	# disk only brings the job in and takes result.log and exit-code.txt out.
	printf 'set "work=%%SystemDrive%%\\ambi-job"\r\n' >>"$job/run.cmd"
	# The agent runs in the auto-logon session, on the interactive desktop:
	# the tests that open real windows and send them input run too.
	printf 'set AMBI_GUI_TESTS=1\r\nset AMBI_GPU_ERROR_DIALOG=0\r\nset "AMBI_VM_SCREENSHOTS=%%~dp0screenshots"\r\nset "AMBI_VM_ARTIFACTS=%%~dp0artifacts"\r\nif not exist "%%AMBI_VM_ARTIFACTS%%" mkdir "%%AMBI_VM_ARTIFACTS%%"\r\n' >>"$job/run.cmd"
	if [[ $vm_arch == amd64 ]]; then
		printf 'set AMBI_REQUIRE_GPU=1\r\n' >>"$job/run.cmd"
	fi
	if [[ $vm_accesskit == 0 ]]; then
		printf 'set AMBI_VM_ACCESSKIT=0\r\nset AMBI_ACCESSKIT=\r\nset AMBI_ACCESSKIT_LIB=\r\nset AMBI_WIN32_UIA=1\r\n' >>"$job/run.cmd"
	elif [[ $vm_accesskit_explicit == 1 ]]; then
		printf 'set AMBI_VM_ACCESSKIT=1\r\nset AMBI_ACCESSKIT=1\r\nset AMBI_WIN32_UIA=\r\n' >>"$job/run.cmd"
	fi
	if [[ $vm_wgpu == 0 ]]; then
		printf 'set AMBI_VM_WGPU=0\r\nset AMBI_WGPU_LIB=\r\nset AMBI_GPU_TEST_BACKEND=native\r\n' >>"$job/run.cmd"
	elif [[ $vm_wgpu_explicit == 1 ]]; then
		printf 'set AMBI_VM_WGPU=1\r\nset AMBI_GPU_TEST_BACKEND=wgpu\r\n' >>"$job/run.cmd"
	fi
	# Keep the probe credentials in sync with vm-setup.cmd. Leave them
	# unset on older images that lack the standard local account.
	printf 'set AMBI_AGENT_PROBE_USER=\r\nset AMBI_AGENT_PROBE_PASSWORD=\r\nnet user ambi-probe >nul 2>&1\r\nif not errorlevel 1 (\r\n  set AMBI_AGENT_PROBE_USER=ambi-probe\r\n  set AMBI_AGENT_PROBE_PASSWORD=SocketVM-2026\r\n)\r\n' >>"$job/run.cmd"
	# e2e starts example applications, which the guest cannot build: the
	# ones its Windows test files start are prebuilt into bin/e2e.
	if ((has_e2e)); then
		mkdir -p "$job/bin/e2e"
		if [[ -d e2e/testdata/packaged ]]; then
			# The guest has no Go or network. Give it the distributable zip
			# itself so TestWindowsPackagedApp runs the extracted application.
			[[ -f $wgpu_src/LICENSE.MIT && -f $wgpu_src/LICENSE.APACHE ]] ||
				die "missing wgpu license files in $wgpu_src"
			[[ -f $webview_src/LICENSE.txt && -f $webview_src/NOTICE.txt ]] ||
				die "missing WebView2 license files in $webview_src"
			[[ -f $accesskit_src/LICENSE-MIT && -f $accesskit_src/LICENSE-APACHE && -f $accesskit_src/LICENSE.chromium ]] ||
				die "missing AccessKit license files in $accesskit_src"
			log "packaging the Windows app for e2e"
			go run ./cmd/ambi-bundle -target windows/amd64 -exe packaged -name "Packaged fixture" \
				-version 1.2.3 -wgpu "$dll" -accesskit "$accesskit_dll" -webview2 "$webview_dll" -icon e2e/testdata/packaged/icon.png -o "$job/bin/e2e" ./e2e/testdata/packaged
		fi
		if [[ $vm_accesskit == 1 && -n $accesskit_dll ]]; then
			cp "$accesskit_dll" "$job/bin/e2e/accesskit.dll"
			cp "$accesskit_src/VERSION" "$job/bin/e2e/accesskit.dll.VERSION"
		fi
		files=$(GOOS=windows GOARCH="$vm_arch" go list ${go_tags[@]+"${go_tags[@]}"} -f '{{join .TestGoFiles " "}}{{if .XTestGoFiles}} {{join .XTestGoFiles " "}}{{end}}' ./e2e)
		local max_build_jobs e2e_pids=() e2e_logs=() e2e_log_dir="$work/e2e-build"
		local e2e_seq=0 variant_name variant_pattern variant_tag merged_tags e2e_apps e2e_log
		max_build_jobs=$(build_parallel_limit)
		mkdir -p "$e2e_log_dir"
		if [[ -n ${files// /} ]]; then
			for variant_name in default dev metrics; do
				case "$variant_name" in
				default)
					variant_pattern='(^|[^A-Za-z0-9_])build\(t, "[^"]+"'
					variant_tag=
					;;
				dev)
					variant_pattern='(^|[^A-Za-z0-9_])buildDev\(t, "[^"]+"'
					variant_tag=ambi_dev
					;;
				metrics)
					[[ -f e2e/idle_window_test.go ]] || die "missing required e2e/idle_window_test.go for metrics scan"
					variant_pattern='(^|[^A-Za-z0-9_])buildMetrics\(t, "[^"]+"'
					variant_tag=ambi_metrics
					;;
				esac
				# shellcheck disable=SC2086 # file names without spaces
				e2e_apps=$(cd e2e && { grep -ho -E "$variant_pattern" $files || true; } | sed -E 's/.*"(.*)"/\1/' | sort -u)
				if [[ $variant_name == metrics ]] && ! grep -qx 'e2e/testdata/idleprobe' <<<"$e2e_apps"; then
					die "e2e metrics helper scan missing required e2e/testdata/idleprobe"
				fi
				merged_tags=$(merge_go_tags "${AMBI_VM_GO_TAGS:-}" "$variant_tag")
				for app in $e2e_apps; do
					if ((${#e2e_pids[@]} >= max_build_jobs)); then
						wait_build_batch e2e_pids e2e_logs "building e2e helper failed"
					fi
					log "building $app ($variant_name) for e2e"
					e2e_seq=$((e2e_seq + 1))
					e2e_log="$e2e_log_dir/${variant_name}-$e2e_seq.log"
					GOOS=windows GOARCH="$vm_arch" go build -tags "$merged_tags" -o "$job/bin/e2e/${app//\//_}.${variant_name}.exe" "./$app" >"$e2e_log" 2>&1 &
					e2e_pids[${#e2e_pids[@]}]=$!
					_vm_bg_pids[${#_vm_bg_pids[@]}]=$!
					e2e_logs[${#e2e_logs[@]}]=$e2e_log
				done
			done
		fi
		if ((${#e2e_pids[@]} > 0)); then
			wait_build_batch e2e_pids e2e_logs "building e2e helper failed"
		fi
		printf 'set "AMBI_E2E_BIN=%%work%%\\bin\\e2e"\r\n' >>"$job/run.cmd"
		# The VM desktop is controlled, so an idle-check attention is a failure.
		printf 'set AMBI_E2E_STRICT_IDLE=1\r\n' >>"$job/run.cmd"
		if [[ ${AMBI_E2E_IDLE_ALLOC_STACKS:-0} == 1 ]]; then
			printf 'set AMBI_E2E_IDLE_ALLOC_STACKS=1\r\n' >>"$job/run.cmd"
		fi
		# The load tests (D1170) run only when asked for; their phase files
		# and profile sessions come back with the test artifacts.
		if [[ ${AMBI_LOAD_TESTS:-0} == 1 ]]; then
			printf 'set AMBI_LOAD_TESTS=1\r\nset "AMBI_LOAD_OUT=%%~dp0artifacts\\loads"\r\n' >>"$job/run.cmd"
			if [[ ${AMBI_LOAD_DURATION:-} ]]; then
				printf 'set AMBI_LOAD_DURATION=%s\r\n' "$AMBI_LOAD_DURATION" >>"$job/run.cmd"
			fi
			if [[ ${AMBI_LOAD_STARTUPS:-} ]]; then
				printf 'set AMBI_LOAD_STARTUPS=%s\r\n' "$AMBI_LOAD_STARTUPS" >>"$job/run.cmd"
			fi
		fi
	fi
	for f in bin src; do
		printf 'xcopy "%%~dp0%s" "%%work%%\\%s" /e /i /q /y >nul\r\nif %%errorlevel%% neq 0 (echo vm-test: copying %s to %%work%% failed & exit /b 1)\r\n' \
			"$f" "$f" "$f" >>"$job/run.cmd"
	done
	# The console of the agent's cmd.exe comes to the front whenever a test
	# window closes or loses the foreground, and could cover the next one
	# (D3404): the watcher minimizes it and logs every change of the
	# foreground window to foreground.log, which comes back as
	# last-foreground.log.
	cp "$here/vm-foreground.ps1" "$job/vm-foreground.ps1"
	printf 'start "" /b powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -File "%%~dp0vm-foreground.ps1" -Log "%%~dp0foreground.log" -Stop "%%~dp0foreground.stop" >nul 2>&1\r\n' >>"$job/run.cmd"
	if [[ $vm_arch == amd64 ]]; then
		if [[ $vm_accesskit == 1 ]]; then
			printf 'if not exist "%%work%%\\src\\third_party\\accesskit\\windows-amd64\\accesskit.dll" (echo vm-test: missing accesskit.dll in guest workspace & exit /b 1)\r\n' >>"$job/run.cmd"
			printf 'if not exist "%%work%%\\src\\third_party\\accesskit\\windows-amd64\\accesskit.dll.VERSION" (echo vm-test: missing accesskit.dll.VERSION in guest workspace & exit /b 1)\r\n' >>"$job/run.cmd"
			printf 'set /p AKVER=<"%%work%%\\src\\third_party\\accesskit\\windows-amd64\\accesskit.dll.VERSION"\r\necho ACCESSKIT_VERSION=%%AKVER%%\r\n' >>"$job/run.cmd"
		else
			printf 'if exist "%%work%%\\bin\\accesskit.dll" (echo vm-test: unexpected accesskit.dll in guest bin & exit /b 1)\r\n' >>"$job/run.cmd"
			printf 'if exist "%%work%%\\src\\third_party\\accesskit\\windows-amd64\\accesskit.dll" (echo vm-test: unexpected accesskit.dll in guest workspace & exit /b 1)\r\n' >>"$job/run.cmd"
			printf 'echo ACCESSKIT_ABSENT=1\r\n' >>"$job/run.cmd"
		fi
	fi
	if [[ $vm_wgpu == 0 ]]; then
		printf 'if exist "%%work%%\\bin\\wgpu_native.dll" (echo vm-test: unexpected wgpu_native.dll in guest bin & exit /b 1)\r\n' >>"$job/run.cmd"
		printf 'if exist "%%work%%\\src\\third_party\\wgpu\\windows-amd64\\wgpu_native.dll" (echo vm-test: unexpected wgpu_native.dll in guest workspace & exit /b 1)\r\n' >>"$job/run.cmd"
		printf 'if exist "%%work%%\\src\\third_party\\wgpu\\windows-arm64\\wgpu_native.dll" (echo vm-test: unexpected wgpu_native.dll in guest workspace & exit /b 1)\r\n' >>"$job/run.cmd"
		printf 'echo WGPU_ABSENT=1\r\n' >>"$job/run.cmd"
	fi
	# Group packages into basename-unique batches and compile batches in parallel
	# while preserving `-c ${go_tags[@]}` argument order and original run.cmd ordering.
	local batch_root="$work/test-batches"
	local batch_map="$batch_root/map.tsv"
	local batch_pids=() batch_logs=() max_test_jobs
	max_test_jobs=$(build_parallel_limit)
	mkdir -p "$batch_root"
	awk -F'\t' -v prefix="$batch_root/batch." '
		NF < 2 || $1 == "" { next }
		{
			imp = $1
			n = split(imp, parts, "/")
			base = parts[n]
			if (base ~ /^v([2-9][0-9]*|1[0-9]+)$/ && n > 1) {
				base = parts[n - 1]
			}
			key = tolower(base)
			idx = ++seen[key]
			print idx "\t" imp "\t" $2 "\t" base
			print imp > (prefix idx)
		}
	' <<<"$list" >"$batch_map"
	local bf bdir b_log batch_pkgs=()
	for bf in "$batch_root"/batch.*; do
		[[ -e $bf ]] || continue
		idx=${bf##*.}
		bdir="$batch_root/out.$idx"
		b_log="$batch_root/log.$idx"
		batch_pkgs=()
		while IFS= read -r path; do
			[[ -n $path ]] && batch_pkgs[${#batch_pkgs[@]}]=$path
		done <"$bf"
		if ((${#batch_pkgs[@]} == 0)); then
			continue
		fi
		mkdir -p "$bdir"
		if ((${#batch_pids[@]} >= max_test_jobs)); then
			wait_build_batch batch_pids batch_logs "building Windows test batch failed"
		fi
		log "building batch $idx (${#batch_pkgs[@]} package(s))"
		GOOS=windows GOARCH="$vm_arch" go test -c ${go_build_flags[@]+"${go_build_flags[@]}"} ${go_tags[@]+"${go_tags[@]}"} -o "$bdir/" "${batch_pkgs[@]}" >"$b_log" 2>&1 &
		batch_pids[${#batch_pids[@]}]=$!
		_vm_bg_pids[${#_vm_bg_pids[@]}]=$!
		batch_logs[${#batch_logs[@]}]=$b_log
	done
	if ((${#batch_pids[@]} > 0)); then
		wait_build_batch batch_pids batch_logs "building Windows test batch failed"
	fi
	while IFS=$'\t' read -r idx path pkgdir base; do
		[[ -n $path ]] || continue
		rel=${pkgdir#"$root"}
		rel=${rel#/}
		exe=$(echo "${rel:-root}" | tr '/' '_').test.exe
		local built_bin="$batch_root/out.$idx/${base}.test.exe"
		[[ -f $built_bin ]] || die "missing compiled test binary for $path: $built_bin"
		mv "$built_bin" "$job/bin/$exe"
		# errorlevel 1 is false for the negative NTSTATUS codes of a crash.
		# The start time matches the package to the times in foreground.log.
		local test_args=${AMBI_VM_TEST_ARGS:-}
		if [[ $test_args != *-test.skip* && $test_args != *-skip* ]]; then
			local auto_skip=
			if [[ $vm_accesskit == 0 && $rel == internal/platform/win32 ]]; then
				auto_skip='^(TestWin32AccessKitUIA3Subprocess|TestWin32UIAStage4AABDiff)$|^TestAccessibilityFlushTriStateAndQueryReschedule/real-accesskit-dll$'
			fi
			if [[ $vm_wgpu == 0 ]]; then
				local wgpu_skip=
				case "$rel" in
				internal/gpu)
					wgpu_skip='^(TestNativeDeviceLossProbe|TestConfigureAfterDeviceLoss|TestPresentAfterDeviceLoss|TestNativeAbandonedContextCloseAndRecreate|TestPresentAfterValidationError|TestSurfaceCurrentTextureDeviceLostBeforeNativeAcquire|TestReadbackDeterministicStressWGPU|TestSurfaceWin32|TestSurfaceWin32NilWindow|TestD3D11QuadOffscreenAndParityAgainstWGPU|TestD3D11MatchesWGPUOffscreenPixels|TestD3D11GradMaskAndCPUParity|TestD3D11AtlasGrowthEvictionAndMatchesWGPU|TestD3D11MultiSlotSceneParity)$|^TestGPUTiledImagePixelEquivalence$/^wgpunative_device_limit_matches_default_8192$|^TestOpenTestDeviceBackendSelection$/^wgpu_returns_surface_device$'
					;;
				internal/platform/win32)
					wgpu_skip='^(TestWin32TrayPanel|TestGUIWebViewGeometryAndSnapshot|TestGUIWebViewFrameObservation)$'
					;;
				esac
				if [[ -n $wgpu_skip ]]; then
					auto_skip="${auto_skip:+$auto_skip|}$wgpu_skip"
				fi
			fi
			if [[ -n $auto_skip ]]; then
				test_args="${test_args:+$test_args }\"-test.skip=$auto_skip\""
			fi
		fi
		printf 'echo.\r\necho ### %s\r\necho started at %%time%%\r\ncd /d "%%work%%\\src\\%s"\r\n"%%work%%\\bin\\%s" -test.v -test.timeout=20m %s\r\nif %%errorlevel%% neq 0 set rc=1\r\n' \
			"$path" "${rel//\//\\}" "$exe" "$test_args" >>"$job/run.cmd"
	done <"$batch_map"
	# Stop the watcher and give it a moment to write its last line.
	printf 'echo.>"%%~dp0foreground.stop"\r\nping -n 2 127.0.0.1 >nul\r\nexit /b %%rc%%\r\n' >>"$job/run.cmd"
}

# make_job_disk <image> puts $work/job on a new job disk image: an MBR with
# one FAT32 partition from 1 MiB, which Windows wants on an NVMe drive.
# mtools reaches the partition as "<image>@@1M".
make_job_disk() {
	local size
	size=$(du -sk "$work/job" | awk '{ print int($1 / 1024) * 2 + 64 }')
	rm -f "$1"
	dd if=/dev/zero of="$1" bs=1048576 count=0 seek=$((size + 1)) 2>/dev/null
	write_mbr "$1" "$size"
	mformat -i "$1@@1M" -H 2048 -F -v AMBIJOB ::
	mcopy -i "$1@@1M" -s "$work/job/ambi-job" ::/
}

# copy_out <image> <name> <label> copies what the tests left in the job
# disk's ambi-job/<name> to a new directory under $dir. It copies the files
# into a directory made here, not the directory itself: given the directory,
# Homebrew's mcopy reported success without creating it (f67c150).
copy_out() {
	local out
	out=$(mktemp -d "$dir/$2.XXXXXX")
	mcopy -n -s -i "$1@@1M" "::/ambi-job/$2/*" "$out/" 2>/dev/null || true
	if [[ -n $(ls -A "$out") ]]; then
		log "$3: $out"
	else
		rmdir "$out"
	fi
}

atomic_copy() {
	local src=$1 dst=$2 tmp
	tmp=$(mktemp "$(dirname -- "$dst")/.$(basename -- "$dst").XXXXXX")
	if cp "$src" "$tmp" && mv -f "$tmp" "$dst"; then
		return 0
	fi
	rm -f "$tmp"
	return 1
}

# vm_args_has_run_filter reports whether AMBI_VM_TEST_ARGS specifies a non-empty
# -run / -test.run filter (ignoring empty values such as -test.run= or
# "-test.run=" and non-filter flags such as -test.v).
vm_args_has_run_filter() {
	AMBI_VM_ARGS_RAW=${1:-} awk 'BEGIN {
		s = ENVIRON["AMBI_VM_ARGS_RAW"]
		n = length(s)
		ntok = 0
		in_tok = 0
		tok = ""
		q = ""
		for (i = 1; i <= n; i++) {
			c = substr(s, i, 1)
			if (q != "") {
				if (c == q) {
					q = ""
				} else {
					tok = tok c
				}
				continue
			}
			if (c == "\"" || c == "\047") {
				q = c
				in_tok = 1
				continue
			}
			if (c == " " || c == "\t" || c == "\r" || c == "\n") {
				if (in_tok) {
					tokens[++ntok] = tok
					tok = ""
					in_tok = 0
				}
				continue
			}
			tok = tok c
			in_tok = 1
		}
		if (in_tok) tokens[++ntok] = tok
		has = 0
		expect = 0
		for (i = 1; i <= ntok; i++) {
			t = tokens[i]
			if (expect) {
				has = (t != "") ? 1 : 0
				expect = 0
				continue
			}
			if (t == "--") break
			if (t == "-run" || t == "--run" || t == "-test.run" || t == "--test.run") {
				expect = 1
				continue
			}
			eq = index(t, "=")
			if (eq > 0) {
				k = substr(t, 1, eq - 1)
				if (k == "-run" || k == "--run" || k == "-test.run" || k == "--test.run") {
					v = substr(t, eq + 1)
					has = (v != "") ? 1 : 0
				}
			}
		}
		if (expect) has = 0
		exit (has ? 0 : 1)
	}'
}

run_job() {
	# Parse this run's own copy: runs from other worktrees may share $dir.
	local image=$work/job.img result=$work/result.log code last
	local stamp= run_log= fg_log=
	make_job_disk "$image"

	qemu-img create -q -f qcow2 -b "$base" -F qcow2 "$work/run.qcow2"
	cp "$base_vars" "$work/vars.fd"
	log "running the tests in Windows (up to $(duration "$run_timeout"))"
	local status=0 show=0
	if [[ ${AMBI_VM_DISPLAY:-} == 1 ]]; then show=1; fi
	# The job disk is a second NVMe drive like the system disk: on USB
	# storage the run hung now and then (D931).
	run_vm "$run_timeout" "$work/run.qcow2" "$work/vars.fd" '' "$show" \
		-drive "if=none,id=job,format=raw,file=$image" \
		-device nvme,drive=job,serial=ambi-job || status=$?

	# The guest's output need not be UTF-8, and macOS tr, sed and sort stop
	# at the first invalid byte under a UTF-8 locale: handle it as bytes.
	local -x LC_ALL=C
	if mcopy -n -i "$image@@1M" ::/ambi-job/result.log "$work/result.raw" 2>/dev/null; then
		tr -d '\r' <"$work/result.raw" >"$result"
		cat "$result"
		stamp=$(date -u +%Y%m%dT%H%M%SZ)
		run_log=$(mktemp "$dir/result-$stamp.XXXXXX")
		cp "$result" "$run_log"
		atomic_copy "$result" "$dir/last-result.log"
	fi
	if mcopy -n -i "$image@@1M" ::/ambi-job/foreground.log "$work/foreground.raw" 2>/dev/null; then
		if [[ -z $stamp ]]; then stamp=$(date -u +%Y%m%dT%H%M%SZ); fi
		fg_log=$(mktemp "$dir/foreground-$stamp.XXXXXX")
		tr -d '\r' <"$work/foreground.raw" >"$fg_log"
		atomic_copy "$fg_log" "$dir/last-foreground.log"
		log "foreground window changes: $fg_log (latest: $dir/last-foreground.log)"
	fi
	copy_out "$image" screenshots "failed screenshot test images"
	copy_out "$image" artifacts "test artifacts"
	code=$(mtype -i "$image@@1M" ::/ambi-job/exit-code.txt 2>/dev/null | tr -cd '0-9') || true
	if ((status != 0)); then
		last=$({ grep '^### ' "$result" 2>/dev/null || true; } | tail -n 1)
		if [[ $last ]]; then log "the last package started: ${last#'### '}"; fi
		if [[ -n $run_log ]]; then
			die "the VM did not finish the run (log: $run_log)"
		fi
		die "the VM did not finish the run"
	fi
	if [[ -z $code ]]; then
		if [[ -n $run_log ]]; then
			die "the agent recorded no result (log: $run_log); the guest screen is in $dir/screen.png"
		fi
		die "the agent recorded no result; the guest screen is in $dir/screen.png"
	fi
	[[ -n $run_log && -f $result ]] || die "the agent recorded no result.log; the guest screen is in $dir/screen.png"

	echo
	grep -Eo 'adapter "[^"]*" backend [0-9]+ software (true|false)' "$result" | sort | uniq -c || true
	grep -E -- '--- SKIP' "$result" | sed 's/^ *//' || true
	# The failures last, where they are seen: the log runs to thousands of
	# lines.
	if ((code != 0)); then
		echo
		log "failures:"
		awk -f "$here/failures.awk" "$result" || true
	fi
	# The VM has the GPU, WebView2, and AccessKit libraries: no test may skip
	# for lack of them. Platform-specific and opt-in tests skip (as in ci.yml).
	bash "$root/scripts/check-no-gpu-skip.sh" "$result" ||
		die "tests were skipped or degraded without GPU (log: $run_log)"
	if [[ $vm_accesskit == 1 ]] && grep -E 'no installed AccessKit library|AccessKit library not available|win32: AccessKit unavailable' "$result"; then
		die "tests were skipped or degraded without AccessKit (log: $run_log)"
	fi
	if grep -qE '^--- SKIP: TestOnNextFrameInWindow \(' "$result"; then
		die "TestOnNextFrameInWindow skipped in Windows VM (log: $run_log)"
	fi
	if [[ ${AMBI_VM_FORBID_SKIP:-0} == 1 ]] && grep -qE '^[[:space:]]*--- SKIP:' "$result"; then
		die "forbidden SKIP detected in required suite (log: $run_log)"
	fi
	local vm_has_run_filter=0
	if vm_args_has_run_filter "${AMBI_VM_TEST_ARGS:-}"; then
		vm_has_run_filter=1
	fi
	if ((!vm_has_run_filter)) && grep -qE '^### ([^[:space:]]*/)?e2e/?$' "$result"; then
		local req_sub
		if grep -qE '^[[:space:]]*--- SKIP: TestHelloInWindow(/|[[:space:]]|\(|$)' "$result"; then
			die "TestHelloInWindow skipped in Windows VM (log: $run_log)"
		fi
		for req_sub in agent default-cold-start; do
			grep -qE "^[[:space:]]*--- PASS: TestHelloInWindow/$req_sub([[:space:]]|\\(|$)" "$result" ||
				die "TestHelloInWindow/$req_sub did not report PASS in Windows VM (log: $run_log)"
		done
		[[ -f e2e/idle_window_test.go ]] || die "missing required e2e/idle_window_test.go (log: $run_log)"
		if grep -qE '^[[:space:]]*--- SKIP: TestIdleWindowZeroFrameAndZeroAlloc(/|[[:space:]]|\(|$)' "$result"; then
			die "TestIdleWindowZeroFrameAndZeroAlloc skipped in Windows VM (log: $run_log)"
		fi
		grep -qE '^--- PASS: TestIdleWindowZeroFrameAndZeroAlloc \(' "$result" ||
			die "TestIdleWindowZeroFrameAndZeroAlloc did not report PASS in Windows VM (log: $run_log)"
		for req_sub in inline inline-redraw-control inline-alloc-control; do
			grep -qE "^[[:space:]]*--- PASS: TestIdleWindowZeroFrameAndZeroAlloc/$req_sub([[:space:]]|\\(|$)" "$result" ||
				die "TestIdleWindowZeroFrameAndZeroAlloc/$req_sub did not report PASS in Windows VM (log: $run_log)"
		done
		if [[ -f e2e/on_next_frame_test.go ]]; then
			if grep -qE '^[[:space:]]*--- SKIP: TestOnNextFrameInWindow(/|[[:space:]]|\(|$)' "$result"; then
				die "TestOnNextFrameInWindow skipped in Windows VM (log: $run_log)"
			fi
			grep -qE '^--- PASS: TestOnNextFrameInWindow \(' "$result" ||
				die "TestOnNextFrameInWindow did not report PASS in Windows VM (log: $run_log)"
		fi
	fi
	((code == 0)) || die "tests failed (exit $code; log: $run_log)"
	if ((!vm_has_run_filter)) && grep -qE 'warning: no tests to run|\[no tests to run\]' "$result"; then
		die "required tests did not run (log: $run_log)"
	fi
	if ((vm_has_run_filter)) && ! grep -qE '^--- PASS:' "$result"; then
		die "filtered test run reported no PASS lines (log: $run_log)"
	fi
	# A binary that is killed may exit 0 without its final PASS line.
	local unfinished
	unfinished=$(awk '/^### /{if (p != "" && !ok) print p; p = $2; ok = 0} /^PASS$/{ok = 1} END{if (p != "" && !ok) print p}' "$result")
	[[ -z $unfinished ]] || die "no final PASS from: $unfinished (log: $run_log)"
	log "passed (log: $run_log)"
}

main() {
	(($#)) || set -- ./...
	case "$vm_arch" in
	amd64 | arm64) ;;
	*) die "AMBI_VM_ARCH must be amd64 or arm64 (got $vm_arch)" ;;
	esac
	case "$vm_accesskit" in
	0 | 1) ;;
	*) die "AMBI_VM_ACCESSKIT must be 0 or 1 (got $vm_accesskit)" ;;
	esac
	case "$vm_wgpu" in
	0 | 1) ;;
	*) die "AMBI_VM_WGPU must be 0 or 1 (got $vm_wgpu)" ;;
	esac
	# run.cmd hands the flags to cmd.exe, which pipes or redirects at | & < >
	# and drops ^ outside double quotes: "-test.run A|B" would hang the run.
	if [[ $(sed 's/"[^"]*"//g' <<<"${AMBI_VM_TEST_ARGS:-}") == *[\|\&\<\>^]* ]]; then
		die "AMBI_VM_TEST_ARGS: put | & < > ^ in double quotes for cmd.exe, e.g. -test.run \"A|B\""
	fi
	setup_host
	mkdir -p "$dir"
	work=$(mktemp -d "${TMPDIR:-/tmp}/ambi-vm.XXXXXX")
	if [[ ${AMBI_VM_REINSTALL:-} == 1 ]]; then rm -f "$base" "$base_vars"; fi
	# Build first: a compile error should not wait for the install.
	build_job "$@"
	if [[ ! -f $base || ! -f $base_vars ]]; then install_base; fi
	run_job
}

main "$@"
