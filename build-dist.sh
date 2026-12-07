#!/usr/bin/env bash
# SSO 中台 dist 打包脚本
#
# 策略：
#   1. dist/<模块>/ 下只放两样东西：sso-middleware 二进制 + sso-middleware.sha256
#   2. 每次打包先清空该模块旧产物，不残留
#   3. 默认增量：对比 dist/.baseline 记录的 git commit，只打「基线→现在」代码有改动的模块；
#      无基线时打全部。基线在打包成功后更新为当前 HEAD。
#   4. 手动指定模块则只打指定模块；--all 强制全打
#
# 用法：
#   ./build-dist.sh              # 增量（默认）
#   ./build-dist.sh --all        # 全部模块
#   ./build-dist.sh saml         # 只打 saml（realm/oauth/saml/saml_v6 或全名）
#   ./build-dist.sh oauth saml   # 打多个

set -euo pipefail
cd "$(dirname "$0")"

MODULES=(sso-middleware-realm sso-middleware-oauth sso-middleware-saml sso-middleware-saml_v6)
DIST=dist
BASELINE_FILE="$DIST/.baseline"
ALL=0
WANT=()

for arg in "$@"; do
  case "$arg" in
    --all) ALL=1 ;;
    -h|--help) sed -n '2,14p' "$0"; exit 0 ;;
    realm|oauth|saml|saml_v6) WANT+=("sso-middleware-$arg") ;;
    sso-middleware-*) WANT+=("$arg") ;;
    *) echo "未知参数: $arg" >&2; exit 1 ;;
  esac
done

# shasum 工具：macOS 用 shasum，Linux 用 sha256sum
if command -v shasum >/dev/null 2>&1; then
  sha256() { shasum -a 256 "$1" | awk '{print $1}'; }
elif command -v sha256sum >/dev/null 2>&1; then
  sha256() { sha256sum "$1" | awk '{print $1}'; }
else
  echo "错误：找不到 shasum 或 sha256sum" >&2; exit 1
fi

# 判断某模块自基线以来是否有代码改动（含未提交改动）
changed_since_baseline() {
  local mod="$1" baseline
  if [[ ! -f "$BASELINE_FILE" ]]; then
    return 0  # 无基线 → 视为改动
  fi
  baseline="$(cat "$BASELINE_FILE")"
  [[ -n "$baseline" ]] || return 0
  # 已提交改动 + 工作区未提交改动
  if [[ -n "$(git diff --name-only "$baseline" HEAD -- "$mod/sso-middleware/" 2>/dev/null)" ]]; then
    return 0
  fi
  if [[ -n "$(git diff --name-only -- "$mod/sso-middleware/" 2>/dev/null)" ]]; then
    return 0
  fi
  return 1
}

# 选定要打的模块
TARGETS=()
if (( ${#WANT[@]} > 0 )); then
  TARGETS=("${WANT[@]}")
elif (( ALL == 1 )); then
  TARGETS=("${MODULES[@]}")
else
  for m in "${MODULES[@]}"; do
    if changed_since_baseline "$m"; then
      TARGETS+=("$m")
    fi
  done
fi

if (( ${#TARGETS[@]} == 0 )); then
  echo "自上次打包（$(cat "$BASELINE_FILE")）以来无模块改动，跳过。"
  echo "需要强制全打请用 --all。"
  exit 0
fi

echo "本次打包模块: ${TARGETS[*]}"
mkdir -p "$DIST"

for mod in "${TARGETS[@]}"; do
  src="$mod/sso-middleware"
  if [[ ! -f "$src/go.mod" ]]; then
    echo "错误：$src 不存在或无 go.mod" >&2; exit 1
  fi
  outdir="$DIST/$mod"
  echo "--- 打包 $mod ---"

  # 先做单测，失败则不产出
  (cd "$src" && go test ./...)

  # 清理该模块旧产物
  rm -rf "$outdir"
  mkdir -p "$outdir"

  # 交叉编译静态二进制；把 git commit 注入 main.BuildCommit，便于现场确认版本
  COMMIT="$(git rev-parse HEAD)"
  (cd "$src" && GOOS=linux GOARCH=amd64 CGO_ENABLED=0 \
    go build -ldflags "-X main.BuildCommit=$COMMIT" -o "$OLDPWD/$outdir/sso-middleware" .)

  # 生成 shasum（只含文件名，便于在 dist/<模块>/ 下用 shasum -c 校验）
  sum="$(sha256 "$outdir/sso-middleware")"
  printf '%s  sso-middleware\n' "$sum" > "$outdir/sso-middleware.sha256"

  echo "    完成: $(du -h "$outdir/sso-middleware" | awk '{print $1}')  sha256=$sum"
done

# 只有全量打包（或显式指定覆盖了全部）时才更新基线；部分打包不更新，
# 避免未打的模块改动被误认为已打包。
if (( ALL == 1 )) || (( ${#WANT[@]} == 0 )); then
  git rev-parse HEAD > "$BASELINE_FILE"
  echo "基线已更新: $(cat "$BASELINE_FILE")"
else
  echo "部分打包，基线未更新（仍为 $(cat "$BASELINE_FILE" 2>/dev/null || echo 无))"
fi

echo "打包完成。校验方式: cd dist/<模块> && shasum -c sso-middleware.sha256"
