# 发布与验收

本文描述 TapeHub 当前的发布流程。运行配置见 [operations.md](operations.md)，真实 Provider 探针的执行纪律见 [probes 运行手册](../../probes/docs/runbook.md)。

## 发布物与版本

一次发布包含同一 Git 提交构建的四个 `linux/amd64` 镜像，名称依次为 `tapehub`、`tapehub-akshare-adapter`、`tapehub-baostock-adapter` 和 `tapehub-tqsdk-adapter`。四个镜像同时发布到 `ghcr.io/justyycrazy/<镜像名>` 与 `docker.io/justyycrazy/<镜像名>`。

当前只提供 `linux/amd64`，原因不是尚未配置交叉编译：TqSdk 的 SM 国密服务依赖上游原生可执行文件，`tqsdk-sm` 当前没有 Linux ARM64 制品；名称服务下发 `sm*` 地址后必须执行与目标架构匹配的组件。只有获得对应架构的上游制品并完成真实 TqSdk 验收后才能增加平台，不能把其他架构上仅仅构建成功当作可运行证据。

四个镜像共享同一个不可变版本标签。Git tag 使用 `v<SemVer>`；OCI 标签去掉 `v`，并把 SemVer 构建元数据的分隔符 `+` 转为 `_`。下划线不属于合法 SemVer 字符，因此该映射不会与预发布标识符中的点混淆。例如 Git tag `v0.2.0-rc.1+build.2` 对应镜像标签 `0.2.0-rc.1_build.2`，镜像 OCI version 标签和 `/health` 仍报告原始 SemVer。

GHCR 是已验收镜像的源仓库。工作流在任何镜像写入前预检全部双仓库标签：Docker Hub 已有标签而 GHCR 同名标签不存在，或者两边已有 digest 不同，都会直接失败。预检通过后，工作流用 `docker buildx imagetools create --prefer-index=false` 按 GHCR 的顶层 OCI digest 复制到 Docker Hub，并复核目标 digest；全新 runner 还会从两个仓库按标签和 digest 拉取，比较实际 `linux/amd64` 镜像的 image ID。两个仓库的同版本标签因此必须指向相同制品，已有 Docker Hub 标签 digest 不匹配时发布失败，不得覆盖。

工作流不移动 Docker `latest` 或大版本标签。部署应固定精确版本；网关与 adapter 不承诺新旧版本混用，升级和回滚都以整套镜像为单位。

每个镜像包含项目许可证、可提取的第三方许可证/notice 和 OCI source/revision/version/licenses 标签。Release 附带正式 Compose、配置模板、四个 SPDX SBOM、三个 adapter 的原始许可证报告、缺失项审核摘要、镜像 digest 清单和 SHA-256 校验文件；`image-digests.txt` 为四个镜像分别记录 GHCR 与 Docker Hub 引用，共八行，同一镜像的两行具有相同 digest。镜像另有 GitHub 构建来源证明。

发布审批必须审核 SBOM 与镜像内 `/licenses/` 的收集结果。`images` 阶段会将三个 adapter 的原始报告和 `license-review.json` 缺失项摘要写入预审批工件 `release-source-assets`，审批人应在批准前下载核对。Python 依赖的 `/licenses/python/report.json` 若缺少许可证表达式、许可证文本和已收集文件，或者 Go/操作系统组件无法自动确认 notice，维护者必须查阅对应上游并补齐；SBOM 中存在许可证字段不等于其要求的全文已经随制品分发。摘要把缺少许可证元数据或文本的第三方包分为待审和已登记接受两类，工作区自有包单独列出，其许可证随镜像内的项目许可证分发。

知情接受的包登记在 `adapters/licenses/exceptions.json`。每条必须限定到具体包版本和可豁免的缺失类型、写明理由并设置到期日；到期日当天起自动回到待审，缺失类型超出登记范围的问题同样待审。已登记但不再命中的条目会在摘要的 `unused_exceptions` 中列出，应及时删除。

摘要存在待审项时 `tools/licensereview.py` 写出摘要后以非零状态结束：`images` job 在进入审批前失败，`publish` job 在推送任何镜像前失败，所以 `review_required` 为 true 的摘要不会进入审批，也不会对应到已发布的制品。审批前必须补齐对应的许可证文本，或者按上述规则登记限期接受的例外。登记不等于取得许可证；缺少许可证信息的包仍须向上游索取条款，并在到期前完成复核。

## 分支与依赖更新

`main` 是默认分支，只接收 `release/*` 与 `hotfix/*` 发布 PR；每次 squash merge 对应一个唯一版本。`next` 是下一次发布的集成分支，不直接打 tag，也不作为正式发布来源。两个分支都要求 PR 和完整 CI，禁止直接推送、force push 和删除。

功能分支从最新 `next` 创建，PR 也以 `next` 为目标，用 squash 合并，合并后删除。正常发布从 `next` 创建 `release/v<SemVer>`；紧急修复从最新 `main` 创建 `hotfix/v<SemVer>`。发布分支通过验收后 squash 到 `main`，tag 必须指向合并后的 `main` HEAD，不得指向 `next` 或功能分支。

每次发布或 hotfix 后，将 `main` 回合 `next`：从 `next` 创建 `sync/*` 分支，在其中合并 `main` 并提 PR 到 `next`，用 merge commit 合并。回合不能使用 squash、rebase 或强制重置，否则 `main` 的发布提交不会成为 `next` 的祖先，后续发布会重复出现历史差异。回合完成前不得从 `next` 创建下一次发布分支。

Dependabot 配置保存在默认分支 `main`，所有每周版本更新以 `next` 为检查与 PR 目标。依赖 PR 通过 CI 后由维护者合并，不自动合并，也不直接合入 `main`。

[GitHub 的 Dependabot 安全更新](https://docs.github.com/en/code-security/tutorials/secure-your-dependencies/customizing-dependabot-prs#targeting-pull-requests-against-a-non-default-branch)只会自动向默认分支提 PR，且设置非默认 `target-branch` 后，该生态的分组、标签等定制只作用于版本更新。可等待正常发布的安全 PR 由维护者将 base 改为 `next`，按需 rebase，通过 CI 后合并；必须立即发布的安全修复则从 `main` 创建 `hotfix/*`，带入等价修复与新补丁版本，发布后关闭并关联原安全 PR。机器人分支不得作为普通提交直接合入 `main`。

## 准备发布候选

1. 正常发布从 `next` 创建 `release/v<SemVer>`，紧急修复从 `main` 创建 `hotfix/v<SemVer>`。在发布分支使用统一入口，不逐文件修改版本：

   ```bash
   just release-version 0.1.0-rc.1
   just check
   ```

   该入口会更新版本文件、镜像默认标签、配置模板、Python 包、adapter/probes 运行时版本，并刷新派生锁文件、夹具、公开示例和文档。

2. 审查并提交版本修改，让远端 CI 验证待发布的精确提交。除了各组件检查、race 和生成物检查，CI 还执行工作流静态检查、依赖漏洞扫描、四个开发镜像的漏洞扫描和完整栈冒烟。

3. 如开发阶段需要核实具体上游行为，可按 [probes 运行手册](../../probes/docs/runbook.md) 选择执行真实 Provider 探针。该步骤用于开发辅助与环境排查，不是合并发布候选或创建 tag 的前置条件。真实运行会消耗上游配额，由维护者逐家显式执行，不在普通 CI 中注入真实上游凭据。

   探针结果只是时点观察，不作为批准或否决发布的依据。实际执行项、失败项和带原因跳过项必须如实记录，不得写成通过。能力目录 ready/verified 只证明 adapter 进程、注册和契约状态，不替代真实数据链路观察。若需专项确认 TqSdk 的 SM 国密连接，还应覆盖名称服务可能下发 `smf`/`smi`/`sms` 地址的路径；完整栈冒烟不构造真实 `TqApi`，不能作为该路径的证据。

4. 在合并发布候选前执行只读复核：

   ```bash
   just release-check 0.1.0-rc.1 v0.1.0-rc.1
   just gen-check
   ```

   `release-check` 不得回写。版本、Git tag 或任一派生声明不一致时必须先修正，不能直接打 tag。

## Dry-run

在 GitHub Actions 手动运行 `release` 工作流。手动触发始终从当前 `version.txt` 推导预期 tag，只执行版本校验、测试、漏洞扫描、四个镜像构建、SBOM 生成和完整栈冒烟，不登录 GHCR 或 Docker Hub、不推送镜像、不创建 Release。

Dry-run 用于验收发布基础设施，不替代开发期的真实上游行为排查，也不证明 GHCR/Docker Hub 的写入权限、包可见性或双仓库发布后拉取路径已经通过。

## 正式发布

发布前由仓库维护者确认：

- GHCR 和 Docker Hub 的四个包可见性符合分发目标；私有包需要部署方配置拉取凭据。
- 仓库级 Actions Secrets 已配置 `DOCKERHUB_USERNAME` 与 `DOCKERHUB_TOKEN`；token 具有目标仓库的 Read & Write 权限，供 `publish` 推送和 `verify-published` 复核拉取。
- 发布 PR 来自 `release/*` 或 `hotfix/*`，目标为 `main`，且必需检查与发布审核均已通过。
- 待发布 tag 指向发布 PR squash merge 后的 `main` HEAD，该提交已经通过 CI。
- GitHub `release` Environment 已配置 required reviewers，审批人能够核对 SBOM、许可证审核材料和其他发布证据。
- 已存在的同版本制品只能复用，不得覆盖；GHCR 远程镜像的 OCI version、revision 和 source 必须与本次发布一致，且本地构建与远程镜像的 image ID 必须相同；Docker Hub 标签的顶层 OCI digest 必须与对应 GHCR 制品一致。

发布 PR squash merge 到 `main` 后，在最新 `main` HEAD 创建并推送 tag，例如：

```bash
git switch main
git pull --ff-only origin main
git tag v0.1.0-rc.1
git push origin v0.1.0-rc.1
```

普通 CI 只响应分支 push、pull request 和手动触发；tag push 只进入 Release，避免同一次发布重复触发两套工作流。

tag 触发的工作流按以下顺序执行：

1. 重新执行版本校验、全部质量门禁、race、最低依赖测试、无文档测试、workflow 静态检查和仓库漏洞扫描。
2. 构建四个带版本与提交标签的镜像，扫描 HIGH/CRITICAL 漏洞，执行完整栈版本、注册、digest 和网关重启冒烟，再生成 SBOM。可修复漏洞必须修复后发布。
   独立例外源位于 `security/trivy/debian.yaml` 和 `security/trivy/tqsdk-sm.yaml`；`just gen` 聚合生成根 `.trivyignore.yaml`，聚合文件不得手改。每项必须通过 `purls` 限定具体包版本，说明调用面并设置 `expired_at`，到期后自动恢复阻断。TqSdk 条目还须通过 `paths` 限定三个 SM 二进制，并明确记录维护者知情接受的可达风险，不得无证据写成不可达。上游重编译请求见 [shinnytech/tqsdk-python#555](https://github.com/shinnytech/tqsdk-python/issues/555)，该链接也会写入每项聚合后的例外说明。不得用全局 `ignore-unfixed` 或关闭扫描替代逐项审查。
3. 在 `release` Environment 获得批准后恢复刚才验收的镜像 tar，先重新生成原始许可证报告和缺失项摘要：摘要存在待审项（例如例外在审批后到期）时直接失败，不推送任何镜像。推送前完成 GHCR 与 Docker Hub 登录，并预检全部双仓库标签对：Docker Hub 已有标签但 GHCR 同名标签不存在，或者两边已有 digest 不同，都在任何镜像写入前失败。预检通过后，GHCR 已有远程镜像除 OCI 身份匹配外，还必须与本次构建具有相同 image ID；内容不同则要求新版本，不得复用。每个 GHCR 镜像推送或复用后，以其顶层 digest 为源，用 `imagetools` 原样复制到 Docker Hub 的同名称、同版本标签；已有目标标签仅在 digest 相同时复用，不同则失败。复制后再次读取 Docker Hub 远程 digest，必须等于 GHCR digest。发布清单同时记录两边引用；随后生成 GHCR 构建来源证明，并按最终实际发布的镜像重新生成 SBOM，保证发布材料始终对应实际发布的镜像。
4. 在全新 runner 中使用同一 Docker Hub 凭据，核对八个引用的远程标签 digest，分别按版本标签和 digest 拉取并比较镜像 ID，同时与同名 GHCR 镜像比较，确认两个仓库的标签与 digest 均指向同一制品；随后只使用正式 Compose 执行 `up --no-build` 和完整栈复验。
5. 双仓库远程制品复验通过后才创建 GitHub Release。SemVer 预发布版本自动标记为 prerelease；发布资产附在 Release 中。

审批和发布日志不得包含真实 API Key、私钥、账户或完整上游响应。Release 发布后由维护者补充发布摘要和已知限制；可选择附上真实上游探针的安全链接作为补充证据，但不是必需材料，不上传含凭据的原始报告。

Release 创建并复核后，删除已合并的发布分支，并按分支规则将 `main` 回合 `next`。`main` 的发布提交不得因后续发布失败而被回滚或重写。

## 失败处理

推送前失败不会产生远程发布物，修复后重新 dry-run 即可。`v*` tag 受规则集保护，禁止删除和更新；修复后 tag 需要改指新的 `main` HEAD 时，先停用该规则集，移动后立即恢复。

镜像开始推送或跨仓库复制后，如果推送、复制、来源证明、双仓库远程复验或 Release 创建失败，只重跑失败的 job（Re-run failed jobs）。重跑沿用本次运行 `images` job 已验收的镜像 tar：GHCR 已有镜像的 image ID 与 tar 中的一致才会复用，Docker Hub 已有标签的 digest 与 GHCR 一致才会复用；只推送或复制缺失的镜像。任一仓库部分成功均可按此恢复，但同版本不同制品不得覆盖。已有 Release 不重建，只上传缺失资产，同名资产不得覆盖。工作流 artifacts 允许同一运行的新 attempt 覆盖，以避免卡在重复上传阶段；重跑须在镜像 tar 的 artifacts 保留期内完成，过期后拿不到已验收的镜像，只能换版本号重新发布。

不要选择全部重跑（Re-run all jobs）：`images` job 会重新构建镜像，只要 image ID 与已推送的不同，复用判定就会拒绝，并要求使用新版本号。

首次向 GHCR 推送全新的包名时，各层上传后 manifest 可能被拒绝并报 `error from registry: denied`，该情况只出现在新包名的第一次推送；包名创建后再次推送即可成功。遇到该错误按上面的方式只重跑失败的 job 并重新审批，不要因此更换版本号，也不要删除已推送的镜像。

已有镜像身份或 Docker Hub digest 不匹配、需要更换镜像内容或修改已有资产时，必须使用新的预发布编号或新的发布版本，并重新执行完整验收。不得删除或覆盖同版本镜像来制造一次“干净通过”。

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
