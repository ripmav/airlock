#!/bin/sh
# Seeds Claude Code's global config in the per-project home volume on first start, so the
# onboarding wizard is skipped (auth comes from CLAUDE_CODE_OAUTH_TOKEN).
set -eu
[ -e "$HOME/.claude.json" ] || printf '{"hasCompletedOnboarding":true}\n' >"$HOME/.claude.json"
exec "$@"
