import json
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

from worker_measure import case, native_smoke


class RuntimeTests(unittest.TestCase):
    def test_existing_case_is_never_silently_reused(self):
        with TemporaryDirectory() as directory:
            dest = Path(directory)
            prior = {"sha": "source", "worker": "worker", "path": "other-app"}
            (dest / "result.json").write_text(json.dumps(prior))
            with self.assertRaises(FileExistsError):
                case({"sha": "source", "path": "."}, dest, None, "", dest, "worker")
            self.assertEqual(json.loads((dest / "result.json").read_text()), prior)

    def test_image_without_command_is_startup_failure_not_a_runner_crash(self):
        with (
            TemporaryDirectory() as directory,
            patch(
                "worker_measure.lab.ports",
                side_effect=AssertionError("must not start a commandless image"),
            ),
        ):
            result = {"success": False, "local": None, "cross": None, "image_cmd": []}
            native_smoke(
                result, {}, {"Config": {}}, "unused", "unused", Path(directory)
            )
            self.assertEqual(result["outcome"], "startup-no-command")
            self.assertFalse(result["success"])
