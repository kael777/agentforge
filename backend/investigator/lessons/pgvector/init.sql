-- Only runs when the dedicated lesson volume is first initialized.
CREATE EXTENSION vector;

-- Keep administrative access on the container's Unix socket.
ALTER ROLE postgres PASSWORD NULL;
DO $$
BEGIN
  EXECUTE format('CREATE ROLE af_eval LOGIN PASSWORD %L',
                 btrim(pg_read_file('/run/secrets/lab'), E' \r\n'));
END $$;

CREATE TABLE chunks (
  owner_id text NOT NULL,
  target text NOT NULL,
  service text NOT NULL,
  space text NOT NULL,
  collection text NOT NULL,
  doc_id text NOT NULL,
  ordinal integer NOT NULL CHECK (ordinal >= 0),
  body text NOT NULL,
  embedding vector(5) NOT NULL CHECK (vector_norm(embedding) > 0),
  PRIMARY KEY (owner_id, target, service, space, collection, doc_id)
);
GRANT SELECT, INSERT, UPDATE, DELETE ON chunks TO af_eval;
