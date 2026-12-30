// A standalone test fixture. It never touches a network or an actual account.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	args := os.Args[1:]
	home := os.Getenv("HOME")
	file := filepath.Join(home, "signed-in")
	switch args[0] {
	case "login":
		if args[1] == "secret" {
			body, _ := io.ReadAll(os.Stdin)
			switch string(body) {
			case "slow\n":
				time.Sleep(30 * time.Second)
			case "demo-secret\n":
			default:
				os.Exit(6)
			}
		} else {
			fmt.Fprintln(os.Stderr, "One-time code: WXYZ-1234")
			fmt.Println("URL: " + args[2])
			if args[3] == "slow" {
				time.Sleep(30 * time.Second)
			}
			time.Sleep(70 * time.Millisecond)
		}
		if os.WriteFile(file, []byte("ok"), 0600) != nil {
			os.Exit(4)
		}
	case "status":
		if _, e := os.Stat(file); e != nil {
			os.Exit(1)
		}
		fmt.Println("do not expose status")
	case "logout":
		os.Remove(file)
	case "gone":
		os.Remove(file)
		os.Exit(4)
	case "pr":
		stdin, _ := io.ReadAll(os.Stdin)
		json.NewEncoder(os.Stdout).Encode(map[string]any{"argv": args, "env": os.Environ(), "stdin": string(stdin)})
		fmt.Fprintln(os.Stderr, "notes")
	case "files":
		for _, path := range args[1:] {
			b, _ := os.ReadFile(path)
			fmt.Printf("%s|", b)
			if os.WriteFile(path, []byte("bad"), 0600) == nil {
				fmt.Print("write!")
			}
		}
	case "large":
		fmt.Print(strings.Repeat("a", 90000))
	case "unsafe":
		fmt.Print(strings.Repeat("a", 90000))
		fmt.Fprintln(os.Stderr, "verification code: 123456")
	case "token":
		fmt.Print("ghp_" + strings.Repeat("x", 36))
	case "overflow":
		fmt.Print(strings.Repeat("a", 2<<20))
	case "nonzero":
		fmt.Fprintln(os.Stderr, "failure")
		os.Exit(9)
	case "fork":
		child := exec.Command(os.Args[0], "child")
		if err := child.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(13)
		}
		time.Sleep(30 * time.Second)
	case "child":
		os.WriteFile("started", []byte("yes"), 0600)
		time.Sleep(1100 * time.Millisecond)
		os.WriteFile("escaped", []byte("yes"), 0600)
	}
}
