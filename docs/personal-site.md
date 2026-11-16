# 自研工具开发日志与域名部署

`site/personal-log/` 提供名为“自研工具开发日志”的个人开发笔记页面。页面使用静态 HTML、CSS 和本地 SVG，内容取自当前项目的连接授权、桌面网页资源和电脑名称机制；2026-11-16 是记录整理日期，不表示这些功能当天上线。

目标域名分配如下：

| 访问地址 | 内容 | 处理方式 |
| --- | --- | --- |
| `www.apijr.xyz` | 自研工具开发日志 | Caddy 只读取静态目录 |
| `apijr.xyz` | 跳转到 www | 保留路径的固定域名跳转 |
| `bridge.apijr.xyz` | 云 API、普通账号网页登录与电脑目录 | 同一 Go 服务按既有路径处理 |
| `admin.apijr.xyz` | 管理员登录与管理后台 | 精确管理 Origin、独立路由和管理 Cookie |

## 备案范围与实际用途

这套页面与部署配置不等于个人备案已经获批。备案按主办者住所所在地省级通信管理局及接入商的规则办理，需要真实的主办者信息、域名实名信息、网站用途和接入信息。网站首页名称须与申报名称一致；“自研工具开发日志”仍需由对应管局和接入商确认。

依据工信部《非经营性互联网信息服务备案管理办法》第五条、第七条、第十三条和第十六条，须先履行备案手续，真实申报，并在网站开通时于首页底部中央展示备案编号和官方查询链接。需要核实的是实际域名下提供的内容，不能只将 www 改成个人日志，便假定 bridge 或 admin 下的实际服务也适用个人备案。

华为云的个人备案说明要求网站只展示个人相关信息，并限制经营性及企业内容。若云服务实际包含收费、销售服务天数、对外经营或企业用途，应向接入商如实说明，由其确认所需主体与许可。`hosted` 配置和管理充值功能说明代码支持什么，不单独证明实际是否收费。

2026-11-16 只读核实到：三个新域名都指向现有服务器，当前服务仍使用 `bridge.waken.cloudns.be:8787` 与 `:18787`，处于 hosted 模式，配置定制证书。服务器未监听 80/443。本轮准备页面、代码和配置，未开放公网网站、改变已有账号、替换现有证书或迁移云 API 域名。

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
python3 -B scripts/build_personal_site.py \
  --output .local/personal-site-approved \
  --production \
  --icp-number "$PERSONAL_ICP_NUMBER"
```

`--production` 拒绝缺失 ICP 编号；格式校验不能验证管局是否已经批准。输出中备案号位于页脚中央，并链接 `https://beian.miit.gov.cn/`。编号没有取得时，源码与预览都不冒用编号，也不宣称审批通过。

ICP备案通过、网站正式开通后，按适用要求在开通之日起 30 日内办理公安联网备案。取得公安备案编号与系统提供的图标后重新生成副本：

```sh
python3 -B scripts/build_personal_site.py \
  --output .local/personal-site-approved-security \
  --production \
  --icp-number "$PERSONAL_ICP_NUMBER" \
  --public-security-number "$PERSONAL_SECURITY_NUMBER" \
  --public-security-badge "$PERSONAL_SECURITY_BADGE"
```

公安链接使用实际十四位记录码，图标从备案系统提供的本地文件复制，页面不向第三方请求图标或统计脚本。

## 标准端口部署

只有完成实际备案、接入核验和证书准备后，才执行公网部署步骤。这是全新或已经计划好域名迁移的标准配置，不是现有定制 TLS 部署的直接升级命令。

在部署环境的公开配置中设置：

```dotenv
BRIDGE_DOMAIN=bridge.apijr.xyz
BRIDGE_ADMIN_DOMAIN=admin.apijr.xyz
PERSONAL_SITE_DOMAIN=www.apijr.xyz
PERSONAL_SITE_APEX=apijr.xyz
PERSONAL_SITE_ROOT=/absolute/path/to/generated/personal-site-approved
```

保留原本的模式、SMTP、推送等 overlay。使用个人站点 overlay 时，不再叠加旧的 `compose.web.yaml` 或 `compose.web-existing.yaml`；它们描述另一套 Web Origin 和 Caddyfile：

```sh
docker compose -f compose.yaml -f deploy/compose.personal-site.yaml config --quiet
docker compose -f compose.yaml -f deploy/compose.personal-site.yaml \
  run --no-deps --rm --entrypoint caddy https \
  validate --config /etc/caddy/Caddyfile --adapter caddyfile
docker compose -f compose.yaml -f deploy/compose.personal-site.yaml up -d --build --wait
```

该模板开放 TCP 80 和既有的 HTTPS 443。www 的 HTTP、HTTPS 返回同一静态页；裸域跳转到 HTTPS www；云服务与后台只提供 HTTPS。自动证书沿用 TLS-ALPN-01，需要各域名正确解析、443 可达。若接入商尚未放通端口或部署使用 DNS 验证证书，应按现有证书方案准备证书，不能将模板校验通过记作签发成功。

## 现有服务的迁移边界

当前服务在同一个 Go 进程中保存在线 Hub。增加 `BRIDGE_ADMIN_ORIGIN=https://admin.apijr.xyz` 后，管理页面、首次改密、管理接口与管理会话只在此域名提供；普通用户 Bearer 不能操作管理接口，管理 Cookie 不能用于 bridge 的原生 API。

设 `BRIDGE_WEB_ORIGIN` 与 `BRIDGE_ORIGIN` 都为 `https://bridge.apijr.xyz` 时，`/`、`/_bridge/` 和 `/d/` 处理普通账号网页，`/v1/` 继续处理原生 API，密码重置页保留在 `/reset`。只有配置了独立管理 Origin 才允许这种共用方式。保留原配置时，旧的管理入口和 18787 独立网页行为保持兼容。

代理始终保留实际 Host 与 Origin，不通过重写浏览器 Origin 绕过 CSRF。静态站点不存在代理回退、账号 Cookie、用户表单、注册、支付或留言。所有访问者收到相同页面，不按审核者、User-Agent、来源 IP 或日期切换内容。

云 API Origin 改变会改变客户端的凭据作用域，需要计划客户端重新登录和旧入口迁移；还要核实 SMTP 链接、P2P 引导地址及当前绑定原官方域名的购买图片接口。不要直接覆盖现有 Compose、证书续期配置或 data_key。先备份有效配置、确认回退材料，再按明确的迁移范围部署；本次没有执行这些生产变更。

## 核对来源

- [工信部：非经营性互联网信息服务备案管理办法](https://www.miit.gov.cn/gyhxxhb/jgsj/cyzcyfgs/bmgz/xxtxl/art/2024/art_84a0cfa0ebd049bbbe751dca9a008e56.html)
- [华为云：个人备案与单位备案 FAQ](https://support.huaweicloud.com/icp_faq/icp_05_0136.html)
- [阿里云：个人网站备案快速入门](https://help.aliyun.com/zh/icp-filing/basic-icp-service/getting-started/quick-start-for-icp-filing-for-personal-websites)

以上页面于 2026-11-16 核对。最终还需要备案省份、实际接入商及批准结果，才能完成针对本网站的上线核验。
