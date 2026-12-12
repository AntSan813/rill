#!/usr/bin/env python3
"""Prepare an Ubuntu host, without application data, releases, secrets or schemas."""

import argparse
from dataclasses import dataclass, field
import grp
import hashlib
from ipaddress import ip_network
import json
import os
from pathlib import Path
import pwd
import re
import shlex
import shutil
import stat
import subprocess
import sys
import tempfile

import host_description
import slot_state
from host_tools import HOST_TOOLS, OPERATOR_TOOLS, TOOL_FILES, install_order


UNITS = ('finalfm@.service', 'finalfm-reconcile.service', 'finalfm-backup.service', 'finalfm-backup.timer',
         'finalfm-health.service', 'finalfm-health.timer', 'finalfm-s3-backup.service',
         'finalfm-s3-backup.timer', 'cloudflared.service', 'temporal/rill-temporal.service')
TEMPORAL_FILES = ('compose.yaml', 'compose.env.example', 'dynamicconfig.yaml', 'images.json',
                  'start-server.sh', 'admin.sh', 'schema.sh', 'backup.sh')
SOURCE_FILES = ('bootstrap_host.py', *TOOL_FILES, *UNITS,
                *(f'temporal/{name}' for name in TEMPORAL_FILES),
                'nginx-tunnel.conf.example', 'nginx-reconcile.conf', 'aws-cli-public-key.asc')
BASE_PACKAGES = ('nginx', 'python3', 'curl', 'util-linux', 'procps', 'ca-certificates',
                 'unattended-upgrades', 'ufw', 'gnupg', 'unzip', 'groff', 'less')
DOCKER_PACKAGES = {'docker-ce-cli': '29.9.1', 'docker-ce': '29.9.1',
                   'containerd.io': '', 'docker-buildx-plugin': '', 'docker-compose-plugin': '5.6.0'}
AWS_FINGERPRINT = 'FB5DB77FD5C118B80511ADA8A6310ACC4672475C'
SWAP_BYTES = 2 * 1024**3
CONVERGENCE_PASSES = 3
NGINX_LISTENERS = frozenset({'127.0.0.1:80', '[::1]:80'})


class BootstrapError(RuntimeError):
    pass


@dataclass(frozen=True)
class Host:
    name: str
    ingress: str
    public_origin: str = os.environ.get('FINALFM_PUBLIC_ORIGIN', 'https://rill.example')
    deploy_user: str = 'ubuntu'

    def description(self):
        return host_description.validate(dict(name=self.name, ingress=self.ingress, public_origin=self.public_origin))


@dataclass(frozen=True)
class Action:
    kind: str
    target: str
    args: tuple = ()
    content: bytes = b''
    mode: int = 0
    owner: str = 'root'
    group: str = 'root'

    def describe(self):
        suffix = ' ' + ' '.join(self.args) if self.args else ''
        if self.kind in ('file', 'directory', 'lock', 'initialize-upstream'):
            suffix += f' ({self.owner}:{self.group} {self.mode:04o})'
        return self.kind + ' ' + self.target + suffix


@dataclass
class State:
    # Only observation lives here. No receipt can conceal a changed resource.
    users: dict = field(default_factory=dict)  # name -> uid, gid, home, shell
    groups: dict = field(default_factory=dict)
    members: dict = field(default_factory=dict)
    satisfied: frozenset = frozenset()
    os_id: str = 'ubuntu'
    os_version: str = '24.04'
    architecture: str = 'amd64'
    live_slot: str | None = None


def require(value, message):
    if not value:
        raise BootstrapError(message)


def read_sources(directory):
    result = {}
    for name in SOURCE_FILES:
        path = directory / name
        require(path.is_file() and not path.is_symlink(), 'Missing real bootstrap source: ' + name)
        result[name] = path.read_bytes()
    return result


def free_system_id(used):
    value = next((uid for uid in range(998, 99, -1) if uid not in used), None)
    require(value is not None, 'No free system account ID below 999')
    return value


def validate_temporal(compose):
    # These checked-in YAML files intentionally use the simple, quoted port
    # list form. Refuse a changed binding before any Docker command is possible.
    in_ports = False
    ports = []
    for line in compose.decode().splitlines():
        if line.strip() == 'ports:':
            in_ports = True
        elif in_ports and line.startswith('      - '):
            ports.append(line.strip()[2:].strip('"\''))
        elif in_ports and line.strip() and not line.lstrip().startswith('#'):
            in_ports = False
    require(len(re.findall(r'^\s*ports:', compose.decode(), re.M)) == 2
            and len(ports) == 2 and all(port.startswith('127.0.0.1:') for port in ports),
            'Temporal published ports must be loopback only')
    images = re.findall(r'^    image: (\S+)$', compose.decode(), re.M)
    require(len(images) == 4 and all(re.fullmatch(r'[^\s]+@sha256:[a-f0-9]{64}', image) for image in images),
            'Temporal requires four digest-pinned images')
    return images


def render_nginx(host, template):
    origin = host.description()['public_origin']
    from urllib.parse import urlsplit
    url = urlsplit(origin)
    require(url.port in (None, 443), 'Tunnel ingress requires the standard public HTTPS port')
    require(re.fullmatch(r'[A-Za-z0-9](?:[A-Za-z0-9.-]*[A-Za-z0-9])?', url.hostname),
            'Tunnel ingress requires a DNS hostname')
    text = template.decode().replace('server_name rill.example;', 'server_name ' + url.hostname + ';')
    listens = re.findall(r'^\s*listen ([^;]+);', text, re.M)
    require(listens == ['127.0.0.1:80 default_server', '[::1]:80 default_server'],
            'Tunnel nginx listeners must be loopback only')
    require('proxy_set_header X-Real-IP $http_cf_connecting_ip;' in text
            and 'proxy_set_header X-Forwarded-For $http_cf_connecting_ip;' in text
            and 'proxy_set_header X-Forwarded-Proto https;' in text, 'Tunnel nginx requires Cloudflare proxy headers')
    require('include /etc/nginx/rill-upstream.conf;' in text
            and 'proxy_pass http://rill_app;' in text
            and 'proxy_next_upstream off;' in text, 'Tunnel nginx requires the managed slot upstream without retries')
    return text.encode()


def requirements(host, state, sources):
    description = host.description()
    require(state.live_slot is None or state.live_slot in slot_state.PORTS, 'Unrecognized live slot')
    require((state.os_id, state.os_version, state.architecture) == ('ubuntu', '24.04', 'amd64'),
            'Bootstrap supports Ubuntu 24.04 amd64 only')
    require('ubuntu' in state.users and state.users['ubuntu'][1] == 1000
            and state.groups.get('ubuntu') == 1000, 'ubuntu must have primary GID 1000 (Temporal secret access)')
    require(re.fullmatch(r'[a-z][a-z0-9-]*', host.deploy_user) and host.deploy_user in state.users,
            'Deploy user must already exist')
    for name in SOURCE_FILES:
        require(name in sources, 'Missing bootstrap source: ' + name)
    app = state.users.get('finalfm')
    require(app is None or app[0] != 999, 'finalfm UID 999 would own Temporal PostgreSQL; migrate that account separately')
    require('finalfm' not in state.members.get('docker', ()), 'The application user must not have Docker membership')
    uid = app[0] if app else free_system_id({user[0] for user in state.users.values()})
    gid = state.groups.get('finalfm', free_system_id(set(state.groups.values())))
    require(app is None or app[1] == gid, 'finalfm must use its own primary group')
    operator_gid = state.groups.get('rill-operator', free_system_id(set(state.groups.values()) | {gid}))
    images = validate_temporal(sources['temporal/compose.yaml'])
    actions = []

    def add(kind, target, *args, **kwargs):
        actions.append(Action(kind, target, tuple(args), **kwargs))

    def file(path, content, mode=0o644, owner='root', group='root', kind='file'):
        add(kind, path, content=content, mode=mode, owner=owner, group=group)

    # Upgrade the boot boundary before replacing the promoter or application
    # template: no old slot boot link may outlive its removed admission check.
    # Legacy keeps its boot enablement until explicit adoption commits.
    add('remove', '/etc/systemd/system/finalfm.service.d/20-rill-reconcile.conf')
    for slot in slot_state.PORTS:
        add('disable-boot', 'finalfm@' + slot + '.service')
    # Account IDs are explicit so useradd cannot allocate PostgreSQL's UID 999.
    add('group', 'finalfm', str(gid))
    add('user', 'finalfm', str(uid), str(gid), '/var/lib/finalfm', '/usr/sbin/nologin')
    add('group', 'rill-operator', str(operator_gid))
    add('member', host.deploy_user + ':rill-operator')
    for path, mode, owner, group in (
            ('/srv/finalfm', 0o755, 'root', 'root'),
            ('/srv/finalfm/releases', 0o755, 'root', 'root'),
            ('/srv/finalfm/artifacts', 0o700, 'root', 'root'),
            ('/srv/finalfm/ops', 0o755, 'root', 'root'),
            ('/srv/finalfm/selections', 0o755, 'root', 'root'),
            ('/srv/finalfm/slots', 0o755, 'root', 'root'),
            ('/etc/finalfm', 0o755, 'root', 'root'),
            ('/etc/finalfm/secrets', 0o700, 'root', 'root'),
            ('/var/lib/finalfm', 0o700, 'finalfm', 'finalfm'),
            ('/var/lib/finalfm-secrets', 0o700, 'finalfm', 'finalfm'),
            ('/var/lib/finalfm-ops', 0o750, 'root', 'finalfm'),
            ('/var/backups/finalfm', 0o700, 'root', 'root'),
            ('/var/lib/finalfm-export', 0o750, 'root', 'ubuntu'),
            ('/srv/finalfm-temporal', 0o755, 'root', 'root'),
            ('/etc/finalfm-temporal', 0o700, 'root', 'root'),
            ('/var/lib/finalfm-temporal', 0o700, 'root', 'root'),
            ('/var/lib/finalfm-temporal/postgres', 0o700, '999', '1000'),
            ('/etc/apt/keyrings', 0o755, 'root', 'root'),
            ('/etc/systemd/journald.conf.d', 0o755, 'root', 'root')):
        add('directory', path, mode=mode, owner=owner, group=group)
    file('/var/lib/finalfm-ops/maintenance.lock', b'', 0o660, 'root', 'finalfm', kind='lock')
    for source in install_order(sources):
        file('/srv/finalfm/ops/' + TOOL_FILES[source], sources[source], 0o755)
    file('/etc/finalfm/host.json', (json.dumps(description, sort_keys=True) + '\n').encode())
    for slot, port in slot_state.PORTS.items():
        file('/etc/finalfm/' + slot + '.env', ('FINALFM_SLOT_PORT=' + str(port) + '\n').encode())
    for package in BASE_PACKAGES:
        add('package', package)
    add('repository-key', '/etc/apt/keyrings/docker.asc', 'https://download.docker.com/linux/ubuntu/gpg', mode=0o644)
    file('/etc/apt/sources.list.d/docker.sources', b'Types: deb\nURIs: https://download.docker.com/linux/ubuntu\nSuites: noble\nComponents: stable\nArchitectures: amd64\nSigned-By: /etc/apt/keyrings/docker.asc\n')
    add('repository-key', '/etc/apt/keyrings/cloudflare-main.gpg', 'https://pkg.cloudflare.com/cloudflare-main.gpg', mode=0o644)
    file('/etc/apt/sources.list.d/cloudflared.list', b'deb [arch=amd64 signed-by=/etc/apt/keyrings/cloudflare-main.gpg] https://pkg.cloudflare.com/cloudflared any main\n')
    for package, version in DOCKER_PACKAGES.items():
        add('package', package, *((version,) if version else ()))
    add('package', 'cloudflared')
    add('aws-cli', '/usr/local/bin/aws', content=sources['aws-cli-public-key.asc'])
    file('/etc/apt/apt.conf.d/20auto-upgrades', b'APT::Periodic::Update-Package-Lists "1";\nAPT::Periodic::Unattended-Upgrade "1";\n')
    for name in TEMPORAL_FILES:
        if name != 'compose.env.example':
            file('/srv/finalfm-temporal/' + name, sources['temporal/' + name], 0o755 if name.endswith('.sh') else 0o644)
    file('/etc/finalfm-temporal/compose.env', sources['temporal/compose.env.example'], 0o600)
    for unit in UNITS:
        file('/etc/systemd/system/' + Path(unit).name, sources[unit])
    directory = '/etc/systemd/system/nginx.service.d'
    add('directory', directory, mode=0o755)
    file(directory + '/20-rill-reconcile.conf', sources['nginx-reconcile.conf'])
    # Bootstrap seeds an empty host only. Reconciliation derives subsequent
    # routing from the durable serving selection before nginx starts.
    add('initialize-upstream', str(slot_state.UPSTREAM),
        content=slot_state.upstream_text(state.live_slot or 'blue').encode(), mode=0o644)
    nginx = render_nginx(host, sources['nginx-tunnel.conf.example'])
    file('/etc/nginx/sites-available/rill', nginx)
    add('remove', '/etc/nginx/sites-enabled/default')
    add('remove', '/etc/nginx/sites-available/default')
    add('symlink', '/etc/nginx/sites-enabled/rill', '/etc/nginx/sites-available/rill')
    # Matching disk files after an interrupted run do not establish that
    # running workers loaded them. Record only a successful activation.
    add('nginx', '/var/lib/finalfm-ops/nginx-config.sha256',
        content=(hashlib.sha256(nginx).hexdigest() + '\n').encode(), mode=0o600)
    add('swap', '/swapfile', str(SWAP_BYTES))
    add('fstab', '/swapfile', content=b'/swapfile none swap sw 0 0\n')
    file('/etc/sysctl.d/60-rill-memory.conf', b'vm.swappiness=10\n')
    add('swappiness', '10')
    file('/etc/systemd/journald.conf.d/60-rill.conf', b'[Journal]\nStorage=persistent\nSystemMaxUse=256M\nRuntimeMaxUse=64M\n')
    add('journal', '/var/log/journal')
    add('firewall', 'ssh-only')
    for image in images:
        add('image', image)
    for unit in ('docker.service', 'nginx.service', 'unattended-upgrades.service',
                 'apt-daily.timer', 'apt-daily-upgrade.timer'):
        add('enable', unit)
        add('start', unit)
    # Restore/first-install will start these after data exists. A persistent
    # backup timer can otherwise immediately try to snapshot an empty host.
    for unit in ('finalfm-backup.timer', 'finalfm-health.timer'):
        add('enable', unit)
    add('enable', 'finalfm-reconcile.service')
    add('disable', 'finalfm-s3-backup.timer')
    add('enable', 'cloudflared.service')
    # ConditionPathExists also gates the boot-time start until secrets arrive.
    return actions


def plan(host, state, sources):
    """Pure ordered delta from explicit host policy, source bytes and observations."""
    desired = requirements(host, state, sources)
    missing = {action for action in desired if action not in state.satisfied}
    if any(action.target.startswith('/etc/nginx/') for action in missing):
        missing.update(action for action in desired if action.kind == 'nginx')
    return [action for action in desired if action in missing]


def run(*argv, **kwargs):
    return subprocess.check_output(argv, text=True, stdin=subprocess.DEVNULL, timeout=kwargs.pop('timeout', 120), **kwargs).strip()


def succeeds(*argv):
    try:
        run(*argv, stderr=subprocess.DEVNULL)
        return True
    except (OSError, subprocess.CalledProcessError):
        return False


def ids(action):
    uid = int(action.owner) if action.owner.isdigit() else pwd.getpwnam(action.owner).pw_uid
    gid = int(action.group) if action.group.isdigit() else grp.getgrnam(action.group).gr_gid
    return uid, gid


def metadata_matches(path, action, kind):
    try:
        info = path.lstat()
        return (kind(info.st_mode) and (info.st_uid, info.st_gid) == ids(action)
                and stat.S_IMODE(info.st_mode) == action.mode)
    except (FileNotFoundError, KeyError):
        return False


def package_version_matches(actual, wanted):
    return actual.split(':')[-1].split('-')[0] == wanted


def is_satisfied(action, state):
    kind, path = action.kind, Path(action.target)
    if kind in ('file', 'directory', 'lock', 'repository-key'):
        match = metadata_matches(path, action, stat.S_ISDIR if kind == 'directory' else stat.S_ISREG)
        return match and (kind in ('directory', 'lock') or (bool(path.stat().st_size) if kind == 'repository-key' else path.read_bytes() == action.content))
    if kind == 'initialize-upstream':
        if not path.exists() and not path.is_symlink():
            return False
        require(metadata_matches(path, action, stat.S_ISREG), 'Unsafe managed nginx upstream file')
        require(path.read_text() in {slot_state.upstream_text(slot) for slot in slot_state.PORTS},
                'Unrecognized nginx upstream; inspect it before bootstrap')
        return True
    if kind == 'group':
        return state.groups.get(action.target) == int(action.args[0])
    if kind == 'user':
        return state.users.get(action.target) == (int(action.args[0]), int(action.args[1]), *action.args[2:])
    if kind == 'member':
        user, group = action.target.split(':')
        return user in state.members.get(group, ()) or state.users[user][1] == state.groups.get(group)
    if kind == 'symlink':
        return path.is_symlink() and os.readlink(path) == action.args[0]
    if kind == 'remove':
        return not path.exists() and not path.is_symlink()
    if kind == 'package':
        try:
            value = run('dpkg-query', '-W', '-f=${Status}\t${Version}', action.target, stderr=subprocess.DEVNULL)
            status, version = value.split('\t')
            return status == 'install ok installed' and (not action.args or package_version_matches(version, action.args[0]))
        except (OSError, ValueError, subprocess.CalledProcessError):
            return False
    if kind == 'aws-cli':
        return path.exists() and run(str(path), '--version').startswith('aws-cli/2.')
    if kind == 'nginx':
        return (metadata_matches(path, action, stat.S_ISREG) and path.read_bytes() == action.content
                and succeeds('systemctl', 'is-active', '--quiet', 'nginx.service')
                and http_listeners() == NGINX_LISTENERS)
    if kind == 'fstab':
        return any(re.match(r'^\s*/swapfile\s+\S+\s+swap\s+', line) for line in Path('/etc/fstab').read_text().splitlines())
    if kind == 'swap':
        if path.is_symlink():
            raise BootstrapError('The swapfile must not be linked')
        if not path.exists():
            return False
        require(path.is_file() and path.stat().st_size == SWAP_BYTES, 'Existing /swapfile must be a 2 GiB regular swapfile')
        require(run('blkid', '-p', '-s', 'TYPE', '-o', 'value', str(path)) == 'swap', 'Existing /swapfile is not formatted swap; inspect it manually')
        return metadata_matches(path, Action('swap', str(path), mode=0o600), stat.S_ISREG) and str(path) in run('swapon', '--show=NAME', '--noheadings', '--raw').splitlines()
    if kind == 'swappiness':
        return Path('/proc/sys/vm/swappiness').read_text().strip() == action.target
    if kind == 'journal':
        return path.is_dir() and bool(list(path.glob('*/*.journal')))
    if kind == 'firewall':
        if not shutil.which('ufw'):
            return False
        status, rules = firewall_status()
        return ('Status: active' in status and 'Default: deny (incoming), allow (outgoing)' in status
                and set(rules) == SSH_RULES and len(rules) == 2 and ufw_ipv6_enabled()
                and global_ipv6_outbound_rules(status)[:1] == [IPV6_EGRESS_REJECT])
    if kind == 'image':
        return succeeds('docker', 'image', 'inspect', action.target)
    if kind == 'disable-boot':
        # Static units can make is-enabled succeed despite having no boot
        # links. Running slots need no stop as part of bootstrap upgrades.
        return run('systemctl', 'show', '--property=UnitFileState', '--value', action.target) in {
            '', 'static', 'disabled', 'masked', 'masked-runtime'}
    if kind in ('enable', 'disable', 'start'):
        if kind == 'start':
            return succeeds('systemctl', 'is-active', '--quiet', action.target)
        enabled = succeeds('systemctl', 'is-enabled', '--quiet', action.target)
        return enabled if kind == 'enable' else not enabled and not succeeds('systemctl', 'is-active', '--quiet', action.target)
    return False


SSH_RULES = {'22/tcp ALLOW IN Anywhere', '22/tcp (v6) ALLOW IN Anywhere (v6)'}
IPV6_EGRESS_REJECT = '2000::/3 REJECT OUT Anywhere'


def global_ipv6_destination(address):
    try:
        network = ip_network(address, strict=False)
    except ValueError:
        return True  # Anywhere, port/application rules and ambiguous forms.
    return network.version == 6 and network.overlaps(ip_network('2000::/3'))


def global_ipv6_outbound_rules(status):
    """Ordered user rules that could match a global IPv6 destination."""
    result = []
    for line in status.splitlines():
        rule = ' '.join(line.split())
        if not re.search(r'\b(?:ALLOW|DENY|REJECT|LIMIT) OUT\b', rule):
            continue
        destination = rule.split()[0]
        if '(v6)' not in rule and ':' not in destination:
            continue
        if global_ipv6_destination(destination):
            result.append(rule.replace(' (v6)', ''))
    return result


def saved_global_ipv6_outbound_rules(added):
    """Conservative overlap inspection; `show added` does not prove rule order."""
    result = []
    for line in added:
        words = shlex.split(line)
        if len(words) < 3 or words[0] != 'ufw' or words[1] not in ('allow', 'deny', 'reject', 'limit') or words[2] != 'out':
            continue
        if 'comment' in words:
            words = words[:words.index('comment')]
        addresses = {word: words[index + 1] for index, word in enumerate(words[:-1]) if word in ('from', 'to')}
        try:
            if ip_network(addresses.get('from', '::/0'), strict=False).version == 4:
                continue
        except ValueError:
            pass
        if global_ipv6_destination(addresses.get('to', '::/0')):
            result.append((line, words == ['ufw', 'reject', 'out', 'to', '2000::/3']))
    return result


def ufw_ipv6_enabled():
    try:
        defaults = Path('/etc/default/ufw').read_text()
    except FileNotFoundError:
        return False
    values = re.findall(r'^\s*IPV6\s*=(.*)$', defaults, re.M)
    return len(values) == 1 and values[0].strip() in ('yes', '"yes"', "'yes'")


def firewall_status():
    status = run('ufw', 'status', 'verbose')
    rules = [' '.join(line.split()) for line in status.splitlines()
             if re.search(r'\b(?:ALLOW|LIMIT)\s+(?:IN|FWD)\b', line)]
    extra = [rule for rule in rules if rule not in SSH_RULES]
    if 'Status: inactive' in status:
        # Inactive status hides saved rules. Never enable unexpected allowances
        # as part of repair, even briefly, or reset operator firewall policy.
        added = run('ufw', 'show', 'added').splitlines()
        extra.extend(line for line in added
                     if re.match(r'^ufw (?:route )?(?:allow|limit)\b', line)
                     and not re.match(r'^ufw (?:allow|limit) out\b', line)
                     and line not in {'ufw allow 22/tcp', 'ufw allow in 22/tcp'})
        outgoing = saved_global_ipv6_outbound_rules(added)
        shadows = [rule for rule, exact_reject in outgoing if not exact_reject]
        require(not any(exact_reject for _, exact_reject in outgoing) or not shadows,
                'Cannot establish IPv6 rejection order while UFW is inactive: ' + '; '.join(shadows) +
                '; inspect and order the saved rules deliberately before bootstrap')
    require(not extra, 'Unexpected inbound allowances: ' + '; '.join(extra) + '; remove them deliberately before bootstrap')
    return status, rules


def http_listeners():
    """Local addresses with a TCP listener on port 80, as `ss` reports them."""
    lines = run('ss', '-Hltn', 'sport = :80').splitlines()
    return frozenset(line.split()[3] for line in lines if line.strip())


def observe(host, sources):
    """Read-only target inspection, also used by --check; never apt update/pull."""
    release = dict(line.split('=', 1) for line in Path('/etc/os-release').read_text().splitlines() if '=' in line)
    users = {user.pw_name: (user.pw_uid, user.pw_gid, user.pw_dir, user.pw_shell) for user in pwd.getpwall()}
    groups = grp.getgrall()
    try:
        current_slot = slot_state.live_slot()
    except ValueError as error:
        raise BootstrapError(str(error)) from None
    state = State(users=users, groups={group.gr_name: group.gr_gid for group in groups},
                  members={group.gr_name: frozenset(group.gr_mem) for group in groups},
                  os_id=release.get('ID', '').strip('"'), os_version=release.get('VERSION_ID', '').strip('"'),
                  architecture=run('dpkg', '--print-architecture'), live_slot=current_slot)
    state.satisfied = frozenset(action for action in requirements(host, state, sources) if is_satisfied(action, state))
    return state


def write_file(action):
    path = Path(action.target)
    require(not path.is_symlink(), 'Refusing linked managed file: ' + str(path))
    uid, gid = ids(action)
    descriptor, name = tempfile.mkstemp(prefix='.rill-bootstrap-', dir=path.parent)
    try:
        with os.fdopen(descriptor, 'wb') as stream:
            os.fchown(stream.fileno(), uid, gid)
            os.fchmod(stream.fileno(), action.mode)
            stream.write(action.content)
            stream.flush()
            os.fsync(stream.fileno())
        os.replace(name, path)
    finally:
        Path(name).unlink(missing_ok=True)


def initialize_upstream(action):
    """Publish a complete initial include without replacing a promoter switch."""
    path = Path(action.target)
    if is_satisfied(action, State()):
        return
    descriptor, temporary = tempfile.mkstemp(prefix='.rill-upstream-', dir=path.parent)
    try:
        with os.fdopen(descriptor, 'wb') as stream:
            os.fchown(stream.fileno(), *ids(action))
            os.fchmod(stream.fileno(), action.mode)
            stream.write(action.content)
            stream.flush()
            os.fsync(stream.fileno())
        try:
            os.link(temporary, path)
        except FileExistsError:
            # A concurrent promoter wins over the bootstrap's earlier plan.
            require(is_satisfied(action, State()), 'Unsafe managed nginx upstream file')
        directory = os.open(path.parent, os.O_RDONLY | os.O_DIRECTORY)
        try:
            os.fsync(directory)
        finally:
            os.close(directory)
    finally:
        Path(temporary).unlink(missing_ok=True)


def download(url, target):
    run('curl', '--fail', '--silent', '--show-error', '--location', '--proto', '=https',
        '--proto-redir', '=https', '--connect-timeout', '15', '--max-time', '300', '--output', str(target), url, timeout=320)


def install_aws(key, directory):
    """Verify with an isolated, pinned AWS key before extracting or executing."""
    key_path = directory / 'aws-key.asc'
    key_path.write_bytes(key)
    home = directory / 'gnupg'
    home.mkdir(mode=0o700)
    gpg = ('gpg', '--batch', '--no-options', '--homedir', str(home))
    run(*gpg, '--import', str(key_path))
    fingerprints = run(*gpg, '--with-colons', '--fingerprint', '--list-keys')
    require([line.split(':')[9] for line in fingerprints.splitlines() if line.startswith('fpr:')] == [AWS_FINGERPRINT],
            'Unexpected AWS CLI signing key')
    archive, signature = directory / 'awscliv2.zip', directory / 'awscliv2.zip.sig'
    download('https://awscli.amazonaws.com/awscli-exe-linux-x86_64.zip', archive)
    download('https://awscli.amazonaws.com/awscli-exe-linux-x86_64.zip.sig', signature)
    run(*gpg, '--verify', str(signature), str(archive))
    run('unzip', '-q', str(archive), '-d', str(directory))
    run(str(directory / 'aws/install'), '--bin-dir', '/usr/local/bin', '--install-dir', '/usr/local/aws-cli', '--update', timeout=300)
    require(run('/usr/local/bin/aws', '--version').startswith('aws-cli/2.'), 'AWS CLI v2 installation failed')


def apt_packages(actions):
    packages = []
    for action in actions:
        package = action.target
        if action.args:
            versions = run('apt-cache', 'madison', package)
            matches = [line.split('|')[1].strip() for line in versions.splitlines()
                       if len(line.split('|')) == 3 and package_version_matches(line.split('|')[1].strip(), action.args[0])]
            require(matches, 'Required package version unavailable: ' + package + ' ' + action.args[0])
            package += '=' + matches[0]
        packages.append(package)
    run('apt-get', 'install', '--yes', '--no-install-recommends', *packages,
        env=dict(os.environ, DEBIAN_FRONTEND='noninteractive'), timeout=600)


def execute_action(action):
    kind, path = action.kind, Path(action.target)
    if kind == 'group':
        run('groupadd', '--system', '--gid', *action.args, action.target)
    elif kind == 'user':
        uid, gid, home, shell = action.args
        if action.target in {user.pw_name for user in pwd.getpwall()}:
            run('usermod', '--home', home, '--shell', shell, action.target)
        else:
            run('useradd', '--system', '--uid', uid, '--gid', gid, '--home-dir', home,
                '--no-create-home', '--shell', shell, action.target)
    elif kind == 'member':
        user, group = action.target.split(':')
        run('usermod', '--append', '--groups', group, user)
    elif kind == 'directory':
        require(not path.is_symlink(), 'Refusing linked directory: ' + str(path))
        path.mkdir(parents=True, exist_ok=True)
        os.chown(path, *ids(action))
        path.chmod(action.mode)
    elif kind == 'lock':
        # Never replace this inode: services and recovery coordinate on it.
        descriptor = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_NOFOLLOW, action.mode)
        try:
            require(stat.S_ISREG(os.fstat(descriptor).st_mode), 'Maintenance lock must be a regular file')
            os.fchown(descriptor, *ids(action))
            os.fchmod(descriptor, action.mode)
        finally:
            os.close(descriptor)
    elif kind == 'file':
        write_file(action)
    elif kind == 'initialize-upstream':
        initialize_upstream(action)
    elif kind == 'repository-key':
        with tempfile.TemporaryDirectory(prefix='rill-key-') as temporary:
            target = Path(temporary) / 'key'
            download(action.args[0], target)
            require(target.stat().st_size > 0, 'Empty repository signing key')
            write_file(Action('file', str(path), content=target.read_bytes(), mode=0o644))
    elif kind == 'remove':
        path.unlink(missing_ok=True)
    elif kind == 'symlink':
        require(not path.exists() or path.is_symlink(), 'Refusing to replace a real enabled nginx site')
        path.unlink(missing_ok=True)
        path.symlink_to(action.args[0])
    elif kind == 'package':
        apt_packages([action])
    elif kind == 'aws-cli':
        with tempfile.TemporaryDirectory(prefix='rill-aws-') as temporary:
            install_aws(action.content, Path(temporary))
    elif kind == 'nginx':
        run('nginx', '-t')
        if not succeeds('systemctl', 'is-active', '--quiet', 'nginx.service'):
            operation = 'start'
        else:
            # A reload keeps sockets nginx already holds, such as the packaged
            # site's wildcard :80, so changed listeners need a restart.
            operation = 'reload' if http_listeners() == NGINX_LISTENERS else 'restart'
        run('systemctl', operation, 'nginx.service')
        listening = http_listeners()
        require(listening == NGINX_LISTENERS, 'nginx listens on ' + ', '.join(sorted(listening)) +
                ' instead of loopback only; the activation receipt was not written')
        write_file(action)
    elif kind == 'swap':
        if not path.exists():
            descriptor = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600)
            os.close(descriptor)
            run('fallocate', '-l', action.args[0], str(path))
            run('mkswap', str(path))
        os.chown(path, 0, 0)
        path.chmod(0o600)
        if str(path) not in run('swapon', '--show=NAME', '--noheadings', '--raw').splitlines():
            run('swapon', str(path))
    elif kind == 'fstab':
        # Preserve operator options and all unrelated mounts.
        with Path('/etc/fstab').open('ab') as stream:
            stream.write(b'\n' + action.content)
    elif kind == 'swappiness':
        run('sysctl', '-w', 'vm.swappiness=' + action.target)
    elif kind == 'journal':
        path.mkdir(mode=0o2755, exist_ok=True)
        os.chown(path, 0, grp.getgrnam('systemd-journal').gr_gid)
        path.chmod(0o2755)
        run('systemd-tmpfiles', '--create', '--prefix', '/var/log/journal')
        run('journalctl', '--flush')
    elif kind == 'firewall':
        status, _ = firewall_status()
        require(ufw_ipv6_enabled(), 'UFW requires IPV6=yes in /etc/default/ufw before bootstrap')
        outgoing = global_ipv6_outbound_rules(status)
        require(IPV6_EGRESS_REJECT not in outgoing or outgoing[0] == IPV6_EGRESS_REJECT,
                'Global IPv6 rejection is shadowed by earlier outbound rule: ' + (outgoing[0] if outgoing else '') +
                '; order the existing rules deliberately before bootstrap')
        run('ufw', 'default', 'deny', 'incoming')
        run('ufw', 'default', 'allow', 'outgoing')
        run('ufw', 'allow', '22/tcp')
        # Some hosts admit only the VM's IPv4 source. Fail global IPv6 dials
        # promptly without affecting nginx on ::1 or link-local/NDP traffic.
        # prepend, not insert 1: ufw numbers IPv6 rules after IPv4 ones and
        # refuses position 1 for an IPv6-only rule.
        run('ufw', 'prepend', 'reject', 'out', 'to', '2000::/3')
        run('ufw', '--force', 'enable')
        status, _ = firewall_status()
        outgoing = global_ipv6_outbound_rules(status)
        require('Status: active' in status and outgoing[:1] == [IPV6_EGRESS_REJECT],
                'Global IPv6 rejection is missing or shadowed by outbound rule: ' + (outgoing[0] if outgoing else '(missing)'))
    elif kind == 'image':
        run('docker', 'pull', action.target, timeout=600)
    elif kind == 'enable':
        run('systemctl', 'enable', action.target)
    elif kind == 'disable':
        run('systemctl', 'disable', '--now', action.target)
    elif kind == 'disable-boot':
        try:
            run('systemctl', 'disable', action.target)
        except subprocess.CalledProcessError:
            require(run('systemctl', 'show', '--property=LoadState', '--value', action.target) == 'not-found',
                    'Cannot disable old slot boot link: ' + action.target)
    elif kind == 'start':
        run('systemctl', 'start', action.target)
    else:
        raise BootstrapError('Unsupported bootstrap action: ' + kind)


def execute(host, actions):
    require(host.ingress == 'cloudflare-tunnel', 'Unsupported ingress; only cloudflare-tunnel is supported')
    # Invalidate the previous activation before repairing any disk state. An
    # interruption must not let an old matching receipt certify those repairs.
    for action in actions:
        if action.kind == 'nginx':
            Path(action.target).unlink(missing_ok=True)
    apt_updated = False
    daemon_dirty = journal_dirty = False
    remaining = iter(actions)
    pending = next(remaining, None)
    while pending is not None:
        action = pending
        pending = next(remaining, None)
        # Package indexes must include freshly installed signing keys/sources.
        if action.kind == 'package' and not apt_updated:
            run('apt-get', 'update', timeout=600)
            apt_updated = True
        if action.kind == 'package':
            batch = [action]
            while pending is not None and pending.kind == 'package':
                batch.append(pending)
                pending = next(remaining, None)
            for package in batch:
                print('Applying: ' + package.describe(), flush=True)
            # Resolve pinned engine, CLI and Compose in one APT transaction.
            apt_packages(batch)
            continue
        if action.kind in ('image', 'enable', 'disable-boot', 'start', 'nginx'):
            if daemon_dirty:
                run('systemctl', 'daemon-reload')
                daemon_dirty = False
            if action.kind == 'image' and not succeeds('systemctl', 'is-active', '--quiet', 'docker.service'):
                run('systemctl', 'start', 'docker.service')
        print('Applying: ' + action.describe(), flush=True)
        execute_action(action)
        if action.kind == 'repository-key' or (action.kind == 'file' and action.target.startswith('/etc/apt/sources.list.d/')):
            apt_updated = False
        daemon_dirty |= action.kind in ('file', 'remove') and action.target.startswith('/etc/systemd/system/')
        journal_dirty |= action.kind == 'file' and action.target.startswith('/etc/systemd/journald.conf.d/')
    if daemon_dirty:
        run('systemctl', 'daemon-reload')
    if journal_dirty:
        run('systemctl', 'restart', 'systemd-journald.service')
        run('journalctl', '--flush')


def report(host, actions):
    for action in actions:
        print('Planned: ' + action.describe())
    print(f'{len(actions)} planned action(s) for {host.name} ({host.ingress})', flush=True)


def converge(host, sources, passes=CONVERGENCE_PASSES):
    """Apply, re-observe and re-plan until the host matches policy.

    A single plan is computed from the starting state, so files that an
    action creates (nginx's packaged default site appears only when nginx is
    installed) would otherwise survive the run. An empty final plan is also the
    run's proof that the host converged.
    """
    for _ in range(passes):
        actions = plan(host, observe(host, sources), sources)
        report(host, actions)
        if not actions:
            print(f'Converged: {host.name} matches its bootstrap policy')
            return
        execute(host, actions)
    raise BootstrapError(f'Host did not converge after {passes} passes; inspect the repeated actions above')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--name', required=True)
    parser.add_argument('--ingress', required=True, choices=('cloudflare-tunnel',))
    parser.add_argument('--public-origin', default=os.environ.get('FINALFM_PUBLIC_ORIGIN', 'https://rill.example'))
    parser.add_argument('--deploy-user', default='ubuntu')
    parser.add_argument('--source-dir', type=Path, default=Path(__file__).resolve().parent)
    parser.add_argument('--check', action='store_true', help='Read-only inspection and planned actions')
    args = parser.parse_args()
    require(os.geteuid() == 0, 'Run bootstrap_host.py as root (sudo -n python3)')
    host = Host(args.name, args.ingress, args.public_origin, args.deploy_user)
    sources = read_sources(args.source_dir)
    if args.check:
        report(host, plan(host, observe(host, sources), sources))
        return 0
    converge(host, sources)
    return 0


if __name__ == '__main__':
    try:
        raise SystemExit(main())
    except BootstrapError as error:
        raise SystemExit(str(error)) from None
    except (OSError, subprocess.SubprocessError) as error:
        raise SystemExit('Bootstrap failed (' + type(error).__name__ + '); inspect the last action and rerun --check') from None
