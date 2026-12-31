# 已迁移至部署清单

`.deployignore` / `.deploykeep` 已整合进统一部署清单 `deploy.json`。

请阅读 **[DEPLOY_MANIFEST_GUIDE.md](DEPLOY_MANIFEST_GUIDE.md)**（面向 AI Agent 的编写指南）。

旧文件仍兼容：`.deployignore` 与 `deploy.json` 的 `ignore` 合并生效，`.deploykeep` 与 `keep` 合并生效；命令行参数优先级最高。
