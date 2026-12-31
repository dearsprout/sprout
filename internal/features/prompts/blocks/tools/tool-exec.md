在隔离 JavaScript 环境中批量调用文件工具。code 是 async 函数体，用 await tools.file.read({path}) 返回 {path,text,exists}，可指定 offset、limit。文件缺失时返回 exists:false、空 text 和提示，回执 missing 列出缺失路径；空文件的 exists 为 true。用 exists 判断，不能把缺失当成空文件。修改依赖读取结果时用 tools.file.read({path,required:true})，缺失可用 try/catch 处理，未捕获则整批停止。越权或编辑失败会终止整批，不提交暂存修改。tools.file.write({path,content}) 覆盖或新建，tools.file.edit({path,old_text,new_text}) 精确替换，tools.file.apply_patch({patch}) 应用补丁。主聊限 workspace/，空间搭建用当前草稿相对路径（如 index.html），也支持宿主给出的 apps/<build_id>/ 前缀。先读后改，独立读取用 Promise.all。没有系统、网络、模块或其他工具权限。仅写确定性逻辑，不用时间、随机数。最多 64 个操作，全部成功后提交。用 return 返回必要摘要（最多 32 KiB），不要回传整份源码。
多处定位示例（替换为已知文件和关键词）：
const {text}=await tools.file.read({path:"workspace/notes.txt"});
const lines=text.split("\n");
return lines.flatMap((s,i)=>/预算|人数/.test(s)?[[i+1,s.slice(0,160)]]:[]).slice(0,20);

静态空间只读 index.html，不探测 server.js 或 state.json。搭建规划时可读当前草稿源码、当前目录 . 和 _context/ 只读资料。技能材料用独立的 file.read。计划获准后才可写。不传 offset 和 limit 可获取完整文本。
