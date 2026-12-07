#!/usr/bin/env bash
# 拉取 dcpc/prism 的 Issue 列表，供评审使用。
#
#   ./scripts/issues.sh              列出 open 的 Issue
#   ./scripts/issues.sh all          含已关闭
#   ./scripts/issues.sh show <iid>   查看单个 Issue 全文
#
# Token 来源（按优先级）：
#   1. 环境变量 GITLAB_TOKEN
#   2. ~/.config/prism/gitlab-token
set -uo pipefail

API="${GITLAB_API:-http://thousands-of-thunderbirds.com:8090/api/v4}"
PROJECT="${GITLAB_PROJECT:-dcpc%2Fprism}"

token="${GITLAB_TOKEN:-}"
if [[ -z "$token" && -f "$HOME/.config/prism/gitlab-token" ]]; then
  token="$(tr -d '[:space:]' < "$HOME/.config/prism/gitlab-token")"
fi

if [[ -z "$token" ]]; then
  cat >&2 <<'EOF'
[issues:auth] 缺少 GitLab token -> Hint:
  1) 在 http://thousands-of-thunderbirds.com:8090/-/user_settings/personal_access_tokens 创建
     scope 勾选 api（或 read_api）
  2) 写入 ~/.config/prism/gitlab-token，或设置 GITLAB_TOKEN
EOF
  exit 2
fi

api() { curl -sS --max-time 20 -H "PRIVATE-TOKEN: $token" "$@"; }

cmd="${1:-list}"

case "$cmd" in
  list|all)
    state="opened"
    [[ "$cmd" == "all" ]] && state="all"
    out="$(api "$API/projects/$PROJECT/issues?state=$state&per_page=100&order_by=updated_at")"
    PYTHON_OUT="$out" python3 - <<'PYEOF'
import json, os, sys
raw = os.environ.get("PYTHON_OUT", "")
try:
    data = json.loads(raw)
except Exception:
    print("[issues:api] 返回非 JSON：" + raw[:200], file=sys.stderr)
    sys.exit(1)
if not data:
    print("（没有匹配的 Issue）")
    sys.exit(0)
for it in data:
    print("#{}\t[{}]\t{}\t({})\t{}".format(
        it["iid"], it["state"], it["title"],
        it["author"]["username"], it["updated_at"]))
PYEOF
    ;;

  show)
    iid="${2:-}"
    if [[ -z "$iid" ]]; then
      echo "用法: $0 show <iid>" >&2
      exit 2
    fi
    out="$(api "$API/projects/$PROJECT/issues/$iid")"
    PYTHON_OUT="$out" python3 - <<'PYEOF'
import json, os, sys
raw = os.environ.get("PYTHON_OUT", "")
try:
    it = json.loads(raw)
except Exception:
    print("[issues:api] 返回非 JSON：" + raw[:200], file=sys.stderr)
    sys.exit(1)
print("#{} {}".format(it["iid"], it["title"]))
print("状态: {}  作者: {}  更新: {}".format(
    it["state"], it["author"]["username"], it["updated_at"]))
print("标签: " + (", ".join(it.get("labels") or []) or "（无）"))
print()
print(it.get("description") or "（无正文）")
PYEOF
    ;;

  *)
    sed -n '2,8p' "$0" | sed 's/^# \{0,1\}//'
    exit 2
    ;;
esac
