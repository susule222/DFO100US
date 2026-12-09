# 美服 100 级服务端（DFO100US）搭建与开发项目

将美服 DFO 客户端 `D:\DNF\client\100US\DFO`（`v2.24.0.124`，2023-02-27，Lv100 内容）接入本地/局域网自研 Go 服务端 `wireprobe-us100` 的完整工程，包含 Go 主服务端、PySide6 桌面登录器与 GM 管理终端（`100US登录器.exe` / `tools/atelier/`）、离线客户端补丁（`ngs_stub`）、PVF 合并与中文本地化工具链及一键启动脚本。

> 开发与协议文档索引：[架构说明](server-us100/docs/architecture.md) · [重建记录](server-us100/docs/REBUILD-100US.md) · [PVF 本地化说明](server-us100/docs/US100-PVF-LOCALIZATION.md) · [客户端分析](server-us100/docs/CLIENT-US100-ANALYSIS.md) · [登录器使用与维护说明](tools/atelier/使用说明.md) · [DNF100 客户端结构](DNF100客户端结构.md)

---

## 当前开发进度（2026-12-09 更新）

### 1. 基础接入、核心网络栈、账号认证与存储
- [x] **核心网络栈重构（`internal/network` / `internal/game/dnfpb`）**：全面迁移至 US100 `v2.24.0.124` 原生动态握手管线，支持每会话独立 CSPRNG 1024 字节密钥表（`-dynamic-keys=true`）、无静态 `.bin` 依赖的 `CMD 1554` / `CMD 1` 动态应答、`OutboundFilter` 统一出站拦截、`nudp` 房间隔离中继与 `webauth` HTTP/RSA 服务（同时保持 `-fixture` / `-responses` 向后兼容）。
- [x] **客户端离线补丁与公网隔离（`ngs_stub` / `us100_net_isolate.py`）**：6 个序号导出桩（`1=0, 5=1`）、`en-US` locale 补丁、`MessageBox` 抑制、NGS 初始化跳过（`0x4EC40B7 je→jmp`）、`WndProc` 窗口保护、选频道去黑屏优化，以及默认启用的 `net_isolate=1` 公网隔离（拦截客户端回连公网与自动更新）。
- [x] **局域网绑定与插件系统（`sdk/plugin/` / `internal/pluginhost/`）**：支持 `0.0.0.0` / 局域网绑定与按客户端地址动态通告频道 IP；支持客户端/服务端外置 DLL 插件加载与收发包钩子。
- [x] **账号认证与单文件存储（`db100`）**：项目内单文件数据库 `server-us100/runtime/us100.db`（无外部数据库守护进程）；登录器内置账号注册、PBKDF2 校验、建库门禁、旧档迁移与一键删库重置。
- [x] **一键启动、PVF 目录校验与预检**：`100US登录器.exe` / `一键启动开发环境.cmd` + `tools/us100_preflight.py` + `tools/atelier_runtime.py` 全量目录/Mod 事务完整性预检 + 内置 `tools/go` 自动增量编译 + 发布哈希锁校验（`AGENTS.md`）。

### 2. 选角、城镇、养成、冒险团、任务与副本
- [x] **选角、转职、觉醒与副职业**：角色选择列表（`NOTI 2 mode 2`）分离编码职业/转职/觉醒并完整展示已穿戴装扮、克隆装扮与武器外观；支持原生 US100 转职与技能自动刷新（含剑影等转职被动）、副职业灵魂提取（`ExpertJob`）、赛丽亚旅馆传送门（`CMD 36 flag 5`）与底部出口（`CMD 1418`），以及 `CMD 1424` / `NOTI 1362` 技能指引持久化与同步。
- [x] **背包、仓库、称号簿与养成（徽章/附魔/勋章/名望/魔封）**：
  - 普通/装扮背包一键整理（`CMD 20` 静默刷新）、整理锁（`CMD 705/706`）、安全锁（`CMD 267-270`）、`Safe II` 24 格自动初始化、`999,999` 材料堆叠、`CMD 1538` 账号级传说灵魂扣除、`CMD 410` 升级券及 `CMD 95` 邮箱交互
  - 复活币（模板 1）自动路由至 Space 0 Slot 1、冒险宝石与门票专属路由 `Space 0x2a`、分解小晶块与灵魂精准路由（363..374），以及死链开孔器自动迁移（`50002361`）
  - **称号簿（Title Book）**：支持称号簿系统切换/装备与任务完成状态同步；**装扮徽章与附魔勋章**：`CMD 206` 装扮开孔 / `CMD 201` 徽章镶嵌、30 字节徽章尾段、PVF 默认孔位回填及玲珑/蓝色攻击徽章（`490706338..490706386`）补全；`CMD 272` 装备/宠物宝珠附魔、`CMD 823` 公会勋章 4 守护珠及仓库属性完整持久化
  - 装备魔法封印解封（`CMD 393` + PVF 随机词条）、装备名望系统（对齐 `CNFameSystem` 与全量 US100 PVF 名望公式）、NPC 商店单件/批量出售与回购（含零价可售装备双端回退售价，`CMD 22/309/310`）
- [x] **宠物与冒险团 / 阿拉德冒险（Explorer Club）**：
  - 城镇与副本宠物展示（`NOTI 2 mode 0`）及地城消耗疲劳持久化宠物成长经验/等级（`creature_growth`）
  - 完整实现冒险团 8 大模块与阿拉德冒险（`NOTI 1331/1878-1884/1888-1889/1969-1970/2175`）：角色收集与成就、成长胶囊、冒险团商店、讨伐战、限定副本、加百利商店、佣兵召唤/升级/升星、队伍预设、自动组队与战力同步
- [x] **任务链与副本循环**：打通 Lv.1–100 主线/支线/日常/重复任务链（含触发区域、阶段 NPC、怪物任务道具直入任务栏、无 Boss/剧情/APC/AI 角色 Boss 房 `NOTI 29 Rank 5..8` 通关）；导入剧情 7144 并新增 PVF 懒加载副本回退解析器（`pvfDungeonResolver`，含结算“再次挑战”覆盖表传递与失败隔离）；支持疲劳加速（`CMD 554` FP Express）、遗忘之地（4000）与每日次数同步（`NOTI 537`）、`CMD 27` 符文/护石随机盒、Boss/领主击杀经验（`NOTI 35` 净化与付费金牌 `ACK 71` 快照）、深渊/普通掉落与篝火余烬事件物体（`NOTI 28`）、希洛克困难通关竞拍交接持久化（`sirocco_hard_clear`）。

### 3. 商城、AI 拍卖行、活动体系、Mod 工坊与中文本地化
- [x] **点券/积分商城、礼盒与 AI 拍卖行**：恢复 CERA 商城结账与 33 格购物车、接入全量 **41,394 个** US100 PVF 礼盒目录、全量积分商城道具、活动标签道具（`CMD 338/272/874/507/549`）、DANJI & Neo 自选盒、商城活动礼盒原子结算（`cera_event_shop`）及 Neo 契约/租赁武器；实现拍卖行查询应答（`CMD 3019..3301`）、进城镇 `NOTI 183` 静默开市，以及全装备属性保真 AI 拍卖行与城镇材料拍卖行。
- [x] **活动中心与历史活动预览管线**：支持倍率/深渊/每日每周挑战/积分兑换/每日冒险计划（Event 392）与游戏内日历/HUD 同步；修复并汉化 11 项扩展活动（含 Event 511/617/620、Arad Pass 选角与 GM 全账号广播同步、47 字节 `ACK 681` 防溢出）、聊天公告防孤立标点换行与刷屏去重，以及万圣节/时空裂缝/罗特斯/智慧引导/像素勇士/夏日签到/欢迎挖矿等管线。
- [x] **全量中文本地化与 Mod 工坊**：活动 UI、世界地图/小地图/副本选择界面 NPK 原地无红叉中文化，`Script.pvf` 187 条递归活动道具名称/说明补全；登录器（`tools/atelier/`）支持试衣间/鉴权 UI 优化、事务化 PVF 合并回滚、目录一致性校验与游戏字体重应用/恢复。

### 4. 待完善事项
- [ ] 高阶团本（超时空漩涡/普雷/希洛克/奥兹玛）运行时阶段状态机、团本实时竞拍与特殊房间（如 `BOSS_TOWER`）机制补全（参考 [next39-dungeon-packets.md](server-us100/docs/protocol/next39-dungeon-packets.md)；常规/Layered 叠加地图与 AI 角色 Boss 房已修复）
- [ ] 拍卖行价格历史、竞价与非白名单装备自主寄售完善（全装备属性保真 AI 拍卖行、固定价城镇材料拍卖行与历史活动统一邮箱已接入常规回环启动）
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
