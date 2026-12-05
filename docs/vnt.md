# VNT 云传输

手机与桌面通过 VNT 可靠流运行既有 Noise 和请求协议。浏览器通过 HTTPS 登录 Bridge 网页服务，由云端 VNT 节点访问桌面现有网页；桌面保留独立的网页访问开关。账号、设备、绑定和订阅仍由 Bridge 管理。每个手机绑定，以及每个浏览器登录会话与桌面的组合，分别使用独立的 VNT 分组。应用通道没有虚拟网卡、系统路由或通用端口转发。

`/v1/capabilities` 声明 `transport.protocol=vnt-v1`、`transport.control=bridge-control-v1`、`transport.web` 和 `transport.enabled`。原有业务中继入口要求升级（HTTP 426，`protocol_upgrade_required`）。控制 WebSocket 处理目录、权限、传输准备和定型通知请求。原业务协议的授权、取消、背压和未知写入不重放规则继续适用。

`notification_feed=bridge-notifications-v1` 声明专用任务通知接口。手机按当前有效绑定通过 HTTPS 读取密文快照、标记已读，通过 SSE 接收变化；无需创建 VNT 作用域。桌面在控制连接声明 `X-Bridge-Notifications: bridge-notifications-v1` 后可应答，服务端只短时转交密文。

有效手机绑定声明 `bridge-probe-backoff-v1`。手机在使用中继时申请一轮，桌面响应；每轮之间依次等待 1、2、4、8、16、32、60 分钟，之后保持一小时。截止时间跨重连和重启保存，等待与探测期间 VNTS 继续承载业务。待批准配对和网页使用中继。详见[打洞退避](../.agents/notes/implemented/architecture/2026-12-05-vnt-probe-backoff.md)。

## 部署

基准 Compose 需要独立的内部 VNTS TLS 证书。首次部署和现有服务升级均可在部署目录中执行以下命令；已有证书目录时命令停止，升级无需重新运行账号和数据库初始化。容器内的固定地址是 `wss://vnts:29872`。

```sh
umask 077
mkdir .local/vnts && \
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 365 \
    -subj /CN=vnts -addext subjectAltName=DNS:vnts \
    -keyout .local/vnts/key.pem -out .local/vnts/cert.pem && \
  chmod 0444 .local/vnts/cert.pem .local/vnts/key.pem
```

保留目录权限 `0700`。VNTS 容器可见证书和私钥；Go 容器只挂载证书。部署者也可以用 `BRIDGE_VNTS_TLS_ROOT` 指定独立目录。轮换时先准备新文件，在同一窗口重建 VNTS 和 Go 容器并检查中继。公网证书仍按 [TLS 手册](tls.md) 管理。

`compose.yaml` 只把 Go 和 VNTS 接入内部 `transport` 网络。VNTS 仅监听内部 WSS，没有主机端口、管理界面或持久存储。Go 仅向部署配置指定的地址连接，在认证后验证首个注册帧和后续数据包的身份、目的、大小及速率。网页 helper 通过公开 API 域名连接相同的认证入口，因此服务器容器也需要能通过该域名访问 HTTPS 入口。

`deploy/vnts/Dockerfile` 使用 [VNTS v2.0.9](https://github.com/vnt-dev/vnts/releases/tag/v2.0.9) 的 Linux x86_64 musl 发布文件，校验 SHA-256 `a62e00373e40044cc9f6ed63502962c0009a32ad3b29c48bd1df4b493bec7998`。`third_party/bridge-vnt` 保留独立 VNT 应用核心许可证和摘要。镜像不下载任何远程桌面界面或系统代理。

升级前在隔离的备份库验证迁移。迁移 008 保留原加密作用域，为已有绑定补充打洞档位、截止时间与本轮状态。验证公网能力、VNTS 中继、网页和移动端；通知和打洞退避需要匹配的桌面和手机版本。
