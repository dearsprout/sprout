一次提交多个文件的补丁。patch 使用下列格式，各行保留首字符，空格表示上下文，- 删除，+ 新增，多个区块分别以 @@ 开始。每段原文须唯一，保留缩进。修改已有文件先读取最新版本。仅工作区允许 *** Add File:、*** Delete File: 和 Update 后的 *** Move to:，移动目标必须未占用。删除和移动限前台交互会话。主聊路径以 workspace/ 开头。空间搭建只更新当前草稿允许修改的源码，路径可直接写 index.html。任一区块冲突则整批不写。
*** Begin Patch
*** Update File: workspace/example.txt
@@
 heading
-old
+new
*** End Patch