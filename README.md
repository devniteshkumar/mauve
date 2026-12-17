# MAUVE

**Mutable Adaptive Universal Virtual Environment**

MAUVE is a lightweight, project-local development environment manager for Linux. It provides an isolated, mutable Linux userspace for each project, similar to Python's `venv`, but independent of programming languages.

Built with Go and `runc`, MAUVE does not require Docker or Podman.

## Features

- Project-local environments stored in `.mauve/`.
- Persistent, writable Alpine Linux root filesystem.
- Interactive shell and direct command execution.
- Access to project files through `/workspace`.
- Native package management using `apk`.

## Requirements

- Linux with user namespaces enabled (see below)
- `runc` v1.0 or later, `bash`, `curl`, `jq`, `tar`, and `sha256sum`
- Internet access for initialization

MAUVE runs **rootless**: no `sudo`, `newuidmap`, or `/etc/subuid` entries are
required. It uses `runc`'s rootless mode, which maps your user directly into the
container as root via a user namespace.

### User namespaces

- Your kernel must be compiled with `CONFIG_USER_NS=y` and allow unprivileged
  user namespaces: `cat /proc/sys/user/max_user_namespaces` should print a
  value greater than 0.
- On older kernels/distributions this may need to be enabled, for example
  `sysctl kernel.unprivileged_userns_clone=1` (Debian/Ubuntu) or
  `sysctl user.max_user_namespaces=28633` (RHEL/CentOS 7).
- Note: installing Docker on Debian/Ubuntu can set
  `kernel.unprivileged_userns_clone=0`, which silently blocks rootless
  operation.

### File ownership

Because the container runs in a user namespace, files created inside by the
container's root are owned by your host user. Files created by other in-container
UIDs (for example, service users added by `apk add`) appear as `nobody`
(UID/GID 65534) on the host. This is normal for rootless containers.

### How containers are run

`mauve run` starts the container with `runc run -d --keep` and receives the
container init's `pidfd` over an AF_UNIX socket (`--pidfd-socket`). It waits on
the pidfd for the container to exit (a reliable, kernel-level notification), then
cleans up with `runc delete`. This avoids depending on runc's own exit handling,
which makes the lifecycle work even where rootless runc's post-exit cleanup
misbehaves. In command mode the container's exit status is written to a host file
bind-mounted at `/mauve-exit`; interactive sessions use a pty handed over via
`--console-socket`. This requires a Linux kernel ≥ 5.3 (for pidfds).

## Installation

Download the binary from the [Releases](https://github.com/devniteshkumar/mauve/releases) page and make it available on your `PATH`.

Alternatively, build from source using the Go version specified in `go.mod`:

```sh
git clone https://github.com/devniteshkumar/mauve.git
cd mauve
go build -o mauve .
sudo install -m 755 mauve /usr/local/bin/mauve
```

No `sudo` is needed at runtime; you can also install to your home directory:

```sh
install -m 755 mauve ~/.local/bin/mauve
```

## Usage

From your project directory, initialize an environment:

```sh
mauve init
```

Enter the environment:

```sh
mauve run
```

Install packages and work on your project:

```sh
apk add python3 gcc git
exit
```

Run a command without entering an interactive shell:

```sh
mauve run "python3 main.py"
```

Delete the environment after exiting all its sessions:

```sh
mauve delete
```

Installed software persists between sessions. Add `.mauve/` to your project's `.gitignore`.

## License

[GNU Affero General Public License v3.0](LICENSE).
