# App 代码拉取

## 2026-12-07 · 修复 linked worktree 拉取误判
- 在 cmd/git_worktree.go 统一打开仓库，当前检出提供 HEAD 和索引，共享目录提供引用和对象。
- pull、clone 和 deploy 复用该入口。普通及 Codex worktree 保留原有脏树保护，无法解释的工作区 Git 配置明确报错。
- cmd/linked_worktree_test.go 用隔离仓库实测快进、真实改动、分叉后 make/main 的提交，以及另一工作区不变。
- 本机安装 0.5.22+local.worktree.e7a3e1ff，同一干净 worktree 上对照旧版误报、新版从隔离远端拉取成功。

## 2026-12-07
- 公开 app clone 和 app pull，并说明 Make 凭证、工作区与分叉处理。
- 涉及 cmd/clone.go、cmd/pull.go 及对应测试。
- 现有拉取和快进语义保持不变。
