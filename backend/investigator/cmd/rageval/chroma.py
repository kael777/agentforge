"""Optional L4.7 reference backend. No PDF ingestion, model, or persisted collection."""
import json
import sys

import chromadb
from chromadb.config import Settings

sys.stdin.reconfigure(encoding="utf-8")
client = chromadb.EphemeralClient(settings=Settings(anonymized_telemetry=False))
collection = client.create_collection(
    "l47_synthetic",
    embedding_function=None,
    configuration={"hnsw": {"space": "cosine"}},
)
records = json.loads(sys.stdin.readline())
collection.add(
    ids=[str(r["Ordinal"]) for r in records],
    embeddings=[r["Vector"] for r in records],
)
print(collection.count())
for line in sys.stdin:
    vector, k = json.loads(line)
    result = collection.query(
        query_embeddings=[vector], n_results=min(k, len(records)), include=["distances"]
    )
    print(json.dumps([
        {"Index": int(i), "Score": 1 - distance}
        for i, distance in zip(result["ids"][0], result["distances"][0])
    ]))
