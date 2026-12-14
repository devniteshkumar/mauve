package main

import (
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
			ls rootfs/

			# Generate OCI config
			runc spec
			jq '.root.readonly = false |
				.process.args = ["/bin/sh"] |
				.process.terminal = true' \
				config.json > config.tmp.json && mv config.tmp.json config.json

			cp -n config.json config.backup.json
			jq 'del(.linux.namespaces[] | select(.type == "network"))' \
				config.json > config.tmp.json && mv config.tmp.json config.json
        `
		runShell(cmd)
		fmt.Println("Container created!")
	case "run":
		cmd := `
            set -e

			cd .mauve
			# Run container
			sudo runc run mauve
        `
		runShell(cmd)
		fmt.Println("Container running!")
	case "delete":
		cmd := `
			set -e

			sudo rm -rf .mauve
			sudo runc delete mauve
			
		`
		runShell(cmd)
		fmt.Println("Container deleted!")
	default:
		fmt.Println("Unknown command:", os.Args[1])
		os.Exit(1)
	}
}
