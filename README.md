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

- Linux
- `runc`, `sudo`, `bash`, `curl`, `jq`, `tar`, and `sha256sum`
- Internet access for initialization

## Installation

Download the binary from the [Releases](https://github.com/devniteshkumar/mauve/releases) page and make it available on your `PATH`.

Alternatively, build from source using the Go version specified in `go.mod`:

```sh
git clone https://github.com/devniteshkumar/mauve.git
cd mauve
go build -o mauve .
sudo install -m 755 mauve /usr/local/bin/mauve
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
