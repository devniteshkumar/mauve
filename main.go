package main

import (
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
)

func runShell(script string) error {
	cmd := exec.Command("bash", "-c", script)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func main() {
	if len(os.Args) < 2 {
		fmt.Println("Usage: mauve <command>")
		os.Exit(1)
	}

	switch os.Args[1] {
	case "init":

		if info, err := os.Stat(".mauve"); err == nil && info.IsDir() {
			fmt.Println("mauve already exists")
			os.Exit(1)
		}

		cmd := `
            set -e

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
			jq '.root.readonly = false |
				.process.args = ["/bin/sh"] |
				.process.terminal = true' \
				config.json > config.tmp.json && mv config.tmp.json config.json

			cp -n config.json config.backup.json
			jq 'del(.linux.namespaces[] | select(.type == "network"))' \
				config.json > config.tmp.json && mv config.tmp.json config.json
			rm -rf *backup* alpine*
        `
		if err := runShell(cmd); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("Container created!")
	case "run":
		str := rand.Text()
		cmd := `
            set -e

			cd .mauve
			# Run container
			sudo runc run ` + str
		if err := runShell(cmd); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "delete":
		cmd := `
			set -e

			sudo rm -rf .mauve
		`
		if err := runShell(cmd); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("Container deleted!")
	default:
		fmt.Println("Unknown command:", os.Args[1])
		os.Exit(1)
	}
}
