package main

import (
    "fmt"
    "os"
    "os/exec"
)

func main() {
    if len(os.Args) < 2 {
        fmt.Println("Usage: mauve <command>")
        os.Exit(1)
    }

    if os.Args[1] == "init" {
        cmd := exec.Command("bash", "-c", `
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
        `)

        cmd.Stdin = os.Stdin
        cmd.Stdout = os.Stdout
        cmd.Stderr = os.Stderr

        if err := cmd.Run(); err != nil {
            fmt.Println("Error:", err)
            os.Exit(1)
        }

		fmt.Println("Container created!")
    } else if os.Args[1] == "run" {
		cmd := exec.Command("bash", "-c", `
            set -e

			cd .mauve
			# Run container
			sudo runc run mauve
        `)

        cmd.Stdin = os.Stdin
        cmd.Stdout = os.Stdout
        cmd.Stderr = os.Stderr

        if err := cmd.Run(); err != nil {
            fmt.Println("Error:", err)
            os.Exit(1)
        }
	} else {
        fmt.Println("Unknown command:", os.Args[1])
        os.Exit(1)
    }
}