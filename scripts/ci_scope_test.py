#!/usr/bin/env python3
"""Tests for ci-scope.py: a file CI depends on must never plan an empty run."""

import os
import re
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).resolve().parent / "ci-scope.py"
ROOT = SCRIPT.parent.parent
REL_PATH_RE = re.compile(r"""['"](\.\./[^'"\s`]+)['"]""")
JOIN_CALL_RE = re.compile(r"""(?:path\.)?(?:join|resolve)\(([^)]*['"]\.\.['"][^)]*)\)""")
STR_LIT_RE = re.compile(r"""['"]([^'"]+)['"]""")


def discover_external_js_inputs() -> list[tuple[str, str, str]]:
    """Find repo paths outside <plugin>/js/ and <plugin>/assets/ referenced by JS build/src/test files."""
    found: list[tuple[str, str, str]] = []
    for pkg in sorted(ROOT.glob("*/js/package.json")):
        plugin = pkg.parent.parent.name
        js_dir = pkg.parent.resolve()
        assets_dir = (pkg.parent.parent / "assets").resolve()
        sources: list[Path] = []
        build_mjs = js_dir / "build.mjs"
        if build_mjs.is_file():
            sources.append(build_mjs)
        for sub in ("src", "test"):
            d = js_dir / sub
            if d.is_dir():
                sources.extend(
                    sorted(
                        p
                        for p in d.rglob("*")
                        if p.is_file() and p.suffix in {".ts", ".tsx", ".js", ".mjs", ".cjs"}
                    )
                )
        for src in sources:
            text = src.read_text(encoding="utf-8", errors="ignore")
            candidates: list[Path] = []
            for m in REL_PATH_RE.finditer(text):
                candidates.append((src.parent / m.group(1)).resolve())
            for m in JOIN_CALL_RE.finditer(text):
                parts = STR_LIT_RE.findall(m.group(1))
                if parts and parts[0] == "..":
                    candidates.append(src.parent.joinpath(*parts).resolve())
            for target in candidates:
                if not target.exists():
                    continue
                try:
                    target.relative_to(ROOT.resolve())
                except ValueError:
                    continue
                if target.is_relative_to(js_dir) or target.is_relative_to(assets_dir):
                    continue
                targets = sorted(p for p in target.rglob("*") if p.is_file()) if target.is_dir() else [target]
                for item in targets:
                    found.append(
                        (
                            plugin,
                            src.relative_to(ROOT.resolve()).as_posix(),
                            item.relative_to(ROOT.resolve()).as_posix(),
                        )
                    )
    return found


def plan(*args: str, cwd: Path = ROOT) -> dict[str, str]:
    out = subprocess.run(
        [sys.executable, str(SCRIPT), "--event", "pull_request", "--output", "", *args],
        check=True, capture_output=True, text=True, cwd=cwd,
    ).stdout
    return dict(line.split("=", 1) for line in out.splitlines())


def plan_files(*files: str) -> dict[str, str]:
    return plan("--files", *files)


class ScopeTest(unittest.TestCase):
    def test_docs_skip_everything(self):
        p = plan_files("docs/pdf.md", "recipes/blogsite/README.md", "posthog/README.md")
        self.assertEqual((p["run_go"], p["run_js"], p["run_e2e"], p["run_shots"]), ("false",) * 4)

    def test_embedded_blogsite_content_is_not_docs(self):
        p = plan_files("recipes/blogsite/content/posts/hello-world.md")
        self.assertEqual(p["run_go"], "true")
        self.assertIn("blogsite-journeys.spec.ts", p["e2e_specs"])

    def test_recipe_readmes_only_ignored_at_known_recipe_roots(self):
        for ignored in (
            "recipes/README.md",
            "recipes/blogsite/README.md",
            "recipes/blogapp/README.md",
            "recipes/relayboard/README.md",
        ):
            p = plan_files(ignored)
            self.assertEqual((p["run_go"], p["run_js"], p["run_e2e"], p["run_shots"]), ("false",) * 4, ignored)

        new_recipe = plan_files("recipes/newrecipe/README.md")
        self.assertEqual(new_recipe["run_go"], "true")
        self.assertEqual(new_recipe["run_e2e"], "true")

        for content_readme in (
            "recipes/blogsite/content/README.md",
            "recipes/blogsite/content/posts/README.md",
        ):
            p = plan_files(content_readme)
            self.assertEqual(p["run_go"], "true", content_readme)
            self.assertIn("blogsite-journeys.spec.ts", p["e2e_specs"], content_readme)

    def test_changelog_runs_the_go_test_that_reads_it(self):
        p = plan_files("CHANGELOG.md")
        self.assertEqual((p["run_go"], p["run_e2e"]), ("true", "false"))

    def test_richtext_runs_the_recipe_that_imports_it(self):
        for path in ("richtext/plugin.go", "richtext/js/src/editor.ts"):
            self.assertIn("blogapp-journeys.spec.ts", plan_files(path)["e2e_specs"], path)

    def test_shared_js_fixtures_trigger_plugin_js_job(self):
        for path in ("richtext/article-cases.json", "richtext/highlight-cases.json"):
            p = plan_files(path)
            self.assertEqual(p["run_go"], "true", path)
            self.assertEqual(p["run_js"], "true", path)
            self.assertIn("richtext", p["js_plugins"].split(","), path)

    def test_plugin_js_external_reads_trigger_js_job(self):
        refs = discover_external_js_inputs()
        discovered_paths = {(plugin, target) for plugin, _, target in refs}
        self.assertIn(("richtext", "richtext/article-cases.json"), discovered_paths)
        self.assertIn(("richtext", "richtext/highlight-cases.json"), discovered_paths)
        for plugin, src, target in refs:
            p = plan_files(target)
            self.assertEqual(p["run_js"], "true", f"{src} reads {target}")
            planned = p["js_plugins"]
            self.assertTrue(
                planned == "all" or plugin in planned.split(","),
                f"{src} reads {target}, but js_plugins={planned!r} omits {plugin!r}",
            )

    def test_moving_a_file_out_of_a_plugin_still_tests_the_plugin(self):
        # The planner must see the old path as well as the new one.
        env = {k: v for k, v in os.environ.items() if not k.startswith("GIT_")}
        with tempfile.TemporaryDirectory() as tmp:
            def git(*args: str) -> None:
                subprocess.run(
                    ["git", "-c", "user.name=t", "-c", "user.email=t@example.invalid",
                     "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false", *args],
                    check=True, capture_output=True, cwd=tmp, env=env,
                )
            git("init", "-q")
            (Path(tmp) / "chart").mkdir()
            (Path(tmp) / "docs").mkdir()
            (Path(tmp) / "chart/notes.txt").write_text("same content\n" * 20)
            git("add", ".")
            git("commit", "-qm", "base")
            git("mv", "chart/notes.txt", "docs/notes.txt")
            git("commit", "-qm", "move")
            self.assertEqual(plan("--diff-base", "HEAD~1", cwd=Path(tmp))["run_go"], "true")


if __name__ == "__main__":
    unittest.main()
