#!/usr/bin/env python3
"""Write a compressed PostgreSQL backup and an encrypted recovery bundle."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import subprocess
import tarfile
import tempfile


def encrypt(output, recipients, write):
    with output.open("xb") as target:
        age = subprocess.Popen(
            ["age", "--encrypt", "--recipients-file", str(recipients)],
            stdin=subprocess.PIPE, stdout=target,
        )
        try:
            with age.stdin:
                write(age.stdin)
            if age.wait():
                raise RuntimeError("Encryption failed")
            target.flush()
            os.fsync(target.fileno())
        finally:
            if age.poll() is None:
                age.kill()
                age.wait()


def dump(service, compression, output):
    # libpq resolves this named service; neither argv nor the archive manifest gets a password.
    if not service or any(char not in "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_.-" for char in service):
        raise ValueError("Invalid PostgreSQL service name")
    subprocess.run(
        ["pg_dump", "--no-password", "--format=custom", f"--compress={compression}"],
        env={**os.environ, "PGSERVICE": service},
        stdout=output, check=True,
    )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--application-service", required=True, help="Name from the private libpq service file")
    parser.add_argument("--compression", choices=("gzip", "zstd"), default="gzip")
    parser.add_argument("--identity-service", help="Separate PostgreSQL service for a built-in identity server")
    parser.add_argument("--recipients", required=True, type=Path, help="age recipients file")
    parser.add_argument("--state-dir", required=True, type=Path, help="Gitmora deployment state, including keyring")
    parser.add_argument("--revision", required=True, help="Deployed, full Git SHA")
    parser.add_argument("--output", required=True, type=Path, help="New .tar archive on the backup destination")
    args = parser.parse_args()
    state = args.state_dir.resolve(strict=True)
    recipients = args.recipients.resolve(strict=True)
    output = args.output.parent.resolve(strict=True) / args.output.name
    if not state.is_dir() or state == output.parent or state in output.parents:
        parser.error("Choose a backup destination outside the state directory")
    if len(args.revision) != 40 or any(char not in "0123456789abcdef" for char in args.revision):
        parser.error("Supply the deployed Git revision as a full lowercase SHA")
    if args.application_service == args.identity_service:
        parser.error("Application and identity services must be distinct")
    os.umask(0o077)

    with tempfile.TemporaryDirectory(prefix=".gitmora-backup-", dir=output.parent) as temp:
        staging = Path(temp)
        names = ["application.dump.age", "state.tar.age"]
        encrypt(staging / names[0], recipients, lambda stream: dump(args.application_service, args.compression, stream))
        if args.identity_service:
            names.append("identity.dump.age")
            encrypt(staging / names[-1], recipients, lambda stream: dump(args.identity_service, args.compression, stream))

        def write_state(stream):
            with tarfile.open(fileobj=stream, mode="w|") as archive:
                archive.add(state, arcname="state")

        encrypt(staging / names[1], recipients, write_state)
        manifest = {"schema_version": 1, "revision": args.revision, "sha256": {}}
        for name in names:
            with (staging / name).open("rb") as file:
                manifest["sha256"][name] = hashlib.file_digest(file, "sha256").hexdigest()
        (staging / "manifest.json").write_text(json.dumps(manifest, indent=2) + "\n")
        package = staging / "backup.tar"
        with package.open("xb") as raw:
            with tarfile.open(fileobj=raw, mode="w") as archive:
                for name in sorted([*names, "manifest.json"]):
                    archive.add(staging / name, arcname=name)
            raw.flush()
            os.fsync(raw.fileno())
        # Publish complete output without clobbering a previous backup.
        os.link(package, output)
        directory = os.open(output.parent, os.O_DIRECTORY)
        try:
            os.fsync(directory)
        finally:
            os.close(directory)
    print(output)


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, RuntimeError, subprocess.CalledProcessError) as error:
        raise SystemExit(f"Backup failed: {error}") from None
