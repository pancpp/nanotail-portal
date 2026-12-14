#!/usr/bin/env python3
"""Generate an Ed25519 key pair for signing release packages."""

import argparse
import hashlib
import os
from pathlib import Path
import sys

from cryptography.exceptions import UnsupportedAlgorithm
from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric import ed25519


PRIVATE_KEY_FILE = "release-private.pem"
PUBLIC_KEY_FILE = "release-public.pem"
DEFAULT_OUTPUT_DIR = ".release-signing"


def build():
    """Return (PKCS8 private PEM, PKIX public PEM, SHA-256 hex of the raw public key)."""
    try:
        key = ed25519.Ed25519PrivateKey.generate()
    except UnsupportedAlgorithm as error:
        raise ValueError("installed cryptography library does not support Ed25519") from error
    private = key.private_bytes(serialization.Encoding.PEM, serialization.PrivateFormat.PKCS8,
                                serialization.NoEncryption())
    public = key.public_key().public_bytes(serialization.Encoding.PEM,
                                           serialization.PublicFormat.SubjectPublicKeyInfo)
    raw_public = key.public_key().public_bytes(serialization.Encoding.Raw, serialization.PublicFormat.Raw)
    return private, public, hashlib.sha256(raw_public).hexdigest()


def write_new(path, data, mode):
    """Create path with data and mode; never replace an existing file."""
    descriptor = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, mode)
    created = os.fstat(descriptor)
    try:
        with os.fdopen(descriptor, "wb") as output:
            os.fchmod(output.fileno(), mode)
            output.write(data)
            output.flush()
            os.fsync(output.fileno())
    except BaseException:
        remove_created(path, created)
        raise
    return created


def remove_created(path, created):
    # Do not remove a different file if the directory was changed meanwhile.
    try:
        info = os.lstat(path)
        if (info.st_dev, info.st_ino) == (created.st_dev, created.st_ino):
            os.unlink(path)
    except FileNotFoundError:
        pass


def generate(args):
    output = Path(args.output_dir)
    private_path, public_path = output / PRIVATE_KEY_FILE, output / PUBLIC_KEY_FILE
    existing = [str(path) for path in (private_path, public_path) if os.path.lexists(path)]
    if existing:
        raise ValueError(f"refusing to overwrite {', '.join(existing)}")
    private, public, fingerprint = build()
    output.mkdir(mode=0o700, parents=True, exist_ok=True)
    created = write_new(private_path, private, 0o600)
    try:
        write_new(public_path, public, 0o644)
    except BaseException:
        # Leave no half key pair behind.
        remove_created(private_path, created)
        raise
    print(f"private key: {private_path}")
    print(f"public key:  {public_path}")
    print(f"Public key SHA-256: {fingerprint}")


def main(argv=None):
    parser = argparse.ArgumentParser(
        description=f"Generate an Ed25519 release-signing key pair: {PRIVATE_KEY_FILE} "
                    f"(PKCS8 PEM, mode 0600) and {PUBLIC_KEY_FILE} (PKIX PEM).",
        allow_abbrev=False,
    )
    parser.add_argument("-o", "--output-dir", default=DEFAULT_OUTPUT_DIR,
                        help=f"directory for the two files; created with mode 0700 if missing "
                             f"(default: {DEFAULT_OUTPUT_DIR})")
    args = parser.parse_args(argv)
    os.umask(0o077)
    try:
        generate(args)
    except (OSError, ValueError) as error:
        print(f"gen-release-cert: {error}", file=sys.stderr)
        return 1
    except KeyboardInterrupt:
        print("gen-release-cert: interrupted", file=sys.stderr)
        return 130
    return 0


if __name__ == "__main__":
    sys.exit(main())
