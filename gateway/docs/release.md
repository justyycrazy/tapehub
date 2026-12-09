# 发布与验收

本文描述 TapeHub 当前的发布流程。运行配置见 [operations.md](operations.md)，真实 Provider 探针的执行纪律见 [probes 运行手册](../../probes/docs/runbook.md)。

## 发布物与版本

一次发布包含同一 Git 提交构建的四个 `linux/amd64` 镜像：

- `ghcr.io/justyycrazy/tapehub`
- `ghcr.io/justyycrazy/tapehub-akshare-adapter`
- `ghcr.io/justyycrazy/tapehub-baostock-adapter`
- `ghcr.io/justyycrazy/tapehub-tqsdk-adapter`

四个镜像共享同一个不可变版本标签。Git tag 使用 `v<SemVer>`；OCI 标签去掉 `v`，并把 SemVer 构建元数据的分隔符 `+` 转为 `.`。例如 Git tag `v0.2.0-rc.1+build.2` 对应镜像标签 `0.2.0-rc.1.build.2`，镜像 OCI version 标签和 `/health` 仍报告原始 SemVer。

工作流不移动 Docker `latest` 或大版本标签。部署应固定精确版本；网关与 adapter 不承诺新旧版本混用，升级和回滚都以整套镜像为单位。

每个镜像包含项目许可证、可提取的第三方许可证/notice 和 OCI source/revision/version/licenses 标签。Release 附带正式 Compose、配置模板、四个 SPDX SBOM、镜像 digest 清单和 SHA-256 校验文件；镜像另有 GitHub 构建来源证明。

发布审批必须审核 SBOM 与镜像内 `/licenses/` 的收集结果。Python 依赖的 `/licenses/python/report.json` 若缺少许可证表达式、许可证文本和已收集文件，或者 Go/操作系统组件无法自动确认 notice，维护者必须查阅对应上游并补齐；SBOM 中存在许可证字段不等于其要求的全文已经随制品分发。

## 准备发布候选

1. 在版本修改分支使用统一入口，不逐文件修改版本：

   ```bash
   just release-version 0.1.0-rc.1
   just check
   ```

   该入口会更新版本文件、镜像默认标签、配置模板、Python 包、adapter/probes 运行时版本，并刷新派生锁文件、夹具、公开示例和文档。

2. 审查并提交版本修改，让远端 CI 验证待发布的精确提交。除了各组件检查、race 和生成物检查，CI 还执行工作流静态检查、依赖漏洞扫描、四个开发镜像的漏洞扫描和完整栈冒烟。

3. 按 [probes 运行手册](../../probes/docs/runbook.md) 对发布候选执行真实 Provider 验收。真实运行会消耗上游配额，由维护者逐家显式执行，不在普通 CI 中注入真实上游凭据。

   验收记录必须对应待发布版本，并保留实际执行项、失败项和带原因跳过项。`suspect` 需要人工判读；失败、未执行或跳过不得写成通过。能力目录 ready/verified 只证明 adapter 进程、注册和契约状态，不替代真实数据链路验收。

4. 在合并发布候选前执行只读复核：

   ```bash
   just release-check 0.1.0-rc.1 v0.1.0-rc.1
   just gen-check
   ```

   `release-check` 不得回写。版本、Git tag 或任一派生声明不一致时必须先修正，不能直接打 tag。

## Dry-run

在 GitHub Actions 手动运行 `release` 工作流。手动触发始终从当前 `version.txt` 推导预期 tag，只执行版本校验、测试、漏洞扫描、四个镜像构建、SBOM 生成和完整栈冒烟，不登录 GHCR、不推送镜像、不创建 Release。

Dry-run 用于验收发布基础设施，不会替代真实 Provider 探针，也不证明 GHCR 的写入权限、包可见性或发布后拉取路径已经通过。

## 正式发布

发布前由仓库维护者确认：

- 四个 GHCR 包的可见性符合分发目标；私有包需要部署方配置拉取凭据。
- 待发布 tag 指向已经通过 CI 和真实上游验收的提交。
- GitHub `release` Environment 已配置 required reviewers，审批人能够核对真实上游验收记录。
- 同版本镜像和 GitHub Release 均不存在；发布流程拒绝覆盖已有版本标签。

创建并推送 tag，例如：

```bash
git tag v0.1.0-rc.1
git push origin v0.1.0-rc.1
```

tag 触发的工作流按以下顺序执行：

1. 重新执行版本校验、全部质量门禁、race、最低依赖测试、无文档测试、workflow 静态检查和仓库漏洞扫描。
2. 构建四个带版本与提交标签的镜像，扫描 HIGH/CRITICAL 漏洞，执行完整栈版本、注册、digest 和网关重启冒烟，再生成 SBOM。可修复漏洞必须修复后发布；根 `.trivyignore.yaml` 只用于经人工复核且尚无上游修复的限时例外，每项必须说明调用面和 `expired_at`，到期后自动恢复阻断。不得用全局 `ignore-unfixed` 或关闭扫描替代逐项审查。
3. 在 `release` Environment 获得批准后恢复刚才验收的镜像 tar，拒绝覆盖已有发布，并推送同一批镜像及构建来源证明。
4. 在全新 runner 中按版本标签拉取，再按 digest 拉取并比较镜像 ID，确认标签与 digest 指向同一制品；随后只使用正式 Compose 执行 `up --no-build` 和完整栈复验。
5. 远程制品复验通过后才创建 GitHub Release。SemVer 预发布版本自动标记为 prerelease；发布资产附在 Release 中。

审批和发布日志不得包含真实 API Key、私钥、账户或完整上游响应。Release 发布后由维护者补充发布摘要、已知限制以及真实上游验收证据的安全链接，不上传含凭据的原始报告。

## 失败处理

推送前失败不会产生远程发布物，修复后重新 dry-run 即可。

镜像开始推送后，如果 attestation、远程复验或 Release 创建失败，工作流必须保持失败状态。不得删除或覆盖同版本镜像来制造一次“干净通过”。核对已经推送的镜像 digest 和实际状态；需要更换制品时使用新的预发布编号或新的发布版本，并重新执行完整验收。

已创建 Release 后的文档修订不得改变既有镜像标签的含义。代码或镜像内容变化必须对应新版本。

## 升级与回滚

升级前修改 `.env` 中唯一的 `TAPEHUB_IMAGE_TAG`，四个服务不得分别指定不同版本。执行：

```bash
docker compose pull
docker compose up --no-build -d
docker compose ps
```

复核网关 `/health`、三个 adapter `/health` 和公共能力目录。使用 adapter 时，三家 Provider 必须重新达到 ready/verified；四容器版本必须与目标发布版本一致。

回滚时将 `TAPEHUB_IMAGE_TAG` 改回上一套已验收版本，再执行同一组拉取和启动命令。不能只回滚网关或某一个 adapter；回滚后重复版本与 ready/verified 检查。TapeHub 没有数据库迁移，但上游能力、路由和标的规则仍可能随版本变化，回滚目标必须是此前验收过的完整发布。
