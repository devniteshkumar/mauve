package main

import (
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func findMauveDir(startDir string) (string, error) {
	dir, err := filepath.Abs(startDir)
	if err != nil {
		return "", err
	}
	for {
		mauveDir := filepath.Join(dir, ".mauve")
		info, err := os.Stat(mauveDir)
		if err == nil {
			if info.IsDir() {
				return mauveDir, nil
			}
		} else if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf(
				"no .mauve directory found in current or parent directories",
			)
		}
		dir = parent
	}
}

func getContainerCwd(mauveDir, cwd string) (string, error) {
	projectDir := filepath.Dir(mauveDir)

	rel, err := filepath.Rel(projectDir, cwd)
	if err != nil {
		return "", err
	}

	return filepath.Join("/workspace", rel), nil
}

func runShell(script string, args ...string) error {
	cmd := exec.Command(
		"bash", append([]string{"-c", script, "--"}, args...)...,
	)

	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	return cmd.Run()
}

func processExitCode(err error) int {
	if err == nil {
		return 0
	}

	if exitErr, ok := err.(*exec.ExitError); ok {
		if code := exitErr.ExitCode(); code >= 0 {
			return code
		}
	}

	return 1
}

const mauvePS1 = `PS1=\[\e[38;5;183m\](mauve)\[\e[0m\] \[\e[36m\]\w\[\e[0m\] ❯ `

// runtimeStateRoot returns a writable per-user directory for runc's state.
// Rootless runc stores its state under $XDG_RUNTIME_DIR/runc, which is not
// set everywhere (e.g. plain SSH sessions), so fall back to a per-user /tmp
// directory.
func runtimeStateRoot() (string, string, error) {
	runtimeDir := os.Getenv("XDG_RUNTIME_DIR")
	if runtimeDir == "" {
		runtimeDir = fmt.Sprintf("/tmp/mauve-runtime-%d", os.Getuid())
	}
	if err := os.MkdirAll(runtimeDir, 0o700); err != nil {
		return "", "", err
	}
	return runtimeDir, filepath.Join(runtimeDir, "runc"), nil
}

// recvFd receives a single file descriptor (SCM_RIGHTS) over a unix socket.
func recvFd(u *net.UnixConn) (int, error) {
	oob := make([]byte, unix.CmsgSpace(4))
	_, oobn, _, _, err := u.ReadMsgUnix(nil, oob)
	if err != nil {
		return -1, err
	}
	msgs, err := unix.ParseSocketControlMessage(oob[:oobn])
	if err != nil {
		return -1, err
	}
	for _, m := range msgs {
		if m.Header.Level == unix.SOL_SOCKET && m.Header.Type == unix.SCM_RIGHTS {
			fds, err := unix.ParseUnixRights(&m)
			if err != nil {
				return -1, err
			}
			for _, fd := range fds {
				return fd, nil
			}
		}
	}
	return -1, fmt.Errorf("no file descriptor received")
}

// waitOnPidfd blocks until the process behind the pidfd exits.
func waitOnPidfd(fd int) error {
	for {
		n, err := unix.Poll(
			[]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}, -1,
		)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
	}
}

// exitCodeFromFile reads the exit status a container wrote to a host file that
// is bind-mounted into it at /mauve-exit.
func exitCodeFromFile(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	code, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return 0
	}
	return code
}

// pidfdTargetPid reads the pid a pidfd refers to from /proc/self/fdinfo.
func pidfdTargetPid(fd int) (int, error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/self/fdinfo/%d", fd))
	if err != nil {
		return -1, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "Pid:") {
			fields := strings.Fields(line)
			if len(fields) == 2 {
				return strconv.Atoi(fields[1])
			}
		}
	}
	return -1, fmt.Errorf("pid not found in pidfd fdinfo")
}

// zombieExitCode extracts the exit status of an exited (zombie) process from
// /proc/<pid>/stat field 52. The container init stays a zombie until it is
// reaped, which lets us read its status on the host side.
func zombieExitCode(pid int) (int, error) {
	if pid <= 0 {
		return 0, fmt.Errorf("invalid pid")
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, err
	}
	s := string(data)
	i := strings.LastIndex(s, ")")
	if i < 0 || len(s) < i+2 {
		return 0, fmt.Errorf("malformed /proc stat")
	}
	// Field 3 (state) onwards starts after the parenthesised comm field.
	fields := strings.Fields(s[i+2:])
	if len(fields) < 50 { // up to field 52 (exit_code) => index 49
		return 0, fmt.Errorf("/proc stat too short")
	}
	if fields[0] != "Z" {
		return 0, fmt.Errorf("process is not a zombie")
	}
	raw, err := strconv.ParseInt(fields[49], 10, 32)
	if err != nil {
		return 0, err
	}
	ws := syscall.WaitStatus(raw)
	if ws.Signaled() {
		return 128 + int(ws.Signal()), nil
	}
	return ws.ExitStatus(), nil
}

// setRawTty puts the terminal behind fd into raw mode and returns the previous
// state so it can be restored.
func setRawTty(fd int) (*unix.Termios, error) {
	t, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return nil, err
	}
	orig := *t
	t.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP |
		unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON
	t.Oflag &^= unix.OPOST
	t.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	t.Cflag &^= unix.CSIZE | unix.PARENB
	t.Cflag |= unix.CS8
	t.Cc[unix.VMIN] = 1
	t.Cc[unix.VTIME] = 0
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, t); err != nil {
		return nil, err
	}
	return &orig, nil
}

func restoreTty(fd int, orig *unix.Termios) {
	if orig != nil {
		_ = unix.IoctlSetTermios(fd, unix.TCSETS, orig)
	}
}

func isTty(fd int) bool {
	_, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	return err == nil
}

// resizeMaster mirror the size of the terminal behind fromFd onto the pty
// master used by the container.
func resizeMaster(master *os.File, fromFd int) {
	ws, err := unix.IoctlGetWinsize(fromFd, unix.TIOCGWINSZ)
	if err != nil {
		return
	}
	_ = unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, ws)
}

// writeBundleConfig derives the per-run OCI config for the bundle from the
// init-time config.json stored in the mauve directory.
func writeBundleConfig(
	mauveDir, bundle, cwd, mode, command, exitFile string,
) error {
	jqArgs := []string{
		"--arg", "rootfs", filepath.Join(mauveDir, "rootfs"),
		"--arg", "cwd", cwd,
	}
	var filter string
	if mode == "command" {
		jqArgs = append(jqArgs,
			"--arg", "command", command,
			"--arg", "exitfile", exitFile,
		)
		filter = `
			.process.cwd = $cwd |
			.root.path = $rootfs |
			.linux.maskedPaths = (
				((.linux.maskedPaths // []) + ["/workspace/.mauve"])
				| unique
			) |
			.process.args = ["/bin/sh", "-c", $command] |
			.process.terminal = false |
			.mounts += [{
				"destination": "/mauve-exit",
				"type": "bind",
				"source": $exitfile,
				"options": ["bind", "rw"]
			}]`
	} else {
		jqArgs = append(jqArgs, "--arg", "prompt", mauvePS1)
		filter = `
			.process.cwd = $cwd |
			.root.path = $rootfs |
			.linux.maskedPaths = (
				((.linux.maskedPaths // []) + ["/workspace/.mauve"])
				| unique
			) |
			.process.env = (
				(.process.env // [])
				| map(select(startswith("PS1=") | not))
				+ [$prompt]
			)`
	}
	jqArgs = append(jqArgs, filter, filepath.Join(mauveDir, "config.json"))

	out, err := os.Create(filepath.Join(bundle, "config.json"))
	if err != nil {
		return err
	}
	defer out.Close()

	cmd := exec.Command("jq", jqArgs...)
	cmd.Stdout = out
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return err
	}
	return nil
}

func run(args []string) int {
	if len(args) < 2 {
		fmt.Println("Usage: mauve <command>")
		return 1
	}

	switch args[1] {
	case "init":

		if info, err := os.Stat(".mauve"); err == nil && info.IsDir() {
			fmt.Println("mauve already exists")
			return 1
		} else if err != nil && !os.IsNotExist(err) {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}

		cmd := `
            set -e

			PROJECT_DIR="$(pwd -P)"
			if [ -e .git ] && ! grep -qxF '.mauve/' .gitignore 2>/dev/null; then
				printf '\n.mauve/\n' >> .gitignore
			fi
			mkdir -p .mauve/rootfs
			cd .mauve

			# Get OS
			ARCH=$(uname -m)
			VERSION=3.25.0
			BRANCH=v3.25
			FILE="alpine-minirootfs-${VERSION}-${ARCH}.tar.gz"
			BASE="https://dl-cdn.alpinelinux.org/alpine/${BRANCH}/releases/${ARCH}"

			curl -fLO "${BASE}/${FILE}"
			curl -fLO "${BASE}/${FILE}.sha256"
			sha256sum -c "${FILE}.sha256"
			tar --numeric-owner -xzf "$FILE" -C rootfs/
			cp -L /etc/resolv.conf rootfs/etc/resolv.conf

			# Generate OCI config for rootless (user-namespace) operation
			runc spec --rootless
			jq --arg project "$PROJECT_DIR" '
				.mounts += [{
					"destination": "/workspace",
					"type": "bind",
					"source": $project,
					"options": ["bind", "rw", "rprivate"]
				}]
			' config.json > config.tmp.json && mv config.tmp.json config.json

			jq '.root.readonly = false |
				.process.args = ["/bin/sh"] |
				.process.cwd = "/workspace" |
				.process.terminal = true' \
				config.json > config.tmp.json && mv config.tmp.json config.json

			rm -rf alpine*
        `
		if err := runShell(cmd); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return processExitCode(err)
		}
		fmt.Println("Container created!")
	case "run":
		cwd, err := os.Getwd()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}

		cwd, err = filepath.EvalSymlinks(cwd)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}

		mauveDir, err := findMauveDir(cwd)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}

		containerCwd, err := getContainerCwd(mauveDir, cwd)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}

		str := rand.Text()
		command := ""
		mode := "interactive"

		if len(args) >= 3 {
			command = args[2]
			mode = "command"
		}

		runtimeDir, runtimeRoot, err := runtimeStateRoot()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}

		bundle, err := os.MkdirTemp(mauveDir, ".run.")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		defer os.RemoveAll(bundle)

		// In command mode the container writes its exit status to a host file
		// that is bind-mounted into it at /mauve-exit.
		exitFile := filepath.Join(runtimeDir, "mauve-exit-"+str)
		if err := os.WriteFile(exitFile, []byte("0\n"), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if mode == "command" {
			command = "( " + command + " ); ec=$?; echo $ec > /mauve-exit; exit $ec"
		}

		if err := writeBundleConfig(
			mauveDir, bundle, containerCwd, mode, command, exitFile,
		); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}

		// runc dials these sockets to hand back the container init's pidfd and
		// (for interactive sessions) the pty master.
		pidfdPath := filepath.Join(bundle, "pidfd.sock")
		pidfdLn, err := net.Listen("unix", pidfdPath)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		defer pidfdLn.Close()

		consolePath := ""
		var consoleLn net.Listener
		if mode == "interactive" {
			consolePath = filepath.Join(bundle, "console.sock")
			consoleLn, err = net.Listen("unix", consolePath)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 1
			}
			defer consoleLn.Close()
		}

		runcArgs := []string{
			"--root", runtimeRoot,
			"run",
			"-d",
			"--keep",
			"--bundle", bundle,
			"--pidfd-socket", pidfdPath,
		}
		if mode == "interactive" {
			runcArgs = append(runcArgs, "--console-socket", consolePath)
		}
		runcArgs = append(runcArgs, str)

		rcmd := exec.Command("runc", runcArgs...)
		rcmd.Stdin = os.Stdin
		rcmd.Stdout = os.Stdout
		rcmd.Stderr = os.Stderr
		if err := rcmd.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		// The detached runc is the container's reaper; we never Wait() on it
		// here and instead track its lifecycle via the pidfd.
		runcExit := make(chan error, 1)
		go func() { runcExit <- rcmd.Wait() }()
		defer func() {
			out, err := exec.Command(
				"runc", "--root", runtimeRoot, "delete", str,
			).CombinedOutput()
			if err != nil &&
				!strings.Contains(string(out), "does not exist") {
				fmt.Fprintln(os.Stderr, "warning: runc delete:", err)
			}
		}()

		type fdResult struct {
			fd  int
			err error
		}

		pidfdCh := make(chan fdResult, 1)
		go func() {
			c, err := pidfdLn.Accept()
			if err != nil {
				pidfdCh <- fdResult{-1, err}
				return
			}
			defer c.Close()
			fd, err := recvFd(c.(*net.UnixConn))
			pidfdCh <- fdResult{fd, err}
		}()

		var consoleCh chan fdResult
		if mode == "interactive" {
			consoleCh = make(chan fdResult, 1)
			go func() {
				c, err := consoleLn.Accept()
				if err != nil {
					consoleCh <- fdResult{-1, err}
					return
				}
				defer c.Close()
				fd, err := recvFd(c.(*net.UnixConn))
				consoleCh <- fdResult{fd, err}
			}()
		}

		var master *os.File
		if mode == "interactive" {
			var res fdResult
			select {
			case res = <-consoleCh:
			case err := <-runcExit:
				fmt.Fprintln(os.Stderr, err)
				return processExitCode(err)
			}
			if res.err != nil || res.fd < 0 {
				fmt.Fprintln(os.Stderr, "failed to receive console:", res.err)
				return 1
			}
			master = os.NewFile(uintptr(res.fd), "mauve-console")
			defer master.Close()
		}

		var res fdResult
		select {
		case res = <-pidfdCh:
		case err := <-runcExit:
			fmt.Fprintln(os.Stderr, err)
			return processExitCode(err)
		}
		if res.err != nil || res.fd < 0 {
			fmt.Fprintln(os.Stderr, "failed to receive pidfd:", res.err)
			return 1
		}
		pidfd := res.fd
		defer unix.Close(pidfd)

		if mode == "interactive" {
			// Attach the container's pty to our terminal. The container shell
			// does the job control; we just move the bytes and mirror resizes.
			if isTty(int(os.Stdin.Fd())) {
				if orig, err := setRawTty(int(os.Stdin.Fd())); err == nil {
					defer restoreTty(int(os.Stdin.Fd()), orig)
				}
			}
			resizeMaster(master, int(os.Stdin.Fd()))

			winCh := make(chan os.Signal, 1)
			signal.Notify(winCh, syscall.SIGWINCH)
			defer signal.Stop(winCh)
			go func() {
				for range winCh {
					resizeMaster(master, int(os.Stdin.Fd()))
				}
			}()

			go func() {
				_, _ = io.Copy(master, os.Stdin)
				_ = master.Close()
			}()
			go func() {
				_, _ = io.Copy(os.Stdout, master)
			}()
		}

		// Wait for the container init to exit. The pidfd is a reliable,
		// kernel-level notification independent of runc's own exit handling.
		if err := waitOnPidfd(pidfd); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}

		code := 0
		if mode == "command" {
			// The container wrote its exit status to /mauve-exit.
			code = exitCodeFromFile(exitFile)
		} else {
			// Interactive: read the shell's exit status from the zombie init.
			if pid, err := pidfdTargetPid(pidfd); err == nil {
				if zc, err := zombieExitCode(pid); err == nil {
					code = zc
				}
			}
		}
		return code
	case "delete":
		cwd, err := os.Getwd()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}

		cwd, err = filepath.EvalSymlinks(cwd)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}

		mauveDir, err := findMauveDir(cwd)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}

		info, err := os.Lstat(mauveDir)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}

		if !info.IsDir() {
			fmt.Fprintln(os.Stderr, "Invalid .mauve directory")
			return 1
		}

		fmt.Printf("Deleting environment: %s\n", mauveDir)

		cmd := `
        set -e
        rm -rf -- "$1"
    `

		if err := runShell(cmd, mauveDir); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return processExitCode(err)
		}
		fmt.Println("Container deleted!")
	default:
		fmt.Println("Unknown command:", args[1])
		return 1
	}

	return 0
}

func main() {
	os.Exit(run(os.Args))
}
