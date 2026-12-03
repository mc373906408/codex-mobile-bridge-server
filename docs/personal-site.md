# 自研工具开发日志与域名部署

`site/personal-log/` 提供名为“自研工具开发日志”的个人开发笔记页面。页面使用静态 HTML、CSS 和本地 SVG，内容取自当前项目的连接授权、桌面网页资源和电脑名称机制；2026-11-16 是记录整理日期，不表示这些功能当天上线。

目标域名分配如下：

| 访问地址 | 内容 | 处理方式 |
| --- | --- | --- |
| `www.apijr.xyz` | 自研工具开发日志 | Nginx 只读取静态目录 |
| `apijr.xyz` | 跳转到 www | 保留路径和查询参数的固定 HTTPS 跳转 |
| `bridge.apijr.xyz` | 云 API、普通账号网页登录与电脑目录 | 同一 Go 服务按既有路径处理 |
| `admin.apijr.xyz` | 管理员登录与管理后台 | 精确管理 Origin、独立路由和管理 Cookie |

## 备案范围与实际用途

这套页面与部署配置不等于个人备案已经获批。备案按主办者住所所在地省级通信管理局及接入商的规则办理，需要真实的主办者信息、域名实名信息、网站用途和接入信息。网站首页名称须与申报名称一致；“自研工具开发日志”仍需由对应管局和接入商确认。

依据工信部《非经营性互联网信息服务备案管理办法》第五条、第七条、第十三条和第十六条，须先履行备案手续，真实申报，并在网站开通时于首页底部中央展示备案编号和官方查询链接。需要核实的是实际域名下提供的内容，不能只将 www 改成个人日志，便假定 bridge 或 admin 下的实际服务也适用个人备案。

华为云的个人备案说明要求网站只展示个人相关信息，并限制经营性及企业内容。若云服务实际包含收费、销售服务天数、对外经营或企业用途，应向接入商如实说明，由其确认所需主体与许可。`hosted` 配置和管理充值功能说明代码支持什么，不单独证明实际是否收费。

2026-11-16 的只读检查记录了此前使用的 8787／18787、hosted 模式和定制证书。这是历史部署证据，不是新入口已上线的证明。

## 本地预览

直接打开 `site/personal-log/index.html` 可查看内容；用本地 HTTP 预览可正确加载根路径下的样式和图标：

```sh
python3 -B -m http.server 29484 --bind 127.0.0.1 --directory site/personal-log
```

访问 `http://127.0.0.1:29484/`。这只绑定回环地址，不是公网备案站点。

也可先生成不含任何虚构编号的独立预览副本：

```sh
python3 -B scripts/build_personal_site.py --output .local/personal-site-preview
```

生成器拒绝覆盖已有目录。更新页面时生成一个新的目录，再切换静态目录挂载；不要把仓库根目录作为静态根目录。

## 取得备案编号后生成上线副本

下面的变量必须填实际已取得的编号，不能使用示例号码、审核中说明或他人的编号：

```sh
(umask 022
python3 -B scripts/build_personal_site.py \
  --output .local/personal-site-approved \
  --production \
  --icp-number "$PERSONAL_ICP_NUMBER")
```

`--production` 拒绝缺失 ICP 编号；格式校验不能验证管局是否已经批准。输出中备案号位于页脚中央，并链接 `https://beian.miit.gov.cn/`。编号没有取得时，源码与预览都不冒用编号，也不宣称审批通过。

ICP备案通过、网站正式开通后，按适用要求在开通之日起 30 日内办理公安联网备案。取得公安备案编号与系统提供的图标后重新生成副本：

```sh
(umask 022
python3 -B scripts/build_personal_site.py \
  --output .local/personal-site-approved-security \
  --production \
  --icp-number "$PERSONAL_ICP_NUMBER" \
  --public-security-number "$PERSONAL_SECURITY_NUMBER" \
  --public-security-badge "$PERSONAL_SECURITY_BADGE")
```

公安链接使用实际十四位记录码，图标从备案系统提供的本地文件复制，页面不向第三方请求图标或统计脚本。静态目录和文件须分别允许 Nginx worker 遍历和读取；这不适用于密钥目录。

## 标准端口切换

仅在接入商确认**四域及实际服务**适用当前备案／许可后部署。上线副本使用实际获批的 `浙ICP备2026103196号`；静态内容和编号对所有访问者相同。不要用日志页代替对云业务的申报或核验。

在部署环境的公开配置中设置：

```dotenv
BRIDGE_DOMAIN=bridge.apijr.xyz
BRIDGE_ADMIN_DOMAIN=admin.apijr.xyz
PERSONAL_SITE_DOMAIN=www.apijr.xyz
PERSONAL_SITE_APEX=apijr.xyz
PERSONAL_SITE_ROOT=/absolute/path/to/generated/personal-site-approved
BRIDGE_TLS_ROOT=/var/lib/bridge-acme/official/tls
BRIDGE_VNTS_TLS_ROOT=/var/lib/bridge-vnts/tls
```

使用同一生产 Compose 项目、数据库卷／连接配置和原 `data_key`。保留 SMTP、推送，按 [VNT 部署](vnt.md) 配置专用内部证书。不要运行初始化脚本或重新创建数据库。以下仅示例最终 overlay，实际操作须带现有项目名、绝对路径、env 文件与已审计的私有 overlay：

```sh
docker compose -f compose.yaml -f deploy/compose.hosted.yaml \
  -f deploy/compose.personal-site.yaml config --quiet
docker compose -f compose.yaml -f deploy/compose.hosted.yaml \
  -f deploy/compose.personal-site.yaml run --no-deps --rm https nginx -t
```

官方只发布 TCP 443。不叠加 `compose.web.yaml`、`compose.acme-http.yaml` 或 `compose.acme-bootstrap.yaml`，不发布 Go、数据库、VNTS 端口。按[证书手册](tls.md#2-官方阿里云-dns-01只开-tcp-443)从 DNS-01 获取覆盖四域的正式证书。此方案不开放 80。

1. 切换前核对权威 DNS、接入范围和 443，签发并验证四域证书和 Nginx 模板。按[数据库备份](deployment.md#4-backup)准备可恢复的加密备份与匹配的数据密钥，隔离演练迁移和恢复。任何前置检查失败都不切换。
2. 在维护窗口先停止原入口，然后使用同一 Compose 项目的新配置更新 Go 服务和 HTTPS 入口，保留 PostgreSQL 和 P2P 容器及其持久数据。禁用原入口对应的续签任务，启用新 systemd 定时器。停止旧端口与旧域名，不并行服务、不返回跨域重定向，不保留专用旧版本回退。
3. 从公网独立核对四域证书指纹、静态日志和裸域跳转，验证 `/readyz`、管理隔离、重置邮件、购买图、扫码、Noise 中继及 P2P 回落。后续续签需看到公网实际证书更换。核对旧官方 DNS 记录和端口已下线；故障在新配置上修复。

## 现有服务的迁移边界

当前服务在同一个 Go 进程中保存在线 Hub。增加 `BRIDGE_ADMIN_ORIGIN=https://admin.apijr.xyz` 后，管理页面、首次改密、管理接口与管理会话只在此域名提供；普通用户 Bearer 不能操作管理接口，管理 Cookie 不能用于 bridge 的原生 API。

设 `BRIDGE_WEB_ORIGIN` 与 `BRIDGE_ORIGIN` 都为 `https://bridge.apijr.xyz` 时，`/`、`/_bridge/` 和 `/d/` 处理普通账号网页，`/v1/` 继续处理原生 API，密码重置页保留在 `/reset`。只有配置了独立管理 Origin 才允许这种共用方式。自建实例保留各自原有的独立 Web 入口和端口。

代理始终保留实际 Host 与 Origin，不通过重写浏览器 Origin 绕过 CSRF。静态站点不存在代理回退、账号 Cookie、用户表单、注册、支付或留言。所有访问者收到相同页面，不按审核者、User-Agent、来源 IP 或日期切换内容。

官方 Origin 变更不迁移旧域凭据或浏览器会话。切换后在桌面和手机退出旧云账号，在「官方云服务」用原账号重新登录；手机重新扫描电脑二维码并在电脑确认，网页也需重新登录。无需重新购买服务、清除本地资料或重置账户。旧重置链接不跨域转发；需要时从新入口重新请求。自建在保留精确 Origin 的情况下不要求重新配对。

## 核对来源

- [工信部：非经营性互联网信息服务备案管理办法](https://www.miit.gov.cn/gyhxxhb/jgsj/cyzcyfgs/bmgz/xxtxl/art/2024/art_84a0cfa0ebd049bbbe751dca9a008e56.html)
- [华为云：个人备案与单位备案 FAQ](https://support.huaweicloud.com/icp_faq/icp_05_0136.html)
- [阿里云：个人网站备案快速入门](https://help.aliyun.com/zh/icp-filing/basic-icp-service/getting-started/quick-start-for-icp-filing-for-personal-websites)

以上页面于 2026-11-16 核对。现行规则和实际接入范围仍以接入商与主管部门核验为准。

对上述 Nginx 一次性检查命令，`run --rm` 仅适用于 HTTPS 服务尚未运行的阶段。服务已经运行时，在相同 Compose overlay 上使用 `exec -T https nginx -t`，避免第二个容器与当前代理争用固定地址。
