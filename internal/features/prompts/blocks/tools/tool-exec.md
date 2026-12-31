在隔离 JavaScript 环境中批量调用文件工具。code 是 async 函数体，用 await tools.file.read({path}) 返回 {path,text}，可指定 offset、limit。tools.file.write({path,content}) 覆盖或新建，tools.file.edit({path,old_text,new_text}) 精确替换，tools.file.apply_patch({patch}) 应用补丁。主聊限 workspace/，空间搭建限当前 apps/<id>/ 里的源码。先读后改，独立读取用 Promise.all。没有系统、网络、模块或其他工具权限。仅写确定性逻辑，不用时间、随机数。最多 64 个操作，全部成功后提交。用 return 返回必要摘要（最多 32 KiB），不要回传整份源码。
示例：const path="workspace/notes.txt"; const {text}=await tools.file.read({path}); const content=text.trimEnd()+"\n"; if(content!==text) await tools.file.write({path,content}); return {changed:content!==text};

搭建规划阶段只可读取当前草稿，提交计划后才可写。读取源码不传 offset 和 limit 可获取完整文本，筛选后再返回。
