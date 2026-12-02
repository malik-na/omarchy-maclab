"""omarchy-m-test: Omarchy Mac Lab's hardware tests for Omarchy on Apple Silicon Macs.

The same engine runs as `lab test`: `lab` carries it on Linux and runs it
with LAB_TEST=1, and then the tool calls itself lab, its lines name
`lab test` and its reports say tool.name "lab". LAB_MACHINE_KEY is then the
Machine key `lab` chose: the one omarchy-m-test made, where there is one,
else ~/.local/state/lab/machine-key.
"""

from .bundled import CARRIED_BY_LAB as AS_LAB

TOOL_NAME = "lab" if AS_LAB else "omarchy-m-test"
# What a person types to run the tool, in every line that names it.
COMMAND = "lab test" if AS_LAB else "omarchy-m-test"
TOOL_VERSION = "0.2.0"
SCHEMA_VERSION = 1
LAB_NAME = "Omarchy Mac Lab"
LAB_ADDRESS = "https://lab.omarchy-mac.org"
