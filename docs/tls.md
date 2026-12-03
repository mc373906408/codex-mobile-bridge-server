# Nginx 证书签发和续签

在 Linux 上使用 Docker Compose **2.24.4 或以上**（需支持 `!override`）、OpenSSL、Python 3.10+ 和 systemd。以下命令由部署者在服务器执行。官方和没有 80 的实例不要叠加 HTTP-01 overlay。

## 1. 安装固定版本

以下下载固定在 `acme.sh` 3.1.7 对应的提交。直接运行源码，不使用远程安装脚本，不注册 acme.sh 自带的 crontab，也不自动升级版本。

```sh
umask 077
install -d -m 0755 /usr/local/lib/bridge-acme
cd /usr/local/lib/bridge-acme
curl -fLSs -o acme-3.1.7.tar.gz \
  https://codeload.github.com/acmesh-official/acme.sh/tar.gz/5567d7fe7298fd37aca53194885ba444c6678669
printf '%s  %s\n' 22ca219a96d643910f79d2888d735a444672e5bc0179d3eb6142f0642a9682dc acme-3.1.7.tar.gz | sha256sum -c -
tar -xzf acme-3.1.7.tar.gz
mv acme.sh-5567d7fe7298fd37aca53194885ba444c6678669 acme.sh-3.1.7
```

在部署仓库根目录安装 `scripts/acme_nginx.py` 到 `/usr/local/lib/bridge-acme/acme_nginx.py`，安装 `deploy/systemd/bridge-acme@.service` 与 `deploy/systemd/bridge-acme@.timer` 到 `/etc/systemd/system/`，然后执行 `systemctl daemon-reload`。脚本和配置必须由 root 拥有，不能让非特权用户修改，因为 systemd 会以 root 运行 Compose 和 ACME。

每个实例各有一个配置文件。先设 `instance=official`（自建示例用 `instance=selfhost`），在 root shell 中准备路径：

```sh
umask 077
base="/var/lib/bridge-acme/$instance"
acme_home=/usr/local/lib/bridge-acme/acme.sh-3.1.7
config="/etc/bridge-acme/$instance.json"
install -d -m 0700 /etc/bridge-acme "$base" "$base/state" "$base/tls" "$base/tls/incoming"
acme() { "$acme_home/acme.sh" --home "$acme_home" --config-home "$base/state" "$@"; }
```

Compose 的 `BRIDGE_TLS_ROOT` 设为 `$base/tls` 的实际绝对路径。`.json` 也使用绝对路径，文件权限 `0600`。示例（用实际项目目录、项目名和**最终** overlay 顺序替换）:

```json
{
  "tls_root": "/var/lib/bridge-acme/official/tls",
  "acme_home": "/usr/local/lib/bridge-acme/acme.sh-3.1.7",
  "acme_state": "/var/lib/bridge-acme/official/state",
  "endpoints": ["bridge.apijr.xyz", "admin.apijr.xyz", "www.apijr.xyz", "apijr.xyz"],
  "exact_sans": true,
  "probe_address": "127.0.0.1",
  "compose": ["docker", "compose", "--project-directory", "/opt/bridge", "--project-name", "bridge",
    "--env-file", "/opt/bridge/.env", "-f", "/opt/bridge/compose.yaml",
    "-f", "/opt/bridge/deploy/compose.hosted.yaml",
    "-f", "/opt/bridge/deploy/compose.personal-site.yaml"]
}
```

`endpoints` 需要列全所有实际 HTTPS 入口。自建可以是 `relay.example.com`，或 `relay.example.com:8443` 与 `web.example.com:18787`；同主机不同端口也要全部列出。官方启用 `exact_sans` 拒绝其它名称或通配符；自建导入兼用证书时可以省略该选项。`probe_address` 是当前主机可从内部访问已发布端口的地址，不会跳过 SNI 或链验证。`ca_file` 仅供隔离演练 CA 使用；正式的公开证书用系统信任库。

## 2. 官方：阿里云 DNS-01，只开 TCP 443

在 `apijr.xyz` 的权威 DNS 核对四条 A 记录：`@`、`www`、`bridge` 和 `admin` 均指向官方服务器 `124.70.177.254`，不要留下不可达的 AAAA。如果配置了 CAA，必须允许 `letsencrypt.org` 签发。`dns_ali` 自动创建和清理对应 `_acme-challenge` TXT，不需人工填写，也不依赖 80 或 443 上正在运行的服务。

在阿里云 RAM 创建仅用于 OpenAPI 的专用用户，不授予登录控制台或其他资源权限。创建并绑定下列自定义权限策略，`<ACCOUNT_UID>` 是 **DNS 区域所属的阿里云主账号 UID**，不是 RAM 用户 ID，也不是 AccessKey ID。策略可修改 `apijr.xyz` 区域内的记录，应与其他业务密钥隔离。

```json
{
  "Version": "1",
  "Statement": [{
    "Effect": "Allow",
    "Action": ["alidns:DescribeDomainRecords", "alidns:AddDomainRecord", "alidns:DeleteDomainRecord"],
    "Resource": "acs:alidns::<ACCOUNT_UID>:domain/apijr.xyz"
  }]
}
```

生成该用户的 AccessKey 后，**只在 XTerminal 的服务器会话里**保存到受限文件（以下为 Bash，输入时不回显，也不进历史）。不要把密钥粘贴到聊天、`.env`、命令参数或工单。已经暴露的密钥先禁用、删除，不再用于签发。

```bash
install -d -m 0700 /etc/bridge-acme
(
  umask 077
  set +x
  read -rsp 'AccessKey ID: ' key; printf '\n'
  read -rsp 'AccessKey Secret: ' secret; printf '\n'
  [[ -n $key && -n $secret ]] || exit 1
  printf 'Ali_Key=%q\nAli_Secret=%q\n' "$key" "$secret" > /etc/bridge-acme/official-aliyun.env
  chmod 0600 /etc/bridge-acme/official-aliyun.env
)
```

在正式签发前用独立状态目录和 Let's Encrypt staging 演练；staging 证书不进入正式 `incoming`。正式签发：

```bash
(
  umask 077
  set +x
  set -a
  . /etc/bridge-acme/official-aliyun.env
  set +a
  acme --issue --server letsencrypt --dns dns_ali --keylength ec-256 \
    -d bridge.apijr.xyz -d admin.apijr.xyz -d www.apijr.xyz -d apijr.xyz
)
```

`dns_ali` 将 RAM 密钥写入受限的 `state/account.conf`，之后定时任务从该文件读取。轮换时先在同一受限目录更新持久化密钥，再撤销旧密钥并验证；不能只替换 `official-aliyun.env` 而遗留旧的 `SAVED_Ali_Key` 和 `SAVED_Ali_Secret`。不要使用 `--debug`、`--output-insecure` 或把该目录复制出服务器。签发成功后执行第 4 节；正式四域证书到位之前不要停止原入口。

## 3. 自建：默认 HTTP-01，或导入已有证书

有公网 80 时，`BRIDGE_ACME_WEBROOT` 设为 `$base/webroot` 的实际绝对路径，创建为 `0755`（Nginx worker 需要读取挑战文件）。先只启动 HTTP-only 模板；不要叠加正式 `compose.acme-http.yaml`、官方站点或额外 HTTPS 发布端口。

```sh
install -d -m 0755 "$base/webroot"
docker compose -f compose.yaml -f deploy/compose.acme-bootstrap.yaml up -d --no-deps https
acme --issue --server letsencrypt --webroot "$base/webroot" --keylength ec-256 -d relay.example.com
```

如果挑战还包含独立 Web 或管理域名，先在 `.env` 设置对应的 `BRIDGE_WEB_DOMAIN`／`BRIDGE_ADMIN_DOMAIN`，并在签发时追加 `-d`。使用第 4 节安装证书后，按原项目及全部自建 overlay 启动正式配置，另外追加 `-f deploy/compose.acme-http.yaml`。正式入口的 80 只返回验证文件，其他路径返回 404，不代理应用。没有公网 80 或已有外部证书时可以完全省略 HTTP 模板：将必要中间证书随叶证书导入 `incoming/fullchain.pem`，私钥导入 `incoming/privkey.pem`，由原签发流程在每次更新时调用 `deploy`。不要启用没有本地 ACME 账户的续签定时器。

## 4. 安装、验收和持续续签

先为 `acme --issue` 中的第一个域名设置 `primary`（官方为 `bridge.apijr.xyz`）。ECC 证书使用 `--ecc`。`--install-cert` 复制完整链和私钥到暂存区，并记住以后的安装钩子：

```sh
acme --install-cert --ecc -d "$primary" \
  --key-file "$base/tls/incoming/privkey.pem" \
  --fullchain-file "$base/tls/incoming/fullchain.pem" \
  --reloadcmd "/usr/bin/python3 /usr/local/lib/bridge-acme/acme_nginx.py deploy $config"
```

首次准备只安装经过验证的证书，不调用还未启动的 HTTPS Nginx。用最终 Compose 参数执行 `run --rm --no-deps https nginx -t`，然后启动服务。不要改用 `--entrypoint nginx`，否则会跳过镜像的模板渲染。替换证书时，钩子验证链、主机名和密钥，切换 `current` 并执行 `nginx -t`／`nginx -s reload`。若配置测试或本机 TLS 检查失败，恢复原证书指针；已建立的 WSS 在平滑重载时由旧 worker 继续服务。此机制不恢复旧入口或旧软件。

```sh
python3 /usr/local/lib/bridge-acme/acme_nginx.py verify "$config"
systemctl enable --now "bridge-acme@$instance.timer"
systemctl start "bridge-acme@$instance.service"
systemctl list-timers "bridge-acme@$instance.timer"
journalctl -u "bridge-acme@$instance.service" --since today
```

定时器每天运行，主机关机漏跑后补跑。续签异常、部署异常和实际证书剩余少于 21 天会写入 systemd 告警并使服务失败；把该单元失败和 journal 的 warning 接入现有监控。ACME 原始输出只保留于服务器受限状态目录下的 `renewal.log`，不要公开。部署失败修复后，可以直接执行 `python3 /usr/local/lib/bridge-acme/acme_nginx.py deploy "$config"` 重装暂存副本，不必 `--force` 重签，后续定时任务也会重试。

签发、容器 `nginx -t` 和本机探测都不是公网验收。从独立公网客户端按每个域名／端口连接，验证 CA 链、主机名、有效期及叶证书 SHA-256，与 `verify` 输出一致：

```sh
openssl s_client -connect "${domain}:${port}" -servername "$domain" \
  -verify_hostname "$domain" -verify_return_error </dev/null > served-chain.pem
openssl x509 -in served-chain.pem -noout -fingerprint -sha256 -dates
```

续签验收须看到新指纹和新有效期实际对外提供。无人值守续签可持续运行，但仍依赖 DNS 凭据权限、网络、CA、系统时钟和磁盘正常；单张证书不是永久有效。

Compose 的 edge 子网为 Nginx 与后端分别固定分配 `BRIDGE_PROXY_IP`（默认 `172.30.74.2`）和 `BRIDGE_SERVER_IP`（默认 `172.30.74.3`），避免先启动后端时动态占用代理地址。自定义 `BRIDGE_EDGE_SUBNET` 时同时为两者指定该子网内互不相同的地址。

固定地址的服务已运行时，管理命令使用 `docker compose exec -T server /bridge-server migrate` 或 `docker compose exec -T https nginx -t`；`docker compose run` 会创建第二个容器而与现有服务争用地址，仅用于对应服务停止时的隔离检查。
