#!/bin/sh
# Run as a function so piped input cannot be mistaken for an answer.
set -eu

fail() { printf '%s\n' "$*" >&2; exit 1; }
loopback_url() {
    origin=${1#*://}
    printf '%s\n' "${origin%%/*}" | LC_ALL=C grep -Eq '^(127\.0\.0\.1|localhost|\[::1\])(:[0-9]+)?$'
}

fetch() {
    url=$1 dest=$2 remaining=5
    set -- -q -gsS --disallow-username-in-url --max-time 600 -o "$dest"
    while :; do
        case "$url" in
            https://*)
                status=$(curl "$@" -L --proto '=https' --proto-redir '=https' --max-redirs "$remaining" \
                    -w '%{http_code}' "$url") || fail '下载失败，请检查发布地址和网络。'
                break ;;
            http://*) loopback_url "$url" || fail '下载失败，非回环地址必须使用 HTTPS。' ;;
            *) fail '下载失败，跳转地址须使用 HTTPS。' ;;
        esac
        # Check each HTTP destination before connecting, including relative redirects.
        result=$(curl "$@" --noproxy '*' --proto '=http' -w '%{http_code} %{redirect_url}' "$url") ||
            fail '下载失败，请检查发布地址和网络。'
        status=${result%% *}
        case "$status" in 301|302|303|307|308) ;; *) break ;; esac
        url=${result#* }
        [ -n "$url" ] || break
        [ "$remaining" -gt 0 ] || fail '下载失败，跳转次数过多。'
        remaining=$((remaining-1))
    done
    [ "$status" = 200 ] || fail "下载失败，HTTP 状态码为 $status。"
    [ -s "$dest" ] || fail '下载失败，文件为空。'
}

release_dir() {
    case "$2" in
        '') printf '%s\n' "$1" ;;
        *[!0-9a-zA-Z.+-]*|.*|-*) fail '版本号无效。' ;;
        *)
            case "$1" in
                */releases/latest/download) printf '%s/releases/download/v%s\n' "${1%/releases/latest/download}" "$2" ;;
                *) printf '%s/%s\n' "$1" "$2" ;;
            esac ;;
    esac
}

install_sprout() {
    umask 077
    default_url=''
    base=${SPROUT_RELEASE_URL:-$default_url}
    dir=$HOME/.local/bin
    yes=no autostart=ask start=yes version= listen=
    while [ "$#" -gt 0 ]; do
        case "$1" in
            --yes) yes=yes ;;
            --no-autostart) autostart=no ;;
            --no-start) start=no ;;
            --dir|--version|--listen|--release-url)
                [ "$#" -gt 1 ] && [ -n "$2" ] || fail "$1 需要参数。"
                case "$1" in
                    --dir) dir=$2 ;;
                    --version) version=$2 ;;
                    --listen) listen=$2 ;;
                    --release-url) base=$2 ;;
                esac
                shift ;;
            *) fail "未知参数 $1" ;;
        esac
        shift
    done
    case "$dir" in /*) ;; *) fail '安装目录须为绝对路径。' ;; esac
    case "$(uname -s)-$(uname -m)" in
        Darwin-arm64) platform=darwin-arm64 ;;
        Linux-x86_64|Linux-amd64) platform=linux-amd64 ;;
        *) fail '暂不支持此系统或处理器，需要 Apple 芯片的 macOS 或 x86_64 Linux。' ;;
    esac
    bin=$dir/sprout
    [ ! -L "$bin" ] || fail '安装位置是符号链接，已取消。'
    if [ -e "$bin" ]; then
        [ -f "$bin" ] && [ -x "$bin" ] || fail '安装位置已被占用。'
        set -- update
        if [ -n "$version" ]; then set -- "$@" --version "$version"; fi
        if [ -n "$base" ]; then set -- "$@" --release-url "$base"; fi
        if [ "$start" = no ]; then set -- "$@" --no-start; fi
        exec "$bin" "$@"
    fi
    while [ "${base%/}" != "$base" ]; do base=${base%/}; done
    case "$base" in
        '') fail '未设置发布地址' ;;
        https://?*) ;;
        http://*) loopback_url "$base" || fail '非回环发布地址必须使用 HTTPS。' ;;
        *) fail '发布地址无效。' ;;
    esac
    case "$base" in *'@'*|*'?'*|*'#'*|*[[:space:]]*) fail '发布地址无效。' ;; esac
    manifest_dir=$(release_dir "$base" "$version")
    mkdir -p "$dir"
    tmp=$(mktemp -d "$dir/.sprout-install.XXXXXXXX")
    trap 'rm -rf "$tmp"' EXIT
    trap 'exit 1' INT TERM HUP
    fetch "$manifest_dir/manifest.json" "$tmp/manifest"
    # Release fields are plain ASCII. Reject escapes and unexpected tokens
    # instead of evaluating manifest text as shell input.
    fields=$(LC_ALL=C awk -v key="$platform" '
        {raw=raw $0}
        function field(s,name, pattern,v) {
            pattern="\"" name "\":[^,}]*"
            if (!match(s,pattern)) exit 1
            v=substr(s,RSTART+length(name)+3,RLENGTH-length(name)-3)
            gsub(/^"|"$/,"",v)
            return v
        }
        END {
            gsub(/[[:space:]]/,"",raw)
            if (!match(raw,"\"" key "\":\\{[^}]*\\}")) exit 1
            entry=substr(raw,RSTART,RLENGTH)
            print field(raw,"version"),field(entry,"file"),field(entry,"size"),field(entry,"sha256")
        }' "$tmp/manifest") || fail "清单缺少 $platform 或格式有误。"
    read -r release file size digest <<EOF
$fields
EOF
    [ -z "$version" ] || [ "$version" = "$release" ] || fail '版本不匹配。'
    [ "$file" = "sprout-$platform" ] || fail '文件名无效。'
    [ "${#digest}" = 64 ] || fail '校验值无效。'
    [ -n "$release" ] || fail '版本号无效。'
    asset_dir=$(release_dir "$base" "$release")
    fetch "$asset_dir/$file" "$tmp/sprout"
    [ "$(wc -c <"$tmp/sprout" | tr -d ' ')" = "$size" ] || fail '程序大小不符。'
    if command -v sha256sum >/dev/null 2>&1; then
        sum=$(sha256sum <"$tmp/sprout")
    else
        sum=$(shasum -a 256 <"$tmp/sprout")
    fi
    [ "${sum%% *}" = "$digest" ] || fail 'SHA-256 校验失败。'
    chmod 755 "$tmp/sprout"
    info=$("$tmp/sprout" version --json)
    case "$info" in *"\"version\":\"$release\""*) ;; *) fail '程序版本不匹配。' ;; esac
    if [ -n "$listen" ]; then "$tmp/sprout" init-listen "$listen"; fi
    ln "$tmp/sprout" "$bin" || fail '安装位置已被占用。'
    printf 'Sprout %s 已安装到 %s\n' "$release" "$bin"
    case ":$PATH:" in
        *":$dir:"*) ;;
        *) quoted=$(printf '%s' "$dir" | sed "s/'/'\\\\\\\\''/g")
           printf "可将这一行加入 shell 配置文件\nexport PATH='%s':\"\$PATH\"\n" "$quoted" ;;
    esac
    if [ "$autostart" = ask ]; then
        autostart=$yes
        if [ "$yes" = no ] && ( : </dev/tty ) 2>/dev/null; then
            printf '登录时自动启动 Sprout？[Y/n] ' >/dev/tty
            if IFS= read -r answer </dev/tty; then
                case "$answer" in ''|y|Y|yes|YES) autostart=yes ;; esac
            fi
        fi
    fi
    if [ "$autostart" = yes ]; then
        "$bin" autostart enable --no-start || printf '未能开启自动启动，可稍后运行 sprout autostart enable。\n' >&2
    fi
    if [ "$start" = yes ]; then
        "$bin" start --json=false
        printf '打开上面的地址，按引导完成设置。以后可用 sprout ui 打开。\n'
    else
        printf '运行 sprout start 启动，或用 sprout ui 打开。\n'
    fi
}
install_sprout "$@"
