#!/usr/bin/env -S uv run --script
# /// script
# requires-python = ">=3.11"
# dependencies = [
#     "cryptography>=43,<50",
#     "dnspython>=2.6,<3",
#     "httpx>=0.27,<1",
#     "python-dotenv>=1,<2",
# ]
# ///
"""Sign the croc startup banner and update its existing Cloudflare TXT record.

Run with uv run scripts/publish-message.py. Set CROC_MESSAGE_PRIVATE_KEY
(base64 Ed25519 seed), CROC_MESSAGE_PUBLIC_KEY, CLOUDFLARE_API_TOKEN and
CLOUDFLARE_ZONE_ID in the repository's .env or the environment.
"""

import argparse
import base64
import json
import os
import re
import sys
from pathlib import Path

import dns.exception
import dns.rdata
import httpx
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey
from dotenv import dotenv_values

ROOT = Path(__file__).resolve().parents[1]
NAME = "message.getcroc.com"
# Pin the key trusted by croc (internal/banner/banner.go), independently of .env.
PUBLIC_KEY = "ZwzxXgl+vQYrxvSQlhgXETe29CJ4HwnXe4rs+P6PAKA="
MAX_BYTES = 1024


def sign(data: bytes, seed: str, public: str) -> str:
    """Match internal/banner.Sign, including the signed blank banner."""
    if len(data) > MAX_BYTES:
        raise ValueError("Message exceeds 1024 bytes")
    text = data.decode("utf-8").replace("\r\n", "\n").removesuffix("\n")
    if not text.strip(" \t\r\n"):
        text = ""
    lines = text.split("\n") if text else []
    if (
        "|" in text
        or len(lines) > 10
        or any(
            not line or not line.isprintable() or len(line.encode()) > 120
            for line in lines
        )
    ):
        raise ValueError(
            "Expected up to 10 nonempty printable lines of at most 120 bytes, without pipes"
        )

    try:
        key = Ed25519PrivateKey.from_private_bytes(
            base64.b64decode(seed, validate=True)
        )
    except ValueError:
        raise ValueError(
            "Invalid CROC_MESSAGE_PRIVATE_KEY (expected a base64 Ed25519 seed)"
        ) from None
    if public != PUBLIC_KEY or key.public_key().public_bytes_raw() != base64.b64decode(
        PUBLIC_KEY
    ):
        raise ValueError("Signing keys do not match croc's trusted public key")

    body = "|".join(lines)
    signature = base64.b64encode(key.sign(("v1:" + body).encode())).decode()
    record = f"v1:{signature}:{body}"
    if len(record.encode()) > MAX_BYTES:
        raise ValueError("Signed TXT record exceeds 1024 bytes")
    return record


def request(client, method, path, **kwargs):
    response = client.request(method, path, **kwargs)
    payload = response.json()
    if not response.is_success or payload.get("success") is not True:
        codes = [str(e.get("code")) for e in payload.get("errors", [])]
        raise RuntimeError(
            f"Cloudflare {method} failed (HTTP {response.status_code}, codes {', '.join(codes)})"
        )
    return payload["result"]


def lookup(client):
    records = request(
        client,
        "GET",
        "dns_records",
        params={"type": "TXT", "name": NAME, "per_page": 2},
    )
    if len(records) != 1:
        raise RuntimeError(f"Expected exactly one TXT record at {NAME}")
    record = records[0]
    if (
        record["name"] != NAME
        or record["type"] != "TXT"
        or not re.fullmatch("[0-9a-f]{32}", record["id"])
    ):
        raise RuntimeError("Cloudflare returned an unexpected record")
    # DNS represents longer TXT values as adjacent quoted strings.
    txt = dns.rdata.from_text("IN", "TXT", record["content"])
    return record["id"], b"".join(txt.strings)


def publish(client, signed: str) -> None:
    record_id, current = lookup(client)
    if current == signed.encode():
        print(f"{NAME} already contains this signed message.")
        return
    request(
        client,
        "PATCH",
        f"dns_records/{record_id}",
        json={"content": json.dumps(signed, ensure_ascii=False)},
    )
    if lookup(client) != (record_id, signed.encode()):
        raise RuntimeError(f"Could not verify the updated TXT record at {NAME}")
    print(f"Published and verified the signed TXT record at {NAME}.")


def main() -> None:
    parser = argparse.ArgumentParser(
        description=__doc__, epilog="Blank input hides the banner."
    )
    parser.add_argument(
        "--dry-run",
        action="store_true",
        help="Print the signed TXT value without contacting Cloudflare",
    )
    parser.add_argument(
        "file",
        nargs="?",
        default=ROOT / "message.txt",
        help="Message file (default: repository message.txt), or - for stdin",
    )
    args = parser.parse_args()
    config = {**dotenv_values(ROOT / ".env", interpolate=False), **os.environ}

    def setting(name):
        if not config.get(name):
            raise ValueError(f"Missing {name} in .env or environment")
        return config[name]

    if args.file == "-":
        data = sys.stdin.buffer.read(MAX_BYTES + 1)
    else:
        with open(args.file, "rb") as f:
            data = f.read(MAX_BYTES + 1)
    signed = sign(
        data, setting("CROC_MESSAGE_PRIVATE_KEY"), setting("CROC_MESSAGE_PUBLIC_KEY")
    )
    if args.dry_run:
        print(json.dumps(signed, ensure_ascii=False))
        return

    zone = setting("CLOUDFLARE_ZONE_ID")
    if not re.fullmatch("[0-9a-f]{32}", zone):
        raise ValueError("Invalid CLOUDFLARE_ZONE_ID")
    token = setting("CLOUDFLARE_API_TOKEN")
    with httpx.Client(
        base_url=f"https://api.cloudflare.com/client/v4/zones/{zone}/",
        headers={"Authorization": f"Bearer {token}"},
        timeout=20,
    ) as client:
        publish(client, signed)


if __name__ == "__main__":
    try:
        main()
    except httpx.HTTPError as exc:
        sys.exit(f"Cloudflare connection failed ({type(exc).__name__})")
    except (OSError, ValueError, RuntimeError, dns.exception.DNSException) as exc:
        sys.exit(str(exc))
