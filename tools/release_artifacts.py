"""Sign and independently verify a release: the Windows installer, the Linux server
bundles the app installs over SSH and, when present, the Linux desktop bundles
(AppImage and deb, both or neither). Never publishes or generates keys.

ARKISM_UPDATE_PUBLIC_KEY is base64 of the complete minisign public-key file,
matching Tauri's public-key encoding. Secret keys are local files; the optional
password comes from ARKISM_UPDATE_SIGNING_PASSWORD and is sent only over stdin.
"""
import argparse
import base64
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import tarfile
import tempfile
from urllib.parse import urlsplit


SIG = ".minisig"
TAURI_MANIFEST = "latest-tauri.json"
SUMS = "SHA256SUMS"
SUMS_SIG = SUMS + SIG
SERVER_ARCHES = ("amd64", "arm64")
SERVER_FILES = {"arkism", "arkism-crew", "memoryd", "memory-principal"}
# Linux desktop bundle name suffix -> the bytes it must start with (ELF for the
# AppImage runtime, an ar archive holding debian-binary first for the deb).
DESKTOP_LINUX = {"amd64.AppImage": b"\x7fELF", "amd64.deb": b"!<arch>\ndebian-binary"}


class ReleaseError(Exception):
    pass


def run_minisign(arguments, password=None):
    try:
        subprocess.run([os.environ.get("MINISIGN", "minisign"), *map(str, arguments)],
                       input=((password or "") + "\n").encode(),
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                       check=True, timeout=120)
    except (OSError, subprocess.SubprocessError) as exc:
        raise ReleaseError("minisign signing or verification failed") from exc


def public_key():
    try:
        data = base64.b64decode(os.environ["ARKISM_UPDATE_PUBLIC_KEY"].strip(), validate=True)
        lines = data.decode("ascii").splitlines()
        raw = base64.b64decode(lines[1], validate=True)
        if len(lines) != 2 or not lines[0].startswith("untrusted comment:") or len(raw) != 42 or raw[:2] != b"Ed":
            raise ValueError()
        return data
    except (KeyError, ValueError, IndexError) as exc:
        raise ReleaseError("a pinned Tauri-encoded minisign public key is required") from exc


def validate(version, feed, channel):
    parts = version.split(".")
    if (len(parts) != 3 or any(not re.fullmatch(r"0|[1-9][0-9]*", p) or int(p) > 2**32-1 for p in parts)
            or channel not in ("stable", "beta")):
        raise ReleaseError("invalid version or channel")
    url = urlsplit(feed)
    if (url.scheme != "https" or not url.hostname or url.username or url.password
            or url.query or url.fragment or feed.endswith("/")):
        raise ReleaseError("an HTTPS feed directory without credentials, query or fragment is required")


def names(version, channel):
    installer = f"Arkism-{version}-setup.exe"
    manifest = "latest.json" if channel == "stable" else "latest-beta.json"
    return installer, manifest, f"Arkism-{version}-windows.sbom.spdx.json"


def server_bundles(version):
    return [f"arkism-server-{version}-linux-{arch}.tar.gz" for arch in SERVER_ARCHES]


def linux_desktop(directory, version):
    """The Linux desktop bundles in the release: both of them, or none (Windows-only release)."""
    found = [f"Arkism_{version}_{suffix}" for suffix in DESKTOP_LINUX]
    present = [name for name in found if (directory / name).exists() or (directory / name).is_symlink()]
    if present and present != found:
        raise ReleaseError("Linux desktop release needs both the AppImage and the deb")
    for name, magic in zip(present, DESKTOP_LINUX.values()):
        require_file(directory / name)
        with (directory / name).open("rb") as source:
            if source.read(len(magic)) != magic:
                raise ReleaseError(f"not a Linux desktop bundle: {name}")
    return present


def check_server_bundle(path):
    # The app's remote installer accepts exactly these regular files (server_update.sh).
    require_file(path)
    try:
        with tarfile.open(path, "r:gz") as tar:
            members = tar.getmembers()
    except (tarfile.TarError, OSError, EOFError) as exc:
        raise ReleaseError(f"unreadable server bundle: {path.name}") from exc
    if sorted(m.name for m in members) != sorted(SERVER_FILES) or not all(m.isreg() for m in members):
        raise ReleaseError(f"server bundle must hold only {sorted(SERVER_FILES)}: {path.name}")


def digest(path):
    with path.open("rb") as source:
        return hashlib.file_digest(source, "sha256").hexdigest()


def require_file(path):
    if path.is_symlink() or not path.is_file() or path.stat().st_size == 0:
        raise ReleaseError(f"missing, empty or linked release input: {path.name}")


def release_output(directory, name):
    if name in (".", "..") or not re.fullmatch(r"[A-Za-z0-9._-]+", name):
        raise ReleaseError("unsafe release output filename")
    path = directory / name
    if path.resolve().parent != directory or path.is_symlink() or (path.exists() and not path.is_file()):
        raise ReleaseError(f"unsafe release output: {name}")
    return path


def write_release_text(directory, name, value, encoding):
    target = release_output(directory, name)
    # Replace the directory entry rather than opening an existing output that
    # could point to a file outside the release directory.
    fd, temporary = tempfile.mkstemp(prefix=".arkism-output-", dir=directory)
    staged = Path(temporary)
    try:
        with os.fdopen(fd, "w", encoding=encoding) as content:
            content.write(value)
        staged.replace(target)
    finally:
        staged.unlink(missing_ok=True)


def verify_signature(path, signature, key, version=None):
    lines = signature.read_text(encoding="ascii").splitlines()
    if len(lines) != 4 or not lines[0].startswith("untrusted comment:") or not lines[2].startswith("trusted comment:"):
        raise ReleaseError("invalid minisign signature envelope")
    run_minisign(["-V", "-H", "-q", "-p", key, "-m", path, "-x", signature])
    # Only authenticated comments may bind the announced file/version.
    if version is not None:
        fields = lines[2].removeprefix("trusted comment: ").split("\t")
        if (fields.count(f"file:{path.name}") != 1 or fields.count(f"version:{version}") != 1
                or sum(f.startswith("file:") for f in fields) != 1
                or sum(f.startswith("version:") for f in fields) != 1):
            raise ReleaseError("signed file or version mismatch")


def sign_file(path, key, version, public):
    signature = release_output(path.parent, path.name + SIG)
    # Modern Tauri recognizes the authenticated `version:` comment field.
    comment = f"file:{path.name}\tversion:{version}"
    with tempfile.TemporaryDirectory(prefix=".arkism-signature-", dir=path.parent) as tmp:
        staged = Path(tmp) / "signature"
        run_minisign(["-S", "-s", key, "-m", path, "-x", staged, "-t", comment],
                     os.environ.get("ARKISM_UPDATE_SIGNING_PASSWORD"))
        verify_signature(path, staged, public, version)
        staged.replace(signature)
    return signature


def check_sbom(path):
    require_file(path)
    try:
        sbom = json.loads(path.read_bytes())
        if not sbom.get("spdxVersion", "").startswith("SPDX-") or not sbom.get("packages"):
            raise ValueError()
    except (ValueError, AttributeError) as exc:
        raise ReleaseError("a nonempty Syft SPDX SBOM is required") from exc


def sign(directory, version, feed, channel, key):
    validate(version, feed, channel)
    directory = directory.resolve(strict=True)
    installer, manifest, sbom = names(version, channel)
    key = Path(key).resolve(strict=True)
    if key.is_relative_to(directory):
        raise ReleaseError("private signing key must be outside the release directory")
    if os.name != "nt" and key.stat().st_mode & 0o077:
        raise ReleaseError("private signing key must have mode 0600")
    require_file(directory / installer)
    check_sbom(directory / sbom)
    for bundle in server_bundles(version):
        check_server_bundle(directory / bundle)
    desktop = linux_desktop(directory, version)
    with tempfile.TemporaryDirectory(prefix="arkism-verify-key-") as tmp:
        public = Path(tmp) / "public.key"
        public.write_bytes(public_key())
        signature = sign_file(directory / installer, key, version, public)
        wrapped = base64.b64encode(signature.read_bytes()).decode("ascii")
        write_release_text(directory, installer + ".sig", wrapped + "\n", "ascii")
        checksum = digest(directory / installer)
        write_release_text(directory, installer + ".sha256", f"{checksum}  {installer}\n", "ascii")
        document = {"version": version, "file": installer, "sha256": checksum, "channel": channel, "signature": wrapped}
        write_release_text(directory, manifest, json.dumps(document, separators=(",", ":")) + "\n", "utf-8")
        # The same installer and .sig work with tauri-plugin-updater. Its static
        # manifest has a different layout, provided explicitly for migration.
        tauri = {"version": version, "platforms": {"windows-x86_64": {
            "url": f"{feed}/{installer}", "signature": wrapped}}}
        write_release_text(directory, TAURI_MANIFEST, json.dumps(tauri, separators=(",", ":")) + "\n", "utf-8")
        for name in (manifest, TAURI_MANIFEST, sbom, *server_bundles(version), *desktop):
            sign_file(directory / name, key, version, public)
        files = sorted(p for p in directory.iterdir() if p.name not in (SUMS, SUMS_SIG))
        for path in files:
            require_file(path)
            if not re.fullmatch(r"[A-Za-z0-9._-]+", path.name):
                raise ReleaseError("unsafe release filename")
        write_release_text(directory, SUMS, "".join(f"{digest(p)}  {p.name}\n" for p in files), "ascii")
        sign_file(directory / SUMS, key, version, public)
    verify(directory, version, feed, channel)


def verify_inventory(directory, required, public, version):
    for name in required | {SUMS, SUMS_SIG}:
        require_file(directory / name)
    if {p.name for p in directory.iterdir()} != required | {SUMS, SUMS_SIG}:
        raise ReleaseError("unexpected release assets")
    verify_signature(directory / SUMS, directory / SUMS_SIG, public, version)
    sums = {}
    for line in (directory / SUMS).read_text(encoding="ascii").splitlines():
        match = re.fullmatch(r"([0-9a-f]{64}) {2}([A-Za-z0-9._-]+)", line)
        if not match or match[2] in sums:
            raise ReleaseError("invalid or duplicate checksum entry")
        sums[match[2]] = match[1]
    if set(sums) != required:
        raise ReleaseError("checksum inventory is incomplete")
    for name, expected in sums.items():
        if digest(directory / name) != expected:
            raise ReleaseError(f"checksum mismatch: {name}")
    return sums


def verify(directory, version, feed, channel):
    validate(version, feed, channel)
    installer, manifest, sbom = names(version, channel)
    required = {installer, installer + ".sha256", installer + SIG, installer + ".sig",
                manifest, manifest + SIG, TAURI_MANIFEST, TAURI_MANIFEST + SIG,
                sbom, sbom + SIG}
    for bundle in server_bundles(version):
        required |= {bundle, bundle + SIG}
    desktop = linux_desktop(directory.resolve(strict=True), version)
    for bundle in desktop:
        required |= {bundle, bundle + SIG}
    # Provenance (a Sigstore bundle; the .intoto.jsonl name is what OpenSSF
    # Scorecard recognizes), when present, is checked by `gh attestation verify` in CI and
    # is signed into SHA256SUMS too. Never accept arbitrary extra release assets.
    if (directory / "provenance.intoto.jsonl").exists():
        required.add("provenance.intoto.jsonl")
    with tempfile.TemporaryDirectory(prefix="arkism-verify-key-") as tmp:
        public = Path(tmp) / "public.key"
        public.write_bytes(public_key())
        sums = verify_inventory(directory, required, public, version)
        for name in (installer, manifest, TAURI_MANIFEST, sbom, *server_bundles(version), *desktop):
            verify_signature(directory / name, directory / (name + SIG), public, version)
        document = json.loads((directory / manifest).read_bytes())
        signature = base64.b64encode((directory / (installer + SIG)).read_bytes()).decode("ascii")
        if document != {"version": version, "file": installer, "sha256": sums[installer], "channel": channel, "signature": signature}:
            raise ReleaseError("signed manifest does not describe the release")
        if (directory / (installer + ".sig")).read_text(encoding="ascii").strip() != signature:
            raise ReleaseError("Tauri signature wrapper mismatch")
        tauri = json.loads((directory / TAURI_MANIFEST).read_bytes())
        if tauri != {"version": version, "platforms": {"windows-x86_64": {
                "url": f"{feed}/{installer}", "signature": signature}}}:
            raise ReleaseError("Tauri manifest does not describe the release")
        check_sbom(directory / sbom)
        for bundle in server_bundles(version):
            check_server_bundle(directory / bundle)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("mode", choices=("sign", "verify", "check-key"))
    parser.add_argument("--directory", type=Path)
    parser.add_argument("--version")
    parser.add_argument("--feed")
    parser.add_argument("--channel", choices=("stable", "beta"), default="stable")
    parser.add_argument("--key", type=Path)
    args = parser.parse_args()
    try:
        if args.mode == "check-key":
            public_key()
        elif not all((args.directory, args.version, args.feed)):
            parser.error("--directory, --version and --feed are required")
        elif args.mode == "sign":
            if args.key:
                sign(args.directory, args.version, args.feed, args.channel, args.key)
            else:
                # Environment-protected GitHub signing job only. The build job
                # has no access to this secret; deletion also runs on failure.
                secret = os.environ.pop("ARKISM_UPDATE_SIGNING_KEY", "")
                if not secret:
                    raise ReleaseError("signing key is required")
                with tempfile.TemporaryDirectory(prefix="arkism-signing-key-") as tmp:
                    key = Path(tmp) / "private.key"
                    # minisign reads the key only from a file: create it owner-only before any byte is written.
                    fd = os.open(key, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
                    with os.fdopen(fd, "w", encoding="ascii") as fh:
                        fh.write(secret)
                    sign(args.directory, args.version, args.feed, args.channel, key)
        else:
            verify(args.directory, args.version, args.feed, args.channel)
    except (ReleaseError, OSError, ValueError) as exc:
        # Do not print subprocess output, key material, or parsed manifest data.
        parser.exit(1, f"Release verification failed: {type(exc).__name__}\n")
    print("Release verification passed.")


if __name__ == "__main__":
    main()
