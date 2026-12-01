# LikeBox → Go 移植路线图

> 本文是规划与风险清单。阶段 0 用到的探针与基线脚本放在 `migrate/`，属于脚手架，不是正式实现。
> 依据：对 `app.py`（2999 行）、`sync_engine.py`（759 行）、`tray_icon.py`（434 行）、`batch_import.py`（337 行）、`import_rules.py`（149 行）、`launcher.py`（124 行）、`batch_export.py`（45 行）与 5 个模板、3 个前端脚本的逐段阅读。

## 0. 预检结果（2026-12-01）

在正式开工前，先用一份库副本（365 书签 / 12 文件夹 / 6 排除域名 / 384 同步行）做了最小闭环验证，结论如下：

| 检查项 | 结果 |
|---|---|
| Python 侧同步指纹（基线副本） | `67eb3caba3f1723f`，384 行 |
| Go 侧同步指纹（同一副本，Windows） | `67eb3caba3f1723f`，逐行一致 |
| Go 侧同步指纹（同一副本，Android 15 / arm64-v8a） | `67eb3caba3f1723f` |
| `/api/libraries` 响应：Python vs Go | 深比较无差异（字节 208 vs 207，差在 Flask 的末尾换行） |
| canonical JSON 对抗用例 | 12 条（`&`、`<>`、引号、反斜杠、控制字符、emoji、中文、U+2028、DEL、垂直制表符）全部与 Python 一致 |
| 交叉编译 | `CGO_ENABLED=0 GOOS=linux GOARCH=arm64` 一次成功，产物 10.1 MB，ELF64 AArch64 |
| Android 上执行 | 无需任何运行时依赖即可运行，HTTP 模式经 `adb forward` 访问结果与本地相同 |

这一步的价值：把「驱动 + 路径 + 事务 + JSON」四个最容易翻车的环节提前钉死了。尤其是 U+2028 那一项，如果不先测，等到阶段 4 才会以「同步永远不收敛」的形式暴露。

---


## 1. 这次迁移的目标与非目标

### 目标（换语言的正当理由）

- 两个平台各出一个二进制：Windows `LikeBox.exe`、Termux `likebox`（linux/arm64），不再需要 Python 运行时、pip、venv、PyInstaller。
- 启动从秒级降到毫秒级，常驻内存从 40–80 MB 降到 10–30 MB。
- 保持前端零改动：`app.js` / `style.css` / 模板的 DOM 与接口契约完全不变。
- 保持数据零风险：现有 `data/bookmarks.db` 原地可用，与 Python 端可互相同步、可回滚。

### 非目标（这轮不做，做了就是给自己加变量）

- 不改数据库结构、不换字段、不搬 `data/` 目录、不改 `bookmarks.db` 文件名。
- 不把 SQLite 切到 WAL（迁移期间任何 journal mode 变化都会让回滚变复杂）。
- 不做前端重构、不拆 `app.js`、不换成 SPA。
- 不改同步协议语义（业务键、hash、version、墓碑、平局规则一律保持）。
- 不顺手加新功能。新功能等迁移验收完再说。

判断标准：如果某个改动会让"Python 版和 Go 版跑同一份库得到不同结果"，这轮就不做。

---

## 2. 不可动摇的契约

写进验收清单，每次提交都要对照。

| 契约 | 具体内容 | 为什么不能动 |
|---|---|---|
| HTTP 路径与方法 | 135 个 `jsonify` 对应的路径、方法、状态码 | `app.js` 2646 行全靠这些 |
| JSON 字段名与类型 | `bookmark_payload` / `folder_tree` / `build_library_payload` / `status` 等返回结构逐字段一致，数组必须是 `[]` 不是 `null` | 前端直接取 `.length`、`.map` |
| 错误响应 | `{"error": "..."}` + 状态码（400/404/403/401/413/500/201） | 前端按状态码分支 |
| DB 文件 | `data/bookmarks.db`，表名、列名、索引名、`AUTOINCREMENT` 全保持 | 回滚与双端同步的前提 |
| 同步协议 | 业务键格式、`_json_hash` 字节级算法、version 规则、tombstone 规则、平局服务端优先 | 两端互算 hash，不一致就永远在同步 |
| 设置键 | `lan_enabled`、`lan_password_hash`、`secret_key`、`sync_*`、`exclusions_seeded` | 一个键写错，配置全部读不到 |
| 端口与监听 | 8180，`0.0.0.0` | 手机端 `peer_url`、浏览器书签都写死了 |
| 目录约定 | 数据目录跟着可执行文件走（`<exe目录>/data`） | 换目录会产生第二份库，制造分叉 |
| 环境变量 | `LIKEBOX_NO_BROWSER`、`LIKEBOX_NO_TRAY`、`LIKEBOX_BACKUP_HOURS` | `start.sh` 依赖前两个 |

---

## 3. 技术选型（定死，中途不换）

| 能力 | 选择 | 理由 |
|---|---|---|
| HTTP | 标准库 `net/http` + Go 1.22 起的方法+路径参数路由 | 135 个接口用不上框架；路由表集中一处反而好对拍 |
| SQLite | `modernc.org/sqlite`（纯 Go） | 要交叉编译到 Termux，cgo 会逼你上 musl 工具链，直接毁掉"一条命令出二进制"。365 条数据，慢 2–3 倍无感 |
| 模板 | 标准库 `html/template` + `embed` | 模板只有 `if/for` 和 `url_for`，改造量比预想小得多（见 §5.D） |
| 静态资源 | `embed.FS` + `http.ServeContent` | 免掉 PyInstaller 的 `_MEIPASS` 临时解包，这也是启动变快的主要来源 |
| JSON | `encoding/json` + 自建"Python 兼容 canonical 序列化"（见 §5.B） | 同步 hash 必须逐字节一致 |
| 密码校验 | `golang.org/x/crypto/scrypt` + `subtle.ConstantTimeCompare` | 兼容已有 `scrypt:32768:8:1` 哈希 |
| 会话 | 自建 HMAC-SHA256 签名 cookie | 不复刻 Flask/itsdangerous，接受"登录态失效一次" |
| 托盘 | `golang.org/x/sys/windows` 直连 Win32 | 保持与现有 `Shell_NotifyIconW` 行为一致，不引入第三方的消息循环假设 |
| 注册表 | `golang.org/x/sys/windows/registry` | 键名、值名必须与旧版完全一致 |
| 并发 | goroutine + `sync.Mutex` + `errgroup` + 信号量 | 替代 `ThreadPoolExecutor(max_workers=8)` 与 `CHECK_JOBS` 全局表 |
| 日志 | `slog` + 自写轮转（1 MB × 2） | 对齐 `RotatingFileHandler` 行为 |
| 发布 | `-ldflags "-s -w -H=windowsgui"` | 沿用现有 Go 版发布习惯，避免弹控制台窗口 |
| CI | GitHub Actions 出 win/amd64 + linux/arm64 两个产物 | 与现有"构建不落本地环境"的习惯一致 |

---

## 4. 七个阶段

每个阶段都有硬性验收条件，不满足不进入下一阶段。

### 阶段 0：冻结基线（1–2 天）

做什么：

1. 把当前 Python 版完整留档：`git tag` 一个 `pre-go-port`，数据库复制一份到 `data/baseline.db`。
2. 写一个"黄金响应采集器"（Python 侧，一次性工具，不进正式代码）：对固定的请求集逐个调用，把 `status + Content-Type + body` 存成文件。请求集必须覆盖：所有 GET 接口、每个写接口各 2 个正常 + 1 个异常用例、import/export、三条模板页、`/login` 两种状态。
3. 录 3 份真实同步 payload（手机发给电脑的 body、电脑回的 body），存成 fixture。
4. 写"数据指纹"脚本：对每行按 `entity|key|hash` 排序后求 SHA-256，取前 16 位（`docs/SYNC.md` 里用过的 `5b1d627f2009d3cb` 就是这种）。两端都要能算。
5. 记录一次全库链接检测的结果（365 条，含超时项），作为阶段 3 的对照样本。

验收：`baseline/` 目录里有响应、payload、指纹、检测结果四类样本，且能在 Python 版上复现出同样指纹。

### 阶段 1：骨架与存储层（4–6 天）

做什么：

- 目录按 `cmd/`（入口）、`internal/store`（SQLite）、`internal/api`（路由）、`internal/syncer`、`internal/desktop`（托盘/自启）、`web/`（embed 资源）划分。
- `store`：打开库（等价 `timeout=15` → `busy_timeout`）、建表、`ensure_columns` 式增量改列、`migrate_legacy`、`upgrade_schema` 的补 host 与建索引、`settings` 读写。
- 显式初始化顺序：`initDB` → `ensureSyncSchema/DeviceID/State` → 启动备份线程 → 按角色启动同步 worker。不允许用包级 `init()` 做副作用。

验收：

1. 用 Go 打开 `baseline.db`，跑完初始化后，再用 Python 版打开：能正常启动、无异常、无新增列、指纹不变。
2. 反过来：Python 改一条 → Go 能读到 → Go 改一条 → Python 能读到。
3. 同一份库连续跑 5 次 Go 初始化，指纹与列数不变（幂等）。

**状态：2026-12-01 已完成。** 实际结构：根模块 `likebox`（`go.mod` 在项目根），`internal/store`（连接/建表/增量改列/settings/Counts）、`internal/syncer`（canonical 编码 + 行采集 + 指纹，从探针移过来复用）、`cmd/likebox`（`init|check|fingerprint|lines|columns|get|set` 七种模式）。验收结果：

| 验收项 | 结果 |
|---|---|
| Go 初始化后 Python 再 `init_db` | 表/列/索引/计数/设置键全 same，指纹 `67eb3caba3f1723f` |
| 连续 5 次初始化 | 每次都是 384 行、`67eb3caba3f1723f`，零变化 |
| 双向读写（settings） | Go 写 → Python 读 `from-go`；Python 写 → Go 读 `from-python`，指纹不受影响 |
| 从零建库（无文件） | 自动建目录 + 建表，settings 只有 `exclusions_seeded`、`sync_device_id`，二次 init 不变 |
| arm64 交叉编译 + 真机 | `-s -w` 后 7.27 MB，Android 15 上 `init` + `fingerprint` 仍是 `67eb3caba3f1723f` |
| 单测 | canonical 12 条对抗语料、`host_of` 7 条边界全部通过 |

阶段 1 刻意没做的两件事（都记在下游阶段）：空库首次导入 `parse_netscape`（阶段 3）、`ensure_state` 的同步基线填充（阶段 4）。`migrate/probe` 的编码与采集逻辑已并入 `internal/syncer`，探针目录仅作历史留存，不再维护——两份实现同时存在会漂。打 Windows 包时暂时保留控制台（`-mode` 需要输出），`-H=windowsgui` 等阶段 5 有托盘时再加。

### 阶段 2：只读 API（4–5 天）

范围：`/api/libraries`、`/api/folders`、`/api/bookmarks`、`/api/bookmarks/duplicates`、`/api/tags`、`/api/tags/<tag>`、`/api/libraries/<id>/tags`、`/api/exclusions`、`/api/backups`、`/api/network`、`/api/network/status`、`/api/page-title`、`/`、`/tags`、`/tag/<tag>`、`/duplicates`。

验收：与 `baseline/` 逐条比对，比较规则是"解析成 JSON 后深比较 + 类型严格"（不看键顺序、不看 Flask 末尾那个换行）。差异必须为零。`folder_tree` 的隐式节点、`未分类` 节点、`total` 递归求和、`ord` 排序是重点核对项。

### 阶段 3：写 API（6–8 天）

范围：书签 CRUD、批量移动/打标签/删除、移动文件夹、建/改/删文件夹、替换域名、`record_open`、bookmark 重复清理、排除域名增删、网络开关/密码、备份立即执行、导入（Netscape / 批量文本 preview+batch / rules）、导出（HTML / 文本）。

验收：

1. 对同一份库副本执行同一组写操作，Go 与 Python 产出的 `sqlite3 .dump`（去掉 `sync_state.updated_at` 这类时间列）行级一致。
2. `updated_at`/`created_at` 用可注入的时钟（测试时固定），避免同秒抖动造成假失败。
3. 导入 684 KB 的 `favorites_2026_11_18.html`：双方解析出的书签条数、文件夹路径集合、tags 集合完全相同。
4. 批量文本导入用全部 3 个 profile 各跑一遍，文本关联模式（auto/previous/next）、标签作用域（batch/item）结果一致。

### 阶段 4：同步引擎（4–6 天）

范围：canonical hash、业务键构造、快照、merge、墓碑、客户端 worker、`sync_engine.py` 的等价 CLI。

验收：

1. 用阶段 0 录的三份 payload，在 Go 的 merge 实现上重放，产生的库变更与 Python 重放逐行一致。
2. Go 算出的每一条 `hash` 与 Python 对同一行的结果**字节级相同**（这是 §5.B 的最终检验）。
3. 双端互测：Go 跑电脑端、Python 跑手机端（8 秒轮询），连续 20 轮后两端指纹相同；再加"手机新增一条 / 删除一条"，各自 16 秒内可见；最后把角色对调重复一遍。
4. 断线测试：拔掉 `peer_url`，本地读写不受影响，`sync_last_error` 有值，恢复后一轮追平。

### 阶段 5：桌面壳与后台任务（3–4 天）

范围：单实例端口探测、浏览器打开、托盘（打开页面/开机自启/退出）、自启注册表读写与路径修正、日志轮转、备份线程（2 小时、保留 3 份、`integrity_check` 校验）。

验收：

1. 托盘右键三项行为与旧版一致；Explorer 重启后图标能回来。
2. 已开启自启的机器，换成 Go 版后注册表值被修正为新 exe 路径，且没有产生重复项。
3. 备份文件名、时间戳（本地时间）、保留数量、`integrity_check` 与条数校验全部一致。
4. 关闭窗口/退出程序后没有僵尸进程占着 8180。

### 阶段 6：灰度双跑与切换（3–5 天）

做法：

- Go 版跑 8181，Python 版跑 8180，**各自用各自的库副本**，绝不共用同一个 db 文件（两端都有后台线程写库，共库等于自造锁竞争和数据错乱）。
- 用 `/api/*` 的响应 diff 做每日抽查；手机端先切到 Go 版跑一周。
- 切换当天：停 Python → 备份库 → Go 版接管 8180 → 观察 24 小时 → 保留 Python 目录只读一份。

验收：一周内无指纹漂移、无 500、无 `sync_last_error` 累积。

### 阶段 7：收尾（2 天）

- 删掉 `requirements.txt`、`build.ps1`、`LikeBox.spec`、`launcher.py`（或移入 `archive/` 分支）。
- CI 出两个工件；README 重写快速开始。
- 保留一个"应急回滚"说明：Go 版停掉 → Python 版直接接管同一个库（因为 schema 没动，这一步是安全的）。

---

## 5. 坑位清单

按"踩了会疼多久"排序。

### A. 字符串与正则（最容易静默出错）

1. **`\w` 在 Go 是 ASCII，在 Python 是 Unicode。**
   `normalize_tags`（`app.py:224`）、`batch_import.py:35/189/190/211` 都用 `[^\w\-]` 清洗标签。Go 的 `\w` 只认 `[0-9A-Za-z_]`，中文标签会被整段删成空字符串，然后被 `if not cleaned` 丢掉。**现象：导入或编辑后标签凭空消失，没有任何报错。**
   对策：改用 `[^\p{L}\p{N}_\-]`（Go 支持 Unicode 属性），或直接按 rune 过滤。

2. **`\s` 的范围不一样。**
   Python 的 `\s` 含 U+3000 全角空格、U+00A0、\x0b；Go 只含空格和 `\t\n\f\r`。中文用户从网页复制的文本里全角空格很常见，Go 版会把一整段当成一个 token，导致批量导入整批错位。
   对策：拆词不要用正则，用 `unicode.IsSpace` 逐 rune 切；必须用正则时显式写 `[\s\p{Z}]`。

3. **`len()` 是码点，Go `len()` 是字节。**
   `clean_note` 截 2000（`app.py:153`）、`unique_library_name` 的 `name[:70]`/`[:64]`（`app.py:511-516`）、`len(cleaned) > 40`、错误信息 `[:300]`、日志 `[:240]`——在 Go 里按字节截断，中文名 70 字节只有 23 个字，300 字节的错误信息会被切断在半个字中间。
   对策：长度判定用 `utf8.RuneCountInString`，截断用 `[]rune` 或 `utf8.RuneCount` 边界切。

4. **`html.escape` 与 `html.EscapeString` 输出不同。**
   `build_export`（`app.py:2750-2755`）用 `escape(..., quote=True)`，单引号输出 `&#x27;`；Go 输出 `&#39;`。功能无差别，但导出的 HTML 文件与基线做字节比对时会全行不同。
   对策：导出比对只看解析后的链接集合，不比对字节；或者自己实现与 Python 一致的转义表。

5. **`Path(filename).stem`**：Windows 的 `os.path.basename` 同时认 `/` 和 `\`，Go 的 `filepath.Base` 在 Linux 上只认 `/`。上传文件名若带反斜杠，Termux 版会把整条路径当成文件名。
   对策：两平台都把 `\` 先替换成 `/` 再取最后一段。

### B. JSON 与哈希（迁移失败的唯一致命项）

6. **`json.Marshal` 默认会把 `&`、`<`、`>` 转成 `\u0026` 等。**
   `_json_hash`（`sync_engine.py:145`）与 `_bookmark_key`（`sync_engine.py:187`）都是 `ensure_ascii=False` 的紧凑 JSON。带查询参数的 URL（`?a=1&b=2`）在 Go 里会变成 `?a=1\u0026b=2`，**hash 不同、业务键不同**。
   后果不是崩，而是：每轮都判定"内容变了"，版本号无限上涨，两边永远同步不收敛，墓碑键和状态键对不上。
   对策：**不要用 `encoding/json`**。实测 `SetEscapeHTML(false)` 只能解决 `&`、`<`、`>`，`U+2028`/`U+2029` 仍然会被转义成 `\u2028`，而 Python 在 `ensure_ascii=False` 下是原样输出——这一条差异同样会让指纹分叉。正确做法是手写一个受控的 canonical 编码器（只处理 `map[string]any` / `[]string` / `string` / `int64` / `bool` / `nil`），字符串转义规则照抄 Python：只转 `"` 与 `\`，控制字符用 `\b \f \n \r \t` 或 `\u00xx`，0x7f 与非 ASCII 原样输出。配套单测至少覆盖：`&`、`<>`、引号、反斜杠、`\x01`、`\x0b`、`\x7f`、emoji、中文、`U+2028`。

7. **数字经过 `map[string]any` 会变成 float64。**
   收到 payload 后如果解成 `map[string]any` 再重新哈希，`1700000000` 会变成 `1.7e+09`，hash 立刻不一致。
   对策：用带 `int64` 字段的结构体解码；远端行优先直接使用对端传来的 `hash`（协议里本来就带）。

8. **`null` 与 `[]` 是两种东西。**
   Python 的 `tags_list("")` 返回 `[]`，Go 里 `var tags []string` 的零值是 `nil`，序列化成 `null`，前端 `data.tags.length` 直接 TypeError。
   对策：所有数组字段一律初始化为空切片；`icon` 这类允许为空的字段用 `*string`，并明确"空串 → null"还是"空串 → \"\""（`_apply_row` 里是 `_text(icon) or None`，即空串存 NULL）。

9. **Flask 会给 JSON 加末尾换行，并按字母排序键。**
   不影响前端，但会让"字节比对"的验收脚本制造假失败。
   对策：采集基线时就按"解析后深比较"来做，别比字节。

10. **`json.dumps(..., sort_keys=True)` 与 Go map 序列化的排序规则一致（都是字节序）**，这块反而不用操心——前提是第一层就是 `map[string]string/int64`，别混进结构体字段顺序依赖。

### C. SQLite

11. **Python 的 `sqlite3` 是隐式事务，Go 的 `database/sql` 是自动提交。**
    `with db:` 在 Python 里包住一段写操作，异常就回滚；Go 里每条 `Exec` 直接落盘，中途失败就留下半截数据（最典型是 `api_sync_merge` 的 `db.rollback()` 形同虚设，以及导入 365 条只写进去一半）。
    对策：每个写接口包一个显式事务（`BeginTx` → 成功 `Commit` → 出错 `Rollback`），并把"事务边界"写进 handler 模板，不允许裸 `Exec`。

12. **`busy_timeout` 必须显式设置。**
    `sqlite3.connect(..., timeout=15)` 等价 15 秒忙等。Go 驱动默认不等，遇到备份线程或同步 worker 正在写，直接返回 `SQLITE_BUSY`。
    对策：DSN 里加 `_pragma=busy_timeout(15000)`；并发写路径统一走同一个 `*sql.DB`。

13. **`journal_mode` 别改。** 现在不是 WAL。改成 WAL 会留下 `-wal`/`-shm`，回滚到 Python 时需要额外处理。迁移期保持原样，要改放到迁移完成后单独做。

14. **`INSERT OR IGNORE` + `RowsAffected` 才是"插入了多少条"。**
    `insert_bookmarks` 用 `cur.rowcount` 计数（`app.py:506`），Go 里要用 `RowsAffected()`；`INSERT OR IGNORE` 被忽略时返回 0。别用"查总数相减"。

15. **备份不能用"复制文件"。**
    `backup_database`（`app.py:2882`）用的是 `sqlite3.backup()` 在线一致性快照 + `integrity_check` + 条数校验。
    Go 对策：优先用驱动的 backup 接口；驱动没有就用 `VACUUM INTO`（同为一致性快照），**绝不能在写入过程中 `io.Copy` 一个 `.db` 文件**。校验段（integrity_check、bookmarks/folders 条数比对、`.tmp` → rename）照抄逻辑。

16. **时间戳一律是整数秒，且备份文件名用本地时间。**
    `time.strftime("%Y%m%d-%H%M%S")` 是本地时区；Go 用 `time.Now().Format(...)` 不要用 UTC，否则备份排序和保留策略看起来会错乱。

17. **`folders` 的主键是 `(library_id, path)`，`libraries.name` 的唯一性是应用层保证的。**
    别"顺手"给 `libraries.name` 加 UNIQUE 索引，会改变现有脏数据的接受能力。

### D. HTTP 语义

18. **`request.remote_addr` 是纯 IP，Go 的 `r.RemoteAddr` 是 `ip:port`。**
    `is_local_request`（`app.py:274`）直接判 `127.0.0.1`。Go 里拿 `r.RemoteAddr` 去比字符串永远不相等 → 所有本机请求被当成局域网访问 → 被密码拦住 → 电脑自己都打不开页面。
    对策：`net.SplitHostPort` 后判 `IsLoopback()`，同时保留 `127.` 前缀判定。

19. **中间件顺序决定同步能否工作。**
    `guard_lan_access`（`app.py:1934`）的白名单是：`/static/*`、`/login`、`/logout`、`/api/network/status`，外加"`/api/sync/merge` 且 sync token 合法"。如果 Go 里先做 LAN 守卫再在 handler 里校验 token，手机端同步会被 403 挡掉。
    对策：守卫里就完成 token 校验（或让守卫对该路径直接放行、handler 再校验），并写一条"无 cookie、只有 token 的 merge 请求"验收用例。

20. **`send_file` 的 `as_attachment` 是 `Content-Disposition: attachment`。** Go 里要手写；文件名是 ASCII，不用管 RFC 5987 编码。导出前先把文件写到 `data/favorites_likebox.html` 再发送——这个副作用要保持，因为用户会去 `data/` 找文件。

21. **静态文件的缓存行为。**
    Flask 的 `send_from_directory` 带 `Last-Modified`/`ETag` 与 304。模板里已经有 `?v=44` 版本串，所以功能上不依赖 ETag，但**不要**顺手加 `Cache-Control: max-age=31536000`，否则改完 JS 用户看不到更新（现在 `after_request` 只对 HTML 加 no-store）。

22. **`after_request` 只对 `text/html` 加 `no-store`。** Go 的中间件要对"响应头里 Content-Type 是 text/html"的所有响应生效，包括 403/404 的 HTML 页面。

23. **multipart 与表单。**
    `/api/import` 收 `request.files["file"]`（最大样本 684 KB）；`/login` 收 urlencoded 表单；`/api/sync/merge` 收 JSON 且有自己的 8 MB 上限。Go 里三种都要分开处理，并且给 body 加 `MaxBytesReader`；注意 Flask 现在**没有**全局上限，别偷偷加一个比 684 KB 还小的限制。

24. **404/405 的响应体。**
    Flask/Werkzeug 返回 HTML 错误页，Go 默认是纯文本。前端只看状态码，问题不大；但如果 `app.js` 里有 `res.json()` 在 404 分支上被调用过，就会炸。验收时把所有 404 用例都跑一遍。

### E. 会话与密码

25. **`lan_password_hash` 是 Werkzeug 的 scrypt：`scrypt:32768:8:1$<16字符盐>$<128位hex>`。**
    参数等价于 `n=32768, r=8, p=1, dklen=64`，`maxmem≈34.6 MB`。Go 用 `scrypt.Key` 时必须给足内存，否则直接返回错误；比对要用常量时间。**迁移后旧密码必须还能登录**，这条单独验收。

26. **不要试图复刻 Flask 的 session cookie。**
    它是 itsdangerous 的 `base64url(zlib(json)).timestamp.hmac-sha1`，盐是 `cookie-session`，签名用 `secret_key`。能复刻，但没必要，而且 `secret_key` 在库里，一动不影响 Python 端。
    对策：自建 HMAC 签名 cookie（`lan_ok` + 过期时间），接受"所有已登录浏览器要重新输一次密码"。同时**保留 `secret_key` 不删不改**，方便回滚。

27. **Cookie 属性要对齐：`HttpOnly`、`SameSite=Lax`、`Path=/`。** 少了 `SameSite`，某些浏览器在局域网 http 场景下会丢 cookie。

### F. 并发与生命周期

28. **`CHECK_JOBS` 是进程内全局表 + 锁。**
    "同一收藏夹只允许一个运行中的检测任务"这个判断必须原子（先查再插，在锁内）。Go 里用 `sync.Mutex` 保护 map；job 的字段名（`id/total/done/ok/fail/domain_fail/running/library_id`）一个不能少，前端在读。

29. **检测线程用的是独立连接。**
    `run_check_job` 自己 `connect()` 一个新连接写结果。Go 里共用 `*sql.DB` 是对的，但要保证这些写**不在**某个请求的事务里，否则会跟 UI 请求的事务互锁。

30. **状态码语义别搞错。** `net_status`：1 可达、0 未知或被排除、2 失败；`domain_status` 只在 `net_status==2` 时才算；错误文本截 300 字。异步任务还要处理"id 不存在"的情况（`done += missing`）。

31. **包导入不能有副作用。**
    现在 `app.py` 在第 2784 行就 `init_db()`、`maybe_start_worker()`、`start_backup_worker()`、`load_secret_key()`。Go 里放进 `main()` 显式调用；否则 `go test` 一跑就会起 3 个后台线程、改数据库。

32. **退出要干净。** 现在靠 `os._exit()`。Go 要：停 HTTP server（带 context 超时）→ 停 worker → 等备份线程（它可能正睡 2 小时，要能被 channel 唤醒）→ 注销托盘图标。

### G. Windows / 托盘

33. **Win32 消息循环必须锁 OS 线程。**
    `GetMessageW` 阻塞，goroutine 可能在等待期间被调度到别的线程，导致窗口过程回调崩溃或图标不响应。要在 main goroutine 上 `runtime.LockOSThread()` 后再进循环。

34. **回调必须用 `syscall.NewCallback`，且不能是闭包捕获的临时状态。**

35. **`NOTIFYICONDATAW` 的 `cbSize` 与字段顺序必须完全匹配。** 现在 `tray_icon.py:86-103` 用的是 Vista 之后的完整结构（含 `guidItem`、`hBalloonIcon`）。Go 里结构体字段类型/对齐写错，`cbSize` 就会算错，`Shell_NotifyIconW` 返回失败但不会告诉你原因。

36. **Explorer 重启。** 现有实现监听 `TaskbarCreated` 消息后重新 `NIM_ADD`（`_taskbar_created`）。Go 版必须注册同名消息（`RegisterWindowMessage("TaskbarCreated")`），否则注销登录后图标消失。

37. **注册表**：`HKCU\Software\Microsoft\Windows\CurrentVersion\Run`，值名 `LikeBox`，类型 `REG_SZ`，内容是带引号的 exe 路径。启动时若发现值与当前路径不同要修正（`sync_startup_path`）。路径变了但值名不变，才能不被当成第二个自启项。

38. **图标文件。** 现在从 `_MEIPASS` 或脚本目录加载 `assets/likebox.ico` 再 `LoadImageW(LR_LOADFROMFILE)`。Go 用 `embed` 后没有实体文件，要么启动时释放到临时目录（用完不删也行），要么改成资源内嵌 + `LoadImageW` 的 `LR_SHARED` 路径。别在这上面耗两天，选前者。

39. **`-H=windowsgui` 之后没有 stdout。** 现在所有 `print()`（`migrate_legacy`、`init_db`）在 GUI 版里本来就看不见；Go 版一律走日志文件，别指望控制台。

40. **单实例判断是"端口是否在监听"，不是文件锁。** 用 `net.Listen` 探测 8180 后再决定"是打开浏览器还是继续启动"；不要用 pid 文件（Termux 那边 `start.sh` 的 pid 文件是另一套机制，别混）。

### H. 文件与部署

41. **数据目录用 `os.Executable()` 的父目录，不能用 CWD，也不能用 `os.Args[0]`。** Termux 的 `start.sh` 会先 `cd` 到项目根再启动，但桌面快捷方式不会。

42. **路径分隔符**：库里的 `folder` 一律用 `/` 存；Windows 上别用 `filepath.Join` 去拼业务路径，会引入 `\`。

43. **Termux 上**：二进制要能被 `nohup` 起来、能写 `data/`、能读 `config/`；`termux-wake-lock` 由 shell 脚本负责，Go 不用管。注意 Android 上 `/proc` 与 `os.Executable` 在 `exec` 自更新场景下的行为（本项目不涉及自更新，不用管）。

44. **交叉编译**：`CGO_ENABLED=0 GOOS=linux GOARCH=arm64`；Windows 用 `GOOS=windows GOARCH=amd64`。因为是纯 Go 驱动，两边都不需要 C 工具链——这正是选 `modernc` 的核心原因。

45. **日志轮转自写**：1 MB 上限、保留 2 份、UTF-8、行首时间戳。`slog` 的 JSON handler 和现在的文本格式不同，如果 `docs` 或排障习惯依赖现有格式，就用文本 handler 自己拼。

### I. 预检阶段实际踩到的三个坑（2026-12-01 实测，已解决）

46. **`encoding/json` 连 U+2028 都转义。** 关掉 `SetEscapeHTML` 后 `&<>` 正常了，但 `U+2028`/`U+2029` 仍是 `\u2028`，Python 是原样输出，指纹直接分叉。现象是 12 条对抗语料里 11 条通过、只有这一条失败——如果没有这条用例，就会带着它进入阶段 4。结论：canonical 编码器必须自写，见 §5.B 第 6 条。

47. **单连接池 + 嵌套查询会自锁。** 探针为了省事用了 `SetMaxOpenConns(1)`，然后在遍历 `libraries` 游标的过程中调用 `QueryRow` 数书签——第二个查询要连接，唯一的连接被游标占着，于是永久阻塞（HTTP 请求挂到超时，进程不报错）。正式实现里「列表 + 逐项计数」这种模式很常见，必须先把游标读完再发后续查询，或者把连接池开到 ≥2 并明确写出为什么。

48. **Flask 的 JSON 末尾带换行。** `/api/libraries` 同内容下 Python 208 字节、Go 207 字节。功能无差别，但字节级比对会失败，验收必须按「解析后深比较」做，不是 diff 文本。

### J. 阶段 1 实做时踩到的坑（2026-12-01）

49. **布尔取反做开关，必翻。** 打开库的辅助函数原本写的是 `openDatabase(path, !allowCreate)`，于是 `set` 模式带着 `query_only(1)` 打开，第一次写入才报 `attempt to write a readonly database (8)`——打开阶段完全正常，读也正常，只有写才炸。改成显式三参数（`readonly`、`allowCreate`）后一次通过。以后任何「读/写」「存在/新建」的组合都照这个写，别用取反表达。

50. **空库 + 没有默认导入源时，Python 版会崩，Go 版不会。** 在 Go 新建的空库上跑 Python 的 `init_db()`，建表本身成功，但模块级代码紧接着调 `sync_engine._primary_library`，抛出 `RuntimeError: 数据库里没有收藏夹`。这是 Python 侧既有的边界（首装时靠「默认导入源存在 → 先建库」绕过去了），不是 Go 版做错。不要为了「对齐」把这个崩溃也复刻进来。

51. **不要赌 modernc 支持多语句 Exec。** 建表脚本改成按 `;` 切分逐句执行，稳且报错能定位到具体那一句（错误里现在会带上该句首行）。同时记住 SCHEMA 里目前没有任何含分号的字面量；将来若加了，切分逻辑必须一起改。

---


## 6. 验证方法（比代码更重要）

没有测试网是这个项目最大的风险。补网的成本很低，不补的成本很高。

1. **黄金响应 diff**：Python 采基线 → Go 回放 → 深比较（键序无关、类型严格）。这是 135 个接口的回归网，一次投入、全程复用。
2. **行级 DB diff**：两边对副本执行同一操作，`SELECT` 全表按主键排序后逐行比对；时间列用固定时钟。
3. **同步双向矩阵**：{Python-电脑, Go-电脑} × {Python-手机, Go-手机} 四组合，每组跑 20 轮 + 增删各一条。
4. **指纹闸门**：任何一次改动后，两端指纹必须一致；不一致就停下查 hash，不要往下写功能。
5. **回滚演练**：Go 写过的库 → Python 直接打开 → 正常跑一轮同步。这个演练必须在阶段 3 结束时就做一次，不能等到上线前。

---

## 7. 时间表（业余节奏，每天 2–3 小时）

| 阶段 | 内容 | 工期 | 累计 |
|---|---|---|---|
| 0 | 冻结基线 | 1–2 天 | 第 1 周 |
| 1 | 骨架与存储 | 4–6 天 | 第 2 周 |
| 2 | 只读 API | 4–5 天 | 第 3 周 |
| 3 | 写 API | 6–8 天 | 第 4–5 周 |
| 4 | 同步引擎 | 4–6 天 | 第 6 周 |
| 5 | 桌面壳 | 3–4 天 | 第 7 周 |
| 6 | 灰度双跑 | 3–5 天 | 第 7–8 周 |
| 7 | 收尾 | 2 天 | 第 8 周 |

约 4–5 周业余。全职投入约 2 周。缓冲按 20% 算。

**止损线**：如果阶段 4 结束时双端指纹还对不上，说明 canonical JSON 或业务键没做对——此时应该停下来把那一层重做，而不是继续写桌面壳。反过来，阶段 1–3 只要有一个接口 diff 不为零，也不要进入下一阶段。

---

## 8. 风险登记

| 风险 | 概率 | 影响 | 应对 |
|---|---|---|---|
| canonical hash 不一致导致同步抖动 | 高 | 致命 | §5.B 专项单测 + 指纹闸门，阶段 4 前必须有 |
| 事务边界丢失导致半截写入 | 中高 | 数据损坏 | 每 handler 强制事务模板 + 导入中途失败演练 |
| 托盘 Win32 细节反复返工 | 中 | 拖 2–3 天 | 放到最后阶段；实在不行先砍托盘，只保留"启动即开浏览器" |
| 正则语义差异造成标签/导入错位 | 中高 | 静默错数据 | 用 20 条含中文/全角/emoji 的样本做双端对比 |
| 手机端 arm64 二进制跑不起来 | 低 | 阻塞手机 | 阶段 1 就交叉编译一个最小 HTTP 服务到 Termux 试跑，别等最后 |
| 双跑共用库造成分叉 | 中 | 数据错乱 | 双跑必须用库副本 + 不同端口 |
| 迁移期间顺手改架构 | 中 | 工期翻倍 | §1 的非目标清单，写进文档、每次评审对照 |

---

## 9. 建议的包结构（只列划分，不列实现）

```
cmd/likebox/          入口：初始化顺序、命令行、平台分支
internal/store/       连接、schema、迁移、查询与事务封装
internal/api/         路由表、中间件（LAN 守卫/无缓存/日志）、handler
internal/syncer/      canonical hash、快照、merge、worker、CLI
internal/desktop/     单实例、浏览器打开、托盘、自启、日志轮转、备份
web/                  embed：templates、static、config、assets
```

理由：`syncer` 独立成包，才能在阶段 4 用"命令行重放 payload"的方式对拍，不用起 HTTP 服务。

---

## 10. 第一天就能做的三件事（2026-12-01 已完成，结果见 §0）

1. 复制 `data/bookmarks.db` 成一份基线副本，跑一次指纹脚本，把结果写进 `docs/`。（有了指纹，后面每一步都有据可依。）
2. 用 Go 写一个只有 `/api/libraries` 的最小服务，打开基线副本，与 Python 的输出做一次 diff。（验证驱动、路径、事务、JSON 四件事是否成立。）
3. 交叉编译这个最小服务到 `linux/arm64`，在手机端跑起来并访问一次。（验证阶段 1 的最大未知项。）

配套脚手架（都在 `migrate/`，可随时删除或并入正式仓库）：

- `migrate/fingerprint.py`：Python 侧同步指纹与逐行清单。
- `migrate/serve_reference.py`：用隔离副本启动 Python 参考服务，避免污染真实库。
- `migrate/capture.py` / `migrate/diff_api.py`：接口样本采集与严格深比较。
- `migrate/probe/`：Go 探针（`serve` / `libraries` / `fingerprint` / `lines` 四种模式）与 canonical 哈希测试。

