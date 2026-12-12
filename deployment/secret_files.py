"""The shared, value-free validation boundary for deployment secrets."""

import configparser
from dataclasses import dataclass
import ipaddress
import json
import re
from urllib.parse import urlsplit


LEGACY_FILES = ("runtime.env", "aws-backup-credentials", "backup-s3.json")
TEMPORAL_PASSWORD_FILE = "temporal-postgres-password"
CLOUDFLARE_TOKEN_FILE = "cloudflared-token"
SINGLE_VALUE_FILES = {TEMPORAL_PASSWORD_FILE: "FINALFM_TEMPORAL_POSTGRES_PASSWORD",
                      CLOUDFLARE_TOKEN_FILE: "CLOUDFLARE_TUNNEL_TOKEN"}
OPTIONAL_FILES = (TEMPORAL_PASSWORD_FILE, CLOUDFLARE_TOKEN_FILE)
FILES = (*LEGACY_FILES, *OPTIONAL_FILES)
MAX_BYTES = 128 * 1024
BUILTIN_KEYS = {"anthropic": "ANTHROPIC_API_KEY", "openai": "OPENAI_API_KEY",
                "gemini": "GEMINI_API_KEY", "openai-compatible": "FINALFM_COMPATIBLE_API_KEY"}


@dataclass(frozen=True)
class Field:
    file: str = "runtime.env"
    required: bool = False
    format: str = "text"
    target: str = ""


# Backup fields are one optional group, so a new host can start before S3 setup.
SCHEMA = {
    "FINALFM_PUBLIC_ORIGIN": Field(required=True, format="origin"),
    "FINALFM_ALLOWED_ORIGINS": Field(required=True, format="origins"),
    "FINALFM_TEXT_PROVIDER": Field(required=True, format="id"),
    "FINALFM_SPEECH_PROVIDER": Field(required=True, format="id"),
    "FINALFM_REFRESH_INTERVAL": Field(required=True, format="duration"),
    "ANTHROPIC_API_KEY": Field(), "OPENAI_API_KEY": Field(), "GEMINI_API_KEY": Field(),
    "FINALFM_COMPATIBLE_API_KEY": Field(),
    "FINALFM_TEXT_MODEL": Field(), "FINALFM_SPEECH_MODEL": Field(),
    "ANTHROPIC_BASE_URL": Field(format="url"), "OPENAI_BASE_URL": Field(format="url"),
    "GEMINI_BASE_URL": Field(format="url"), "FINALFM_COMPATIBLE_BASE_URL": Field(format="url"),
    "FINALFM_ALLOW_PRIVATE_COMPATIBLE_ENDPOINTS": Field(format="boolean"),
    "FINALFM_SMTP_ADDR": Field(format="address"), "FINALFM_SMTP_FROM": Field(),
    "FINALFM_SMTP_USERNAME": Field(), "FINALFM_SMTP_PASSWORD": Field(),
    "FINALFM_SMTP_TLS": Field(format="tls"),
    "FINALFM_TEMPORAL_ENABLED": Field(format="boolean"),
    "FINALFM_TEMPORAL_ADDRESS": Field(format="address"),
    "FINALFM_TEMPORAL_NAMESPACE": Field(), "FINALFM_TEMPORAL_TASK_QUEUE": Field(),
    "FINALFM_TEMPORAL_PRODUCTION_DEADLINE": Field(format="positive_duration"),
    "FINALFM_TEMPORAL_TLS": Field(format="boolean"), "FINALFM_TEMPORAL_API_KEY": Field(),
    "FINALFM_TEMPORAL_POSTGRES_PASSWORD": Field(TEMPORAL_PASSWORD_FILE, format="password"),
    "CLOUDFLARE_TUNNEL_TOKEN": Field(CLOUDFLARE_TOKEN_FILE, format="token"),
    "AWS_ACCESS_KEY_ID": Field("aws-backup-credentials", target="aws_access_key_id"),
    "AWS_SECRET_ACCESS_KEY": Field("aws-backup-credentials", target="aws_secret_access_key"),
    "AWS_SESSION_TOKEN": Field("aws-backup-credentials", target="aws_session_token"),
    "FINALFM_BACKUP_S3_BUCKET": Field("backup-s3.json", format="bucket", target="bucket"),
    "FINALFM_BACKUP_S3_REGION": Field("backup-s3.json", format="region", target="region"),
    "FINALFM_BACKUP_S3_ACCOUNT_ID": Field("backup-s3.json", format="account", target="expected_account_id"),
    "FINALFM_BACKUP_S3_PRINCIPAL_ARN": Field("backup-s3.json", format="principal", target="expected_principal_arn"),
}
BACKUP_REQUIRED = {name for name, field in SCHEMA.items()
                   if field.file in {"aws-backup-credentials", "backup-s3.json"} and name != "AWS_SESSION_TOKEN"}


class SecretError(RuntimeError):
    pass


def require(value, message):
    if not value:
        raise SecretError(message)


def provider_variable(identifier):
    require(isinstance(identifier, str) and len(identifier) <= 80
            and re.fullmatch(r"[a-z0-9]+(?:-[a-z0-9]+)*", identifier),
            "Invalid registered provider ID")
    return BUILTIN_KEYS.get(identifier, "FINALFM_PROVIDER_KEY_" + identifier.upper().replace("-", "_"))


def dotenv(raw):
    require(isinstance(raw, str) and len(raw.encode()) <= MAX_BYTES, "Secrets file exceeds its limit")
    result = {}
    for line in raw.splitlines():
        if not line.strip() or line.lstrip().startswith("#"):
            continue
        match = re.fullmatch(r"([A-Z][A-Z0-9_]*)=(.*)", line)
        require(match, "Use one NAME=value per line in deployment secrets")
        name, value = match.groups()
        require(name not in result, "Duplicate secret name: " + name)
        # SOPS dotenv values are literal. Shell expansion is never evaluated.
        result[name] = value
    return result


def valid_format(kind, value, allow_private=False):
    if kind in {"url", "origin", "origins"}:
        values = value.split(",") if kind == "origins" else [value]
        for item in values:
            try:
                url = urlsplit(item)
                schemes = {"https", "http"} if kind == "url" and allow_private else {"https"}
                if url.scheme not in schemes or not url.hostname or url.username or url.password or url.fragment:
                    return False
                if kind != "url" and (url.path or url.query):
                    return False
                if url.port is not None and not 1 <= url.port <= 65535:
                    return False
            except ValueError:
                return False
        return True
    patterns = {
        "id": r"[a-z0-9]+(?:-[a-z0-9]+)*", "boolean": r"true|false", "tls": r"starttls|tls",
        "duration": r"0|(?:[0-9]+(?:\.[0-9]+)?(?:ns|us|µs|ms|s|m|h))+",
        "bucket": r"[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]", "region": r"[a-z]{2}-[a-z]+-[0-9]+",
        "account": r"[0-9]{12}", "principal": r"arn:aws:iam::[0-9]{12}:user/[A-Za-z0-9+=,.@_/-]{1,512}",
        # The pinned production server's embedded YAML template interpolates
        # this value inside quotes without escaping. Use high-entropy URL-safe
        # tokens rather than accepting characters that can alter that template.
        "password": r"[A-Za-z0-9_-]{32,128}",
        "token": r"[A-Za-z0-9_+/=-]+",
    }
    if kind == "positive_duration":
        # The application rejects a zero deadline at startup; refuse it before promotion.
        return valid_format("duration", value) and re.search(r"[1-9]", value) is not None
    if kind == "address":
        match = re.fullmatch(r"(?:\[[0-9A-Fa-f:]+\]|[A-Za-z0-9.-]+):([0-9]+)", value)
        return bool(match and 1 <= int(match[1]) <= 65535)
    if kind == "bucket" and (".." in value or re.fullmatch(r"[0-9.]+", value)):
        return False
    return kind == "text" or bool(re.fullmatch(patterns[kind], value))


def missing_names(values, selected_providers=()):
    required = {name for name, field in SCHEMA.items() if field.required}
    selections = [values.get(name) for name in ("FINALFM_TEXT_PROVIDER", "FINALFM_SPEECH_PROVIDER")]
    for selected in [*selections, *selected_providers]:
        if selected and selected not in {"auto", "preview", "none"}:
            variable = provider_variable(selected)
            required.add(variable)
    if any(name in values for name in BACKUP_REQUIRED | {"AWS_SESSION_TOKEN"}):
        required |= BACKUP_REQUIRED
    if any(name.startswith("FINALFM_SMTP_") for name in values):
        required |= {"FINALFM_SMTP_ADDR", "FINALFM_SMTP_FROM"}
    if values.get("FINALFM_SMTP_USERNAME") or values.get("FINALFM_SMTP_PASSWORD"):
        required |= {"FINALFM_SMTP_USERNAME", "FINALFM_SMTP_PASSWORD"}
    if values.get("FINALFM_TEMPORAL_ENABLED") == "true":
        required |= {"FINALFM_TEMPORAL_ADDRESS", "FINALFM_TEMPORAL_NAMESPACE"}
    return sorted(name for name in required if not values.get(name))


def validate(values, provider_names=(), allow_missing=False, selected_providers=()):
    allowed = set(SCHEMA) | set(provider_names)
    require(all(re.fullmatch(r"FINALFM_PROVIDER_KEY_[A-Z0-9_]+", name) for name in provider_names),
            "Invalid provider secret registry")
    unknown = sorted(set(values) - allowed)
    require(not unknown, "Unknown secret names: " + ", ".join(unknown))
    for name, value in values.items():
        require(isinstance(value, str) and bool(value) and len(value) <= 16384
                and all(ord(char) >= 32 and ord(char) != 127 for char in value), "Invalid value for " + name)
        require(valid_format(SCHEMA.get(name, Field()).format, value,
                             values.get("FINALFM_ALLOW_PRIVATE_COMPATIBLE_ENDPOINTS") == "true"),
                "Invalid format for " + name)
        if SCHEMA.get(name, Field()).file == "aws-backup-credentials":
            require(not any(char.isspace() for char in value), "Invalid format for " + name)
    missing = missing_names(values, selected_providers)
    require(allow_missing or not missing, "Missing required secret names: " + ", ".join(missing))
    account, arn = values.get("FINALFM_BACKUP_S3_ACCOUNT_ID"), values.get("FINALFM_BACKUP_S3_PRINCIPAL_ARN")
    require(not account or not arn or arn.startswith("arn:aws:iam::" + account + ":"),
            "FINALFM_BACKUP_S3_PRINCIPAL_ARN must match FINALFM_BACKUP_S3_ACCOUNT_ID")
    if values.get("FINALFM_TEMPORAL_ENABLED") == "true" and values.get("FINALFM_TEMPORAL_TLS") == "false":
        host = values.get("FINALFM_TEMPORAL_ADDRESS", "").rsplit(":", 1)[0].strip("[]")
        try:
            loopback = ipaddress.ip_address(host).is_loopback
        except ValueError:
            loopback = host.rstrip(".").lower() == "localhost"
        require(loopback and not values.get("FINALFM_TEMPORAL_API_KEY"),
                "FINALFM_TEMPORAL_TLS must be enabled for remote services or API keys")
    return values


def render(values):
    runtime, credentials, backup = [], [], {}
    single_values = dict.fromkeys(SINGLE_VALUE_FILES)
    for name, value in sorted(values.items()):
        field = SCHEMA.get(name, Field())
        if field.file == "runtime.env":
            runtime.append(name + '="' + value.replace("\\", "\\\\").replace('"', '\\"') + '"\n')
        elif field.file == "aws-backup-credentials":
            credentials.append(field.target + " = " + value + "\n")
        elif field.file in SINGLE_VALUE_FILES:
            single_values[field.file] = value + "\n"
        else:
            backup[field.target] = value
    return {"runtime.env": "".join(runtime),
            "aws-backup-credentials": "[finalfm-backup]\n" + "".join(credentials) if credentials else None,
            "backup-s3.json": json.dumps(backup, sort_keys=True, indent=2) + "\n" if backup else None,
            **single_values}


def environment_value(raw):
    raw = raw.lstrip(" \t\r")
    if not raw:
        return ""
    quote = raw[0] if raw[0] in "\"'" else None
    result, whitespace = [], []
    offset = 1 if quote else 0
    while offset < len(raw):
        char = raw[offset]
        offset += 1
        if quote and char == quote:
            require(not raw[offset:].strip(" \t\r"), "Unsupported runtime environment quoting")
            return "".join(result)
        if char == "\\" and quote != "'":
            require(offset < len(raw), "Multiline runtime environment values are unsupported")
            following = raw[offset]
            offset += 1
            result.extend(whitespace)
            whitespace.clear()
            if quote == '"' and following not in '\\"`$':
                result.append("\\")
            result.append(following)
        elif not quote and char in " \t\r":
            whitespace.append(char)
        else:
            result.extend(whitespace)
            whitespace.clear()
            result.append(char)
    require(not quote, "Multiline runtime environment values are unsupported")
    return "".join(result)


def parse_files(files):
    require(set(LEGACY_FILES) <= set(files) <= set(FILES), "Use the exact deployment secrets files")
    result = {}
    runtime = files["runtime.env"]
    require(isinstance(runtime, str) and len(runtime.encode()) <= MAX_BYTES, "Missing or oversized runtime.env")
    for line in runtime.splitlines():
        if not line.strip() or line.lstrip().startswith(("#", ";")):
            continue
        match = re.fullmatch(r"([A-Z][A-Z0-9_]*)=(.*)", line)
        require(match, "Invalid runtime environment format")
        name, raw = match.groups()
        require(name not in result, "Duplicate runtime environment assignment")
        result[name] = environment_value(raw)
    for filename in FILES[1:]:
        raw = files.get(filename)
        if raw is None:
            continue
        require(isinstance(raw, str) and len(raw.encode()) <= MAX_BYTES, "Invalid managed secret file")
        if filename in SINGLE_VALUE_FILES:
            result[SINGLE_VALUE_FILES[filename]] = single_value(raw, filename)
            continue
        if filename == "aws-backup-credentials":
            parser = configparser.ConfigParser(interpolation=None)
            try:
                parser.read_string(raw)
            except configparser.Error:
                raise SecretError("Invalid backup credential format") from None
            require(parser.sections() == ["finalfm-backup"] and not parser.defaults(), "Invalid backup credential profile")
            values = dict(parser["finalfm-backup"])
        else:
            try:
                values = json.loads(raw)
            except (ValueError, TypeError):
                raise SecretError("Invalid backup configuration JSON") from None
            require(isinstance(values, dict), "Invalid backup configuration fields")
        mapping = {field.target: name for name, field in SCHEMA.items() if field.file == filename}
        require(not set(values) - set(mapping), "Unknown backup configuration fields")
        result.update((mapping[key], value) for key, value in values.items())
    return result


def single_value(raw, filename):
    label = "Temporal password" if filename == TEMPORAL_PASSWORD_FILE else "Cloudflare tunnel token"
    require(isinstance(raw, str) and 1 < len(raw.encode()) <= MAX_BYTES
            and raw.endswith("\n") and raw.count("\n") == 1, "Invalid " + label + " file format")
    return raw[:-1]
