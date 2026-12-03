"""Install acme.sh output into a Compose Nginx and verify the served certificate."""

from __future__ import annotations

import argparse
from contextlib import contextmanager
from dataclasses import dataclass
import fcntl
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import socket
import ssl
import subprocess
import sys
import tempfile
import time


CERT = "fullchain.pem"
KEY = "privkey.pem"
WARN_SECONDS = 21 * 24 * 60 * 60
DOMAIN = re.compile(r"(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}")


@dataclass(frozen=True)
class Deployment:
    root: Path
    endpoints: tuple[tuple[str, int], ...]
    compose: tuple[str, ...]
    acme_home: Path | None = None
    acme_state: Path | None = None
    probe_address: str | None = None
    ca_file: str | None = None
    exact_sans: bool = False


def load(path: Path) -> Deployment:
    value = json.loads(path.read_text(encoding="utf-8"))
    endpoints = []
    for entry in value["endpoints"]:
        name, separator, port_text = entry.partition(":")
        port = int(port_text) if separator else 443
        if not DOMAIN.fullmatch(name) or len(name) > 253 or not 1 <= port <= 65535:
            raise ValueError("endpoints must be DNS hostnames with optional HTTPS ports")
        endpoints.append((name, port))
    if not endpoints or len(set(endpoints)) != len(endpoints):
        raise ValueError("endpoints must be unique and nonempty")
    compose = value["compose"]
    if not isinstance(compose, list) or not compose or any(not isinstance(part, str) or not part for part in compose):
        raise ValueError("compose must be a nonempty argument list")
    root, home, state = (Path(value[key]) if key in value else None for key in ("tls_root", "acme_home", "acme_state"))
    if root is None or any(path is not None and not path.is_absolute() for path in (root, home, state)):
        raise ValueError("tls_root and ACME state directories must use absolute paths")
    exact_sans = value.get("exact_sans", False)
    if not isinstance(exact_sans, bool):
        raise ValueError("exact_sans must be a boolean")
    return Deployment(root, tuple(endpoints), tuple(compose), home, state, value.get("probe_address"), value.get("ca_file"), exact_sans)


def openssl(*args: str) -> bytes:
    result = subprocess.run(["openssl", *args], capture_output=True, timeout=15)
    if result.returncode:
        raise ValueError(f"openssl {args[0]} rejected the certificate or key")
    return result.stdout


def fingerprint(chain: Path) -> str:
    return hashlib.sha256(openssl("x509", "-in", str(chain), "-outform", "DER")).hexdigest()


def validate(deployment: Deployment, directory: Path) -> str:
    chain = str(directory / CERT)
    key = str(directory / KEY)
    if openssl("x509", "-in", chain, "-pubkey", "-noout") != openssl("pkey", "-in", key, "-passin", "pass:", "-pubout"):
        raise ValueError("certificate and private key do not match")
    ca = ("-CAfile", deployment.ca_file) if deployment.ca_file else ()
    names = {name for name, _ in deployment.endpoints}
    if deployment.exact_sans:
        san_lines = openssl("x509", "-in", chain, "-noout", "-ext", "subjectAltName").decode().splitlines()[1:]
        sans = {entry.strip() for entry in ",".join(san_lines).split(",")}
        if sans != {f"DNS:{name}" for name in names}:
            raise ValueError("certificate SANs must match the configured DNS names exactly")
    for name in sorted(names):
        openssl("verify", *ca, "-purpose", "sslserver", "-verify_hostname", name, "-untrusted", chain, chain)
    return fingerprint(directory / CERT)


def verify(deployment: Deployment, expected: str, *, public: bool = False, expiry: bool = False) -> None:
    context = ssl.create_default_context(cafile=deployment.ca_file)
    address = None if public else deployment.probe_address
    for name, port in deployment.endpoints:
        with socket.create_connection((address or name, port), timeout=6) as connection:
            with context.wrap_socket(connection, server_hostname=name) as tls:
                actual = hashlib.sha256(tls.getpeercert(binary_form=True)).hexdigest()
                if actual != expected:
                    raise ValueError(f"{name}:{port} is not serving the installed certificate")
                if expiry and ssl.cert_time_to_seconds(tls.getpeercert()["notAfter"]) - time.time() < WARN_SECONDS:
                    raise ValueError(f"{name}:{port} certificate expires in less than 21 days")


def confirm_reload(deployment: Deployment, expected: str) -> None:
    for attempt in range(10):
        try:
            verify(deployment, expected)
            return
        except (OSError, ValueError):
            if attempt == 9:
                raise
            time.sleep(1)


def nginx(deployment: Deployment, *args: str) -> None:
    subprocess.run([*deployment.compose, "exec", "-T", "https", "nginx", *args], check=True, timeout=45)


@contextmanager
def install_lock(root: Path):
    with (root / ".deploy.lock").open("a", encoding="ascii") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        yield


def point(current: Path, target: str) -> None:
    next_link = current.with_name(".next")
    next_link.unlink(missing_ok=True)
    next_link.symlink_to(target, target_is_directory=True)
    next_link.replace(current)


def deploy(deployment: Deployment) -> None:
    root = deployment.root
    with install_lock(root):
        current = root / "current"
        previous = os.readlink(current) if current.is_symlink() else None
        if previous is not None and not re.fullmatch(r"versions/cert-[a-zA-Z0-9_]+", previous):
            raise ValueError("current must point to an installed certificate generation")
        if previous is None and current.exists():
            raise ValueError("current must be a managed symlink")
        versions = root / "versions"
        versions.mkdir(mode=0o700, exist_ok=True)
        candidate = Path(tempfile.mkdtemp(prefix="cert-", dir=versions))
        active = False
        try:
            for filename in (CERT, KEY):
                shutil.copyfile(root / "incoming" / filename, candidate / filename)
                (candidate / filename).chmod(0o600)
            expected = validate(deployment, candidate)
            if previous is not None and all((candidate / name).read_bytes() == (current / name).read_bytes() for name in (CERT, KEY)):
                return
            point(current, str(candidate.relative_to(root)))
            active = True
            if previous is None:
                print("Initial certificate prepared; start Nginx and verify the live endpoints.")
                return
            reloaded = False
            try:
                nginx(deployment, "-t")
                reloaded = True
                nginx(deployment, "-s", "reload")
                confirm_reload(deployment, expected)
            except (OSError, ValueError, subprocess.SubprocessError):
                point(current, previous)
                active = False
                if reloaded:
                    nginx(deployment, "-t")
                    nginx(deployment, "-s", "reload")
                raise
            shutil.rmtree(root / previous)
            print(f"Nginx is serving the installed certificate (SHA256 {expected}).")
        finally:
            if not active:
                shutil.rmtree(candidate)


def renew(deployment: Deployment) -> None:
    if deployment.acme_home is None or deployment.acme_state is None:
        raise ValueError("renew requires acme_home and acme_state")
    command = [str(deployment.acme_home / "acme.sh"), "--cron", "--home", str(deployment.acme_home),
               "--config-home", str(deployment.acme_state)]
    errors = []
    try:
        log = deployment.acme_state / "renewal.log"
        with log.open("w", encoding="utf-8") as output:
            result = subprocess.run(command, timeout=900, env={**os.environ, "ACME_PACKAGED": "1"},
                                    stdout=output, stderr=subprocess.STDOUT)
        if result.returncode:
            errors.append(f"acme.sh reported a renewal or installation failure; see {log}")
    except (OSError, subprocess.SubprocessError) as exc:
        errors.append(f"acme.sh could not complete: {exc}")
    try:
        deploy(deployment)
    except (OSError, ValueError, subprocess.SubprocessError) as exc:
        errors.append(f"certificate deployment failed: {exc}")
    try:
        verify(deployment, fingerprint(deployment.root / "current" / CERT), expiry=True)
    except (OSError, ValueError, subprocess.SubprocessError) as exc:
        errors.append(f"live certificate check failed: {exc}")
    if errors:
        raise ValueError("; ".join(errors))


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("command", choices=("deploy", "renew", "verify"))
    parser.add_argument("config", type=Path)
    parser.add_argument("--public", action="store_true", help="verify using public DNS rather than the configured probe address")
    args = parser.parse_args()
    os.umask(0o077)
    try:
        deployment = load(args.config)
        if args.command == "deploy":
            deploy(deployment)
        elif args.command == "renew":
            renew(deployment)
        else:
            expected = fingerprint(deployment.root / "current" / CERT)
            verify(deployment, expected, public=args.public, expiry=True)
            print(f"All configured endpoints serve the installed certificate (SHA256 {expected}).")
    except (KeyError, TypeError, OSError, ValueError, subprocess.SubprocessError) as exc:
        priority = "<4>" if args.command == "renew" and os.environ.get("JOURNAL_STREAM") else ""
        print(f"{priority}Bridge TLS: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
