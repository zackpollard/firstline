#!/usr/bin/env python3
"""Usage: google_app.py look | send <bundle> internal | listing <pictures>"""

import base64
import contextlib
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request

ANDROID = Path(__file__).resolve().parents[2] / "apps/android"
PACKAGE = next(line.removeprefix("appId=") for line in (ANDROID / "gradle.properties").read_text().splitlines()
               if line.startswith("appId="))
STORE = ANDROID / "store/en-GB"
API = "https://androidpublisher.googleapis.com"
EDITS = f"/androidpublisher/v3/applications/{PACKAGE}/edits"
TOKEN = "https://oauth2.googleapis.com/token"


def encode(data):
    return base64.urlsafe_b64encode(data).rstrip(b"=")


def token():
    try:
        key = json.loads(os.environ.get("GOOGLE_PLAY_KEY", ""))
        email, private = key["client_email"], key["private_key"].encode()
    except (ValueError, TypeError, KeyError, AttributeError):
        sys.exit("Set GOOGLE_PLAY_KEY to the contents of the service account file.")
    now = int(time.time())
    header = {"alg": "RS256", "typ": "JWT"}
    claims = {"iss": email, "scope": "https://www.googleapis.com/auth/androidpublisher",
              "aud": TOKEN, "iat": now, "exp": now + 3600}
    text = b".".join(encode(json.dumps(part).encode()) for part in (header, claims))
    # Only the public claims go into the file. OpenSSL reads the key from a pipe.
    with tempfile.NamedTemporaryFile() as file:
        file.write(text)
        file.flush()
        result = subprocess.run(["openssl", "dgst", "-sha256", "-sign", "/dev/stdin", file.name],
                                input=private, capture_output=True)
    if result.returncode:
        sys.exit("Could not sign with GOOGLE_PLAY_KEY.")
    form = {"grant_type": "urn:ietf:params:oauth:grant-type:jwt-bearer",
            "assertion": text + b"." + encode(result.stdout)}
    request = urllib.request.Request(TOKEN, urllib.parse.urlencode(form).encode())
    with urllib.request.urlopen(request, timeout=30) as response:
        return json.load(response)["access_token"]


def google():
    access = token()

    def ask(method, path, data=None, kind="application/json"):
        if kind == "application/json" and data is not None:
            data = json.dumps(data).encode()
        headers = {"Content-Type": kind}
        request = urllib.request.Request(API + path, data, headers, method=method)
        # Don't forward the token on a redirect.
        request.add_unredirected_header("Authorization", "Bearer " + access)
        with urllib.request.urlopen(request, timeout=300) as response:
            return json.loads(response.read() or b"{}")

    return ask


def listing(folder):
    texts = {}
    for name, field, limit in [("title", "title", 30), ("short", "shortDescription", 80), ("full", "fullDescription", 4000)]:
        text = (STORE / f"{name}.txt").read_text().strip()
        if not 0 < len(text) <= limit:
            sys.exit(f"{name}.txt needs 1 to {limit} characters.")
        texts[field] = text
    screens = sorted(Path(folder).glob("*.png"))
    if not 2 <= len(screens) <= 8:
        sys.exit("Give a folder with two to eight phone screenshots in PNG format.")
    return texts, {"icon": [STORE / "icon.png"], "featureGraphic": [STORE / "feature-graphic.png"],
                   "phoneScreenshots": screens}


def publish(ask, edit, bundle):
    tracks = ask("GET", edit + "/tracks").get("tracks", [])
    # The API documentation calls the internal track qa.
    track = next((t for t in tracks if t["track"] == "internal"), None)
    if track is None:
        track = next((t for t in tracks if t["track"] == "qa"), {"track": "internal"})
    if any(r["status"] == "draft" for r in track.get("releases", [])):
        sys.exit("Finish or discard the internal draft in Play Console first.")
    upload = ask("POST", "/upload" + edit + "/bundles?uploadType=media", bundle, "application/octet-stream")
    if upload["sha256"] != hashlib.sha256(bundle).hexdigest():
        sys.exit("Google received a different file.")
    release = {"versionCodes": [str(upload["versionCode"])], "status": "completed"}
    name = track["track"]
    ask("PUT", edit + "/tracks/" + name, {"track": name, "releases": [release]})


def main(args):
    if len(args) == 3 and args[0] == "send":
        if args[2] != "internal":
            sys.exit("Only the internal test is allowed.")
        bundle = Path(args[1]).read_bytes()
    elif len(args) == 2 and args[0] == "listing":
        texts, images = listing(args[1])
    elif args != ["look"]:
        sys.exit(__doc__)

    ask = google()
    edit = EDITS + "/" + ask("POST", EDITS, {})["id"]
    committed = False
    try:
        if args[0] == "look":
            print(json.dumps(ask("GET", edit + "/tracks"), indent=2))
            return
        if args[0] == "send":
            publish(ask, edit, bundle)
        else:
            path = edit + "/listings/en-GB"
            ask("PUT", path, {"language": "en-GB", **texts})
            for kind, files in images.items():
                place = path + "/" + kind
                ask("DELETE", place)
                for file in files:
                    ask("POST", "/upload" + place + "?uploadType=media", file.read_bytes(), "image/png")
        ask("POST", edit + ":validate")
        ask("POST", edit + ":commit?changesInReviewBehavior=ERROR_IF_IN_REVIEW")
        committed = True
    finally:
        if not committed:
            with contextlib.suppress(OSError):
                ask("DELETE", edit)


if __name__ == "__main__":
    try:
        main(sys.argv[1:])
    except urllib.error.HTTPError as error:
        if error.url == TOKEN:
            sys.exit("Google refused the service account. Check GOOGLE_PLAY_KEY.")
        message = "Check Play Console before trying again."
        with contextlib.suppress(ValueError, KeyError, TypeError):
            message = json.load(error)["error"]["message"]
        sys.exit(f"Google Play HTTP {error.code}: {message}")
    except (OSError, ValueError, KeyError):
        sys.exit("Check the files and connection, then check Play Console before trying again.")
