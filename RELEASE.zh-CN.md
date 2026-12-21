# 发布流程说明（照着跑即可）

本仓库的发布完全由 GitHub Actions 自动完成：**推一个 `v*` 格式的 tag 就会自动跑测试、交叉编译、创建 Release 并上传产物**。
工作流文件：`.github/workflows/release.yml`，无需配置任何 Secret（使用内置 `GITHUB_TOKEN`，权限 `contents: write`）。

## 一、发布前检查（人工）

1. **确认代码就绪**：`go/` 目录下测试全部通过：
   ```bash
   cd go && go test ./...
   ```
2. **更新 CHANGELOG.md**：在顶部按现有格式加一段 `## [X.Y.Z] — 日期`，说明新增/修复/安全改动。
3. **提交并推送主线**：
   ```bash
   git add -A
   git commit -m "release: prepare vX.Y.Z"
   git push origin main   # 或当前主分支
   ```

> 注意：二进制内的版本号来自 **tag 名**（`github.ref_name`），通过 ldflags 注入 `internal/version.Version`，同时会写进 User-Agent。所以**版本号只认 tag，不用改代码里的任何东西**。

## 二、打 tag 并触发发布（核心动作）

```bash
# 1. 打 tag（带注释的 tag，推荐）
git tag -a v0.1.1 -m "Release v0.1.1"

# 2. 只推这个 tag —— 推送即触发发布
git push origin v0.1.1
```

本仓库 remote 走 SSH-over-443（`ssh://git@ssh.github.com:443/charlesqing/openobserve-mcp-server.git`），如果直连 22 端口不通，直接用现有 remote 即可，不要再换 HTTPS（本机 HTTPS 到 GitHub 不可信）。

## 三、工作流自动做什么（了解即可）

触发条件：`push` 到 `v*` tag。运行环境 `ubuntu-latest`，Go 1.26（按 `go/go.sum` 做缓存）。

| 步骤 | 内容 |
|---|---|
| 1. Run tests | `go/go.sum` 依赖下跑 `go test ./...`，**失败则整个发布中止** |
| 2. Cross-compile | `CGO_ENABLED=0` + `-trimpath -ldflags "-s -w -X ...version.Version=<tag>"`，产出 3 个包 |
| 3. Create Release | `softprops/action-gh-release@v2`，自动生成 Release Notes，上传产物 |

产出的 5 个产物（版本号取 tag，去掉 `v` 前缀）：

| 文件 | 平台 | 打包格式 |
|---|---|---|
| `openobserve-mcp-server_X.Y.Z_linux-amd64.tar.gz` | Linux x86_64 | tar.gz，内含二进制 + `.env.example` + systemd 示例 unit |
| `openobserve-mcp-server_X.Y.Z_linux-arm64.tar.gz` | Linux ARM64 | tar.gz，内容同上 |
| `openobserve-mcp-server_X.Y.Z_darwin-amd64.tar.gz` | macOS（Intel） | tar.gz，内容同上 |
| `openobserve-mcp-server_X.Y.Z_darwin-arm64.tar.gz` | macOS（Apple Silicon） | tar.gz，内容同上 |
| `openobserve-mcp-server_X.Y.Z_windows-amd64.zip` | Windows x86_64 | zip，内含 exe + `.env.example` + systemd 示例 unit |

## 四、发布后验证

1. 打开 https://github.com/charlesqing/openobserve-mcp-server/actions 看 Release 工作流是否全绿。
2. 打开 Releases 页面确认：
   - Release 挂在对应 tag 上，Notes 已自动生成；
   - 3 个产物文件齐全、大小正常（几百 KB ~ 几 MB 量级）。
3. 下载一个产物抽查，跑 `./openobserve-mcp-server --version` 确认版本号等于 tag。

## 五、出问题怎么办

- **测试失败**：修好代码后，删掉旧 tag 重来（tag 名没被 Release 占用时可以复用）：
  ```bash
  git tag -d v0.1.1
  git push origin :refs/tags/v0.1.1   # 删远端 tag
  # 若 GitHub 已生成过 Release/产物，先在 Releases 页面手动删除该 Release
  # 然后重新打 tag、push，工作流会重新触发
  ```
- **只想重跑**：Actions 页面进入失败的 run，点 **Re-run failed jobs**（代码没变、只是网络抖动时用）。
- **改了 release.yml 或 Go 版本**：同样通过删 tag 重推来验证，或先在一个临时 tag（如 `v0.0.0-test`）上试跑，确认后再删掉测试 tag 和对应 Release。

## 六、一页速查

```bash
cd go && go test ./...          # 1. 测试
# 2. 更新 CHANGELOG.md 并提交推送
git tag -a vX.Y.Z -m "Release vX.Y.Z"   # 3. 打 tag
git push origin vX.Y.Z          # 4. 推 tag = 触发自动发布
# 5. 去 Actions / Releases 页面验证 3 个产物
```
