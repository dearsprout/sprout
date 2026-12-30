package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/dearsprout/sprout/scripts/apischema"
)

const webFile = "webui/src/client/generated/api.ts"
const iosFile = "clients/ios/Sprout/Networking/Generated/API.swift"

func main() {
	check := flag.Bool("check", false, "比对已生成文件，不写入")
	flag.Parse()
	if err := generate(".", *check); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func generate(root string, check bool) error {
	source, err := apischema.Load(root)
	if err != nil {
		return err
	}
	operations := discover(source)
	ts, swift, err := wireSchema(source).render(operations)
	if err != nil {
		return err
	}
	for _, f := range []struct{ name, content string }{{webFile, ts}, {iosFile, swift}} {
		file := filepath.Join(root, f.name)
		// The public repository has no iOS sources.
		if _, err := os.Stat(filepath.Join(root, "clients/ios")); f.name == iosFile && os.IsNotExist(err) {
			continue
		}
		if check {
			if err := compareFile(file, f.content); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			return err
		}
		if err := os.WriteFile(file, []byte(f.content), 0644); err != nil {
			return err
		}
	}
	return nil
}

func compareFile(file, want string) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if !bytes.Equal(data, []byte(want)) {
		return fmt.Errorf("%s 已过期，请在仓库根目录运行 go run ./scripts/generate-api", file)
	}
	return nil
}
