# Agent Note: 云目录通过 WebSocket 通知变化

Status: implemented

## Problem

手机每三秒重新读取电脑目录，重复进行认证、数据库读取和状态投影。200 人使用多个 App 时，这些没有变化的读取仍按设备数量增长。线上 1024 条连接上限由用户明确要求暂不调整。

## Decision

增加按手机安装身份隔离的目录 WebSocket，只发送失效信号，目录内容和授权仍通过原有认证读取核验。上线、离线、配对及权限写入触发通知，单个订阅只保留一个待处理信号；重连先重新读取目录。维持现有授权复查和撤销语义，退出和后台释放订阅。新三端配套升级，缺少订阅能力时不回退旧轮询。

`GET /v1/ws/directory` 使用设备 Bearer 凭据和 `bridge-directory-v1` 子协议，只接受原生客户端，拒绝 Origin 和查询参数。每个前台手机安装维持一条目录控制连接，重复安装订阅替换旧连接；连接计入既有 `MaxConnections`，配置值不调整。单个待处理失效信号限长，事件固定为 `{"kind":"changed"}`，不携带聊天或授权数据。

订阅先登记再复查身份，账号、会话或设备撤销会取消连接。每 30 秒复查设备、资格和在线租约并发送 Ping；资格期限会缩短下一次复查等待。配对请求和桌面会话到期使用最近期限定时失效，避免为等待到期反复读取完整目录。查询、写入与 Ping 均有超时，Hub 关闭清理所有订阅。

桌面网关通过 `X-Bridge-Events: directory-v1` 在已有 `/v1/ws/gateway` 订阅本账号的 `{"kind":"directory_changed"}`。该队列只保留一个待发送通知，文本与既有二进制记录和 `access_changed` 分开；不为桌面占用额外 WebSocket。配对、撤销、在线变化和推送端点实际变更触发失效，重复注册和在线租约续期不主动发信号。最近配对、手机会话及在线租约到期由定时器发出变化；[手机在线语义](../bug-fix/2026-11-20-mobile-presence.md)的 60 秒租约与 45 秒中继活跃窗口保持不变。该扩展使用现有数据，无迁移。

生产部署只替换服务端镜像，沿用原有 Nginx、PostgreSQL、P2P、证书、凭据和 1024 连接预算，不新增数据库迁移。200 人容量与公网带宽仍需独立压测。

## 当场审计

- [持久中继](2026-11-05-persistent-relay-v2.md)：部分扩展目录通知，保留 Noise、有界队列、授权复查与未知写入不重放。
- [手机在线语义](../bug-fix/2026-11-20-mobile-presence.md)：延用窗口与权限区分，改为变化后通知桌面刷新。
- [服务端职责](2026-11-03-server-architecture-and-scope-audit.md)：部分扩展单进程在线路由；不引入多节点或数据库内聊天正文。
- 活跃记录无同目标提案需要拒绝或归档。

## Alternatives considered

- HTTP/3、QUIC 能改善部分弱网传输，但不减少定时查询；本次复用 WebSocket 技术栈。
- 仅延长轮询间隔改动较小，但同时延迟目录与授权变化，因此新服务器使用事件通知。
- MQTT 可统一主题分发，但额外 Broker 不减少必须保留的授权核验和内容读取；用户选用现有 WebSocket 技术栈，项目没有新增 MQTT 依赖。

## Testing

隔离的 PostgreSQL 18 回环测试库运行 `go test -race ./internal/relay ./internal/api ./internal/store`，三个包通过，`go vet ./...` 通过。新增目录回归验证真实 WebSocket 初始失效、账号隔离、空闲无事件、配对到期、桌面会话到期和撤销断开；Hub 单测验证 1000 次失效合并为一个待处理信号、关闭取消及目录与两类中继共用连接预算。末次新增到期和容量断言后定向 race 回归通过，日志在 `/tmp/bridge-events-go.log`、`/tmp/bridge-directory-final.log`。

桌面扩展的 Go race 三包通过；真实网关 WebSocket 用例连续三次核对账号隔离、在线到期、推送端点幂等更新以及同一连接内文本信号与二进制转发共存。日志在 `/tmp/bridge-desktop-events-go-final.log` 与 `/tmp/bridge-desktop-events-go-protocol.log`。桌面扩展仅通过源码验证，尚未部署。

统一订阅的云网页请求沿用现有 Web 反代。`internal/webproxy/hub_test.go` 使用真实 WebSocket 验证带 JSON 订阅条件的 POST 能持续转发 SSE，响应未结束时浏览器可读，取消只影响对应逻辑流。隔离 PostgreSQL 上 `relay`、`api`、`store`、`webproxy` 的竞态测试通过，`go vet ./...` 通过。

2026-11-29 23:05（北京时间），`124.70.177.254` 通过 XTerminal 切换为 `bridge-server:events-20261129-0ef1f354e217`。切换前加密备份在隔离 PostgreSQL 恢复成功，新程序通过恢复库健康检查，7 条迁移与生产一致。切换后运行二进制摘要与构建快照一致，10 张受保护表的记录数与摘要一致（手机表不比较动态在线时间），Nginx、数据库、P2P 容器的身份和启动时间未变。公网 TLS 下 `/readyz` 返回 200，能力接口声明 `bridge-directory-v1`，无凭据的升级请求返回 401，查询参数返回 400。旧镜像、Compose、回退脚本和证据保留在服务器部署目录；本地构建与交付清单在 `.tmp/event-deploy-20261129/`。

## Consequences

目录业务读取改为首次连接和变化后触发，代价是每个前台安装多一条控制连接，以及持续的授权复查和在线维护。当前中继和事件路由仅单进程；通知不是授权凭据，断线后的失效信号不能作为重放业务写入的依据。

官方云端已发布新协议，公网能力接口显示 APNs 尚未启用；尚未进行真机订阅、APNs 投递或 200 人多设备压测。后续以每人实际连接数、事件频率、数据库负载和公网带宽复核 1024 预算。
