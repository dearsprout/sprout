# Web 工件

`webassets` 仅封装 Web 构建产物供服务端嵌入。Web 构建配置使用此固定输出路径，本轮不改客户端配置。HTTP 路由和传输逻辑已归 `internal/transport/http`，本目录没有旧服务兼容实现。
