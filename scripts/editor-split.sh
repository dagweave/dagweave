#!/usr/bin/env bash
# Keeps the code editor out of the first load.
#
# CodeMirror is about 200 KB gzipped and only a user who opens the YAML pane needs
# it. The chain is CodeEditor -> next/dynamic -> CodeEditorImpl -> codeTheme ->
# yamlSemantics, and everything that touches @codemirror sits behind that boundary.
# No first-load bundle carries codemirror.
#
# One ordinary top-level import puts it back and nothing else would notice. This
# checks source: it needs no build, and chunk names cannot fool it.
#
# Compares basenames, because whether grep prefixes ./ depends on how it was called.
set -uo pipefail
cd "$(dirname "$0")/../web/src" || exit 2

fail=0
allowed_cm=" CodeEditorImpl.tsx codeTheme.ts yamlSemantics.ts ExpressionEditorImpl.tsx "
found=0
while IFS= read -r f; do
	[ -n "$f" ] || continue
	found=$((found + 1))
	case "$allowed_cm" in
	*" $(basename "$f") "*) ;;
	*)
		echo "editor-split: $f imports @codemirror, which pulls it into the first load." >&2
		fail=1
		;;
	esac
done <<INNER
$(grep -rl '@codemirror' --include='*.tsx' --include='*.ts' . 2>/dev/null)
INNER
[ "$found" -gt 0 ] ||
	{ echo "editor-split: nothing imports @codemirror at all, so this check read nothing." >&2; exit 2; }

# The two behind the boundary are only safe while their only readers are also behind it.
for pair in "codeTheme:CodeEditorImpl.tsx ExpressionEditorImpl.tsx" "yamlSemantics:codeTheme.ts"; do
	mod="${pair%%:*}"
	only="${pair#*:}"
	while IFS= read -r f; do
		[ -n "$f" ] || continue
		b="$(basename "$f")"
		case " $only " in *" $b "*) continue ;; esac
		[ "$b" = "$mod.ts" ] && continue
		echo "editor-split: $f imports $mod, which reaches @codemirror." >&2
		fail=1
	done <<INNER
$(grep -rl "from \"\./$mod\"" --include='*.tsx' --include='*.ts' . 2>/dev/null)
INNER
done

grep -q 'import("./CodeEditorImpl")' CodeEditor.tsx 2>/dev/null ||
	{ echo "editor-split: CodeEditor.tsx no longer reaches CodeEditorImpl through a dynamic import." >&2; fail=1; }

[ "$fail" -eq 0 ] || exit 1
echo "editor-split: $found files touch @codemirror and every one sits behind the dynamic import."
