-- L4.8 独立投影。新卷自动初始化，已有 L4.7 卷可重复执行此脚本。
CREATE TABLE IF NOT EXISTS af_memory_index (
    id text PRIMARY KEY,
    version bigint NOT NULL CHECK (version > 0),
    space text,
    embedding vector,
    CHECK ((space IS NULL) = (embedding IS NULL)),
    CHECK (embedding IS NULL OR vector_norm(embedding) > 0)
);
GRANT SELECT, INSERT, UPDATE, DELETE ON af_memory_index TO af_eval;
