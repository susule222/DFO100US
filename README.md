# 美服 100 级服务端（DFO100US）搭建与开发项目

将美服 DFO 客户端 `D:\DNF\client\100US\DFO`（`v2.24.0.124`，2023-02-27，Lv100 内容）接入本地/局域网自研 Go 服务端 `wireprobe-us100` 的完整工程，包含 Go 主服务端、PySide6 桌面登录器与 GM 管理终端（`100US登录器.exe` / `tools/atelier/`）、离线客户端补丁（`ngs_stub`）、PVF 合并与中文本地化工具链及一键启动脚本。

> 开发与协议文档索引：[架构说明](server-us100/docs/architecture.md) · [重建记录](server-us100/docs/REBUILD-100US.md) · [PVF 本地化说明](server-us100/docs/US100-PVF-LOCALIZATION.md) · [客户端分析](server-us100/docs/CLIENT-US100-ANALYSIS.md) · [登录器使用与维护说明](tools/atelier/使用说明.md) · [DNF100 客户端结构](DNF100客户端结构.md)

---

## 当前开发进度（2026-12-20 更新）

### 1. 基础接入、核心网络栈、账号认证与存储
- [x] **核心网络栈重构（`internal/network` / `internal/game/dnfpb`）**：全面迁移至 US100 `v2.24.0.124` 原生动态握手管线，支持每会话独立 CSPRNG 1024 字节密钥表（`-dynamic-keys=true`）、无静态 `.bin` 依赖的 `CMD 1554` / `CMD 1` 动态应答、`OutboundFilter` 统一出站拦截、`nudp` 房间隔离中继与 `webauth` HTTP/RSA 服务；出站批量合并写、32 KB 读缓冲与异步 JSONL 事件日志（`asyncEventLogger`），支持 `SIGINT`/`SIGTERM` 优雅关停。
- [x] **客户端离线补丁与公网隔离（`ngs_stub` / `us100_net_isolate.py`）**：6 个序号导出桩、`en-US` locale 补丁、`MessageBox` 抑制、NGS 初始化跳过（`0x4EC40B7 je→jmp`）、`WndProc` 窗口保护、选频道去黑屏、默认启用 `net_isolate=1` 公网隔离；新增武器误卸下保护、PartSet / 礼盒弹窗空指针防护及致命异常/CRT 退出栈回溯诊断日志。
- [x] **局域网绑定与插件系统（`sdk/plugin/` / `internal/pluginhost/`）**：支持 `0.0.0.0` / 局域网绑定与按客户端地址动态通告频道 IP；支持客户端/服务端外置 DLL 插件加载与收发包钩子。
- [x] **账号认证与单文件存储（`db100`）**：项目内单文件数据库 `server-us100/runtime/us100.db`；追加写 WAL（`-wal`）+ 后台防抖原子压缩、按触及键回滚事务与分表序列化缓存；登录器内置账号注册、PBKDF2 校验、建库门禁、旧档迁移与一键删库重置。
- [x] **一键启动、PVF 目录校验与预检**：`100US登录器.exe` / `一键启动开发环境.cmd` + `tools/us100_preflight.py` + `tools/atelier_runtime.py` 全量目录/Mod 事务完整性预检 + 内置 `tools/go` 自动增量编译 + 发布哈希锁校验（`AGENTS.md`）；PVF Mod 合并新增 `HSrm` 规范字符串偏移复用、存量自修复与原生查找回读校验。

### 2. 选角、城镇、养成、冒险团、任务与副本
- [x] **选角、转职、觉醒与副职业**：角色选择列表完整展示装扮/克隆装扮/武器外观；原生转职与全职业不可编辑转职/觉醒技能投射、1A/2A/3A 觉醒任务副本与回城同步、`[steel learning skill]` 偷学技能 SP 缩放与等级惩罚、战术家契约 TP 技能；角色栏位扩展与 `[slot expansion]` 辅助装备/魔法石/耳环特殊栏位解锁（`[userInfo+0x1d8]`）；副职业配方学习、制作、多职业灵魂提取、放弃与商店修理/升级。
- [x] **背包、仓库、称号簿与养成**：
  - 背包整理/整理锁/安全锁、`Safe II` 24 格、`999,999` 材料堆叠、账号级传说灵魂、升级券、邮箱交互，复活币/冒险宝石/门票/分解材料精准路由
  - **称号簿**实时进度同步、账号金库 `CMD 18` 与成就钩子补全；装扮开孔/徽章镶嵌、装备/宠物宝珠附魔、公会勋章守护珠；魔法封印解封、装备名望、NPC 商店出售与回购
  - 装备耐久与修理、安全强化/增幅、炼化（`CMD 430`）、改造（`CMD 1734`）、`CMD 30` 经验/疲劳道具、`CMD 510` 礼包开启、里程商店包装拆封、NPC 好感度（`CMD 806/1704`）
- [x] **宠物与冒险团 / 阿拉德冒险（Explorer Club）**：冒险团 8 大模块、阿拉德冒险每 10 级金币奖励、`ACK 1982` 元组顺序修复与一键领取阶段奖励、选角界面冒险团名称初始化/校验（`NOTI 1363` / `CMD 1436`，保留 MBCS 原字节）、`CMD 375` 冒险团查询与 Mode 3 角色查看。
- [x] **任务链与副本循环**：Lv.1–100 主线/支线/日常/重复任务链；Layered 叠加地图 `[CHANGE MAP]` 跳转与回访、`[boss map]` 识别、`[clear condition] [destroy object]` 破坏物通关、单难度副本任务推进、`[special passive object]` / `[ridable object]` 不阻塞清房、剧情摧毁假 Boss 免 `CMD 117` 通关、副本难度解锁持久化、副本绑定狩猎任务结算；新增地下城与生活（DNL / 阿伊）协议与商店目录路由。

### 3. AI 玩家、社交组队、拍卖行、新频道与活动
- [x] **城镇 AI 玩家与 AI 组队**：城镇 AI 玩家（全套装扮/装备/徽章/护石符文目录、A* 网格寻路与卡墙脱困、NPC/传送门兴趣点、跨区传送门进出场、切图批次期间暂停 AI 心跳）、AI 队友跟随与副本同行、P2P UDP 环回应答与密钥同步、队伍踢人/转让队长、`NOTI 11`/`NOTI 9` 时序修复、好友/邮件/社交 AI 自动回复与登录器 AI 策略页。
- [x] **AI 拍卖行**：迁移至 US100 原生分类码（含装备细分叶子分类、旧挂单回填）、名望/强化/等级筛选与列排序、价格历史与收藏、账号金库交易、无名/PvP/测试物品过滤、按表修订号快照缓存与机器人批量成交/上架。
- [x] **新频道与传送**：时装市场（Avatar Market，频道 `Type 70` / Town 90，`CMD 1727..1731` 浏览/上架/购买/点赞/心愿单）、决斗场第 6 赛季（`Type 8/13` 频道，AI 对决、RP/段位/金币奖励持久化，校验通过后才分发决斗场命令）、光环装扮传送（`CMD 462`）、码头/飞空艇 `[teleport area option]` 世界旅行；特殊频道坐标仅存于内存，不覆盖普通频道存档。
- [x] **商城、活动与本地化**：CERA 商城与 41,394 个 PVF 礼盒目录、积分商城、Neo 契约/租赁；活动中心与历史活动管线（Ev392/500/502/514/516/519/802/878、S/SSS 评级通行证与称号簿进度）；非掉落装备（活动/网吧/租赁/成长/凤凰/决斗场等）掉落池过滤；全量中文本地化与登录器 Mod 工坊。

### 4. 待完善事项
- [ ] 高阶团本（超时空漩涡/普雷/希洛克/奥兹玛）运行时阶段状态机、团本实时竞拍与特殊房间（如 `BOSS_TOWER`）机制补全（参考 [next39-dungeon-packets.md](server-us100/docs/protocol/next39-dungeon-packets.md)）
- [ ] 拍卖行竞价与非白名单装备玩家自主寄售（AI 拍卖行分类/筛选/价格历史/收藏已上线）
- [ ] 决斗场真人对战匹配与房间同步（目前为 AI 对决）、时装市场挂单持久化（目前为进程内存）
- [ ] 替换 `configs/us100/rules.cards.json`、`rules.drop.json`、`rules.experience.json` 中仍沿用 90 级参考公式的经验/掉落/翻牌参数（`rules.bag.json`、`rules.wear.json` 与 `vault.generated.json` 已切换为 US100 客户端/PVF 原生验证配置）

---

## 关键技术规格

### 客户端（`D:\DNF\client\100US\DFO`）
- 美服 DFO `v2.24.0.124`，`DFO.exe` 约 171 MB（Themida 壳，`.text` 未加密），与韩服 100 级同协议代（DNFPB protobuf 58/30）
- `Script.pvf` 约 390 MB，RSA + AES 双层包装
- NGS：`NGClient64.aes`（6 个序号导出）+ `BlackCipher` 目录
- 启动参数格式：`13?<host>?<port>?probe?000...?0?0?30?0?0?0`

### 服务端（`server-us100`，Go 1.26）
- 主监听（频道握手 + 游戏）：默认本地/可配置 `0.0.0.0` 绑定随机游戏端口，建连先发 `channelinfo`
- 频道目录刷新：`7001` 端口（独立 socket，11 字节头 + AES-ECB / zlib）
- 会话密钥：`channelinfo` protobuf `field 3`（默认每会话 CSPRNG 动态生成 1024 字节密钥表，兼容静态 `-fixture` 回退）
- 线协议：客户端 13 字节头 `[0]=type [1:3]=id [3:7]=len [7]=crc8 [11:13]=marker` + 加密 body；服务端 16 字节头（校验和位于 `[11]` 单字节）

---

## 目录结构

| 目录 / 文件 | 说明 |
| --- | --- |
| `server-us100/` | Go 主服务端（`cmd/wireprobe` 核心网关、`cmd/*` 导入与审计工具、`internal/*` 领域/协议/活动/存储层、`configs/` 配置、`docs/` 协议文档、`scripts/atelierlibrary` 目录生成器） |
| `tools/atelier/` | PySide6 桌面登录器源码（账号认证/建库删库、物品可视化发放、全局掉落、时装试衣间、Mod 工坊、角色属性、活动中心） |
| `ngs_stub/` | US100 客户端离线补丁源码（`build.bat` 编译并部署至客户端目录） |
| `tools/` | 启动/预检/停止脚本（`us100_interactive.py`、`us100_preflight.py`、`us100_stop.py`、`us100_client.py`）、频道/活动 UI 补丁与 PVF 本地化脚本 |
| `runtime/` | 运行期日志、会话状态（`interactive/ready.json`、`run.json`）、本地 PVF 解包与内存镜像（已由 `.gitignore` 排除，不入库） |
| `100US登录器.exe` | 桌面登录器入口（启动 `tools/atelier/bootstrap.pyw`） |
| `一键启动开发环境.cmd` / `启动服务端.cmd` | 命令行一键执行预检、按需重编并拉起服务端与客户端 |
| `启动客户端.cmd` / `停止服务端.cmd` | 单独拉起客户端接入运行中服务端 / 清理并停止会话 |

---

## 快速运行与测试

- **推荐方式（桌面登录器）**：双击 `100US登录器.exe` → 在主页输入账号与密码点击「创建账号」（自动生成 `us100.db`）或「登录账号」→ 点击「立即进入 100 级世界」。忘记账号密码时可直接点击主页「删除数据库」重置。
- **命令行一键启动**：双击 `一键启动开发环境.cmd` 或 `启动服务端.cmd`；仅启动服务端可运行：
  ```bash
  python tools/us100_interactive.py 13 normal --no-client
  ```
- **启动前预检**：
  ```bash
  python tools/us100_preflight.py
  ```
  默认客户端目录为 `D:\DNF\client\100US\DFO`，可通过环境变量 `DFO_CLIENT_DIR` 覆盖。
- **核心自动化测试**：
  ```bash
  # 服务端协议与核心流程测试
  cd server-us100 && ..\tools\go\bin\go.exe test ./cmd/wireprobe ./internal/game/protocol ./internal/admin

  # 登录器账号认证、删库与界面测试
  python -m unittest tools/atelier/test_account_auth.py tools/atelier/test_epic.py -v
  ```

---

## Git 分支与版本管理

仓库地址：`https://github.com/susule222/DFO100US`

| 分支 / 标签 | 用途 |
| --- | --- |
| `main` | 稳定主干分支（对外展示与阶段稳定版本） |
| `DFO100US` | 当前活跃开发主分支（日常服务端、登录器、活动与本地化迭代） |
| `dev` | 初始基线保留分支 |
| `v0.1.0-us100-baseline` | 初始稳定基线回滚标签（提交 `70d9423`） |

### 常用合并与回滚命令
```bash
# 1. 日常在 DFO100US 分支提交并推送
git checkout DFO100US
git status -sb
git add <改动文件>
git commit -m "feat/fix: 变更说明"
git push origin DFO100US

# 2. 阶段验收通过后合并到 main 并打新回滚标签
git checkout main
git merge --no-ff DFO100US
git tag -a v0.2.0-xxx -m "阶段里程碑说明"
git push origin main --tags

# 3. 安全撤销单次提交（保留历史）或从基线标签新建回滚分支
git revert <commit>
git checkout -b rollback/baseline v0.1.0-us100-baseline
```

---

## 内存注意事项

- PVF 读取采用 `mmap`（避免 390 MB 堆复制），解压块 LRU 上限 64 MB、文本 LRU 上限 16 MB、文件表惰性解析；批量导入工具（如 `equipmentbuild`）使用 `GOGC=10`，导入峰值由 ~2490 MB 降至 ~902 MB。
- `pvfinspect` 默认不写 `matches.json`（需显式加 `-index` 并受 `-max-matches` 限制），避免产生数百 MB 中间文件。
