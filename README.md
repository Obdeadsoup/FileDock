# FileDock

《网络系统实践》课程的网络文件系统项目。当前支持账户与 Bearer 会话、目录管理、文件上传、分块上传与断点续传、服务端 Tink Streaming AEAD 落盘加密、HTTPS/TLS 与操作审计、分页列表、搜索过滤、流式下载、重命名、移动、删除及后台磁盘清理、指定账号只读共享、个人目录增量同步接口、Go 命令行客户端（`sync pull`/`sync push`/`upload`）与双栏图形化文件管理器（`filedock gui`），以及旧文件显式认领。

> [!NOTE]
> 当前以本机 HTTP / 本地测试 CA HTTPS 为开发与验收环境。收到的共享同步与后台轮询留待后续轮次。

## 启动服务

最低 Go 版本为 **1.27.0**。安装 Go 并确保 `go` 在 `PATH` 上，然后从项目根目录启动服务。

```sh
go run ./cmd/filedockd
```

常用环境变量：

- `FILEDOCK_ADDR`：监听地址，默认 `127.0.0.1:8080`（格式为 `主机:端口`，如 `127.0.0.1:9090` 或 `[::1]:9090`，端口 `0` 由系统分配）。监听非回环地址（如 `0.0.0.0:8443`）时**必须**配置 TLS，否则启动直接报错。
- `FILEDOCK_DATA_DIR`：本地数据目录，默认 `./data`（用于保存 `objects/`、`tmp/`、`uploads/` 和 `filedock.db`，已通过 `.gitignore` 忽略，不提交到 Git）。
- `FILEDOCK_TLS_CERT_FILE` / `FILEDOCK_TLS_KEY_FILE`：可选的 TLS 证书与私钥 PEM 文件路径；两者同时配置时启用 HTTPS（TLS 1.2+），仅配置其一或文件无效时启动报错。
- `FILEDOCK_ENCRYPTION_KEY_FILE`：可选的 Tink Streaming AEAD 密钥集 JSON 文件路径，用于启用服务端落盘加密。密钥文件必须位于 `FILEDOCK_DATA_DIR` 之外，且权限不得对组/其他用户开放（须为 `0600`/`0400`）。

使用 `Ctrl+C` 停止服务，服务最多等待 5 秒完成正在处理的请求。

### 服务端文件落盘加密（Tink Streaming AEAD）

服务端支持在新数据目录启用透明落盘加密（`AES-256-GCM-HKDF-4KB`）：正式文件、普通上传与内容替换的临时文件、断点续传暂存分块均在写入磁盘前直接流式加密，组装时流式解密分块再流式加密最终对象，服务端磁盘不落明文中间件。SHA-256、文件大小与内容版本仍按明文字节计算，所有 HTTP/CLI API 保持不变。

生成密钥文件并启动加密模式服务：

```sh
# 1. 在数据目录之外生成 0600 权限的 Tink Streaming AEAD 密钥文件
go run ./cmd/filedockd keygen --out ./secrets/master.keyset.json

# 2. 使用新数据目录启动加密服务
FILEDOCK_DATA_DIR=./data-enc \
FILEDOCK_ENCRYPTION_KEY_FILE=./secrets/master.keyset.json \
go run ./cmd/filedockd
```

- 数据目录首次初始化时会在 `storage_mode.json` 持久化存储模式（`plaintext` 或 `encrypted`）及密钥校验哨兵：
  - 已有明文数据目录继续按明文模式运行，直接配置加密密钥切换会明确报错。
  - 已加密数据目录在未提供密钥或密钥不匹配时拒绝启动。
- 每个对象以 `filedock:v1:object:<object_key>`、每个暂存分块以 `filedock:v1:chunk:<session_id>:<index>:<storage_key>` 作为 AEAD 关联认证数据（AAD），防止不同对象或分块之间的密文互换；磁盘密文若被篡改，下载时服务端会认证失败并中止响应，客户端可立即检测到失败。

### HTTPS 与本地测试 CA

服务端启用 TLS 示例：

```sh
FILEDOCK_ADDR="127.0.0.1:8443" \
FILEDOCK_TLS_CERT_FILE=./certs/server.pem \
FILEDOCK_TLS_KEY_FILE=./certs/server.key \
go run ./cmd/filedockd
```

命令行客户端 `filedock upload`、`filedock sync pull`、`filedock sync push` 共用 HTTPS 客户端配置：
- 默认校验证书链与主机名，可通过 `--ca-cert <path>` 或环境变量 `FILEDOCK_CA_CERT` 加载本地测试 CA。
- Bearer 认证请求仅允许通过 HTTPS 或回环 HTTP（`localhost` / `127.0.0.0/8` / `::1`）发送；重定向同样受该规则约束，且直接拒绝任何跨源重定向（包括 `307`/`308` 可重放正文场景），确保令牌与请求体都不会发送到其他源。

在 PowerShell 中覆盖监听地址与数据目录：

```powershell
$env:FILEDOCK_ADDR = '127.0.0.1:9090'
$env:FILEDOCK_DATA_DIR = './data'
go run ./cmd/filedockd
```

## API 与双账号验收命令

下面命令在 macOS / Linux 终端（另开一个窗口）中可直接复制执行，验证公开健康检查、双账号注册/登录、按所有者隔离的文件上传/列表/下载、退出撤销令牌以及重启持久化。

### 1. 健康检查（公开接口）

```sh
curl -i http://127.0.0.1:8080/healthz
```

`GET /healthz` 返回 HTTP `200`、`Content-Type: application/json` 和 `{"status":"ok"}`。未带有效会话访问 `/api/v1/files` 会返回 HTTP `401`。

### 2. 注册并登录两个账号（Alice 与 Bob）

```sh
curl -fsS -X POST http://127.0.0.1:8080/api/v1/auth/register \
  -H "Content-Type: application/json" \
  -d '{"username":"alice","password":"alice-password"}'

curl -fsS -X POST http://127.0.0.1:8080/api/v1/auth/register \
  -H "Content-Type: application/json" \
  -d '{"username":"bob","password":"bob-password"}'

TOKEN_A=$(curl -fsS -X POST http://127.0.0.1:8080/api/v1/auth/login \
  -H "Content-Type: application/json" \
  -d '{"username":"alice","password":"alice-password"}' \
  | python3 -c 'import json,sys; print(json.load(sys.stdin)["token"])')

TOKEN_B=$(curl -fsS -X POST http://127.0.0.1:8080/api/v1/auth/login \
  -H "Content-Type: application/json" \
  -d '{"username":"bob","password":"bob-password"}' \
  | python3 -c 'import json,sys; print(json.load(sys.stdin)["token"])')
```

- `POST /api/v1/auth/register`：用户名唯一（冲突返回 `409`），密码使用 Argon2id 与独立随机盐计算哈希，持久化盐、哈希与 Argon2id 参数。
- `POST /api/v1/auth/login`：成功返回随机生成的 Bearer `token` 与 `expires_at`，SQLite 仅保存令牌的 SHA-256 摘要；用户名不存在或密码错误均返回统一 `401` 响应。

### 3. Alice 上传、列表与下载文件

```sh
printf 'hello filedock round 3\n' > /tmp/filedock-demo.txt
shasum -a 256 /tmp/filedock-demo.txt

UPLOAD_RESP=$(curl -fsS -H "Authorization: Bearer $TOKEN_A" \
  -F "file=@/tmp/filedock-demo.txt" \
  http://127.0.0.1:8080/api/v1/files)
echo "$UPLOAD_RESP"

FILE_ID=$(printf '%s' "$UPLOAD_RESP" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')

curl -fsS -H "Authorization: Bearer $TOKEN_A" http://127.0.0.1:8080/api/v1/files

curl -fsS -H "Authorization: Bearer $TOKEN_A" \
  -o /tmp/filedock-download.txt \
  "http://127.0.0.1:8080/api/v1/files/$FILE_ID/content"
shasum -a 256 /tmp/filedock-download.txt
```

- `POST /api/v1/files` 返回 HTTP `201` 和包含 `id`、`name`、`parent_id`、`size`、`sha256`、`created_at` 的 JSON 元数据，文件所有者由当前会话决定。
- `GET /api/v1/files` 返回当前用户指定目录中的直接文件。省略 `parent_id` 时返回根目录文件。
- `GET /api/v1/files/{id}/content` 先校验文件归属，再打开磁盘流并以 `Content-Disposition: attachment; ...` 返回；使用 `curl -fsS -o` 保存响应正文后，SHA-256 与原文件一致。

### 4. 验证 Bob 隔离与退出会话

```sh
# Bob 的列表不包含 Alice 的文件（返回 []）
curl -fsS -H "Authorization: Bearer $TOKEN_B" http://127.0.0.1:8080/api/v1/files

# Bob 访问 Alice 的文件 ID 返回 404
curl -i -H "Authorization: Bearer $TOKEN_B" "http://127.0.0.1:8080/api/v1/files/$FILE_ID/content"

# Alice 退出登录，当前令牌立即失效
curl -fsS -X POST -H "Authorization: Bearer $TOKEN_A" http://127.0.0.1:8080/api/v1/auth/logout

# 退出后再次携带旧令牌访问返回 401
curl -i -H "Authorization: Bearer $TOKEN_A" http://127.0.0.1:8080/api/v1/files
```

## 目录管理与文件移动

所有接口沿用 `Authorization: Bearer <token>`。每个账号拥有独立的逻辑根目录，由 JSON 中的 `parent_id: null` 表示。查询时省略 `parent_id` 即选择根目录，指定目录时使用非空目录 ID。

| 接口 | 输入及成功结果 |
| --- | --- |
| `POST /api/v1/folders` | JSON `{"name":"资料","parent_id":null}`。可省略 `parent_id`。返回 `201` 和目录元数据 `id`、`name`、`parent_id`、`created_at`、`updated_at`。 |
| `GET /api/v1/folders` | 可选查询参数 `parent_id`、`limit`、`offset`。返回 `200` 和直接子目录数组。 |
| `PATCH /api/v1/folders/{id}` | JSON 中提供 `name`、`parent_id` 或两者。返回 `200` 和更新后的目录元数据。 |
| `DELETE /api/v1/folders/{id}` | 删除空目录，返回 `204`。有直接文件或子目录时返回 `409`。 |
| `POST /api/v1/files` | 原有 multipart `file` 字段，可通过查询参数 `parent_id` 指定上传目录。 |
| `GET /api/v1/files` | 可选查询参数 `parent_id`、`limit`、`offset`。返回 `200` 和直接文件数组。 |
| `GET /api/v1/files/search` | 可选查询参数 `q`（区分大小写字面子串，支持中文，`%`/`_` 按普通字符匹配）、`min_size`、`max_size`、`parent_id`、`limit`、`offset`。默认搜索当前用户所有目录，指定 `parent_id` 时仅搜索该目录的直接文件。返回 `200` 和文件数组。 |
| `PATCH /api/v1/files/{id}` | JSON 中提供 `name`、`parent_id` 或两者。返回 `200` 和更新后的文件元数据。原 ID 和下载 URL 继续有效；改名和移动不增加 `content_revision`。 |
| `PUT /api/v1/files/{id}/content` | 以流式请求体按原文件 ID 替换文件内容，必须携带从该文件 `GET`/`HEAD` 读取到的具体强 `ETag` 作为 `If-Match`（缺省 `428`、过期 `412`、无权/不存在 `404`、超限 `413`）。成功返回 `200`、新 `ETag` 与递增后的 `content_revision`。 |
| `DELETE /api/v1/files/{id}` | 删除当前用户拥有的文件元数据并登记后台磁盘清理，返回 `204`；随后文件从列表/搜索消失且下载地址返回 `404`。 |
| `POST /api/v1/shares` | JSON `{"resource_type":"file"\|"folder","resource_id":"...","recipient_username":"bob"}`。创建只读共享返回 `201`，重复创建返回已有授权（`200`）。 |
| `GET /api/v1/shares` | 必填查询参数 `direction=sent\|received`，可选 `limit`、`offset`。返回 `200` 和共享授权数组。 |
| `DELETE /api/v1/shares/{share_id}` | 仅共享所有者可撤销，返回 `204`。撤销对后续请求立即生效。 |
| `GET /api/v1/shares/{share_id}/folders` | 接收者浏览共享目录的直接子目录，支持可选 `parent_id`（须在共享子树内）与 `limit`、`offset`。 |
| `GET /api/v1/shares/{share_id}/files` | 接收者浏览共享目录的直接文件（支持 `parent_id`、`limit`、`offset`）或查看单文件共享条目。 |
| `GET /api/v1/shares/{share_id}/files/{file_id}/content` | 接收者按 `share_id` 流式下载单独共享的文件或共享目录子树内的文件（不暴露外部父目录和 `object_key`）。 |
| `GET /api/v1/sync/changes` | 可选查询参数 `after`（排他游标，默认 `0`）、`limit`（默认 `50`，最大 `100`）。按当前用户独立递增 `seq` 升序返回 `items`、`next_cursor`、`has_more`。 |
| `POST /api/v1/uploads` | JSON `{"parent_id":null,"name":"big.bin","size":50331648,"sha256":"..."}`。创建分块上传会话，返回 `201`、会话 ID 与服务端分配的 `chunk_size`（默认 4 MiB）和 `total_chunks`。 |
| `GET /api/v1/uploads/{id}` | 按所有者查询上传会话状态与已确认分块列表 `uploaded_chunks`（重启后持久可查；跨账号返回 `404`，过期返回 `410`）。 |
| `PUT /api/v1/uploads/{id}/chunks/{index}` | 流式上传指定编号分块，可选 `X-Chunk-SHA256` 头校验。重复提交相同内容幂等返回 `200`，内容不同返回 `409`。 |
| `POST /api/v1/uploads/{id}/complete` | 按编号流式组装并校验总大小与整文件 SHA-256；通过后在同一事务内登记新文件与一条 `file.upsert` 并清理分块。并发或重试完成幂等返回同一个文件 ID。 |
| `GET /api/v1/auth/me` | 需有效 Bearer 令牌。返回当前会话用户 `id`、`username`、`created_at`，供同步客户端校验本地状态绑定。 |

两个列表都按创建时间降序、ID 升序排列。默认 `limit=50`、`offset=0`，每页最多 100 条，空结果为 `[]`。

文件和目录的名称都必须是单个名称，长度最多 255 个 UTF-8 字节。禁止空名称、全空白、`.`、`..`、斜杠、反斜杠以及 ASCII 控制字符。保留输入名称的大小写和空格。同一用户在同一父目录下的目录名须唯一，根目录也适用，比较时区分大小写。同名文件可以并存。文件和目录均按 ID 操作。

PATCH 省略 `parent_id` 时保留位置，显式传 `null` 时移回根目录。名称与位置同时提交时原子更新。源或目标不存在或属于其他用户时返回 `404`。目录重名、移入自身或后代目录均返回 `409`。

以下命令使用 Alice 的有效会话和上传示例中的 `FILE_ID`，将文件移动到两级目录并重命名。若已执行退出示例，先重新登录取得 `TOKEN_A`。

```sh
BASE=http://127.0.0.1:8080/api/v1
ROOT_ID=$(curl -fsS -H "Authorization: Bearer $TOKEN_A" -H "Content-Type: application/json" \
  -d '{"name":"course"}' "$BASE/folders" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')
CHILD_ID=$(curl -fsS -H "Authorization: Bearer $TOKEN_A" -H "Content-Type: application/json" \
  -d "{\"name\":\"lab\",\"parent_id\":\"$ROOT_ID\"}" "$BASE/folders" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')
curl -fsS -X PATCH -H "Authorization: Bearer $TOKEN_A" -H "Content-Type: application/json" \
  -d "{\"name\":\"lab-notes.txt\",\"parent_id\":\"$CHILD_ID\"}" "$BASE/files/$FILE_ID"
curl -fsS -H "Authorization: Bearer $TOKEN_A" "$BASE/files?parent_id=$CHILD_ID"
curl -fsS -H "Authorization: Bearer $TOKEN_A" -o /tmp/filedock-moved.txt "$BASE/files/$FILE_ID/content"
shasum -a 256 /tmp/filedock-demo.txt /tmp/filedock-moved.txt
```

## 文件搜索与删除演示

以下命令演示创建目录、上传带中文和 `%`/`_` 的文件、按子串与大小搜索、删除文件以及删除变空的目录：

```sh
BASE=http://127.0.0.1:8080/api/v1
DIR_ID=$(curl -fsS -H "Authorization: Bearer $TOKEN_A" -H "Content-Type: application/json" \
  -d '{"name":"实验目录"}' "$BASE/folders" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')

printf 'round 5 search & delete payload\n' > /tmp/filedock-search.txt
SEARCH_FILE_ID=$(curl -fsS -H "Authorization: Bearer $TOKEN_A" \
  -F "file=@/tmp/filedock-search.txt;filename=实验报告_100%.txt" \
  "$BASE/files?parent_id=$DIR_ID" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')

# 按中文与字面量 %/_ 及大小范围搜索（默认覆盖当前用户所有目录，也可附加 parent_id）
curl -fsS -G -H "Authorization: Bearer $TOKEN_A" \
  --data-urlencode "q=实验报告_100%" \
  --data-urlencode "min_size=10" \
  --data-urlencode "max_size=100" \
  --data-urlencode "parent_id=$DIR_ID" \
  "$BASE/files/search"

# 删除文件（返回 204）后，下载地址返回 404，空目录即可删除（返回 204）
curl -i -X DELETE -H "Authorization: Bearer $TOKEN_A" "$BASE/files/$SEARCH_FILE_ID"
curl -i -H "Authorization: Bearer $TOKEN_A" "$BASE/files/$SEARCH_FILE_ID/content"
curl -i -X DELETE -H "Authorization: Bearer $TOKEN_A" "$BASE/folders/$DIR_ID"
```

## 指定账号只读共享演示

以下命令演示 Alice 将目录共享给 Bob，Bob 列出收到的共享、浏览共享目录并下载文件，以及 Alice 撤销共享后 Bob 再次访问返回 `404`：

```sh
BASE=http://127.0.0.1:8080/api/v1
SHARE_DIR_ID=$(curl -fsS -H "Authorization: Bearer $TOKEN_A" -H "Content-Type: application/json" \
  -d '{"name":"shared-docs"}' "$BASE/folders" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')
printf 'shared content for bob\n' > /tmp/filedock-shared.txt
SHARED_FILE_ID=$(curl -fsS -H "Authorization: Bearer $TOKEN_A" \
  -F "file=@/tmp/filedock-shared.txt;filename=guide.txt" \
  "$BASE/files?parent_id=$SHARE_DIR_ID" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')

# Alice 创建目录共享给 Bob
SHARE_ID=$(curl -fsS -H "Authorization: Bearer $TOKEN_A" -H "Content-Type: application/json" \
  -d "{\"resource_type\":\"folder\",\"resource_id\":\"$SHARE_DIR_ID\",\"recipient_username\":\"bob\"}" \
  "$BASE/shares" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')

# Bob 查看收到的共享、浏览目录并下载文件
curl -fsS -H "Authorization: Bearer $TOKEN_B" "$BASE/shares?direction=received"
curl -fsS -H "Authorization: Bearer $TOKEN_B" "$BASE/shares/$SHARE_ID/files"
curl -fsS -H "Authorization: Bearer $TOKEN_B" -o /tmp/filedock-bob-dl.txt \
  "$BASE/shares/$SHARE_ID/files/$SHARED_FILE_ID/content"
shasum -a 256 /tmp/filedock-shared.txt /tmp/filedock-bob-dl.txt

# Alice 撤销共享（204），随后 Bob 再次访问返回 404
curl -i -X DELETE -H "Authorization: Bearer $TOKEN_A" "$BASE/shares/$SHARE_ID"
curl -i -H "Authorization: Bearer $TOKEN_B" "$BASE/shares/$SHARE_ID/files/$SHARED_FILE_ID/content"
```

## 个人目录增量同步演示

以下命令演示记录旧游标后执行目录创建、上传、移动与删除，再从旧游标按页拉取增量事件（支持相同游标重读）：

```sh
BASE=http://127.0.0.1:8080/api/v1

# 1. 记录当前游标
CURSOR=$(curl -fsS -H "Authorization: Bearer $TOKEN_A" "$BASE/sync/changes?after=0&limit=100" \
  | python3 -c 'import json,sys; print(json.load(sys.stdin)["next_cursor"])')

# 2. 创建目录、上传文件、移动文件回根目录并删除原目录与文件
SYNC_DIR=$(curl -fsS -H "Authorization: Bearer $TOKEN_A" -H "Content-Type: application/json" \
  -d '{"name":"sync-box"}' "$BASE/folders" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')
printf 'incremental sync payload\n' > /tmp/filedock-sync.txt
SYNC_FILE=$(curl -fsS -H "Authorization: Bearer $TOKEN_A" \
  -F "file=@/tmp/filedock-sync.txt;filename=sync.txt" \
  "$BASE/files?parent_id=$SYNC_DIR" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')
curl -fsS -X PATCH -H "Authorization: Bearer $TOKEN_A" -H "Content-Type: application/json" \
  -d '{"name":"sync-moved.txt","parent_id":null}' "$BASE/files/$SYNC_FILE" >/dev/null
curl -fsS -X DELETE -H "Authorization: Bearer $TOKEN_A" "$BASE/folders/$SYNC_DIR"
curl -fsS -X DELETE -H "Authorization: Bearer $TOKEN_A" "$BASE/files/$SYNC_FILE"

# 3. 从旧游标分批拉取变更流（limit=2）
PAGE1=$(curl -fsS -H "Authorization: Bearer $TOKEN_A" "$BASE/sync/changes?after=$CURSOR&limit=2")
echo "$PAGE1"
NEXT=$(printf '%s' "$PAGE1" | python3 -c 'import json,sys; print(json.load(sys.stdin)["next_cursor"])')
curl -fsS -H "Authorization: Bearer $TOKEN_A" "$BASE/sync/changes?after=$NEXT&limit=50"
```

## 命令行客户端单向拉取同步（`filedock sync pull`）

`cmd/filedock` 提供单向拉取同步命令，每次运行将当前账号的服务端个人目录增量镜像到本地目录后退出：

```sh
FILEDOCK_TOKEN="$TOKEN_A" go run ./cmd/filedock sync pull --server http://127.0.0.1:8080 --dir /tmp/mirror-a
```

### 首次运行与本地状态规则

- **首次接管空目录**：目标目录不存在时自动创建；若目录非空且尚未初始化 `.filedock/state.json`，客户端直接报错退出，不接管已有文件（若仅残留中断首次拉取留下的 `.filedock/tmp`，重跑可自动恢复）。首次拉取在修改镜像目录前即先持久化与 `server_url`、`user_id` 绑定的初始状态（`cursor = 0`），因此即使首次发布文件后中途崩溃，重跑也可安全恢复收敛。
- **状态绑定与安全**：客户端在镜像目录内通过 `os.Root` 受限根目录操作所有文件，将 `server_url`、`user_id`（来自 `GET /api/v1/auth/me`）、`cursor` 与按资源 ID 索引的清单原子写入 `.filedock/state.json`；**Bearer 令牌仅从环境变量 `FILEDOCK_TOKEN` 读取，不写入状态文件或日志**。服务端地址或用户不匹配时明确报错。
- **本地命名映射规则**：
  - 同一父目录下名称唯一（按大小写折叠比较）且不与 `.filedock` 冲突的条目，保留原始名称。
  - 若同一父目录下存在同名文件、仅大小写不同的条目（如 `Case.txt` 与 `case.txt`）或根目录下的 `.filedock`，每个冲突条目都会按其稳定资源 ID 的 SHA-256 前 8 位十六进制追加确定性后缀：目录为 `<name>__<tag>`，文件插入在最后扩展名前（如 `dup.txt` -> `dup__<tag>.txt`，无扩展名或以点开头无扩展名则追加到末尾）。若追加后仍与同级字面名称冲突，则升级为 16 位后缀。
- **保护与恢复**：仅管理清单已知或本次明确创建的条目，保留陌生文件；若发现目标路径被陌生文件占用或已托管文件被手动修改，报告冲突并停止。下载先写入 `.filedock/tmp/` 并校验 SHA-256 后发布，本地全部应用完成后再原子提交 `.filedock/state.json`；中途失败可安全重跑收敛。

### 双目录追赶验收演示

启动服务端后，在另一终端运行以下命令，演示同一账号的两个独立镜像目录从不同游标追赶并收敛到一致的目录与文件哈希：

```sh
BASE=http://127.0.0.1:8080/api/v1
rm -rf /tmp/mirror-a /tmp/mirror-b

# 1. 创建目录与文件（含同名文件），先同步到 mirror-a
DIR_ID=$(curl -fsS -H "Authorization: Bearer $TOKEN_A" -H "Content-Type: application/json" \
  -d '{"name":"project"}' "$BASE/folders" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')
printf 'v1 content\n' > /tmp/p1.txt
printf 'v2 content\n' > /tmp/p2.txt
F1=$(curl -fsS -H "Authorization: Bearer $TOKEN_A" -F "file=@/tmp/p1.txt;filename=readme.txt" "$BASE/files?parent_id=$DIR_ID" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')
F2=$(curl -fsS -H "Authorization: Bearer $TOKEN_A" -F "file=@/tmp/p2.txt;filename=readme.txt" "$BASE/files?parent_id=$DIR_ID" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')

FILEDOCK_TOKEN="$TOKEN_A" go run ./cmd/filedock sync pull --server http://127.0.0.1:8080 --dir /tmp/mirror-a

# 2. 在服务端移动、改名并删除其中一个文件，然后让 mirror-a 增量追赶、mirror-b 从游标 0 同步
curl -fsS -X PATCH -H "Authorization: Bearer $TOKEN_A" -H "Content-Type: application/json" \
  -d '{"name":"README-final.txt","parent_id":null}' "$BASE/files/$F1" >/dev/null
curl -fsS -X DELETE -H "Authorization: Bearer $TOKEN_A" "$BASE/files/$F2"

FILEDOCK_TOKEN="$TOKEN_A" go run ./cmd/filedock sync pull --server http://127.0.0.1:8080 --dir /tmp/mirror-a
FILEDOCK_TOKEN="$TOKEN_A" go run ./cmd/filedock sync pull --server http://127.0.0.1:8080 --dir /tmp/mirror-b

# 3. 核对两个镜像目录的文件列表与 SHA-256 完全一致
(cd /tmp/mirror-a && find . -path './.filedock' -prune -o -type f -print | sort | xargs shasum -a 256)
(cd /tmp/mirror-b && find . -path './.filedock' -prune -o -type f -print | sort | xargs shasum -a 256)
```

### 显式内容推送（`filedock sync push`）

针对已同步清单中跟踪的单个普通文件，可将本地编辑按基线版本条件推送回服务端：

```sh
FILEDOCK_TOKEN="$TOKEN_A" go run ./cmd/filedock sync push \
  --server http://127.0.0.1:8080 \
  --dir /tmp/mirror-a \
  --path README-final.txt
```

- 客户端先对本地文件生成临时快照并计算 SHA-256（无改动直接跳过上传），再通过 `HEAD /api/v1/files/{id}/content` 核对远端版本与哈希匹配本地基线后，将服务端返回的不透明 `ETag` 作为 `If-Match` 提交 `PUT /api/v1/files/{id}/content`。
- 推送成功后原子更新清单中该文件的哈希与 `content_revision`，**保持全局拉取游标 `cursor` 不变**，确保后续 `pull` 仍能读取本次更新与其他设备的变更。
- 若遇到 `412` 版本冲突、远端文件已删除或旧清单缺少 `content_revision` 基线，客户端明确报错并原样保留本地文件与原清单，不会自动换用最新 `ETag` 覆盖。待确认推送按文件 ID 分别记录（兼容读取旧单条 `pending_push`），同一镜像目录的 `pull` 和 `push` 通过目录锁串行执行。

### 分块上传与断点续传（`filedock upload`）

使用 `filedock upload` 分块上传新文件，开始传输前即输出 `session=<ID>`；中断或服务端重启后传入 `--session <ID>` 即可只补传未确认分块：

```sh
# 发起分块上传（可通过 --parent-id 指定目标目录）
FILEDOCK_TOKEN="$TOKEN_A" go run ./cmd/filedock upload \
  --server http://127.0.0.1:8080 \
  --file /tmp/sample48m.bin \
  --parent-id "$DIR_ID"

# 中断后凭会话 ID 断点续传（会先校验本地源文件大小与 SHA-256 仍匹配会话）
FILEDOCK_TOKEN="$TOKEN_A" go run ./cmd/filedock upload \
  --server http://127.0.0.1:8080 \
  --file /tmp/sample48m.bin \
  --session "$SESSION_ID"
```

- 分块字节存放在数据目录独立暂存区 `uploads/<session_id>/`，会话与已确认分块持久化在 SQLite，后台清理任务定期回收已过期未完成会话的暂存分块与记录。
- 完成上传时在写事务外流式组装并校验整文件大小和 SHA-256，校验通过后在同一 SQLite 事务中登记文件、追加单条 `file.upsert` 并保留完成结果以支持重试幂等。

### 双栏图形化文件管理器（`filedock gui`）

使用 `filedock gui` 在本机 `127.0.0.1` 启动内置静态资源的双栏文件管理器（运行时无需任何前端构建服务）：

```sh
# 1. 启动 FileDock 服务端（回环 HTTP 或带 TLS 的 HTTPS）
go run ./cmd/filedockd

# 2. 启动本机双栏 GUI（访问终端输出的 http://127.0.0.1:<port>）
go run ./cmd/filedock gui \
  --server http://127.0.0.1:8080 \
  --local-dir /tmp/my-local-dir

# 若服务端使用本地测试 CA 启用 HTTPS，附加 --ca-cert（或环境变量 FILEDOCK_CA_CERT）
go run ./cmd/filedock gui \
  --server https://127.0.0.1:8443 \
  --local-dir /tmp/my-local-dir \
  --ca-cert ./certs/ca.pem
```

- **安全边界**：远端 Bearer 令牌仅保存在本机 Go 进程内存中，不向浏览器暴露；所有本地 `/api/gui/...` 接口均校验 `HttpOnly` 本地会话 Cookie、`X-FileDock-GUI-Token` 头与同源 `Origin`/`Sec-Fetch-Site`；本地目录通过 `os.Root` 严格限制在 `--local-dir` 内，隐藏并禁止访问/删除 `.filedock` 同步状态目录。
- **双栏功能**：左栏浏览与管理本机目录，右栏支持远程个人文件（面包屑导航、名称/大小搜索、建目录、改名、移动、分享、带确认框删除、`If-Match` 内容替换及 412 冲突提示）与只读的 **Received Shares** 标签页；下载先写临时文件并校验 SHA-256，同名时弹出覆盖/改名/取消选择框；支持普通上传与带进度、会话 ID、中断/恢复的分块断点续传。
- **手动个人目录同步**：顶部同步栏明确展示固定同步目录 `--local-dir`，提供 **Pull Personal Dir**（复用 `syncclient.Pull`，首次接管空目录、非空未初始化目录拒绝并提示换目录、增量拉取后刷新左栏并显示事件数与游标变化）与 **Push Selected File**（复用 `syncclient.Push`，仅推送 `.filedock/state.json` 已跟踪普通文件、携带强 `ETag`/`If-Match`、成功后保持全局拉取游标不变、冲突时返回 412 并保留本地与远端内容）。

#### 单机课堂验收流程（HTTPS + 落盘加密 + 双栏 GUI 手动同步与版本冲突）

下面步骤将**服务端数据**（`$DEMO/data`）、**上传样本**（`$DEMO/samples`）与**GUI 镜像目录**（`$DEMO/mirror`）彻底分离，每次运行生成全新临时目录，并通过 `/tmp/filedock-demo-root` 在不同终端之间复用路径。

```sh
# 1. 创建全新临时演示目录，并记录路径供其他终端复用
DEMO=$(mktemp -d /tmp/filedock-class-demo.XXXXXX)
printf '%s\n' "$DEMO" > /tmp/filedock-demo-root
mkdir -p "$DEMO/data" "$DEMO/samples" "$DEMO/mirror" "$DEMO/certs" "$DEMO/secrets"
echo "DEMO=$DEMO"

# 生成数据目录外的 0600 Tink 落盘加密密钥
go run ./cmd/filedockd keygen --out "$DEMO/secrets/master.keyset.json"

# 生成本地测试 CA 与服务端证书（SAN 覆盖 localhost 与 127.0.0.1）
cat > "$DEMO/certs/ca.cnf" <<'EOF'
[req]
distinguished_name = dn
x509_extensions = v3_ca
prompt = no
[dn]
CN = FileDock-Demo-CA
[v3_ca]
basicConstraints = critical,CA:TRUE
keyUsage = critical,keyCertSign,cRLSign
subjectKeyIdentifier = hash
EOF
openssl req -x509 -newkey rsa:2048 -nodes \
  -keyout "$DEMO/certs/ca.key" -out "$DEMO/certs/ca.pem" \
  -days 1 -config "$DEMO/certs/ca.cnf"
openssl req -newkey rsa:2048 -nodes \
  -keyout "$DEMO/certs/srv.key" -out "$DEMO/certs/srv.csr" -subj "/CN=localhost"
printf 'subjectAltName=DNS:localhost,IP:127.0.0.1\nextendedKeyUsage=serverAuth\n' > "$DEMO/certs/srv.ext"
openssl x509 -req -in "$DEMO/certs/srv.csr" \
  -CA "$DEMO/certs/ca.pem" -CAkey "$DEMO/certs/ca.key" -CAcreateserial \
  -out "$DEMO/certs/srv.pem" -days 1 -extfile "$DEMO/certs/srv.ext"
```

```sh
# 2. 终端 A：启动 HTTPS + Tink 落盘加密服务端
DEMO=$(cat /tmp/filedock-demo-root)
FILEDOCK_ADDR=127.0.0.1:8443 \
FILEDOCK_DATA_DIR="$DEMO/data" \
FILEDOCK_TLS_CERT_FILE="$DEMO/certs/srv.pem" \
FILEDOCK_TLS_KEY_FILE="$DEMO/certs/srv.key" \
FILEDOCK_ENCRYPTION_KEY_FILE="$DEMO/secrets/master.keyset.json" \
go run ./cmd/filedockd
```

```sh
# 3. 终端 B：使用独立空镜像目录启动双栏 GUI（加载本地测试 CA）
DEMO=$(cat /tmp/filedock-demo-root)
go run ./cmd/filedock gui \
  --server https://127.0.0.1:8443 \
  --local-dir "$DEMO/mirror" \
  --ca-cert "$DEMO/certs/ca.pem" \
  --listen 127.0.0.1:18098
```

```sh
# 4. 终端 C：注册/登录 alice，并从样本目录上传初始文件（保持 $DEMO/mirror 为空）
DEMO=$(cat /tmp/filedock-demo-root)
BASE=https://127.0.0.1:8443/api/v1
CA="$DEMO/certs/ca.pem"

curl --cacert "$CA" -fsS -X POST "$BASE/auth/register" \
  -H "Content-Type: application/json" \
  -d '{"username":"alice","password":"alice-password"}' >/dev/null

TOKEN_A=$(curl --cacert "$CA" -fsS -X POST "$BASE/auth/login" \
  -H "Content-Type: application/json" \
  -d '{"username":"alice","password":"alice-password"}' \
  | python3 -c 'import json,sys; print(json.load(sys.stdin)["token"])')

printf 'v1 initial lecture notes\n' > "$DEMO/samples/lecture-notes.txt"
shasum -a 256 "$DEMO/samples/lecture-notes.txt"

FILEDOCK_TOKEN="$TOKEN_A" go run ./cmd/filedock upload \
  --server https://127.0.0.1:8443 \
  --ca-cert "$CA" \
  --file "$DEMO/samples/lecture-notes.txt"
```

5. **首次拉取（浏览器）**：打开 `http://127.0.0.1:18098`，使用 `alice` / `alice-password` 登录，确认顶部显示 `https://127.0.0.1:8443` 与同步目录 `$DEMO/mirror`。点击 **Pull Personal Dir**，验证状态栏提示首次拉取成功（`events=1, cursor=0->1, downloaded=1`），左栏出现 `lecture-notes.txt`。

6. **另一端更新文件为 v2（终端 C，直接复制执行）**：查询文件 ID → 读取强 `ETag` → 携带 `If-Match` 更新内容 → 实际下载并核对 SHA-256：

```sh
# 获取 lecture-notes.txt 的文件 ID
FILE_ID=$(curl --cacert "$CA" -fsS -H "Authorization: Bearer $TOKEN_A" "$BASE/files" \
  | python3 -c 'import json,sys; items=json.load(sys.stdin); print(next(x["id"] for x in items if x["name"]=="lecture-notes.txt"))')
echo "FILE_ID=$FILE_ID"

# 读取当前强 ETag（保留双引号）
ETAG_V1=$(curl --cacert "$CA" -fsSI -H "Authorization: Bearer $TOKEN_A" "$BASE/files/$FILE_ID/content" \
  | awk 'BEGIN{IGNORECASE=1} /^etag:/ {sub(/\r$/, "", $2); print $2}')
echo "ETAG_V1=$ETAG_V1"

# 携带 If-Match 将远端更新为 v2
printf 'v2 remote update from another device\n' > "$DEMO/samples/lecture-notes-v2.txt"
curl --cacert "$CA" -fsS -X PUT \
  -H "Authorization: Bearer $TOKEN_A" \
  -H "If-Match: $ETAG_V1" \
  --data-binary "@$DEMO/samples/lecture-notes-v2.txt" \
  "$BASE/files/$FILE_ID/content"
echo

# 实际下载并核对 v2 SHA-256
curl --cacert "$CA" -fsS -H "Authorization: Bearer $TOKEN_A" \
  -o "$DEMO/samples/lecture-notes-v2-downloaded.txt" \
  "$BASE/files/$FILE_ID/content"
shasum -a 256 "$DEMO/samples/lecture-notes-v2.txt" "$DEMO/samples/lecture-notes-v2-downloaded.txt"
```

7. **增量拉取（浏览器）**：回到浏览器再次点击 **Pull Personal Dir**，验证状态栏显示 `events=1, cursor=1->2, downloaded=1`，核对本地 `$DEMO/mirror/lecture-notes.txt` 的 SHA-256 与 v2 一致。

8. **本地编辑并推送 v3（验证 Push 不推进全局游标）**：

```sh
# 终端 C：修改镜像目录中的文件为 v3
printf 'v3 local edit pushed via GUI\n' > "$DEMO/mirror/lecture-notes.txt"
shasum -a 256 "$DEMO/mirror/lecture-notes.txt"
```

回到浏览器点击左栏 **Refresh**，选中 `lecture-notes.txt`，点击 **Push Selected File**，验证状态栏显示 `Push updated ... rev v2->v3 (cursor=2 preserved)`（全局拉取游标保持 `2` 不变）。

9. **触发 HTTP 412 版本冲突并核对双边保留**：

```sh
# 终端 C：另一端读取最新 ETag 并更新远端为 v4
ETAG_V3=$(curl --cacert "$CA" -fsSI -H "Authorization: Bearer $TOKEN_A" "$BASE/files/$FILE_ID/content" \
  | awk 'BEGIN{IGNORECASE=1} /^etag:/ {sub(/\r$/, "", $2); print $2}')
printf 'v4 remote winner from another device\n' > "$DEMO/samples/lecture-notes-v4.txt"
curl --cacert "$CA" -fsS -X PUT \
  -H "Authorization: Bearer $TOKEN_A" \
  -H "If-Match: $ETAG_V3" \
  --data-binary "@$DEMO/samples/lecture-notes-v4.txt" \
  "$BASE/files/$FILE_ID/content"
echo

# 同时在本地镜像写入冲突内容（本地基线仍为 v3）
printf 'v4 conflicting local edit\n' > "$DEMO/mirror/lecture-notes.txt"
```

回到浏览器选中 `lecture-notes.txt` 再次点击 **Push Selected File**，验证状态栏提示 `Remote Version Conflict (HTTP 412)`，随后在终端 C 核对本地冲突内容与远端 v4 均完整保留：

```sh
# 核对本地编辑未被覆盖，且远端 v4 未被覆盖
cat "$DEMO/mirror/lecture-notes.txt"
curl --cacert "$CA" -fsS -H "Authorization: Bearer $TOKEN_A" \
  -o "$DEMO/samples/lecture-notes-v4-check.txt" \
  "$BASE/files/$FILE_ID/content"
cat "$DEMO/samples/lecture-notes-v4-check.txt"
shasum -a 256 "$DEMO/samples/lecture-notes-v4.txt" "$DEMO/samples/lecture-notes-v4-check.txt"
```

##### PowerShell 启动与哈希核对命令

在 Windows PowerShell 中，可用以下等价命令创建独立目录、启动加密 HTTPS 服务端/GUI 并核对 SHA-256：

```powershell
# 1. 创建本次演示的独立临时根目录（三个子目录分离）
$DEMO = Join-Path $env:TEMP ("filedock-class-demo-" + (Get-Date -Format "yyyyMMdd-HHmmss"))
New-Item -ItemType Directory -Force -Path "$DEMO\data", "$DEMO\samples", "$DEMO\mirror", "$DEMO\certs", "$DEMO\secrets" | Out-Null
Set-Content -Path (Join-Path $env:TEMP "filedock-demo-root.txt") -Value $DEMO -NoNewline

# 生成密钥（权限需收紧为仅当前用户可读，避免其他用户访问）
go run ./cmd/filedockd keygen --out "$DEMO\secrets\master.keyset.json"

# 2. 终端 A：启动 HTTPS + 落盘加密服务端（证书生成同上 openssl 命令）
$DEMO = Get-Content (Join-Path $env:TEMP "filedock-demo-root.txt")
$env:FILEDOCK_ADDR = "127.0.0.1:8443"
$env:FILEDOCK_DATA_DIR = "$DEMO\data"
$env:FILEDOCK_TLS_CERT_FILE = "$DEMO\certs\srv.pem"
$env:FILEDOCK_TLS_KEY_FILE = "$DEMO\certs\srv.key"
$env:FILEDOCK_ENCRYPTION_KEY_FILE = "$DEMO\secrets\master.keyset.json"
go run ./cmd/filedockd

# 3. 终端 B：以空镜像目录启动 GUI
$DEMO = Get-Content (Join-Path $env:TEMP "filedock-demo-root.txt")
go run ./cmd/filedock gui `
  --server https://127.0.0.1:8443 `
  --local-dir "$DEMO\mirror" `
  --ca-cert "$DEMO\certs\ca.pem" `
  --listen 127.0.0.1:18098

# 4. 核对本地镜像文件与下载样本的 SHA-256
Get-FileHash -Algorithm SHA256 "$DEMO\mirror\lecture-notes.txt", "$DEMO\samples\lecture-notes-v2.txt"
```

#### 双机局域网演示步骤

以下流程适用于两台位于同一局域网的主机：**机器 A**（服务端，假设局域网 IP 为 `192.168.1.10`，主机名为 `filedock-a.local`）与 **机器 B**（客户端）。若课堂现场网络受限或防火墙隔离，可改用“单机双客户端”（在同一台机器上使用两个不同的 `--local-dir` 和 `--listen` 端口分别启动两个 `filedock gui` 进程）作为备选流程；**双机演示结果以真实双机实测为准**。

1. **机器 A：签发覆盖实际局域网 IP/主机名 SAN 的证书并启动服务端**

```sh
# 替换为机器 A 的真实局域网 IP（macOS 可用 ipconfig getifaddr en0，Linux 可用 hostname -I）
LAN_IP="192.168.1.10"
DEMO_A=$(mktemp -d /tmp/filedock-lan-a.XXXXXX)
mkdir -p "$DEMO_A/data" "$DEMO_A/mirror-a" "$DEMO_A/certs" "$DEMO_A/secrets"

# 生成落盘加密密钥
go run ./cmd/filedockd keygen --out "$DEMO_A/secrets/master.keyset.json"

# 生成本地测试 CA 与覆盖局域网 IP/主机名的服务端证书
cat > "$DEMO_A/certs/ca.cnf" <<'EOF'
[req]
distinguished_name = dn
x509_extensions = v3_ca
prompt = no
[dn]
CN = FileDock-LAN-CA
[v3_ca]
basicConstraints = critical,CA:TRUE
keyUsage = critical,keyCertSign,cRLSign
subjectKeyIdentifier = hash
EOF
openssl req -x509 -newkey rsa:2048 -nodes \
  -keyout "$DEMO_A/certs/ca.key" -out "$DEMO_A/certs/ca.pem" \
  -days 1 -config "$DEMO_A/certs/ca.cnf"
openssl req -newkey rsa:2048 -nodes \
  -keyout "$DEMO_A/certs/srv.key" -out "$DEMO_A/certs/srv.csr" -subj "/CN=$LAN_IP"
printf 'subjectAltName=IP:%s,IP:127.0.0.1,DNS:localhost\nextendedKeyUsage=serverAuth\n' "$LAN_IP" > "$DEMO_A/certs/srv.ext"
openssl x509 -req -in "$DEMO_A/certs/srv.csr" \
  -CA "$DEMO_A/certs/ca.pem" -CAkey "$DEMO_A/certs/ca.key" -CAcreateserial \
  -out "$DEMO_A/certs/srv.pem" -days 1 -extfile "$DEMO_A/certs/srv.ext"

# 监听非回环地址（0.0.0.0:8443）时必须配置 TLS
FILEDOCK_ADDR="0.0.0.0:8443" \
FILEDOCK_DATA_DIR="$DEMO_A/data" \
FILEDOCK_TLS_CERT_FILE="$DEMO_A/certs/srv.pem" \
FILEDOCK_TLS_KEY_FILE="$DEMO_A/certs/srv.key" \
FILEDOCK_ENCRYPTION_KEY_FILE="$DEMO_A/secrets/master.keyset.json" \
go run ./cmd/filedockd
```

2. **分发 CA 公钥证书到机器 B**（仅复制 `ca.pem`，切勿复制 `ca.key`、`srv.key` 或 `master.keyset.json`），并在机器 A 与机器 B 各自启动本机回环 `filedock gui`：

```sh
# 机器 A（另开终端）：连接本机 HTTPS，使用独立镜像目录 mirror-a
go run ./cmd/filedock gui \
  --server "https://$LAN_IP:8443" \
  --local-dir "$DEMO_A/mirror-a" \
  --ca-cert "$DEMO_A/certs/ca.pem" \
  --listen 127.0.0.1:18098
```

```sh
# 机器 B：使用从机器 A 拷贝过来的 ca.pem，在本机回环地址启动 GUI 与独立镜像目录 mirror-b
LAN_IP="192.168.1.10"
DEMO_B=$(mktemp -d /tmp/filedock-lan-b.XXXXXX)
mkdir -p "$DEMO_B/mirror-b"
# 假设已将机器 A 的 ca.pem 拷贝到 "$DEMO_B/ca.pem"
go run ./cmd/filedock gui \
  --server "https://$LAN_IP:8443" \
  --local-dir "$DEMO_B/mirror-b" \
  --ca-cert "$DEMO_B/ca.pem" \
  --listen 127.0.0.1:18098
```

3. **同账号跨机增量同步（`alice`）**：
   - 在机器 A 与机器 B 的浏览器分别打开各自本机的 `http://127.0.0.1:18098`，使用同一测试账号 `alice` 登录。
   - 机器 A 上传初始文件后，A 与 B 分别点击 **Pull Personal Dir** 完成首次同步。
   - 在机器 A 修改 `$DEMO_A/mirror-a/<文件>`，点击左栏 **Refresh** 并点击 **Push Selected File** 推送新版本。
   - 在机器 B 点击 **Pull Personal Dir** 增量拉取，并在两台机器分别运行 `shasum -a 256`（或 Windows PowerShell `Get-FileHash -Algorithm SHA256`）核对文件哈希完全一致。

4. **双账号跨机只读共享与撤销（`alice` 与 `bob`）**：
   - 在机器 A 的浏览器登录 `alice`，选中文件或目录点击 **Share** 共享给 `bob`。
   - 在机器 B 的浏览器登录 `bob`，切换到 **Received Shares** 标签页，浏览共享内容并下载到机器 B 本地，核对 SHA-256 与机器 A 源文件一致。
   - 在机器 A 点击撤销该共享；回到机器 B 刷新 **Received Shares** 或尝试再次下载，确认立即失效（返回 `404`）。

## 旧数据迁移与显式认领

从第二轮升级时，服务启动会在事务内自动为 `files` 表补齐 `owner_id` 列（可重复执行），保留已有文件 `id`、`object_key`、`sha256`、`created_at` 和磁盘对象。旧记录的 `owner_id` 初始为空字符串，对所有普通用户不可见；服务启动和用户注册均不会隐式认领旧文件。

目录迁移在同一个事务中创建 `folders` 表和索引，为 `files` 新增可空的 `parent_id` 列。迁移可重复执行，已归属的旧文件保留在其所有者的逻辑根目录。

要将尚未归属的旧文件认领给某个已注册用户，可执行显式本地维护命令：

```sh
FILEDOCK_DATA_DIR=./data go run ./cmd/filedockd claim-legacy --owner alice
```

命令会输出本次认领的旧文件数量（例如 `claimed 1 legacy file(s) for owner alice`），文件随后出现在 Alice 的根目录。重复执行时已归属文件不会被再次修改，报告处理数量为 `0`。

## 操作审计与本地查询（`filedockd audit list`）

服务端在 SQLite `audit_logs` 表中记录操作者用户 ID、动作、资源类型与资源 ID 以及时间，覆盖文件上传完成（`file.upload`）、内容更新（`file.content_update`）、改名/移动（`file.update`）、删除（`file.delete`），目录创建/修改/删除（`folder.create`、`folder.update`、`folder.delete`），以及共享创建/撤销（`share.create`、`share.delete`）。

- 审计写入与业务变更在**同一个 SQLite 写事务**内提交；事务回滚时无成功记录，幂等重试完成上传或重复创建同一共享仅记录首次实际变更。审计表不记录密码、令牌、正文或磁盘对象路径。
- 通过本地命令查询审计记录（`--user` 支持用户名或用户 ID，默认 `--limit 50`，最大 `500`）：

```sh
FILEDOCK_DATA_DIR=./data go run ./cmd/filedockd audit list --user alice --limit 20
FILEDOCK_DATA_DIR=./data go run ./cmd/filedockd audit list --action file.upload --limit 10
```

## 测试与构建

```sh
gofmt -w cmd internal
go mod tidy
go test ./...
go vet ./...
go build ./...
```

`go test ./...` 会执行单元测试、SQLite 迁移与多租户隔离集成测试，以及 `internal/archcheck` 生产代码依赖检查。开发前阅读 [AGENTS.md](AGENTS.md) 和 [ARCHITECTURE.md](ARCHITECTURE.md)。
