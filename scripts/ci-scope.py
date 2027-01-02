#!/usr/bin/env python3
"""Scope planner for GoFastr-Plugins CI.

On push to main and workflow_dispatch, schedules the full suite.
On pull_request, classifies changed files so docs/guardrail PRs skip all heavy
jobs, Go-test-only PRs run only Go, single-plugin PRs run only that plugin's
bundle/E2E/shots, and shared-core changes run the full suite.
"""

from __future__ import annotations

import argparse
import json
import os
import re
import subprocess
import sys
from pathlib import Path

PLUGINS = {
    "richtext": {
        "js": True,
        "specs": [
            "editor-trusted-journeys.spec.ts",
            "editor-sandboxed-journeys.spec.ts",
            "a11y.spec.ts",
            # recipes/blogapp imports richtext; its admin journeys drive the editor.
            "blogapp-journeys.spec.ts",
        ],
        "shot": "richtext",
    },
    "mermaid": {"js": True, "specs": ["mermaid-journeys.spec.ts", "a11y.spec.ts"], "shot": "mermaid"},
    "monaco": {"js": True, "specs": ["monaco-journeys.spec.ts", "a11y.spec.ts"], "shot": "monaco"},
    "tour": {"js": True, "specs": ["tour-journeys.spec.ts", "a11y.spec.ts"], "shot": "tour"},
    "geomap": {"js": True, "specs": ["geomap-journeys.spec.ts", "a11y.spec.ts"], "shot": "map"},
    "pdf": {"js": True, "specs": ["pdf-journeys.spec.ts", "a11y.spec.ts"], "shot": "pdf"},
    "datagrid": {"js": True, "specs": ["datagrid-journeys.spec.ts", "a11y.spec.ts"], "shot": "datagrid"},
    "chart": {"js": True, "specs": ["chart-journeys.spec.ts", "a11y.spec.ts"], "shot": "chart"},
    "logstream": {"js": True, "specs": ["logstream-journeys.spec.ts", "a11y.spec.ts"], "shot": "logstream"},
    "imageedit": {"js": True, "specs": ["imageedit-journeys.spec.ts", "a11y.spec.ts"], "shot": "imageedit"},
    "formbuilder": {"js": True, "specs": ["formbuilder-journeys.spec.ts", "a11y.spec.ts"], "shot": "formbuilder"},
    "calendar": {"js": True, "specs": ["calendar-journeys.spec.ts", "a11y.spec.ts"], "shot": "calendar"},
    "whiteboard": {"js": True, "specs": ["whiteboard-journeys.spec.ts", "a11y.spec.ts"], "shot": "whiteboard"},
    "scanner": {"js": True, "specs": ["scanner-journeys.spec.ts", "a11y.spec.ts"], "shot": "scanner"},
    "genui": {"js": True, "specs": ["genui-journeys.spec.ts", "a11y.spec.ts"], "shot": "genui"},
    "sqlnotebook": {"js": True, "specs": ["sqlnotebook-journeys.spec.ts", "a11y.spec.ts"], "shot": "sqlnotebook"},
    "speech": {"js": False, "specs": ["gallery-journeys.spec.ts"], "shot": "speech"},
    "posthog": {"js": False, "specs": [], "shot": ""},
}

RECIPES = {
    "blogsite": {"specs": ["blogsite-journeys.spec.ts"], "shot": "blogsite"},
    "blogapp": {"specs": ["blogapp-journeys.spec.ts"], "shot": "blogapp"},
    "relayboard": {"specs": ["gallery-journeys.spec.ts"], "shot": "relayboard"},
}

IGNORED_EXACT = {
    "README.md",
    "AGENTS.md",
    "CLAUDE.md",
    "LICENSE",
    ".gitignore",
    ".gitattributes",
    ".mcp.json",
    ".github/dependabot.yml",
    "scripts/pr-review-findings.sh",
    "recipes/README.md",
}

IGNORED_PREFIXES = (
    "docs/",
    ".claude/",
    ".codex/",
    ".githooks/",
    ".github/ISSUE_TEMPLATE/",
    ".github/PULL_REQUEST_TEMPLATE",
)

# Prose that a root Go test reads (TestChangelogRecordsEveryShippedPlugin).
GO_ONLY_EXACT = {"CHANGELOG.md"}

# Files outside <plugin>/js/ and <plugin>/assets/ that a plugin's JS tests or
# build script read. Changing one must also plan that plugin's JS job.
JS_EXTRA_INPUTS = {
    "richtext/article-cases.json": ("richtext",),
    "richtext/highlight-cases.json": ("richtext",),
}

FULL_EXACT = {
    "go.mod",
    "go.sum",
    "gofastr.settings.yml",
    "source.go",
    "source_test.go",
    "plugins.json",
    ".gofastr-contracts-baseline.json",
    ".github/workflows/ci.yml",
    "scripts/ci-scope.py",
    "e2e/playwright.config.ts",
    "e2e/shard.mjs",
    "e2e/package.json",
    "e2e/package-lock.json",
    "e2e/tsconfig.json",
    "e2e/tests/pages.ts",
    "e2e/tests/recipes.ts",
    "e2e/tests/editor-journeys.shared.ts",
}

FULL_PREFIXES = (
    "pluginhost/",
    "internal/",
    "cmd/",
    "e2e/fixtures/",
)

DESKTOP_EXCLUDED_SPEC_RE = re.compile(r"(?:mobile|shots|loadprofile)")


def make_matrix(total: int, workers: str) -> list[dict[str, object]]:
    return [{"shard": i, "total": total, "workers": workers} for i in range(1, total + 1)]


def full_plan() -> dict[str, str]:
    return {
        "run_go": "true",
        "run_js": "true",
        "js_plugins": "all",
        "run_e2e_typecheck": "true",
        "run_e2e": "true",
        "e2e_specs": "",
        "webkit_matrix": json.dumps(make_matrix(3, "2"), separators=(",", ":")),
        "chromium_matrix": json.dumps(make_matrix(2, "3"), separators=(",", ":")),
        "run_shots": "true",
        "shot_slugs": "",
        "need_e2e_bins": "true",
    }


def is_ignored(path: str) -> bool:
    if path in IGNORED_EXACT or path.startswith(IGNORED_PREFIXES):
        return True
    parts = path.split("/")
    # Ignore plugin READMEs and top-level READMEs of known recipes only;
    # nested files under recipes/ may be embedded site content, and an unknown
    # recipes/<dir>/ affects directory-listing tests.
    if len(parts) >= 2 and parts[-1] == "README.md" and parts[0] in PLUGINS:
        return True
    if len(parts) == 3 and parts[0] == "recipes" and parts[1] in RECIPES and parts[2] == "README.md":
        return True
    return False


def plan_for_files(files: list[str]) -> dict[str, str]:
    if not files:
        return full_plan()

    run_go = False
    js_plugins: set[str] = set()
    run_e2e_typecheck = False
    e2e_specs: set[str] = set()
    shot_slugs: set[str] = set()
    all_shots = False

    for raw in files:
        p = raw.strip()
        if not p or is_ignored(p):
            continue

        if p in GO_ONLY_EXACT:
            run_go = True
            continue

        if p in FULL_EXACT or p.startswith(FULL_PREFIXES):
            return full_plan()

        if p in JS_EXTRA_INPUTS:
            js_plugins.update(JS_EXTRA_INPUTS[p])

        parts = p.split("/")
        top = parts[0]

        if top == "example":
            # Go test files in example/ are not compiled into e2e-bin/example.
            if p.endswith("_test.go"):
                run_go = True
                continue
            return full_plan()

        if top in PLUGINS:
            meta = PLUGINS[top]
            if p.endswith("_test.go"):
                run_go = True
                continue
            if len(parts) >= 2 and parts[1] in ("js", "assets"):
                if meta["js"]:
                    js_plugins.add(top)
                run_go = True
                e2e_specs.update(meta["specs"])
                if meta["shot"]:
                    shot_slugs.add(meta["shot"])
                continue
            run_go = True
            e2e_specs.update(meta["specs"])
            if meta["shot"]:
                shot_slugs.add(meta["shot"])
            continue

        if top == "recipes" and len(parts) >= 2 and parts[1] in RECIPES:
            meta = RECIPES[parts[1]]
            if p.endswith("_test.go"):
                run_go = True
                continue
            run_go = True
            e2e_specs.update(meta["specs"])
            if meta["shot"]:
                shot_slugs.add(meta["shot"])
            continue

        if top == "e2e":
            if len(parts) == 3 and parts[1] == "tests":
                spec = parts[2]
                run_e2e_typecheck = True
                if spec == "demo-shots.spec.ts":
                    all_shots = True
                    continue
                if spec.endswith(".spec.ts"):
                    if not DESKTOP_EXCLUDED_SPEC_RE.search(spec) and Path(p).is_file():
                        e2e_specs.add(spec)
                    continue
            return full_plan()

        # Unknown file path: fail safe to full suite.
        return full_plan()

    run_js = bool(js_plugins) or run_e2e_typecheck
    run_e2e = bool(e2e_specs)
    run_shots = all_shots or bool(shot_slugs)
    need_e2e_bins = run_e2e or run_shots

    sorted_specs = sorted(e2e_specs)
    if not run_e2e:
        # Job-level `if: needs.changes.outputs.run_e2e == 'true'` skips the E2E
        # jobs; keep a valid 1-element array so GitHub Actions never rejects an
        # empty matrix if it evaluates strategy.matrix eagerly.
        wk_matrix = make_matrix(1, "1")
        cr_matrix = make_matrix(1, "1")
    elif len(sorted_specs) >= 7:
        wk_matrix = make_matrix(3, "2")
        cr_matrix = make_matrix(2, "3")
    else:
        has_editor_pair = (
            "editor-trusted-journeys.spec.ts" in e2e_specs
            and "editor-sandboxed-journeys.spec.ts" in e2e_specs
        )
        if has_editor_pair:
            wk_total = 3 if len(sorted_specs) >= 3 else 2
            cr_total = 2
        elif len(sorted_specs) <= 3:
            wk_total = 1
            cr_total = 1
        else:
            wk_total = 2
            cr_total = 2
        wk_workers = "1" if (len(sorted_specs) == 1 or wk_total >= len(sorted_specs)) else "2"
        cr_workers = (
            "1"
            if (len(sorted_specs) == 1 or cr_total >= len(sorted_specs))
            else ("3" if len(sorted_specs) >= 6 else "2")
        )
        wk_matrix = make_matrix(wk_total, wk_workers)
        cr_matrix = make_matrix(cr_total, cr_workers)

    return {
        "run_go": "true" if run_go else "false",
        "run_js": "true" if run_js else "false",
        "js_plugins": ",".join(sorted(js_plugins)),
        "run_e2e_typecheck": "true" if run_e2e_typecheck else "false",
        "run_e2e": "true" if run_e2e else "false",
        "e2e_specs": ",".join(sorted_specs),
        "webkit_matrix": json.dumps(wk_matrix, separators=(",", ":")),
        "chromium_matrix": json.dumps(cr_matrix, separators=(",", ":")),
        "run_shots": "true" if run_shots else "false",
        "shot_slugs": "" if all_shots else ",".join(sorted(shot_slugs)),
        "need_e2e_bins": "true" if need_e2e_bins else "false",
    }


def main() -> int:
    parser = argparse.ArgumentParser(description="Compute CI job scope for gofastr-plugins.")
    parser.add_argument("--event", default=os.environ.get("GITHUB_EVENT_NAME", "push"))
    parser.add_argument("--diff-base", default="")
    parser.add_argument("--output", default=os.environ.get("GITHUB_OUTPUT", ""))
    parser.add_argument("--files", nargs="*")
    args = parser.parse_args()

    if args.event != "pull_request":
        plan = full_plan()
    elif args.files is not None:
        plan = plan_for_files(args.files)
    elif args.diff_base:
        proc = subprocess.run(
            ["git", "diff", "--no-renames", "--name-only", args.diff_base, "HEAD"],
            check=False,
            capture_output=True,
            text=True,
        )
        if proc.returncode != 0:
            print(f"git diff failed ({proc.returncode}); falling back to full suite", file=sys.stderr)
            plan = full_plan()
        else:
            plan = plan_for_files(proc.stdout.splitlines())
    else:
        plan = full_plan()

    lines = [f"{k}={v}" for k, v in plan.items()]
    if args.output:
        with Path(args.output).open("a", encoding="utf-8") as fh:
            for line in lines:
                fh.write(line + "\n")
    for line in lines:
        print(line)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
