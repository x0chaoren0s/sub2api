# Orbiqo 部署说明

基于 Sub2API 改品牌后的自有部署。服务器：`root@osaka`（1GB 内存的共享机器，容器已限内存）。

## 目录（服务器 `/opt/orbiqo`）

- `docker-compose.yml`：app 200M、postgres 160M、redis 48M 内存上限，只监听 `127.0.0.1:18080`
- `.env`：密钥和连接池参数（不入库，权限 600）
- `apply-brand.sh` + `home.html`：把站名、副标题、自定义首页写入设置表并重启 app

### 镜像标签约定（重要）

`docker-compose.yml` 的应用镜像行必须保持参数化：

    image: orbiqo:${ORBIQO_TAG:-dev}

**不要**把这一行改成硬编码标签（如 `orbiqo:model-services-xxx`）。切换版本只改服务器 `.env` 里的 `ORBIQO_TAG`，例如 `ORBIQO_TAG=dev`。原因：compose 只比较配置里的镜像名，硬编码旧标签时，即使新镜像已 `docker load`，`docker compose up -d` 也会认为无变化而跳过重建，导致"传了镜像但线上没更新"。测试过某个标签后，记得把 `.env` 改回要长期运行的值。compose 里的服务名是 `sub2api`（容器名 `orbiqo-app`），指定服务重建时用 `docker compose -p orbiqo up -d sub2api`。

## 构建镜像（本机）

代理环境下 `corepack prepare pnpm@9` 拉版本元数据、`proxy.golang.org` 拉模块、`dl-cdn.alpinelinux.org` 装包都可能失败。用临时副本构建，不改仓库里的文件：

    python3 - <<'PY'
    s = open('Dockerfile').read()
    s = s.replace('RUN corepack enable && corepack prepare pnpm@9 --activate', 'RUN npm install -g pnpm@9.15.9')
    s = s.replace('RUN apk add --no-cache git ca-certificates tzdata',
                  'RUN sed -i "s|https://dl-cdn.alpinelinux.org|https://mirrors.aliyun.com|g" /etc/apk/repositories && apk add --no-cache git ca-certificates tzdata')
    open('/tmp/Dockerfile.proxy', 'w').write(s)
    PY
    docker build -f /tmp/Dockerfile.proxy \
      --build-arg HTTP_PROXY=$PROXY --build-arg HTTPS_PROXY=$PROXY --build-arg NO_PROXY=localhost,127.0.0.1 \
      --build-arg GOPROXY=https://goproxy.cn,direct --build-arg GOSUMDB=sum.golang.google.cn \
      -t orbiqo:dev .

## 更新上线

    docker save orbiqo:dev | gzip -1 | ssh root@osaka 'gunzip | docker load'
    ssh root@osaka 'cd /opt/orbiqo && docker compose -p orbiqo up -d'

## zcode-provider 额度

Anthropic API Key 账号如果模型映射使用 `c/` 或 `s/` 短别名，或凭证里 `quota_source` 为 `zcode`，账号列表会请求该网关的 `GET /v1/orbiqo/quota`，并在用量列显示 Coding Plan 的 5 小时和每周窗口。

OpenAI API Key 账号如果 Base URL 主机名以 `olx.` 开头，模型映射包含 `plan_pro`、`plan_max`、`lingxi-pro`、`lingxi-max`，或 `quota_source` 为 `lingxi`，同一列会用已用进度条显示灵犀智点，条后标注剩余/总额。

OpenAI API Key 账号如果 Base URL 主机名以 `owkbd.` 开头，或模型映射包含 `hy4free`、`fast-model`、`space-bunny`，或 `quota_source` 为 `codebuddy`，同一列会用已用进度条分别显示 WorkBuddy 的套餐基础积分和平台奖励积分，条后标注剩余/总额和到期时间。

## nginx / 证书

- 站点配置：`nginx-orbiqo.cc.conf` → `/etc/nginx/sites-enabled/orbiqo.cc.conf`
- 证书：`acme.sh`（Let's Encrypt，ECC），装到 `/etc/nginx/ssl/orbiqo.cc.{crt,key}`，续期后自动 reload nginx
- 同机还有 9router、x-ui 等站点，不要改 http 级别的全局指令
