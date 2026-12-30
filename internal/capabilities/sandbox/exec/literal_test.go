package exec

import "testing"

func TestLiteralCommands(t *testing.T) {
	for want, cases := range map[bool][]string{
		true:  {`find . -type f -name "*.go" -o -iname '.env.*' -print`, `cd 文档 && cat 'two words' | grep -E "^word.*" | sort -ru | uniq -c 2>/dev/null || true`, "printf hello | tr a b; seq 3 >/dev/null", "ls 2>&1 | wc -l", "mkdir x && cd x && touch example", "stat -f %z a", "file x", "tree -L 2 .", "realpath p", "readlink p", "basename p", "dirname p", "which ls", "sort -n x", "nl x", "rev x", "tac x", "diff -u a b", "cmp a b", "comm -12 a b", `jq -r '.items[] | .name' data`, `sed -n '2,9p' a`, "shasum -a 256 a", "sha256sum a", "md5 a", "md5sum a", "cksum a", "id", "whoami", "hostname", "nproc", "free -h", "lscpu", "lsblk", "arch", "cal", "true", "test -f a", "[ -f a ]", "afinfo sound", "mdls p", "sips -g pixelWidth pic", "cat -- -name", "find . ! -empty -size +3M"},
		false: {`cat a'b'`, `cat 'a'"b"`, `cat "\a"`, `cat "$HOME"`, "echo $(id)", "cat a\nls", "cat a\r", "ls # ok", "ls &", "ls ||", "(ls)", "ls {a,b}", "ls *.go", "echo '*'", "cat a\u00a0b", "cat a\u202eb", "cat a | xargs", "true; cat -- .env", "sort .ssh/config", "jq . .env", "grep x id_rsa", "cat a | grep -f .env", "cd ../etc && ls", "cd /tmp", "echo a >file", "cat a 2>&2", "ls 3>/dev/null", "find . -exec ls ;", "find . -ok cmd", "find . -delete", "find . -fprint a", "find . -fls a", "find . -execdir x", "sort --compress-program=ls a", "sort -o x", "sort -T x", "sort --files0-from=x", "uniq a b", "jq -f x a", "jq -L x .", "jq --slurpfile x a .", "jq --rawfile x a .", "jq env", "jq '$ENV'", "jq input_filename", "sed -n '1w x' a", "sips -g x --out a b", "sha256sum -c x", "hostname server", "file -f list", "stat --printf=a x", "cat --help x", "cat -name", "cat \x60date\x60", "grep -R x .", "ls; touch .env", "diff a .env", "diff . data", "diff a/ b", "cat .claude.json", "ls | sort .config/qoder-test/info", "cat a.mobileprovision", "cat .config/./op/input"},
	} {
		for _, raw := range cases {
			cmd, err := ParseCommand(raw)
			if (err == nil && cmd.Automatic()) != want {
				t.Errorf("automatic(%q) want %v", raw, want)
			}
		}
	}
}

func FuzzLiteral(f *testing.F) {
	for _, s := range []string{"ls", "cat -- -x", "ls | grep '词.*'", "cd x && touch y", "cat 'a'b", "echo \\", "\n", "#", "cat .env"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		c, err := ParseCommand(s)
		if err != nil || !c.Automatic() {
			return
		}
		for _, tail := range []string{"\ntrue", " | xargs", "; cat .env", " &", "; find . -delete", " > out", " #comment", "$HOME"} {
			if v, err := ParseCommand(s + tail); err == nil && v.Automatic() {
				t.Fatalf("unsafe suffix %q", s+tail)
			}
		}
	})
}
