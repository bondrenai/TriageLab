#!/usr/local/bin/python3 -I
"""Offline search over an investigation's verified GitHub snapshots."""

import argparse
from collections import Counter
from contextlib import contextmanager
from dataclasses import dataclass
import hashlib
import json
import math
import os
from pathlib import Path
import re
import secrets
import stat
import sys
import time

WORKSPACE = Path("/data/workspace")
MODEL = Path("/opt/triagelab/model")
MODEL_REVISION = "jina-embeddings-v2-base-code@516f4baf13dec4ddddda8631e019b5737c8bc250"
MAX_FILES = 200
MAX_FILE_BYTES = 256 * 1024
MAX_TOTAL_BYTES = 8 * 1024 * 1024
MAX_MANIFEST_BYTES = 512 * 1024
MAX_CHUNKS = 4096
MAX_VECTOR_CHUNKS = 512
INDEX_SECONDS = 15
DIMENSIONS = 768
BATCH = 4
OWNER = re.compile(r"[a-zA-Z0-9][a-zA-Z0-9-]{0,38}")
REPO = re.compile(r"[a-zA-Z0-9_.-]{1,100}")
WORDS = re.compile(r"[^\W_]+(?:_[^\W_]+)*", re.UNICODE)
STOPWORDS = frozenset("a an and are as at be by do for from how i in is it my of on or our that the their this to we what when where why with".split())
BOUNDARY = re.compile(r"^\s*(?:(?:async|pub|export|default|public|private|static)\s+)*(?:def|class|func|fn|function|type)\s+\S")


@dataclass
class Source:
    repository: str
    commit: str
    path: str
    sha256: str
    text: str

    def location(self, first, last):
        return {"repository": self.repository, "commit": self.commit, "path": self.path,
                "workspace_path": str(WORKSPACE / "repos" / self.repository / self.path),
                "sha256": self.sha256, "start_line": first, "end_line": last}


@dataclass
class Chunk:
    source: Source
    first: int
    last: int
    text: str


def path_parts(path):
    if not isinstance(path, str) or len(path.encode()) > 1024:
        raise ValueError("invalid snapshot path")
    parts = path.split("/")
    # Intake already applies its Go toolchain's Unicode printable table. Check
    # controls and filesystem structure here without rejecting new characters
    # that the image's older Unicode release still lists as unassigned.
    if (len(parts) > 32 or "\\" in path or any(ord(c) < 32 or 127 <= ord(c) <= 159 for c in path)
            or any(p in ("", ".", "..") or len(p.encode()) > 255 for p in parts)):
        raise ValueError("invalid snapshot path")
    return parts


@contextmanager
def directory(parent, name):
    fd = os.open(name, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW, dir_fd=parent)
    try:
        yield fd
    finally:
        os.close(fd)


def read_file(root, parts, limit):
    """Open one bounded regular file without following any component's symlink."""
    if len(parts) > 1:
        with directory(root, parts[0]) as child:
            return read_file(child, parts[1:], limit)
    fd = os.open(parts[0], os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=root)
    with os.fdopen(fd, "rb") as stream:
        info = os.fstat(fd)
        if not stat.S_ISREG(info.st_mode) or info.st_size > limit:
            raise ValueError("invalid or oversized staged file")
        data = stream.read(limit + 1)
        if len(data) > limit:
            raise ValueError("staged file exceeded its limit")
        return data


def load_sources(root, metadata):
    raw = read_file(metadata, ["repositories.json"], MAX_MANIFEST_BYTES)
    repositories = json.loads(raw)["repositories"]
    if not isinstance(repositories, list) or not 1 <= len(repositories) <= 8:
        raise ValueError("no valid repository selection")
    sources = []
    seen = set()
    byte_count = 0
    for repo in repositories:
        name, commit, files = repo["repository"], repo["commit"], repo["files"]
        owner, project = name.split("/")
        if (not OWNER.fullmatch(owner) or not REPO.fullmatch(project) or project in (".", "..")
                or not re.fullmatch(r"[0-9a-f]{40}", commit) or not isinstance(files, list)
                or len(files) + len(sources) > MAX_FILES):
            raise ValueError("invalid repository manifest")
        for entry in files:
            path, expected = entry["path"], entry["sha256"]
            parts = path_parts(path)
            if (name, path) in seen or not re.fullmatch(r"[0-9a-f]{64}", expected):
                raise ValueError("invalid file identity")
            seen.add((name, path))
            data = read_file(root, ["repos", owner, project, *parts],
                             min(MAX_FILE_BYTES, MAX_TOTAL_BYTES - byte_count))
            byte_count += len(data)
            if hashlib.sha256(data).hexdigest() != expected:
                raise ValueError("staged source changed since intake")
            sources.append(Source(name, commit, path, expected, data.decode("utf-8")))
    return sources, hashlib.sha256(raw).hexdigest()


def tokens(text):
    for word in WORDS.findall(text):
        yield word.lower()
        parts = re.sub(r"([a-z0-9])([A-Z])", r"\1 \2", word.replace("_", " ")).lower().split()
        if len(parts) > 1:
            yield from parts


def chunks(source):
    lines = source.text.split("\n")
    start = 0
    while start < len(lines):
        end = start + 1
        chars = len(lines[start])
        while end < min(start + 36, len(lines)):
            if chars >= 2400 or BOUNDARY.match(lines[end]):
                break
            chars += len(lines[end]) + 1
            end += 1
        body = "\n".join(lines[start:end])
        if body.strip():
            yield Chunk(source, start + 1, end, source.path + "\n" + body[:3000])
        # Preserve context across long functions and files without declarations.
        if end < len(lines) and end - start >= 8 and not BOUNDARY.match(lines[end]):
            start = end - 3
        else:
            start = end


def corpus(sources):
    # Give each file a turn before taking another chunk from long files.
    active = [chunks(source) for source in sources]
    selected = []
    while active:
        remaining = []
        for stream in active:
            chunk = next(stream, None)
            if chunk is not None:
                if len(selected) == MAX_CHUNKS:
                    return selected, True
                selected.append(chunk)
                remaining.append(stream)
        active = remaining
    return selected, False


def lexical_ranks(candidates, queries):
    terms = [set(tokens(query)) - STOPWORDS for query in queries]
    wanted = set().union(*terms)
    lengths, counts = [], []
    frequencies = Counter()
    for chunk in candidates:
        hits = Counter()
        length = 0
        for term in tokens(chunk.text):
            length += 1
            if term in wanted:
                hits[term] += 1
        counts.append(hits)
        lengths.append(length)
        frequencies.update(hits.keys())
    average = max(1, sum(lengths) / len(candidates))
    idf = {term: math.log1p((len(candidates) - frequency + 0.5) / (frequency + 0.5))
           for term, frequency in frequencies.items()}
    rankings = []
    for query in terms:
        scores = []
        for i, hits in enumerate(counts):
            norm = 1.2 * (0.25 + 0.75 * lengths[i] / average)
            score = sum(idf[t] * hits[t] * 2.2 / (hits[t] + norm) for t in query & hits.keys())
            if score:
                scores.append((i, score))
        rankings.append([i for i, _ in sorted(scores, key=lambda item: -item[1])])
    return rankings


def exact(sources, queries, limit):
    results = []
    for query in queries:
        locations, matches = [], 0
        for source in sources:
            if query in source.path:
                matches += 1
                if len(locations) < limit:
                    locations.append(dict(source.location(1, 1), matched="path"))
            for line_number, line in enumerate(source.text.split("\n"), 1):
                if query in line:
                    matches += 1
                    if len(locations) < limit:
                        locations.append(dict(source.location(line_number, line_number), matched="line"))
        results.append({"matches": matches, "truncated": matches > limit, "locations": locations})
    return results


class Encoder:
    def __init__(self):
        import numpy as np
        import onnxruntime as ort
        from tokenizers import Tokenizer

        self.np = np
        self.tokenizer = Tokenizer.from_file(str(MODEL / "tokenizer.json"))
        self.tokenizer.enable_truncation(max_length=192)
        self.tokenizer.enable_padding(pad_id=self.tokenizer.token_to_id("<pad>"), pad_token="<pad>")
        options = ort.SessionOptions()
        options.intra_op_num_threads = 2
        options.inter_op_num_threads = 1
        self.session = ort.InferenceSession(str(MODEL / "model.onnx"), sess_options=options,
                                            providers=["CPUExecutionProvider"])

    def encode(self, texts):
        np = self.np
        encoded = self.tokenizer.encode_batch(texts)
        ids = np.array([r.ids for r in encoded], dtype=np.int64)
        mask = np.array([r.attention_mask for r in encoded], dtype=np.int64)
        values = {"input_ids": ids, "attention_mask": mask, "token_type_ids": np.zeros_like(ids)}
        inputs = {key.name: values[key.name] for key in self.session.get_inputs()}
        hidden = self.session.run(["last_hidden_state"], inputs)[0]
        pooled = (hidden * mask[:, :, None]).sum(axis=1) / mask.sum(axis=1)[:, None]
        return (pooled / np.maximum(np.linalg.norm(pooled, axis=1, keepdims=True), 1e-12)).astype("<f4")


def vector_index(metadata, digest, candidates, encoder):
    # Bounded raw floats, never pickle. The cache persists with a paused sandbox.
    # Model revision, snapshot identities and chunk layout all bind the cache.
    np = encoder.np
    name = f"vectors-v1-{MODEL_REVISION.split('@')[1]}-{digest}.bin"
    target = min(len(candidates), MAX_VECTOR_CHUNKS)
    try:
        data = read_file(metadata, [name], target * DIMENSIONS * 4)
        vectors = np.frombuffer(data, dtype="<f4").reshape(-1, DIMENSIONS)
        if not np.isfinite(vectors).all():
            raise ValueError("invalid vector data")
    except (FileNotFoundError, ValueError):
        vectors = np.empty((0, DIMENSIONS), dtype="<f4")
    new_batches = []
    count = len(vectors)
    deadline = time.monotonic() + INDEX_SECONDS
    while count < target and time.monotonic() < deadline:
        batch = candidates[count:min(target, count + BATCH)]
        new_batches.append(encoder.encode([chunk.text for chunk in batch]))
        count += len(batch)
    if new_batches:
        vectors = np.concatenate([vectors, *new_batches])
        temp = ".vectors-" + secrets.token_hex(12)
        fd = os.open(temp, os.O_WRONLY | os.O_EXCL | os.O_CREAT, 0o600, dir_fd=metadata)
        try:
            with os.fdopen(fd, "wb") as handle:
                handle.write(vectors.tobytes())
            os.replace(temp, name, src_dir_fd=metadata, dst_dir_fd=metadata)
        finally:
            try:
                os.unlink(temp, dir_fd=metadata)
            except FileNotFoundError:
                pass
    return vectors


def fuse(candidates, lexical, semantic, limit):
    scores = Counter()
    methods = {}
    for method, ranking in [("lexical", lexical), ("semantic", semantic)]:
        for rank, index in enumerate(ranking[:60], 1):
            scores[index] += 1 / (60 + rank)
            methods.setdefault(index, []).append(method)
    found = []
    for index, _ in scores.most_common():
        chunk = candidates[index]
        found.append(dict(chunk.source.location(chunk.first, chunk.last), matched=methods[index]))
        if len(found) == limit:
            break
    return found


def search(root, mode, queries, limit):
    with directory(None, root) as workspace, directory(workspace, ".triagelab") as metadata:
        sources, digest = load_sources(workspace, metadata)
        out = {"mode": mode, "searched_files": len(sources)}
        if mode == "exact":
            out["queries"] = exact(sources, queries, limit)
            return out
        candidates, clipped = corpus(sources)
        out.update(model=MODEL_REVISION, ranked_chunks=len(candidates), chunk_limit_reached=clipped)
        if not candidates:
            out.update(semantic_chunks=0, semantic_partial=False, queries=[{"locations": []} for _ in queries])
            return out
        encoder = Encoder()
        query_vectors = encoder.encode(queries)
        vectors = vector_index(metadata, digest, candidates, encoder)
        lexical = lexical_ranks(candidates, queries)
        results = []
        for query, ranking in zip(query_vectors, lexical):
            similarities = vectors @ query
            semantic = (-similarities).argsort(kind="stable").tolist()
            results.append({"locations": fuse(candidates, ranking, semantic, limit)})
        out.update(semantic_chunks=len(vectors), semantic_partial=len(vectors) < len(candidates) or clipped,
                   queries=results)
        return out


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("mode", choices=["hybrid", "exact"])
    parser.add_argument("--query", action="append", required=True, help="Repeat for up to four queries")
    parser.add_argument("--limit", default=5, type=int, choices=range(1, 21), metavar="1..20")
    args = parser.parse_args()
    if len(args.query) > 4 or any(not q.strip() or len(q.encode()) > 1024 for q in args.query):
        parser.error("provide one to four queries of at most 1024 UTF-8 bytes each")
    try:
        result = search(WORKSPACE, args.mode, args.query, args.limit)
    except (OSError, ValueError, TypeError, KeyError, RuntimeError, ImportError):
        # Avoid copying source, paths and model runtime diagnostics into process evidence.
        sys.exit("Search failed. Check the search image, snapshot manifest, file hashes and resource limits.")
    print(json.dumps(result, separators=(",", ":")))


if __name__ == "__main__":
    main()
