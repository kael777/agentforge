"""One local inference. Go owns the model identity, timeout, validation and storage."""
import json
import sys
from pathlib import Path

import numpy as np
import onnxruntime as ort
from tokenizers import Tokenizer

root = Path(sys.argv[1])
tokenizer = Tokenizer.from_file(str(root / "tokenizer.json"))
tokenizer.enable_truncation(max_length=256)
tokens = tokenizer.encode(sys.stdin.buffer.read().decode("utf-8"))
options = ort.SessionOptions()
options.intra_op_num_threads = 2
session = ort.InferenceSession(str(root / "model.onnx"), options, providers=["CPUExecutionProvider"])
inputs = {
    "input_ids": np.array([tokens.ids], dtype=np.int64),
    "attention_mask": np.array([tokens.attention_mask], dtype=np.int64),
    "token_type_ids": np.array([tokens.type_ids], dtype=np.int64),
}
hidden = session.run(None, {x.name: inputs[x.name] for x in session.get_inputs()})[0]
mask = inputs["attention_mask"][:, :, None]
pooled = (hidden * mask).sum(axis=1)[0] / mask.sum()
print(json.dumps((pooled / np.linalg.norm(pooled)).tolist(), allow_nan=False))
