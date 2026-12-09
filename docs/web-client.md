# 云账号 Web 访问

官方入口为 `https://bridge.apijr.xyz`，与 API 共用云域名；管理台单独使用 `https://admin.apijr.xyz`。先在桌面云服务中开启“允许网页访问本电脑”，浏览器再使用同一云账号登录并选择在线电脑，无需逐个批准浏览器。桌面网页许可默认关闭，独立于手机权限；关闭会断开网页通道。托管账号仍须有有效服务天数；自部署按现有账号规则使用。

云端只保存登录和电脑列表页面。`/d/{gateway_id}/` 的 HTML、脚本、样式、字体、预览和 API 均由所选桌面当前的私有 HTTP 服务返回。更新桌面网页后刷新浏览器即可看到新版本；无需向云端导出聊天网页。电脑离线时，其网站不可用，列表显示离线；桌面在线但网页通道未就绪时提示检查桌面网页访问设置或版本，不将通道离线推断为用户拒绝。

云入口的页头和 favicon 共用内嵌的 `internal/api/web/web_client_icon.png`，原样取自桌面 `v2.2.2` 的 [`web/icon-ui.png`](https://github.com/try2love/codex-mobile-bridge/blob/4fff15109d6a67d88e42c9577a76db5f843e0ea8/web/icon-ui.png)（AGPL-3.0-only）。更新图标时同步替换嵌入资源和 `TestWebClientBrandIcon` 的来源摘要；部署后仍使用 `/_bridge/icon.png`，不依赖在线桌面或外部图片。

电脑卡片保留登记时的自定义名称。旧登记名为 `Desktop` 时，网页通过该电脑已允许的 Web 通道读取系统名称并更新显示，无需退出重登；读取失败保留原名称和连接入口。该请求只读取名称，不打开或恢复聊天，不更改服务器设备记录；离线或未开放网页访问的电脑仍可能显示旧默认名。

离线电脑的卡片旁提供“删除”。确认后，该电脑从云设备列表移除，旧设备凭据和相关手机配对失效；电脑上的聊天和文件保留。桌面仍在线但未开启网页访问时不显示删除。服务端在删除时重新核对在线状态，并阻止同一设备在删除事务中重新接入；已重新上线的电脑返回提示并保留。服务天数已到期的账号仍可清理离线电脑。若网络中断导致删除结果不确定，页面通过重新读取列表核对，不自动重发删除。

## 连接与信任

浏览器使用 HTTPS，云端通过独立 VNT 可靠流向桌面传送 `bridge-web-proxy-v1`；认证入口复用 WSS 443。云服务会处理聊天与文件明文。网页会话不创建手机安装记录、不授予手机绑定权限。手机在另一 VNT 作用域中保留 Noise、桌面批准和自动直连／VNTS 中继。原业务 WebSocket 入口返回 426，不能回退到旧转发。配置见 [VNT 云传输](vnt.md)。

浏览器 Cookie 为 HttpOnly、Secure、SameSite=Strict，只有 `web_client` 用途会话可用。Cookie 不按端口隔离，服务端使用独立 Cookie 名称、精确 Host、Origin、CSRF 和用途检查。管理员 Cookie、普通 Web Cookie、原生 Bearer 互不替代。转发层不维护业务接口白名单或黑名单，桌面 HTTP 处理器校验各接口的权限和能力；目标限定为所选桌面的相对路径。转发不携带浏览器 Cookie、Authorization 或桌面登录凭据。

目录清理使用 `DELETE /_bridge/gateways/{id}`，要求同源 Web Cookie 与 `X-CSRF-Token`，不接受正文、查询参数或编码后的设备路径。只操作当前账号拥有的电脑，成功回执为 `{"deleted_gateway_id":"<id>"}`；在线或正在删除时分别返回 HTTP 409 `gateway_online` / `gateway_delete_pending`。删除复用现有撤销与审计事务，保留设备撤销记录，不物理删除数据库中的身份。

Web 会话最多 12 小时，退出、禁用、撤销及服务到期取消相关请求。桌面切换云账号或关闭时销毁内部 Web 会话。终端使用既有 HTTP 轮询；聊天保留 SSE。中断的写入不自动重放。单次文件/上传上限 20 MiB，每浏览器会话 8 个请求、每桌面 64 个请求；超过 1 MiB 的传输每浏览器 1 个、每桌面 2 个，按 `BRIDGE_BYTES_PER_SECOND` 对 Web 通道节流。

沙箱预览仍使用固定 HTML 壳和 CSP。图表壳内只内嵌桌面白名单中的两个固定脚本，并赋予随机 nonce，避免依赖沙箱子资源无法携带的 Strict Cookie。草稿和偏好按云账号、电脑分开存储。

## 自建部署

服务端、桌面和手机须同步升级。数据库迁移 `004_web_client_sessions.sql` 保存网页会话用途，`008_transport_scopes.sql` 增加独立加密传输作用域；两者不删除账号或设备。`BRIDGE_WEB_ORIGIN` 默认为空，即关闭此入口。

自建可追加 `deploy/compose.web.yaml` 发布独立 Web 端口。`BRIDGE_WEB_HTTPS_PORT` 默认 18787，可保留原端口；`BRIDGE_WEB_DOMAIN` 默认为主域名，有独立 Web 域名时同时设置该值与精确的 `BRIDGE_WEB_ORIGIN`。Nginx 将两个宿主机端口映射到同一 HTTPS 监听器，保留带端口的 Host，由 Go 精确分流。证书需覆盖所有域名；签发、升级与导入见[部署](deployment.md#3-start-and-observe)与[证书手册](tls.md)。

```sh
docker compose -f compose.yaml -f deploy/compose.web.yaml config --quiet
docker compose -f compose.yaml -f deploy/compose.web.yaml run --no-deps --rm https nginx -t
```

所有 Compose 操作都保留该实例的其他 overlay。升级后核对能力返回准确的 `web_client.origin`、两个入口的 TLS、普通用户仅列出自己的电脑、退出后旧请求失败，以及原手机配对仍正常。不重新初始化数据库或替换 `data_key`。

## 历史部署验证

生产 18787 已于 2026-11-07 启用，2026-11-08 复核外网 HTTPS、原 8787 能力接口、服务端与数据库健康状态，以及原账号和设备记录保留。本机 Windows 网关更新后，用户在 Edge 使用现有云账号登录，已成功打开在线电脑的原桌面网站、真实聊天列表及当前聊天内容，无需逐浏览器批准。

2026-11-10 已部署 `http-forwarding-20261110-d35a7a5`，移除转发层方法清单并支持非 GET/HEAD 正文和 HEAD 响应语义。公网两个入口的证书、健康和登录页验证通过；未登录的 PATCH/HEAD 桌面请求返回 401，跨 Origin 仍返回 403。数据库结构不变，账号/设备等持久记录摘要一致；原数据库、HTTPS、P2P 容器保持运行，桌面和 Lenovo 手机已重新连接并读取聊天列表。详情见[通用转发记录](../.agents/notes/implemented/architecture/2026-11-10-http-forwarding-without-route-policy.md)。

2026-11-08 入口页改为与桌面原版网页一致的字体、蓝色按钮、圆角控件和深浅色风格；登录后仅显示账号与电脑卡片，离线和空列表有明确提示。独立入口样式不影响管理后台。改版已部署，完成实际账号、原版网页连接及桌面/390px 手机宽度的浏览器验证。

未登录访问电脑目录与桌面 API 返回 401，跨 8787 Origin 请求 Web 会话接口返回 403。生产写入、审批、上传下载和手机真机连接未在此轮实际操作中验证；相应协议与合成场景测试范围见决策记录。旧版桌面必须更新后才能提供此入口。

## 开发验证

Go 集成测试必须设置指向隔离 PostgreSQL 的 `BRIDGE_TEST_DATABASE_URL`，否则数据库用例会跳过。运行 `go test ./...` 和 `go vet ./...`。

端到端夹具：先运行固定版本 VNTS，准备回环 HTTPS 证书和带 `test-fixture` 特性的独立 helper。`BRIDGE_VNT_FIXTURE_CERT`、`BRIDGE_VNT_FIXTURE_KEY` 配置 API 回环证书，`BRIDGE_VNT_FIXTURE_TARGET`、`BRIDGE_VNT_FIXTURE_UPSTREAM_CA` 配置回环 VNTS 地址和证书，`BRIDGE_VNT_FIXTURE_HELPER` 配置 helper 路径，`BRIDGE_VNT_TEST_CERT_SHA256` 固定测试证书。测试 helper 不可用于生产。在服务端运行 `go run ./internal/webproxy/testdata/fixture.go <私有临时目录>/fixture.json`，它绑定回环 18878/18879，创建独立测试 schema 和两个合成桌面；在桌面仓库运行 `python -B tests/browser/cloud-web-fixture.py <同一文件>`，再运行 `playwright test -c tests/browser/cloud-web.config.cjs`。需要 Chromium/WebKit；本机可设置 `CMB_CHROMIUM_CHANNEL=msedge` 使用已安装 Edge。夹具含临时设备令牌，禁止提交或上传。运行结束后停止夹具并清理其测试 schema/数据库。

复现生产 HTTP2 并发时，同时设置 `BRIDGE_WEB_FIXTURE_CERT`、`BRIDGE_WEB_FIXTURE_KEY`，Go 夹具在固定回环 18879 启用 TLS/HTTP2。桌面夹具可追加 `--request-delay-ms 500`；浏览器测试设置 `CMB_CLOUD_WEB_TLS=1`，仅为这个回环测试地址允许本机测试证书，并断言实际使用 h2。保留生产每网页会话八路限制；无延迟 HTTP/1.1 的结果不能证明启动预加载不会触发限流。此开关只属于 testdata 夹具，生产配置、证书与 API 不变。

线协议见 [account-Web 协议](../protocol/web-proxy-v1.md)。

对上述 Nginx 一次性检查命令，`run --rm` 仅适用于 HTTPS 服务尚未运行的阶段。服务已经运行时，在相同 Compose overlay 上使用 `exec -T https nginx -t`，避免第二个容器与当前代理争用固定地址。
