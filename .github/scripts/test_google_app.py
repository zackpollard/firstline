import hashlib
import io
import json
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch
from urllib.parse import parse_qs

import google_app as play


class AccountTest(unittest.TestCase):
    def test_token(self):
        key = {"client_email": "tester@example.org", "private_key": "test-private-key"}
        with patch.dict(os.environ, GOOGLE_PLAY_KEY=json.dumps(key)), patch("subprocess.run") as sign, \
                patch("urllib.request.urlopen", return_value=io.BytesIO(b'{"access_token":"test"}')) as open_url:
            sign.return_value.returncode = 0
            sign.return_value.stdout = b"signature"
            self.assertEqual(play.token(), "test")
        self.assertNotIn(key["private_key"], str(sign.call_args.args))
        self.assertEqual(sign.call_args.kwargs["input"], key["private_key"].encode())
        request = open_url.call_args.args[0]
        self.assertEqual(request.full_url, play.TOKEN)
        self.assertEqual(len(parse_qs(request.data)[b"assertion"][0].split(b".")), 3)


class PlayTest(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.folder = Path(folder.name)
        self.bundle = self.folder / "app.aab"
        self.bundle.write_bytes(b"bundle")
        self.calls = []
        self.tracks = [{"track": "production"}, {"track": "internal"}]
        self.digest = hashlib.sha256(b"bundle").hexdigest()
        self.enterContext(patch.object(play, "token", return_value="test"))
        self.enterContext(patch("urllib.request.urlopen", self.google))

    def google(self, request, timeout):
        self.assertEqual(request.get_header("Authorization"), "Bearer test")
        path = request.full_url.removeprefix(play.API)
        data = request.data
        if data and request.get_header("Content-type") == "application/json":
            data = json.loads(data)
        self.calls.append((request.method, path, data))
        answer = {}
        if path == play.EDITS:
            answer = {"id": "123"}
        elif path.endswith("/tracks"):
            answer = {"tracks": self.tracks}
        elif path.endswith("/bundles?uploadType=media"):
            self.assertEqual(data, b"bundle")
            answer = {"versionCode": 42, "sha256": self.digest}
        return io.BytesIO(json.dumps(answer).encode())

    def test_look_discards_the_edit(self):
        with patch("sys.stdout", new_callable=io.StringIO) as output:
            play.main(["look"])
        self.assertEqual(json.loads(output.getvalue())["tracks"], self.tracks)
        self.assertEqual(self.calls[-1], ("DELETE", play.EDITS + "/123", None))

    def test_only_internal(self):
        for name in ["production", "beta", "Production", "wear:internal", "open", "alpha", "../production"]:
            with self.subTest(name=name), self.assertRaises(SystemExit):
                play.main(["send", self.bundle, name])
        self.assertEqual(self.calls, [])

    def test_send(self):
        for name in ["internal", "qa"]:
            self.tracks[1]["track"] = name
            play.main(["send", self.bundle, "internal"])
            self.assertEqual(self.calls[-3], ("PUT", play.EDITS + "/123/tracks/" + name,
                             {"track": name, "releases": [{"versionCodes": ["42"], "status": "completed"}]}))
            self.assertTrue(self.calls[-2][1].endswith(":validate"))
            self.assertIn(":commit", self.calls[-1][1])

    def test_keeps_a_draft(self):
        self.tracks[1]["releases"] = [{"status": "draft"}]
        with self.assertRaises(SystemExit):
            play.main(["send", self.bundle, "internal"])
        self.assertEqual([call[0] for call in self.calls], ["POST", "GET", "DELETE"])

    def test_wrong_bundle(self):
        self.digest = "different"
        with self.assertRaises(SystemExit):
            play.main(["send", self.bundle, "internal"])
        self.assertEqual(self.calls[-1][0], "DELETE")
        self.assertFalse(any(method == "PUT" or ":commit" in path for method, path, _ in self.calls))

    def test_listing(self):
        with self.assertRaises(SystemExit):
            play.main(["listing", self.folder])
        self.assertEqual(self.calls, [])
        for name in ["2.png", "1.png"]:
            (self.folder / name).write_bytes(name.encode())
        play.main(["listing", self.folder])
        self.assertEqual(self.calls[1][2]["title"], "Firstline")
        pictures = [(path.split("/")[-1], data) for method, path, data in self.calls if path.startswith("/upload/")]
        self.assertEqual([name.split("?")[0] for name, _ in pictures],
                         ["icon", "featureGraphic", "phoneScreenshots", "phoneScreenshots"])
        self.assertEqual([data for _, data in pictures[2:]], [b"1.png", b"2.png"])
        self.assertIn(":commit", self.calls[-1][1])
