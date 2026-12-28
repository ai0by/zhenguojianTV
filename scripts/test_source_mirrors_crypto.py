import json
import tempfile
import unittest
from pathlib import Path

import source_mirrors_crypto as crypto

ROOT = Path(__file__).resolve().parent.parent


class SourceMirrorsCryptoTests(unittest.TestCase):
    def test_round_trip_encrypt_decrypt(self):
        document = {
            "revision": 202612271748,
            "ttlSeconds": 3600,
            "sources": {"hongguo": ["https://a.example"], "yeguo": ["https://b.example"]},
        }
        envelope = crypto.encrypt_document(document)
        self.assertEqual(envelope["version"], 2)
        self.assertEqual(envelope["algorithm"], "aes-256-gcm")
        self.assertNotIn("sources", envelope)
        self.assertNotIn("a.example", json.dumps(envelope))
        self.assertEqual(crypto.decrypt_document(envelope), document)

    def test_encrypt_is_deterministic(self):
        document = {"revision": 1, "ttlSeconds": 3600, "sources": {"hongguo": ["https://a.example"]}}
        self.assertEqual(crypto.encrypt_document(document), crypto.encrypt_document(document))

    def test_rejects_legacy_plaintext_and_bad_envelopes(self):
        legacy = {"version": 1, "revision": 1, "ttlSeconds": 3600, "sources": {"hongguo": ["https://a.example"]}}
        with self.assertRaises(ValueError):
            crypto.decrypt_document(legacy)
        with self.assertRaises(ValueError):
            crypto.decrypt_document({"version": 2, "algorithm": "aes-256-gcm", "data": ""})
        with self.assertRaises(ValueError):
            crypto.decrypt_document({"version": 2, "algorithm": "aes-128-gcm", "data": "AAAA"})
        with self.assertRaises(ValueError):
            crypto.decrypt_document("not a dict")  # type: ignore[arg-type]

    def test_repo_config_is_encrypted_and_decrypts(self):
        raw = (ROOT / "config" / "source_mirrors.json").read_text(encoding="utf-8")
        envelope = json.loads(raw)
        self.assertEqual(envelope.get("version"), 2)
        self.assertEqual(envelope.get("algorithm"), "aes-256-gcm")
        self.assertNotIn("sources", envelope)
        document = crypto.decrypt_document(envelope)
        self.assertIn("sources", document)
        self.assertGreater(len(document["sources"]), 0)
        self.assertGreater(document["revision"], 0)

    def test_cli_encrypt_bumps_revision_and_writes_encrypted_file(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            target = root / "source_mirrors.json"
            target.write_text(
                json.dumps(crypto.encrypt_document({
                    "revision": 100,
                    "ttlSeconds": 3600,
                    "sources": {"hongguo": ["https://old.example"]},
                })),
                encoding="utf-8",
            )
            plain = root / "plain.json"
            plain.write_text(
                json.dumps({"ttlSeconds": 1800, "sources": {"hongguo": ["https://new.example"]}}),
                encoding="utf-8",
            )
            code = crypto.main(["encrypt", str(plain), "--file", str(target)])
            self.assertEqual(code, 0)
            envelope = json.loads(target.read_text(encoding="utf-8"))
            self.assertEqual(envelope["version"], 2)
            document = crypto.decrypt_document(envelope)
            self.assertGreater(document["revision"], 100)
            self.assertEqual(document["ttlSeconds"], 1800)
            self.assertEqual(document["sources"], {"hongguo": ["https://new.example"]})


if __name__ == "__main__":
    unittest.main()
