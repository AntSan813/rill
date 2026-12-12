"""The non-secret host identity shared by bootstrap and installed host tools."""

import json
from pathlib import Path
import re
from urllib.parse import urlsplit


HOST_FILE = Path("/etc/finalfm/host.json")
INGRESSES = {"cloudflare-tunnel"}


def validate_origin(value):
    if not isinstance(value, str) or any(char.isspace() or ord(char) < 32 for char in value):
        raise ValueError("Use the exact HTTPS application origin")
    try:
        url = urlsplit(value)
        valid = (url.scheme == "https" and url.hostname and not url.username and not url.password
                 and not url.path and not url.query and not url.fragment
                 and (url.port is None or 1 <= url.port <= 65535))
    except ValueError:
        valid = False
    if not valid:
        raise ValueError("Use the exact HTTPS application origin")
    return value


def validate(value):
    if not isinstance(value, dict) or set(value) != {"name", "ingress", "public_origin"}:
        raise ValueError("Use name, ingress and public_origin in the host description")
    if not isinstance(value["name"], str) or not re.fullmatch(r"[a-z0-9]+(?:-[a-z0-9]+)*", value["name"]):
        raise ValueError("Invalid host description name")
    if not isinstance(value["ingress"], str) or value["ingress"] not in INGRESSES:
        raise ValueError("Unsupported host description ingress; only cloudflare-tunnel is supported")
    validate_origin(value["public_origin"])
    return dict(value)


def load(path=HOST_FILE):
    try:
        raw = path.read_text()
    except FileNotFoundError:
        raise ValueError("Missing host description; bootstrap the host first") from None
    return validate(json.loads(raw))
