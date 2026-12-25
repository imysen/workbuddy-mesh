# CNB → GitHub 源码镜像

维护者只向 CNB 的 `main` 和组合标签推送。构建、正式安装包、镜像与 CDN 只由 CNB 发布。GitHub 的 **Actions → Sync from CNB → Run workflow** 可随时补同步；定时任务每 15 分钟检查，实际启动受 GitHub 排队影响。工作流只使用当次运行的 `github.token` 写入本仓库，匿名读取 CNB，不需要个人访问令牌或生产密钥。GitHub 发生故障不会阻塞 CNB。

- 全量读取 `main` 的可达提交，不镜像临时分支和 RC 标签。替换四个早期文件对象中的站点 URL，保留原作者、时间、提交说明与父子关系。提交 SHA 会不同，原提交签名不继承；当前主线、正式版本的文件树应相等。
- 只根据成功发布后回写 `latest.json` 的提交创建正式标签。核对组合版本以及 CNB 标签所指的源码提交，不把回写清单的提交误当成发版源码。历史 v1.0.4 仅对已审核的手工回写提交提供兼容。
- 使用原子、非强制推送。发现 GitHub 分叉或已有标签不匹配立即停止，人工核对差异，禁止覆盖。网络错误最多重试三次。缺失的 GitHub Release 根据发版范围内的提交说明补齐，附上对应 CNB 下载链接，不复制二进制。不会覆盖人工维护过的版本说明。
- GitHub Actions 的默认令牌无法修改工作流文件。若修改 `.github/workflows/`，维护者需审核后用有工作流写入权限的专用身份从下方预览仓库执行快进推送。若长期无活动导致定时任务停用，在 Actions 页重新启用后手动运行一次。

### 本地核验

在已拉取 CNB 主线和正式标签的工作目录中运行，输出到一个不存在的新目录：

```sh
python -B scripts/github-mirror.py --preview ../mesh-public.git
git --git-dir=../mesh-public.git rev-parse 'main^{tree}'
git rev-parse 'main^{tree}'
```

最后两行的树 ID 必须一致。首次发布或手动维护工作流时，检查目标仓库、敏感信息扫描结果和已有分支，使用预览仓库的 `main` 与正式标签，不要直接推送 CNB 原始历史。
