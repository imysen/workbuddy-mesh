# 参与 WorkBuddy Mesh

从 GitHub 的 `main` 创建分支并提交 PR。请写明要解决的问题、复现方式、验证结果，以及对中控与 Worker 兼容性的影响。界面截图请使用 `scripts/mock-center.mjs` 的模拟环境。

开发环境见 [README](README.md#本地开发windows-powershell)。按改动范围执行：

```sh
go test ./...
pnpm --dir web install --frozen-lockfile
pnpm --dir web test
pnpm --dir web build
python -B scripts/test-cnb-release.py
```

**维护者**：CNB 为唯一写入源。审核后将 PR 的改动通过 `git cherry-pick` 或 `git am` 应用到 CNB `main`，保留作者信息；不要将 GitHub 镜像历史直接合并进 CNB。回同步后关联并关闭 PR。两个平台对应提交的文件树一致，但早期历史脱敏后提交 ID 不同。同步机制与故障恢复见[镜像说明](docs/github-mirror.md)。

贡献应可按项目的 MIT 许可证分发。引入第三方代码时保留原始许可与出处。请勿提交账号、密钥、登录链接、带参数的安装命令或真实请求内容。
