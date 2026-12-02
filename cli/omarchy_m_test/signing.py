"""Machine signing: every report is signed with this Mac's own key.

On its first run the CLI creates an ed25519 key under the state directory
($XDG_STATE_HOME/omarchy-m-test/machine-key, ~/.local/state/...), readable
only by this user, and reuses it on every later run. Run as `lab test`, the
key is the one `lab` names in LAB_MACHINE_KEY: omarchy-m-test's, where the
Mac has one, else $XDG_STATE_HOME/lab/machine-key. A key is never moved. Nobody is asked anything
and the private half never leaves the Mac: a report carries only the public
key and a signature (see the "signature" object in schema/report-v1.schema.json).

The signature is ssh-keygen's (SSHSIG, namespace NAMESPACE) over the report's
canonical form: the report without its "signature" member, as JSON with keys
sorted, no whitespace and non-ASCII kept as UTF-8, exactly what
json.dumps(sort_keys=True, separators=(",", ":"), ensure_ascii=False) gives.
Reports have no floating-point numbers, so this form is the same in any
language; Omarchy Mac Lab (internal/reports) rebuilds it to verify.
"""

from __future__ import annotations

import json

from . import AS_LAB
from .host import Host, SigningError
from .session import state_dir

NAMESPACE = "omarchy-m-test-report"
KEY_NAME = "omarchy-m-test/machine-key"


def canonical(report: dict) -> bytes:
    """The bytes a report's signature covers."""
    unsigned = {name: value for name, value in report.items() if name != "signature"}
    return json.dumps(unsigned, sort_keys=True, separators=(",", ":"), ensure_ascii=False).encode("utf-8")


def key_path(host: Host) -> str | None:
    if AS_LAB:
        chosen = host.env("LAB_MACHINE_KEY")
        if chosen and chosen.startswith("/") and chosen.endswith("/machine-key"):
            return chosen
    base = state_dir(host)
    return f"{base}/{KEY_NAME}" if base else None


def sign(host: Host, report: dict) -> tuple[dict, str | None]:
    """The report with its signature, or the report as it was and why it couldn't be signed."""
    return sign_document(host, report, NAMESPACE)


def sign_document(host: Host, document: dict, namespace: str) -> tuple[dict, str | None]:
    """`document` with the machine key's signature over its canonical form under
    `namespace` (a report, or a Mac sign-in), or as it was and why not."""
    path = key_path(host)
    if path is None:
        return document, "there's no home directory to keep this Mac's key in"
    try:
        signed = host.machine_sign(path, namespace, canonical(document))
    except SigningError as problem:
        return document, str(problem)
    return {**document, "signature": {"public_key": signed.public_key, "signature": signed.signature}}, None
