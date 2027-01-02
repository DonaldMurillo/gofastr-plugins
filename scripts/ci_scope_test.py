#!/usr/bin/env python3
"""Tests for ci-scope.py: a file CI depends on must never plan an empty run."""

import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).resolve().parent / "ci-scope.py"
ROOT = SCRIPT.parent.parent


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

    def test_changelog_runs_the_go_test_that_reads_it(self):
        p = plan_files("CHANGELOG.md")
        self.assertEqual((p["run_go"], p["run_e2e"]), ("true", "false"))

    def test_richtext_runs_the_recipe_that_imports_it(self):
        for path in ("richtext/plugin.go", "richtext/js/src/editor.ts"):
            self.assertIn("blogapp-journeys.spec.ts", plan_files(path)["e2e_specs"], path)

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
