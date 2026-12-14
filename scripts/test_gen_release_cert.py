#!/usr/bin/env python3
"""Release-signing key generator tests in temporary directories."""

import hashlib
import os
from pathlib import Path
import stat
import subprocess
import sys
import tempfile
import unittest

from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric import ed25519


SCRIPT = Path(__file__).resolve().with_name("gen_release_cert.py")
PACKAGER = Path(__file__).resolve().with_name("release_package.py")
PRIVATE = "release-private.pem"
PUBLIC = "release-public.pem"


class GenReleaseCertTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory(prefix="gen-release-cert-test-")
        self.addCleanup(temporary.cleanup)
        self.cwd = Path(temporary.name)

    def run_script(self, *args, script=SCRIPT, check=True):
        result = subprocess.run([sys.executable, "-I", str(script), *map(str, args)], cwd=self.cwd,
                                capture_output=True, text=True)
        if check and result.returncode != 0:
            self.fail(f"exit {result.returncode}: {result.stdout}{result.stderr}")
        return result

    def test_default_key_pair(self):
        result = self.run_script()

        directory = self.cwd / ".release-signing"
        self.assertEqual(stat.S_IMODE(directory.stat().st_mode), 0o700)
        self.assertEqual(sorted(os.listdir(directory)), [PRIVATE, PUBLIC])
        self.assertEqual(stat.S_IMODE((directory / PRIVATE).stat().st_mode), 0o600)
        self.assertEqual(stat.S_IMODE((directory / PUBLIC).stat().st_mode), 0o644)
        private_bytes = (directory / PRIVATE).read_bytes()
        private = serialization.load_pem_private_key(private_bytes, password=None)
        public = serialization.load_pem_public_key((directory / PUBLIC).read_bytes())
        self.assertIsInstance(private, ed25519.Ed25519PrivateKey)
        self.assertIsInstance(public, ed25519.Ed25519PublicKey)
        raw = serialization.Encoding.Raw, serialization.PublicFormat.Raw
        self.assertEqual(private.public_key().public_bytes(*raw), public.public_bytes(*raw))
        self.assertIn(f"Public key SHA-256: {hashlib.sha256(public.public_bytes(*raw)).hexdigest()}",
                      result.stdout)
        self.assertNotIn("PRIVATE KEY", result.stdout + result.stderr)

    def test_output_dir_option(self):
        self.run_script("--output-dir", "keys/new")

        self.assertEqual(sorted(os.listdir(self.cwd / "keys" / "new")), [PRIVATE, PUBLIC])

    def test_never_overwrites(self):
        self.run_script()
        directory = self.cwd / ".release-signing"
        original = {name: (directory / name).read_bytes() for name in (PRIVATE, PUBLIC)}

        result = self.run_script(check=False)

        self.assertEqual(result.returncode, 1)
        self.assertIn("refusing to overwrite", result.stderr)
        self.assertEqual({name: (directory / name).read_bytes() for name in original}, original)

    def test_leftover_public_key_blocks_a_new_pair(self):
        directory = self.cwd / ".release-signing"
        directory.mkdir()
        (directory / PUBLIC).write_bytes(b"old public key")

        result = self.run_script(check=False)

        self.assertEqual(result.returncode, 1)
        self.assertEqual(sorted(os.listdir(directory)), [PUBLIC])
        self.assertEqual((directory / PUBLIC).read_bytes(), b"old public key")

    def test_keys_sign_and_verify_release_packages(self):
        self.run_script()
        binary = self.cwd / "nanotail-portal"
        binary.write_bytes(b"\x7fELF portal")
        package = self.cwd / "package.tar.gz"

        self.run_script("create", "--binary", binary, "--version", "v1.2.3",
                        "--private-key", ".release-signing/" + PRIVATE, "--output", package,
                        script=PACKAGER)
        self.run_script("verify", "--package", package, "--public-key", ".release-signing/" + PUBLIC,
                        script=PACKAGER)


if __name__ == "__main__":
    unittest.main()
