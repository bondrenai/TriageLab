import hashlib
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

import search


class SearchTest(unittest.TestCase):
    def setUp(self):
        workspace = tempfile.TemporaryDirectory()
        self.addCleanup(workspace.cleanup)
        self.root = Path(workspace.name)
        self.meta = self.root / ".triagelab"
        self.meta.mkdir()
        self.manifest = {"repositories": []}

    def add_repo(self, repo, files):
        entries = []
        for path, content in files.items():
            target = self.root / "repos" / repo / path
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_text(content, encoding="utf-8")
            entries.append({"path": path, "sha256": hashlib.sha256(target.read_bytes()).hexdigest()})
        self.manifest["repositories"].append({"repository": repo, "commit": "a" * 40, "files": entries})
        self.save()

    def save(self):
        (self.meta / "repositories.json").write_text(json.dumps(self.manifest))

    def test_exact_covers_selected_repos_and_excludes_unlisted_files(self):
        self.add_repo("acme/api", {"one.go": "// not this line\nKey\nKey\n"})
        self.add_repo("acme/sdk", {"two.go": "send(Key)\n"})
        (self.root / "repos/acme/sdk/unselected.go").write_text("Key\n")
        out = search.search(self.root, "exact", ["Key", "send"], 2)
        self.assertEqual(out["searched_files"], 2)
        result, second = out["queries"]
        self.assertEqual(result["matches"], 3)
        self.assertTrue(result["truncated"])
        self.assertEqual(result["locations"][0]["start_line"], 2)
        self.assertEqual(result["locations"][0]["workspace_path"], "/data/workspace/repos/acme/api/one.go")
        self.assertEqual(second["locations"][0]["repository"], "acme/sdk")
        self.assertNotIn("send(Key)", json.dumps(out))
        self.assertEqual(search.search(self.root, "exact", ["two.go"], 3)["queries"][0]["locations"][0]["matched"], "path")

    def test_changed_input_and_linked_directory_fail_closed(self):
        self.add_repo("a/b", {"dir/test.py": "original"})
        (self.root / "repos/a/b/dir/test.py").write_text("changed")
        with self.assertRaisesRegex(ValueError, "changed"):
            search.search(self.root, "exact", ["changed"], 1)
        source_dir = self.root / "repos/a/b/dir"
        moved = self.root / "other"
        source_dir.rename(moved)
        (moved / "test.py").write_text("original")
        source_dir.symlink_to(moved, target_is_directory=True)
        with self.assertRaises(OSError):
            search.search(self.root, "exact", ["original"], 1)

    def test_refuses_traversal_and_unselected_manifest(self):
        self.add_repo("a/b", {"example.py": "print('fixture')"})
        for path in ("../other/file.py", "/etc/passwd", "bad\\name.py"):
            self.manifest["repositories"][0]["files"][0]["path"] = path
            self.save()
            with self.assertRaises(ValueError):
                search.search(self.root, "exact", ["fixture"], 1)
        self.manifest["repositories"].clear()
        self.save()
        with self.assertRaises(ValueError):
            search.search(self.root, "hybrid", ["issue"], 1)

    def test_path_byte_limits_and_depth_match_archive_intake(self):
        last = "账" * 85
        deepest = "/".join(["a"] * 31 + [last])
        self.assertEqual(len(search.path_parts(deepest)), 32)
        for path in ("a/" + deepest, last + "b", "/".join([last] * 5), "x\ty"):
            with self.assertRaises(ValueError):
                search.path_parts(path)

    def test_chunking_and_fusion(self):
        file = search.Source("a/b", "b"*40, "ledger.go", "f"*64,
                             "func Charge() {\n  retryToken := chargeCard()\n}\n"
                             "func Deduplicate() {\n  if seen { return }\n}\n")
        candidates, clipped = search.corpus([file])
        self.assertFalse(clipped)
        self.assertEqual([c.first for c in candidates], [1, 4])
        self.assertEqual(search.lexical_ranks(candidates, ["retry token"]), [[0]])
        hits = search.fuse(candidates, [0], [0, 1], 2)
        self.assertEqual(hits[0]["matched"], ["lexical", "semantic"])
        self.assertEqual(hits[1]["matched"], ["semantic"])
        with patch.object(search, "MAX_CHUNKS", 1):
            self.assertTrue(search.corpus([file])[1])

    @unittest.skipUnless((search.MODEL / "model.onnx").is_file(), "requires the bundled offline encoder")
    def test_semantic_query_with_no_lexical_overlap_and_cache_reuse(self):
        self.add_repo("acme/api", {
            "theme.py": "def render_palette(color):\n    return theme.from_color(color)\n",
            "payments.py": 'def ensure_idempotency(transaction_id):\n    """Suppress duplicate payments after a gateway retry."""\n    return ledger.claim_once(transaction_id)\n',
            "welcome.py": "def enqueue_welcome(member):\n    return mail.send(member.email)\n",
        })
        query = "Where do we avoid billing someone twice?"
        result = search.search(self.root, "hybrid", [query], 1)
        self.assertFalse(result["semantic_partial"])
        hit = result["queries"][0]["locations"][0]
        self.assertEqual(hit["path"], "payments.py")
        self.assertEqual(hit["matched"], ["semantic"])
        cache = next(self.meta.glob("vectors-*.bin"))
        modified = cache.stat().st_mtime_ns
        self.assertEqual(result, search.search(self.root, "hybrid", [query], 1))
        self.assertEqual(cache.stat().st_mtime_ns, modified)
        # Partial coverage must be visible even with a warm cache.
        with patch.object(search, "MAX_VECTOR_CHUNKS", 1):
            partial = search.search(self.root, "hybrid", [query], 1)
            self.assertTrue(partial["semantic_partial"])
            self.assertEqual(partial["semantic_chunks"], 1)


if __name__ == "__main__":
    unittest.main()
