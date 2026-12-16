package main

import (
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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
			sudo tar --numeric-owner -xzf "$FILE" -C rootfs/
			sudo cp -L /etc/resolv.conf rootfs/etc/resolv.conf

			# Generate OCI config
			runc spec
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

			jq 'del(.linux.namespaces[] | select(.type == "network"))' \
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

		cmd := `
        set -e
        cd "$3"

        bundle=$(mktemp -d .run.XXXXXXXX)
        trap 'rm -rf -- "$bundle"' EXIT

        jq --arg command "$1" \
           --arg rootfs "$(pwd -P)/rootfs" \
           --arg cwd "$4" \
           --arg mode "$5" \
           --arg prompt 'PS1=\[\e[38;5;183m\](mauve)\[\e[0m\] \[\e[36m\]\w\[\e[0m\] ❯ ' '
            .process.cwd = $cwd |
            .root.path = $rootfs |
			.linux.maskedPaths = (
				((.linux.maskedPaths // []) + ["/workspace/.mauve"])
				| unique
			) |

            if $mode == "command" then
                .process.args = ["/bin/sh", "-c", $command] |
                .process.terminal = false
            else
                .process.env = (
                    (.process.env // []) |
                    map(select(startswith("PS1=") | not)) 
                    + [$prompt]
                )
            end
        ' config.json > "$bundle/config.json"

        sudo runc run --bundle "$bundle" "$2"
    `

		if err := runShell(
			cmd, command, str, mauveDir, containerCwd, mode,
		); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return processExitCode(err)
		}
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
        sudo rm -rf -- "$1"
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
