# QuickJS WebAssembly 运行件

`quickjs.wasm` 来自 `github.com/thehumanworks/codemode-go@v0.2.1` 的 `wasm/qjs.wasm`。SHA-256 为 `4479f4237861969b477b9dbd3b70b70d20ecaf90d459acf740035533ed262201`。[构建来源](https://github.com/thehumanworks/codemode-go/tree/v0.2.1/wasm)

该运行件使用 QuickJS-ng `d01ca4491fb24ccfeccb4c7394e28a3b21fd5986` 及 fastschema/qjs `v0.0.6` 的 C 封装。上游构建移除了 quickjs-libc 和文件模块加载器。Sprout 通过 Wazero 装载 WebAssembly，不为实例挂载文件系统或供应环境变量。

## MIT License

Copyright (c) 2017-2024 Fabrice Bellard  
Copyright (c) 2017-2024 Charlie Gordon  
Copyright (c) 2023-2025 Ben Noordhuis  
Copyright (c) 2023-2025 Saúl Ibarra Corretgé  
Copyright (c) 2025 Nguyen Ngoc Phuong and Contributors  
Copyright (c) 2026 Tomas Roda

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in
all copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL
THE AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN
THE SOFTWARE.
