"""Call the operator API or run read-only SQL through the deployment client's pinned SSH identity."""

import argparse
from pathlib import Path, PurePosixPath
import re
import shlex
import subprocess
import sys
import tempfile

import deploy


SOCKET = "/run/finalfm-operator/operator.sock"
METHODS = {"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE"}
BODY_METHODS = {"POST", "PUT", "PATCH"}
PATH = re.compile(r"/v1/[A-Za-z0-9_-]+(?:/[A-Za-z0-9_-]+)*\Z")
QUERY_KEY = re.compile(r"[A-Za-z0-9_-]+\Z")
QUERY_VALUE = re.compile(r"(?:[A-Za-z0-9_~.,:+-]|%[A-Fa-f0-9]{2})*\Z")


def validate_method(value):
    if value not in METHODS:
        raise ValueError("Use GET, HEAD, POST, PUT, PATCH or DELETE")
    return value


def validate_path(value):
    path, separator, query = value.partition("?")
    if len(value) > 8192 or not PATH.fullmatch(path):
        raise ValueError("Use an absolute /v1/ API path with letters, numbers, underscores or hyphens")
    if separator:
        for parameter in query.split("&"):
            key, equals, item = parameter.partition("=")
            if not equals or not QUERY_KEY.fullmatch(key) or not QUERY_VALUE.fullmatch(item):
                raise ValueError("Use query key=value pairs and percent-encode other characters")
    return value


def validate_socket(value):
    if not value.startswith("/") or str(PurePosixPath(value)) != value or ".." in PurePosixPath(value).parts or "\x00" in value:
        raise ValueError("Use a clean absolute operator socket path")
    return value


def request_command(method, path, key, hosts, user, address=None, socket=SOCKET):
    method, path = validate_method(method), validate_path(path)
    socket = validate_socket(socket)
    options, target = deploy.ssh_connection(key, hosts, user, address)
    # Ignore host curl configuration/proxies so this request can only use the socket.
    arguments = ["curl", "--disable", "--silent", "--show-error", "--fail-with-body",
                 "--noproxy", "*", "--unix-socket", socket, "--max-time", "600"]
    if method == "HEAD":
        arguments.append("--head")
    arguments.extend(["--request", method, "--header", "Content-Type: application/json"])
    if method in BODY_METHODS:
        arguments.extend(["--data-binary", "@-"])
    arguments.extend(["--url", "http://operator" + path])
    remote = shlex.join(arguments)
    return ["ssh", *options, "-T", "--", target, remote]


def sql_command(key, hosts, user, address=None):
    options, target = deploy.ssh_connection(key, hosts, user, address)
    return ["ssh", *options, "-T", "--", target, "sudo -n /srv/finalfm/ops/db-query.py"]


def argument(validator):
    def validated(value):
        try:
            return validator(value)
        except ValueError as error:
            raise argparse.ArgumentTypeError(str(error)) from None
    return validated


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--host", help="Named deployment target from deployment/hosts.json (or RILL_DEPLOY_HOST)")
    parser.add_argument("--socket", default=SOCKET, type=argument(validate_socket), help="Remote operator socket path; may be the promoter's stable symlink")
    parser.add_argument("method", choices=sorted(METHODS | {"sql"}), metavar="METHOD|sql")
    parser.add_argument("path", nargs="?", type=argument(validate_path))
    args = parser.parse_args(argv)
    if args.method == "sql" and args.path is not None:
        parser.error("sql takes no arguments; send one SQL statement on stdin")
    if args.method != "sql" and args.path is None:
        parser.error("an API method requires a /v1/ path")
    try:
        with tempfile.TemporaryDirectory(prefix="rill-operator-") as temporary:
            key, hosts, user, address = deploy.configured_identity(Path(temporary), host=args.host)
            command = (sql_command(key, hosts, user, address) if args.method == "sql" else
                       request_command(args.method, args.path, key, hosts, user, address, args.socket))
            if args.method == "sql":
                streams = {"input": b""} if sys.stdin.isatty() else {"stdin": sys.stdin.buffer}
            elif args.method in BODY_METHODS and not sys.stdin.isatty():
                streams = {"stdin": sys.stdin.buffer}
            else:
                streams = {"stdin": subprocess.DEVNULL}
            result = subprocess.run(command, **streams, stdout=sys.stdout.buffer,
                                    stderr=sys.stderr.buffer, timeout=630)
            return result.returncode
    except (RuntimeError, OSError, subprocess.TimeoutExpired) as error:
        print("Operator request failed: " + str(error), file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
