"""`lab test`: the same engine, run by lab with LAB_TEST=1.

The tool then calls itself lab test in every line a person reads, its
reports say tool.name "lab" in the same schema v1, and it signs with the
Machine key lab names in LAB_MACHINE_KEY: omarchy-m-test's where the Mac
has one, else ~/.local/state/lab/machine-key. Each case runs in a Python of
its own, since the mode is read once, when the package is imported.
"""

from __future__ import annotations

import json
import os
import shutil
import subprocess
import sys
import tempfile
import textwrap
import unittest

from tests.schema_validator import errors
from tests.test_seam_a import SCHEMA, golden
from tests.test_signing import verifies, with_fixture_key

CLI = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))

# A recorded run, signed for real with the key LAB_MACHINE_KEY names.
RUN = textwrap.dedent("""
    import json, sys
    from omarchy_m_test.app import main
    from tests.test_seam_a import REPORT_FILE
    from tests.test_signing import signing_mac
    state, key = sys.argv[1], sys.argv[2]
    mac = signing_mac(state)
    mac.recording["env"]["LAB_MACHINE_KEY"] = key
    status = main(["--dry-run"], mac)
    print(json.dumps({"status": status, "report": json.loads(mac.written[REPORT_FILE]), "output": mac.output}))
""")

# What the tool says of itself.
SAYS = textwrap.dedent("""
    import json
    from omarchy_m_test import TOOL_NAME, COMMAND, consent, host, updates
    print(json.dumps({"name": TOOL_NAME, "command": COMMAND, "agent": host.USER_AGENT,
                      "install": updates.INSTALL_COMMAND, "disclaimer": consent.DISCLAIMER}))
""")


def python(code: str, *args: str, lab: bool = True) -> dict:
    env = {k: v for k, v in os.environ.items() if k not in ("LAB_TEST", "LAB_MACHINE_KEY")}
    if lab:
        env["LAB_TEST"] = "1"
    done = subprocess.run([sys.executable, "-B", "-c", code, *args], cwd=CLI, env=env, capture_output=True, text=True, timeout=300)
    if done.returncode != 0:
        raise AssertionError(done.stderr)
    return json.loads(done.stdout)


class LabTestTest(unittest.TestCase):
    def setUp(self):
        self.state = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.state)

    def test_it_calls_itself_lab_test(self):
        said = python(SAYS)
        self.assertEqual(said["name"], "lab")
        self.assertEqual(said["command"], "lab test")
        # Not lab/: that is the lab command's own name, which labd holds to its minimum release.
        self.assertTrue(said["agent"].startswith("lab-test/"), said["agent"])
        self.assertEqual(said["install"], "curl -fsSL https://lab.omarchy-mac.org/install/lab | bash")
        self.assertTrue(said["disclaimer"].startswith("lab test is Omarchy Mac Lab's hardware test"))
        self.assertNotIn("omarchy-m-test", said["disclaimer"])
        version = subprocess.run([sys.executable, "-B", os.path.join(CLI, "bin", "omarchy-m-test"), "--version"],
                                 env={**os.environ, "LAB_TEST": "1"}, capture_output=True, text=True)
        self.assertRegex(version.stdout, r"\Alab test \d+\.\d+\.\d+\n\Z")

    def test_omarchy_m_test_is_as_it_was(self):
        said = python(SAYS, lab=False)
        self.assertEqual((said["name"], said["command"]), ("omarchy-m-test", "omarchy-m-test"))
        self.assertTrue(said["agent"].startswith("omarchy-m-test/"))
        self.assertEqual(said["install"], "curl -fsSL https://lab.omarchy-mac.org/install | bash")

    def test_a_fresh_install_signs_with_labs_own_key_and_its_report_says_lab(self):
        key = os.path.join(self.state, "lab", "machine-key")
        run = python(RUN, self.state, key)

        self.assertEqual(run["status"], 0)
        report = run["report"]
        self.assertEqual(report["tool"]["name"], "lab")
        self.assertEqual(report["schema_version"], 1)
        self.assertEqual(errors(SCHEMA, report), [])
        self.assertTrue(verifies(report))
        with open(key + ".pub", encoding="utf-8") as f:
            self.assertEqual(report["signature"]["public_key"], " ".join(f.read().split()[:2]))
        self.assertFalse(os.path.exists(os.path.join(self.state, "omarchy-m-test", "machine-key")))
        # The report is omarchy-m-test's, but for the tool's name.
        unsigned = {k: v for k, v in report.items() if k != "signature"}
        expected = json.loads(golden("m2-max-image2"))
        expected["tool"]["name"] = "lab"
        self.assertEqual(unsigned, expected)
        self.assertIn("lab test", run["output"])
        self.assertNotIn("omarchy-m-test --", run["output"])

    def test_a_mac_with_omarchy_m_tests_key_keeps_signing_with_it_where_it_is(self):
        with_fixture_key(self.state)
        key = os.path.join(self.state, "omarchy-m-test", "machine-key")
        with open(key + ".pub", encoding="utf-8") as f:
            public = " ".join(f.read().split()[:2])
        run = python(RUN, self.state, key)

        self.assertEqual(run["report"]["signature"]["public_key"], public)
        self.assertTrue(verifies(run["report"]))
        self.assertFalse(os.path.exists(os.path.join(self.state, "lab")))


if __name__ == "__main__":
    unittest.main()
