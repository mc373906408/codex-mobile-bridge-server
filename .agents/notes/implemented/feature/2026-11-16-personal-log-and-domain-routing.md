# Agent Note: 个人开发日志与独立域名入口

Status: implemented

## Problem

用户正在为 apijr.xyz 办理个人网站备案，要求 www.apijr.xyz 展示名为“自研工具开发日志”的静态页面，bridge.apijr.xyz 提供云服务，admin.apijr.xyz 提供管理后台。当前 Go 服务将管理台和原生 API 放在同一 Origin，普通账号网页又要求独立的 Web Origin，直接增加反向代理域名会被精确 Host 与 CSRF 检查拒绝。

## Decision

日志页使用 `site/personal-log/` 中的静态 HTML、CSS 和 SVG，只记录能从项目现状核实的开发主题。整理日期与功能上线日期区分；页面不虚构备案编号、作者实名、审批状态或运营性质。`scripts/build_personal_site.py` 在备案编号取得后生成带真实编号和官方查询链接的独立部署副本，拒绝覆盖已有目录；生产参数缺少 ICP 编号时，在创建目录前失败。

服务端使用可选 BRIDGE_ADMIN_ORIGIN，通过独立管理 mux 与精确 Origin 校验提供管理入口。未配置时保留原管理台路径。配置独立管理入口后，允许云账号 Web 与原生 API 共用 bridge 域名：`/`、`/_bridge/`、`/d/` 处理网页，原生 `/v1/` 与密码重置页继续由原处理器处理。管理 Cookie 与首次设置 Cookie 仅在管理 authority 接受；管理与 Web 会话用途继续独立。

`deploy/nginx/personal-site.conf.template` 与 `deploy/compose.personal-site.yaml` 描述标准端口布局。www 只读取生成的静态目录；云服务和管理台代理到 Go 服务，不改写 Host 或 Origin。裸域保留路径和查询参数跳转到 HTTPS www，页面不根据访客或审核来源切换。现行代理和只开 443 的切换见 [Nginx 与证书方案](../../implemented/architecture/2026-11-24-nginx-acme-ingress.md)，实际备案边界见[部署文档](../../../../docs/personal-site.md)。

页面实现与备案适格性分别核实。个人备案材料须如实包含实际用途；静态首页不能证明同一域名下的注册、兑换、充值或托管服务符合个人备案要求。当前产物是本地预览与部署材料，未开放公网端口、替换生产镜像、迁移 Origin 或宣称备案通过。

## 记录归属

已按域名、静态、Caddy、备案和 Web Origin 检索 proposed、implemented、rejected 中的活跃记录。

- [云账号 Web 入口](../../implemented/feature/2026-11-07-cloud-web-proxy.md)：部分重叠，本篇扩展域名分配；保留原普通账号会话、桌面许可、HTTP 透传和原独立入口兼容性。
- [管理台部署](../../implemented/process/2026-11-11-cloud-console-deployment.md)：部分重叠，沿用秘密与既有数据保护边界；本篇不新增数据库迁移。
- [通用 HTTP 转发](../../implemented/architecture/2026-11-10-http-forwarding-without-route-policy.md)：无关，本篇划分站点入口，不重新引入桌面转发方法或业务接口清单。
- 未发现个人日志或备案页的重复提案，无需删除或归档旧记录。

## Alternatives considered

- 只在代理中改写 Host 和 Origin 能少改应用，但会把独立浏览器域名伪装成原入口，破坏应用的精确 Origin 与 Cookie 边界，因此采用显式管理 Origin。
- 每个域名运行一个 Go 服务可沿用旧配置，但重复在线中继和后台任务进程，现有单进程 Hub 也不能共享在线路由，因此使用同一进程的独立路由。

## Testing

2026-11-16 使用独立 PostgreSQL 18.1 回环实例运行 `go test -json -count=1 -p 2 ./...`，159 个测试事件通过、0 失败、0 用例跳过；testutil 包没有独立测试。回归覆盖旧两入口与新共用入口、精确 Host、管理员首次改密和登录、普通账号与原生 Bearer、跨 Origin 拒绝、管理 Cookie 不能用于云 API，以及原中继、管理和 Web 代理行为。`go vet ./...` 与 Linux amd64 静态构建通过。

Python 4 项构建检查覆盖预览无虚构备案号、生产缺号或非法内容拒绝、编号与官方链接生成，以及保留已有目录。Caddy 2.10.2 的配置验证和 Compose overlay 合并检查通过。由正式配置适配出的回环 HTTP 夹具实际返回 www 首页／CSS／SVG 的 200、www 管理及能力路径的 404、裸域保留路径与查询的 301；首页 CSP、缓存声明和无 Set-Cookie 单独核对。

浏览器检查确认桌面、390px 与 320px 页面无横向溢出，标题和内容一致，页面没有表单或脚本。公安及 ICP 查询链接使用合成格式夹具验证，不冒用为真实批准编号；当前预览没有显示备案编号。工信部规则、华为云个人备案说明及阿里云个人备案流程于同日读取，来源链接保存在部署文档。

## Consequences

个人日志与管理入口可以分别维护，既有 Go 进程仍承载云服务，不增加共享 Hub 的多进程一致性问题。代价是增加可选管理 Origin、独立 mux 和部署配置；新共用入口必须同时配置独立管理域名，已有定制端口部署不能直接套用标准模板。

2026-11-16 只读检查时，三个新域名解析到既有云服务器，生产使用旧域名的 8787／18787、hosted 模式和定制证书，未监听 80／443。该轮没有核实实际接入范围，也没有投产。

正式上线仍需要真实备案与接入核验结果、对应证书和明确的迁移范围。云 API Origin 改变会改变客户端凭据作用域，迁移需计划客户端重新登录并核对 SMTP、P2P 及绑定原官方域名的购买图片接口。本地配置和 Linux 构建不代表这些生产事项已完成。
