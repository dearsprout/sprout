# 文档解码

文档解码组件仅供 Go 文件服务调用，直接解析输入字节。

解析库固定为 `anydoc = 0.1.7`、`pdf-inspector = 0.1.8`、`calamine = 0.36.1`。完整依赖见 `Cargo.lock`。

```sh
sh scripts/build-document-reader
```

需要 Rust 1.88 或更高版本。产物是 `build/document-reader/release/sprout-doc-read`。完整构建按平台将其嵌入主程序。首次转换在实例私有目录写临时文件，校验 SHA-256 后原子发布，权限 0700。后续使用复核摘要和权限，损坏时重新释放，清理旧版本。使用 `--without-document-reader` 打包或直接运行 `go build ./cmd/sprout` 无需 Rust。未内置该组件时，文档读取在查询转换缓存前返回不支持，文本和图片读取仍可用。

协议：stdin 为原始文件字节，唯一参数是格式扩展名提示，内容识别优先；stdout 为一条 JSON，成功 `{"markdown":"..."}`，失败 `{"error":"encrypted|malformed|..."}`。不接收用户文件路径，不调用 shell，不继承服务凭据，不访问外部文档链接。上游 `to_markdown_bytes` 为内存解析入口。依赖 [MIT 许可](https://github.com/firecrawl/anydoc/blob/v0.1.7/LICENSE)，版本和供应链摘要保留在 Cargo.lock。

输入 32MiB、Markdown 输出 8MiB；Rust 活跃堆分配上限 512MiB，CPU 15 秒；Linux 另设 2GiB 地址空间限制。macOS 不支持此处有限 AS/DATA 上限，使用堆分配预算及解析库自身解压／嵌套等限制，不声称限制所有驻留内存或 mmap。Go 端两并发、20 秒总超时和有界输出；进程失败不产生已读凭证。图片型 PDF 无 OCR，错误返回不得冒称已读。

可复现验证：

```sh
# 将语料索引 document-corpus.json 放在语料目录下
SPROUT_TEST_DOC_READER="$PWD/build/document-reader/release/sprout-doc-read" \
SPROUT_TEST_DOC_CORPUS="$PWD/build/checks/document/corpus" \
go test ./internal/adapters/document/read ./internal/adapters/exec/files -run 'TestDocument|TestModelImage|TestModelDocument' -count=1 -v
```

公开语料固定 Git blob 摘要，原始素材不入库；12 件成功格式和 5 件错误／超限样本。PDF 比上游 anydoc 0.1.7 所带的 pdf-inspector 0.1.7 快照多保留删除线及脚注编号，测试明确只调整这两项版本差异。其他成功样本逐字比较上游输出。
