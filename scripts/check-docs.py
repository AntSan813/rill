#!/usr/bin/env python3
"""Check repository Markdown links and heading anchors without network requests."""

import re
import subprocess
from pathlib import Path
from urllib.parse import unquote, urlsplit

ROOT = Path(__file__).resolve().parents[1]
LINK = re.compile(r'!?\[[^\]\n]*\]\((<[^>]+>|[^\s)]+)(?:\s+"[^"\n]*")?\)')


def prose(path):
    text = path.read_text()
    return re.sub(r'^\s*(`{3,}|~{3,}).*?^\s*\1\s*$', '', text, flags=re.M | re.S)


def anchors(path):
    result, counts = set(), {}
    for heading in re.findall(r'^#{1,6}\s+(.+?)\s*#*\s*$', prose(path), flags=re.M):
        heading = re.sub(r'!?\[([^\]]+)\]\([^)]+\)', r'\1', heading)
        slug = re.sub(r'[^\w\s-]', '', heading.lower()).replace(' ', '-')
        count = counts.get(slug, 0)
        result.add(slug + (f'-{count}' if count else ''))
        counts[slug] = count + 1
    return result


def main():
    names = subprocess.check_output(
        ['git', 'ls-files', '--cached', '--others', '--exclude-standard', '-z'], cwd=ROOT,
    ).decode().split('\0')
    paths = sorted({ROOT/name for name in names if name.endswith('.md') and (ROOT/name).is_file()})
    failures, checked = [], 0
    cached_anchors = {}
    for path in paths:
        for match in LINK.finditer(prose(path)):
            address = urlsplit(match[1].strip('<>'))
            if address.scheme or address.netloc:
                continue
            checked += 1
            target = (path.parent/unquote(address.path)).resolve() if address.path else path
            if not target.is_relative_to(ROOT) or not target.exists():
                failures.append(f'{path.relative_to(ROOT)}: missing local target {match[1]}')
                continue
            if address.fragment and target.suffix == '.md':
                if target not in cached_anchors:
                    cached_anchors[target] = anchors(target)
                if unquote(address.fragment) not in cached_anchors[target]:
                    failures.append(f'{path.relative_to(ROOT)}: missing heading {match[1]}')
    if failures:
        raise SystemExit('\n'.join(failures))
    print(f'Checked {checked} local links in {len(paths)} Markdown files; targets and anchors exist.')


if __name__ == '__main__':
    main()
