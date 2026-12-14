package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const dockerProbeTimeout = 5 * time.Second

// ambiColimaProfile is the colima instance dedicated to ambi's Linux container
// groups (D3404). scripts/linux/container-test.sh resolves the same
// default; keep the two in step.
const ambiColimaProfile = "ambi-atspi"

// minDockerMemoryMiB is the least memory the Docker VM must report (docker
// info MemTotal) for the Linux container groups. With a cold build cache the
// wayland, sway and gpu groups were OOM-killed compiling the ui test package
// on a 4 GiB VM and passed on 6 GiB and 8 GiB VMs; a 6 GiB colima VM reports
// about 5.8 GiB. scripts/linux/container-test.sh uses the same threshold.
const minDockerMemoryMiB = 5632

// colimaStartHint creates or resizes the dedicated instance.
const colimaStartHint = "colima start " + ambiColimaProfile + " --cpu 4 --memory 8"

type hostProbeDeps struct {
	osName       string
	arch         string
	getenv       func(string) string
	stat         func(string) (os.FileInfo, error)
	canOpenWrite func(string) bool
	lookPath     func(string) (string, error)
	// runReadOnly runs a read-only command with env added to the process
	// environment and returns its standard output.
	runReadOnly func(timeout time.Duration, env []string, name string, args ...string) ([]byte, error)
}

// ProbeHost checks read-only whether the execution environment for host is
// ready without installing tools, downloading VM images, or starting containers.
func ProbeHost(host Host, cfg *Config) (bool, string) {
	return probeHostWith(host, defaultHostProbeDeps(cfg))
}

// configGetenv reads the environment child processes see.
func configGetenv(cfg *Config) func(string) string {
	if cfg == nil {
		return os.Getenv
	}
	envMap := make(map[string]string, len(cfg.CleanEnv))
	for _, kv := range cfg.CleanEnv {
		if k, v, ok := strings.Cut(kv, "="); ok {
			envMap[k] = v
		}
	}
	// Mirror cfg.ChildEnv exactly: never fall back to os.Getenv when cfg is
	// provided, or ProbeHost would see sanitized variables such as
	// AMBI_VM_DIR that child processes cannot read.
	return func(key string) string {
		return envMap[key]
	}
}

func defaultHostProbeDeps(cfg *Config) hostProbeDeps {
	return hostProbeDeps{
		osName: runtime.GOOS,
		arch:   runtime.GOARCH,
		getenv: configGetenv(cfg),
		stat:   os.Stat,
		canOpenWrite: func(path string) bool {
			f, err := os.OpenFile(path, os.O_RDWR, 0)
			if err != nil {
				return false
			}
			_ = f.Close()
			return true
		},
		lookPath: exec.LookPath,
		runReadOnly: func(timeout time.Duration, env []string, name string, args ...string) ([]byte, error) {
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			cmd := exec.CommandContext(ctx, name, args...)
			if cfg != nil {
				cmd.Env = cfg.ChildEnv(env...)
			} else if len(env) > 0 {
				cmd.Env = append(os.Environ(), env...)
			}
			return cmd.Output()
		},
	}
}

func probeHostWith(host Host, deps hostProbeDeps) (bool, string) {
	switch host {
	case HostLocal:
		return true, ""
	case HostLinux:
		return probeLinuxContainerHost(deps)
	case HostWindows:
		return probeWindowsVMHost(deps)
	default:
		return false, fmt.Sprintf("unknown host %q", host)
	}
}

// linuxDockerTarget is the Docker daemon the Linux container groups use.
type linuxDockerTarget struct {
	// env is added to the child environment: DOCKER_HOST of the dedicated
	// colima instance, or nil when the user's setting or docker's current
	// context applies.
	env []string
	// desc names the daemon in messages.
	desc string
	// colima reports that the dedicated colima instance was chosen.
	colima bool
}

// resolveLinuxDocker picks the Docker daemon for the Linux container groups:
// an explicit DOCKER_HOST or DOCKER_CONTEXT, else the dedicated colima
// instance when its profile exists (also when it is stopped, so a stopped
// instance is reported rather than replaced by the shared default instance),
// else docker's current context.
func resolveLinuxDocker(getenv func(string) string, stat func(string) (os.FileInfo, error)) linuxDockerTarget {
	if v := getenv("DOCKER_HOST"); v != "" {
		return linuxDockerTarget{desc: "DOCKER_HOST=" + v}
	}
	if v := getenv("DOCKER_CONTEXT"); v != "" {
		return linuxDockerTarget{desc: "DOCKER_CONTEXT=" + v}
	}
	colimaHome := getenv("COLIMA_HOME")
	if colimaHome == "" {
		if home := getenv("HOME"); home != "" {
			colimaHome = filepath.Join(home, ".colima")
		}
	}
	if colimaHome != "" {
		dir := filepath.Join(colimaHome, ambiColimaProfile)
		if info, err := stat(filepath.Join(dir, "colima.yaml")); err == nil && !info.IsDir() {
			host := "unix://" + filepath.ToSlash(filepath.Join(dir, "docker.sock"))
			return linuxDockerTarget{
				env:    []string{"DOCKER_HOST=" + host},
				desc:   "colima instance " + ambiColimaProfile + " (DOCKER_HOST=" + host + ")",
				colima: true,
			}
		}
	}
	return linuxDockerTarget{desc: "docker's current context"}
}

// linuxDockerEnv is the environment the Linux container groups and their
// container cleanup run docker with.
func (r *Runner) linuxDockerEnv() []string {
	return resolveLinuxDocker(configGetenv(r.Config), os.Stat).env
}

func probeLinuxContainerHost(deps hostProbeDeps) (bool, string) {
	if _, err := deps.lookPath("docker"); err != nil {
		return false, "docker CLI not found in PATH"
	}
	target := resolveLinuxDocker(deps.getenv, deps.stat)
	out, err := deps.runReadOnly(dockerProbeTimeout, target.env, "docker", "info", "--format", "{{.MemTotal}}")
	if err != nil {
		if target.colima {
			return false, fmt.Sprintf("colima instance %s is not running (start it with: colima start %s)", ambiColimaProfile, ambiColimaProfile)
		}
		return false, fmt.Sprintf("docker daemon is unavailable via %s (docker info failed; the dedicated instance is created with: %s)", target.desc, colimaStartHint)
	}
	mem, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return false, fmt.Sprintf("docker info via %s did not report the memory (%q)", target.desc, strings.TrimSpace(string(out)))
	}
	if mem>>20 < minDockerMemoryMiB {
		return false, fmt.Sprintf("the Docker VM behind %s has %d MiB of memory, less than the %d MiB the Linux container groups need (cold builds of the ui test package are OOM-killed on 4 GiB); use: %s", target.desc, mem>>20, minDockerMemoryMiB, colimaStartHint)
	}
	return true, ""
}

func probeWindowsVMHost(deps hostProbeDeps) (bool, string) {
	accel := strings.TrimSpace(deps.getenv("AMBI_VM_ACCEL"))
	if accel == "" {
		switch deps.osName + "/" + deps.arch {
		case "darwin/arm64":
			accel = "hvf"
		case "linux/arm64":
			if deps.canOpenWrite("/dev/kvm") {
				accel = "kvm"
			}
		}
	}
	if accel == "" {
		return false, fmt.Sprintf("%s/%s cannot run Windows Arm64 VM at usable speed (missing HVF or writable /dev/kvm)", deps.osName, deps.arch)
	}

	qemuPath, err := deps.lookPath("qemu-system-aarch64")
	if err != nil || qemuPath == "" {
		return false, "qemu-system-aarch64 not found (run scripts/windows/vm-test.sh interactively to install prerequisites)"
	}
	if _, err := deps.lookPath("mformat"); err != nil {
		return false, "mformat (mtools) not found (run scripts/windows/vm-test.sh interactively to install prerequisites)"
	}

	vmDir := resolveWindowsVMDir(deps)
	if vmDir == "" {
		return false, "cannot resolve Windows VM cache directory (AMBI_VM_DIR / HOME unset)"
	}
	for _, name := range []string{"windows.qcow2", "windows-vars.fd"} {
		p := filepath.Join(vmDir, name)
		info, err := deps.stat(p)
		if err != nil || info.IsDir() || info.Size() == 0 {
			return false, fmt.Sprintf("Windows VM file missing or empty: %s (provision interactively; skipped to avoid unattended 5.5GB ISO download)", p)
		}
	}

	if !hasAArch64UEFIFirmware(qemuPath, deps.stat) {
		return false, "aarch64 UEFI firmware (edk2-aarch64-code.fd / edk2-arm-vars.fd or AAVMF) not found"
	}
	return true, ""
}

func resolveWindowsVMDir(deps hostProbeDeps) string {
	if v := strings.TrimSpace(deps.getenv("AMBI_VM_DIR")); v != "" {
		return v
	}
	home := strings.TrimSpace(deps.getenv("HOME"))
	if deps.osName == "darwin" {
		if home == "" {
			return ""
		}
		return filepath.Join(home, "Library", "Caches", "ambi", "windows-vm")
	}
	if xdg := strings.TrimSpace(deps.getenv("XDG_CACHE_HOME")); xdg != "" {
		return filepath.Join(xdg, "ambi", "windows-vm")
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".cache", "ambi", "windows-vm")
}

func hasAArch64UEFIFirmware(qemuPath string, stat func(string) (os.FileInfo, error)) bool {
	prefixes := []string{
		filepath.Dir(filepath.Dir(qemuPath)),
		"/opt/homebrew/opt/qemu",
		"/usr/local/opt/qemu",
	}
	var pairs [][2]string
	for _, prefix := range prefixes {
		if prefix == "" || prefix == "." || prefix == "/" {
			continue
		}
		pairs = append(pairs, [2]string{
			filepath.Join(prefix, "share", "qemu", "edk2-aarch64-code.fd"),
			filepath.Join(prefix, "share", "qemu", "edk2-arm-vars.fd"),
		})
	}
	pairs = append(pairs, [2]string{
		"/usr/share/AAVMF/AAVMF_CODE.fd",
		"/usr/share/AAVMF/AAVMF_VARS.fd",
	})
	for _, pair := range pairs {
		codeInfo, err1 := stat(pair[0])
		varsInfo, err2 := stat(pair[1])
		if err1 == nil && err2 == nil && !codeInfo.IsDir() && !varsInfo.IsDir() {
			return true
		}
	}
	return false
}
