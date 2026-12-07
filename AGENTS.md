# US100 Workspace Rules

## 每次修复后必须检验并同步发布哈希值

每次修改服务端（`server-us100/`）或客户端桩（`ngs_stub/`）并重新编译后，在结束回复前 **必须** 执行以下步骤并确认全部通过：

1. **服务端二进制哈希同步**：
   - 重新编译 `server-us100/bin/wireprobe-us100.exe` 后，计算其实际 SHA-256。
   - 若 `runtime/server-release/active.json` 存在，同步更新其中的 `sha256`（以及对应的 `revision`），确保与 `server-us100/bin/wireprobe-us100.exe` 完全一致。
2. **客户端桩哈希核验**（涉及 `ngs_stub/` 修改时）：
   - 核验客户端目录 `NGClient64.aes` 与 `ngs_stub/NGClient64.aes` 的 SHA-256 一致。
3. **启动器预检必过**：
   - 运行 `tools/us100_preflight.py` 的 `build_server()` 与 `report()`，确认输出 `server binary matches pinned release` 且 `0 failure(s)` 后，才可将修复结果交付给用户。
