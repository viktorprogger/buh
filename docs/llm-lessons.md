# Durable lessons

- For accountant paušal copy, migrations and business code are separate boundaries: assume the deployed schema, validate request and selected-row business integrity, and rely on normal SQL plus PostgreSQL constraints/transactions. Do not inspect migration markers/catalogs or reconstruct schema constraints at runtime.
