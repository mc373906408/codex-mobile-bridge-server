# Codex Mobile Bridge Server

为[桌面网关](https://github.com/mc373906408/codex-mobile-bridge)和[手机 App](https://github.com/mc373906408/codex-mobile-bridge-app)提供云端中转、账号管理和可选的推送服务。
它不是聊天客户端；手机直接连接桌面网关时，不需要部署这个服务。

## 选择部署模式

| 模式 | 适合谁 | 账号方式 |
| --- | --- | --- |
| `selfhost` | 自己或小团队使用，推荐从这里开始 | 管理员创建用户名和密码，不检查托管服务天数 |
| `hosted` | 向用户提供托管服务 | 先验证邮箱验证码，再设置密码注册；支持服务天数兑换，需要配置 SMTP |

两种模式使用同一套服务。第三方推送默认关闭，配置好对应凭据和客户端后再启用。

云连接采用 [VNT 应用通道](docs/vnt.md)，手机、桌面与服务器须同步升级。手机在 VNT 可靠流上继续使用 Noise 和桌面授权。VNT 自动选择直连或 VNTS 中继，公网仅需原有 HTTPS 端口。升级保留数据库、账号和配对密钥；收到针对当前身份的到期、撤销或禁用结果时关闭连接。

官方 [Web 入口](docs/web-client.md) 与客户端 API 共用 `https://bridge.apijr.xyz`。自建可在独立 HTTPS 地址启用 Web 入口，两种方式都直接透传在线桌面的现有网站。无需逐浏览器批准，网页更新只需更新桌面端；Web 内容由云端代理处理，手机加密中继保持独立。

官方 [独立域名配置](docs/personal-site.md) 在 TCP 443 提供开发日志、云 API 与普通账号网页、独立管理入口。备案材料须与实际运营范围一致。

## 快速部署

准备 Linux 服务器、Docker Engine、Compose 2.24.4+ 和 Python 3.11+，并将域名指向服务器。
以下命令仅用于全新部署，请把 `relay.example.com` 换成自己的域名：

```sh
git clone https://github.com/mc373906408/codex-mobile-bridge-server.git
cd codex-mobile-bridge-server
python3 -B scripts/init_deployment.py --domain relay.example.com
```

按[证书签发和续签](docs/tls.md)准备公网证书，按 [VNT 配置](docs/vnt.md)签发内部证书，再以选定的 Compose 配置启动。

1. 打开 `https://relay.example.com/admin`，使用 `admin/admin` 首次登录。
2. 先修改为新的强密码并重新登录，再进入管理台。也可在初始化时使用 `--admin-login operator`，由脚本生成独立初始密码并保存到 `.local/secrets/admin_password`。
3. 自部署模式下，在后台创建用户，再让桌面端和 App 使用同一服务器地址登录。

首次登录需修改管理员密码。后台只允许管理员登录，普通用户通过客户端使用服务。

管理台支持搜索和分页浏览全部用户，在用户行选择“管理设备与会话”后查看其桌面、手机、绑定及登录记录，并逐项撤销。设备批准仍在桌面完成；管理操作和授权变更的审计包含受影响账号与前后状态。

托管模式下，可在已验证且未停用的普通用户行点“充值”，也可勾选多人后点“批量充值”。“全选可充值用户”覆盖当前搜索结果的所有分页，每批最多 500 人。超过上限时请缩小搜索范围或手动勾选。

- “增加天数”默认 30 天，可填 1–3650 天。未到期从原有效期顺延，已过期或未激活从服务器当前时间起算。
- “充至指定日期”把未激活或有效期较早的账号补到目标日北京时间 23:59:59。已达到或超过该时刻的账号自动跳过。确认前显示预计人数，完成后显示实际人数。

可填写整批备注。整批回执、有效期变更和审计一并提交。响应未确认时选择“核实本次充值”，使用同一请求核对结果。充值仅适用于托管模式。

首页、登录、首次改密、密码重置及管理台使用统一的蓝色控件与无衬线字体，支持系统深浅色和手机布局。

初始化脚本不会覆盖已有配置。升级或恢复时不要重新初始化，先按[部署文档](docs/deployment.md)备份。

### 查看服务状态

```sh
docker compose ps
docker compose exec -T server /bridge-server healthcheck
```

## 托管模式与兑换码

使用 `hosted` 前，先配置 SMTP 邮件服务，再按[部署文档](docs/deployment.md#2-hosted-and-push-opt-ins)启用对应的 Compose 配置。
管理员负责生成、导出和撤销兑换码；用户在桌面端兑换服务天数，不会因此获得设备配对权限。

`hosted` 管理后台还提供[注册体验活动](docs/deployment.md#registration-trial-campaigns-hosted-only)。升级会预建“邮箱注册 7 天体验”草稿；管理员保存并启用后，符合活动时间和名额的新账号在完成邮箱验证注册时自动获赠。草稿、待开始或进行中的活动同时只能有一期，启用后规则固定，结束不可恢复；已有账号不补发，已发放的有效期不会因活动结束缩短，兑换码可继续顺延。默认草稿不发放服务。

Android/iOS 云推送是可选功能，需要匹配的服务端凭据、客户端配置和用户同意；配置完成不代表通知已经送达。

## 安全与版本提醒

- 使用 HTTPS，不要将 PostgreSQL 或内部后端端口暴露到公网。
- 建议通过 VPN 或 IP 白名单限制管理入口；只更换端口不能代替访问控制。
- 不要上传 `.local/`、密码、推送密钥或数据库备份；备份数据库时也要单独保留 `data_key`。
- 项目仍在开发。真实设备兼容、推送送达和正式发布需要分别验证，不能只以构建成功为准。

## 更多说明

- [部署、邮件配置与备份恢复](docs/deployment.md)
- [实现状态与验证范围](docs/implementation-status.md)
- [全局架构、授权逻辑与范围审查](.agents/notes/implemented/architecture/2026-11-03-server-architecture-and-scope-audit.md)

许可证：[GNU AGPLv3（仅第 3 版，AGPL-3.0-only）](LICENSE)，版权与适用范围见 [NOTICE](NOTICE)。第三方组件保留各自许可证。

修改本服务并提供网络访问时，应按 AGPLv3 第 13 节向远程用户提供相应版本的对应源码，并将网页页脚的源码链接指向该版本。AGPLv3 允许商业使用；此前按 MIT 发布的版本仍保留原有授权。
