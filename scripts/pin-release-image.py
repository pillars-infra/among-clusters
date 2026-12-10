#!/usr/bin/env python3
"""Build-time pinning and package verification; never used by running services."""
import argparse
import io
import re
import tarfile
from pathlib import Path


def pin_values(text, image, digest):
    match = re.search(r'^image:\n(?P<body>(?:[ \t].*\n|\n)*)', text, re.M)
    if not match:
        raise ValueError('missing image block')
    body = match.group('body')
    for key, value in [('repository', image), ('digest', digest)]:
        body, count = re.subn(r'^  ' + key + r':[^\n]*', '  ' + key + ': "' + value + '"', body, flags=re.M)
        if count != 1:
            raise ValueError('image block must have exactly one ' + key)
    return text[:match.start('body')] + body + text[match.end('body'):]


def verify_archive(raw, image, digest):
    with tarfile.open(fileobj=io.BytesIO(raw), mode='r:gz') as archive:
        values = [m for m in archive.getmembers() if m.name.count('/') == 1 and m.name.endswith('/values.yaml')]
        if len(values) != 1:
            raise ValueError('archive needs one root values.yaml')
        chart = values[0].name.split('/')[0]
        if chart in ('among-clusters-hub', 'among-clusters-agent'):
            text = archive.extractfile(values[0]).read().decode()
            if pin_values(text, image, digest) != text:
                raise ValueError(chart + ' does not pin the just-published image')
        if chart == 'among-clusters':
            for child in ('among-clusters-hub', 'among-clusters-agent'):
                name = [m for m in archive.getmembers() if m.name.startswith(chart + '/charts/' + child + '-') and m.name.endswith('.tgz')]
                expanded = [m for m in archive.getmembers() if m.name == chart + '/charts/' + child + '/values.yaml']
                if len(name) + len(expanded) != 1:
                    raise ValueError('missing or duplicate nested ' + child)
                if expanded:
                    text = archive.extractfile(expanded[0]).read().decode()
                    if pin_values(text, image, digest) != text:
                        raise ValueError(child + ' does not pin the just-published image')
                else:
                    verify_archive(archive.extractfile(name[0]).read(), image, digest)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--root', type=Path, default=Path(__file__).resolve().parents[1])
    parser.add_argument('--image', required=True)
    parser.add_argument('--digest', required=True)
    parser.add_argument('--verify-archive', nargs='+', type=Path)
    args = parser.parse_args()
    if not re.fullmatch(r'ghcr\.io/[a-z0-9._-]+/[a-z0-9._-]+', args.image) or not re.fullmatch(r'sha256:[0-9a-f]{64}', args.digest):
        parser.error('expected repository-owned GHCR image and immutable SHA256 digest')
    if args.verify_archive:
        for path in args.verify_archive:
            verify_archive(path.read_bytes(), args.image, args.digest)
    else:
        for chart in ('among-clusters-hub', 'among-clusters-agent'):
            path = args.root / 'charts' / chart / 'values.yaml'
            path.write_text(pin_values(path.read_text(), args.image, args.digest))


if __name__ == '__main__':
    main()
