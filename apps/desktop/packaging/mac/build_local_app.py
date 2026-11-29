#!/usr/bin/env python3
"""Fork-only: builds Linger.app for this Mac, signed with a keychain identity.

Run after `DESKTOP_VERSION=<version> scripts/ci/desktop-release.sh compile
darwin-arm64` from the repository root. It stages the bundle exactly as
package.py does, then signs it with macOS codesign and the given keychain
identity instead of rcodesign and a .p12, and writes <out>/Linger.app. It
makes no DMG and does not notarize: the bundle is for this Mac, never
downloaded, so Gatekeeper does not ask for a ticket (see FORK.md).

    python3 packaging/mac/build_local_app.py --version <version> \\
        --identity "Developer ID Application: Example (TEAMID)" [--out DIR]

--version must be the DESKTOP_VERSION compile was run with: compile stamps it
into dist/ and restores package.json afterwards.
"""

import argparse
import json
import os
import shutil
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)
import package as P  # noqa: E402

TARGET = "darwin-arm64"
ARCH = "arm64"


def codesign(identity, path, entitlements=None):
    args = ["codesign", "--force", "--sign", identity, "--options", "runtime", "--timestamp=none"]
    if entitlements:
        args += ["--entitlements", entitlements]
    P.run(*args, path)


def depth(path):
    return path.count("/")


def nested_bundles(app):
    """Bundle-relative helper apps and frameworks inside app, deepest first."""
    found = []
    for root, folders, _ in os.walk(app):
        for name in folders:
            if name.endswith((".app", ".framework")):
                found.append(os.path.relpath(os.path.join(root, name), app).replace(os.sep, "/"))
    return sorted(found, key=depth, reverse=True)


def sign_app(app, identity):
    entitlements = os.path.join(HERE, "entitlements.plist")
    node_entitlements = os.path.join(HERE, "node-entitlements.plist")
    # Cua's driver keeps its vendor signature, as package.py leaves it.
    vendor = P.CUA_APP + "/"

    def kept(path):
        return path == P.CUA_APP or path.startswith(vendor)

    # Inner code first: every Mach-O file, then the bundles holding them, then
    # the app, whose signature seals theirs.
    for path in sorted(P.macho_files(app), key=depth, reverse=True):
        if kept(path):
            continue
        javascript = path.startswith("Contents/MacOS/") or ".app/Contents/MacOS/" in path
        chosen = node_entitlements if P.bundled_node(path) else entitlements if javascript else None
        codesign(identity, os.path.join(app, path), chosen)
    for bundle in nested_bundles(app):
        if kept(bundle):
            continue
        chosen = entitlements if bundle.endswith(".app") else None
        codesign(identity, os.path.join(app, bundle), chosen)

    # Signing rewrote the bundled Mach-O files; their manifests are resources
    # the app's signature seals, so record them first.
    native = os.path.join(app, P.NATIVE)
    if os.path.isdir(native):
        P.refresh(native, TARGET, shared_node=os.path.join(app, P.TOOLS_NODE))
    resources = os.path.join(app, P.RESOURCES)
    staged = os.path.join(P.computer_tools.STAGED, TARGET, P.computer_tools.TOOLS)
    for relative in P.CUA_VENDOR_SIGNED:
        shutil.copy2(os.path.join(staged, relative), os.path.join(resources, P.computer_tools.TOOLS, relative))
    P.computer_tools.refresh_signed(resources, kept=P.CUA_VENDOR_SIGNED)
    codesign(identity, app, entitlements)
    P.computer_tools.check(resources, TARGET)
    P.run("codesign", "--verify", "--deep", "--strict", app)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--identity", required=True, help="keychain codesigning identity")
    parser.add_argument("--version", required=True, help="the DESKTOP_VERSION compile used")
    parser.add_argument("--out", default=os.path.join(P.DESKTOP, "out"))
    parser.add_argument("--cache", default=os.path.expanduser("~/.cache/linger-desktop"))
    args = parser.parse_args()
    with open(os.path.join(P.DESKTOP, "package.json")) as source:
        package = json.load(source)
    if not os.path.exists(P.daemon_binary(ARCH)):
        sys.exit("dist/ has no darwin-arm64 daemon; run `desktop-release.sh compile darwin-arm64` first")
    P.check_teamhub(TARGET)
    P.check_runtime(TARGET)
    workdir = tempfile.mkdtemp(prefix="linger-local-app-")
    try:
        _, app = P.stage_app(ARCH, args.version, package["devDependencies"]["electron"].lstrip("^~"),
                             workdir, args.cache)
        sign_app(app, args.identity)
        os.makedirs(args.out, exist_ok=True)
        output = os.path.join(args.out, "Linger.app")
        shutil.rmtree(output, ignore_errors=True)
        # ditto keeps the signatures, extended attributes and symlinks.
        subprocess.run(["ditto", app, output], check=True)
        print(f"{output} {args.version}", flush=True)
    finally:
        shutil.rmtree(workdir, ignore_errors=True)


if __name__ == "__main__":
    main()
